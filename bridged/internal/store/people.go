package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
)

// Member is someone in a room, with what the people table knows of them.
type Member struct {
	UserID     string
	Membership string
	Name       string
	Avatar     string
	Person
}

// Person is what the network says about a user (ghost profile).
type Person struct {
	Name     string
	Avatar   string
	Phone    string
	Email    string
	Username string
	IsBot    bool
	RemoteID string
}

// SetMember records a membership. Leaving keeps the row (membership "leave") so history keeps names.
func (s *Store) SetMember(ctx context.Context, roomID, userID, membership, name, avatar string) error {
	name = strings.TrimSpace(name)
	s.writeMu.Lock()
	res, err := s.db.ExecContext(ctx, `INSERT INTO members (room_id, user_id, membership, name, avatar)
		SELECT ?, ?, ?, ?, ? WHERE EXISTS (SELECT 1 FROM rooms WHERE room_id = ?)
		ON CONFLICT (room_id, user_id) DO UPDATE SET membership = excluded.membership,
			name = CASE WHEN excluded.name <> '' THEN excluded.name ELSE members.name END,
			avatar = CASE WHEN excluded.avatar <> '' THEN excluded.avatar ELSE members.avatar END
		WHERE members.membership IS NOT excluded.membership OR (excluded.name <> '' AND members.name IS NOT excluded.name)
			OR (excluded.avatar <> '' AND members.avatar IS NOT excluded.avatar)`,
		roomID, userID, membership, name, avatar, roomID)
	s.writeMu.Unlock()
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n > 0 {
		s.emit(Change{Kind: ChatUpserted, ChatID: roomID})
	}
	return nil
}

// Membership is a user's membership in a room ("" when none).
func (s *Store) Membership(ctx context.Context, roomID, userID string) string {
	var m string
	_ = s.readRow(ctx, `SELECT membership FROM members WHERE room_id = ? AND user_id = ?`, roomID, userID).Scan(&m)
	return m
}

// MembersAmong counts which of two users are joined or invited members of a room (0, 1 or 2).
func (s *Store) MembersAmong(ctx context.Context, roomID, userA, userB string) (int, error) {
	var n int
	err := s.readRow(ctx, `SELECT COUNT(*) FROM members WHERE room_id = ? AND user_id IN (?, ?) AND membership IN ('join', 'invite')`, roomID, userA, userB).Scan(&n)
	return n, err
}

const memberCols = `m.user_id, m.membership, m.name, m.avatar,
	coalesce(p.name, ''), coalesce(p.avatar, ''), coalesce(p.phone, ''), coalesce(p.email, ''), coalesce(p.username, ''), coalesce(p.is_bot, 0), coalesce(p.remote_id, '')`

// Members lists joined and invited members (all when limit < 0), in the order they came into the room, and their total.
func (s *Store) Members(ctx context.Context, roomID string, limit int) ([]Member, int, error) {
	var total int
	if err := s.readRow(ctx, `SELECT COUNT(*) FROM members WHERE room_id = ? AND membership IN ('join', 'invite')`, roomID).Scan(&total); err != nil {
		return nil, 0, err
	}
	if limit < 0 {
		limit = total
	}
	query := `SELECT ` + memberCols + ` FROM members m LEFT JOIN people p ON p.user_id = m.user_id
		WHERE m.room_id = ? AND m.membership IN ('join', 'invite') ORDER BY m.rowid LIMIT ?`
	if limit < total {
		// Task #508: some of a big group. The first `limit` are picked before their people are looked up: said as above,
		// SQLite looks up every member's person and sorts them all, then keeps `limit`. The same rows, in the same order.
		query = `SELECT ` + memberCols + ` FROM (SELECT rowid AS seq, user_id, membership, name, avatar FROM members
				WHERE room_id = ? AND membership IN ('join', 'invite') ORDER BY rowid LIMIT ?) m
			LEFT JOIN people p ON p.user_id = m.user_id ORDER BY m.seq`
	}
	rows, err := s.read(ctx, query, roomID, limit)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var out []Member
	for rows.Next() {
		var m Member
		if err = rows.Scan(&m.UserID, &m.Membership, &m.Name, &m.Avatar, &m.Person.Name, &m.Person.Avatar, &m.Phone, &m.Email, &m.Username, &m.IsBot, &m.RemoteID); err != nil {
			return nil, 0, err
		}
		out = append(out, m)
	}
	return out, total, rows.Err()
}

// AllMembers lists every member row of a room, any membership (for GetMembers).
func (s *Store) AllMembers(ctx context.Context, roomID string) ([]Member, error) {
	rows, err := s.read(ctx, `SELECT user_id, membership, name, avatar FROM members WHERE room_id = ?`, roomID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Member
	for rows.Next() {
		var m Member
		if err = rows.Scan(&m.UserID, &m.Membership, &m.Name, &m.Avatar); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// PersonUpdate changes the fields that are not nil.
type PersonUpdate struct {
	Name, Avatar, Phone, Email, Username, RemoteID *string
	IsBot                                          *bool
}

// UpdatePerson merges profile fields into the people table and reports changed chats.
func (s *Store) UpdatePerson(ctx context.Context, userID string, u PersonUpdate) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	p, err := s.person(ctx, userID)
	if err != nil {
		return err
	}
	before := p
	set := func(dst *string, v *string) {
		if v != nil {
			*dst = *v
		}
	}
	if u.Name != nil && strings.TrimSpace(*u.Name) != "" {
		p.Name = strings.TrimSpace(*u.Name) // a blank name is no name: the one known stays
	}
	set(&p.Avatar, u.Avatar)
	set(&p.Phone, u.Phone)
	set(&p.Email, u.Email)
	set(&p.Username, u.Username)
	set(&p.RemoteID, u.RemoteID)
	if u.IsBot != nil {
		p.IsBot = *u.IsBot
	}
	if p == before {
		return nil
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO people (user_id, name, avatar, phone, email, username, is_bot, remote_id) VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (user_id) DO UPDATE SET name = excluded.name, avatar = excluded.avatar, phone = excluded.phone, email = excluded.email,
			username = excluded.username, is_bot = excluded.is_bot, remote_id = excluded.remote_id`,
		userID, p.Name, p.Avatar, p.Phone, p.Email, p.Username, boolInt(p.IsBot), p.RemoteID)
	if err != nil {
		return err
	}
	// Participants (and DM titles) render from here: every chat they are in changed.
	rows, err := s.db.QueryContext(ctx, `SELECT room_id FROM members WHERE user_id = ? AND membership IN ('join', 'invite')`, userID)
	if err != nil {
		return err
	}
	var rooms []string
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil {
			rooms = append(rooms, id)
		}
	}
	rows.Close()
	for _, id := range rooms {
		s.emit(Change{Kind: ChatUpserted, ChatID: id})
	}
	return nil
}

func (s *Store) person(ctx context.Context, userID string) (Person, error) {
	var p Person
	err := s.readRow(ctx, `SELECT name, avatar, phone, email, username, is_bot, remote_id FROM people WHERE user_id = ?`, userID).
		Scan(&p.Name, &p.Avatar, &p.Phone, &p.Email, &p.Username, &p.IsBot, &p.RemoteID)
	if errors.Is(err, sql.ErrNoRows) {
		return Person{}, nil
	}
	return p, err
}

// Person reads a user's profile (zero when unknown).
func (s *Store) Person(ctx context.Context, userID string) Person {
	p, _ := s.person(ctx, userID)
	return p
}

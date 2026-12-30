package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// Room is one chat with its inbox state.
type Room struct {
	ID          string
	BridgeID    string
	PortalID    string
	Receiver    string
	Name        string
	Topic       string
	Avatar      string
	IsDM        bool
	OtherUser   string
	IsSpace     bool
	ReadOnly    bool
	PowerLevels string

	CreatedMS      int64
	LastActivityMS int64
	// MessageRequest: someone else started the chat and the owner has not accepted it on the network yet (a network
	// that says so: localmatrix.Matrix.MessageRequests). Replying accepts it.
	MessageRequest bool
	// Kind: "channel" (one writes, the others read), "self" (the owner's chat with themselves, where only the network
	// can tell), "" any other. MemberCount is the network's own count; 0: it says none.
	Kind        string
	MemberCount int
	// ParentID is the portal of the space it is in (a WhatsApp community): Space.
	ParentID string

	Archived     bool
	MarkedUnread bool
	LowPriority  bool
	Pinned       bool
	MutedUntilMS int64
	LastReadSort int64

	// Filled by ListRooms and GetRoom.
	Unread         int
	UnreadMentions int
}

// unreadEvents: a room's messages that are unread, as `events e` after the room's read marker. The last four terms are
// the WHERE of the index events_unread (store.go), term for term: that is what lets SQLite count them from the index
// alone. With unreadMentions added they are that of events_unread_mentions. Change them together.
const unreadEvents = `e.room_id = r.room_id AND e.sort_key > i.last_read_sort AND e.is_sender = 0 AND e.hidden = 0 AND e.deleted = 0 AND e.type <> '` + Notice + `'`
const unreadMentions = ` AND e.mentions_me = 1`

const roomCols = `r.room_id, r.bridge_id, r.portal_id, r.receiver, r.name, r.topic, r.avatar, r.is_dm, r.other_user,
	r.is_space, r.read_only, r.power_levels, r.created_ms, r.last_activity_ms, r.message_request, r.kind, r.member_count, r.parent_id,
	i.archived, i.marked_unread, i.low_priority, i.pinned, i.muted_until_ms, i.last_read_sort,
	(SELECT COUNT(*) FROM events e WHERE ` + unreadEvents + `),
	(SELECT COUNT(*) FROM events e WHERE ` + unreadEvents + unreadMentions + `)`

// roomIsUnread is the list's unreadOnly: marked unread, or with an unread message.
const roomIsUnread = `(i.marked_unread = 1 OR EXISTS (SELECT 1 FROM events e WHERE ` + unreadEvents + `))`

const roomFrom = ` FROM rooms r JOIN inbox_state i ON i.room_id = r.room_id`

type scanner interface{ Scan(dest ...any) error }

func scanRoom(sc scanner) (*Room, error) {
	var r Room
	err := sc.Scan(&r.ID, &r.BridgeID, &r.PortalID, &r.Receiver, &r.Name, &r.Topic, &r.Avatar, &r.IsDM, &r.OtherUser,
		&r.IsSpace, &r.ReadOnly, &r.PowerLevels, &r.CreatedMS, &r.LastActivityMS, &r.MessageRequest, &r.Kind, &r.MemberCount, &r.ParentID,
		&r.Archived, &r.MarkedUnread, &r.LowPriority, &r.Pinned, &r.MutedUntilMS, &r.LastReadSort,
		&r.Unread, &r.UnreadMentions)
	if err != nil {
		return nil, err
	}
	return &r, nil
}

// IsMuted says whether the chat is muted now.
func (r *Room) IsMuted(nowMS int64) bool { return r.MutedUntilMS > nowMS }

// CreateRoom adds a room (or refreshes where it came from when it exists). Reports whether it was new.
//
// Creating a room is not activity: bridgev2 makes every portal of a first sync before it backfills
// them, so "now" would order the whole list by creation. LastActivityMS stays as given (0 unless the
// caller knows better) until a message raises it; a room with no messages sorts last.
func (s *Store) CreateRoom(ctx context.Context, r Room) (bool, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if r.CreatedMS == 0 {
		r.CreatedMS = s.nowMS()
	}
	res, err := s.db.ExecContext(ctx, `INSERT INTO rooms (room_id, bridge_id, portal_id, receiver, name, topic, avatar, is_dm, other_user, is_space, power_levels, created_ms, last_activity_ms)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT (room_id) DO NOTHING`,
		r.ID, r.BridgeID, r.PortalID, r.Receiver, r.Name, r.Topic, r.Avatar, boolInt(r.IsDM), r.OtherUser, boolInt(r.IsSpace), r.PowerLevels, r.CreatedMS, r.LastActivityMS)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		if r.PortalID != "" {
			_, err = s.db.ExecContext(ctx, `UPDATE rooms SET bridge_id = ?, portal_id = ?, receiver = ? WHERE room_id = ?`, r.BridgeID, r.PortalID, r.Receiver, r.ID)
		}
		return false, err
	}
	if _, err = s.db.ExecContext(ctx, `INSERT INTO inbox_state (room_id, net_archived, net_pinned, net_muted_until_ms) VALUES (?, 0, 0, 0) ON CONFLICT DO NOTHING`, r.ID); err != nil {
		return true, err
	}
	s.reindexRoomLocked(ctx, r.ID)
	if !r.IsSpace {
		s.emit(Change{Kind: ChatUpserted, ChatID: r.ID})
	}
	return true, nil
}

// roomFields are the columns SetRoomField may change.
var roomFields = map[string]bool{"name": true, "topic": true, "avatar": true, "is_dm": true, "other_user": true, "is_space": true, "read_only": true, "power_levels": true, "portal_id": true, "receiver": true, "message_request": true, "kind": true, "member_count": true, "parent_id": true}

// SetRoomField changes one room column. Unknown rooms are ignored (nil error). A room that turns out to be a space is
// no chat: clients that have it are told it is gone.
func (s *Store) SetRoomField(ctx context.Context, roomID, field string, value any) error {
	if !roomFields[field] {
		return fmt.Errorf("unknown room field %q", field)
	}
	if b, ok := value.(bool); ok {
		value = boolInt(b)
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	res, err := s.db.ExecContext(ctx, "UPDATE rooms SET "+field+" = ? WHERE room_id = ? AND "+field+" IS NOT ?", value, roomID, value)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil
	}
	if field == "name" {
		s.reindexRoomLocked(ctx, roomID)
	}
	if field == "is_space" && value == 1 {
		s.emit(Change{Kind: ChatDeleted, ChatID: roomID, Immediate: true})
	} else if field != "power_levels" {
		s.emit(Change{Kind: ChatUpserted, ChatID: roomID})
	}
	return nil
}

// reindexRoomLocked refreshes the room's chats_fts row (title and network-free name).
func (s *Store) reindexRoomLocked(ctx context.Context, roomID string) {
	var rowid int64
	var name string
	if err := s.db.QueryRowContext(ctx, `SELECT rowid, name FROM rooms WHERE room_id = ?`, roomID).Scan(&rowid, &name); err != nil {
		return
	}
	_, _ = s.db.ExecContext(ctx, `DELETE FROM chats_fts WHERE rowid = ?`, rowid)
	if name != "" {
		_, _ = s.db.ExecContext(ctx, `INSERT INTO chats_fts (rowid, title) VALUES (?, ?)`, rowid, name)
	}
}

// GetRoom reads one room with its unread counts. ErrNotFound when unknown.
func (s *Store) GetRoom(ctx context.Context, roomID string) (*Room, error) {
	r, err := scanRoom(s.readRow(ctx, "SELECT "+roomCols+roomFrom+" WHERE r.room_id = ?", roomID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return r, err
}

// Space is the ID and the name of the space that is a portal of one bridge login ("": it is not here).
func (s *Store) Space(ctx context.Context, bridgeID, receiver, portalID string) (roomID, name string, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT room_id, name FROM rooms WHERE is_space = 1 AND bridge_id = ? AND receiver = ? AND portal_id = ?`, bridgeID, receiver, portalID).Scan(&roomID, &name)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return roomID, name, err
}

// CountRooms counts a network's chats.
func (s *Store) CountRooms(ctx context.Context, bridgeID string) (n int, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM rooms WHERE bridge_id = ?`, bridgeID).Scan(&n)
	return n, err
}

// RoomsOf lists the room IDs of one bridge login.
func (s *Store) RoomsOf(ctx context.Context, bridgeID, receiver string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT room_id FROM rooms WHERE bridge_id = ? AND receiver = ?`, bridgeID, receiver)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// DeleteRoom removes a room and everything in it.
func (s *Store) DeleteRoom(ctx context.Context, roomID string) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	var rowid int64
	var isSpace bool
	if err := s.db.QueryRowContext(ctx, `SELECT rowid, is_space FROM rooms WHERE room_id = ?`, roomID).Scan(&rowid, &isSpace); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	media, err := queryStrings(ctx, tx, `SELECT path FROM media WHERE room_id = ?`, roomID)
	if err != nil {
		return err
	}
	// Its media and its past ws events go too (they carry message text), so a removed account
	// leaves nothing to serve or replay; the chat.deleted that follows is the only trace.
	stmts := []string{
		`DELETE FROM media WHERE room_id = ?`,
		`DELETE FROM ws_log WHERE chat_id = ?`,
		`DELETE FROM messages_fts WHERE rowid IN (SELECT rowid FROM events WHERE room_id = ?)`,
		`DELETE FROM reactions WHERE room_id = ?`,
		`DELETE FROM receipts WHERE room_id = ?`,
		`DELETE FROM events WHERE room_id = ?`,
		`DELETE FROM members WHERE room_id = ?`,
		`DELETE FROM inbox_state WHERE room_id = ?`,
		`DELETE FROM rooms WHERE room_id = ?`,
	}
	for _, q := range stmts {
		if _, err = tx.ExecContext(ctx, q, roomID); err != nil {
			return err
		}
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM chats_fts WHERE rowid = ?`, rowid); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	removeFiles(media)
	if !isSpace {
		s.emit(Change{Kind: ChatDeleted, ChatID: roomID, Immediate: true})
	}
	return nil
}

// Cursor is a position in a list ordered newest first: a time and a tie-breaking ID.
type Cursor struct {
	T  int64
	ID string
}

// RoomQuery filters and pages the chat list. Zero values mean "no filter".
type RoomQuery struct {
	AccountIDs     []string // bridge_id + "_" + receiver
	RoomIDs        []string
	Inbox          string // primary, low-priority, archive
	UnreadOnly     bool
	PinnedOnly     bool   // the owner's pins (inbox_state.pinned): few, so one query has them all
	Type           string // single, group
	Query          string
	Scope          string // titles (default), participants
	ExcludeMuted   bool
	ActivityBefore int64
	ActivityAfter  int64
	Cursor         *Cursor
	After          bool // direction=after: newer than the cursor
	Limit          int
}

// ListRooms pages chats newest activity first. Spaces are never listed.
func (s *Store) ListRooms(ctx context.Context, q RoomQuery) ([]*Room, bool, error) {
	where := []string{"r.is_space = 0"}
	var args []any
	if len(q.AccountIDs) > 0 {
		where = append(where, "(r.bridge_id || '_' || r.receiver) IN ("+placeholders(len(q.AccountIDs))+")")
		args = append(args, anySlice(q.AccountIDs)...)
	}
	if len(q.RoomIDs) > 0 {
		where = append(where, "r.room_id IN ("+placeholders(len(q.RoomIDs))+")")
		args = append(args, anySlice(q.RoomIDs)...)
	}
	switch q.Inbox {
	case "primary":
		where = append(where, "i.archived = 0 AND i.low_priority = 0")
	case "low-priority":
		where = append(where, "i.low_priority = 1")
	case "archive":
		where = append(where, "i.archived = 1")
	}
	if q.PinnedOnly {
		where = append(where, "i.pinned = 1")
	}
	switch q.Type {
	case "single":
		where = append(where, "r.is_dm = 1")
	case "group":
		where = append(where, "r.is_dm = 0")
	}
	if q.ExcludeMuted {
		where = append(where, "i.muted_until_ms <= ?")
		args = append(args, s.nowMS())
	}
	if q.ActivityBefore > 0 {
		where = append(where, "r.last_activity_ms < ?")
		args = append(args, q.ActivityBefore)
	}
	if q.ActivityAfter > 0 {
		where = append(where, "r.last_activity_ms > ?")
		args = append(args, q.ActivityAfter)
	}
	if words := Words(q.Query); len(words) > 0 {
		if q.Scope == "participants" {
			for _, w := range words {
				where = append(where, `EXISTS (SELECT 1 FROM members m LEFT JOIN people p ON p.user_id = m.user_id
					WHERE m.room_id = r.room_id AND m.membership IN ('join', 'invite') AND (instr(lower(m.name), ?) > 0 OR instr(lower(p.name), ?) > 0))`)
				args = append(args, strings.ToLower(w), strings.ToLower(w))
			}
		} else {
			long, short := splitWords(words)
			if len(long) > 0 {
				where = append(where, "r.rowid IN (SELECT rowid FROM chats_fts WHERE chats_fts MATCH ?)")
				args = append(args, matchExpr(long))
			}
			for _, w := range short {
				where = append(where, "instr(lower(r.name), ?) > 0")
				args = append(args, strings.ToLower(w))
			}
		}
	}
	order := "r.last_activity_ms DESC, r.room_id ASC"
	if q.Cursor != nil {
		if q.After {
			where = append(where, "(r.last_activity_ms > ? OR (r.last_activity_ms = ? AND r.room_id < ?))")
			order = "r.last_activity_ms ASC, r.room_id DESC"
		} else {
			where = append(where, "(r.last_activity_ms < ? OR (r.last_activity_ms = ? AND r.room_id > ?))")
		}
		args = append(args, q.Cursor.T, q.Cursor.T, q.Cursor.ID)
	}
	limit := q.Limit
	if limit <= 0 {
		limit = 25
	}
	if q.UnreadOnly {
		where = append(where, roomIsUnread)
	}
	query := "SELECT " + roomCols + roomFrom + " WHERE " + strings.Join(where, " AND ") + " ORDER BY " + order + " LIMIT ?"
	args = append(args, limit+1)
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	var out []*Room
	for rows.Next() {
		r, err := scanRoom(rows)
		if err != nil {
			return nil, false, err
		}
		out = append(out, r)
	}
	if err = rows.Err(); err != nil {
		return nil, false, err
	}
	hasMore := len(out) > limit
	if hasMore {
		out = out[:limit]
	}
	if q.Cursor != nil && q.After {
		for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
			out[i], out[j] = out[j], out[i]
		}
	}
	return out, hasMore, nil
}

// inboxFields are the inbox_state columns SetInbox may change.
var inboxFields = map[string]bool{"archived": true, "marked_unread": true, "low_priority": true, "pinned": true, "muted_until_ms": true}

// SetInbox changes one inbox_state column and reports the chat change.
func (s *Store) SetInbox(ctx context.Context, roomID, field string, value any, immediate bool) error {
	if !inboxFields[field] {
		return fmt.Errorf("unknown inbox field %q", field)
	}
	if b, ok := value.(bool); ok {
		value = boolInt(b)
	}
	s.writeMu.Lock()
	res, err := s.db.ExecContext(ctx, "UPDATE inbox_state SET "+field+" = ? WHERE room_id = ? AND "+field+" IS NOT ?", value, roomID, value)
	s.writeMu.Unlock()
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n > 0 || immediate {
		s.emit(Change{Kind: ChatUpserted, ChatID: roomID, Immediate: immediate})
	}
	return nil
}

// SetInboxFromNetwork is what the network says of archived, pinned or muted_until_ms. bridgev2 passes it on at every
// sync, so only a word that differs from the network's last one (net_<field>) changes the chat: until then the owner's
// own choice here stands. NULL: a room from before the last word was kept, whose first word is only noted.
func (s *Store) SetInboxFromNetwork(ctx context.Context, roomID, field string, value any) error {
	if field != "archived" && field != "pinned" && field != "muted_until_ms" {
		return fmt.Errorf("unknown network field %q", field)
	}
	if b, ok := value.(bool); ok {
		value = boolInt(b)
	}
	net := "net_" + field
	s.writeMu.Lock()
	res, err := s.db.ExecContext(ctx, "UPDATE inbox_state SET "+field+" = CASE WHEN "+net+" IS NULL THEN "+field+" ELSE ? END, "+net+" = ? WHERE room_id = ? AND "+net+" IS NOT ?",
		value, value, roomID, value)
	s.writeMu.Unlock()
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n > 0 {
		s.emit(Change{Kind: ChatUpserted, ChatID: roomID})
	}
	return nil
}

// MarkRead moves the read marker up to sortKey (never back) and clears marked-unread.
func (s *Store) MarkRead(ctx context.Context, roomID string, sortKey int64, immediate bool) error {
	s.writeMu.Lock()
	res, err := s.db.ExecContext(ctx, `UPDATE inbox_state SET last_read_sort = max(last_read_sort, ?), marked_unread = 0
		WHERE room_id = ? AND (last_read_sort < ? OR marked_unread = 1)`, sortKey, roomID, sortKey)
	s.writeMu.Unlock()
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n > 0 || immediate {
		s.emit(Change{Kind: ChatUpserted, ChatID: roomID, Immediate: immediate})
	}
	return nil
}

// KeepNewestUnread moves the read marker (never back) so that at most n messages from others, the
// newest, stay unread: a network's unread count applied to backfilled history.
func (s *Store) KeepNewestUnread(ctx context.Context, roomID string, n int) error {
	if n < 0 {
		n = 0
	}
	var key int64
	err := s.db.QueryRowContext(ctx, `SELECT sort_key FROM events WHERE room_id = ? AND is_sender = 0 AND hidden = 0 AND deleted = 0 AND type <> '`+Notice+`'
		ORDER BY sort_key DESC LIMIT 1 OFFSET ?`, roomID, n).Scan(&key)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	} else if err != nil {
		return err
	}
	// Not MarkRead: a chat the owner marked unread stays so.
	s.writeMu.Lock()
	res, err := s.db.ExecContext(ctx, `UPDATE inbox_state SET last_read_sort = ? WHERE room_id = ? AND last_read_sort < ?`, key, roomID, key)
	s.writeMu.Unlock()
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n > 0 {
		s.emit(Change{Kind: ChatUpserted, ChatID: roomID})
	}
	return nil
}

// MarkReadAt moves the read marker to the newest event at or before tsMS.
func (s *Store) MarkReadAt(ctx context.Context, roomID string, tsMS int64) error {
	key, err := s.SortKeyAt(ctx, roomID, tsMS)
	if err != nil || key == 0 {
		return err
	}
	return s.MarkRead(ctx, roomID, key, false)
}

// SortKeyAt is the sort key of a room's newest event at or before tsMS (0 when there is none).
func (s *Store) SortKeyAt(ctx context.Context, roomID string, tsMS int64) (int64, error) {
	var key sql.NullInt64
	err := s.db.QueryRowContext(ctx, `SELECT MAX(sort_key) FROM events WHERE room_id = ? AND ts_ms <= ?`, roomID, tsMS).Scan(&key)
	return key.Int64, err
}

func placeholders(n int) string {
	return strings.TrimSuffix(strings.Repeat("?,", n), ",")
}

func anySlice(ss []string) []any {
	out := make([]any, len(ss))
	for i, v := range ss {
		out[i] = v
	}
	return out
}

// Words splits a search query on whitespace.
func Words(q string) []string { return strings.Fields(q) }

// splitWords separates words the trigram index can match (3+ characters) from shorter ones,
// which are matched with instr() instead.
func splitWords(words []string) (long, short []string) {
	for _, w := range words {
		if len([]rune(w)) >= 3 {
			long = append(long, w)
		} else {
			short = append(short, w)
		}
	}
	return
}

// matchExpr is an FTS5 query where every word must appear (as a substring, with trigrams).
func matchExpr(words []string) string {
	parts := make([]string, len(words))
	for i, w := range words {
		parts[i] = `"` + strings.ReplaceAll(w, `"`, `""`) + `"`
	}
	return strings.Join(parts, " AND ")
}

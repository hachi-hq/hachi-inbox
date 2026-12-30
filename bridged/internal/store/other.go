package store

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"time"
)

// Reaction is one person's reaction on a message.
type Reaction struct {
	EventID  string
	RoomID   string
	TargetID string
	Sender   string
	Key      string
	TSMS     int64
}

// AddReaction records a reaction, replacing the same person's same key on the same message.
func (s *Store) AddReaction(ctx context.Context, r Reaction) error {
	s.writeMu.Lock()
	_, err := s.db.ExecContext(ctx, `DELETE FROM reactions WHERE target_id = ? AND sender = ? AND key = ?`, r.TargetID, r.Sender, r.Key)
	if err == nil {
		_, err = s.db.ExecContext(ctx, `INSERT INTO reactions (event_id, room_id, target_id, sender, key, ts_ms)
			SELECT ?, ?, ?, ?, ?, ? WHERE EXISTS (SELECT 1 FROM rooms WHERE room_id = ?)
			ON CONFLICT (event_id) DO UPDATE SET target_id = excluded.target_id, sender = excluded.sender, key = excluded.key`,
			r.EventID, r.RoomID, r.TargetID, r.Sender, r.Key, r.TSMS, r.RoomID)
	}
	s.writeMu.Unlock()
	if err != nil {
		return err
	}
	s.emit(Change{Kind: MessageUpserted, ChatID: r.RoomID, MessageIDs: []string{r.TargetID}})
	return nil
}

// RemoveReaction deletes a reaction by its event ID. Reports whether one existed.
func (s *Store) RemoveReaction(ctx context.Context, eventID string) (bool, error) {
	r, err := s.ReactionByEvent(ctx, eventID)
	if errors.Is(err, ErrNotFound) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	if _, err = s.db.ExecContext(ctx, `DELETE FROM reactions WHERE event_id = ?`, eventID); err != nil {
		return false, err
	}
	s.emit(Change{Kind: MessageUpserted, ChatID: r.RoomID, MessageIDs: []string{r.TargetID}})
	return true, nil
}

func scanReaction(sc scanner) (*Reaction, error) {
	var r Reaction
	if err := sc.Scan(&r.EventID, &r.RoomID, &r.TargetID, &r.Sender, &r.Key, &r.TSMS); err != nil {
		return nil, err
	}
	return &r, nil
}

// ReactionByEvent reads a reaction by its event ID.
func (s *Store) ReactionByEvent(ctx context.Context, eventID string) (*Reaction, error) {
	r, err := scanReaction(s.db.QueryRowContext(ctx, `SELECT event_id, room_id, target_id, sender, key, ts_ms FROM reactions WHERE event_id = ?`, eventID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return r, err
}

// FindReaction finds one sender's reaction with a key on a message.
func (s *Store) FindReaction(ctx context.Context, targetID, sender, key string) (*Reaction, error) {
	r, err := scanReaction(s.db.QueryRowContext(ctx, `SELECT event_id, room_id, target_id, sender, key, ts_ms FROM reactions WHERE target_id = ? AND sender = ? AND key = ?`, targetID, sender, key))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return r, err
}

// Reactions lists the reactions on some messages, oldest first, by target.
func (s *Store) Reactions(ctx context.Context, targetIDs []string) (map[string][]Reaction, error) {
	out := map[string][]Reaction{}
	if len(targetIDs) == 0 {
		return out, nil
	}
	query := `SELECT event_id, room_id, target_id, sender, key, ts_ms FROM reactions WHERE target_id IN (` + placeholders(len(targetIDs)) + `) ORDER BY ts_ms, event_id`
	run := s.db.QueryContext
	if len(targetIDs) == 1 {
		// One message: a chat's preview in a list (one text, so its statement is kept: read).
		run = s.read
	}
	rows, err := run(ctx, query, anySlice(targetIDs)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		r, err := scanReaction(rows)
		if err != nil {
			return nil, err
		}
		out[r.TargetID] = append(out[r.TargetID], *r)
	}
	return out, rows.Err()
}

// Media is a file under <data>/media served by its mxc:// URL.
type Media struct {
	MXC  string
	Path string
	Mime string
	Name string
	Size int64
	// RoomID is the chat the file was sent in (empty for avatars and uploads not yet attached).
	RoomID string
}

// PutMedia records a media file.
func (s *Store) PutMedia(ctx context.Context, m Media) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO media (mxc, path, mime, name, size, room_id, created_ms) VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (mxc) DO UPDATE SET path = excluded.path, mime = excluded.mime, name = excluded.name, size = excluded.size, room_id = excluded.room_id`,
		m.MXC, m.Path, m.Mime, m.Name, m.Size, m.RoomID, s.nowMS())
	return err
}

// GetMedia reads a media record. ErrNotFound when unknown.
func (s *Store) GetMedia(ctx context.Context, mxc string) (*Media, error) {
	var m Media
	err := s.db.QueryRowContext(ctx, `SELECT mxc, path, mime, name, size, room_id FROM media WHERE mxc = ?`, mxc).Scan(&m.MXC, &m.Path, &m.Mime, &m.Name, &m.Size, &m.RoomID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &m, err
}

// AttachMedia gives an upload's file to the chat it is sent in, so it goes with the chat. The first
// chat keeps it when one upload is sent twice.
func (s *Store) AttachMedia(ctx context.Context, mxc, roomID string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE media SET room_id = ? WHERE mxc = ? AND room_id = ''`, roomID, mxc)
	return err
}

// UploadTTL is how long an upload may wait to be sent before it is deleted.
const UploadTTL = 24 * time.Hour

// orphanAge is how old a file with no media row must be before it is deleted (it may be one being
// written right now).
const orphanAge = time.Hour

// CollectMedia deletes what nothing can show any more: uploads not sent within UploadTTL, media of
// chats that are gone (DeleteRoom removes them; this catches a crash in between) and files with no
// media row. Avatars (media with no chat) stay: bridgev2's own database refers to them too, and
// there is one per person or chat, not per message. Returns how many files it removed.
func (s *Store) CollectMedia(ctx context.Context) (int, error) {
	now := s.now()
	s.writeMu.Lock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		s.writeMu.Unlock()
		return 0, err
	}
	defer tx.Rollback()
	cutoff := now.Add(-UploadTTL).UnixMilli()
	gone := `(room_id = '' AND mxc IN (SELECT mxc FROM uploads WHERE created_ms < ?)) OR
		(room_id <> '' AND NOT EXISTS (SELECT 1 FROM rooms r WHERE r.room_id = media.room_id))`
	paths, err := queryStrings(ctx, tx, `SELECT path FROM media WHERE `+gone, cutoff)
	if err == nil {
		_, err = tx.ExecContext(ctx, `DELETE FROM media WHERE `+gone, cutoff)
	}
	if err == nil {
		_, err = tx.ExecContext(ctx, `DELETE FROM uploads WHERE created_ms < ?`, cutoff)
	}
	var known []string
	if err == nil {
		known, err = queryStrings(ctx, tx, `SELECT path FROM media`)
	}
	if err == nil {
		err = tx.Commit()
	}
	s.writeMu.Unlock()
	if err != nil {
		return 0, err
	}
	removed := removeFiles(paths)
	keep := make(map[string]bool, len(known))
	for _, p := range known {
		keep[filepath.Base(p)] = true
	}
	entries, _ := os.ReadDir(s.mediaDir)
	var orphans []string
	for _, e := range entries {
		if info, err := e.Info(); err == nil && !e.IsDir() && !keep[e.Name()] && now.Sub(info.ModTime()) > orphanAge {
			orphans = append(orphans, filepath.Join(s.mediaDir, e.Name()))
		}
	}
	return removed + removeFiles(orphans), nil
}

func removeFiles(paths []string) int {
	n := 0
	for _, p := range paths {
		if err := os.Remove(p); err == nil || errors.Is(err, os.ErrNotExist) {
			n++
		}
	}
	return n
}

func queryStrings(ctx context.Context, q interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}, query string, args ...any) ([]string, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var v string
		if err = rows.Scan(&v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// Upload is a file sent to POST /v1/assets/upload, waiting to be attached to a message.
type Upload struct {
	ID   string
	MXC  string
	Name string
	Mime string
	Size int64
}

func (s *Store) PutUpload(ctx context.Context, u Upload) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO uploads (upload_id, mxc, name, mime, size, created_ms) VALUES (?, ?, ?, ?, ?, ?)`, u.ID, u.MXC, u.Name, u.Mime, u.Size, s.nowMS())
	return err
}

// GetUpload reads an upload. ErrNotFound when unknown.
func (s *Store) GetUpload(ctx context.Context, id string) (*Upload, error) {
	var u Upload
	err := s.db.QueryRowContext(ctx, `SELECT upload_id, mxc, name, mime, size FROM uploads WHERE upload_id = ?`, id).Scan(&u.ID, &u.MXC, &u.Name, &u.Mime, &u.Size)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &u, err
}

// AccountState is the last bridge state of a login.
type AccountState struct {
	BridgeID      string
	LoginID       string
	State         string
	Error         string
	Message       string
	UpdatedMS     int64
	ConnectedMS   int64
	FirstSeenMS   int64
	FirstSyncDone bool
}

// SetAccountState records a login's bridge state. FirstSeenMS is set on its first report,
// ConnectedMS on the first CONNECTED.
func (s *Store) SetAccountState(ctx context.Context, a AccountState) error {
	now := s.nowMS()
	connected := int64(0)
	if a.State == "CONNECTED" {
		connected = now
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO account_state (bridge_id, login_id, state, error, message, updated_ms, connected_ms, first_seen_ms) VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (bridge_id, login_id) DO UPDATE SET state = excluded.state, error = excluded.error, message = excluded.message, updated_ms = excluded.updated_ms,
			connected_ms = CASE WHEN account_state.connected_ms = 0 THEN excluded.connected_ms ELSE account_state.connected_ms END`,
		a.BridgeID, a.LoginID, a.State, a.Error, a.Message, now, connected, now)
	return err
}

// AgeAccountStates makes every state one of the last run: UpdatedMS is 0 until its login says one again.
func (s *Store) AgeAccountStates(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `UPDATE account_state SET updated_ms = 0`)
	return err
}

// SetFirstSyncDone marks a login's first sync finished (it then counts as ready forever).
func (s *Store) SetFirstSyncDone(ctx context.Context, bridgeID, loginID string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE account_state SET first_sync_done = 1 WHERE bridge_id = ? AND login_id = ?`, bridgeID, loginID)
	return err
}

// GetAccountState reads a login's state (zero State when never reported).
func (s *Store) GetAccountState(ctx context.Context, bridgeID, loginID string) AccountState {
	a := AccountState{BridgeID: bridgeID, LoginID: loginID}
	_ = s.db.QueryRowContext(ctx, `SELECT state, error, message, updated_ms, connected_ms, first_seen_ms, first_sync_done FROM account_state WHERE bridge_id = ? AND login_id = ?`, bridgeID, loginID).
		Scan(&a.State, &a.Error, &a.Message, &a.UpdatedMS, &a.ConnectedMS, &a.FirstSeenMS, &a.FirstSyncDone)
	return a
}

// DeleteAccountState forgets a removed login.
func (s *Store) DeleteAccountState(ctx context.Context, bridgeID, loginID string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM account_state WHERE bridge_id = ? AND login_id = ?`, bridgeID, loginID)
	return err
}

// LogEntry is one /v1/ws event in the replay log.
type LogEntry struct {
	Seq     int64
	TSMS    int64
	Type    string
	ChatID  string
	Payload string
}

// AppendLog stores an event and returns its seq. Payload must not yet contain the seq; the
// caller adds it when sending. What a chat or its messages look like (*.upserted) is not stored once the chat is
// deleted (ErrNotFound): it was made just before, holds names and text, and DeleteRoom has already cleared the log.
func (s *Store) AppendLog(ctx context.Context, tsMS int64, typ, chatID, payload string) (int64, error) {
	res, err := s.db.ExecContext(ctx, `INSERT INTO ws_log (ts_ms, type, chat_id, payload) SELECT ?1, ?2, ?3, ?4
		WHERE ?3 = '' OR ?2 NOT LIKE '%.upserted' OR EXISTS (SELECT 1 FROM rooms WHERE room_id = ?3)`, tsMS, typ, chatID, payload)
	if err != nil {
		return 0, err
	}
	if n, err := res.RowsAffected(); err != nil {
		return 0, err
	} else if n == 0 {
		return 0, ErrNotFound
	}
	return res.LastInsertId()
}

// LogSince lists events after seq (oldest first), at most limit.
func (s *Store) LogSince(ctx context.Context, seq int64, limit int) ([]LogEntry, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT seq, ts_ms, type, chat_id, payload FROM ws_log WHERE seq > ? ORDER BY seq LIMIT ?`, seq, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []LogEntry
	for rows.Next() {
		var e LogEntry
		if err = rows.Scan(&e.Seq, &e.TSMS, &e.Type, &e.ChatID, &e.Payload); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// LogBounds is the oldest and newest seq kept (0, 0 when empty) and the highest seq ever
// handed out (which survives pruning and resets).
func (s *Store) LogBounds(ctx context.Context) (oldest, newest, top int64) {
	var lo, hi sql.NullInt64
	_ = s.db.QueryRowContext(ctx, `SELECT MIN(seq), MAX(seq) FROM ws_log`).Scan(&lo, &hi)
	_ = s.db.QueryRowContext(ctx, `SELECT seq FROM sqlite_sequence WHERE name = 'ws_log'`).Scan(&top)
	return lo.Int64, hi.Int64, top
}

// PruneLog drops events older than beforeMS.
func (s *Store) PruneLog(ctx context.Context, beforeMS int64) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM ws_log WHERE ts_ms < ?`, beforeMS)
	return err
}

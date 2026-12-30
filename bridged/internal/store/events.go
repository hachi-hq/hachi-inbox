package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"github.com/hachi-hq/hachi-inbox/bridged/internal/ids"
)

// Event is one timeline message (a part of a network message), as the API shows it.
type Event struct {
	RowID      int64
	ID         string
	RoomID     string
	Sender     string
	SortKey    int64
	TSMS       int64
	Type       string // Beeper message type: TEXT, IMAGE, ...
	Text       string
	Content    string // the Matrix content JSON
	ReplyTo    string
	NetMsgID   string
	NetPartID  string
	EditedMS   int64
	Deleted    bool
	Hidden     bool
	IsSender   bool
	MentionsMe bool
	// ByDate: one that came now with an old date goes where its date belongs, not to the new end (not kept: insertEventTx).
	ByDate bool

	// Only for messages sent through the API: PENDING, SUCCESS, FAIL_RETRIABLE, FAIL_PERMANENT.
	SendStatus  string
	SendReason  string
	SendMessage string
	SendMS      int64
}

// lateMS is how much older than the chat's newest a ByDate message is to count as late. Less, and the order they came in
// stands: the owner's own are stamped by a clock of theirs, which may be some minutes off.
const lateMS = 10 * 60_000

// Notice is the Type of a line of the chat itself (a call, a timer turned on): nobody's message.
const Notice = "NOTICE"

var eventColNames = []string{"rowid", "event_id", "room_id", "sender", "sort_key", "ts_ms", "type", "text", "content", "reply_to", "net_msg_id", "net_part_id",
	"edited_ms", "deleted", "hidden", "is_sender", "mentions_me", "send_status", "send_reason", "send_message", "send_ms"}

var eventCols = eventColsOf("")

func eventColsOf(prefix string) string {
	out := make([]string, len(eventColNames))
	for i, c := range eventColNames {
		out[i] = prefix + c
	}
	return strings.Join(out, ", ")
}

func scanEvent(sc scanner) (*Event, error) {
	var e Event
	err := sc.Scan(&e.RowID, &e.ID, &e.RoomID, &e.Sender, &e.SortKey, &e.TSMS, &e.Type, &e.Text, &e.Content, &e.ReplyTo, &e.NetMsgID, &e.NetPartID,
		&e.EditedMS, &e.Deleted, &e.Hidden, &e.IsSender, &e.MentionsMe, &e.SendStatus, &e.SendReason, &e.SendMessage, &e.SendMS)
	if err != nil {
		return nil, err
	}
	return &e, nil
}

type execQuerier interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// InsertEvents adds timeline events in one transaction. Events whose ID exists are skipped
// (backfill and live sync may both deliver a message). markReadUpTo moves the read marker past
// every inserted event (backfill of read history). Returns the IDs inserted.
//
// A backfill batch is history: each event gets the next free sort key at its millisecond, so it
// lands where its timestamp says. A live event (not backfill) lands after everything already in
// the room, as Matrix's stream order does: networks stamp in whole seconds (WhatsApp) and clocks
// skew, so a reply in the same second as our own send must still sort after it, and so count as
// unread past the read marker our send moved.
//
// A live message always moves the chat's last activity forward, by a millisecond at least: that alone is what makes it
// newer than any read mark, whatever the clocks of the network, its sender and the page say. A line of the chat itself
// (NOTICE) moves it only in a chat with nothing else, and is never unread.
//
// A backfill batch reports only the chat change, not every message: a first WhatsApp sync writes
// hundreds of thousands of old messages, and a client re-reads a chat whose lastActivity or unread
// count moved anyway.
func (s *Store) InsertEvents(ctx context.Context, evts []*Event, markReadUpTo, backfill bool) ([]string, error) {
	if len(evts) == 0 {
		return nil, nil
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var inserted []string
	maxSort := map[string]int64{}
	for _, e := range evts {
		ok, err := s.insertEventTx(ctx, tx, e, backfill)
		if err != nil {
			return nil, err
		}
		if ok {
			inserted = append(inserted, e.ID)
			if (markReadUpTo || e.IsSender && e.Type != Notice) && e.SortKey > maxSort[e.RoomID] {
				maxSort[e.RoomID] = e.SortKey
			}
		}
	}
	for room, key := range maxSort {
		if _, err = tx.ExecContext(ctx, `UPDATE inbox_state SET last_read_sort = max(last_read_sort, ?) WHERE room_id = ?`, key, room); err != nil {
			return nil, err
		}
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	byRoom := map[string][]string{}
	var order []string
	for _, e := range evts {
		if !contains(inserted, e.ID) {
			continue
		}
		if _, seen := byRoom[e.RoomID]; !seen {
			order = append(order, e.RoomID)
		}
		byRoom[e.RoomID] = append(byRoom[e.RoomID], e.ID)
	}
	for _, room := range order {
		if !backfill {
			s.emit(Change{Kind: MessageUpserted, ChatID: room, MessageIDs: s.withParts(ctx, room, evts, byRoom[room])})
		}
		s.emit(Change{Kind: ChatUpserted, ChatID: room})
	}
	return inserted, nil
}

// withParts adds the parts that came before to the new ones of the same network message: they are a group now (Groups).
func (s *Store) withParts(ctx context.Context, roomID string, evts []*Event, ids []string) []string {
	for _, e := range evts {
		if e.RoomID != roomID || e.NetMsgID == "" {
			continue
		}
		rows, err := s.db.QueryContext(ctx, `SELECT event_id FROM events WHERE room_id = ? AND net_msg_id = ? AND hidden = 0`, roomID, e.NetMsgID)
		if err != nil {
			continue
		}
		for rows.Next() {
			var id string
			if rows.Scan(&id) == nil && !contains(ids, id) {
				ids = append(ids, id)
			}
		}
		_ = rows.Close()
	}
	return ids
}

// Groups says which network messages of evts, all of one room, have more than one part to show.
func (s *Store) Groups(ctx context.Context, roomID string, evts []*Event) (map[string]bool, error) {
	args := []any{roomID}
	for _, e := range evts {
		if e.NetMsgID != "" {
			args = append(args, e.NetMsgID)
		}
	}
	return s.which(ctx, `SELECT net_msg_id FROM events WHERE room_id = ? AND hidden = 0 AND deleted = 0
		AND net_msg_id IN (`+placeholders(len(args)-1)+`) GROUP BY net_msg_id HAVING COUNT(*) > 1`, args, len(args) > 1)
}

// which is a query's one column as a set; nothing is asked when ask is false.
func (s *Store) which(ctx context.Context, query string, args []any, ask bool) (map[string]bool, error) {
	if !ask {
		return nil, nil
	}
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}

// InsertEvent adds one live event (see InsertEvents). Reports whether it was new.
func (s *Store) InsertEvent(ctx context.Context, e *Event) (bool, error) {
	got, err := s.InsertEvents(ctx, []*Event{e}, false, false)
	return len(got) == 1, err
}

func (s *Store) insertEventTx(ctx context.Context, tx execQuerier, e *Event, backfill bool) (bool, error) {
	var exists int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM events WHERE event_id = ?`, e.ID).Scan(&exists); err != nil {
		return false, err
	}
	if exists > 0 {
		return false, nil
	}
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM rooms WHERE room_id = ?`, e.RoomID).Scan(&exists); err != nil {
		return false, err
	} else if exists == 0 {
		return false, nil
	}
	if !backfill {
		e.TSMS = min(e.TSMS, s.nowMS()) // a message that came now is not from later, whatever its sender's clock says
	}
	base := ids.SortKey(e.TSMS, 0)
	var top sql.NullInt64
	var err error
	if e.ByDate && !backfill {
		if err = tx.QueryRowContext(ctx, `SELECT MAX(sort_key) FROM events WHERE room_id = ?`, e.RoomID).Scan(&top); err != nil {
			return false, err
		}
		backfill = top.Valid && ids.SortKeyTS(top.Int64)-e.TSMS > lateMS
	}
	if backfill {
		err = tx.QueryRowContext(ctx, `SELECT MAX(sort_key) FROM events WHERE room_id = ? AND sort_key >= ? AND sort_key < ?`,
			e.RoomID, base, base+(1<<ids.CounterBits)).Scan(&top)
	} else {
		err = tx.QueryRowContext(ctx, `SELECT MAX(sort_key) FROM events WHERE room_id = ?`, e.RoomID).Scan(&top)
	}
	if err != nil {
		return false, err
	}
	e.SortKey = base
	if top.Valid && top.Int64 >= base {
		e.SortKey = top.Int64 + 1
	}
	if e.Content == "" {
		e.Content = "{}"
	}
	s.noteWritten(e.Sender, e.Content)
	res, err := tx.ExecContext(ctx, `INSERT INTO events (event_id, room_id, sender, sort_key, ts_ms, type, text, content, reply_to, net_msg_id, net_part_id,
			edited_ms, deleted, hidden, is_sender, mentions_me, send_status, send_reason, send_message, send_ms)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		e.ID, e.RoomID, e.Sender, e.SortKey, e.TSMS, e.Type, e.Text, e.Content, e.ReplyTo, e.NetMsgID, e.NetPartID,
		e.EditedMS, boolInt(e.Deleted), boolInt(e.Hidden), boolInt(e.IsSender), boolInt(e.MentionsMe), e.SendStatus, e.SendReason, e.SendMessage, e.SendMS)
	if err != nil {
		return false, err
	}
	e.RowID, _ = res.LastInsertId()
	if e.Text != "" && !e.Hidden && !e.Deleted {
		if _, err = tx.ExecContext(ctx, `INSERT INTO messages_fts (rowid, text) VALUES (?, ?)`, e.RowID, e.Text); err != nil {
			return false, err
		}
	}
	if !e.Hidden {
		activity := `UPDATE rooms SET last_activity_ms = max(last_activity_ms + 1, ?) WHERE room_id = ?`
		if e.Type == Notice {
			activity = `UPDATE rooms SET last_activity_ms = ? WHERE room_id = ? AND last_activity_ms = 0`
		} else if backfill {
			activity = `UPDATE rooms SET last_activity_ms = max(last_activity_ms, ?) WHERE room_id = ?`
		}
		if _, err = tx.ExecContext(ctx, activity, e.TSMS, e.RoomID); err != nil {
			return false, err
		}
	}
	return true, nil
}

// HasEvents says whether a room has any timeline event (hidden ones too).
func (s *Store) HasEvents(ctx context.Context, roomID string) (bool, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM events WHERE room_id = ?)`, roomID).Scan(&n)
	return n == 1, err
}

// GetEvent reads one event. ErrNotFound when unknown.
func (s *Store) GetEvent(ctx context.Context, eventID string) (*Event, error) {
	e, err := scanEvent(s.db.QueryRowContext(ctx, "SELECT "+eventCols+" FROM events WHERE event_id = ?", eventID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return e, err
}

// EventByNetID finds the first part of a network message in a room.
func (s *Store) EventByNetID(ctx context.Context, roomID, netMsgID string) (*Event, error) {
	e, err := scanEvent(s.db.QueryRowContext(ctx, "SELECT "+eventCols+" FROM events WHERE room_id = ? AND net_msg_id = ? ORDER BY net_part_id LIMIT 1", roomID, netMsgID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return e, err
}

// SetNetID records which network message a locally sent event became.
func (s *Store) SetNetID(ctx context.Context, eventID, netMsgID, netPartID string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE events SET net_msg_id = ?, net_part_id = ? WHERE event_id = ?`, netMsgID, netPartID, eventID)
	return err
}

// DropReply takes the quote off a message that went without it.
func (s *Store) DropReply(ctx context.Context, eventID string) error {
	e, err := s.GetEvent(ctx, eventID)
	if err != nil {
		return err
	}
	if _, err = s.db.ExecContext(ctx, `UPDATE events SET reply_to = '', content = json_remove(content, '$."m.relates_to"') WHERE event_id = ?`, eventID); err != nil {
		return err
	}
	s.emit(Change{Kind: MessageUpserted, ChatID: e.RoomID, MessageIDs: []string{eventID}})
	return nil
}

// EditEvent replaces an event's text and content (a network edit, at editedMS; 0 keeps the edited
// time as it was: a change the owner does not see as an edit, such as a share's media fetched whole).
func (s *Store) EditEvent(ctx context.Context, eventID, text, content, typ string, editedMS int64) error {
	s.writeMu.Lock()
	e, err := s.GetEvent(ctx, eventID)
	if err != nil {
		s.writeMu.Unlock()
		return err
	}
	if typ == "" {
		typ = e.Type
	}
	s.noteWritten(e.Sender, content)
	_, err = s.db.ExecContext(ctx, `UPDATE events SET text = ?, content = ?, type = ?, edited_ms = CASE WHEN ? > 0 THEN ? ELSE edited_ms END WHERE rowid = ?`, text, content, typ, editedMS, editedMS, e.RowID)
	if err == nil {
		_, err = s.db.ExecContext(ctx, `DELETE FROM messages_fts WHERE rowid = ?`, e.RowID)
	}
	if err == nil && text != "" && !e.Hidden && !e.Deleted {
		_, err = s.db.ExecContext(ctx, `INSERT INTO messages_fts (rowid, text) VALUES (?, ?)`, e.RowID, text)
	}
	s.writeMu.Unlock()
	if err != nil {
		return err
	}
	s.emit(Change{Kind: MessageUpserted, ChatID: e.RoomID, MessageIDs: []string{eventID}})
	s.emit(Change{Kind: ChatUpserted, ChatID: e.RoomID})
	return nil
}

// RedactEvent marks an event deleted and drops its text (a network unsend).
func (s *Store) RedactEvent(ctx context.Context, eventID string) error {
	s.writeMu.Lock()
	e, err := s.GetEvent(ctx, eventID)
	if err != nil {
		s.writeMu.Unlock()
		return err
	}
	_, err = s.db.ExecContext(ctx, `UPDATE events SET deleted = 1, text = '', content = '{}' WHERE rowid = ?`, e.RowID)
	if err == nil {
		_, err = s.db.ExecContext(ctx, `DELETE FROM messages_fts WHERE rowid = ?`, e.RowID)
	}
	if err == nil {
		_, err = s.db.ExecContext(ctx, `DELETE FROM reactions WHERE target_id = ?`, eventID)
	}
	s.writeMu.Unlock()
	if err != nil {
		return err
	}
	s.emit(Change{Kind: MessageUpserted, ChatID: e.RoomID, MessageIDs: []string{eventID}})
	s.emit(Change{Kind: ChatUpserted, ChatID: e.RoomID})
	return nil
}

// HideEvent takes an event out of its room's timeline and search (hidden), and tells clients it is gone
// (message.deleted): a copy of a message that turned out to be another event's (task #544). Hiding one already hidden
// tells clients again.
func (s *Store) HideEvent(ctx context.Context, eventID string) error {
	s.writeMu.Lock()
	e, err := s.GetEvent(ctx, eventID)
	if err != nil {
		s.writeMu.Unlock()
		return err
	}
	_, err = s.db.ExecContext(ctx, `UPDATE events SET hidden = 1 WHERE rowid = ?`, e.RowID)
	if err == nil {
		_, err = s.db.ExecContext(ctx, `DELETE FROM messages_fts WHERE rowid = ?`, e.RowID)
	}
	s.writeMu.Unlock()
	if err != nil {
		return err
	}
	s.emit(Change{Kind: MessageDeleted, ChatID: e.RoomID, MessageIDs: []string{eventID}})
	s.emit(Change{Kind: ChatUpserted, ChatID: e.RoomID})
	return nil
}

// SetSendStatus records how a message sent through the API is doing.
func (s *Store) SetSendStatus(ctx context.Context, eventID, status, reason, message string) error {
	res, err := s.db.ExecContext(ctx, `UPDATE events SET send_status = ?, send_reason = ?, send_message = ?, send_ms = ?
		WHERE event_id = ? AND (send_status IS NOT ? OR send_reason IS NOT ?)`, status, reason, message, s.nowMS(), eventID, status, reason)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n > 0 {
		var room string
		_ = s.db.QueryRowContext(ctx, `SELECT room_id FROM events WHERE event_id = ?`, eventID).Scan(&room)
		s.emit(Change{Kind: MessageUpserted, ChatID: room, MessageIDs: []string{eventID}})
	}
	return nil
}

// ListEvents pages a room's events by sort key, oldest first in the result. With no cursor it is
// the newest page; before/after are relative to the cursor's sort key.
func (s *Store) ListEvents(ctx context.Context, roomID string, cursor *int64, after bool, limit int, includeHidden bool) ([]*Event, bool, error) {
	where := "room_id = ?"
	args := []any{roomID}
	if !includeHidden {
		where += " AND hidden = 0"
	}
	order := "sort_key DESC"
	if cursor != nil {
		if after {
			where += " AND sort_key > ?"
			order = "sort_key ASC"
		} else {
			where += " AND sort_key < ?"
		}
		args = append(args, *cursor)
	}
	args = append(args, limit+1)
	// One of six texts (hidden or not; no cursor, before it, after it).
	rows, err := s.read(ctx, "SELECT "+eventCols+" FROM events WHERE "+where+" ORDER BY "+order+" LIMIT ?", args...)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	var out []*Event
	for rows.Next() {
		e, err := scanEvent(rows)
		if err != nil {
			return nil, false, err
		}
		out = append(out, e)
	}
	if err = rows.Err(); err != nil {
		return nil, false, err
	}
	hasMore := len(out) > limit
	if hasMore {
		out = out[:limit]
	}
	if order == "sort_key DESC" {
		for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
			out[i], out[j] = out[j], out[i]
		}
	}
	return out, hasMore, nil
}

// LastEvent is the newest visible event of a room (the chat preview), or nil.
func (s *Store) LastEvent(ctx context.Context, roomID string) (*Event, error) {
	e, err := scanEvent(s.readRow(ctx, "SELECT "+eventCols+" FROM events WHERE room_id = ? AND hidden = 0 ORDER BY sort_key DESC LIMIT 1", roomID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return e, err
}

// LastEventFrom is the newest visible event of a room not sent by us, or nil (the read receipt target).
func (s *Store) LastEventFrom(ctx context.Context, roomID string, others bool) (*Event, error) {
	q := "SELECT " + eventCols + " FROM events WHERE room_id = ? AND hidden = 0"
	if others {
		q += " AND is_sender = 0"
	}
	e, err := scanEvent(s.db.QueryRowContext(ctx, q+" ORDER BY sort_key DESC LIMIT 1", roomID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return e, err
}

// SearchQuery filters /v1/messages/search. Zero values mean "no filter".
type SearchQuery struct {
	Query              string
	RoomIDs            []string
	AccountIDs         []string
	Sender             string // "me", "others" or a sender ID
	DateAfter          int64
	DateBefore         int64
	ChatType           string // single, group
	ExcludeLowPriority bool
	ExcludeMuted       bool
	MediaTypes         []string // any, image, video, link, file
	// Cursor: newest first by timestamp, ties by chat then event ID.
	Cursor *Cursor
	After  bool
	Limit  int
}

// SearchKey is the tie-break ID of an event in search order.
func SearchKey(e *Event) string { return e.RoomID + "\x00" + e.ID }

// SearchEvents finds visible, not deleted messages.
func (s *Store) SearchEvents(ctx context.Context, q SearchQuery) ([]*Event, bool, error) {
	where := []string{"e.hidden = 0", "e.deleted = 0", "r.is_space = 0"}
	var args []any
	if words := Words(q.Query); len(words) > 0 {
		long, short := splitWords(words)
		if len(long) > 0 {
			where = append(where, "e.rowid IN (SELECT rowid FROM messages_fts WHERE messages_fts MATCH ?)")
			args = append(args, matchExpr(long))
		}
		for _, w := range short {
			where = append(where, "instr(lower(e.text), ?) > 0")
			args = append(args, strings.ToLower(w))
		}
	}
	if len(q.RoomIDs) > 0 {
		where = append(where, "e.room_id IN ("+placeholders(len(q.RoomIDs))+")")
		args = append(args, anySlice(q.RoomIDs)...)
	}
	if len(q.AccountIDs) > 0 {
		where = append(where, "(r.bridge_id || '_' || r.receiver) IN ("+placeholders(len(q.AccountIDs))+")")
		args = append(args, anySlice(q.AccountIDs)...)
	}
	switch q.Sender {
	case "":
	case "me":
		where = append(where, "e.is_sender = 1")
	case "others":
		where = append(where, "e.is_sender = 0")
	default:
		where = append(where, "e.sender = ?")
		args = append(args, q.Sender)
	}
	if q.DateAfter > 0 {
		where = append(where, "e.ts_ms > ?")
		args = append(args, q.DateAfter)
	}
	if q.DateBefore > 0 {
		where = append(where, "e.ts_ms < ?")
		args = append(args, q.DateBefore)
	}
	switch q.ChatType {
	case "single":
		where = append(where, "r.is_dm = 1")
	case "group":
		where = append(where, "r.is_dm = 0")
	}
	if q.ExcludeLowPriority {
		where = append(where, "i.low_priority = 0")
	}
	if q.ExcludeMuted {
		where = append(where, "i.muted_until_ms <= ?")
		args = append(args, s.nowMS())
	}
	if len(q.MediaTypes) > 0 {
		var any []string
		for _, t := range q.MediaTypes {
			switch t {
			case "any":
				any = append(any, "e.type IN ('IMAGE', 'VIDEO', 'FILE', 'AUDIO', 'VOICE', 'STICKER')", "e.text LIKE '%http://%'", "e.text LIKE '%https://%'")
			case "image":
				any = append(any, "e.type IN ('IMAGE', 'STICKER')")
			case "video":
				any = append(any, "e.type = 'VIDEO'")
			case "file":
				any = append(any, "e.type IN ('FILE', 'AUDIO', 'VOICE')")
			case "link":
				any = append(any, "e.text LIKE '%http://%'", "e.text LIKE '%https://%'")
			}
		}
		if len(any) > 0 {
			where = append(where, "("+strings.Join(any, " OR ")+")")
		}
	}
	order := "e.ts_ms DESC, e.room_id ASC, e.event_id ASC"
	if q.Cursor != nil {
		room, evt, _ := strings.Cut(q.Cursor.ID, "\x00")
		if q.After {
			where = append(where, "(e.ts_ms > ? OR (e.ts_ms = ? AND (e.room_id < ? OR (e.room_id = ? AND e.event_id < ?))))")
			order = "e.ts_ms ASC, e.room_id DESC, e.event_id DESC"
		} else {
			where = append(where, "(e.ts_ms < ? OR (e.ts_ms = ? AND (e.room_id > ? OR (e.room_id = ? AND e.event_id > ?))))")
		}
		args = append(args, q.Cursor.T, q.Cursor.T, room, room, evt)
	}
	limit := q.Limit
	if limit <= 0 {
		limit = 20
	}
	args = append(args, limit+1)
	rows, err := s.db.QueryContext(ctx, "SELECT "+eventColsOf("e.")+` FROM events e JOIN rooms r ON r.room_id = e.room_id JOIN inbox_state i ON i.room_id = e.room_id
		WHERE `+strings.Join(where, " AND ")+" ORDER BY "+order+" LIMIT ?", args...)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	var out []*Event
	for rows.Next() {
		e, err := scanEvent(rows)
		if err != nil {
			return nil, false, err
		}
		out = append(out, e)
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

func contains(ss []string, v string) bool {
	for _, s := range ss {
		if s == v {
			return true
		}
	}
	return false
}

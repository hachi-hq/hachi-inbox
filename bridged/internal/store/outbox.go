package store

import (
	"context"
	"database/sql"
	"errors"
)

// What a message sent from Hachi is at. Only a waiting one goes to the network by itself.
const (
	OutboxWaiting = "waiting" // nothing of it left the machine
	OutboxPending = "pending" // handed to the network, no answer yet
	OutboxSent    = "sent"    // the network took it
	OutboxRefused = "refused" // the network did not take it
	OutboxUnknown = "unknown" // it may have gone: only a person sends it again
)

// ReasonUnknownOutcome is the reason of every unknown send, and of nothing else.
const ReasonUnknownOutcome = "UNKNOWN_OUTCOME"

// outboxState reads those five from a row: the table says failed for refused and unknown, and the reason tells them apart.
const outboxState = `CASE WHEN state <> 'failed' THEN state WHEN reason = '` + ReasonUnknownOutcome + `' THEN 'unknown' ELSE 'refused' END`

// sendStatuses: the message's send status (Beeper's words) in each state.
var sendStatuses = map[string]string{OutboxWaiting: "PENDING", OutboxPending: "PENDING", OutboxSent: "SUCCESS",
	OutboxRefused: "FAIL_PERMANENT", OutboxUnknown: "FAIL_RETRIABLE"}

// reasonUnsupported (event.MessageStatusUnsupported) is a refusal whatever the status with it said: nothing was sent.
const reasonUnsupported = "com.beeper.unsupported_event"

// upgradeOutbox gives the rows of older binaries today's meaning, at every start: both of their failures nobody was sure
// of are unknown, and what the network cannot carry was refused.
var upgradeOutbox = []string{
	`UPDATE events SET send_status = 'FAIL_PERMANENT' WHERE send_status = 'FAIL_RETRIABLE' AND send_reason = '` + reasonUnsupported + `'
		AND event_id IN (SELECT event_id FROM outbox WHERE state = 'failed' AND reason = '` + reasonUnsupported + `')`,
	`UPDATE outbox SET reason = '` + ReasonUnknownOutcome + `' WHERE state = 'failed' AND reason <> '` + ReasonUnknownOutcome + `'
		AND EXISTS (SELECT 1 FROM events e WHERE e.event_id = outbox.event_id AND e.send_status = 'FAIL_RETRIABLE')`,
	`UPDATE events SET send_status = 'FAIL_RETRIABLE', send_reason = '` + ReasonUnknownOutcome + `'
		WHERE event_id IN (SELECT event_id FROM outbox WHERE state = 'failed' AND reason = '` + ReasonUnknownOutcome + `')
		AND (send_status <> 'FAIL_RETRIABLE' OR send_reason <> '` + ReasonUnknownOutcome + `')`,
}

// OutboxEntry is one message sent from Hachi.
type OutboxEntry struct {
	EventID string
	RoomID  string
	IdemKey string
	// Hash is of what the caller asked to send ("": a row older than the column).
	Hash string
	// RetryKey is the idempotency key of the last retry.
	RetryKey  string
	State     string
	Reason    string
	Message   string
	CreatedMS int64
	// Event is the message itself, for AddOutbox alone.
	Event *Event
}

// ErrDuplicate is an outbox insert whose idempotency key was used in the room before.
var ErrDuplicate = errors.New("duplicate idempotency key")

// AddOutbox records sends, waiting, with their messages: all or none.
func (s *Store) AddOutbox(ctx context.Context, sends ...OutboxEntry) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := s.nowMS()
	for _, o := range sends {
		if o.IdemKey != "" {
			var used bool
			if err = tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM outbox WHERE room_id = ? AND idem_key = ?)`, o.RoomID, o.IdemKey).Scan(&used); err != nil {
				return err
			} else if used {
				return ErrDuplicate
			}
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO outbox (event_id, room_id, idem_key, content_hash, state, created_ms, updated_ms) VALUES (?, ?, ?, ?, ?, ?, ?)`,
			o.EventID, o.RoomID, o.IdemKey, o.Hash, OutboxWaiting, now, now); err != nil {
			return err
		}
		o.Event.SendStatus, o.Event.SendMS = sendStatuses[OutboxWaiting], now
		if ok, err := s.insertEventTx(ctx, tx, o.Event, false); err != nil {
			return err
		} else if !ok {
			return ErrNotFound // the chat is gone
		}
		if _, err = tx.ExecContext(ctx, `UPDATE inbox_state SET last_read_sort = max(last_read_sort, ?) WHERE room_id = ?`, o.Event.SortKey, o.RoomID); err != nil {
			return err
		}
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	for _, o := range sends {
		s.emit(Change{Kind: MessageUpserted, ChatID: o.RoomID, MessageIDs: []string{o.EventID}})
		s.emit(Change{Kind: ChatUpserted, ChatID: o.RoomID})
	}
	return nil
}

// OutboxByKey finds a send by its idempotency key.
func (s *Store) OutboxByKey(ctx context.Context, roomID, key string) (*OutboxEntry, error) {
	return s.outbox(ctx, `room_id = ? AND idem_key = ?`, roomID, key)
}

// OutboxByEvent finds a send by its event ID.
func (s *Store) OutboxByEvent(ctx context.Context, eventID string) (*OutboxEntry, error) {
	return s.outbox(ctx, `event_id = ?`, eventID)
}

// NextOutbox is the chat's oldest waiting send. ErrNotFound when none waits.
func (s *Store) NextOutbox(ctx context.Context, roomID string) (*OutboxEntry, error) {
	return s.outbox(ctx, `state = 'waiting' AND room_id = ? AND EXISTS (SELECT 1 FROM events e WHERE e.event_id = outbox.event_id) ORDER BY created_ms, rowid`, roomID)
}

func (s *Store) outbox(ctx context.Context, where string, args ...any) (*OutboxEntry, error) {
	list, err := s.outboxList(ctx, where+` LIMIT 1`, args...)
	if err != nil {
		return nil, err
	} else if len(list) == 0 {
		return nil, ErrNotFound
	}
	return &list[0], nil
}

// OutboxIn lists the sends in a state, oldest first.
func (s *Store) OutboxIn(ctx context.Context, state string) ([]OutboxEntry, error) {
	return s.outboxList(ctx, `(`+outboxState+`) = ? ORDER BY created_ms, rowid`, state)
}

func (s *Store) outboxList(ctx context.Context, where string, args ...any) ([]OutboxEntry, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT event_id, room_id, idem_key, content_hash, retry_key, `+outboxState+`, reason, message, created_ms FROM outbox WHERE `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []OutboxEntry
	for rows.Next() {
		var o OutboxEntry
		if err = rows.Scan(&o.EventID, &o.RoomID, &o.IdemKey, &o.Hash, &o.RetryKey, &o.State, &o.Reason, &o.Message, &o.CreatedMS); err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

// Waiting says which of evts wait because their app is not connected (the sender's word: a reason to wait).
func (s *Store) Waiting(ctx context.Context, evts []*Event) (map[string]bool, error) {
	var args []any
	for _, e := range evts {
		if e.SendStatus == sendStatuses[OutboxWaiting] {
			args = append(args, e.ID)
		}
	}
	return s.which(ctx, `SELECT event_id FROM outbox WHERE state = 'waiting' AND reason <> '' AND event_id IN (`+placeholders(len(args))+`)`, args, len(args) > 0)
}

// moveHook runs inside MoveOutbox's transaction, between its two writes (tests only).
var moveHook func(eventID, state string)

// MoveOutbox moves a send from one of the states in from to o.State, with its reason and message (and RetryKey, when
// it has one), and its message's send status with it, in one transaction. One that goes from failed to waiting starts
// its wait anew. Reports whether it moved.
func (s *Store) MoveOutbox(ctx context.Context, o OutboxEntry, from ...string) (bool, error) {
	state, now := o.State, s.nowMS()
	switch state {
	case OutboxUnknown:
		state, o.Reason = "failed", ReasonUnknownOutcome
	case OutboxRefused:
		state = "failed"
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	var room string // where the message is to be read again; "": it is as it was, or gone
	waits := state == OutboxWaiting && o.Reason != ""
	if err = tx.QueryRowContext(ctx, `SELECT room_id FROM outbox WHERE event_id = ? AND (state = 'waiting' AND reason <> '') <> ?`, o.EventID, waits).Scan(&room); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	args := append([]any{state, o.Reason, o.Message, now, o.RetryKey, o.RetryKey, state, now, o.EventID}, anySlice(from)...)
	res, err := tx.ExecContext(ctx, `UPDATE outbox SET state = ?, reason = ?, message = ?, updated_ms = ?,
			retry_key = CASE WHEN ? <> '' THEN ? ELSE retry_key END,
			created_ms = CASE WHEN state = 'failed' AND ? = 'waiting' THEN ? ELSE created_ms END
		WHERE event_id = ? AND (`+outboxState+`) IN (`+placeholders(len(from))+`)`, args...)
	if err != nil {
		return false, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return false, nil
	}
	if moveHook != nil {
		moveHook(o.EventID, o.State)
	}
	status := sendStatuses[o.State]
	if status == "PENDING" { // why it waits is the outbox's own; the message only says it is on its way
		o.Reason, o.Message = "", ""
	}
	if err = tx.QueryRowContext(ctx, `UPDATE events SET send_status = ?, send_reason = ?, send_message = ?, send_ms = ?
		WHERE event_id = ? AND (send_status <> ? OR send_reason <> ?) RETURNING room_id`,
		status, o.Reason, o.Message, now, o.EventID, status, o.Reason).Scan(&room); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	if err = tx.Commit(); err != nil {
		return false, err
	}
	if room != "" {
		s.emit(Change{Kind: MessageUpserted, ChatID: room, MessageIDs: []string{o.EventID}})
	}
	return true, nil
}

// DropQuote takes the quote off a message not sent yet; content is its content without it.
func (s *Store) DropQuote(ctx context.Context, roomID, eventID, content string) error {
	if _, err := s.db.ExecContext(ctx, `UPDATE events SET reply_to = '', content = ? WHERE event_id = ?`, content, eventID); err != nil {
		return err
	}
	s.emit(Change{Kind: MessageUpserted, ChatID: roomID, MessageIDs: []string{eventID}})
	return nil
}

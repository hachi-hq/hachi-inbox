package store

import (
	"context"
	"database/sql"
	"errors"
)

// Receipt is how far one other person has read a room: up to SortKey, at TSMS (0: unknown).
type Receipt struct {
	UserID  string
	SortKey int64
	TSMS    int64
}

// MaxReceiptAnnounce is how many of the owner's messages one receipt announces as changed: the
// newest of those it newly covers (a first read of a long chat would otherwise re-send all of them).
const MaxReceiptAnnounce = 50

// SetReceipt records that userID (someone other than the owner) read roomID up to sortKey at tsMS.
// A receipt only moves forward; an older or equal one is ignored. Reports whether it moved. When it
// moves, the owner's messages it newly covers (the newest MaxReceiptAnnounce) are reported changed,
// since their `seen` did. Unknown rooms are ignored.
func (s *Store) SetReceipt(ctx context.Context, roomID, userID string, sortKey, tsMS int64) (bool, error) {
	if sortKey <= 0 {
		return false, nil
	}
	if tsMS < 0 {
		tsMS = 0
	}
	s.writeMu.Lock()
	var prev int64
	err := s.db.QueryRowContext(ctx, `SELECT sort_key FROM receipts WHERE room_id = ? AND user_id = ?`, roomID, userID).Scan(&prev)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	if err != nil || sortKey <= prev {
		s.writeMu.Unlock()
		return false, err
	}
	res, err := s.db.ExecContext(ctx, `INSERT INTO receipts (room_id, user_id, sort_key, ts_ms) SELECT ?, ?, ?, ? WHERE EXISTS (SELECT 1 FROM rooms WHERE room_id = ?)
		ON CONFLICT (room_id, user_id) DO UPDATE SET sort_key = excluded.sort_key, ts_ms = excluded.ts_ms`, roomID, userID, sortKey, tsMS, roomID)
	var own []string
	if err == nil {
		if n, _ := res.RowsAffected(); n == 0 {
			s.writeMu.Unlock()
			return false, nil
		}
		own, err = queryStrings(ctx, s.db, `SELECT event_id FROM events WHERE room_id = ? AND is_sender = 1 AND hidden = 0 AND sort_key > ? AND sort_key <= ?
			ORDER BY sort_key DESC LIMIT ?`, roomID, prev, sortKey, MaxReceiptAnnounce)
	}
	s.writeMu.Unlock()
	if err != nil {
		return false, err
	}
	if len(own) > 0 {
		for i, j := 0, len(own)-1; i < j; i, j = i+1, j-1 {
			own[i], own[j] = own[j], own[i]
		}
		s.emit(Change{Kind: MessageUpserted, ChatID: roomID, MessageIDs: own})
	}
	return true, nil
}

// Receipts lists the receipts of a room that cover sortKey minSort or later, newest first.
func (s *Store) Receipts(ctx context.Context, roomID string, minSort int64) ([]Receipt, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT user_id, sort_key, ts_ms FROM receipts WHERE room_id = ? AND sort_key >= ? ORDER BY sort_key DESC, user_id`, roomID, minSort)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Receipt
	for rows.Next() {
		var r Receipt
		if err = rows.Scan(&r.UserID, &r.SortKey, &r.TSMS); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

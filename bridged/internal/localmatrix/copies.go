package localmatrix

// Task #544 (X only so far): X can deliver the echo of a send twice, first without the send's request ID (bridged as
// a message of its own) and then with it. Once the second delivery proves which send the message is, the X connector
// points X's message at the send and hides the first copy here.

import (
	"context"
	"errors"

	"maunium.net/go/mautrix/id"

	"github.com/hachi-hq/hachi-inbox/bridged/internal/store"
)

// ErrNotBridgedCopy: the event is not one the bridge put in the room as the owner's message.
var ErrNotBridgedCopy = errors.New("not a bridged copy of the owner's message")

// BridgedCopy reports whether eventID is the owner's message in roomID that the bridge put there from the network:
// never one the owner sent through Hachi (it has an outbox entry), someone else's, or another room's.
func (m *Matrix) BridgedCopy(ctx context.Context, roomID id.RoomID, eventID id.EventID) (bool, error) {
	e, err := m.Store.GetEvent(ctx, string(eventID))
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	if e.RoomID != string(roomID) || !e.IsSender {
		return false, nil
	}
	if _, err = m.Store.OutboxByEvent(ctx, string(eventID)); err == nil {
		return false, nil
	} else if !errors.Is(err, store.ErrNotFound) {
		return false, err
	}
	return true, nil
}

// HideBridgedCopy takes a bridged copy (BridgedCopy) out of the timeline; clients drop it (message.deleted). Anything
// else is refused with ErrNotBridgedCopy.
func (m *Matrix) HideBridgedCopy(ctx context.Context, roomID id.RoomID, eventID id.EventID) error {
	ok, err := m.BridgedCopy(ctx, roomID, eventID)
	if err != nil {
		return err
	} else if !ok {
		return ErrNotBridgedCopy
	}
	return m.Store.HideEvent(ctx, string(eventID))
}

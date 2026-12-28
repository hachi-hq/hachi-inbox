package localmatrix

import (
	"context"
	"errors"
	"testing"

	"maunium.net/go/mautrix/id"

	"github.com/hachi-hq/hachi-inbox/bridged/internal/store"
)

// Task #544: only the owner's message the bridge put in the room from the network is a copy that may be hidden; never a
// send through Hachi (it has an outbox entry), someone else's message, another room's, or one that is not there.
func TestBridgedCopy(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	m := New("local-twitter", "twitter", st, t.TempDir(), Hooks{})
	for _, r := range []string{"!a", "!b"} {
		if _, err = st.CreateRoom(ctx, store.Room{ID: r, BridgeID: "local-twitter"}); err != nil {
			t.Fatal(err)
		}
	}
	add := func(id, room string, mine bool) {
		if _, err := st.InsertEvent(ctx, &store.Event{ID: id, RoomID: room, Sender: "@x:hachi.local", TSMS: 1, Type: "TEXT", Text: "sample reply", IsSender: mine}); err != nil {
			t.Fatal(err)
		}
	}
	add("$copy", "!a", true)
	add("$theirs", "!a", false)
	if err = st.AddOutbox(ctx, store.OutboxEntry{EventID: "$sent", RoomID: "!a", Event: &store.Event{ID: "$sent", RoomID: "!a", TSMS: 1, Type: "TEXT", IsSender: true}}); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		room, event string
		want        bool
	}{
		{"!a", "$copy", true},
		{"!b", "$copy", false},
		{"!a", "$theirs", false},
		{"!a", "$sent", false},
		{"!a", "$missing", false},
	} {
		if got, err := m.BridgedCopy(ctx, id.RoomID(c.room), id.EventID(c.event)); err != nil || got != c.want {
			t.Fatalf("BridgedCopy(%s, %s) = %v, %v; want %v", c.room, c.event, got, err, c.want)
		}
		err := m.HideBridgedCopy(ctx, id.RoomID(c.room), id.EventID(c.event))
		if c.want != (err == nil) || (!c.want && !errors.Is(err, ErrNotBridgedCopy)) {
			t.Fatalf("HideBridgedCopy(%s, %s): %v", c.room, c.event, err)
		}
	}
	for eventID, hidden := range map[string]bool{"$copy": true, "$theirs": false, "$sent": false} {
		if e, err := st.GetEvent(ctx, eventID); err != nil || e.Hidden != hidden {
			t.Fatalf("%s hidden: %+v %v, want %v", eventID, e, err, hidden)
		}
	}
}

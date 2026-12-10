package localmatrix

import (
	"context"
	"testing"
	"time"

	"maunium.net/go/mautrix"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/event"

	"github.com/hachi-hq/hachi-inbox/bridged/internal/store"
)

// Task #371: a network with MessageRequests keeps whether a chat is a message request from bridgev2's bridge info: in
// the room's first state (a chat made as a request) and in each UpdateBridgeInfo after (accepted). Any other network
// never has one, whatever its connector says.
func TestMessageRequestFromBridgeInfo(t *testing.T) {
	ctx := context.Background()
	for _, on := range []bool{true, false} {
		st, err := store.Open(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		m := New("local-twitter", "twitter", st, t.TempDir(), Hooks{})
		m.MessageRequests = on
		roomID := m.GenerateDeterministicRoomID(networkid.PortalKey{ID: "dm", Receiver: "l1"})
		key := "local-twitter"
		info := func(request bool) *event.BridgeEventContent {
			return &event.BridgeEventContent{BridgeBot: m.BotMXID(), Channel: event.BridgeInfoSection{ID: "dm", Receiver: "l1", MessageRequest: request}}
		}
		bot := m.BotIntent()
		_, err = bot.CreateRoom(ctx, &mautrix.ReqCreateRoom{BeeperLocalRoomID: roomID, Name: "Dan Reyes", IsDirect: true, InitialState: []*event.Event{
			{StateKey: &key, Type: event.StateHalfShotBridge, Content: event.Content{Parsed: info(true)}},
			{StateKey: &key, Type: event.StateBridge, Content: event.Content{Parsed: info(true)}},
		}})
		if err != nil {
			t.Fatal(err)
		}
		request := func() bool {
			t.Helper()
			r, err := st.GetRoom(ctx, string(roomID))
			if err != nil {
				t.Fatal(err)
			}
			return r.MessageRequest
		}
		if request() != on {
			t.Fatalf("MessageRequests %v: a chat made as a request is one: %v", on, request())
		}
		// Accepted: bridgev2 sends its bridge info again, as JSON (Raw) the way a state event can come.
		for _, typ := range []event.Type{event.StateBridge, event.StateHalfShotBridge} {
			raw := map[string]any{"bridgebot": string(m.BotMXID()), "channel": map[string]any{"id": "dm", "fi.mau.receiver": "l1"}}
			if _, err = bot.SendState(ctx, roomID, typ, key, &event.Content{Raw: raw}, time.Now()); err != nil {
				t.Fatal(err)
			}
		}
		if request() {
			t.Fatalf("MessageRequests %v: still a request once accepted", on)
		}
		// A request again (the network says so).
		if _, err = bot.SendState(ctx, roomID, event.StateBridge, key, &event.Content{Parsed: info(true)}, time.Now()); err != nil {
			t.Fatal(err)
		}
		if request() != on {
			t.Fatalf("MessageRequests %v: a request again: %v", on, request())
		}
		_ = st.Close()
	}
}

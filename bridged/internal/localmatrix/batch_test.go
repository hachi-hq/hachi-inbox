package localmatrix

import (
	"context"
	"fmt"
	"testing"

	"maunium.net/go/mautrix"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"

	"github.com/hachi-hq/hachi-inbox/bridged/internal/store"
)

func batch(m *Matrix, from, n int, sender id.UserID, startTS int64) *mautrix.ReqBeeperBatchSend {
	req := &mautrix.ReqBeeperBatchSend{Forward: true}
	for i := from; i < from+n; i++ {
		req.Events = append(req.Events, &event.Event{ID: id.EventID(fmt.Sprintf("$h%d", i)), Sender: sender, Type: event.EventMessage,
			Timestamp: startTS + int64(i)*1000, Content: event.Content{Parsed: &event.MessageEventContent{MsgType: event.MsgText, Body: fmt.Sprint("m", i)}}})
	}
	return req
}

// The first backfill of a chat bridgev2 does not mark read (mautrix-whatsapp: the chat has unread
// messages) leaves only the network's count unread, not the whole history.
func TestBatchSendUnread(t *testing.T) {
	type hist struct {
		n      int
		marked bool
		ok     bool
	}
	cases := []struct {
		name       string
		hook       *hist
		markReadBy bool
		want       int
		wantMarked bool
	}{
		{"network says 3 unread", &hist{3, false, true}, false, 3, false},
		{"network says more than the batch", &hist{500, false, true}, false, 100, false},
		{"marked unread, no count", &hist{0, true, true}, false, 0, true},
		{"network cannot tell", &hist{0, false, false}, false, 100, false},
		{"no hook", nil, false, 100, false},
		{"bridgev2 marks it read", &hist{3, false, true}, true, 0, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ctx := context.Background()
			st, err := store.Open(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer st.Close()
			m := New("local-fakenet", "fakenet", st, t.TempDir(), Hooks{})
			if c.hook != nil {
				h := *c.hook
				m.Hooks.HistoryUnread = func(ctx context.Context, portal networkid.PortalKey) (int, bool, bool) {
					if portal.ID != "grp" || portal.Receiver != "l1" {
						t.Errorf("hook asked for %+v", portal)
					}
					return h.n, h.marked, h.ok
				}
			}
			roomID := m.GenerateDeterministicRoomID(networkid.PortalKey{ID: "grp", Receiver: "l1"})
			if _, err = m.BotIntent().CreateRoom(ctx, &mautrix.ReqCreateRoom{BeeperLocalRoomID: roomID, Name: "G"}); err != nil {
				t.Fatal(err)
			}
			req := batch(m, 0, 100, m.FormatGhostMXID("bob"), 1_700_000_000_000)
			if c.markReadBy {
				req.MarkReadBy = Me
			}
			if _, err = m.BatchSend(ctx, roomID, req, nil); err != nil {
				t.Fatal(err)
			}
			r, _ := st.GetRoom(ctx, string(roomID))
			if r.Unread != c.want || r.MarkedUnread != c.wantMarked {
				t.Fatalf("unread %d marked %v, want %d %v", r.Unread, r.MarkedUnread, c.want, c.wantMarked)
			}
			// Older history fetched later (backward) is never new.
			older := batch(m, 100, 50, m.FormatGhostMXID("bob"), 1_600_000_000_000)
			older.Forward = false
			if _, err = m.BatchSend(ctx, roomID, older, nil); err != nil {
				t.Fatal(err)
			}
			if r, _ = st.GetRoom(ctx, string(roomID)); r.Unread != c.want {
				t.Fatalf("after older history: unread %d, want %d", r.Unread, c.want)
			}
		})
	}
}

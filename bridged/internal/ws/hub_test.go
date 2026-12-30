package ws

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/rs/zerolog"

	"github.com/hachi-hq/hachi-inbox/bridged/internal/store"
)

type fakeRenderer struct{}

func (fakeRenderer) ChatEntry(ctx context.Context, chatID string) (json.RawMessage, bool) {
	return json.RawMessage(`{"id":"` + chatID + `","unreadCount":1}`), true
}

func (fakeRenderer) MessageEntries(ctx context.Context, chatID string, ids []string) []json.RawMessage {
	out := make([]json.RawMessage, len(ids))
	for i, id := range ids {
		out[i] = json.RawMessage(`{"id":"` + id + `","isSender":false}`)
	}
	return out
}

func (fakeRenderer) AppState(ctx context.Context) string { return "ready" }

// TypingEntries: "!gone" is no chat; "@me" is the owner (left out).
func (fakeRenderer) TypingEntries(ctx context.Context, chatID string, users []string) ([]json.RawMessage, bool) {
	if chatID == "!gone" {
		return nil, false
	}
	out := []json.RawMessage{}
	for _, u := range users {
		if u != "@me" {
			out = append(out, json.RawMessage(`{"id":"`+u+`","name":"Name `+u+`"}`))
		}
	}
	return out, true
}

type conn struct {
	t *testing.T
	c *websocket.Conn
}

func dial(t *testing.T, url string) *conn {
	t.Helper()
	c, _, err := websocket.Dial(context.Background(), strings.Replace(url, "http", "ws", 1), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close(websocket.StatusNormalClosure, "") })
	return &conn{t: t, c: c}
}

func (c *conn) send(v any) {
	raw, _ := json.Marshal(v)
	if err := c.c.Write(context.Background(), websocket.MessageText, raw); err != nil {
		c.t.Fatal(err)
	}
}

func (c *conn) read() map[string]any {
	c.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, data, err := c.c.Read(ctx)
	if err != nil {
		c.t.Fatal(err)
	}
	var m map[string]any
	_ = json.Unmarshal(data, &m)
	return m
}

func setup(t *testing.T) (*store.Store, *Hub, string) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	// The chats the tests change: a change of a chat that is not there is not told (store.AppendLog).
	for _, id := range []string{"!a", "!b", "!c", "!live"} {
		if _, err = st.CreateRoom(context.Background(), store.Room{ID: id, BridgeID: "local-fakenet"}); err != nil {
			t.Fatal(err)
		}
	}
	h := NewHub(st, fakeRenderer{}, zerolog.Nop())
	st.SetNotifier(h.Notify)
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	t.Cleanup(h.Close)
	return st, h, srv.URL
}

func doSubscribe(c *conn, since *int64, chats ...string) {
	c.t.Helper()
	if m := c.read(); m["type"] != "ready" {
		c.t.Fatalf("want ready, got %v", m)
	}
	sub := map[string]any{"type": "subscriptions.set", "chatIDs": chats, "requestID": "q"}
	if since != nil {
		sub["since"] = *since
	}
	c.send(sub)
	if m := c.read(); m["type"] != "subscriptions.updated" || m["requestID"] != "q" {
		c.t.Fatalf("want subscriptions.updated, got %v", m)
	}
}

func TestCoalescingAndSeq(t *testing.T) {
	_, h, url := setup(t)
	c := dial(t, url)
	doSubscribe(c, nil, "*")
	// A burst for one chat becomes one message.upserted (ids in order) and one chat.upserted.
	h.Notify(store.Change{Kind: store.MessageUpserted, ChatID: "!a", MessageIDs: []string{"$1"}})
	h.Notify(store.Change{Kind: store.ChatUpserted, ChatID: "!a"})
	h.Notify(store.Change{Kind: store.MessageUpserted, ChatID: "!a", MessageIDs: []string{"$2", "$1"}})
	m := c.read()
	if m["type"] != "message.upserted" || len(m["ids"].([]any)) != 2 || len(m["entries"].([]any)) != 2 {
		t.Fatalf("message event: %v", m)
	}
	ch := c.read()
	if ch["type"] != "chat.upserted" || ch["seq"].(float64) != m["seq"].(float64)+1 {
		t.Fatalf("chat event: %v", ch)
	}
	// Immediate changes are not delayed.
	h.Delay = time.Hour
	h.Notify(store.Change{Kind: store.ChatUpserted, ChatID: "!b", Immediate: true})
	if m := c.read(); m["chatID"] != "!b" {
		t.Fatalf("immediate: %v", m)
	}
}

// Task:#585: the first change after a quiet moment waits First; the next waits out Delay.
func TestWaitAfterQuiet(t *testing.T) {
	_, h, _ := setup(t)
	h.mu.Lock()
	defer h.mu.Unlock()
	h.Delay, h.First = time.Hour, 5*time.Millisecond
	h.last = time.Now().Add(-2 * time.Hour)
	if d := h.waitLocked(); d != h.First {
		t.Fatalf("after a quiet moment: %v", d)
	}
	h.last = time.Now()
	if d := h.waitLocked(); d < 59*time.Minute {
		t.Fatalf("in a burst: %v", d)
	}
}

func TestReceiptAnnouncesOwnMessages(t *testing.T) {
	st, h, url := setup(t)
	ctx := context.Background()
	if _, err := st.CreateRoom(ctx, store.Room{ID: "!r", BridgeID: "local-fakenet", IsDM: true}); err != nil {
		t.Fatal(err)
	}
	var keys []int64
	for i, mine := range []bool{true, false, true} {
		e := &store.Event{ID: fmt.Sprintf("$%d", i), RoomID: "!r", Sender: "@x", TSMS: int64(1000 + i), Type: "TEXT", IsSender: mine}
		if _, err := st.InsertEvent(ctx, e); err != nil {
			t.Fatal(err)
		}
		keys = append(keys, e.SortKey)
	}
	h.Flush()
	c := dial(t, url)
	doSubscribe(c, nil, "!r")
	// The newly read own messages, in one coalesced message.upserted; nothing for a receipt that does not move.
	if _, err := st.SetReceipt(ctx, "!r", "@bob", keys[2], 5000); err != nil {
		t.Fatal(err)
	}
	m := c.read()
	if m["type"] != "message.upserted" || fmt.Sprint(m["ids"]) != "[$0 $2]" {
		t.Fatalf("receipt event: %v", m)
	}
	if _, err := st.SetReceipt(ctx, "!r", "@bob", keys[1], 6000); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SetReceipt(ctx, "!r", "@carol", keys[1], 6000); err != nil {
		t.Fatal(err)
	}
	if m := c.read(); m["type"] != "message.upserted" || fmt.Sprint(m["ids"]) != "[$0]" {
		t.Fatalf("carol's receipt: %v", m)
	}
}

func TestSubscriptionFilter(t *testing.T) {
	_, h, url := setup(t)
	c := dial(t, url)
	doSubscribe(c, nil, "!b")
	h.Notify(store.Change{Kind: store.ChatUpserted, ChatID: "!a", Immediate: true})
	h.Notify(store.Change{Kind: store.ChatDeleted, ChatID: "!b", Immediate: true})
	if m := c.read(); m["type"] != "chat.deleted" || m["chatID"] != "!b" {
		t.Fatalf("filtered: %v", m)
	}
}

func TestReplay(t *testing.T) {
	st, h, url := setup(t)
	for _, id := range []string{"!a", "!b", "!c"} {
		h.Notify(store.Change{Kind: store.ChatUpserted, ChatID: id, Immediate: true})
	}
	cases := []struct {
		name  string
		since int64
		want  []string // chat IDs replayed, or "gap"
	}{
		{"from the start", 0, []string{"!a", "!b", "!c"}},
		{"after the first", 1, []string{"!b", "!c"}},
		{"up to date", 3, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := dial(t, url)
			since := tc.since
			doSubscribe(c, &since, "*")
			for _, want := range tc.want {
				if m := c.read(); m["chatID"] != want || m["type"] != "chat.upserted" {
					t.Fatalf("replayed %v, want %s", m, want)
				}
			}
			// Nothing more was replayed: the next event is a live one.
			h.Notify(store.Change{Kind: store.ChatUpserted, ChatID: "!live", Immediate: true})
			if m := c.read(); m["chatID"] != "!live" {
				t.Fatalf("after replay: %v", m)
			}
		})
	}
	// Events pruned away: the client is told it missed some.
	_ = st.PruneLog(context.Background(), time.Now().Add(time.Hour).UnixMilli())
	c := dial(t, url)
	since := int64(1)
	doSubscribe(c, &since, "*")
	if m := c.read(); m["type"] != "replay.gap" {
		t.Fatalf("want replay.gap, got %v", m)
	}
	// A seq never handed out (another data dir): a gap too.
	c = dial(t, url)
	since = 1 << 40
	doSubscribe(c, &since, "*")
	if m := c.read(); m["type"] != "replay.gap" {
		t.Fatalf("future since: want replay.gap, got %v", m)
	}
}

// Changes made while shutting down (the bridges are still stopping) still get a seq in the log.
func TestChangesAfterCloseAreLogged(t *testing.T) {
	st, h, _ := setup(t)
	ctx := context.Background()
	h.Notify(store.Change{Kind: store.ChatUpserted, ChatID: "!a", Immediate: true})
	h.Close()
	_, _, before := st.LogBounds(ctx)
	h.Notify(store.Change{Kind: store.MessageUpserted, ChatID: "!a", MessageIDs: []string{"$late"}})
	h.Notify(store.Change{Kind: store.ChatUpserted, ChatID: "!a"})
	_, _, after := st.LogBounds(ctx)
	if after != before+2 {
		t.Fatalf("log top %d after close, want %d", after, before+2)
	}
	got, _ := st.LogSince(ctx, before, 10)
	if len(got) != 2 || got[0].Type != "message.upserted" || got[1].Type != "chat.upserted" {
		t.Fatalf("logged after close: %+v", got)
	}
}

func TestBadCommands(t *testing.T) {
	_, _, url := setup(t)
	c := dial(t, url)
	if m := c.read(); m["type"] != "ready" {
		t.Fatal(m)
	}
	c.send(map[string]any{"type": "nope", "requestID": "x"})
	if m := c.read(); m["type"] != "error" || m["code"] != "INVALID_COMMAND" || m["requestID"] != "x" {
		t.Fatalf("unknown command: %v", m)
	}
	c.send(map[string]any{"type": "subscriptions.set", "chatIDs": []string{"*"}, "bogus": 1})
	if m := c.read(); m["type"] != "error" || m["code"] != "INVALID_PAYLOAD" {
		t.Fatalf("bad payload: %v", m)
	}
	c.send(map[string]any{"type": "subscriptions.set", "chatIDs": []string{"*"}, "app": map[string]bool{"state": true}})
	if m := c.read(); m["type"] != "subscriptions.updated" {
		t.Fatal(m)
	}
	if m := c.read(); m["type"] != "app.state.updated" || m["appState"].(map[string]any)["state"] != "ready" {
		t.Fatalf("app state: %v", m)
	}
}

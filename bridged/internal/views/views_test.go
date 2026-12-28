package views

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/hachi-hq/hachi-inbox/bridged/internal/localmatrix"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/store"
)

type dir struct{}

func (dir) Network(string) string { return "FakeNet" }
func (dir) Self(string, string) Self {
	return Self{ID: "@me-id", Name: "Me", Phone: "+15550100", RemoteUser: "@fakenet_me:hachi.local"}
}

func setup(t *testing.T, dm bool) (*Views, *store.Store, *store.Room) {
	t.Helper()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	ctx := context.Background()
	if _, err = st.CreateRoom(ctx, store.Room{ID: "!r", BridgeID: "local-fakenet", Receiver: "u", IsDM: dm}); err != nil {
		t.Fatal(err)
	}
	r, err := st.GetRoom(ctx, "!r")
	if err != nil {
		t.Fatal(err)
	}
	return &Views{Store: st, Dir: dir{}, Now: time.Now}, st, r
}

func add(t *testing.T, st *store.Store, id, sender string, ts int64, mine bool, status string) *store.Event {
	t.Helper()
	e := &store.Event{ID: id, RoomID: "!r", Sender: sender, TSMS: ts, Type: "TEXT", Text: id, IsSender: mine, SendStatus: status}
	if _, err := st.InsertEvent(context.Background(), e); err != nil {
		t.Fatal(err)
	}
	return e
}

// seenOf renders the room's page and answers each message's `seen` as JSON ("" when absent).
func seenOf(t *testing.T, v *Views, st *store.Store, r *store.Room) map[string]string {
	t.Helper()
	evts, _, err := st.ListEvents(context.Background(), r.ID, nil, false, 50, false)
	if err != nil {
		t.Fatal(err)
	}
	msgs, err := v.Messages(context.Background(), r, evts)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, m := range msgs {
		raw, _ := json.Marshal(m)
		var head struct {
			Seen json.RawMessage `json:"seen"`
		}
		_ = json.Unmarshal(raw, &head)
		out[m.ID] = string(head.Seen)
	}
	return out
}

func TestSeenOneToOne(t *testing.T) {
	v, st, r := setup(t, true)
	ctx := context.Background()
	a := add(t, st, "$a", string(localmatrix.Me), 1000, true, "")
	add(t, st, "$b", "@fakenet_alice:hachi.local", 2000, false, "")
	add(t, st, "$c", string(localmatrix.Me), 3000, true, "")
	add(t, st, "$f", string(localmatrix.Me), 3500, true, "FAIL_PERMANENT")
	if got := seenOf(t, v, st, r); got["$a"] != "" || got["$c"] != "" {
		t.Fatalf("seen before any receipt: %v", got)
	}
	// The owner's own ghost reading is not someone seeing it.
	if _, err := st.SetReceipt(ctx, "!r", "@fakenet_me:hachi.local", 1<<62, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SetReceipt(ctx, "!r", "@fakenet_alice:hachi.local", a.SortKey, 1500); err != nil {
		t.Fatal(err)
	}
	got := seenOf(t, v, st, r)
	if got["$a"] != `"1970-01-01T00:00:01.500Z"` || got["$b"] != "" || got["$c"] != "" || got["$f"] != "" {
		t.Fatalf("after alice read $a: %v", got)
	}
	// A receipt with no time: true. It covers $c; the failed send is never seen.
	if _, err := st.SetReceipt(ctx, "!r", "@fakenet_alice:hachi.local", 1<<62, 0); err != nil {
		t.Fatal(err)
	}
	got = seenOf(t, v, st, r)
	if got["$a"] != "true" || got["$c"] != "true" || got["$f"] != "" {
		t.Fatalf("after a timeless receipt: %v", got)
	}
}

func TestSeenGroup(t *testing.T) {
	v, st, r := setup(t, false)
	ctx := context.Background()
	a := add(t, st, "$a", string(localmatrix.Me), 1000, true, "")
	c := add(t, st, "$c", string(localmatrix.Me), 3000, true, "")
	if _, err := st.SetReceipt(ctx, "!r", "@fakenet_bob:hachi.local", a.SortKey, 1100); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SetReceipt(ctx, "!r", "@fakenet_alice:hachi.local", c.SortKey, 3100); err != nil {
		t.Fatal(err)
	}
	got := seenOf(t, v, st, r)
	if got["$a"] != `{"@fakenet_alice:hachi.local":"1970-01-01T00:00:03.100Z","@fakenet_bob:hachi.local":"1970-01-01T00:00:01.100Z"}` {
		t.Fatalf("$a: %s", got["$a"])
	}
	if got["$c"] != `{"@fakenet_alice:hachi.local":"1970-01-01T00:00:03.100Z"}` {
		t.Fatalf("$c: %s", got["$c"])
	}
}

// A network's preview of a link (com.beeper.linkpreviews) is Beeper's Message.links: its link, title, summary and
// picture with its size; a link that is not http(s) is left out, and a deleted message has none.
func TestLinks(t *testing.T) {
	v, st, r := setup(t, true)
	content := `{"msgtype":"m.text","body":"look https://example.com/a","com.beeper.linkpreviews":[` +
		`{"matched_url":"https://example.com/a","og:url":"https://example.com/a?ref=1","og:title":"A page","og:description":"What it says","og:image":"mxc://hachi.local/p","og:image:width":1200,"og:image:height":"630"},` +
		`{"matched_url":"javascript:alert(1)","og:title":"no"}]}`
	e := &store.Event{ID: "$l", RoomID: "!r", Sender: "@them", TSMS: 1000, Type: "TEXT", Text: "look https://example.com/a", Content: content}
	if _, err := st.InsertEvent(context.Background(), e); err != nil {
		t.Fatal(err)
	}
	msgs, err := v.Messages(context.Background(), r, []*store.Event{e})
	if err != nil {
		t.Fatal(err)
	}
	got, _ := json.Marshal(msgs[0].Links)
	want := `[{"url":"https://example.com/a?ref=1","originalURL":"https://example.com/a","img":"mxc://hachi.local/p","imgSize":{"width":1200,"height":630},"title":"A page","summary":"What it says"}]`
	if string(got) != want {
		t.Fatalf("links: %s", got)
	}
	e.Deleted = true
	if msgs, _ = v.Messages(context.Background(), r, []*store.Event{e}); msgs[0].Links != nil {
		t.Fatalf("a deleted message's links: %v", msgs[0].Links)
	}
}

// Task #371: a chat that is a message request says so (isMessageRequest: true); any other has no such key, as Beeper's
// chats have none.
func TestChatMessageRequest(t *testing.T) {
	ctx := context.Background()
	v, st, r := setup(t, true)
	keyOf := func() (bool, any) {
		t.Helper()
		r, err := st.GetRoom(ctx, "!r")
		if err != nil {
			t.Fatal(err)
		}
		c, err := v.Chat(ctx, r, 5, false)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(c)
		var m map[string]any
		_ = json.Unmarshal(raw, &m)
		got, has := m["isMessageRequest"]
		return has, got
	}
	if has, got := keyOf(); has {
		t.Fatalf("not a request: isMessageRequest %v", got)
	}
	if err := st.SetRoomField(ctx, r.ID, "message_request", true); err != nil {
		t.Fatal(err)
	}
	if has, got := keyOf(); !has || got != true {
		t.Fatalf("a request: isMessageRequest %v (present %v)", got, has)
	}
	if err := st.SetRoomField(ctx, r.ID, "message_request", false); err != nil {
		t.Fatal(err)
	}
	if has, got := keyOf(); has {
		t.Fatalf("accepted: isMessageRequest %v", got)
	}
}

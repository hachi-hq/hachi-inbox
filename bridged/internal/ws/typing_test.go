package ws

import (
	"context"
	"testing"
	"time"

	"github.com/hachi-hq/hachi-inbox/bridged/internal/store"
)

// typers is a chat.typing's ids, in order.
func typers(m map[string]any) []string {
	var out []string
	for _, x := range m["typing"].([]any) {
		out = append(out, x.(map[string]any)["id"].(string))
	}
	return out
}

func untilOf(t *testing.T, m map[string]any) time.Time {
	t.Helper()
	at, err := time.Parse(time.RFC3339Nano, m["until"].(string))
	if err != nil {
		t.Fatalf("until: %v", m)
	}
	return at
}

func TestTypingStartsAndStops(t *testing.T) {
	st, h, url := setup(t)
	c := dial(t, url)
	doSubscribe(c, nil, "*")
	_, _, top := st.LogBounds(context.Background())
	before := time.Now()
	h.Typing("!a", "@alice", 10*time.Second)
	m := c.read()
	if m["type"] != "chat.typing" || m["chatID"] != "!a" || m["seq"] != nil || len(typers(m)) != 1 || typers(m)[0] != "@alice" {
		t.Fatalf("typing: %v", m)
	}
	if e := m["typing"].([]any)[0].(map[string]any); e["name"] != "Name @alice" {
		t.Fatalf("typing entry: %v", e)
	}
	if u := untilOf(t, m); u.Before(before.Add(10*time.Second-time.Millisecond)) || u.After(time.Now().Add(10*time.Second)) {
		t.Fatalf("until %v, want about 10 s from now", u)
	}
	h.Typing("!a", "@alice", 0)
	m = c.read()
	if m["type"] != "chat.typing" || len(m["typing"].([]any)) != 0 || m["until"] != nil {
		t.Fatalf("stopped: %v", m)
	}
	// Live only: nothing of it in the log (no seq handed out), nothing replayed.
	if _, _, now := st.LogBounds(context.Background()); now != top {
		t.Fatalf("typing was logged: seq %d -> %d", top, now)
	}
	// Someone who was not typing stopping says nothing: the next event is the next real change.
	h.Typing("!a", "@carol", 0)
	h.Notify(store.Change{Kind: store.ChatUpserted, ChatID: "!a"})
	if m := c.read(); m["type"] != "chat.upserted" {
		t.Fatalf("after a stop of no one: %v", m)
	}
}

func TestTypingCoalescesAndCaps(t *testing.T) {
	_, h, url := setup(t)
	c := dial(t, url)
	doSubscribe(c, nil, "*")
	// The same notice twice, and the owner's ghost: one event, the owner left out.
	h.Typing("!a", "@alice", time.Hour)
	h.Typing("!a", "@alice", time.Hour)
	h.Typing("!a", "@me", time.Hour)
	m := c.read()
	if got := typers(m); len(got) != 1 || got[0] != "@alice" {
		t.Fatalf("first: %v", m)
	}
	// A notice longer than MaxTyping holds MaxTyping.
	if u := untilOf(t, m); u.After(time.Now().Add(MaxTyping)) {
		t.Fatalf("until %v past MaxTyping", u)
	}
	h.Typing("!a", "@alice", time.Hour)
	h.Typing("!a", "@bob", 5*time.Second)
	// The next event is Bob joining (Alice's repeats said nothing new): both, the later until the chat's.
	m = c.read()
	if got := typers(m); len(got) != 2 || got[0] != "@alice" || got[1] != "@bob" {
		t.Fatalf("second: %v", m)
	}
	if u := untilOf(t, m); u.Before(time.Now().Add(MaxTyping - 2*time.Second)) {
		t.Fatalf("until %v is Bob's, want Alice's", u)
	}
}

func TestTypingRefreshAndExpiry(t *testing.T) {
	_, h, url := setup(t)
	c := dial(t, url)
	doSubscribe(c, nil, "*")
	h.Typing("!a", "@alice", 600*time.Millisecond)
	first := untilOf(t, c.read())
	// The network repeats its notice before it runs out (Messenger every 3 s for 5 s): passed on, later.
	time.Sleep(350 * time.Millisecond)
	h.Typing("!a", "@alice", 600*time.Millisecond)
	m := c.read()
	if len(typers(m)) != 1 || !untilOf(t, m).After(first.Add(300*time.Millisecond)) {
		t.Fatalf("refresh: %v (first until %v)", m, first)
	}
	// Then nothing more: it runs out and clients hear that nobody types.
	start := time.Now()
	m = c.read()
	if m["type"] != "chat.typing" || len(m["typing"].([]any)) != 0 {
		t.Fatalf("expiry: %v", m)
	}
	if waited := time.Since(start); waited < 400*time.Millisecond {
		t.Fatalf("ran out after %v, want about 600 ms", waited)
	}
}

func TestTypingAfterMessagesAndPerChat(t *testing.T) {
	_, h, url := setup(t)
	all := dial(t, url)
	doSubscribe(all, nil, "*")
	onlyB := dial(t, url)
	doSubscribe(onlyB, nil, "!b")
	h.Typing("!a", "@alice", 10*time.Second)
	if m := all.read(); m["type"] != "chat.typing" {
		t.Fatalf("typing: %v", m)
	}
	// Her message, then the end of her typing it brings: in that order, in one flush.
	h.Notify(store.Change{Kind: store.MessageUpserted, ChatID: "!a", MessageIDs: []string{"$1"}})
	h.Typing("!a", "@alice", 0)
	if m := all.read(); m["type"] != "message.upserted" {
		t.Fatalf("want the message first, got %v", m)
	}
	if m := all.read(); m["type"] != "chat.typing" || len(m["typing"].([]any)) != 0 {
		t.Fatalf("want the stop after it, got %v", m)
	}
	// A chat that is not known says nothing; a client sees only the chats it subscribed to.
	h.Typing("!gone", "@alice", 10*time.Second)
	h.Typing("!b", "@bob", 10*time.Second)
	if m := onlyB.read(); m["type"] != "chat.typing" || m["chatID"] != "!b" {
		t.Fatalf("subscribed to !b: %v", m)
	}
	if m := all.read(); m["chatID"] != "!b" {
		t.Fatalf("after an unknown chat: %v", m)
	}
}

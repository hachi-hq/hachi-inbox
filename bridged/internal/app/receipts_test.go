package app_test

import (
	"testing"
	"time"
)

// TestReadReceipts: the owner's messages show who read them (`seen`), and a receipt is announced.
func TestReadReceipts(t *testing.T) {
	h := start(t, t.TempDir())
	defer h.stop()
	h.loginQR()

	// send writes as the owner through the API and waits for the network to take it.
	send := func(chatID, text string) string {
		var sent obj
		h.must("POST", "/v1/chats/"+esc(chatID)+"/messages", obj{"text": text}, &sent)
		id := sent["pendingMessageID"].(string)
		eventually(t, "send success", func() bool {
			var m obj
			h.must("GET", "/v1/chats/"+esc(chatID)+"/messages/"+esc(id), nil, &m)
			ss, _ := m["sendStatus"].(obj)
			return ss != nil && ss["status"] == "SUCCESS"
		})
		return id
	}
	seenOf := func(chatID string) map[string]any {
		var page struct{ Items []obj }
		h.must("GET", "/v1/chats/"+esc(chatID)+"/messages", nil, &page)
		out := map[string]any{}
		for _, m := range page.Items {
			out[m["id"].(string)] = m["seen"]
		}
		return out
	}

	// One-to-one: the time Alice read it.
	var chat obj
	h.must("POST", "/_test/chats", obj{"title": "Alice", "type": "single", "participants": []obj{{"id": "alice", "name": "Alice A"}}}, &chat)
	dm := chat["chatID"].(string)
	var in obj
	h.must("POST", "/_test/messages", obj{"chatID": dm, "senderID": "alice", "text": "hi"}, &in)
	theirs := in["messageID"].(string)
	first := send(dm, "first")
	second := send(dm, "second")
	if s := seenOf(dm); s[first] != nil || s[second] != nil || s[theirs] != nil {
		t.Fatalf("seen before any receipt: %v", s)
	}
	w := h.ws(nil)
	defer w.close()
	readAt := time.UnixMilli(time.Now().UnixMilli()).UTC()
	h.must("POST", "/_test/receipts", obj{"chatID": dm, "senderID": "alice", "messageID": second, "ts": readAt.UnixMilli()}, nil)
	// The receipt's event: the one whose entry for `second` is seen (a send's own late SUCCESS event for it may
	// come first, coalesced, from before the receipt).
	ev := w.next(func(m obj) bool {
		if m["type"] != "message.upserted" || m["chatID"] != dm || !hasID(m, second) {
			return false
		}
		for _, e := range m["entries"].([]any) {
			if e.(obj)["id"] == second && e.(obj)["seen"] != nil {
				return true
			}
		}
		return false
	})
	if !hasID(ev, first) {
		t.Fatalf("receipt event ids: %v", ev["ids"])
	}
	// The hub coalesces what changed in the same moment: another message's change may come with it.
	for _, e := range ev["entries"].([]any) {
		if id := e.(obj)["id"]; (id == first || id == second) && e.(obj)["seen"] != readAt.Format("2006-01-02T15:04:05.000Z") {
			t.Fatalf("receipt event entry: %v", e)
		}
	}
	s := seenOf(dm)
	if s[first] != readAt.Format("2006-01-02T15:04:05.000Z") || s[second] != s[first] || s[theirs] != nil {
		t.Fatalf("seen after alice read: %v", s)
	}
	var list struct{ Items []obj }
	h.must("GET", "/v1/chats?limit=50", nil, &list)
	if p := list.Items[0]["preview"].(obj); p["id"] != second || p["seen"] != s[second] {
		t.Fatalf("preview: %v", p)
	}
	// An older receipt does not move it back, and announces nothing.
	h.must("POST", "/_test/receipts", obj{"chatID": dm, "senderID": "alice", "messageID": first}, nil)
	if s2 := seenOf(dm); s2[second] != s[second] {
		t.Fatalf("an older receipt moved it: %v", s2)
	}

	// A group: who read it, by participant ID.
	h.must("POST", "/_test/chats", obj{"title": "Team", "type": "group", "participants": []obj{{"id": "alice", "name": "Alice A"}, {"id": "bob", "name": "Bob B"}}}, &chat)
	group := chat["chatID"].(string)
	g1 := send(group, "one")
	g2 := send(group, "two")
	h.must("POST", "/_test/receipts", obj{"chatID": group, "senderID": "bob", "messageID": g1}, nil)
	h.must("POST", "/_test/receipts", obj{"chatID": group, "senderID": "alice", "messageID": g2}, nil)
	w.next(func(m obj) bool { return m["type"] == "message.upserted" && m["chatID"] == group && hasID(m, g2) })
	var gs map[string]any
	eventually(t, "both receipts", func() bool {
		gs = seenOf(group)
		one, _ := gs[g1].(obj)
		return len(one) == 2
	})
	one, two := gs[g1].(obj), gs[g2].(obj)
	const alice, bob = "@fakenet_alice:hachi.local", "@fakenet_bob:hachi.local"
	if _, ok := one[alice].(string); !ok || one[bob] == nil || len(two) != 1 || two[alice] == nil {
		t.Fatalf("group seen: %v / %v", one, two)
	}

	// The owner reading on another device is a read marker, not `seen`.
	h.must("POST", "/_test/messages", obj{"chatID": group, "senderID": "bob", "text": "later"}, &in)
	h.must("POST", "/_test/receipts", obj{"chatID": group, "senderID": "self", "messageID": in["messageID"]}, nil)
	eventually(t, "the owner's read", func() bool {
		var c obj
		h.must("GET", "/v1/chats/"+esc(group), nil, &c)
		return c["unreadCount"] == float64(0)
	})
	if gs2 := seenOf(group); len(gs2[g2].(obj)) != 1 {
		t.Fatalf("the owner's read showed as seen: %v", gs2[g2])
	}
}

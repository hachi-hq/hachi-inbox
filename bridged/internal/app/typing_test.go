package app_test

import (
	"testing"
)

// TestTyping: a network's typing notices come out of /v1/ws as chat.typing, named as the sender's messages are;
// their message ends it (after the message), and the owner's own typing elsewhere is never told.
func TestTyping(t *testing.T) {
	h := start(t, t.TempDir())
	defer h.stop()
	h.loginQR()
	var chat obj
	h.must("POST", "/_test/chats", obj{"title": "Team", "type": "group", "participants": []obj{{"id": "alice", "name": "Alice A"}, {"id": "bob", "name": "Bob B"}}}, &chat)
	group := chat["chatID"].(string)
	w := h.ws(nil)
	defer w.close()
	isTyping := func(m obj) bool { return m["type"] == "chat.typing" && m["chatID"] == group }
	typers := func(m obj) []obj {
		var out []obj
		for _, e := range m["typing"].([]any) {
			out = append(out, e.(obj))
		}
		return out
	}

	// The owner typing on their phone is not told; Alice is, by her name, until a time.
	h.must("POST", "/_test/typing", obj{"chatID": group, "senderID": "self", "timeoutMs": 10_000}, nil)
	h.must("POST", "/_test/typing", obj{"chatID": group, "senderID": "alice", "timeoutMs": 10_000}, nil)
	m := w.next(isTyping)
	who := typers(m)
	if len(who) != 1 || who[0]["name"] != "Alice A" || m["until"] == nil || m["seq"] != nil {
		t.Fatalf("alice typing: %v", m)
	}
	alice := who[0]["id"].(string)

	// Bob too, then Bob stops.
	h.must("POST", "/_test/typing", obj{"chatID": group, "senderID": "bob", "timeoutMs": 10_000}, nil)
	if m := w.next(isTyping); len(typers(m)) != 2 {
		t.Fatalf("both typing: %v", m)
	}
	h.must("POST", "/_test/typing", obj{"chatID": group, "senderID": "bob", "timeoutMs": 0}, nil)
	if m := w.next(isTyping); len(typers(m)) != 1 || typers(m)[0]["id"] != alice {
		t.Fatalf("bob stopped: %v", m)
	}

	// Alice's message: the message first (her id is its senderID), then nobody typing.
	var in obj
	h.must("POST", "/_test/messages", obj{"chatID": group, "senderID": "alice", "text": "here"}, &in)
	order := []string{}
	for len(order) == 0 || order[len(order)-1] != "chat.typing" {
		m := w.next(func(m obj) bool {
			return m["chatID"] == group && (m["type"] == "chat.typing" || m["type"] == "message.upserted")
		})
		order = append(order, m["type"].(string))
		if m["type"] == "message.upserted" {
			if e := m["entries"].([]any)[0].(obj); e["senderID"] != alice {
				t.Fatalf("her message's senderID %v, typing said %s", e["senderID"], alice)
			}
		} else if len(typers(m)) != 0 {
			t.Fatalf("after her message: %v", m)
		}
	}
	if order[0] != "message.upserted" {
		t.Fatalf("order: %v", order)
	}
}

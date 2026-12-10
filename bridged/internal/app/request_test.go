package app_test

import (
	"context"
	"slices"
	"testing"

	"github.com/hachi-hq/hachi-inbox/bridged/internal/bridges"
)

// TestMessageRequest (task #371): a chat that is a message request on a network that says so (X) says isMessageRequest;
// replying accepts it on the network before the reply goes, and the chat says it is accepted with a chat.upserted, as
// an archive does; so does an accept in the network's own app. A network that does not say never has one, and a chat
// that was a request before the network said so is one from the next start.
func TestMessageRequest(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	h := start(t, dir)
	h.loginQR()
	var chat obj
	h.must("POST", "/_test/chats", obj{"title": "Dan Reyes", "type": "single", "participants": []obj{{"id": "dan", "name": "Dan Reyes"}}}, &chat)
	chatID, netID := chat["chatID"].(string), chat["networkChatID"].(string)
	if err := h.fn.SetMessageRequest(ctx, netID, true); err != nil {
		t.Fatal(err)
	}
	h.must("POST", "/_test/messages", obj{"chatID": chatID, "senderID": "dan", "text": "Hi! Saw your post about the trail run."}, nil)
	// A fresh map each time: one decoded into keeps the keys the next answer leaves out.
	getChat := func() obj {
		t.Helper()
		var c obj
		h.must("GET", "/v1/chats/"+esc(chatID), nil, &c)
		return c
	}
	if v, has := getChat()["isMessageRequest"]; has {
		t.Fatalf("a network without MessageRequests: isMessageRequest %v", v)
	}
	h.stop()

	h = start(t, dir, func(n *bridges.Network) { n.MessageRequests = true })
	defer h.stop()
	if v := getChat()["isMessageRequest"]; v != true {
		t.Fatalf("a request made before the network said so, after a start: %v", v)
	}
	var list struct{ Items []obj }
	h.must("GET", "/v1/chats", nil, &list)
	if len(list.Items) != 1 || list.Items[0]["isMessageRequest"] != true {
		t.Fatalf("the list: %v", list.Items)
	}
	w := h.ws(nil)
	defer w.close()
	upserted := func(request bool) obj {
		t.Helper()
		return w.next(func(m obj) bool {
			e, _ := m["entries"].([]any)
			if m["type"] != "chat.upserted" || len(e) != 1 || e[0].(obj)["id"] != chatID {
				return false
			}
			v, has := e[0].(obj)["isMessageRequest"]
			return has == request && (!has || v == true)
		})
	}

	// The reply: accepted on the network first, then sent; the chat is no request any more.
	var sent obj
	h.must("POST", "/v1/chats/"+esc(chatID)+"/messages", obj{"text": "Thanks! Happy to share the route."}, &sent)
	upserted(false)
	eventually(t, "the reply sent", func() bool { return len(h.fn.Sent().Messages) == 1 })
	if log := h.fn.Sent(); !slices.Equal(log.Accepted, []string{netID}) || log.Messages[0].Text != "Thanks! Happy to share the route." {
		t.Fatalf("network log: accepted %v, messages %v", log.Accepted, log.Messages)
	}
	if v, has := getChat()["isMessageRequest"]; has {
		t.Fatalf("after the reply: isMessageRequest %v", v)
	}

	// A request again (the network says so), then accepted in the network's own app: a chat.upserted each time.
	if err := h.fn.SetMessageRequest(ctx, netID, true); err != nil {
		t.Fatal(err)
	}
	upserted(true)
	if err := h.fn.SetMessageRequest(ctx, netID, false); err != nil {
		t.Fatal(err)
	}
	upserted(false)
	if v, has := getChat()["isMessageRequest"]; has {
		t.Fatalf("accepted on the network: isMessageRequest %v", v)
	}
	if log := h.fn.Sent(); len(log.Accepted) != 1 {
		t.Fatalf("an accept on the network's side was sent to it again: %v", log.Accepted)
	}
}

package app_test

import (
	"context"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/hachi-hq/hachi-inbox/bridged/internal/views"
)

func (h *harness) chat(title string) string {
	var c obj
	h.must("POST", "/_test/chats", obj{"title": title, "type": "single", "participants": []obj{{"id": strings.ToLower(title), "name": title}}}, &c)
	return c["chatID"].(string)
}

func (h *harness) incoming(chatID, sender, text string, ts int64) string {
	body := obj{"chatID": chatID, "senderID": sender, "text": text}
	if ts > 0 {
		body["ts"] = ts
	}
	var in obj
	h.must("POST", "/_test/messages", body, &in)
	return in["messageID"].(string)
}

func (h *harness) connected() {
	h.loginQR()
	eventually(h.t, "account connected", func() bool {
		var accs []obj
		h.must("GET", "/v1/accounts", nil, &accs)
		return len(accs) == 1 && accs[0]["status"] == "connected"
	})
}

// The list is ordered by each chat's newest message, not by when its room was made (a first sync
// makes every room before it backfills them), and a chat with no message has no lastActivity.
func TestChatOrderIsNewestMessage(t *testing.T) {
	h := start(t, t.TempDir())
	defer h.stop()
	h.connected()
	now := time.Now()
	yesterday, twoYears := now.Add(-24*time.Hour).UnixMilli(), now.Add(-2*365*24*time.Hour).UnixMilli()
	recent := h.chat("Recent")
	h.incoming(recent, "recent", "from yesterday", yesterday)
	old := h.chat("Old")
	h.incoming(old, "old", "from two years ago", twoYears)
	empty := h.chat("Empty")

	var list struct{ Items []obj }
	h.must("GET", "/v1/chats", nil, &list)
	want := []struct {
		id, activity string
	}{{recent, views.ISO(yesterday)}, {old, views.ISO(twoYears)}, {empty, ""}}
	if len(list.Items) != len(want) {
		t.Fatalf("chats: %v", list.Items)
	}
	for i, w := range want {
		got, _ := list.Items[i]["lastActivity"].(string)
		if list.Items[i]["id"] != w.id || got != w.activity {
			t.Fatalf("chat %d: %v %q, want %s %q", i, list.Items[i]["title"], got, w.id, w.activity)
		}
	}
	// lastActivityAfter sees the chat by its message's time.
	var found struct{ Items []obj }
	h.must("GET", "/v1/chats/search?lastActivityAfter="+url.QueryEscape(views.ISO(now.Add(-48*time.Hour).UnixMilli())), nil, &found)
	if len(found.Items) != 1 || found.Items[0]["id"] != recent {
		t.Fatalf("lastActivityAfter: %v", found.Items)
	}
}

// A reply the network stamps in the same second as our send (WhatsApp has whole seconds) comes
// after it: it is the preview and it is unread.
func TestSameSecondReplyIsUnread(t *testing.T) {
	h := start(t, t.TempDir())
	defer h.stop()
	h.connected()
	chatID := h.chat("Ann")
	h.incoming(chatID, "ann", "hello", time.Now().Add(-time.Minute).UnixMilli())
	var sent, m obj
	h.must("POST", "/v1/chats/"+esc(chatID)+"/messages", obj{"text": "hi"}, &sent)
	mine := sent["pendingMessageID"].(string)
	eventually(t, "send success", func() bool {
		h.must("GET", "/v1/chats/"+esc(chatID)+"/messages/"+esc(mine), nil, &m)
		ss, _ := m["sendStatus"].(obj)
		return ss != nil && ss["status"] == "SUCCESS"
	})
	at, _ := time.Parse(time.RFC3339Nano, m["timestamp"].(string))
	// Stamped at the start of our send's second, so before it by the clock.
	reply := h.incoming(chatID, "ann", "auto-reply", at.Truncate(time.Second).Add(-time.Millisecond).UnixMilli())
	var c obj
	h.must("GET", "/v1/chats/"+esc(chatID), nil, &c)
	if c["unreadCount"] != float64(1) {
		t.Fatalf("unreadCount %v, want 1", c["unreadCount"])
	}
	var msgs struct{ Items []obj }
	h.must("GET", "/v1/chats/"+esc(chatID)+"/messages", nil, &msgs)
	// Newest first.
	if last := msgs.Items[0]; last["id"] != reply || last["isUnread"] != true || msgs.Items[1]["id"] != mine {
		t.Fatalf("newest messages %v, want the unread reply, then ours", msgs.Items)
	}
	var list struct{ Items []obj }
	h.must("GET", "/v1/chats", nil, &list)
	if p := list.Items[0]["preview"].(obj); p["id"] != reply {
		t.Fatalf("preview %v, want the reply", p)
	}
}

// Removing an account leaves none of its media to serve and none of its messages to replay.
func TestRemovedAccountLeavesNoMediaOrLog(t *testing.T) {
	h := start(t, t.TempDir())
	defer h.stop()
	h.connected()
	chatID := h.chat("Sec")
	var in, m obj
	h.must("POST", "/_test/messages", obj{"chatID": chatID, "senderID": "sec", "text": "the secret plan", "attachment": obj{"mime": "image/png", "name": "secret.png", "base64": "aGVsbG8gc2VjcmV0"}}, &in)
	h.must("GET", "/v1/chats/"+esc(chatID)+"/messages/"+esc(in["messageID"].(string)), nil, &m)
	src := m["attachments"].([]any)[0].(obj)["srcURL"].(string)
	serve := "/v1/assets/serve?url=" + url.QueryEscape(src)
	if st := h.do("GET", serve, nil, nil); st != 200 {
		t.Fatalf("serve before remove: %d", st)
	}
	// An upload sent in the chat goes with it too.
	up := h.upload("plan.txt", "text/plain", []byte("step one"))
	var sent obj
	h.must("POST", "/v1/chats/"+esc(chatID)+"/messages", obj{"attachment": obj{"uploadID": up["uploadID"], "fileName": "plan.txt", "mimeType": "text/plain"}}, &sent)
	eventually(t, "attachment sent", func() bool {
		h.must("GET", "/v1/chats/"+esc(chatID)+"/messages/"+esc(sent["pendingMessageID"].(string)), nil, &m)
		ss, _ := m["sendStatus"].(obj)
		return ss != nil && ss["status"] == "SUCCESS"
	})
	h.app.Hub.Flush()

	h.must("POST", "/v1/bridges/local-fakenet/logins/qruser/remove", obj{"scope": "current-device"}, nil)
	eventually(t, "chat removed", func() bool {
		var list struct{ Items []obj }
		h.must("GET", "/v1/chats", nil, &list)
		return len(list.Items) == 0
	})
	for _, u := range []string{serve, "/v1/assets/serve?url=" + url.QueryEscape(up["srcURL"].(string))} {
		if st := h.do("GET", u, nil, nil); st != 404 {
			t.Fatalf("%s after remove: %d, want 404", u, st)
		}
	}
	files, _ := os.ReadDir(h.app.Store.MediaDir())
	if len(files) != 0 {
		t.Fatalf("media left on disk: %d files", len(files))
	}
	h.app.Hub.Flush()
	log, err := h.app.Store.LogSince(context.Background(), 0, 10_000)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range log {
		if e.ChatID == chatID && e.Type != "chat.deleted" {
			t.Fatalf("replayable after remove: %s %s", e.Type, e.Payload)
		}
		if strings.Contains(e.Payload, "secret plan") || strings.Contains(e.Payload, "secret.png") {
			t.Fatalf("log still has the message: %s", e.Payload)
		}
	}
}

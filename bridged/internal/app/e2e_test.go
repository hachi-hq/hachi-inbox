package app_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/rs/zerolog"
	"maunium.net/go/mautrix/bridgev2"

	"github.com/hachi-hq/hachi-inbox/bridged/internal/app"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/bridges"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/fakenet"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/testcontrol"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/testlog"
)

const token = "test-token-0123456789"

type harness struct {
	t   *testing.T
	dir string
	fn  *fakenet.Connector
	app *app.App
	srv *httptest.Server
}

func start(t *testing.T, dir string, tweak ...func(*bridges.Network)) *harness {
	t.Helper()
	return startWith(t, dir, nil, tweak...)
}

// startWith is start with other options (opt may be nil).
func startWith(t *testing.T, dir string, opt func(*app.Options), tweak ...func(*bridges.Network)) *harness {
	t.Helper()
	fn := fakenet.New()
	log := testlog.New(t, zerolog.WarnLevel)
	net := fakenet.Network(fn)
	for _, f := range tweak {
		f(&net)
	}
	opts := app.Options{DataDir: dir, Listen: "127.0.0.1:0", Token: token, Version: "test",
		Networks: []bridges.Network{net}, Log: log, Extra: testcontrol.Mount(fn)}
	if opt != nil {
		opt(&opts)
	}
	a, err := app.New(opts)
	if err != nil {
		t.Fatal(err)
	}
	if err = a.StartBridges(context.Background()); err != nil {
		t.Fatal(err)
	}
	h := &harness{t: t, dir: dir, fn: fn, app: a, srv: httptest.NewServer(a.Handler())}
	return h
}

func (h *harness) stop() {
	h.srv.Close()
	h.app.Close()
}

// do calls the API and decodes a JSON answer into out (if not nil). Returns the status.
func (h *harness) do(method, path string, body any, out any, headers ...string) int {
	h.t.Helper()
	var rd io.Reader
	if body != nil {
		raw, _ := json.Marshal(body)
		rd = bytes.NewReader(raw)
	}
	req, _ := http.NewRequest(method, h.srv.URL+path, rd)
	req.Header.Set("Authorization", "Bearer "+token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	if out != nil && len(raw) > 0 {
		if err = json.Unmarshal(raw, out); err != nil {
			h.t.Fatalf("%s %s: %v: %s", method, path, err, raw)
		}
	}
	return res.StatusCode
}

func (h *harness) must(method, path string, body any, out any, headers ...string) {
	h.t.Helper()
	var raw json.RawMessage
	st := h.do(method, path, body, &raw, headers...)
	if st >= 300 {
		h.t.Fatalf("%s %s: %d %s", method, path, st, raw)
	}
	if out != nil {
		_ = json.Unmarshal(raw, out)
	}
}

func eventually(t *testing.T, what string, fn func() bool) {
	t.Helper()
	within(t, 5*time.Second, what, fn)
}

func within(t *testing.T, d time.Duration, what string, fn func() bool) {
	t.Helper()
	deadline := time.Now().Add(d)
	for !fn() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

type obj = map[string]any

func esc(s string) string { return url.PathEscape(s) }

type wsConn struct {
	t    *testing.T
	c    *websocket.Conn
	msgs chan obj
}

func (h *harness) ws(since *int64) *wsConn {
	h.t.Helper()
	ctx := context.Background()
	c, _, err := websocket.Dial(ctx, strings.Replace(h.srv.URL, "http", "ws", 1)+"/v1/ws", &websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {"Bearer " + token}}})
	if err != nil {
		h.t.Fatal(err)
	}
	c.SetReadLimit(-1) // a burst of messages is one event, over the default 32 KiB
	w := &wsConn{t: h.t, c: c, msgs: make(chan obj, 1000)}
	go func() {
		for {
			_, data, err := c.Read(ctx)
			if err != nil {
				close(w.msgs)
				return
			}
			var m obj
			_ = json.Unmarshal(data, &m)
			w.msgs <- m
		}
	}()
	if m := w.next(func(m obj) bool { return true }); m["type"] != "ready" {
		h.t.Fatalf("first ws message: %v", m)
	}
	sub := obj{"type": "subscriptions.set", "chatIDs": []string{"*"}, "app": obj{"state": true}, "requestID": "r1"}
	if since != nil {
		sub["since"] = *since
	}
	raw, _ := json.Marshal(sub)
	if err = c.Write(ctx, websocket.MessageText, raw); err != nil {
		h.t.Fatal(err)
	}
	if m := w.next(func(m obj) bool { return m["type"] == "subscriptions.updated" }); m["requestID"] != "r1" {
		h.t.Fatalf("subscriptions.updated: %v", m)
	}
	return w
}

func (w *wsConn) next(match func(obj) bool) obj {
	w.t.Helper()
	timeout := time.After(5 * time.Second)
	for {
		select {
		case m, ok := <-w.msgs:
			if !ok {
				w.t.Fatal("ws closed")
			}
			if match(m) {
				return m
			}
		case <-timeout:
			w.t.Fatal("timed out waiting for a ws message")
		}
	}
}

func (w *wsConn) close() { _ = w.c.Close(websocket.StatusNormalClosure, "") }

func hasID(m obj, id string) bool {
	ids, _ := m["ids"].([]any)
	for _, x := range ids {
		if x == id {
			return true
		}
	}
	return false
}

// loginQR runs the QR flow through the API and the test control.
func (h *harness) loginQR() obj {
	var s obj
	h.must("POST", "/v1/bridges/local-fakenet/login-sessions", obj{"flowID": "qr"}, &s)
	step := s["currentStep"].(obj)
	if s["status"] != "waiting_for_display" || step["type"] != "display_and_wait" {
		h.t.Fatalf("qr session: %v", s)
	}
	if d := step["display"].(obj); d["type"] != "qr" || !strings.HasPrefix(d["data"].(string), "fakenet-qr:") {
		h.t.Fatalf("qr display: %v", d)
	}
	if st := h.do("POST", "/v1/bridges/local-fakenet/login-sessions", obj{"flowID": "qr"}, nil); st != http.StatusConflict {
		h.t.Fatalf("second session: %d, want 409", st)
	}
	sid := s["loginSessionID"].(string)
	// A client long-polls the QR step while the phone scans.
	polled := make(chan obj, 1)
	go func() {
		var out obj
		h.do("POST", "/v1/bridges/local-fakenet/login-sessions/"+sid+"/steps/"+esc(step["stepID"].(string)), obj{"type": "display_and_wait"}, &out)
		polled <- out
	}()
	time.Sleep(50 * time.Millisecond)
	h.must("POST", "/_test/login/scan", obj{"sessionID": sid}, nil)
	select {
	case out := <-polled:
		if out["status"] != "complete" {
			h.t.Fatalf("long poll answered %v", out)
		}
	case <-time.After(5 * time.Second):
		h.t.Fatal("long poll did not answer after the scan")
	}
	var done obj
	h.must("GET", "/v1/bridges/local-fakenet/login-sessions/"+sid, nil, &done)
	if done["status"] != "complete" || done["account"].(obj)["accountID"] != "local-fakenet_qruser" {
		h.t.Fatalf("completed session: %v", done)
	}
	return done
}

func TestEndToEnd(t *testing.T) {
	dir := t.TempDir()
	h := start(t, dir)

	// Auth: only /v1/info is public.
	res, _ := http.Get(h.srv.URL + "/v1/accounts")
	if res.StatusCode != 401 {
		t.Fatalf("no token: %d", res.StatusCode)
	}
	var info obj
	res, _ = http.Get(h.srv.URL + "/v1/info")
	_ = json.NewDecoder(res.Body).Decode(&info)
	if info["ready"] != true || info["app"].(obj)["name"] != "hachi-bridged" {
		t.Fatalf("info: %v", info)
	}

	var flows struct{ Items []obj }
	h.must("GET", "/v1/bridges/local-fakenet/login-flows", nil, &flows)
	if len(flows.Items) != 2 || flows.Items[0]["id"] != "qr" || flows.Items[1]["id"] != "password" {
		t.Fatalf("flows: %v", flows)
	}

	h.loginQR()
	eventually(t, "account connected", func() bool {
		var accs []obj
		h.must("GET", "/v1/accounts", nil, &accs)
		return len(accs) == 1 && accs[0]["status"] == "connected" && accs[0]["accountID"] == "local-fakenet_qruser"
	})
	var acc obj
	h.must("GET", "/v1/accounts/local-fakenet_qruser", nil, &acc)
	if acc["bridge"].(obj)["provider"] != "local" || acc["network"] != "FakeNet" || acc["user"].(obj)["isSelf"] != true {
		t.Fatalf("account: %v", acc)
	}

	w := h.ws(nil)
	defer w.close()

	var chat obj
	h.must("POST", "/_test/chats", obj{"title": "Alice", "type": "single", "participants": []obj{{"id": "alice", "name": "Alice A"}}}, &chat)
	chatID := chat["chatID"].(string)
	var in obj
	h.must("POST", "/_test/messages", obj{"chatID": chatID, "senderID": "alice", "text": "hello there, how are you"}, &in)
	msgID := in["messageID"].(string)
	w.next(func(m obj) bool { return m["type"] == "message.upserted" && hasID(m, msgID) })
	w.next(func(m obj) bool { return m["type"] == "chat.upserted" && m["chatID"] == chatID })

	var list struct {
		Items   []obj
		HasMore bool
	}
	h.must("GET", "/v1/chats?limit=50", nil, &list)
	if len(list.Items) != 1 {
		t.Fatalf("chats: %v", list.Items)
	}
	c := list.Items[0]
	if c["id"] != chatID || c["title"] != "Alice" || c["type"] != "single" || c["unreadCount"] != float64(1) || c["accountID"] != "local-fakenet_qruser" || c["network"] != "FakeNet" {
		t.Fatalf("chat: %v", c)
	}
	if p := c["preview"].(obj); p["id"] != msgID || p["text"] != "hello there, how are you" || p["isSender"] != false {
		t.Fatalf("preview: %v", p)
	}
	parts := c["participants"].(obj)
	if parts["total"] != float64(2) {
		t.Fatalf("participants: %v", parts)
	}
	const selfID = "@fakenet_me-qruser:hachi.local"
	for _, p := range parts["items"].([]any) {
		p := p.(obj)
		if p["isSelf"] == true && (p["id"] != selfID || p["fullName"] != "FakeNet QR User") {
			t.Fatalf("self participant: %v", p)
		}
		if p["isSelf"] == false && (p["id"] != "@fakenet_alice:hachi.local" || p["fullName"] != "Alice A") {
			t.Fatalf("other participant: %v", p)
		}
	}

	var msgs struct{ Items []obj }
	h.must("GET", "/v1/chats/"+esc(chatID)+"/messages", nil, &msgs)
	if len(msgs.Items) != 1 || msgs.Items[0]["senderName"] != "Alice A" || msgs.Items[0]["isUnread"] != true || msgs.Items[0]["type"] != "TEXT" {
		t.Fatalf("messages: %v", msgs.Items)
	}

	var m obj
	// Send, with an idempotency key (a retried POST answers the first send).
	var sent, again obj
	h.must("POST", "/v1/chats/"+esc(chatID)+"/messages", obj{"text": "hi alice", "replyToMessageID": msgID}, &sent, "Idempotency-Key", "k1")
	h.must("POST", "/v1/chats/"+esc(chatID)+"/messages", obj{"text": "hi alice", "replyToMessageID": msgID}, &again, "Idempotency-Key", "k1")
	pending := sent["pendingMessageID"].(string)
	if again["pendingMessageID"] != pending {
		t.Fatalf("idempotent send gave %v and %v", sent, again)
	}
	eventually(t, "send success", func() bool {
		var m obj
		h.must("GET", "/v1/chats/"+esc(chatID)+"/messages/"+esc(pending), nil, &m)
		ss, _ := m["sendStatus"].(obj)
		return ss != nil && ss["status"] == "SUCCESS" && m["isSender"] == true && m["linkedMessageID"] == msgID && m["senderID"] == selfID
	})
	var log fakenet.SentLog
	h.must("GET", "/_test/sent", nil, &log)
	if len(log.Messages) != 1 || log.Messages[0].Text != "hi alice" || log.Messages[0].ReplyTo != msgID || log.Messages[0].ChatID != chatID {
		t.Fatalf("sent: %+v", log.Messages)
	}

	// The owner writes from their phone: it is theirs, and the chat counts as read.
	var own obj
	h.must("POST", "/_test/messages", obj{"chatID": chatID, "senderID": "self", "text": "sent from my phone"}, &own)
	h.must("GET", "/v1/chats/"+esc(chatID)+"/messages/"+esc(own["messageID"].(string)), nil, &m)
	if m["isSender"] != true || m["senderID"] != selfID || m["sendStatus"] != nil {
		t.Fatalf("own message from another device: %v", m)
	}

	// React and unreact.
	h.must("POST", "/v1/chats/"+esc(chatID)+"/messages/"+esc(msgID)+"/reactions", obj{"reactionKey": "👍"}, nil)
	eventually(t, "reaction sent", func() bool {
		h.must("GET", "/_test/sent", nil, &log)
		return len(log.Reactions) == 1 && log.Reactions[0].Key == "👍" && log.Reactions[0].MessageID == msgID
	})
	h.must("GET", "/v1/chats/"+esc(chatID)+"/messages/"+esc(msgID), nil, &m)
	if rx, _ := m["reactions"].([]any); len(rx) != 1 || rx[0].(obj)["reactionKey"] != "👍" {
		t.Fatalf("reactions: %v", m)
	}
	h.must("DELETE", "/v1/chats/"+esc(chatID)+"/messages/"+esc(msgID)+"/reactions/"+esc("👍"), nil, nil)
	eventually(t, "reaction removed", func() bool {
		h.must("GET", "/_test/sent", nil, &log)
		return len(log.Reactions) == 2 && log.Reactions[1].Removed
	})
	if st := h.do("DELETE", "/v1/chats/"+esc(chatID)+"/messages/"+esc(msgID)+"/reactions/"+esc("👍"), nil, nil); st != 404 {
		t.Fatalf("second unreact: %d", st)
	}
	// Someone else reacts.
	h.must("POST", "/_test/reactions", obj{"chatID": chatID, "messageID": msgID, "senderID": "alice", "key": "❤️"}, nil)
	h.must("GET", "/v1/chats/"+esc(chatID)+"/messages/"+esc(msgID), nil, &m)
	if rx, _ := m["reactions"].([]any); len(rx) != 1 || rx[0].(obj)["participantID"] != "@fakenet_alice:hachi.local" {
		t.Fatalf("incoming reaction: %v", m)
	}

	// Read: local and sent to the network.
	h.must("POST", "/v1/chats/"+esc(chatID)+"/read", obj{}, nil)
	eventually(t, "read receipt", func() bool {
		h.must("GET", "/_test/sent", nil, &log)
		return len(log.ReadReceipts) == 1 && log.ReadReceipts[0].MessageID == msgID
	})
	h.must("GET", "/v1/chats/"+esc(chatID), nil, &c)
	if c["unreadCount"] != float64(0) || c["isMarkedUnread"] != false {
		t.Fatalf("after read: %v", c)
	}

	// Archive (local, event at once) and unread (local).
	if st := h.do("POST", "/v1/chats/"+esc(chatID)+"/archive", obj{"archived": true}, nil); st != 204 {
		t.Fatalf("archive: %d", st)
	}
	ev := w.next(func(m obj) bool {
		e, _ := m["entries"].([]any)
		return m["type"] == "chat.upserted" && len(e) == 1 && e[0].(obj)["isArchived"] == true
	})
	if ev["seq"] == nil {
		t.Fatalf("event without seq: %v", ev)
	}
	h.must("GET", "/v1/chats/search?inbox=archive", nil, &list)
	if len(list.Items) != 1 {
		t.Fatalf("archive inbox: %v", list.Items)
	}
	h.must("GET", "/v1/chats/search?inbox=primary", nil, &list)
	if len(list.Items) != 0 {
		t.Fatalf("primary inbox: %v", list.Items)
	}
	h.must("POST", "/v1/chats/"+esc(chatID)+"/archive", obj{"archived": false}, nil)
	h.must("POST", "/v1/chats/"+esc(chatID)+"/unread", obj{}, &c)
	if c["isMarkedUnread"] != true || c["isArchived"] != false {
		t.Fatalf("unread: %v", c)
	}

	// Pin (local like archive: nothing goes to the network; answers the chat, with an event at once).
	h.must("GET", "/_test/sent", nil, &log)
	sentBefore := fmt.Sprint(len(log.Messages), len(log.Reactions), len(log.ReadReceipts))
	h.must("POST", "/v1/chats/"+esc(chatID)+"/pin", obj{"pinned": true}, &c)
	if c["isPinned"] != true || c["id"] != chatID {
		t.Fatalf("pin: %v", c)
	}
	ev = w.next(func(m obj) bool {
		e, _ := m["entries"].([]any)
		return m["type"] == "chat.upserted" && len(e) == 1 && e[0].(obj)["isPinned"] == true
	})
	if ev["seq"] == nil {
		t.Fatalf("pin event without seq: %v", ev)
	}
	h.must("GET", "/v1/chats/"+esc(chatID), nil, &c)
	if c["isPinned"] != true || c["isArchived"] != false || c["isMarkedUnread"] != true {
		t.Fatalf("pinned chat: %v", c)
	}
	// Pinning a pinned chat is no error, and still says so at once.
	h.must("POST", "/v1/chats/"+esc(chatID)+"/pin", obj{"pinned": true}, &c)
	if c["isPinned"] != true {
		t.Fatalf("pin again: %v", c)
	}
	w.next(func(m obj) bool { return m["type"] == "chat.upserted" && m["chatID"] == chatID })
	// Someone writes: it stays pinned.
	h.must("POST", "/_test/messages", obj{"chatID": chatID, "senderID": "alice", "text": "still there?"}, nil)
	h.must("GET", "/v1/chats/"+esc(chatID), nil, &c)
	if c["isPinned"] != true {
		t.Fatalf("pinned after a message: %v", c)
	}
	h.must("GET", "/_test/sent", nil, &log)
	if got := fmt.Sprint(len(log.Messages), len(log.Reactions), len(log.ReadReceipts)); got != sentBefore {
		t.Fatalf("pin reached the network: %s, was %s", got, sentBefore)
	}
	// pinned is required and nothing else is taken; an unknown chat is 404.
	for _, body := range []any{obj{}, obj{"pinned": "yes"}, obj{"pinned": true, "archived": true}, nil} {
		if st := h.do("POST", "/v1/chats/"+esc(chatID)+"/pin", body, nil); st != 400 {
			t.Fatalf("pin %v: %d, want 400", body, st)
		}
	}
	if st := h.do("POST", "/v1/chats/"+esc("!nope:hachi.local")+"/pin", obj{"pinned": true}, nil); st != 404 {
		t.Fatalf("pin unknown chat: %d, want 404", st)
	}
	// Unpin, and pin again: it is left pinned for the restart below.
	h.must("POST", "/v1/chats/"+esc(chatID)+"/pin", obj{"pinned": false}, &c)
	if c["isPinned"] != false {
		t.Fatalf("unpin: %v", c)
	}
	w.next(func(m obj) bool {
		e, _ := m["entries"].([]any)
		return m["type"] == "chat.upserted" && len(e) == 1 && e[0].(obj)["isPinned"] == false
	})
	// pinnedOnly lists the owner's pins alone, on both listings and with their other filters; it is a boolean.
	h.must("GET", "/v1/chats?pinnedOnly=true", nil, &list)
	if len(list.Items) != 0 {
		t.Fatalf("pinnedOnly, unpinned: %v", list.Items)
	}
	h.must("POST", "/v1/chats/"+esc(chatID)+"/pin", obj{"pinned": true}, nil)
	for path, want := range map[string]int{
		"/v1/chats?pinnedOnly=true":                           1,
		"/v1/chats?pinnedOnly=false":                          1,
		"/v1/chats/search?pinnedOnly=true&unreadOnly=true":    1,
		"/v1/chats/search?pinnedOnly=true&inbox=archive":      0,
		"/v1/chats/search?pinnedOnly=true&query=ali":          1,
		"/v1/chats/search?pinnedOnly=true&type=group":         0,
		"/v1/chats?pinnedOnly=true&accountIDs=local-nobody_x": 0,
	} {
		h.must("GET", path, nil, &list)
		if len(list.Items) != want || (want == 1 && list.Items[0]["isPinned"] != true) {
			t.Fatalf("%s: %v, want %d", path, list.Items, want)
		}
	}
	if st := h.do("GET", "/v1/chats?pinnedOnly=yes", nil, nil); st != 400 {
		t.Fatalf("pinnedOnly=yes: %d, want 400", st)
	}
	h.must("GET", "/v1/chats/search?unreadOnly=true", nil, &list)
	if len(list.Items) != 1 {
		t.Fatalf("unreadOnly: %v", list.Items)
	}
	h.must("GET", "/v1/chats/search?query=ali&type=single", nil, &list)
	if len(list.Items) != 1 {
		t.Fatalf("title search: %v", list.Items)
	}
	h.must("GET", "/v1/chats/search?query=nobody", nil, &list)
	if len(list.Items) != 0 {
		t.Fatalf("title search miss: %v", list.Items)
	}

	// Message search.
	var found struct {
		Items []obj
		Chats map[string]obj
	}
	h.must("GET", "/v1/messages/search?query=how+are", nil, &found)
	if len(found.Items) != 1 || found.Items[0]["id"] != msgID || found.Chats[chatID] == nil {
		t.Fatalf("search: %+v", found)
	}
	h.must("GET", "/v1/messages/search?query=hi&sender=me", nil, &found)
	if len(found.Items) != 1 || found.Items[0]["id"] != pending {
		t.Fatalf("search sender=me: %+v", found.Items)
	}
	h.must("GET", "/v1/messages/search?query=hello&dateAfter="+url.QueryEscape(time.Now().Add(time.Hour).UTC().Format(time.RFC3339)), nil, &found)
	if len(found.Items) != 0 {
		t.Fatalf("search dateAfter: %+v", found.Items)
	}

	// Attachments both ways. An empty file is refused (a network would send media that cannot open).
	if st, code := h.uploadStatus("empty.png", "image/png", nil); st != 400 || code != "VALIDATION_ERROR" {
		t.Fatalf("empty upload: %d %s", st, code)
	}
	up := h.upload("note.txt", "text/plain", []byte("0123456789abcdef"))
	h.must("POST", "/v1/chats/"+esc(chatID)+"/messages", obj{"attachment": obj{"uploadID": up["uploadID"], "fileName": "note.txt", "mimeType": "text/plain"}}, &sent)
	eventually(t, "attachment sent", func() bool {
		h.must("GET", "/_test/sent", nil, &log)
		return len(log.Messages) == 2 && log.Messages[1].Attachment != nil && log.Messages[1].Attachment.Name == "note.txt"
	})
	h.must("POST", "/_test/messages", obj{"chatID": chatID, "senderID": "alice", "text": "", "attachment": obj{"mime": "image/png", "name": "p.png", "base64": "iVBORw0KGgo="}}, &in)
	h.must("GET", "/v1/chats/"+esc(chatID)+"/messages/"+esc(in["messageID"].(string)), nil, &m)
	atts, _ := m["attachments"].([]any)
	if m["type"] != "IMAGE" || len(atts) != 1 {
		t.Fatalf("incoming image: %v", m)
	}
	src := atts[0].(obj)["srcURL"].(string)
	req, _ := http.NewRequest("GET", h.srv.URL+"/v1/assets/serve?url="+url.QueryEscape(src), nil)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Range", "bytes=1-3")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	if res.StatusCode != 206 || string(body) != "PNG" || res.Header.Get("Content-Type") != "image/png" {
		t.Fatalf("serve range: %d %q %s", res.StatusCode, body, res.Header.Get("Content-Type"))
	}
	if st := h.do("GET", "/v1/assets/serve?url="+url.QueryEscape("file:///etc/passwd"), nil, nil); st != 404 {
		t.Fatalf("file:// served: %d", st)
	}

	// A refused send fails (FAIL_PERMANENT) instead of hanging pending.
	if st := h.do("POST", "/v1/chats/"+esc(chatID)+"/messages", obj{"text": fakenet.FailText}, &sent); st != 403 || sent["code"] != "NOT_SENT" {
		t.Fatalf("refused send: %d %v", st, sent)
	}
	h.must("GET", "/v1/chats/"+esc(chatID)+"/messages", nil, &msgs)
	if ss, _ := msgs.Items[0]["sendStatus"].(obj); ss["status"] != "FAIL_PERMANENT" {
		t.Fatalf("refused send: %v", msgs.Items[0])
	}

	// Replay: a new socket asking for everything since seq 0 gets the history again.
	zero := int64(0)
	w2 := h.ws(&zero)
	w2.next(func(m obj) bool { return m["type"] == "message.upserted" && hasID(m, msgID) })
	w2.close()

	// The network kills the session: the account needs a reconnect.
	h.must("POST", "/_test/disconnect", obj{"loginID": "qruser", "state": "BAD_CREDENTIALS"}, nil)
	h.must("GET", "/v1/accounts/local-fakenet_qruser", nil, &acc)
	if acc["status"] != "reconnect_required" {
		t.Fatalf("after bad credentials: %v", acc)
	}

	// Restart on the same data: same IDs, same history, the login comes back.
	w.close()
	h.stop()
	h = start(t, dir)
	defer h.stop()
	// fakenet's world is in memory: recreate the chat under the same network ID.
	h.must("GET", "/v1/chats/"+esc(chatID), nil, &c)
	// The owner's pin is kept on disk with the chat.
	if c["isPinned"] != true {
		t.Fatalf("pin after restart: %v", c)
	}
	h.must("GET", "/v1/chats/"+esc(chatID)+"/messages/"+esc(msgID), nil, &m)
	if m["text"] != "hello there, how are you" {
		t.Fatalf("after restart: %v", m)
	}
	eventually(t, "login reconnects", func() bool {
		h.must("GET", "/v1/accounts/local-fakenet_qruser", nil, &acc)
		return acc["status"] == "connected"
	})

	// Remove the account: its chats go too.
	var login obj
	h.must("GET", "/v1/bridges/local-fakenet/logins/qruser", nil, &login)
	if fmt.Sprint(login["removeScopes"]) != "[current-device]" {
		t.Fatalf("login: %v", login)
	}
	h.must("POST", "/v1/bridges/local-fakenet/logins/qruser/remove", obj{"scope": "current-device"}, nil)
	h.must("GET", "/v1/chats", nil, &list)
	if len(list.Items) != 0 {
		t.Fatalf("chats after remove: %v", list.Items)
	}
	var accs []obj
	h.must("GET", "/v1/accounts", nil, &accs)
	if len(accs) != 0 {
		t.Fatalf("accounts after remove: %v", accs)
	}
}

// uploadStatus posts a file and gives the HTTP status and error code (no check).
func (h *harness) uploadStatus(name, mime string, data []byte) (int, string) {
	h.t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, _ := mw.CreateFormFile("file", name)
	_, _ = fw.Write(data)
	_ = mw.WriteField("mimeType", mime)
	_ = mw.Close()
	req, _ := http.NewRequest("POST", h.srv.URL+"/v1/assets/upload", &buf)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	defer res.Body.Close()
	var out obj
	_ = json.NewDecoder(res.Body).Decode(&out)
	code, _ := out["code"].(string)
	return res.StatusCode, code
}

func (h *harness) upload(name, mime string, data []byte) obj {
	h.t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, _ := mw.CreateFormFile("file", name)
	_, _ = fw.Write(data)
	_ = mw.WriteField("mimeType", mime)
	_ = mw.Close()
	req, _ := http.NewRequest("POST", h.srv.URL+"/v1/assets/upload", &buf)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	defer res.Body.Close()
	var out obj
	_ = json.NewDecoder(res.Body).Decode(&out)
	if res.StatusCode != 200 || out["uploadID"] == nil || out["fileSize"] != float64(len(data)) {
		h.t.Fatalf("upload: %d %v", res.StatusCode, out)
	}
	return out
}

func TestPasswordLogin(t *testing.T) {
	h := start(t, t.TempDir())
	defer h.stop()
	var s obj
	h.must("POST", "/v1/bridges/local-fakenet/login-sessions", obj{"flowID": "password"}, &s)
	step := s["currentStep"].(obj)
	fields := step["fields"].([]any)
	if s["status"] != "waiting_for_input" || len(fields) != 2 || fields[0].(obj)["id"] != "username" || fields[1].(obj)["type"] != "password" {
		t.Fatalf("password step: %v", s)
	}
	path := "/v1/bridges/local-fakenet/login-sessions/" + s["loginSessionID"].(string) + "/steps/" + esc(step["stepID"].(string))
	if st := h.do("POST", path, obj{"type": "user_input", "fields": obj{"username": "bob"}}, nil); st != 400 {
		t.Fatalf("missing field: %d", st)
	}
	var out obj
	h.must("POST", path, obj{"type": "user_input", "fields": obj{"username": "Bob", "password": "hunter2"}}, &out)
	if out["status"] != "complete" || out["accountID"] != "local-fakenet_bob" {
		t.Fatalf("password login: %v", out)
	}

	// A wrong password shows the same step again with the network's code (Beeper's retry).
	h.must("POST", "/v1/bridges/local-fakenet/login-sessions", obj{"flowID": "password"}, &s)
	path = "/v1/bridges/local-fakenet/login-sessions/" + s["loginSessionID"].(string) + "/steps/" + esc(step["stepID"].(string))
	h.must("POST", path, obj{"type": "user_input", "fields": obj{"username": "eve", "password": "nope"}}, &out)
	if out["status"] != "waiting_for_input" || out["error"].(obj)["code"] != "FI.MAU.LOGIN_INVALID" || out["currentStep"].(obj)["stepID"] != step["stepID"] {
		t.Fatalf("wrong password: %v", out)
	}
	h.must("DELETE", "/v1/bridges/local-fakenet/login-sessions/"+s["loginSessionID"].(string), nil, nil)

	// QR failure.
	h.must("POST", "/v1/bridges/local-fakenet/login-sessions", obj{"flowID": "qr"}, &s)
	h.must("POST", "/_test/login/fail", obj{"sessionID": s["loginSessionID"], "code": "FI.MAU.FAKENET.QR_EXPIRED"}, &out)
	if out["status"] != "failed" || out["error"].(obj)["code"] != "FI.MAU.FAKENET.QR_EXPIRED" {
		t.Fatalf("qr failure: %v", out)
	}

	// Cancel.
	h.must("POST", "/v1/bridges/local-fakenet/login-sessions", obj{"flowID": "qr"}, &s)
	h.must("DELETE", "/v1/bridges/local-fakenet/login-sessions/"+s["loginSessionID"].(string), nil, &out)
	h.must("GET", "/v1/bridges/local-fakenet/login-sessions/"+s["loginSessionID"].(string), nil, &out)
	if out["status"] != "cancelled" {
		t.Fatalf("cancelled: %v", out)
	}

	// Test reset logs everything out.
	h.must("POST", "/_test/reset", nil, nil)
	var accs []obj
	h.must("GET", "/v1/accounts", nil, &accs)
	if len(accs) != 0 {
		t.Fatalf("after reset: %v", accs)
	}
}

// A network's LoginError says what a sign-in error means: the session ends with its code and words (X's
// Cloudflare challenge on hachi-bridged in the cloud); an error it does not know keeps the connector's own.
func TestLoginErrorHook(t *testing.T) {
	h := start(t, t.TempDir(), func(n *bridges.Network) {
		n.LoginError = func(err error) error {
			if strings.Contains(err.Error(), "FakeNet refused") {
				return fmt.Errorf("%w: %w", bridgev2.RespError{ErrCode: "HACHI.TEST_BLOCKED", Err: "Blocked by a security check", StatusCode: http.StatusBadGateway}, err)
			}
			return err
		}
	})
	defer h.stop()
	var s, out obj
	h.must("POST", "/v1/bridges/local-fakenet/login-sessions", obj{"flowID": "qr"}, &s)
	h.must("POST", "/_test/login/fail", obj{"sessionID": s["loginSessionID"], "code": "FI.MAU.FAKENET.QR_EXPIRED"}, &out)
	if out["status"] != "failed" || out["error"].(obj)["code"] != "HACHI.TEST_BLOCKED" || out["error"].(obj)["message"] != "Blocked by a security check" {
		t.Fatalf("translated: %v", out)
	}
	// A wrong password is not the hook's: the same step again with the network's code.
	h.must("POST", "/v1/bridges/local-fakenet/login-sessions", obj{"flowID": "password"}, &s)
	step := s["currentStep"].(obj)
	path := "/v1/bridges/local-fakenet/login-sessions/" + s["loginSessionID"].(string) + "/steps/" + esc(step["stepID"].(string))
	h.must("POST", path, obj{"type": "user_input", "fields": obj{"username": "eve", "password": "nope"}}, &out)
	if out["status"] != "waiting_for_input" || out["error"].(obj)["code"] != "FI.MAU.LOGIN_INVALID" {
		t.Fatalf("wrong password: %v", out)
	}
}

func TestDebugEndpoints(t *testing.T) {
	h := start(t, t.TempDir())
	res, _ := http.Get(h.srv.URL + "/v1/debug/memory")
	if res.StatusCode != 401 {
		t.Fatalf("debug memory without token: %d", res.StatusCode)
	}
	var mem obj
	h.must("GET", "/v1/debug/memory", nil, &mem)
	if mem["heapAlloc"].(float64) <= 0 || mem["sys"].(float64) < mem["heapAlloc"].(float64) || mem["goroutines"].(float64) < 1 {
		t.Fatalf("memory: %v", mem)
	}
	for _, p := range []string{"heap", "goroutine"} {
		req, _ := http.NewRequest("GET", h.srv.URL+"/v1/debug/pprof/"+p+"?debug=1", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		res, err := http.DefaultClient.Do(req)
		if err != nil || res.StatusCode != 200 {
			t.Fatalf("pprof %s: %v %v", p, err, res)
		}
		body, _ := io.ReadAll(res.Body)
		if !strings.Contains(string(body), "profile") && !strings.Contains(string(body), "goroutine") {
			t.Fatalf("pprof %s body: %.200s", p, body)
		}
	}
	if code := h.do("GET", "/v1/debug/pprof/cmdline", nil, nil); code != 404 {
		t.Fatalf("unknown profile: %d", code)
	}
}

// Signing an account in again as somebody else: the old account is signed out (as bridgev2 does), but a network that says
// KeepOverridden (WhatsApp, task #566) keeps both.
func TestReconnectedAsAnotherAccount(t *testing.T) {
	for _, keep := range []bool{false, true} {
		t.Run(fmt.Sprintf("keep=%v", keep), func(t *testing.T) {
			h := start(t, t.TempDir(), func(n *bridges.Network) { n.KeepOverridden = keep })
			defer h.stop()
			login := func(user string, body obj) {
				var s, out obj
				h.must("POST", "/v1/bridges/local-fakenet/login-sessions", body, &s)
				step := s["currentStep"].(obj)
				h.must("POST", "/v1/bridges/local-fakenet/login-sessions/"+s["loginSessionID"].(string)+"/steps/"+esc(step["stepID"].(string)),
					obj{"type": "user_input", "fields": obj{"username": user, "password": "hunter2"}}, &out)
				if out["status"] != "complete" {
					t.Fatalf("login as %s: %v", user, out)
				}
			}
			login("bob", obj{"flowID": "password"})
			login("carol", obj{"flowID": "password", "accountID": "local-fakenet_bob"})
			want := "local-fakenet_carol"
			if keep {
				want = "local-fakenet_bob local-fakenet_carol"
			}
			var have string
			eventually(t, "the accounts to be "+want, func() bool {
				var accs []obj
				h.must("GET", "/v1/accounts", nil, &accs)
				var ids []string
				for _, a := range accs {
					ids = append(ids, a["accountID"].(string))
				}
				have = strings.Join(ids, " ")
				return have == want
			})
		})
	}
}

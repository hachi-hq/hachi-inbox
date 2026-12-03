// Package testcontrol is the /_test API that drives fakenet from outside the process. The
// production binary never has it: cmd/hachi-bridged mounts it only when built with
// `-tags testcontrol` (and the Go tests mount it directly).
package testcontrol

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/status"
	"maunium.net/go/mautrix/id"

	"github.com/hachi-hq/hachi-inbox/bridged/internal/app"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/bridges"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/fakenet"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/ids"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/login"
)

// BridgeID is fakenet's bridge.
const BridgeID = "local-fakenet"

type Control struct {
	Net *fakenet.Connector
	App *app.App
}

// Mount adds the /_test routes.
func Mount(fn *fakenet.Connector) func(a *app.App, mux *http.ServeMux) {
	return func(a *app.App, mux *http.ServeMux) {
		c := &Control{Net: fn, App: a}
		mux.HandleFunc("POST /_test/reset", c.wrap(c.reset))
		mux.HandleFunc("POST /_test/chats", c.wrap(c.chats))
		mux.HandleFunc("POST /_test/messages", c.wrap(c.messages))
		mux.HandleFunc("POST /_test/reactions", c.wrap(c.reactions))
		mux.HandleFunc("POST /_test/receipts", c.wrap(c.receipts))
		mux.HandleFunc("POST /_test/typing", c.wrap(c.typing))
		mux.HandleFunc("POST /_test/login/scan", c.wrap(c.scan))
		mux.HandleFunc("POST /_test/login/fail", c.wrap(c.fail))
		mux.HandleFunc("GET /_test/sent", c.wrap(c.sent))
		mux.HandleFunc("POST /_test/disconnect", c.wrap(c.disconnect))
	}
}

type httpErr struct {
	status int
	msg    string
}

func (e *httpErr) Error() string { return e.msg }

func badReq(msg string) error { return &httpErr{http.StatusBadRequest, msg} }

func (c *Control) wrap(h func(w http.ResponseWriter, r *http.Request) (any, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		out, err := h(w, r)
		w.Header().Set("Content-Type", "application/json")
		if err != nil {
			st := http.StatusInternalServerError
			var he *httpErr
			if errors.As(err, &he) {
				st = he.status
			}
			w.WriteHeader(st)
			_ = json.NewEncoder(w).Encode(map[string]string{"message": err.Error(), "code": "TEST_CONTROL"})
			return
		}
		_ = json.NewEncoder(w).Encode(out)
	}
}

func read(r *http.Request, v any) error {
	body, _ := io.ReadAll(io.LimitReader(r.Body, 64<<20))
	if strings.TrimSpace(string(body)) == "" {
		return nil
	}
	if err := json.Unmarshal(body, v); err != nil {
		return badReq("bad JSON: " + err.Error())
	}
	return nil
}

func (c *Control) bridge() (*bridges.Bridge, error) {
	for _, b := range c.App.Bridges {
		if b.Net.BridgeID == BridgeID {
			return b, nil
		}
	}
	return nil, badReq("fakenet is not running (start with --networks fakenet)")
}

// reset logs every fakenet login out, forgets the fake world and empties the store.
func (c *Control) reset(w http.ResponseWriter, r *http.Request) (any, error) {
	ctx := r.Context()
	c.App.Logins.Cleanup()
	for _, b := range c.App.Bridges {
		for _, ul := range b.Logins(ctx) {
			ul.Delete(ctx, status.BridgeState{StateEvent: status.StateLoggedOut, Reason: "TEST_RESET"}, bridgev2.DeleteOpts{LogoutRemote: true, BlockingCleanup: true})
		}
	}
	c.Net.Reset()
	c.App.Hub.Flush()
	if err := c.App.Store.Reset(ctx); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true}, nil
}

// netChat finds a fakenet chat by its network ID or by its API chat ID.
func (c *Control) netChat(ctx context.Context, chatID string) (*fakenet.Chat, error) {
	if ch := c.Net.Chat(chatID); ch != nil {
		return ch, nil
	}
	if room, err := c.App.Store.GetRoom(ctx, chatID); err == nil {
		if ch := c.Net.Chat(room.PortalID); ch != nil {
			return ch, nil
		}
	}
	return nil, &httpErr{http.StatusNotFound, "no such chat " + chatID}
}

func (c *Control) chats(w http.ResponseWriter, r *http.Request) (any, error) {
	var body struct {
		ChatID       string                `json:"chatID"`
		LoginID      string                `json:"loginID"`
		Title        string                `json:"title"`
		Type         string                `json:"type"`
		Participants []fakenet.Participant `json:"participants"`
	}
	if err := read(r, &body); err != nil {
		return nil, err
	}
	if _, err := c.bridge(); err != nil {
		return nil, err
	}
	if body.Type != "" && body.Type != "single" && body.Type != "group" {
		return nil, badReq("type must be single or group")
	}
	ch, err := c.Net.CreateChat(r.Context(), body.LoginID, body.ChatID, body.Title, body.Type == "group", body.Participants)
	if err != nil {
		return nil, badReq(err.Error())
	}
	return map[string]any{"chatID": ids.Room(BridgeID, ch.ID, ch.LoginID), "networkChatID": ch.ID, "loginID": ch.LoginID}, nil
}

// netMessageID turns an API message ID into the network's (or passes a network ID through).
// Messages sent through the API have their network ID only in bridgev2's table, by event ID.
func (c *Control) netMessageID(ctx context.Context, msgID string) string {
	if strings.HasPrefix(msgID, "$") {
		if e, err := c.App.Store.GetEvent(ctx, msgID); err == nil && e.NetMsgID != "" {
			return e.NetMsgID
		}
		if b, err := c.bridge(); err == nil {
			if m, err := b.BR.DB.Message.GetPartByMXID(ctx, id.EventID(msgID)); err == nil && m != nil {
				return string(m.ID)
			}
		}
	}
	return msgID
}

func parseTS(raw json.RawMessage) (time.Time, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return time.Time{}, nil
	}
	var ms int64
	if json.Unmarshal(raw, &ms) == nil {
		return time.UnixMilli(ms), nil
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return time.Parse(time.RFC3339Nano, s)
	}
	return time.Time{}, badReq("ts must be milliseconds or an ISO date")
}

func (c *Control) messages(w http.ResponseWriter, r *http.Request) (any, error) {
	var body struct {
		ChatID     string              `json:"chatID"`
		SenderID   string              `json:"senderID"`
		Text       string              `json:"text"`
		TS         json.RawMessage     `json:"ts"`
		ReplyTo    string              `json:"replyTo"`
		Attachment *fakenet.Attachment `json:"attachment"`
		Share      bool                `json:"share"`
	}
	if err := read(r, &body); err != nil {
		return nil, err
	}
	ctx := r.Context()
	ch, err := c.netChat(ctx, body.ChatID)
	if err != nil {
		return nil, err
	}
	ts, err := parseTS(body.TS)
	if err != nil {
		return nil, err
	}
	in := fakenet.Incoming{ChatID: ch.ID, SenderID: body.SenderID, Text: body.Text, TS: ts, Attachment: body.Attachment, Share: body.Share}
	if body.ReplyTo != "" {
		in.ReplyTo = c.netMessageID(ctx, body.ReplyTo)
	}
	ch, msgID, err := c.Net.Receive(ctx, in)
	if err != nil {
		return nil, badReq(err.Error())
	}
	roomID := ids.Room(BridgeID, ch.ID, ch.LoginID)
	return map[string]any{"messageID": ids.Event(roomID, msgID, ""), "networkMessageID": msgID, "chatID": roomID}, nil
}

func (c *Control) reactions(w http.ResponseWriter, r *http.Request) (any, error) {
	var body struct {
		ChatID    string `json:"chatID"`
		MessageID string `json:"messageID"`
		SenderID  string `json:"senderID"`
		Key       string `json:"key"`
	}
	if err := read(r, &body); err != nil {
		return nil, err
	}
	ctx := r.Context()
	ch, err := c.netChat(ctx, body.ChatID)
	if err != nil {
		return nil, err
	}
	if body.Key == "" {
		return nil, badReq("key is required")
	}
	if err = c.Net.React(ctx, ch.ID, body.SenderID, c.netMessageID(ctx, body.MessageID), body.Key); err != nil {
		return nil, badReq(err.Error())
	}
	return map[string]any{"ok": true}, nil
}

func (c *Control) receipts(w http.ResponseWriter, r *http.Request) (any, error) {
	var body struct {
		ChatID    string          `json:"chatID"`
		MessageID string          `json:"messageID"`
		SenderID  string          `json:"senderID"`
		TS        json.RawMessage `json:"ts"`
	}
	if err := read(r, &body); err != nil {
		return nil, err
	}
	ctx := r.Context()
	ch, err := c.netChat(ctx, body.ChatID)
	if err != nil {
		return nil, err
	}
	if body.MessageID == "" {
		return nil, badReq("messageID is required")
	}
	ts, err := parseTS(body.TS)
	if err != nil {
		return nil, err
	}
	if err = c.Net.Read(ctx, ch.ID, body.SenderID, c.netMessageID(ctx, body.MessageID), ts); err != nil {
		return nil, badReq(err.Error())
	}
	return map[string]any{"ok": true}, nil
}

func (c *Control) typing(w http.ResponseWriter, r *http.Request) (any, error) {
	var body struct {
		ChatID    string `json:"chatID"`
		SenderID  string `json:"senderID"`
		TimeoutMS int64  `json:"timeoutMs"`
	}
	if err := read(r, &body); err != nil {
		return nil, err
	}
	ctx := r.Context()
	ch, err := c.netChat(ctx, body.ChatID)
	if err != nil {
		return nil, err
	}
	if body.TimeoutMS < 0 {
		return nil, badReq("timeoutMs must not be negative")
	}
	if err = c.Net.Typing(ctx, ch.ID, body.SenderID, time.Duration(body.TimeoutMS)*time.Millisecond); err != nil {
		return nil, badReq(err.Error())
	}
	return map[string]any{"ok": true}, nil
}

func (c *Control) session(sessionID string) (*login.Session, *fakenet.QRLogin, error) {
	s := c.App.Logins.Get("", sessionID)
	if s == nil {
		return nil, nil, &httpErr{http.StatusNotFound, "no such login session"}
	}
	qr, _ := s.Process().(*fakenet.QRLogin)
	return s, qr, nil
}

// waitSettled waits a little for a session to leave waiting_for_display after the phone acted.
func waitSettled(s *login.Session) map[string]any {
	deadline := time.Now().Add(5 * time.Second)
	for {
		v := s.View()
		if v["status"] != login.WaitingDisplay || time.Now().After(deadline) {
			return v
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func (c *Control) scan(w http.ResponseWriter, r *http.Request) (any, error) {
	var body struct {
		SessionID string `json:"sessionID"`
		LoginID   string `json:"loginID"`
		Name      string `json:"name"`
	}
	if err := read(r, &body); err != nil {
		return nil, err
	}
	s, qr, err := c.session(body.SessionID)
	if err != nil {
		return nil, err
	}
	if qr == nil {
		return nil, badReq("not a fakenet QR login")
	}
	qr.Scan(body.LoginID, body.Name)
	return waitSettled(s), nil
}

func (c *Control) fail(w http.ResponseWriter, r *http.Request) (any, error) {
	var body struct {
		SessionID string `json:"sessionID"`
		Code      string `json:"code"`
	}
	if err := read(r, &body); err != nil {
		return nil, err
	}
	s, qr, err := c.session(body.SessionID)
	if err != nil {
		return nil, err
	}
	if qr == nil {
		return nil, badReq("not a fakenet QR login")
	}
	qr.Fail(body.Code)
	return waitSettled(s), nil
}

func (c *Control) sent(w http.ResponseWriter, r *http.Request) (any, error) {
	return c.Net.Sent(), nil
}

func (c *Control) disconnect(w http.ResponseWriter, r *http.Request) (any, error) {
	var body struct {
		LoginID string `json:"loginID"`
		State   string `json:"state"`
		Message string `json:"message"`
	}
	if err := read(r, &body); err != nil {
		return nil, err
	}
	if body.State == "" {
		body.State = string(status.StateBadCredentials)
	}
	if err := c.Net.Disconnect(body.LoginID, strings.ToUpper(body.State), body.Message); err != nil {
		return nil, badReq(err.Error())
	}
	// Bridge states are sent asynchronously: wait until it is recorded.
	loginID := body.LoginID
	deadline := time.Now().Add(5 * time.Second)
	for loginID != "" && time.Now().Before(deadline) {
		if st := c.App.Store.GetAccountState(r.Context(), BridgeID, loginID); strings.EqualFold(st.State, body.State) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	return map[string]any{"ok": true}, nil
}

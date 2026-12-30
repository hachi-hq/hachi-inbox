// Package ws is /v1/ws: Beeper's event socket (ready, subscriptions.set → subscriptions.updated,
// chat.upserted, chat.deleted, message.upserted, message.deleted, app.state.updated). Unlike
// Beeper it never loses events: every event gets a global seq and goes into a 7-day log
// (store.ws_log), and subscriptions.set may carry `since` to replay from it. Our own chat.typing
// (typing.go) is the one event that is live only: no seq, never logged or replayed.
package ws

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/rs/zerolog"

	"github.com/hachi-hq/hachi-inbox/bridged/internal/store"
)

// Renderer builds the entries of events (the views of chats and messages) and the app state.
type Renderer interface {
	ChatEntry(ctx context.Context, chatID string) (json.RawMessage, bool)
	MessageEntries(ctx context.Context, chatID string, ids []string) []json.RawMessage
	AppState(ctx context.Context) string
	// TypingEntries are chat.typing's people (their participant IDs as in senderID, and names) for these
	// users; false when the chat is not known. The owner is left out.
	TypingEntries(ctx context.Context, chatID string, users []string) ([]json.RawMessage, bool)
}

// LogRetention is how long events stay replayable.
const LogRetention = 7 * 24 * time.Hour

type pending struct {
	chat        bool
	chatDeleted bool
	msgs        []string
	msgSeen     map[string]bool
	msgDeleted  []string
	// typing: the chat's typing changed (typing.go), sent after its messages, so a message comes before
	// the end of typing it brings.
	typing bool
}

type Hub struct {
	store  *store.Store
	render Renderer
	log    zerolog.Logger
	// Delay coalesces bursts (a history sync writes thousands of events) into fewer events.
	Delay time.Duration
	// First is the wait when nothing was sent for Delay: one new message goes at once, with what its own write
	// brings (the chat after the message), and only a burst waits (task #585).
	First time.Duration

	mu       sync.Mutex // guards everything below; held while logging and fanning out
	pend     map[string]*pending
	order    []string
	timer    *time.Timer
	last     time.Time // when the last batch went
	clients  map[*client]struct{}
	appState string
	closed   bool
	typing   map[string]*typingChat
}

func NewHub(st *store.Store, render Renderer, log zerolog.Logger) *Hub {
	return &Hub{store: st, render: render, log: log, Delay: 50 * time.Millisecond, First: 5 * time.Millisecond, pend: map[string]*pending{}, clients: map[*client]struct{}{}, typing: map[string]*typingChat{}}
}

// pendLocked is what is pending for a chat, added to the flush order the first time.
func (h *Hub) pendLocked(chatID string) *pending {
	p := h.pend[chatID]
	if p == nil {
		p = &pending{msgSeen: map[string]bool{}}
		h.pend[chatID] = p
		h.order = append(h.order, chatID)
	}
	return p
}

// Notify takes a store change (store.SetNotifier). After Close a change is still logged (at once,
// with no one to send it to): the bridges may write for seconds while they stop, and a change
// with no seq would be missed by a client resuming with since, with no replay.gap to say so.
func (h *Hub) Notify(c store.Change) {
	h.mu.Lock()
	p := h.pendLocked(c.ChatID)
	switch c.Kind {
	case store.ChatUpserted:
		p.chat = true
	case store.ChatDeleted:
		p.chatDeleted = true
	case store.MessageUpserted:
		for _, id := range c.MessageIDs {
			if !p.msgSeen[id] {
				p.msgSeen[id] = true
				p.msgs = append(p.msgs, id)
			}
		}
	case store.MessageDeleted:
		p.msgDeleted = append(p.msgDeleted, c.MessageIDs...)
	}
	if c.Immediate || h.closed {
		h.flushLocked()
	} else if h.timer == nil {
		h.timer = time.AfterFunc(h.waitLocked(), h.Flush)
	}
	h.mu.Unlock()
}

// waitLocked is how long the next batch waits: First after a quiet Delay, else what is left of Delay since the last.
func (h *Hub) waitLocked() time.Duration {
	return max(h.First, h.Delay-time.Since(h.last))
}

// Flush sends everything pending now.
func (h *Hub) Flush() {
	h.mu.Lock()
	h.flushLocked()
	h.mu.Unlock()
}

func (h *Hub) flushLocked() {
	if h.timer != nil {
		h.timer.Stop()
		h.timer = nil
	}
	pend, order := h.pend, h.order
	if len(order) > 0 {
		h.last = time.Now()
	}
	h.pend, h.order = map[string]*pending{}, nil
	ctx := context.Background()
	for _, chatID := range order {
		p := pend[chatID]
		if p.chatDeleted {
			h.forgetTypingLocked(chatID)
			h.publishLocked(ctx, "chat.deleted", chatID, []string{chatID}, nil)
			continue
		}
		if len(p.msgs) > 0 {
			entries := h.render.MessageEntries(ctx, chatID, p.msgs)
			if len(entries) > 0 {
				ids := make([]string, 0, len(entries))
				for _, e := range entries {
					var head struct {
						ID string `json:"id"`
					}
					_ = json.Unmarshal(e, &head)
					ids = append(ids, head.ID)
				}
				h.publishLocked(ctx, "message.upserted", chatID, ids, entries)
			}
		}
		if len(p.msgDeleted) > 0 {
			h.publishLocked(ctx, "message.deleted", chatID, p.msgDeleted, nil)
		}
		if p.chat {
			if entry, ok := h.render.ChatEntry(ctx, chatID); ok {
				h.publishLocked(ctx, "chat.upserted", chatID, []string{chatID}, []json.RawMessage{entry})
			}
		}
		if p.typing {
			h.publishTypingLocked(ctx, chatID)
		}
	}
}

// domainEvent is WSDomainEventMessage. Seq is filled in after logging.
type domainEvent struct {
	Type    string            `json:"type"`
	Seq     int64             `json:"seq"`
	TS      string            `json:"ts"`
	ChatID  string            `json:"chatID"`
	IDs     []string          `json:"ids"`
	Entries []json.RawMessage `json:"entries,omitempty"`
}

func isoNow(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05.000Z") }

func (h *Hub) publishLocked(ctx context.Context, typ, chatID string, ids []string, entries []json.RawMessage) {
	now := time.Now()
	evt := domainEvent{Type: typ, TS: isoNow(now), ChatID: chatID, IDs: ids, Entries: entries}
	raw, _ := json.Marshal(evt)
	seq, err := h.store.AppendLog(ctx, now.UnixMilli(), typ, chatID, string(raw))
	if errors.Is(err, store.ErrNotFound) {
		return // the chat was deleted meanwhile: chat.deleted says so
	}
	if err != nil {
		h.log.Err(err).Str("type", typ).Msg("Failed to log ws event")
		return
	}
	evt.Seq = seq
	raw, _ = json.Marshal(evt)
	for c := range h.clients {
		if c.wants(chatID) {
			c.push(raw)
		}
	}
}

// SetAppState records Beeper's app state ("ready", "needs-first-sync", ...) and tells clients
// that asked for it.
func (h *Hub) SetAppState(state string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if state == h.appState {
		return
	}
	h.appState = state
	if h.closed {
		return
	}
	raw := h.appStateLocked(context.Background(), state)
	if raw == nil {
		return
	}
	for c := range h.clients {
		if c.appState {
			c.push(raw)
		}
	}
}

type appStateEvent struct {
	Type     string `json:"type"`
	Seq      int64  `json:"seq"`
	TS       string `json:"ts"`
	AppState struct {
		State string    `json:"state"`
		E2EE  e2eeState `json:"e2ee"`
	} `json:"appState"`
}

// e2eeState is required by the spec. There is no Matrix encryption here, so everything is
// "done" exactly when the app is ready (as Beeper reports it once set up).
type e2eeState struct {
	Initialized            bool        `json:"initialized"`
	SecretStorage          bool        `json:"secretStorage"`
	CrossSigning           bool        `json:"crossSigning"`
	Verified               bool        `json:"verified"`
	Secrets                e2eeSecrets `json:"secrets"`
	KeyBackup              bool        `json:"keyBackup"`
	FirstSyncDone          bool        `json:"firstSyncDone"`
	HasBackedUpRecoveryKey bool        `json:"hasBackedUpRecoveryKey"`
}

type e2eeSecrets struct {
	MasterKey       bool `json:"masterKey"`
	SelfSigningKey  bool `json:"selfSigningKey"`
	UserSigningKey  bool `json:"userSigningKey"`
	MegolmBackupKey bool `json:"megolmBackupKey"`
	RecoveryKey     bool `json:"recoveryKey"`
}

func e2eeFor(state string) e2eeState {
	r := state == "ready"
	return e2eeState{Initialized: r, SecretStorage: r, CrossSigning: r, Verified: r, KeyBackup: r, FirstSyncDone: r, HasBackedUpRecoveryKey: r,
		Secrets: e2eeSecrets{MasterKey: r, SelfSigningKey: r, UserSigningKey: r, MegolmBackupKey: r, RecoveryKey: r}}
}

// appStateLocked logs an app.state.updated event and returns it with its seq.
func (h *Hub) appStateLocked(ctx context.Context, state string) []byte {
	now := time.Now()
	evt := appStateEvent{Type: "app.state.updated", TS: isoNow(now)}
	evt.AppState.State = state
	evt.AppState.E2EE = e2eeFor(state)
	raw, _ := json.Marshal(evt)
	seq, err := h.store.AppendLog(ctx, now.UnixMilli(), evt.Type, "", string(raw))
	if err != nil {
		h.log.Err(err).Msg("Failed to log app state")
		return nil
	}
	evt.Seq = seq
	raw, _ = json.Marshal(evt)
	return raw
}

// Prune drops log entries past retention. Run it now and then.
func (h *Hub) Prune(ctx context.Context) error {
	return h.store.PruneLog(ctx, time.Now().Add(-LogRetention).UnixMilli())
}

// Close disconnects every client. Later changes are only logged (see Notify).
func (h *Hub) Close() {
	h.mu.Lock()
	h.flushLocked()
	h.closed = true
	for chatID := range h.typing {
		h.forgetTypingLocked(chatID)
	}
	clients := h.clients
	h.clients = map[*client]struct{}{}
	h.mu.Unlock()
	for c := range clients {
		c.close(websocket.StatusGoingAway, "shutting down")
	}
}

// ClientCount is how many sockets are connected.
func (h *Hub) ClientCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.clients)
}

// maxQueue is how many unsent messages a client may lag behind before it is dropped.
const maxQueue = 200_000

type client struct {
	conn *websocket.Conn

	mu       sync.Mutex
	queue    [][]byte
	wake     chan struct{}
	done     chan struct{}
	closeErr bool
	subs     map[string]bool
	all      bool
	appState bool
}

func (c *client) wants(chatID string) bool { return c.all || c.subs[chatID] }

func (c *client) push(msg []byte) {
	c.mu.Lock()
	if c.closeErr {
		c.mu.Unlock()
		return
	}
	if len(c.queue) >= maxQueue {
		c.closeErr = true
		c.mu.Unlock()
		go c.close(websocket.StatusPolicyViolation, "client too slow")
		return
	}
	c.queue = append(c.queue, msg)
	c.mu.Unlock()
	select {
	case c.wake <- struct{}{}:
	default:
	}
}

func (c *client) close(code websocket.StatusCode, reason string) {
	_ = c.conn.Close(code, reason)
}

func (c *client) writer(ctx context.Context) {
	for {
		c.mu.Lock()
		q := c.queue
		c.queue = nil
		c.mu.Unlock()
		for _, msg := range q {
			wctx, cancel := context.WithTimeout(ctx, 30*time.Second)
			err := c.conn.Write(wctx, websocket.MessageText, msg)
			cancel()
			if err != nil {
				c.close(websocket.StatusInternalError, "write failed")
				return
			}
		}
		select {
		case <-c.wake:
		case <-c.done:
			return
		case <-ctx.Done():
			return
		}
	}
}

// ServeHTTP upgrades and runs one socket. Auth is checked by the caller.
func (h *Hub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
	if err != nil {
		return
	}
	conn.SetReadLimit(1 << 20)
	c := &client{conn: conn, wake: make(chan struct{}, 1), done: make(chan struct{}), subs: map[string]bool{}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		c.close(websocket.StatusGoingAway, "shutting down")
		return
	}
	h.clients[c] = struct{}{}
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		delete(h.clients, c)
		h.mu.Unlock()
		close(c.done)
		c.close(websocket.StatusNormalClosure, "")
	}()
	go c.writer(ctx)
	go func() {
		// Keepalive, so idle proxies and the client notice a dead peer.
		t := time.NewTicker(30 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-t.C:
				pctx, pcancel := context.WithTimeout(ctx, 15*time.Second)
				err := conn.Ping(pctx)
				pcancel()
				if err != nil {
					c.close(websocket.StatusGoingAway, "ping timeout")
					return
				}
			case <-ctx.Done():
				return
			}
		}
	}()
	c.push([]byte(`{"type":"ready","version":1,"chatIDs":[]}`))
	for {
		_, data, err := conn.Read(ctx)
		if err != nil {
			return
		}
		h.command(ctx, c, data)
	}
}

type subscribe struct {
	Type      string        `json:"type"`
	RequestID *string       `json:"requestID,omitempty"`
	ChatIDs   []string      `json:"chatIDs"`
	App       *appSubscribe `json:"app,omitempty"`
	Since     *int64        `json:"since,omitempty"`
}

type appSubscribe struct {
	State bool `json:"state"`
}

func errorMsg(requestID *string, code, message string) []byte {
	out := map[string]any{"type": "error", "code": code, "message": message}
	if requestID != nil {
		out["requestID"] = *requestID
	}
	raw, _ := json.Marshal(out)
	return raw
}

var errBadPayload = errors.New("bad payload")

func parseCommand(data []byte) (*subscribe, error) {
	var generic map[string]json.RawMessage
	if err := json.Unmarshal(data, &generic); err != nil {
		return nil, errBadPayload
	}
	var cmd subscribe
	if err := json.Unmarshal(data, &cmd); err != nil {
		return &cmd, errBadPayload
	}
	for k := range generic {
		switch k {
		case "type", "requestID", "chatIDs", "app", "since":
		default:
			return &cmd, errBadPayload
		}
	}
	return &cmd, nil
}

func (h *Hub) command(ctx context.Context, c *client, data []byte) {
	cmd, err := parseCommand(data)
	if cmd == nil {
		c.push(errorMsg(nil, "INVALID_PAYLOAD", "Message must be a JSON object"))
		return
	}
	if cmd.Type != "subscriptions.set" {
		c.push(errorMsg(cmd.RequestID, "INVALID_COMMAND", "Unknown command"))
		return
	}
	if err != nil || cmd.ChatIDs == nil {
		c.push(errorMsg(cmd.RequestID, "INVALID_PAYLOAD", "Invalid subscriptions.set payload"))
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	c.subs = map[string]bool{}
	c.all = false
	for _, id := range cmd.ChatIDs {
		if id == "*" {
			c.all = true
		}
		c.subs[id] = true
	}
	c.appState = cmd.App != nil && cmd.App.State
	ack := map[string]any{"type": "subscriptions.updated", "chatIDs": cmd.ChatIDs}
	if cmd.RequestID != nil {
		ack["requestID"] = *cmd.RequestID
	}
	if cmd.App != nil {
		ack["app"] = map[string]bool{"state": cmd.App.State}
	}
	raw, _ := json.Marshal(ack)
	c.push(raw)
	// Pending changes go out first, so a replay ends at the newest seq.
	h.flushLocked()
	if cmd.Since != nil {
		h.replayLocked(ctx, c, *cmd.Since, cmd.RequestID)
	}
	if c.appState {
		state := h.appState
		if state == "" {
			state = h.render.AppState(ctx)
		}
		if raw := h.appStateLocked(ctx, state); raw != nil {
			c.push(raw)
		}
	}
}

// replayLocked sends the logged events after since, or replay.gap when some are gone.
func (h *Hub) replayLocked(ctx context.Context, c *client, since int64, requestID *string) {
	oldest, _, top := h.store.LogBounds(ctx)
	if since == top {
		return
	}
	// A since past every seq handed out comes from another data dir (or a wiped one): the
	// client's view is not ours, so it must resync like after any gap.
	if since < 0 || since > top || (oldest == 0 && since < top) || (oldest > 0 && since+1 < oldest) {
		gap := map[string]any{"type": "replay.gap", "since": since, "oldestSeq": oldest, "latestSeq": top}
		if requestID != nil {
			gap["requestID"] = *requestID
		}
		raw, _ := json.Marshal(gap)
		c.push(raw)
		return
	}
	for {
		batch, err := h.store.LogSince(ctx, since, 1000)
		if err != nil {
			h.log.Err(err).Msg("Failed to read ws log")
			return
		}
		for _, e := range batch {
			since = e.Seq
			if e.Type == "app.state.updated" || !c.wants(e.ChatID) {
				continue
			}
			c.push(withSeq(e.Payload, e.Seq))
		}
		if len(batch) < 1000 {
			return
		}
	}
}

// withSeq puts the seq into a logged payload (logged before its seq was known).
func withSeq(payload string, seq int64) []byte {
	var evt map[string]json.RawMessage
	if err := json.Unmarshal([]byte(payload), &evt); err != nil {
		return []byte(payload)
	}
	evt["seq"], _ = json.Marshal(seq)
	raw, _ := json.Marshal(evt)
	return raw
}

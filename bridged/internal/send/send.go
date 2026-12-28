// Package send is the way out: one durable outbox (store.OutboxEntry), one worker for each chat, which hands bridgev2 one
// message after the other. "ok" means that the network took it. Only a waiting message goes by itself (task #602).
package send

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/rs/zerolog"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"

	"github.com/hachi-hq/hachi-inbox/bridged/internal/accounts"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/bridges"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/ids"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/localmatrix"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/store"
	"github.com/hachi-hq/hachi-inbox/bridged/msgpart"
)

// waitMax is how long a message may wait; after that it is refused.
const waitMax = time.Hour

// wordsID ends the ID of the words that go after their file (dropsWords): the file's ID and this.
const wordsID = ".words"

var (
	// ErrUnknown: nobody knows yet whether the network has it, or it waits its turn.
	ErrUnknown = errors.New("the network has not said yet whether it took this")
	// ErrConflict: the idempotency key was used for something else, or the message was not sent from here.
	ErrConflict = errors.New("the idempotency key was used for another message")
	// errHeld: the chat app is not connected just now. errStarting, one kind of it: this run has not heard from it yet.
	errHeld     = errors.New("not connected")
	errStarting = fmt.Errorf("%w yet", errHeld)
)

// Refused: it did not go, and why.
type Refused struct {
	Reason, Message string
	Err             error
}

func (r *Refused) Error() string { return r.Message }
func (r *Refused) Unwrap() error { return r.Err }

// Code is NOT_SENT for the network's own refusal (Message is its words), else the reason of ours.
func (r *Refused) Code() string {
	if r.Reason == reasonNotConnected || r.Reason == reasonAccount {
		return r.Reason
	}
	return "NOT_SENT"
}

type Sender struct {
	Store *store.Store
	Log   zerolog.Logger
	// Confirmed (task #544, set by the app; X only) reports whether a network has proof it took a send.
	Confirmed func(ctx context.Context, eventID string) bool

	// answerIn is how long a request waits for the network; pause how long a worker waits before it looks again.
	answerIn, pause time.Duration
	stop            chan struct{}

	mu       sync.Mutex
	bridge   func(bridgeID string) *bridges.Bridge // set by Start
	workers  map[string]bool                       // the chats with a worker; true: something new waits
	asks     map[string]*ask                       // by event
	changed  chan struct{}                         // closed at the next change of the outbox
	inflight int                                   // calls into bridgev2
	closing  bool
}

// ask is a reaction the network has not answered.
type ask struct {
	yes    func()
	answer chan error
}

func New(st *store.Store, log zerolog.Logger) *Sender {
	return &Sender{Store: st, Log: log, answerIn: 10 * time.Second, pause: time.Second,
		stop: make(chan struct{}), workers: map[string]bool{}, asks: map[string]*ask{}, changed: make(chan struct{})}
}

// Start lets what waits go. bridge finds a running bridge by its ID.
func (s *Sender) Start(bridge func(bridgeID string) *bridges.Bridge) {
	s.mu.Lock()
	s.bridge = bridge
	s.mu.Unlock()
	waiting, err := s.Store.OutboxIn(context.Background(), store.OutboxWaiting)
	if err != nil {
		s.Log.Err(err).Msg("Failed to read the messages waiting to be sent")
	}
	for _, o := range waiting {
		s.kick(o.RoomID)
	}
}

// Request is one message to send.
type Request struct {
	Text     string
	ReplyTo  string
	Upload   *store.Upload
	FileName string
	MimeType string
	IdemKey  string
	AsFile   bool // a picture, video or audio that goes as a plain file (set by fit)
}

// file is the attachment's name and type.
func (r Request) file() (name, mime string) {
	name, mime = r.FileName, r.MimeType
	if name == "" {
		name = r.Upload.Name
	}
	if mime == "" {
		mime = r.Upload.Mime
	}
	return name, mime
}

// hash is of the message itself. The same file uploaded again is the same message.
func (r Request) hash() string {
	parts := []any{r.Text, r.ReplyTo}
	if r.Upload != nil {
		name, mime := r.file()
		parts = append(parts, name, mime, r.Upload.Size)
	}
	raw, _ := json.Marshal(parts)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// Content builds the Matrix message for a request.
func Content(req Request) *event.MessageEventContent {
	c := &event.MessageEventContent{MsgType: event.MsgText, Body: req.Text}
	if u := req.Upload; u != nil {
		name, mime := req.file()
		switch {
		case req.AsFile:
			c.MsgType = event.MsgFile
		case mime == "image/jpeg", mime == "image/png", mime == "image/gif", mime == "image/webp": // what every network takes as a picture; another (HEIC, BMP) goes as a file
			c.MsgType = event.MsgImage
		case strings.HasPrefix(mime, "video/"):
			c.MsgType = event.MsgVideo
		case strings.HasPrefix(mime, "audio/"):
			c.MsgType = event.MsgAudio
		default:
			c.MsgType = event.MsgFile
		}
		c.URL = id.ContentURIString(u.MXC)
		c.Info = &event.FileInfo{MimeType: mime, Size: int(u.Size)}
		c.FileName = name
		if c.Body == "" {
			c.Body = name
		}
	}
	if req.ReplyTo != "" {
		c.RelatesTo = (&event.RelatesTo{}).SetReplyTo(id.EventID(req.ReplyTo))
	}
	return c
}

// Send saves a message and waits for the network's answer. The ID is the message's, before and after. The same key again
// is the same message: allowed is asked only before something is to go (that it may have gone already must not be hidden
// by an account that is gone since).
func (s *Sender) Send(ctx context.Context, room *store.Room, req Request, allowed func() error) (string, error) {
	hash := req.hash() // of what was asked: fit may change the file
	sends, err := s.byKey(ctx, room.ID, req.IdemKey)
	if err == nil && len(sends) == 0 {
		if err = allowed(); err != nil {
			return "", err
		}
		if req, err = s.fit(ctx, room, req); err != nil {
			return "", err
		}
		sends = s.entries(ctx, room, req, hash)
		if err = s.Store.AddOutbox(ctx, sends...); errors.Is(err, store.ErrDuplicate) { // the same request, twice at once
			sends, err = s.byKey(ctx, room.ID, req.IdemKey)
		} else if err == nil && req.Upload != nil {
			// The file now belongs to the chat (deleted with it, never collected as unsent).
			_ = s.Store.AttachMedia(ctx, req.Upload.MXC, room.ID)
		}
	}
	if err != nil {
		return "", err
	}
	if h := sends[0].Hash; h != "" && h != hash {
		return "", ErrConflict
	}
	for _, o := range sends { // a file that went never goes again for its words: those have a Retry of their own
		if sends[0].State == store.OutboxRefused && o.State == store.OutboxRefused {
			if err = s.again(ctx, o, "", allowed); err != nil {
				return "", err
			}
		}
	}
	s.kick(room.ID)
	ctx, cancel := context.WithTimeout(ctx, s.answerIn)
	defer cancel()
	for i, o := range sends {
		if err = s.wait(ctx, o.EventID); err != nil && i > 0 {
			return "", ErrUnknown // the file went: "refused" would say that nothing did
		} else if err != nil {
			return "", err
		}
	}
	return sends[0].EventID, nil
}

// Retry sends a refused or unknown message again because a person asked. The same key asks for the same retry.
func (s *Sender) Retry(ctx context.Context, room *store.Room, eventID, key string, allowed func() error) error {
	o, err := s.Store.OutboxByEvent(ctx, eventID)
	if errors.Is(err, store.ErrNotFound) {
		return ErrConflict
	} else if err != nil {
		return err
	}
	if o.State == store.OutboxRefused || o.State == store.OutboxUnknown && (key == "" || key != o.RetryKey) {
		if err = s.again(ctx, *o, key, allowed); err != nil {
			return err
		}
	}
	s.kick(room.ID)
	ctx, cancel := context.WithTimeout(ctx, s.answerIn)
	defer cancel()
	return s.wait(ctx, eventID)
}

func (s *Sender) again(ctx context.Context, o store.OutboxEntry, retryKey string, allowed func() error) error {
	if err := allowed(); err != nil {
		return err
	}
	_, err := s.move(ctx, store.OutboxEntry{EventID: o.EventID, State: store.OutboxWaiting, RetryKey: retryKey}, o.State)
	return err
}

// byKey finds what a key sent before: a message, and the words sent after it.
func (s *Sender) byKey(ctx context.Context, roomID, key string) ([]store.OutboxEntry, error) {
	if key == "" {
		return nil, nil
	}
	o, err := s.Store.OutboxByKey(ctx, roomID, key)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	words, err := s.Store.OutboxByEvent(ctx, o.EventID+wordsID)
	if errors.Is(err, store.ErrNotFound) {
		return []store.OutboxEntry{*o}, nil
	} else if err != nil {
		return nil, err
	}
	return []store.OutboxEntry{*o, *words}, nil
}

// entries are the outbox entries of a request: one, or two where the network would drop the words on a file (its own table
// says so). Those go as the next message, with the quote.
func (s *Sender) entries(ctx context.Context, room *store.Room, req Request, hash string) []store.OutboxEntry {
	parts := []Request{req}
	portal, caps := s.table(ctx, room)
	if portal != nil && req.Upload != nil && req.Text != "" {
		if table, ok := caps.File[Content(req).GetCapMsgType()]; ok && table.Caption <= event.CapLevelDropped {
			file := req
			file.Text, file.ReplyTo = "", ""
			parts = []Request{file, {Text: req.Text, ReplyTo: req.ReplyTo}}
		}
	}
	now, eventID := time.Now().UnixMilli(), ids.Random("$")
	out := make([]store.OutboxEntry, len(parts))
	for i, p := range parts {
		content := stored{MessageEventContent: Content(p)}
		content.Said.Timed = portal != nil && portal.Disappear.Timer > 0
		s.measure(ctx, content.MessageEventContent)
		s.still(ctx, room, content.MessageEventContent)
		raw, _ := json.Marshal(content)
		typ, text := localmatrix.Describe(event.EventMessage, content.MessageEventContent)
		out[i] = store.OutboxEntry{EventID: eventID, RoomID: room.ID, IdemKey: p.IdemKey, Hash: hash, State: store.OutboxWaiting,
			Event: &store.Event{ID: eventID, RoomID: room.ID, Sender: string(localmatrix.Me), TSMS: now, Type: typ, Text: text,
				Content: string(raw), ReplyTo: p.ReplyTo, IsSender: true}}
		eventID += wordsID
	}
	return out
}

// stored is a message as it is kept: its content, and what only this inbox says of it. The network's connector reads the first.
type stored struct {
	*event.MessageEventContent
	Said msgpart.Content `json:"im.hachi.content,omitzero"`
}

// wait waits for the network's answer on a message while it is being sent. ErrUnknown when ctx ends first, and at once
// when it cannot go now: the chat app is not connected, or another message of the chat waits before it.
func (s *Sender) wait(ctx context.Context, eventID string) error {
	for {
		s.mu.Lock()
		changed := s.changed
		s.mu.Unlock()
		o, err := s.Store.OutboxByEvent(context.WithoutCancel(ctx), eventID)
		if err != nil {
			return err
		}
		switch o.State {
		case store.OutboxSent:
			return nil
		case store.OutboxRefused:
			return &Refused{Reason: o.Reason, Message: o.Message}
		case store.OutboxUnknown:
			return ErrUnknown
		case store.OutboxWaiting:
			next, err := s.Store.NextOutbox(context.WithoutCancel(ctx), o.RoomID)
			if o.Reason != "" || err == nil && next.EventID != eventID {
				return ErrUnknown
			}
		}
		select {
		case <-changed:
		case <-ctx.Done():
			return ErrUnknown
		}
	}
}

// move is Store.MoveOutbox, heard by who waits. The words of a file that is refused do not go without it.
func (s *Sender) move(ctx context.Context, o store.OutboxEntry, from ...string) (bool, error) {
	moved, err := s.Store.MoveOutbox(ctx, o, from...)
	if err != nil {
		s.Log.Err(err).Str("event_id", o.EventID).Str("state", o.State).Msg("Failed to record a send")
	} else if moved {
		if o.State == store.OutboxRefused {
			_, _ = s.move(ctx, store.OutboxEntry{EventID: o.EventID + wordsID, State: o.State, Reason: o.Reason, Message: o.Message}, store.OutboxWaiting)
		}
		s.mu.Lock()
		close(s.changed)
		s.changed = make(chan struct{})
		s.mu.Unlock()
	}
	return moved, err
}

// kick has a chat's worker look for something to send.
func (s *Sender) kick(roomID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.bridge == nil || s.closing {
		return
	}
	_, running := s.workers[roomID]
	s.workers[roomID] = running
	if !running {
		go s.work(roomID)
	}
}

func (s *Sender) work(roomID string) {
	ctx := context.Background()
	for {
		o, err := s.Store.NextOutbox(ctx, roomID)
		if errors.Is(err, store.ErrNotFound) {
			s.mu.Lock()
			again := s.workers[roomID]
			if again {
				s.workers[roomID] = false
			} else {
				delete(s.workers, roomID)
			}
			s.mu.Unlock()
			if !again {
				return
			}
			continue
		}
		if err == nil && s.sendNext(ctx, o) {
			continue
		}
		select {
		case <-time.After(s.pause):
		case <-s.stop:
			return
		}
	}
}

// sendNext sends a chat's next message. False: it still waits.
func (s *Sender) sendNext(ctx context.Context, o *store.OutboxEntry) bool {
	room, err := s.Store.GetRoom(ctx, o.RoomID)
	if err != nil {
		return false
	}
	b, err := s.line(ctx, room)
	if time.Since(time.UnixMilli(o.CreatedMS)) > waitMax { // on any line: one that is up may still take nothing (neverLeft)
		err = &Refused{Reason: reasonNotConnected, Message: "The chat app could not be reached for an hour, so this was not sent"}
	} else if err == errHeld && o.Reason == "" { // a request waits through a start, not through an outage
		_, _ = s.move(ctx, store.OutboxEntry{EventID: o.EventID, State: store.OutboxWaiting, Reason: reasonNotConnected}, store.OutboxWaiting)
	}
	if no := (*Refused)(nil); errors.As(err, &no) {
		_, err = s.move(ctx, store.OutboxEntry{EventID: o.EventID, State: store.OutboxRefused, Reason: no.Reason, Message: no.Message}, store.OutboxWaiting)
		return err == nil
	} else if err != nil {
		return false
	}
	evt, err := s.event(ctx, o)
	if err != nil {
		s.Log.Err(err).Str("event_id", o.EventID).Msg("Failed to read a message to send")
		return false
	}
	// From here to the network's answer it is pending. Whatever stops in between, it is never handed over again.
	if !s.begin() {
		return false
	}
	defer s.end()
	if moved, err := s.move(ctx, store.OutboxEntry{EventID: o.EventID, State: store.OutboxPending}, store.OutboxWaiting); !moved {
		return err == nil
	}
	if st := result(b.BR.QueueMatrixEvent(b.BR.BackgroundCtx, evt)); st != nil {
		s.settle(ctx, o.EventID, st)
	}
	now, err := s.Store.OutboxByEvent(ctx, o.EventID)
	return err == nil && now.State != store.OutboxWaiting
}

// login is the chat's bridge and the login it is on (nil: gone).
func (s *Sender) login(room *store.Room) (*bridges.Bridge, *bridgev2.UserLogin) {
	s.mu.Lock()
	find := s.bridge
	s.mu.Unlock()
	if find == nil {
		return nil, nil
	}
	b := find(room.BridgeID)
	if b == nil {
		return nil, nil
	}
	return b, b.Login(room.Receiver)
}

// line is the bridge a chat's messages go out through when it is connected; errHeld when it is not just now, Refused
// when only the owner can change that.
func (s *Sender) line(ctx context.Context, room *store.Room) (*bridges.Bridge, error) {
	b, login := s.login(room)
	if login == nil {
		return nil, &Refused{Reason: reasonAccount, Message: "The account of this chat is not connected"}
	}
	state := s.Store.GetAccountState(ctx, room.BridgeID, room.Receiver)
	if s.Store.Meta(ctx, PausedKey(room.BridgeID, room.Receiver)) == "1" {
		return nil, errHeld
	} else if state.UpdatedMS == 0 { // see Recover
		return nil, errStarting
	}
	switch status, text := accounts.Status(state); status {
	case "connected", "backfilling":
		return b, nil
	case "reconnect_required":
		return nil, &Refused{Reason: reasonAccount, Message: text}
	}
	return nil, errHeld
}

// PausedKey is the meta key ("1") of a login the owner's plan paused.
func PausedKey(bridgeID, loginID string) string { return "paused:" + bridgeID + "/" + loginID }

// event is a waiting message as bridgev2 takes it. A quote of a message that is deleted, or that never got to the
// network, is taken off first.
func (s *Sender) event(ctx context.Context, o *store.OutboxEntry) (*event.Event, error) {
	e, err := s.Store.GetEvent(ctx, o.EventID)
	if err != nil {
		return nil, err
	}
	content := &event.MessageEventContent{}
	if err = json.Unmarshal([]byte(e.Content), content); err != nil {
		return nil, err
	}
	raw := []byte(e.Content)
	if e.ReplyTo != "" {
		quoted, err := s.Store.GetEvent(ctx, e.ReplyTo)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return nil, err
		}
		if err != nil || quoted.Deleted || quoted.SendStatus != "" && quoted.SendStatus != "SUCCESS" {
			content.RelatesTo = nil
			raw, _ = json.Marshal(content)
			if err = s.Store.DropQuote(ctx, o.RoomID, o.EventID, string(raw)); err != nil {
				return nil, err
			}
		}
	}
	return &event.Event{ID: id.EventID(o.EventID), RoomID: id.RoomID(o.RoomID), Sender: localmatrix.Me, Type: event.EventMessage,
		Timestamp: e.TSMS, Content: event.Content{Parsed: content, VeryRaw: raw}}, nil
}

// begin counts a call into bridgev2 (Drain waits for it). False: closing, make none.
func (s *Sender) begin() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closing {
		return false
	}
	s.inflight++
	return true
}

func (s *Sender) end() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.inflight--
}

// result is what bridgev2 returned as a status, for an event it gave none (nil: the status comes later). One that it
// gave a status is settled by then (OnStatus), and this changes nothing.
func result(res bridgev2.EventHandlingResult) *bridgev2.MessageStatus {
	if res.Queued {
		return nil
	}
	err := res.Error
	if err == nil {
		err = errors.New("the chat app did not answer")
	}
	st := bridgev2.WrapErrorInStatus(err)
	return &st
}

// Queue hands an event from Me to the bridge in the background, when nobody waits for the answer (a read receipt).
func (s *Sender) Queue(b *bridges.Bridge, evt *event.Event) {
	if !s.begin() {
		return
	}
	go func() {
		defer s.end()
		if res := b.BR.QueueMatrixEvent(b.BR.BackgroundCtx, evt); !res.Success && !res.Queued {
			s.Log.Warn().Err(res.Error).Str("event_type", evt.Type.Type).Msg("Network did not take the event")
		}
	}()
}

// Ask hands an event from Me (a reaction, or taking one back) to the network and waits for its answer. yes runs when the
// network took it, even if that is after Ask gave up waiting (ErrUnknown).
func (s *Sender) Ask(ctx context.Context, room *store.Room, evt *event.Event, yes func()) error {
	b, err := s.line(ctx, room)
	if errors.Is(err, errHeld) {
		return &Refused{Reason: reasonNotConnected, Message: "The chat app is not connected right now"}
	} else if err != nil {
		return err
	}
	if !s.begin() {
		return &Refused{Reason: reasonNotConnected, Message: "The inbox is restarting"}
	}
	a := &ask{yes: yes, answer: make(chan error, 1)}
	s.mu.Lock()
	s.asks[string(evt.ID)] = a
	s.mu.Unlock()
	go func() {
		defer s.end()
		if st := result(b.BR.QueueMatrixEvent(b.BR.BackgroundCtx, evt)); st != nil {
			s.answer(string(evt.ID), st)
		}
	}()
	select {
	case err = <-a.answer:
		return err
	case <-time.After(s.answerIn):
	case <-ctx.Done():
	}
	return ErrUnknown
}

// answer gives a reaction its answer. Reports whether the event is one that waits for it.
func (s *Sender) answer(eventID string, st *bridgev2.MessageStatus) bool {
	state, reason, message := outcome(st)
	s.mu.Lock()
	a := s.asks[eventID]
	if a != nil && state != "" {
		delete(s.asks, eventID)
	}
	s.mu.Unlock()
	if a == nil || state == "" {
		return a != nil
	}
	switch state {
	case store.OutboxSent:
		a.yes()
		a.answer <- nil
	case store.OutboxUnknown:
		a.answer <- ErrUnknown
	default:
		a.answer <- &Refused{Reason: reason, Message: message, Err: st.InternalError}
	}
	return true
}

// OnStatus takes the network's word on an event.
func (s *Sender) OnStatus(ctx context.Context, _ *bridges.Bridge, st *bridgev2.MessageStatus, info *bridgev2.MessageStatusEventInfo) {
	eventID := string(info.SourceEventID)
	if s.answer(eventID, st) {
		return
	}
	if moved := s.settle(ctx, eventID, st); !moved && st.Status != event.MessageStatusSuccess && st.Status != event.MessageStatusPending {
		s.Log.Warn().Str("event_id", eventID).Str("status", string(st.Status)).Str("reason", string(st.ErrorReason)).Msg("Event failed on the network")
	}
}

// settle records the network's answer on a send that was handed over. A yes counts also when it comes late: the network
// has the message. What it refused stays refused.
func (s *Sender) settle(ctx context.Context, eventID string, st *bridgev2.MessageStatus) bool {
	state, reason, message := outcome(st)
	if state == "" {
		return true
	}
	from := []string{store.OutboxPending}
	if state == store.OutboxSent {
		from = append(from, store.OutboxUnknown, store.OutboxWaiting)
	}
	moved, _ := s.move(ctx, store.OutboxEntry{EventID: eventID, State: state, Reason: reason, Message: message}, from...)
	return moved
}

// Recover, at start, makes every send the last run handed over and got no answer on unknown (it is never sent again by
// itself), and returns how many. One that the network confirmed (Confirmed) is sent instead, as is an unknown one. What
// the last run heard of the accounts counts no more. Before the bridges connect.
func (s *Sender) Recover(ctx context.Context) (int, error) {
	if err := s.Store.AgeAccountStates(ctx); err != nil {
		return 0, err
	}
	n := 0
	for _, state := range []string{store.OutboxPending, store.OutboxUnknown} {
		list, err := s.Store.OutboxIn(ctx, state)
		if err != nil {
			return n, err
		}
		for _, o := range list {
			to := store.OutboxEntry{EventID: o.EventID, State: store.OutboxUnknown,
				Message: "Hachi restarted before the network confirmed this message; it may or may not have been delivered"}
			if s.Confirmed != nil && s.Confirmed(ctx, o.EventID) {
				to = store.OutboxEntry{EventID: o.EventID, State: store.OutboxSent}
			}
			if to.State == state {
				continue
			}
			if _, err = s.move(ctx, to, state); err != nil {
				return n, err
			} else if to.State == store.OutboxUnknown {
				n++
			}
		}
	}
	return n, nil
}

// Drain, at shutdown, hands nothing more over and waits, at most d, for the calls into bridgev2 to end.
func (s *Sender) Drain(d time.Duration) {
	s.mu.Lock()
	if !s.closing {
		s.closing = true
		close(s.stop)
	}
	s.mu.Unlock()
	for end := time.Now().Add(d); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		s.mu.Lock()
		n := s.inflight
		s.mu.Unlock()
		if n == 0 {
			return
		}
	}
}

// Package send is the outgoing path: POST /v1/chats/{id}/messages writes the message to the store
// as PENDING and to the outbox, hands it to bridgev2 as a Matrix event from Me, and the network's
// MessageStatus moves it to SUCCESS or a failure. An Idempotency-Key header makes a retried POST
// answer the first send. Nothing is re-sent after a restart: a send still pending then is marked
// failed with UNKNOWN_OUTCOME (it may or may not have reached the network).
package send

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/rs/zerolog"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"

	"github.com/hachi-hq/hachi-inbox/bridged/internal/bridges"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/ids"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/localmatrix"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/store"
)

// Beeper SendStatus.status values.
const (
	StatusPending       = "PENDING"
	StatusSuccess       = "SUCCESS"
	StatusFailRetriable = "FAIL_RETRIABLE"
	StatusFailPermanent = "FAIL_PERMANENT"
)

// ReasonUnknownOutcome marks a send interrupted by a restart.
const ReasonUnknownOutcome = "UNKNOWN_OUTCOME"

type Sender struct {
	Store *store.Store
	Log   zerolog.Logger
	// Wait for in-flight queue calls on shutdown.
	inflight chan struct{}
}

func New(st *store.Store, log zerolog.Logger) *Sender {
	return &Sender{Store: st, Log: log, inflight: make(chan struct{}, 1024)}
}

// Request is one message to send.
type Request struct {
	Text     string
	ReplyTo  string
	Upload   *store.Upload
	FileName string
	MimeType string
	IdemKey  string
}

// Content builds the Matrix message for a request.
func Content(req Request) *event.MessageEventContent {
	c := &event.MessageEventContent{MsgType: event.MsgText, Body: req.Text}
	if u := req.Upload; u != nil {
		name := req.FileName
		if name == "" {
			name = u.Name
		}
		mime := req.MimeType
		if mime == "" {
			mime = u.Mime
		}
		switch {
		case strings.HasPrefix(mime, "image/"):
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

// Send stores the message as pending and queues it. Returns its message ID (the pending ID,
// which stays the message's ID once sent).
func (s *Sender) Send(ctx context.Context, b *bridges.Bridge, room *store.Room, req Request) (string, error) {
	if req.IdemKey != "" {
		if prev, err := s.Store.OutboxByKey(ctx, room.ID, req.IdemKey); err == nil {
			return prev.EventID, nil
		}
	}
	eventID := ids.Random("$")
	if err := s.Store.AddOutbox(ctx, store.OutboxEntry{EventID: eventID, RoomID: room.ID, IdemKey: req.IdemKey}); errors.Is(err, store.ErrDuplicate) {
		prev, err := s.Store.OutboxByKey(ctx, room.ID, req.IdemKey)
		if err != nil {
			return "", err
		}
		return prev.EventID, nil
	} else if err != nil {
		return "", err
	}
	content := Content(req)
	raw, _ := json.Marshal(content)
	now := time.Now()
	typ, text := localmatrix.Describe(event.EventMessage, content)
	e := &store.Event{ID: eventID, RoomID: room.ID, Sender: string(localmatrix.Me), TSMS: now.UnixMilli(), Type: typ, Text: text,
		Content: string(raw), ReplyTo: req.ReplyTo, IsSender: true, SendStatus: StatusPending, SendMS: now.UnixMilli()}
	if _, err := s.Store.InsertEvent(ctx, e); err != nil {
		_, _ = s.Store.SetOutbox(ctx, eventID, store.OutboxFailed, "INTERNAL", err.Error())
		return "", err
	}
	if req.Upload != nil {
		// The file now belongs to the chat (deleted with it, never collected as unsent).
		_ = s.Store.AttachMedia(ctx, req.Upload.MXC, room.ID)
	}
	// Sending a message clears the composer, as Beeper does.
	_ = s.Store.SetDraft(ctx, room.ID, "")
	evt := &event.Event{ID: id.EventID(eventID), RoomID: id.RoomID(room.ID), Sender: localmatrix.Me, Type: event.EventMessage,
		Timestamp: now.UnixMilli(), Content: event.Content{Parsed: content, VeryRaw: raw}}
	s.Queue(b, evt, eventID)
	return eventID, nil
}

// Queue hands an event from Me to the bridge in the background. When outboxID is set, a result
// without a MessageStatus (rejected before reaching the network) fails that send.
func (s *Sender) Queue(b *bridges.Bridge, evt *event.Event, outboxID string) {
	s.inflight <- struct{}{}
	go func() {
		defer func() { <-s.inflight }()
		res := b.BR.QueueMatrixEvent(b.BR.BackgroundCtx, evt)
		if outboxID == "" || res.Success || res.Queued {
			if !res.Success && !res.Queued {
				s.Log.Warn().Err(res.Error).Str("event_type", evt.Type.Type).Msg("Network did not take the event")
			}
			return
		}
		msg := "The network did not take the message"
		if res.Error != nil {
			msg = res.Error.Error()
		}
		s.fail(context.Background(), outboxID, StatusFailPermanent, "NOT_SENT", msg)
	}()
}

func (s *Sender) fail(ctx context.Context, eventID, status, reason, msg string) {
	if moved, _ := s.Store.SetOutbox(ctx, eventID, store.OutboxFailed, reason, msg); moved {
		_ = s.Store.SetSendStatus(ctx, eventID, status, reason, msg)
	}
}

// OnStatus applies the network's MessageStatus to a send.
func (s *Sender) OnStatus(ctx context.Context, st *bridgev2.MessageStatus, info *bridgev2.MessageStatusEventInfo) {
	eventID := string(info.SourceEventID)
	if _, err := s.Store.OutboxByEvent(ctx, eventID); err != nil {
		if st.Status != event.MessageStatusSuccess && st.Status != event.MessageStatusPending {
			s.Log.Warn().Str("event_id", eventID).Str("status", string(st.Status)).Str("reason", string(st.ErrorReason)).Msg("Event failed on the network")
		}
		return
	}
	msg := st.Message
	if msg == "" && st.InternalError != nil {
		msg = st.InternalError.Error()
	}
	switch st.Status {
	case event.MessageStatusSuccess:
		if moved, _ := s.Store.SetOutbox(ctx, eventID, store.OutboxSent, "", ""); moved {
			_ = s.Store.SetSendStatus(ctx, eventID, StatusSuccess, "", "")
		}
	case event.MessageStatusPending, "":
	case event.MessageStatusRetriable:
		s.fail(ctx, eventID, StatusFailRetriable, string(st.ErrorReason), msg)
	default:
		s.fail(ctx, eventID, StatusFailPermanent, string(st.ErrorReason), msg)
	}
}

// Recover fails every send left pending by a previous run (no automatic resend).
func (s *Sender) Recover(ctx context.Context) (int, error) {
	pending, err := s.Store.PendingOutbox(ctx)
	if err != nil {
		return 0, err
	}
	for _, o := range pending {
		s.fail(ctx, o.EventID, StatusFailPermanent, ReasonUnknownOutcome,
			"hachi-bridged restarted before the network confirmed this message; it may or may not have been delivered")
	}
	return len(pending), nil
}

// Drain waits for in-flight queue calls (shutdown), at most d.
func (s *Sender) Drain(d time.Duration) {
	deadline := time.After(d)
	for len(s.inflight) > 0 {
		select {
		case <-deadline:
			return
		case <-time.After(20 * time.Millisecond):
		}
	}
}

package send

import (
	"context"
	"testing"

	"github.com/rs/zerolog"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"

	"github.com/hachi-hq/hachi-inbox/bridged/internal/store"
)

func setup(t *testing.T) (*store.Store, *Sender) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if _, err = st.CreateRoom(context.Background(), store.Room{ID: "!r", BridgeID: "local-fakenet"}); err != nil {
		t.Fatal(err)
	}
	return st, New(st, zerolog.Nop())
}

func pending(t *testing.T, st *store.Store, id string) {
	t.Helper()
	ctx := context.Background()
	if err := st.AddOutbox(ctx, store.OutboxEntry{EventID: id, RoomID: "!r"}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.InsertEvent(ctx, &store.Event{ID: id, RoomID: "!r", Sender: "@me:hachi.local", TSMS: 1, Type: "TEXT", IsSender: true, SendStatus: StatusPending}); err != nil {
		t.Fatal(err)
	}
}

func TestRecoverMarksStalePendingFailed(t *testing.T) {
	st, s := setup(t)
	ctx := context.Background()
	pending(t, st, "$stale")
	pending(t, st, "$done")
	_, _ = st.SetOutbox(ctx, "$done", store.OutboxSent, "", "")
	n, err := s.Recover(ctx)
	if err != nil || n != 1 {
		t.Fatalf("Recover = %d, %v", n, err)
	}
	e, _ := st.GetEvent(ctx, "$stale")
	if e.SendStatus != StatusFailPermanent || e.SendReason != ReasonUnknownOutcome {
		t.Fatalf("stale send: %s %s", e.SendStatus, e.SendReason)
	}
	// A status arriving late (the network answered after all) does not resurrect it.
	s.OnStatus(ctx, &bridgev2.MessageStatus{Status: event.MessageStatusSuccess}, &bridgev2.MessageStatusEventInfo{SourceEventID: "$stale"})
	if e, _ = st.GetEvent(ctx, "$stale"); e.SendStatus != StatusFailPermanent {
		t.Fatalf("late success changed it to %s", e.SendStatus)
	}
	if n, _ = s.Recover(ctx); n != 0 {
		t.Fatalf("second Recover = %d", n)
	}
}

func TestOnStatus(t *testing.T) {
	cases := []struct {
		status event.MessageStatus
		want   string
	}{
		{event.MessageStatusSuccess, StatusSuccess},
		{event.MessageStatusPending, StatusPending},
		{event.MessageStatusRetriable, StatusFailRetriable},
		{event.MessageStatusFail, StatusFailPermanent},
	}
	for _, c := range cases {
		t.Run(string(c.status), func(t *testing.T) {
			st, s := setup(t)
			pending(t, st, "$x")
			s.OnStatus(context.Background(), &bridgev2.MessageStatus{Status: c.status, ErrorReason: event.MessageStatusGenericError},
				&bridgev2.MessageStatusEventInfo{SourceEventID: id.EventID("$x")})
			e, _ := st.GetEvent(context.Background(), "$x")
			if e.SendStatus != c.want {
				t.Fatalf("status %s → %s, want %s", c.status, e.SendStatus, c.want)
			}
		})
	}
}

func TestContent(t *testing.T) {
	up := &store.Upload{ID: "u", MXC: "mxc://hachi.local/m1", Name: "a.png", Mime: "image/png", Size: 3}
	cases := []struct {
		name              string
		req               Request
		msgType, body, fn string
	}{
		{"text", Request{Text: "hi"}, "m.text", "hi", ""},
		{"image without caption", Request{Upload: up}, "m.image", "a.png", "a.png"},
		{"file with caption and name", Request{Text: "see", Upload: up, FileName: "b.pdf", MimeType: "application/pdf"}, "m.file", "see", "b.pdf"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := Content(c.req)
			if string(got.MsgType) != c.msgType || got.Body != c.body || got.FileName != c.fn {
				t.Fatalf("%+v", got)
			}
		})
	}
}

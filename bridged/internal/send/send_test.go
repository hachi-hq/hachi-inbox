package send

import (
	"context"
	"fmt"
	"sync"
	"testing"

	"github.com/rs/zerolog"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"

	"github.com/hachi-hq/hachi-inbox/bridged/internal/bridges"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/store"
)

// xBridge is a bridge whose connector confirms a send with an unknown outcome by its echo (X, task #544).
var xBridge = &bridges.Bridge{Net: bridges.Network{Name: "twitter", ConfirmsUnknownSends: true}}

// otherBridge is any other network.
var otherBridge = &bridges.Bridge{Net: bridges.Network{Name: "whatsapp"}}

func status(s event.MessageStatus) *bridgev2.MessageStatus { return &bridgev2.MessageStatus{Status: s} }

func about(eventID string) *bridgev2.MessageStatusEventInfo {
	return &bridgev2.MessageStatusEventInfo{SourceEventID: id.EventID(eventID)}
}

// echoTimeout is the status the X connector reports when X's echo of a send it did not confirm never came.
func echoTimeout() *bridgev2.MessageStatus {
	st := bridgev2.ErrRemoteEchoTimeout.WithMessage("X did not confirm this message. It may or may not have been sent.")
	return &st
}

// sendState is a send's outbox state and its visible message's send status.
func sendState(t *testing.T, st *store.Store, eventID string) (outbox, sendStatus, reason string) {
	t.Helper()
	o, err := st.OutboxByEvent(context.Background(), eventID)
	if err != nil {
		t.Fatal(err)
	}
	e, err := st.GetEvent(context.Background(), eventID)
	if err != nil {
		t.Fatal(err)
	}
	return o.State, e.SendStatus, e.SendReason
}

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

// pending is a send that was handed to the network.
func pending(t *testing.T, st *store.Store, id string) {
	t.Helper()
	ctx := context.Background()
	if err := st.AddOutbox(ctx, store.OutboxEntry{EventID: id, RoomID: "!r", Event: &store.Event{ID: id, RoomID: "!r", Sender: "@me:hachi.local", TSMS: 1, Type: "TEXT", IsSender: true}}); err != nil {
		t.Fatal(err)
	}
	put(t, st, id, store.OutboxPending, "")
}

func put(t *testing.T, st *store.Store, id, state, reason string) {
	t.Helper()
	if moved, err := st.MoveOutbox(context.Background(), store.OutboxEntry{EventID: id, State: state, Reason: reason}, store.OutboxWaiting, store.OutboxPending); err != nil || !moved {
		t.Fatalf("%s to %s: %v %v", id, state, moved, err)
	}
}

func TestRecoverMakesPendingUnknown(t *testing.T) {
	st, s := setup(t)
	ctx := context.Background()
	pending(t, st, "$stale")
	pending(t, st, "$done")
	put(t, st, "$done", store.OutboxSent, "")
	if n, err := s.Recover(ctx); err != nil || n != 1 {
		t.Fatalf("Recover = %d, %v", n, err)
	}
	if o, ss, r := sendState(t, st, "$stale"); o != store.OutboxUnknown || ss != "FAIL_RETRIABLE" || r != store.ReasonUnknownOutcome {
		t.Fatalf("stale send: %s %s %s", o, ss, r)
	}
	if n, _ := s.Recover(ctx); n != 0 {
		t.Fatalf("second Recover = %d", n)
	}
	// What the network says late is still what it said.
	s.OnStatus(ctx, otherBridge, status(event.MessageStatusSuccess), about("$stale"))
	if o, ss, _ := sendState(t, st, "$stale"); o != store.OutboxSent || ss != "SUCCESS" {
		t.Fatalf("after a late success: %s %s", o, ss)
	}
}

// Task #544: at start, a send the network confirmed (Confirmed: for X, its message saved for the send's event) is settled
// as sent, whether a stop or a failed status write left it pending or its late confirmation's write left it
// UNKNOWN_OUTCOME. A send nothing confirmed fails as before, and a refusal is never even asked about.
func TestRecoverSettlesConfirmedSends(t *testing.T) {
	st, s := setup(t)
	ctx := context.Background()
	for _, id := range []string{"$stopped", "$unproven", "$late", "$late-unproven", "$refused"} {
		pending(t, st, id)
	}
	put(t, st, "$late", store.OutboxUnknown, "")
	put(t, st, "$late-unproven", store.OutboxUnknown, "")
	put(t, st, "$refused", store.OutboxRefused, string(event.MessageStatusNoPermission))
	confirmed := map[string]bool{"$stopped": true, "$late": true, "$refused": true}
	var mu sync.Mutex
	asked := map[string]int{}
	s.Confirmed = func(_ context.Context, eventID string) bool {
		mu.Lock()
		asked[eventID]++
		mu.Unlock()
		return confirmed[eventID]
	}
	for round := 1; round <= 2; round++ {
		n, err := s.Recover(ctx)
		if want := map[int]int{1: 1, 2: 0}[round]; err != nil || n != want {
			t.Fatalf("Recover %d = %d, %v; want %d", round, n, err, want)
		}
		for id, want := range map[string][3]string{
			"$stopped":       {store.OutboxSent, "SUCCESS", ""},
			"$late":          {store.OutboxSent, "SUCCESS", ""},
			"$unproven":      {store.OutboxUnknown, "FAIL_RETRIABLE", store.ReasonUnknownOutcome},
			"$late-unproven": {store.OutboxUnknown, "FAIL_RETRIABLE", store.ReasonUnknownOutcome},
			"$refused":       {store.OutboxRefused, "FAIL_PERMANENT", string(event.MessageStatusNoPermission)},
		} {
			if o, st, r := sendState(t, st, id); o != want[0] || st != want[1] || r != want[2] {
				t.Fatalf("round %d, %s: %s %s %s, want %v", round, id, o, st, r, want)
			}
		}
	}
	if asked["$refused"] != 0 {
		t.Fatal("Recover asked about a refusal")
	}
}

// Task #544: on X, a send left pending by a restart is confirmed by X's echo after all: the same row moves to sent.
// A late failure or pending status still leaves it alone, and nothing is resent.
func TestXRecoveredSendConfirmedByEcho(t *testing.T) {
	st, s := setup(t)
	ctx := context.Background()
	pending(t, st, "$stale")
	if n, err := s.Recover(ctx); err != nil || n != 1 {
		t.Fatalf("Recover = %d, %v", n, err)
	}
	s.OnStatus(ctx, xBridge, status(event.MessageStatusPending), about("$stale"))
	s.OnStatus(ctx, xBridge, &bridgev2.MessageStatus{Status: event.MessageStatusFail, ErrorReason: "M_FORBIDDEN", IsCertain: true}, about("$stale"))
	if o, ss, r := sendState(t, st, "$stale"); o != store.OutboxUnknown || ss != "FAIL_RETRIABLE" || r != store.ReasonUnknownOutcome {
		t.Fatalf("late failure changed it to %s %s %s", o, ss, r)
	}
	s.OnStatus(ctx, xBridge, status(event.MessageStatusSuccess), about("$stale"))
	if o, ss, r := sendState(t, st, "$stale"); o != store.OutboxSent || ss != "SUCCESS" || r != "" {
		t.Fatalf("after X's echo: %s %s %s", o, ss, r)
	}
	if pend, _ := st.OutboxIn(ctx, store.OutboxPending); len(pend) != 0 {
		t.Fatalf("pending again: %v", pend)
	}
}

// Task #544: only an unknown outcome can be confirmed later; a send X refused stays failed.
func TestXLateSuccessKeepsRefusalFailed(t *testing.T) {
	st, s := setup(t)
	ctx := context.Background()
	pending(t, st, "$refused")
	s.OnStatus(ctx, xBridge, &bridgev2.MessageStatus{Status: event.MessageStatusFail, ErrorReason: event.MessageStatusNetworkError, IsCertain: true}, about("$refused"))
	s.OnStatus(ctx, xBridge, status(event.MessageStatusSuccess), about("$refused"))
	if o, ss, _ := sendState(t, st, "$refused"); o != store.OutboxRefused || ss != "FAIL_PERMANENT" {
		t.Fatalf("refused send became %s %s", o, ss)
	}
}

// Task #544: X's echo timeout is an unknown outcome (never resent), and a later echo confirms the same row. It is one on
// every network (task #602).
func TestXEchoTimeoutIsUnknownOutcome(t *testing.T) {
	st, s := setup(t)
	ctx := context.Background()
	pending(t, st, "$slow")
	s.OnStatus(ctx, xBridge, echoTimeout(), about("$slow"))
	if o, ss, r := sendState(t, st, "$slow"); o != store.OutboxUnknown || ss != "FAIL_RETRIABLE" || r != store.ReasonUnknownOutcome {
		t.Fatalf("after timeout: %s %s %s", o, ss, r)
	}
	s.OnStatus(ctx, xBridge, status(event.MessageStatusSuccess), about("$slow"))
	if o, ss, r := sendState(t, st, "$slow"); o != store.OutboxSent || ss != "SUCCESS" || r != "" {
		t.Fatalf("late echo left it %s %s %s", o, ss, r)
	}

	pending(t, st, "$other")
	s.OnStatus(ctx, otherBridge, echoTimeout(), about("$other"))
	if _, ss, r := sendState(t, st, "$other"); ss != "FAIL_RETRIABLE" || r != store.ReasonUnknownOutcome {
		t.Fatalf("other network's timeout: %s %s", ss, r)
	}
}

// Task #544: X's echo timeout and the echo itself race (the timer runs on its own goroutine). Whatever the order, the
// outbox and the visible message both end up sent, and nothing is pending again (so nothing is resent).
func TestXEchoTimeoutRacesConfirmation(t *testing.T) {
	st, s := setup(t)
	ctx := context.Background()
	for i := 0; i < 200; i++ {
		eventID := fmt.Sprintf("$race%d", i)
		pending(t, st, eventID)
		start := make(chan struct{})
		var wg sync.WaitGroup
		for _, ms := range []*bridgev2.MessageStatus{echoTimeout(), status(event.MessageStatusSuccess)} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				s.OnStatus(ctx, xBridge, ms, about(eventID))
			}()
		}
		close(start)
		wg.Wait()
		if o, ss, r := sendState(t, st, eventID); o != store.OutboxSent || ss != "SUCCESS" || r != "" {
			t.Fatalf("%s: outbox %s, message %s %s", eventID, o, ss, r)
		}
	}
	if pend, _ := st.OutboxIn(ctx, store.OutboxPending); len(pend) != 0 {
		t.Fatalf("pending again: %d", len(pend))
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
		{"a picture not every network takes", Request{Upload: up, FileName: "a.heic", MimeType: "image/heic"}, "m.file", "a.heic", "a.heic"},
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

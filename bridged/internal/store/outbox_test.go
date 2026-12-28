package store

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"
)

func newSend(id, room, key string) OutboxEntry {
	return OutboxEntry{EventID: id, RoomID: room, IdemKey: key, Event: &Event{ID: id, RoomID: room, Sender: "@me:hachi.local", TSMS: 1, Type: "TEXT", IsSender: true}}
}

func addSend(t *testing.T, s *Store, id, key string) {
	t.Helper()
	if err := s.AddOutbox(context.Background(), newSend(id, "!r", key)); err != nil {
		t.Fatal(err)
	}
}

func TestOutboxIdempotency(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	for _, id := range []string{"!r", "!other"} {
		if _, err := s.CreateRoom(ctx, Room{ID: id, BridgeID: "b"}); err != nil {
			t.Fatal(err)
		}
	}
	addSend(t, s, "$1", "k")
	// All or none: the first of the two is not kept either.
	if err := s.AddOutbox(ctx, newSend("$0", "!r", ""), newSend("$2", "!r", "k")); !errors.Is(err, ErrDuplicate) {
		t.Fatalf("duplicate key: %v", err)
	}
	if _, err := s.OutboxByEvent(ctx, "$0"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("half of a pair was kept: %v", err)
	}
	// The same key in another chat is another message.
	if err := s.AddOutbox(ctx, newSend("$3", "!other", "k")); err != nil {
		t.Fatal(err)
	}
	// A message whose chat is gone is not kept.
	if err := s.AddOutbox(ctx, newSend("$4", "!gone", "")); !errors.Is(err, ErrNotFound) {
		t.Fatalf("chat gone: %v", err)
	}
	waiting, _ := s.OutboxIn(ctx, OutboxWaiting)
	if len(waiting) != 2 || waiting[0].EventID != "$1" || waiting[1].EventID != "$3" {
		t.Fatalf("waiting: %v", waiting)
	}
}

// A send moves only from the states named, its message's send status with it, and a retry waits anew, behind the others.
func TestMoveOutbox(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	now := time.UnixMilli(1000)
	s.SetClock(func() time.Time { return now })
	if _, err := s.CreateRoom(ctx, Room{ID: "!r", BridgeID: "b"}); err != nil {
		t.Fatal(err)
	}
	addSend(t, s, "$1", "")
	now = time.UnixMilli(2000)
	addSend(t, s, "$2", "")
	for i, c := range []struct {
		to, from     string
		moved        bool
		status, next string
	}{
		{OutboxPending, OutboxWaiting, true, "PENDING", "$2"},
		{OutboxPending, OutboxWaiting, false, "PENDING", "$2"}, // one claim
		{OutboxWaiting, OutboxPending, true, "PENDING", "$1"},  // the line was down: still the first
		{OutboxPending, OutboxWaiting, true, "PENDING", "$2"},
		{OutboxUnknown, OutboxPending, true, "FAIL_RETRIABLE", "$2"},
		{OutboxRefused, OutboxPending, false, "FAIL_RETRIABLE", "$2"},
		{OutboxWaiting, OutboxRefused, false, "FAIL_RETRIABLE", "$2"},
		{OutboxWaiting, OutboxUnknown, true, "PENDING", "$2"}, // a person's retry
		{OutboxRefused, OutboxWaiting, true, "FAIL_PERMANENT", "$2"},
		{OutboxSent, OutboxUnknown, false, "FAIL_PERMANENT", "$2"},
		{OutboxSent, OutboxRefused, true, "SUCCESS", "$2"},
	} {
		now = now.Add(time.Second)
		moved, err := s.MoveOutbox(ctx, OutboxEntry{EventID: "$1", State: c.to, Reason: "R"}, c.from)
		e, _ := s.GetEvent(ctx, "$1")
		next, _ := s.NextOutbox(ctx, "!r")
		if err != nil || moved != c.moved || e.SendStatus != c.status || next.EventID != c.next {
			t.Fatalf("%d, %s to %s: moved %v %v, %s, next %s", i, c.from, c.to, moved, err, e.SendStatus, next.EventID)
		}
	}
}

// Task #544: a send's outcome moves its outbox entry and its visible message together. An X echo timeout that has
// already marked the outbox failed cannot overwrite the message after the echo's confirmation: the confirmation
// waits for the timeout's transaction, then moves both to sent.
func TestMoveOutboxIsAtomic(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	if _, err := s.CreateRoom(ctx, Room{ID: "!r", BridgeID: "local-twitter"}); err != nil {
		t.Fatal(err)
	}
	addSend(t, s, "$1", "")
	if _, err := s.MoveOutbox(ctx, OutboxEntry{EventID: "$1", State: OutboxPending}, OutboxWaiting); err != nil {
		t.Fatal(err)
	}
	paused, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	moveHook = func(eventID, state string) {
		if eventID == "$1" && state == OutboxUnknown {
			once.Do(func() {
				close(paused)
				<-release
			})
		}
	}
	t.Cleanup(func() { moveHook = nil })
	timedOut := make(chan bool)
	go func() {
		moved, _ := s.MoveOutbox(ctx, OutboxEntry{EventID: "$1", State: OutboxUnknown, Message: "timeout"}, OutboxPending)
		timedOut <- moved
	}()
	<-paused // the timeout has moved the outbox, not yet the message
	confirmed := make(chan bool)
	go func() {
		moved, _ := s.MoveOutbox(ctx, OutboxEntry{EventID: "$1", State: OutboxSent}, OutboxPending, OutboxUnknown)
		confirmed <- moved
	}()
	select {
	case <-confirmed:
		t.Fatal("the confirmation ran inside the timeout's update")
	case <-time.After(100 * time.Millisecond):
	}
	close(release)
	if !<-timedOut || !<-confirmed {
		t.Fatal("both outcomes should apply, in turn")
	}
	o, _ := s.OutboxByEvent(ctx, "$1")
	e, _ := s.GetEvent(ctx, "$1")
	if o.State != OutboxSent || e.SendStatus != "SUCCESS" || e.SendReason != "" {
		t.Fatalf("outbox %s, message %s %s", o.State, e.SendStatus, e.SendReason)
	}
	// The other order: a timeout after the confirmation changes neither record.
	if moved, _ := s.MoveOutbox(ctx, OutboxEntry{EventID: "$1", State: OutboxUnknown, Message: "timeout"}, OutboxPending); moved {
		t.Fatal("a stale timeout moved a sent message")
	}
	if e, _ = s.GetEvent(ctx, "$1"); e.SendStatus != "SUCCESS" {
		t.Fatalf("stale timeout overwrote the message: %s", e.SendStatus)
	}
}

// A store of an older binary: its failures get today's words, and what it had handed over is never "not sent yet".
func TestOlderOutbox(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err = s.CreateRoom(ctx, Room{ID: "!r", BridgeID: "b"}); err != nil {
		t.Fatal(err)
	}
	rows := []struct{ id, state, status, reason, want, wantStatus string }{
		{"$pending", "pending", "PENDING", "", OutboxPending, "PENDING"},
		{"$sent", "sent", "SUCCESS", "", OutboxSent, "SUCCESS"},
		{"$refused", "failed", "FAIL_PERMANENT", "NO_PERMISSION", OutboxRefused, "FAIL_PERMANENT"},
		{"$restart", "failed", "FAIL_PERMANENT", "UNKNOWN_OUTCOME", OutboxUnknown, "FAIL_RETRIABLE"},
		{"$timeout", "failed", "FAIL_RETRIABLE", "TOO_OLD", OutboxUnknown, "FAIL_RETRIABLE"},
		{"$unsupported", "failed", "FAIL_RETRIABLE", "com.beeper.unsupported_event", OutboxRefused, "FAIL_PERMANENT"},
	}
	for _, r := range rows {
		if _, err = s.InsertEvent(ctx, &Event{ID: r.id, RoomID: "!r", Sender: "@me:hachi.local", TSMS: 1, Type: "TEXT", IsSender: true, SendStatus: r.status, SendReason: r.reason}); err != nil {
			t.Fatal(err)
		}
	}
	for _, q := range []string{`DROP TABLE outbox`, `CREATE TABLE outbox (event_id TEXT PRIMARY KEY, room_id TEXT NOT NULL, idem_key TEXT NOT NULL DEFAULT '', state TEXT NOT NULL,
		reason TEXT NOT NULL DEFAULT '', message TEXT NOT NULL DEFAULT '', created_ms INTEGER NOT NULL, updated_ms INTEGER NOT NULL)`} {
		if _, err = s.DB().Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	for _, r := range rows {
		if _, err = s.DB().Exec(`INSERT INTO outbox VALUES (?, '!r', ?, ?, ?, '', 1, 1)`, r.id, r.id, r.state, r.reason); err != nil {
			t.Fatal(err)
		}
	}
	for range 2 { // the second start changes nothing
		_ = s.Close()
		if s, err = Open(dir); err != nil {
			t.Fatal(err)
		}
		for _, r := range rows {
			o, err := s.OutboxByKey(ctx, "!r", r.id)
			if err != nil {
				t.Fatal(err)
			}
			if e, _ := s.GetEvent(ctx, r.id); o.State != r.want || e.SendStatus != r.wantStatus {
				t.Fatalf("%s: %s %s", r.id, o.State, e.SendStatus)
			}
		}
		if _, err = s.NextOutbox(ctx, "!r"); !errors.Is(err, ErrNotFound) {
			t.Fatalf("something would be sent again: %v", err)
		}
	}
	_ = s.Close()
}

// A message that begins or ends to wait for its app is told again; its send status says neither.
func TestWaitingIsTold(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	if _, err := s.CreateRoom(ctx, Room{ID: "!r", BridgeID: "b"}); err != nil {
		t.Fatal(err)
	}
	addSend(t, s, "$1", "")
	told := 0
	s.SetNotifier(func(c Change) {
		if c.Kind == MessageUpserted {
			told++
		}
	})
	for i, c := range []struct {
		to, from, reason string
		told             int
		waits            bool
	}{
		{OutboxWaiting, OutboxWaiting, "NOT_CONNECTED", 1, true},
		{OutboxWaiting, OutboxWaiting, "NOT_CONNECTED", 1, true},
		{OutboxPending, OutboxWaiting, "", 2, false},
		{OutboxWaiting, OutboxPending, "", 2, false},
		{OutboxPending, OutboxWaiting, "", 2, false},
		{OutboxSent, OutboxPending, "", 3, false},
	} {
		if moved, err := s.MoveOutbox(ctx, OutboxEntry{EventID: "$1", State: c.to, Reason: c.reason}, c.from); err != nil || !moved {
			t.Fatalf("%d: %v %v", i, moved, err)
		}
		e, _ := s.GetEvent(ctx, "$1")
		waits, err := s.Waiting(ctx, []*Event{e})
		if err != nil || waits["$1"] != c.waits || told != c.told {
			t.Fatalf("%d: waits %v, told %d, %v", i, waits, told, err)
		}
	}
}

// The second part of a network message tells the first one again: they are a group from then on.
func TestPartsAreTold(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	room(t, s, "!r", "l1", "R", false)
	var told [][]string
	s.SetNotifier(func(c Change) {
		if c.Kind == MessageUpserted {
			told = append(told, c.MessageIDs)
		}
	})
	var evts []*Event
	for _, e := range []Event{{ID: "$a", NetMsgID: "n1"}, {ID: "$copy", NetMsgID: "n2", Hidden: true}, {ID: "$b", NetMsgID: "n1"}, {ID: "$c", NetMsgID: "n2"}, {ID: "$d"}} {
		e.RoomID, e.Sender, e.TSMS, e.Type = "!r", "@a:hachi.local", 1000, "IMAGE"
		if _, err := s.InsertEvent(ctx, &e); err != nil {
			t.Fatal(err)
		}
		evts = append(evts, &e)
	}
	if got := fmt.Sprint(told); got != "[[$a] [$copy] [$b $a] [$c] [$d]]" {
		t.Errorf("told %s", got)
	}
	if got, err := s.Groups(ctx, "!r", evts); err != nil || fmt.Sprint(got) != "map[n1:true]" {
		t.Errorf("%v %v", got, err)
	}
}

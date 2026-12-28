package send

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/rs/zerolog"
	metaconnector "go.mau.fi/mautrix-meta/pkg/connector"
	"go.mau.fi/mautrix-meta/pkg/instameow"
	"go.mau.fi/mautrix-meta/pkg/messagix/dgw"
	"go.mau.fi/mautrix-telegram/pkg/gotd/pool"
	"go.mau.fi/mautrix-telegram/pkg/gotd/rpc"
	"go.mau.fi/mautrix-twitter/pkg/twittermeow"
	"go.mau.fi/whatsmeow"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/networkid"
	bridgestatus "maunium.net/go/mautrix/bridgev2/status"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"

	"github.com/hachi-hq/hachi-inbox/bridged/internal/accounts"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/bridges"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/fakenet"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/ids"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/store"
)

// network is a login on a network that answers each message and reaction as the test says.
type network struct {
	*fakenet.Client
	caption event.CapabilitySupportLevel
	files   event.FileFeatureMap // instead of fakenet's, which takes every file

	mu  sync.Mutex
	got []string // each message that came, with the quoted message's ID behind it
	say func(text string) error
}

func (n *network) come(text string) error {
	n.mu.Lock()
	n.got = append(n.got, text)
	say := n.say
	n.mu.Unlock()
	if say == nil {
		return nil
	}
	return say(text)
}

func (n *network) answer(say func(text string) error) {
	n.mu.Lock()
	n.say = say
	n.mu.Unlock()
}

func (n *network) messages() []string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return append([]string{}, n.got...)
}

func (n *network) HandleMatrixMessage(_ context.Context, msg *bridgev2.MatrixMessage) (*bridgev2.MatrixMessageResponse, error) {
	text := msg.Content.Body
	if msg.ReplyTo != nil {
		text += " > " + string(msg.ReplyTo.MXID)
	}
	if err := n.come(text); err != nil {
		return nil, err
	}
	return &bridgev2.MatrixMessageResponse{DB: &database.Message{ID: networkid.MessageID(ids.Random("net")), SenderID: n.GetUserID(), Timestamp: time.Now()}}, nil
}

func (n *network) HandleMatrixReaction(_ context.Context, msg *bridgev2.MatrixReaction) (*database.Reaction, error) {
	return nil, n.come(msg.Content.RelatesTo.Key)
}

func (n *network) GetCapabilities(ctx context.Context, portal *bridgev2.Portal) *event.RoomFeatures {
	caps := n.Client.GetCapabilities(ctx, portal)
	caps.File[event.MsgImage].Caption = n.caption
	if n.files != nil {
		caps.File = n.files
	}
	return caps
}

type world struct {
	t    *testing.T
	st   *store.Store
	b    *bridges.Bridge
	fn   *fakenet.Connector
	net  *network
	room *store.Room
	mu   sync.Mutex
	s    *Sender
}

func yes() error { return nil }

// newWorld is a running bridge with one connected login and one chat, and a sender that is not started.
func newWorld(t *testing.T) *world {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	w := &world{t: t, st: st, fn: fakenet.New()}
	w.s = w.newSender()
	w.b, err = bridges.Open(fakenet.Network(w.fn), dir, st, zerolog.Nop(), bridges.Hooks{
		BridgeState: func(b *bridges.Bridge, state *bridgestatus.BridgeState) {
			_ = accounts.Record(ctx, st, b.Net.BridgeID, state)
		},
		MessageStatus: func(b *bridges.Bridge, ms *bridgev2.MessageStatus, info *bridgev2.MessageStatusEventInfo) {
			w.sender().OnStatus(ctx, b, ms, info)
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err = w.b.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		w.sender().Drain(time.Second)
		w.b.Stop()
		_ = st.Close()
	})
	if err = w.fn.LogIn(ctx, "me", "Me"); err != nil {
		t.Fatal(err)
	}
	chat, err := w.fn.CreateChat(ctx, "me", "c1", "Alice", false, []fakenet.Participant{{ID: "alice", Name: "Alice"}})
	if err != nil {
		t.Fatal(err)
	}
	rooms, _, err := st.ListRooms(ctx, store.RoomQuery{Limit: 10})
	if err != nil || len(rooms) != 1 {
		t.Fatalf("rooms: %v %v (chat %v)", rooms, err, chat)
	}
	w.room = rooms[0]
	login := w.b.Login("me")
	w.net = &network{Client: login.Client.(*fakenet.Client), caption: event.CapLevelFullySupported}
	login.Client = w.net
	w.line("CONNECTED")
	return w
}

func (w *world) newSender() *Sender {
	s := New(w.st, zerolog.Nop())
	s.answerIn, s.pause = 400*time.Millisecond, 10*time.Millisecond
	return s
}

func (w *world) sender() *Sender {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.s
}

func (w *world) start() { w.sender().Start(func(string) *bridges.Bridge { return w.b }) }

// restart: the process is killed as it is now, and a new one starts on the same store.
func (w *world) restart() {
	w.t.Helper()
	w.sender().Drain(0)
	s := w.newSender()
	w.mu.Lock()
	w.s = s
	w.mu.Unlock()
	if _, err := s.Recover(context.Background()); err != nil {
		w.t.Fatal(err)
	}
	w.start()
	w.connected()
}

// connected: the login says it is, once more (bridgev2 passes on only what is new).
func (w *world) connected() {
	if err := w.st.SetAccountState(context.Background(), store.AccountState{BridgeID: w.b.Net.BridgeID, LoginID: "me", State: "CONNECTED"}); err != nil {
		w.t.Error(err)
	}
}

func (w *world) line(state string) {
	w.t.Helper()
	if err := w.fn.Disconnect("me", state, state); err != nil {
		w.t.Fatal(err)
	}
	w.eventually("line "+state, func() bool {
		return w.st.GetAccountState(context.Background(), w.b.Net.BridgeID, "me").State == state
	})
}

func (w *world) send(text, key string) (string, error) {
	return w.sender().Send(context.Background(), w.room, Request{Text: text, IdemKey: key}, yes)
}

// row is the state of the send with this key, and what its message shows.
func (w *world) row(key string) string {
	w.t.Helper()
	o, err := w.st.OutboxByKey(context.Background(), w.room.ID, key)
	if err != nil {
		return err.Error()
	}
	state, shown, _ := sendState(w.t, w.st, o.EventID)
	return state + " " + shown
}

func (w *world) eventually(what string, ok func() bool) {
	w.t.Helper()
	for end := time.Now().Add(5 * time.Second); !ok(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			w.t.Fatalf("timed out: %s", what)
		}
	}
}

func (w *world) want(key, row string, messages ...string) {
	w.t.Helper()
	w.eventually(key+" is "+row, func() bool { return w.row(key) == row })
	time.Sleep(50 * time.Millisecond) // time for a second send that must not be
	if got := w.net.messages(); len(got)+len(messages) > 0 && !reflect.DeepEqual(got, messages) {
		w.t.Fatalf("the network got %q, want %q", got, messages)
	}
	if got := w.row(key); got != row {
		w.t.Fatalf("%s is %s, want %s", key, got, row)
	}
}

func kind(err error) string {
	var no *Refused
	switch {
	case err == nil:
		return "ok"
	case errors.As(err, &no):
		return "refused: " + no.Message
	case errors.Is(err, ErrUnknown):
		return "unknown"
	case errors.Is(err, ErrConflict):
		return "conflict"
	}
	return err.Error()
}

func certain(err error) error {
	return bridgev2.WrapErrorInStatus(err).WithIsCertain(true).WithMessage("no")
}

// What each network's connector gives when the line is down, and near misses: only a sure "nothing left" waits.
func TestLineDownOfEachNetwork(t *testing.T) {
	dial := &net.OpError{Op: "dial", Err: errors.New("no route to host")}
	uncertain := func(err error) error { return bridgev2.WrapErrorInStatus(err) }
	xRequest := func(err error) error {
		return fmt.Errorf("%w: %w", twittermeow.ErrRequestFailed, &url.Error{Op: "Post", URL: "x", Err: err})
	}
	for _, c := range []struct {
		name string
		err  error
		want string
	}{
		{"whatsapp, first write", certain(fmt.Errorf("failed to send message node: %w", whatsmeow.ErrNotConnected)), store.OutboxWaiting},
		{"whatsapp, second write", certain(whatsmeow.ErrNotConnected), store.OutboxUnknown},
		{"whatsapp, upload", certain(fmt.Errorf("failed to upload: %w", whatsmeow.ErrIQTimedOut)), store.OutboxWaiting},
		{"whatsapp, no answer", uncertain(whatsmeow.ErrMessageTimedOut), store.OutboxUnknown},
		{"whatsapp, cut while it waited", uncertain(&whatsmeow.DisconnectedError{Action: "message send"}), store.OutboxUnknown},
		{"whatsapp, server refused", certain(whatsmeow.ErrServerReturnedError), store.OutboxRefused},
		{"messenger, no socket for a minute", metaconnector.ErrNotConnected, store.OutboxWaiting},
		{"messenger, no socket", certain(dgw.ErrSocketNotOpen), store.OutboxWaiting},
		{"messenger, no socket after a try", uncertain(dgw.ErrSocketNotOpen), store.OutboxUnknown},
		{"messenger, not confirmed", metaconnector.ErrMessageNotConfirmed, store.OutboxUnknown},
		{"messenger, rejected", metaconnector.ErrServerRejectedMessage, store.OutboxRefused},
		{"instagram, no client", certain(instameow.ErrClientIsNil), store.OutboxWaiting},
		{"instagram, upload", certain(fmt.Errorf("failed to upload: %w", dial)), store.OutboxWaiting},
		{"instagram, request failed after tries", uncertain(dial), store.OutboxUnknown},
		{"telegram, dead", uncertain(fmt.Errorf("invoke pool: %w", pool.ErrConnDead)), store.OutboxWaiting},
		{"telegram, closed", uncertain(rpc.ErrEngineClosed), store.OutboxWaiting},
		{"telegram, write failed", uncertain(io.ErrClosedPipe), store.OutboxUnknown},
		{"x, no connection", uncertain(xRequest(dial)), store.OutboxWaiting},
		{"x, connection lost", uncertain(xRequest(&net.OpError{Op: "read", Err: io.EOF})), store.OutboxUnknown},
		{"x, outcome unknown", uncertain(fmt.Errorf("%w: %w", twittermeow.ErrSendOutcomeUnknown, xRequest(dial))), store.OutboxUnknown},
		{"linkedin, the last of six tries", uncertain(dial), store.OutboxUnknown},
		{"signed out", uncertain(bridgev2.ErrNotLoggedIn), store.OutboxRefused},
		{"kind of file not taken", bridgev2.ErrMediaDurationTooLong, store.OutboxRefused},
		{"crash in the connector", bridgev2.ErrPanicInEventHandler, store.OutboxUnknown},
		{"an error nobody knows", uncertain(errors.New("?")), store.OutboxUnknown},
	} {
		t.Run(c.name, func(t *testing.T) {
			st := bridgev2.WrapErrorInStatus(c.err)
			if state, _, _ := outcome(&st); state != c.want {
				t.Fatalf("%s, want %s", state, c.want)
			}
		})
	}
}

// The process is killed at each step of a send. The new one sends only what surely never left, and the same key never
// makes a second message.
func TestKilledAtEachStep(t *testing.T) {
	t.Run("saved, not handed over", func(t *testing.T) {
		w := newWorld(t)
		if _, err := w.send("hi", "k"); kind(err) != "unknown" { // no worker runs yet
			t.Fatal(err)
		}
		w.want("k", "waiting PENDING")
		w.restart()
		w.want("k", "sent SUCCESS", "hi")
		if _, err := w.send("hi", "k"); err != nil {
			t.Fatal(err)
		}
		w.want("k", "sent SUCCESS", "hi")
	})
	t.Run("marked as handed over, before the call", func(t *testing.T) {
		w := newWorld(t)
		_, _ = w.send("hi", "k")
		o, _ := w.st.OutboxByKey(context.Background(), w.room.ID, "k")
		put(t, w.st, o.EventID, store.OutboxPending, "")
		w.restart()
		if _, err := w.send("hi", "k"); kind(err) != "unknown" {
			t.Fatal(err)
		}
		w.want("k", "unknown FAIL_RETRIABLE")
	})
	t.Run("at the network, before its answer", func(t *testing.T) {
		w := newWorld(t)
		release := make(chan struct{})
		w.net.answer(func(string) error { <-release; return nil })
		w.start()
		if _, err := w.send("hi", "k"); kind(err) != "unknown" {
			t.Fatal(err)
		}
		w.want("k", "pending PENDING", "hi")
		w.restart()
		if _, err := w.send("hi", "k"); kind(err) != "unknown" {
			t.Fatal(err)
		}
		w.want("k", "unknown FAIL_RETRIABLE", "hi")
		close(release) // the network's yes still counts
		w.want("k", "sent SUCCESS", "hi")
	})
	t.Run("answered", func(t *testing.T) {
		w := newWorld(t)
		w.start()
		first, err := w.send("hi", "k")
		if err != nil {
			t.Fatal(err)
		}
		w.restart()
		if again, err := w.send("hi", "k"); err != nil || again != first {
			t.Fatalf("%s, then %s: %v", first, again, err)
		}
		w.want("k", "sent SUCCESS", "hi")
	})
}

// The answer is what the network said, and so is the row. The same key again: sent and unknown never go twice, refused
// goes again.
func TestAnswerIsTheNetworks(t *testing.T) {
	for _, c := range []struct {
		name          string
		err           error
		answer, row   string
		again         string // the answer to the same key, once the network says yes
		messagesAfter int
	}{
		{"taken", nil, "ok", "sent SUCCESS", "ok", 1},
		{"refused", certain(errors.New("blocked")), "refused: no", "refused FAIL_PERMANENT", "ok", 2},
		{"nobody knows", errors.New("read: connection reset"), "unknown", "unknown FAIL_RETRIABLE", "unknown", 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newWorld(t)
			w.start()
			w.net.answer(func(string) error { return c.err })
			if _, err := w.send("hi", "k"); kind(err) != c.answer {
				t.Fatalf("answer: %v", err)
			}
			w.want("k", c.row, "hi")
			w.net.answer(nil)
			if _, err := w.send("other words", "k"); kind(err) != "conflict" {
				t.Fatalf("other words: %v", err)
			}
			if _, err := w.send("hi", "k"); kind(err) != c.again {
				t.Fatalf("the same key: %v", err)
			}
			if got := w.net.messages(); len(got) != c.messagesAfter {
				t.Fatalf("the network got %q", got)
			}
		})
	}
	t.Run("a gone account does not hide that it may have gone", func(t *testing.T) {
		w := newWorld(t)
		w.start()
		w.net.answer(func(string) error { return errors.New("reset") })
		_, _ = w.send("hi", "k")
		gone := func() error { return errors.New("gone") }
		if _, err := w.s.Send(context.Background(), w.room, Request{Text: "hi", IdemKey: "k"}, gone); kind(err) != "unknown" {
			t.Fatal(err)
		}
		if _, err := w.s.Send(context.Background(), w.room, Request{Text: "hi", IdemKey: "new"}, gone); kind(err) != "gone" {
			t.Fatal(err)
		}
	})
	t.Run("one key, asked many times at once", func(t *testing.T) {
		w := newWorld(t)
		w.start()
		var wg sync.WaitGroup
		for range 8 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if _, err := w.send("hi", "k"); err != nil {
					t.Error(err)
				}
			}()
		}
		wg.Wait()
		w.want("k", "sent SUCCESS", "hi")
	})
	t.Run("the same file uploaded again is the same message", func(t *testing.T) {
		a := Request{Text: "x", Upload: &store.Upload{ID: "1", MXC: "mxc://a/1", Name: "a.png", Mime: "image/png", Size: 3}}
		b := Request{Text: "x", FileName: "a.png", Upload: &store.Upload{ID: "2", MXC: "mxc://a/2", Name: "blob", Mime: "image/png", Size: 3}}
		if a.hash() != b.hash() {
			t.Fatal("another hash")
		}
		b.Upload.Size = 4
		if a.hash() == b.hash() {
			t.Fatal("another file, the same hash")
		}
	})
}

func TestWaitsForTheLine(t *testing.T) {
	t.Run("in order, each once, when it is back", func(t *testing.T) {
		w := newWorld(t)
		w.start()
		w.line("TRANSIENT_DISCONNECT")
		began := time.Now()
		for _, text := range []string{"one", "two", "three"} {
			if _, err := w.send(text, text); kind(err) != "unknown" {
				t.Fatal(err)
			}
		}
		if took := time.Since(began); took > w.s.answerIn {
			t.Fatalf("a message that cannot go now was waited for: %s", took)
		}
		w.want("three", "waiting PENDING")
		w.line("CONNECTED")
		w.want("three", "sent SUCCESS", "one", "two", "three")
	})
	t.Run("the connector says the line is down", func(t *testing.T) {
		w := newWorld(t)
		w.start()
		w.net.answer(func(string) error { return metaconnector.ErrNotConnected })
		if _, err := w.send("hi", "k"); kind(err) != "unknown" {
			t.Fatal(err)
		}
		if got := w.row("k"); got != "waiting PENDING" && got != "pending PENDING" {
			t.Fatal(got)
		}
		w.net.answer(nil)
		w.eventually("sent", func() bool { return w.row("k") == "sent SUCCESS" })
		n := len(w.net.messages())
		if time.Sleep(50 * time.Millisecond); len(w.net.messages()) != n {
			t.Fatal("sent again after the network took it")
		}
	})
	t.Run("not longer than an hour", func(t *testing.T) {
		w := newWorld(t)
		w.line("TRANSIENT_DISCONNECT")
		_, _ = w.send("old", "k")
		if _, err := w.st.DB().Exec(`UPDATE outbox SET created_ms = created_ms - 3700000`); err != nil {
			t.Fatal(err)
		}
		w.start()
		w.want("k", "refused FAIL_PERMANENT")
		w.line("CONNECTED")
		w.want("k", "refused FAIL_PERMANENT")
	})
	t.Run("not longer than an hour on a line that takes nothing", func(t *testing.T) {
		w := newWorld(t)
		w.net.answer(func(string) error { return metaconnector.ErrNotConnected })
		_, _ = w.send("old", "k")
		if _, err := w.st.DB().Exec(`UPDATE outbox SET created_ms = created_ms - 3700000`); err != nil {
			t.Fatal(err)
		}
		w.start()
		w.want("k", "refused FAIL_PERMANENT")
		w.net.answer(nil)
		if _, err := w.send("again", "k2"); err != nil {
			t.Fatal(err)
		}
		w.want("k", "refused FAIL_PERMANENT", "again")
	})
	t.Run("not for an account that must sign in", func(t *testing.T) {
		w := newWorld(t)
		w.start()
		w.line("BAD_CREDENTIALS")
		if _, err := w.send("hi", "k"); kind(err) != "refused: BAD_CREDENTIALS" {
			t.Fatal(err)
		}
		w.want("k", "refused FAIL_PERMANENT")
	})
	t.Run("a state of the last run says nothing", func(t *testing.T) {
		w := newWorld(t)
		w.line("TRANSIENT_DISCONNECT")
		w.line("CONNECTED")
		if _, err := w.s.Recover(context.Background()); err != nil {
			t.Fatal(err)
		}
		w.st.SetClock(func() time.Time { return time.Now().Add(-time.Minute) }) // set back since: no matter
		w.start()
		began := time.Now()
		time.AfterFunc(200*time.Millisecond, w.connected)
		if _, err := w.send("hi", "k"); err != nil || time.Since(began) < 200*time.Millisecond { // worth waiting for
			t.Fatalf("%v after %s", err, time.Since(began))
		}
	})
}

func TestRetry(t *testing.T) {
	w := newWorld(t)
	w.start()
	ctx := context.Background()
	w.net.answer(func(string) error { return errors.New("reset") })
	_, _ = w.send("hi", "k")
	o, _ := w.st.OutboxByKey(ctx, w.room.ID, "k")
	if err := w.s.Retry(ctx, w.room, o.EventID, "r1", yes); kind(err) != "unknown" {
		t.Fatal(err)
	}
	w.want("k", "unknown FAIL_RETRIABLE", "hi", "hi")
	w.net.answer(nil)
	// The same retry asked again (its answer was lost) sends nothing.
	if err := w.s.Retry(ctx, w.room, o.EventID, "r1", yes); kind(err) != "unknown" {
		t.Fatal(err)
	}
	w.want("k", "unknown FAIL_RETRIABLE", "hi", "hi")
	for range 2 { // the second finds it sent
		if err := w.s.Retry(ctx, w.room, o.EventID, "r2", yes); err != nil {
			t.Fatal(err)
		}
	}
	w.want("k", "sent SUCCESS", "hi", "hi", "hi")
	if err := w.s.Retry(ctx, w.room, "$not-from-here", "", yes); kind(err) != "conflict" {
		t.Fatal(err)
	}
}

func TestWordsOnAFile(t *testing.T) {
	up := &store.Upload{ID: "u", MXC: "mxc://hachi.local/m1", Name: "a.png", Mime: "image/png", Size: 3}
	for _, c := range []struct {
		name    string
		caption event.CapabilitySupportLevel
		want    []string
	}{
		{"taken", event.CapLevelFullySupported, []string{"look > $q"}},
		{"dropped", event.CapLevelDropped, []string{"a.png", "look > $q"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newWorld(t)
			w.net.caption = c.caption
			w.start()
			quoted, err := w.send("before", "q")
			if err != nil {
				t.Fatal(err)
			}
			want := []string{"before"}
			for _, text := range c.want {
				if i := len(text) - 2; text[i:] == "$q" {
					text = text[:i] + quoted
				}
				want = append(want, text)
			}
			first := ""
			for range 2 {
				eventID, err := w.s.Send(context.Background(), w.room, Request{Text: "look", ReplyTo: quoted, Upload: up, IdemKey: "k"}, yes)
				if err != nil || first != "" && first != eventID {
					t.Fatalf("%s, then %s: %v", first, eventID, err)
				}
				first = eventID
			}
			w.want("k", "sent SUCCESS", want...)
			if e, _ := w.st.GetEvent(context.Background(), first); e.Type != "IMAGE" {
				t.Fatalf("the answer is the %s's ID", e.Type)
			}
		})
	}
}

// Words that go after their file: they stay with one that is refused, and "refused" is never said when one of the two went.
func TestWordsAfterAFile(t *testing.T) {
	up := &store.Upload{ID: "u", MXC: "mxc://hachi.local/m1", Name: "a.png", Mime: "image/png", Size: 3}
	for _, c := range []struct {
		refuse, answer, file, words string
		got, after                  []string // what the network got, and after the same key when it takes everything
	}{
		{"a.png", "refused: no", "refused FAIL_PERMANENT", "refused FAIL_PERMANENT", []string{"a.png"}, []string{"a.png", "a.png", "look"}},
		{"look", "unknown", "sent SUCCESS", "refused FAIL_PERMANENT", []string{"a.png", "look"}, []string{"a.png", "look"}},
	} {
		t.Run(c.refuse+" refused", func(t *testing.T) {
			w := newWorld(t)
			w.net.caption = event.CapLevelDropped
			w.net.answer(func(text string) error {
				if text == c.refuse {
					return certain(errors.New("blocked"))
				}
				return nil
			})
			w.start()
			send := func() error {
				_, err := w.s.Send(context.Background(), w.room, Request{Text: "look", Upload: up, IdemKey: "k"}, yes)
				return err
			}
			if err := send(); kind(err) != c.answer {
				t.Fatal(err)
			}
			w.want("k", c.file, c.got...)
			rows, _, err := w.st.ListEvents(context.Background(), w.room.ID, nil, false, 10, false)
			if err != nil || len(rows) != 2 {
				t.Fatal(rows, err)
			}
			for i, want := range []string{c.file, c.words} {
				if state, shown, _ := sendState(t, w.st, rows[i].ID); state+" "+shown != want {
					t.Fatalf("%q is %s %s", rows[i].Text, state, shown)
				}
			}
			w.net.answer(nil)
			_ = send()
			w.want("k", "sent SUCCESS", c.after...)
		})
	}
}

func TestQuoteThatIsGone(t *testing.T) {
	w := newWorld(t)
	w.start()
	ctx := context.Background()
	_, _ = w.send("deleted later", "deleted")
	w.net.answer(func(string) error { return certain(errors.New("blocked")) })
	_, _ = w.send("refused", "refused")
	w.net.answer(nil)
	want := w.net.messages()
	for _, key := range []string{"deleted", "refused"} {
		q, _ := w.st.OutboxByKey(ctx, w.room.ID, key)
		if key == "deleted" {
			if _, err := w.st.DB().Exec(`UPDATE events SET deleted = 1 WHERE event_id = ?`, q.EventID); err != nil {
				t.Fatal(err)
			}
		}
		req := Request{Text: "re " + key, ReplyTo: q.EventID, IdemKey: "re " + key}
		eventID, err := w.s.Send(ctx, w.room, req, yes)
		if err != nil {
			t.Fatal(err)
		}
		want = append(want, req.Text)
		w.want(req.IdemKey, "sent SUCCESS", want...)
		if e, _ := w.st.GetEvent(ctx, eventID); e.ReplyTo != "" {
			t.Fatalf("the quote is still stored: %s", e.Content)
		}
		if again, err := w.s.Send(ctx, w.room, req, yes); err != nil || again != eventID {
			t.Fatalf("the same key: %s %v", again, err)
		}
	}
}

// A reaction is saved when the network took it: at once, late, or never.
func TestReactionAsksTheNetworkFirst(t *testing.T) {
	w := newWorld(t)
	w.start()
	ctx := context.Background()
	target, err := w.send("hi", "k")
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	saved := 0
	count := func() int { mu.Lock(); defer mu.Unlock(); return saved }
	react := func(key string) error {
		content := &event.ReactionEventContent{RelatesTo: event.RelatesTo{Type: event.RelAnnotation, EventID: id.EventID(target), Key: key}}
		evt := &event.Event{ID: id.EventID(ids.Random("$")), RoomID: id.RoomID(w.room.ID), Sender: "@me:hachi.local", Type: event.EventReaction,
			Timestamp: time.Now().UnixMilli(), Content: event.Content{Parsed: content}}
		return w.s.Ask(ctx, w.room, evt, func() { mu.Lock(); saved++; mu.Unlock() })
	}
	w.net.answer(func(string) error { return certain(errors.New("not this one")) })
	if err = react("🦀"); kind(err) != "refused: no" || count() != 0 {
		t.Fatalf("%v, saved %d", err, count())
	}
	w.net.answer(nil)
	if err = react("👍"); err != nil || count() != 1 {
		t.Fatalf("%v, saved %d", err, count())
	}
	release := make(chan struct{})
	w.net.answer(func(string) error { <-release; return nil })
	if err = react("🎉"); kind(err) != "unknown" || count() != 1 {
		t.Fatalf("%v, saved %d", err, count())
	}
	close(release)
	w.eventually("the late yes is saved", func() bool { return count() == 2 })
	w.line("TRANSIENT_DISCONNECT")
	if err = react("❤️"); kind(err) != "refused: The chat app is not connected right now" {
		t.Fatal(err)
	}
}

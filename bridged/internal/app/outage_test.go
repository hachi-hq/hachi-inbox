package app_test

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/rs/zerolog"

	"github.com/hachi-hq/hachi-inbox/bridged/internal/app"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/bridges"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/egress"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/egress/egresstest"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/fakenet"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/testlog"
)

// pushServer is a network's live server: it numbers its messages, pushes them over a websocket, and keeps them for a
// client that is away. A client that comes back gets every message after the last one it said it has.
type pushServer struct {
	mu    sync.Mutex
	made  int // messages 1..made exist
	acked int
	more  chan struct{}
}

func (s *pushServer) produce() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.made++
	close(s.more)
	s.more = make(chan struct{})
}

func (s *pushServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	c, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer c.CloseNow()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		defer cancel()
		for {
			_, data, err := c.Read(ctx)
			if err != nil {
				return
			}
			n, _ := strconv.Atoi(string(data))
			s.mu.Lock()
			s.acked = max(s.acked, n)
			s.mu.Unlock()
		}
	}()
	s.mu.Lock()
	next := s.acked + 1
	s.mu.Unlock()
	for {
		s.mu.Lock()
		made, more := s.made, s.more
		s.mu.Unlock()
		for ; next <= made; next++ {
			if c.Write(ctx, websocket.MessageText, []byte(strconv.Itoa(next))) != nil {
				return
			}
		}
		select {
		case <-more:
		case <-ctx.Done():
			return
		}
	}
}

// pushClient is a network's client: it goes out through MetaProxy as the real ones do, connects again when its
// connection drops, and knows of no trouble while a connection is only silent. It says what it has three messages
// late, so that a reconnect surely brings some again.
func pushClient(ctx context.Context, live string, roots *x509.CertPool, take func(n int) error) error {
	raw, err := bridges.MetaProxy()
	if err != nil {
		return err
	}
	proxy, err := url.Parse(raw)
	if err != nil {
		return err
	}
	hc := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(proxy), TLSClientConfig: &tls.Config{RootCAs: roots}}}
	connection := func() error {
		c, _, err := websocket.Dial(ctx, live, &websocket.DialOptions{HTTPClient: hc})
		if err != nil {
			return nil
		}
		defer c.CloseNow()
		for {
			_, data, err := c.Read(ctx)
			if err != nil {
				return nil
			}
			n, _ := strconv.Atoi(string(data))
			if err = take(n); err != nil {
				return err
			}
			_ = c.Write(ctx, websocket.MessageText, []byte(strconv.Itoa(n-3)))
		}
	}
	for ctx.Err() == nil {
		if err = connection(); err != nil {
			return err
		}
		time.Sleep(20 * time.Millisecond)
	}
	return nil
}

// behindProxies is an inbox with a primary and a backup address, both able to reach srv. Its fake network counts as
// one whose traffic goes through them.
type behindProxies struct {
	*harness
	eg              *egress.Forwarder
	primary, backup *egresstest.Proxy
}

func startBehindProxies(t *testing.T, srv *egresstest.Server, more ...bridges.Network) *behindProxies {
	t.Helper()
	primary, backup := egresstest.NewProxy(t, "u", "p", srv.Everywhere), egresstest.NewProxy(t, "u", "q", srv.Everywhere)
	b := startBehind(t, egress.Options{Primary: primary.URL(), Backup: backup.URL(),
		Timings: egress.Timings{Idle: 60 * time.Millisecond, Busy: 15 * time.Millisecond, Probe: 200 * time.Millisecond, Dead: 400 * time.Millisecond}}, more...)
	b.primary, b.backup = primary, backup
	return b
}

func startBehind(t *testing.T, opts egress.Options, more ...bridges.Network) *behindProxies {
	t.Helper()
	b := &behindProxies{}
	dir := t.TempDir()
	log := testlog.New(t, zerolog.WarnLevel)
	opts.DataDir, opts.Log = dir, log
	var err error
	if b.eg, err = egress.Start(opts); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(b.eg.Close)
	t.Setenv(bridges.MetaProxyEnv, b.eg.URL()) // as hachi-bridged does
	fn := fakenet.New()
	net := fakenet.Network(fn)
	net.MetaProxy = true
	a, err := app.New(app.Options{DataDir: dir, Listen: "127.0.0.1:0", Token: token, Version: "test",
		Networks: append([]bridges.Network{net}, more...), Log: log, Egress: b.eg})
	if err != nil {
		t.Fatal(err)
	}
	if err = a.StartBridges(context.Background()); err != nil {
		t.Fatal(err)
	}
	b.harness = &harness{t: t, dir: dir, fn: fn, app: a, srv: httptest.NewServer(a.Handler())}
	t.Cleanup(b.stop)
	return b
}

func (b *behindProxies) using() string {
	var info struct{ Egress egress.Status }
	b.must("GET", "/v1/info", nil, &info)
	return info.Egress.Using
}

func (b *behindProxies) moved() {
	b.t.Helper()
	eventually(b.t, "the move", func() bool { return b.using() == "backup" })
}

// stored are the numbers in a chat, oldest first, as the connector reads them.
func (b *behindProxies) stored(chatID string) []int {
	b.t.Helper()
	var out []int
	for cursor := ""; ; {
		var page struct {
			Items        []struct{ Text string }
			HasMore      bool
			OldestCursor string
		}
		b.must("GET", "/v1/chats/"+esc(chatID)+"/messages?limit=100"+cursor, nil, &page)
		for _, m := range page.Items {
			n, err := strconv.Atoi(m.Text)
			if err != nil {
				b.t.Fatalf("a message that is no number: %q", m.Text)
			}
			out = append(out, n)
		}
		if !page.HasMore {
			slices.Reverse(out)
			return out
		}
		cursor = "&cursor=" + url.QueryEscape(page.OldestCursor)
	}
}

// outage is one death of the address in use while messages keep coming.
type outage struct {
	push   *pushServer
	client func(ctx context.Context, take func(n int) error) error
	// every is between two messages, patience how long the move and what comes after it may take.
	every, patience time.Duration
	kill, revive    func()
}

// run fails unless the inbox moves to the backup by itself and has every message once, in order. The forwarder, the
// app, bridgev2 with its own handling of a repeated message, and the store are the real ones; the network (its server
// and its client, with a replay as the real ones have) is the one above.
func (o outage) run(t *testing.T, b *behindProxies) {
	t.Helper()
	if err := b.fn.LogIn(context.Background(), "one", "One"); err != nil {
		t.Fatal(err)
	}
	if _, err := b.fn.CreateChat(context.Background(), "one", "c1", "Pal", false, []fakenet.Participant{{ID: "pal", Name: "Pal"}}); err != nil {
		t.Fatal(err)
	}
	began := time.Now()
	ctx, cancel := context.WithCancel(context.Background())
	client := make(chan error, 1)
	var received atomic.Int64 // repeats included
	go func() {
		client <- o.client(ctx, func(n int) error {
			received.Add(1)
			_, _, err := b.fn.Receive(ctx, fakenet.Incoming{ID: fmt.Sprint("push-", n), ChatID: "c1", SenderID: "pal", Text: fmt.Sprint(n), TS: began.Add(time.Duration(n) * time.Millisecond)})
			return err
		})
	}()
	defer func() {
		cancel()
		if err := <-client; err != nil && !strings.Contains(err.Error(), "context canceled") {
			t.Error(err)
		}
	}()
	// The producer never stops, whatever the addresses do, until the test ends it.
	stop, stopped := make(chan struct{}), make(chan struct{})
	var once sync.Once
	end := func() { once.Do(func() { close(stop) }); <-stopped }
	defer end()
	go func() {
		defer close(stopped)
		for {
			select {
			case <-stop:
				return
			case <-time.After(o.every):
				o.push.produce()
			}
		}
	}()
	made := func() int {
		o.push.mu.Lock()
		defer o.push.mu.Unlock()
		return o.push.made
	}
	var chatID string
	within(t, o.patience, "messages through the primary", func() bool {
		var list struct{ Items []struct{ ID string } }
		b.must("GET", "/v1/chats", nil, &list)
		if len(list.Items) == 0 {
			return false
		}
		chatID = list.Items[0].ID
		return len(b.stored(chatID)) > 30
	})
	ws := b.ws(nil) // the connector's own connection: it must live through all of it
	if b.using() != "primary" {
		t.Fatalf("before the outage: using the %s", b.using())
	}

	killed, at := made(), time.Now()
	o.kill()
	within(t, o.patience, "the move", func() bool { return b.using() == "backup" })
	atMove, took := made(), time.Since(at)
	within(t, o.patience, "messages through the backup", func() bool { return len(b.stored(chatID)) > atMove+30 })
	// The first address back changes nothing.
	o.revive()
	time.Sleep(500 * time.Millisecond)
	end()

	total := made()
	within(t, o.patience, "the last message", func() bool { got := b.stored(chatID); return len(got) > 0 && slices.Max(got) == total })
	got := b.stored(chatID)
	want := make([]int, total)
	for i := range want {
		want[i] = i + 1
	}
	if !slices.Equal(got, want) {
		t.Errorf("%d messages made, %d in the inbox: %v", total, len(got), got)
	}
	repeats := int(received.Load()) - total
	if repeats <= 0 {
		t.Error("nothing came twice: this run proves nothing about repeats")
	}
	t.Logf("moved after %s; %d messages (%d while the address was dead), %d came twice, %d stored", took.Round(time.Millisecond), total, atMove-killed, repeats, len(got))
	if b.using() != "backup" {
		t.Errorf("after the move: using the %s", b.using())
	}
	ws.next(func(m obj) bool { return strings.Contains(fmt.Sprint(m), fmt.Sprintf("text:%d ", total)) })
}

func TestNoMessageLostOrRepeatedInAnOutage(t *testing.T) {
	for name, death := range map[string]egresstest.Death{"tunnels reset": egresstest.Reset, "tunnels hang": egresstest.Hang} {
		t.Run(name, func(t *testing.T) {
			push := &pushServer{more: make(chan struct{})}
			srv := egresstest.NewServer(t, push)
			b := startBehindProxies(t, srv)
			taken := 0
			outage{push: push, every: 5 * time.Millisecond, patience: 5 * time.Second,
				client: func(ctx context.Context, take func(n int) error) error {
					return pushClient(ctx, "wss://push.test/live", srv.Roots, take)
				},
				kill: func() {
					if n := len(b.backup.Opened()); n != 0 {
						t.Fatalf("before the outage: %d connections over the backup", n)
					}
					b.primary.Kill(death)
				},
				revive: func() { taken = b.primary.Taken(); b.primary.Revive() },
			}.run(t, b)
			if n := b.primary.Taken() - taken; n != 0 {
				t.Errorf("after the move: %d connections to the primary", n)
			}
			if !slices.Contains(b.backup.Opened(), "push.test:443") {
				t.Errorf("the backup opened %v", b.backup.Opened())
			}
		})
	}
}

// After a move, a login that gave up (UNKNOWN_ERROR) or whose live connection is down without its state saying so (X)
// is connected again. One the owner paused or must sign in to, one that works, and one of a network that does not go
// through the proxy are left alone.
func TestStuckLoginsReconnectAfterAMove(t *testing.T) {
	defer app.SetReconnectAfter(200*time.Millisecond, 200*time.Millisecond)()
	direct := fakenet.NewNamed("direct", "Direct")
	b := startBehindProxies(t, egresstest.NewServer(t, http.NotFoundHandler()), fakenet.Network(direct))
	ctx := context.Background()
	logIn := func(c *fakenet.Connector, id, state string) {
		t.Helper()
		if err := c.LogIn(ctx, id, id); err != nil {
			t.Fatal(err)
		}
		eventually(t, id+" connected", func() bool { return c.Connects(id) == 1 })
		if state != "" {
			if err := c.Disconnect(id, state, ""); err != nil {
				t.Fatal(err)
			}
		}
	}
	logIn(b.fn, "gave-up", "UNKNOWN_ERROR")
	logIn(b.fn, "dropped", "TRANSIENT_DISCONNECT")
	logIn(b.fn, "silent", "")
	b.fn.SetDown("silent")
	logIn(b.fn, "works", "")
	logIn(b.fn, "signed-out", "BAD_CREDENTIALS")
	logIn(b.fn, "paused", "")
	b.must("POST", "/v1/bridges/local-fakenet/logins/paused/pause", nil, nil)
	if err := b.fn.Disconnect("paused", "UNKNOWN_ERROR", ""); err != nil {
		t.Fatal(err)
	}
	logIn(direct, "elsewhere", "UNKNOWN_ERROR")

	time.Sleep(600 * time.Millisecond)
	if n := b.fn.Connects("gave-up"); n != 1 {
		t.Fatalf("connected %d times before the move", n)
	}
	b.primary.Kill(egresstest.Reset)
	b.moved()
	time.Sleep(time.Second)
	for id, want := range map[string]int{"gave-up": 2, "dropped": 2, "silent": 2, "works": 1, "signed-out": 1, "paused": 1} {
		if got := b.fn.Connects(id); got != want {
			t.Errorf("%s: connected %d times, want %d", id, got, want)
		}
	}
	if got := direct.Connects("elsewhere"); got != 1 {
		t.Errorf("a login that does not use the proxy: connected %d times", got)
	}
}

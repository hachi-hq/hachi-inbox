package egress

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/rs/zerolog"

	"github.com/hachi-hq/hachi-inbox/bridged/internal/egress/egresstest"
)

// quick is DefaultTimings about two hundred times faster.
var quick = Timings{Idle: 60 * time.Millisecond, Busy: 15 * time.Millisecond, Probe: 100 * time.Millisecond, Dead: 300 * time.Millisecond, Stay: time.Hour}

// sites are the probed hosts of the tests: they exist behind the test proxies only.
var sites = []string{"one.test:443", "two.test:443", "three.test:443"}

// logBuffer is the log of a run, every level of it.
type logBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *logBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *logBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// setup is an inbox's two addresses, with the sites behind both.
type setup struct {
	t               *testing.T
	primary, backup *egresstest.Proxy
	dir             string
	log             *logBuffer
	down            sync.Map // host -> true: that site is down, whatever the address
}

func newSetup(t *testing.T) *setup {
	s := &setup{t: t, dir: t.TempDir(), log: &logBuffer{}}
	echo := echoServer(t)
	route := func(host string) string {
		if _, down := s.down.Load(host); down {
			return ""
		}
		return echo
	}
	s.primary = egresstest.NewProxy(t, "primary-user", "primary-secret", route)
	s.backup = egresstest.NewProxy(t, "backup-user", "backup-secret", route)
	return s
}

func (s *setup) start(tweak ...func(*Options)) *Forwarder {
	s.t.Helper()
	opts := Options{Primary: s.primary.URL(), Backup: s.backup.URL(), DataDir: s.dir, Log: zerolog.New(s.log), Timings: quick, Probes: sites}
	for _, f := range tweak {
		f(&opts)
	}
	f, err := Start(opts)
	if err != nil {
		s.t.Fatal(err)
	}
	s.t.Cleanup(f.Close)
	return f
}

// echoServer answers each connection with what it gets, and finishes when its client does.
func echoServer(t *testing.T) string {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				_, _ = io.Copy(c, c)
			}()
		}
	}()
	return ln.Addr().String()
}

// connect opens a tunnel as a client does.
func connect(proxyURL, target string) (net.Conn, error) {
	u, err := newUpstream("client", proxyURL)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return u.dial(ctx, target)
}

func mustConnect(t *testing.T, f *Forwarder, target string) net.Conn {
	t.Helper()
	c, err := connect(f.URL(), target)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

func echoes(t *testing.T, c net.Conn) {
	t.Helper()
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	defer c.SetDeadline(time.Time{})
	if _, err := io.WriteString(c, "ping"); err != nil {
		t.Fatal(err)
	}
	got := make([]byte, 4)
	if _, err := io.ReadFull(c, got); err != nil || string(got) != "ping" {
		t.Fatalf("echo: %q, %v", got, err)
	}
}

// moved waits for a move and says how long it took.
func moved(t *testing.T, f *Forwarder) time.Duration {
	t.Helper()
	start := time.Now()
	select {
	case <-f.Moves():
	case <-time.After(10 * time.Second):
		t.Fatal("it did not move")
	}
	return time.Since(start)
}

// stays fails when the inbox moves within a time that is several times what a move takes.
func stays(t *testing.T, f *Forwarder, using string) {
	t.Helper()
	select {
	case <-f.Moves():
		t.Fatalf("it moved: %+v", f.Status())
	case <-time.After(5 * quick.Dead):
	}
	if got := f.Status().Using; got != using {
		t.Fatalf("using the %s, want the %s", got, using)
	}
}

func TestDeadPrimaryMovesOnce(t *testing.T) {
	for how, reason := range map[egresstest.Death]string{egresstest.Reset: "it refused the connection", egresstest.Hang: "it refused the connection", egresstest.Silent: "it did not answer"} {
		t.Run(reason, func(t *testing.T) {
			s := newSetup(t)
			f := s.start()
			if got := f.Status(); got.Using != "primary" || got.Reason != "" {
				t.Fatalf("at the start: %+v", got)
			}
			tunnel := mustConnect(t, f, "chat.test:443")
			echoes(t, tunnel)

			s.primary.Kill(how)
			took := moved(t, f)
			// Dead, and at most the idle wait and the probes before and after it.
			if limit := quick.Dead + quick.Idle + 5*quick.Probe; took < quick.Dead || took > limit {
				t.Errorf("moved after %v, want between %v and %v", took, quick.Dead, limit)
			}
			if got := f.Status(); got.Using != "backup" || got.Reason != reason {
				t.Errorf("after the move: %+v", got)
			}
			// The old tunnel ends for the client, also when its far side hangs.
			_ = tunnel.SetReadDeadline(time.Now().Add(2 * time.Second))
			if _, err := tunnel.Read(make([]byte, 1)); err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
				t.Errorf("the tunnel over the dead address is still open: %v", err)
			}
			before := s.primary.Taken()
			echoes(t, mustConnect(t, f, "chat.test:443"))
			if !slices.Contains(s.backup.Opened(), "chat.test:443") {
				t.Errorf("the backup opened %v", s.backup.Opened())
			}
			// The primary recovers: no reason to move back, or to talk to it at all.
			s.primary.Revive()
			stays(t, f, "backup")
			if got := s.primary.Taken(); how != egresstest.Silent && got != before {
				t.Errorf("%d connections to the primary after the move", got-before)
			}
		})
	}
}

func TestSiteOutageDoesNotMove(t *testing.T) {
	s := newSetup(t)
	f := s.start()
	s.down.Store(sites[0], true)
	s.down.Store(sites[1], true)
	s.down.Store("chat.test:443", true)
	stop := time.After(5 * quick.Dead)
	for { // a client that keeps trying the site that is down
		if _, err := connect(f.URL(), "chat.test:443"); err == nil {
			t.Fatal("the site is not down")
		}
		select {
		case <-stop:
			stays(t, f, "primary")
			return
		case <-f.Moves():
			t.Fatal("it moved for a site's outage")
		case <-time.After(5 * time.Millisecond):
		}
	}
}

func TestBothDeadDoesNotMove(t *testing.T) {
	s := newSetup(t)
	f := s.start()
	s.primary.Kill(egresstest.Reset)
	s.backup.Kill(egresstest.Reset)
	stays(t, f, "primary")
	if n := strings.Count(s.log.String(), "Neither proxy address works"); n != 1 {
		t.Errorf("said %d times that neither works", n)
	}
	// The one that comes back first is taken.
	s.backup.Revive()
	moved(t, f)
	if got := f.Status().Using; got != "backup" {
		t.Errorf("using the %s", got)
	}
}

// A shorter failure than Dead is no reason to move.
func TestShortFailureDoesNotMove(t *testing.T) {
	s := newSetup(t)
	f := s.start()
	s.primary.Kill(egresstest.Hang)
	time.Sleep(quick.Dead / 2)
	s.primary.Revive()
	stays(t, f, "primary")
}

func TestWrongPasswordMoves(t *testing.T) {
	s := newSetup(t)
	f := s.start()
	s.primary.SetPassword("another")
	moved(t, f)
	if got := f.Status(); got.Using != "backup" || got.Reason != "it refused the password" {
		t.Errorf("%+v", got)
	}
}

func TestMovesAgainOnlyAfterStay(t *testing.T) {
	s := newSetup(t)
	stay := 4 * quick.Dead
	f := s.start(func(o *Options) { o.Timings.Stay = stay })
	s.primary.Kill(egresstest.Reset)
	moved(t, f)
	at := time.Now()
	s.primary.Revive()
	s.backup.Kill(egresstest.Reset)
	moved(t, f)
	if got := time.Since(at); got < stay-20*time.Millisecond {
		t.Errorf("moved again after %v, want at least %v", got, stay)
	}
	if got := f.Status().Using; got != "primary" {
		t.Errorf("using the %s", got)
	}
}

func TestChoiceSurvivesRestart(t *testing.T) {
	s := newSetup(t)
	f := s.start()
	s.primary.Kill(egresstest.Reset)
	moved(t, f)
	was := f.Status()
	f.Close()
	s.primary.Revive()

	f = s.start()
	if got := f.Status(); got != was {
		t.Errorf("after a restart: %+v, before it: %+v", got, was)
	}
	stays(t, f, "backup")
	// Stay counts from the move, not from the restart.
	if f.mayMove() {
		t.Error("a restart lets it move again at once")
	}
	f.Close()

	// A new password for the same address keeps the choice.
	s.backup.SetPassword("renewed")
	f = s.start()
	if got := f.Status(); got != was {
		t.Errorf("with a new password: %+v, before it: %+v", got, was)
	}
	stays(t, f, "backup")
	f.Close()

	// The host gave other addresses: the choice says nothing of them.
	other := egresstest.NewProxy(t, "u", "p", func(string) string { return "" })
	if got := s.start(func(o *Options) { o.Backup = other.URL() }).Status(); got.Using != "primary" || got.Reason != "" {
		t.Errorf("with other addresses: %+v", got)
	}
	if err := os.WriteFile(filepath.Join(s.dir, StateFile), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := s.start().Status(); got.Using != "primary" {
		t.Errorf("with a broken file: %+v", got)
	}
}

// Two ports of one provider that knows the host by its IP: no user or password in either URL.
func TestWithoutCredentials(t *testing.T) {
	s := newSetup(t)
	echo := echoServer(t)
	route := func(string) string { return echo }
	s.primary, s.backup = egresstest.NewProxy(t, "", "", route), egresstest.NewProxy(t, "", "", route)
	if want := "http://" + s.primary.Addr(); s.primary.URL() != want {
		t.Fatalf("the URL is %s, want %s", s.primary.URL(), want)
	}
	f := s.start()
	echoes(t, mustConnect(t, f, "chat.test:443"))
	s.primary.Kill(egresstest.Reset)
	moved(t, f)
	echoes(t, mustConnect(t, f, "chat.test:443"))
	was := f.Status()
	f.Close()
	s.primary.Revive()

	// The choice is kept: the port tells the two apart.
	f = s.start()
	if got := f.Status(); got != was || got.Using != "backup" {
		t.Errorf("after a restart: %+v, before it: %+v", got, was)
	}
	echoes(t, mustConnect(t, f, "chat.test:443"))
	file, err := os.ReadFile(filepath.Join(s.dir, StateFile))
	if err != nil {
		t.Fatal(err)
	}
	for _, port := range []string{"127.0.0.1", s.primary.Addr()[len("127.0.0.1"):], s.backup.Addr()[len("127.0.0.1"):]} {
		if text := s.log.String() + string(file) + f.Status().Reason; strings.Contains(text, port) {
			t.Errorf("%q is said:\n%s", port, text)
		}
	}
}

func TestNoSecretInLogStatusOrFile(t *testing.T) {
	s := newSetup(t)
	f := s.start()
	mustConnect(t, f, "chat.test:443")
	s.primary.Kill(egresstest.Silent)
	moved(t, f)
	s.backup.Kill(egresstest.Reset)
	_, _ = connect(f.URL(), "chat.test:443")
	time.Sleep(2 * quick.Dead)
	status, err := json.Marshal(f.Status())
	if err != nil {
		t.Fatal(err)
	}
	file, err := os.ReadFile(filepath.Join(s.dir, StateFile))
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(s.dir, StateFile))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("the file: %v, %v", info.Mode(), err)
	}
	log := s.log.String()
	if !strings.Contains(log, "moved to the other one") || !strings.Contains(log, "does not work") {
		t.Fatalf("the log does not tell what happened:\n%s", log)
	}
	own, _ := url.Parse(f.URL())
	ownPass, _ := own.User.Password()
	for _, secret := range []string{"127.0.0.1", s.primary.Addr(), s.backup.Addr(), "primary-user", "primary-secret", "backup-user", "backup-secret", own.User.Username(), ownPass} {
		for where, text := range map[string]string{"log": log, "status": string(status), "file": string(file)} {
			if strings.Contains(text, secret) {
				t.Errorf("the %s holds %q:\n%s", where, secret, text)
			}
		}
	}
	for _, bad := range []string{"http://user:hunter22@", "ftp://user:hunter22@host:1", "http://user:hunter22@host:port"} {
		if _, err := newUpstream("backup", bad); err == nil || strings.Contains(err.Error(), "hunter22") || strings.Contains(err.Error(), "host:") {
			t.Errorf("%s: %v", bad, err)
		}
	}
	for _, err := range []error{&net.DNSError{Err: "no such host", Name: "proxy.example"},
		&net.OpError{Op: "read", Addr: &net.TCPAddr{IP: net.IPv4(192, 0, 2, 1), Port: 1}, Err: syscall.ECONNRESET}} {
		if got := reason(err); got != "the connection to it failed" {
			t.Errorf("%v: said as %q", err, got)
		}
	}
}

func TestOnlyItsOwnClients(t *testing.T) {
	s := newSetup(t)
	f := s.start()
	own, _ := url.Parse(f.URL())
	if host := own.Hostname(); host != "127.0.0.1" {
		t.Errorf("it listens on %s", host)
	}
	for _, user := range []*url.Userinfo{nil, url.UserPassword(own.User.Username(), "wrong"), url.UserPassword("wrong", "wrong")} {
		u := *own
		u.User = user
		if _, err := connect(u.String(), "chat.test:443"); err != statusError(http.StatusProxyAuthRequired) {
			t.Errorf("with %v: %v", user, err)
		}
	}
	if opened := s.primary.Opened(); slices.Contains(opened, "chat.test:443") {
		t.Errorf("it went out: %v", opened)
	}
}

// A side that finished sending still gets the answer.
func TestHalfClose(t *testing.T) {
	s := newSetup(t)
	c := mustConnect(t, s.start(), "chat.test:443")
	if _, err := io.WriteString(c, "all of it"); err != nil {
		t.Fatal(err)
	}
	if err := closeWrite(c); err != nil {
		t.Fatal(err)
	}
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	if got, err := io.ReadAll(c); err != nil || string(got) != "all of it" {
		t.Errorf("got %q, %v", got, err)
	}
}

// An https and a socks5 address work as well as an http one, with their password and with a wrong one.
func TestUpstreamSchemes(t *testing.T) {
	echo := echoServer(t)
	inner := egresstest.NewProxy(t, "user", "secret", func(string) string { return echo })

	tlsServer := egresstest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect || r.Header.Get("Proxy-Authorization") != basicAuth("user", "secret") {
			w.WriteHeader(http.StatusProxyAuthRequired)
			return
		}
		up, err := connect(inner.URL(), r.Host)
		if err != nil {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		c, buf, _ := w.(http.Hijacker).Hijack()
		_, _ = io.WriteString(c, "HTTP/1.1 200 OK\r\n\r\n")
		pipe(withBuffered(c, buf.Reader), up)
	}))
	socks := socksServer(t, "user", "secret", echo)

	for scheme, addr := range map[string]string{"https": tlsServer.Listener.Addr().String(), "socks5": socks} {
		dial := func(pass string) (net.Conn, error) {
			u, err := newUpstream("primary", scheme+"://user:"+pass+"@"+addr)
			if err != nil {
				t.Fatal(err)
			}
			u.tls.RootCAs = tlsServer.Roots
			u.tls.ServerName = "proxy.test"
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			return u.dial(ctx, "chat.test:443")
		}
		c, err := dial("secret")
		if err != nil {
			t.Errorf("%s: %v", scheme, err)
			continue
		}
		echoes(t, c)
		c.Close()
		if _, err = dial("wrong"); err == nil || reason(err) != "it refused the password" {
			t.Errorf("%s with a wrong password: %v", scheme, err)
		}
	}
}

// socksServer is a socks5 proxy that takes every connection to the same place.
func socksServer(t *testing.T, user, pass, to string) string {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	serve := func(c net.Conn) {
		br := bufio.NewReader(c)
		read := func(n int) []byte {
			b := make([]byte, n)
			if _, err := io.ReadFull(br, b); err != nil {
				b[0] = 0
			}
			return b
		}
		read(int(read(2)[1])) // version, methods
		_, _ = c.Write([]byte{5, 2})
		u := read(int(read(2)[1]))
		p := read(int(read(1)[0]))
		if string(u) != user || string(p) != pass {
			_, _ = c.Write([]byte{1, 1})
			c.Close()
			return
		}
		_, _ = c.Write([]byte{1, 0})
		if head := read(5); head[3] != 3 { // a name, not an address: the proxy looks it up
			c.Close()
			return
		} else {
			read(int(head[4]) + 2)
		}
		up, err := net.Dial("tcp", to)
		if err != nil {
			c.Close()
			return
		}
		_, _ = c.Write([]byte{5, 0, 0, 1, 0, 0, 0, 0, 0, 0})
		pipe(withBuffered(c, br), up)
	}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go serve(c)
		}
	}()
	return ln.Addr().String()
}

// An http:// link (a picture in a message) is no CONNECT: it goes through the address in use too, as it comes.
func TestPlainHTTP(t *testing.T) {
	sent := make(chan struct{})
	var auth, target string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodConnect {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		auth, target = r.Header.Get("Proxy-Authorization"), r.URL.String()
		_, _ = io.WriteString(w, "first")
		w.(http.Flusher).Flush()
		<-sent
		_, _ = io.WriteString(w, " second")
	}))
	defer upstream.Close()
	s := newSetup(t)
	f := s.start(func(o *Options) { o.Primary = "http://user:secret@" + strings.TrimPrefix(upstream.URL, "http://") })
	own, _ := url.Parse(f.URL())
	client := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(own)}, Timeout: 5 * time.Second}
	res, err := client.Get("http://pictures.test/a.png?x=1;2")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	first := make([]byte, 5)
	if _, err = io.ReadFull(res.Body, first); err != nil || string(first) != "first" { // while the rest is not sent
		t.Errorf("%q, %v", first, err)
	}
	close(sent)
	if rest, err := io.ReadAll(res.Body); err != nil || string(rest) != " second" {
		t.Errorf("%q, %v", rest, err)
	}
	if auth != basicAuth("user", "secret") || target != "http://pictures.test/a.png?x=1;2" {
		t.Errorf("the address got %q for %s", auth, target)
	}
}

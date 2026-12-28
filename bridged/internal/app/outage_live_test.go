package app_test

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/hachi-hq/hachi-inbox/bridged/internal/egress"
)

// TestOutageOverRealAddresses is TestNoMessageLostOrRepeatedInAnOutage over two real proxy addresses and the internet,
// with the timings an inbox has. By hand, on a host that the addresses let in: scripts/ops/proxy-cutoff.sh. The address
// is cut between this process and it (cutter), so nothing else on the host or in the pool notices.
func TestOutageOverRealAddresses(t *testing.T) {
	primary, backup, live := os.Getenv("HACHI_LIVE_PRIMARY"), os.Getenv("HACHI_LIVE_BACKUP"), os.Getenv("HACHI_LIVE_URL")
	if primary == "" || backup == "" || live == "" {
		t.Skip("needs two real proxy addresses: scripts/ops/proxy-cutoff.sh")
	}
	for _, how := range []cut{refused, busy} {
		t.Run(string(how), func(t *testing.T) {
			push := &pushServer{more: make(chan struct{})}
			// The internet reaches it as HACHI_LIVE_URL, through the tunnel that the script opened to this port.
			ln, err := net.Listen("tcp", os.Getenv("HACHI_LIVE_LISTEN"))
			if err != nil {
				t.Fatal(err)
			}
			srv := &http.Server{Handler: push, ReadHeaderTimeout: 10 * time.Second}
			go func() { _ = srv.Serve(ln) }()
			t.Cleanup(func() { _ = srv.Close() })
			c := newCutter(t, primary)
			b := startBehind(t, egress.Options{Primary: c.url, Backup: backup})
			outage{push: push, every: 200 * time.Millisecond, patience: 3 * time.Minute,
				client: func(ctx context.Context, take func(n int) error) error { return pushClient(ctx, live, nil, take) },
				kill:   func() { c.cut(how) },
				revive: func() { c.cut("") },
			}.run(t, b)
		})
	}
}

// cut is how a cutter's address dies.
type cut string

const (
	refused cut = "connections refused, open ones reset"
	// busy is what our addresses did on 23 December.
	busy cut = "a 503 after 20 seconds, open connections carry nothing"
)

// cutter is a door in front of a proxy address (without a password): it passes everything on until it is cut.
type cutter struct {
	t       *testing.T
	url, to string

	mu    sync.Mutex
	addr  string
	ln    net.Listener
	how   cut
	conns map[net.Conn]bool
}

func newCutter(t *testing.T, address string) *cutter {
	t.Helper()
	u, err := url.Parse(address)
	if err != nil || u.Scheme != "http" || u.Port() == "" || u.User != nil {
		t.Fatal("the first address must be http://host:port, without a password")
	}
	c := &cutter{t: t, to: u.Host, addr: "127.0.0.1:0", conns: map[net.Conn]bool{}}
	c.listen()
	c.url = "http://" + c.addr
	t.Cleanup(func() { c.cut(refused) })
	return c
}

func (c *cutter) listen() {
	ln, err := net.Listen("tcp", c.addr)
	if err != nil {
		c.t.Error(err)
		return
	}
	c.ln, c.addr = ln, ln.Addr().String()
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go c.serve(conn)
		}
	}()
}

// cut kills the address, or with "" brings it back.
func (c *cutter) cut(how cut) {
	c.mu.Lock()
	defer c.mu.Unlock()
	was := c.how
	c.how = how
	switch {
	case how == refused:
		_ = c.ln.Close()
		for conn := range c.conns {
			_ = conn.(*net.TCPConn).SetLinger(0)
			_ = conn.Close()
		}
		c.conns = map[net.Conn]bool{}
	case how == "" && was == refused:
		c.listen()
	}
}

func (c *cutter) is() cut {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.how
}

func (c *cutter) serve(conn net.Conn) {
	if c.is() == busy {
		defer conn.Close()
		if _, err := http.ReadRequest(bufio.NewReader(conn)); err == nil {
			time.Sleep(20 * time.Second)
			_, _ = io.WriteString(conn, "HTTP/1.1 503 Service Unavailable\r\nContent-Length: 0\r\n\r\n")
		}
		return
	}
	up, err := net.DialTimeout("tcp", c.to, 10*time.Second)
	if err != nil {
		_ = conn.Close()
		return
	}
	c.mu.Lock()
	if c.how != "" {
		c.mu.Unlock()
		_, _ = conn.Close(), up.Close()
		return
	}
	c.conns[conn], c.conns[up] = true, true
	c.mu.Unlock()
	go c.copy(conn, up)
	c.copy(up, conn)
}

// copy carries bytes until an end closes. Cut busy, it carries nothing more and tells nobody.
func (c *cutter) copy(dst, src net.Conn) {
	buf := make([]byte, 32<<10)
	for {
		n, err := src.Read(buf)
		if c.is() == busy {
			return
		}
		if n > 0 {
			_, _ = dst.Write(buf[:n])
		}
		if err != nil {
			_, _ = dst.Close(), src.Close()
			return
		}
	}
}

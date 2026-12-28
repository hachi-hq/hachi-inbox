package egress

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"syscall"
	"time"

	"golang.org/x/net/proxy"
)

// upstream is one of the host's two proxy addresses.
type upstream struct {
	name string // "primary" or "backup": all that the log and the status say of it
	url  *url.URL
	addr string // host:port
	id   string // hash of url
	tls  *tls.Config
	// plain carries the rare request that is not a CONNECT (an http:// link).
	plain *http.Transport
}

// newUpstream reads a proxy URL. An error never repeats it: it holds a password.
func newUpstream(name, raw string) (*upstream, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" {
		return nil, fmt.Errorf("the %s proxy address is not a proxy URL", name)
	}
	port, ok := map[string]string{"http": "80", "https": "443", "socks5": "1080"}[u.Scheme]
	if !ok {
		return nil, fmt.Errorf("the %s proxy address: unsupported proxy scheme %q", name, u.Scheme)
	}
	if p := u.Port(); p != "" {
		port = p
	}
	return &upstream{name: name, url: u, addr: net.JoinHostPort(u.Hostname(), port), id: hash(u),
		tls:   &tls.Config{ServerName: u.Hostname(), NextProtos: []string{"http/1.1"}},
		plain: &http.Transport{Proxy: http.ProxyURL(u), DisableKeepAlives: true, DisableCompression: true}}, nil
}

// statusError is a proxy's answer to a CONNECT other than 200.
type statusError int

func (e statusError) Error() string { return fmt.Sprintf("the proxy answered %d", int(e)) }

// dial opens a connection to target (host:port) through the proxy.
func (u *upstream) dial(ctx context.Context, target string) (net.Conn, error) {
	raw, err := (&net.Dialer{}).DialContext(ctx, "tcp", u.addr)
	if err != nil {
		return nil, err
	}
	// What follows reads and writes without the context: its end makes them fail.
	stop := context.AfterFunc(ctx, func() { _ = raw.SetDeadline(time.Unix(1, 0)) })
	conn, err := u.handshake(ctx, raw, target)
	if !stop() {
		err = context.Cause(ctx)
	}
	if err != nil {
		_ = raw.Close()
		return nil, err
	}
	return conn, nil
}

func (u *upstream) handshake(ctx context.Context, raw net.Conn, target string) (net.Conn, error) {
	if u.url.Scheme == "socks5" {
		var auth *proxy.Auth
		if u.url.User != nil {
			pass, _ := u.url.User.Password()
			auth = &proxy.Auth{User: u.url.User.Username(), Password: pass}
		}
		// It dials the proxy itself: it is given the connection made above, which then is the tunnel.
		d, err := proxy.SOCKS5("tcp", u.addr, auth, given{raw})
		if err != nil {
			return nil, err
		}
		_, err = d.(proxy.ContextDialer).DialContext(ctx, "tcp", target)
		return raw, err
	}
	conn := raw
	if u.url.Scheme == "https" {
		t := tls.Client(raw, u.tls)
		if err := t.HandshakeContext(ctx); err != nil {
			return nil, err
		}
		conn = t
	}
	req := &http.Request{Method: http.MethodConnect, URL: &url.URL{Opaque: target}, Host: target, Header: http.Header{}}
	if u.url.User != nil {
		pass, _ := u.url.User.Password()
		req.Header.Set("Proxy-Authorization", basicAuth(u.url.User.Username(), pass))
	}
	if err := req.Write(conn); err != nil {
		return nil, err
	}
	br := bufio.NewReader(conn)
	res, err := http.ReadResponse(br, req)
	if err != nil {
		return nil, err
	}
	if res.StatusCode != http.StatusOK {
		return nil, statusError(res.StatusCode)
	}
	return withBuffered(conn, br), nil
}

// given is a dialer that has its connection already.
type given struct{ net.Conn }

func (g given) Dial(string, string) (net.Conn, error)                         { return g.Conn, nil }
func (g given) DialContext(context.Context, string, string) (net.Conn, error) { return g.Conn, nil }

func basicAuth(user, pass string) string {
	return "Basic " + base64.StdEncoding.EncodeToString([]byte(user+":"+pass))
}

// buffered is a connection whose first bytes were read with its headers.
type buffered struct {
	net.Conn
	r *bufio.Reader
}

func (b buffered) Read(p []byte) (int, error) { return b.r.Read(p) }
func (b buffered) CloseWrite() error          { return closeWrite(b.Conn) }

func withBuffered(conn net.Conn, r *bufio.Reader) net.Conn {
	if r.Buffered() == 0 {
		return conn
	}
	return buffered{conn, r}
}

// reason says why a proxy failed, in words that hold no address (a net error names it).
func reason(err error) string {
	var status statusError
	var nerr net.Error
	switch {
	case errors.As(err, &status) && status == http.StatusProxyAuthRequired, strings.Contains(err.Error(), "authentication"):
		return "it refused the password"
	case errors.As(err, &status):
		return fmt.Sprintf("it answered %d", int(status))
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, os.ErrDeadlineExceeded), errors.As(err, &nerr) && nerr.Timeout():
		return "it did not answer"
	case errors.Is(err, syscall.ECONNREFUSED):
		return "it refused the connection"
	}
	return "the connection to it failed"
}

// Package egresstest has what the tests of a move to the backup proxy address need: proxies a test can kill, and a
// TLS server that answers for any host behind them.
package egresstest

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"sync"
	"testing"
	"time"
)

// Death is how a proxy dies.
type Death int

const (
	alive Death = iota
	// Reset: new connections are refused, the open tunnels are reset.
	Reset
	// Hang: new connections are refused, the open tunnels stay open and carry nothing any more.
	Hang
	// Silent: new connections are taken and never answered, the open tunnels carry nothing any more.
	Silent
)

// Proxy is an HTTP CONNECT proxy on loopback.
type Proxy struct {
	t          testing.TB
	addr       string
	user, pass string
	route      func(host string) string

	mu     sync.Mutex
	ln     net.Listener
	death  Death
	conns  map[net.Conn]bool
	opened []string
	taken  int
}

// NewProxy starts a proxy that wants user and pass (no user: no credentials at all). route says where a CONNECT's
// host:port really goes ("": that site is down, a 502).
func NewProxy(t testing.TB, user, pass string, route func(host string) string) *Proxy {
	t.Helper()
	p := &Proxy{t: t, addr: "127.0.0.1:0", user: user, pass: pass, route: route, conns: map[net.Conn]bool{}}
	p.listen()
	t.Cleanup(func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		p.ln.Close()
		for c := range p.conns {
			c.Close()
		}
	})
	return p
}

// URL is the proxy's address with its first password.
func (p *Proxy) URL() string {
	u := url.URL{Scheme: "http", Host: p.addr}
	if p.user != "" {
		u.User = url.UserPassword(p.user, p.pass)
	}
	return u.String()
}

// Addr is its host:port.
func (p *Proxy) Addr() string { return p.addr }

// SetPassword changes what it accepts: the password in URL is wrong from now on.
func (p *Proxy) SetPassword(pass string) {
	p.mu.Lock()
	p.pass = pass
	p.mu.Unlock()
}

// Opened are the hosts it opened a tunnel to so far, in order; Taken counts every connection made to it.
func (p *Proxy) Opened() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.opened)
}

func (p *Proxy) Taken() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.taken
}

// Kill makes it die.
func (p *Proxy) Kill(how Death) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.death = how
	if how != Silent {
		p.ln.Close()
	}
	if how == Reset {
		for c := range p.conns {
			reset(c)
		}
	}
}

// Revive brings it back on the same address.
func (p *Proxy) Revive() {
	p.t.Helper()
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.death != Silent {
		p.listen()
	}
	p.death = alive
}

func (p *Proxy) listen() {
	ln, err := net.Listen("tcp", p.addr)
	if err != nil {
		p.t.Fatal(err)
	}
	p.ln, p.addr = ln, ln.Addr().String()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go p.serve(c)
		}
	}()
}

func reset(c net.Conn) {
	_ = c.(*net.TCPConn).SetLinger(0)
	c.Close()
}

// keep remembers a connection until the test ends or it is done; false when the proxy died.
func (p *Proxy) keep(c net.Conn) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.conns[c] = true
	return p.death == alive
}

func (p *Proxy) done(c net.Conn) {
	c.Close()
	p.mu.Lock()
	delete(p.conns, c)
	p.mu.Unlock()
}

func (p *Proxy) dead() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.death != alive
}

func (p *Proxy) serve(c net.Conn) {
	p.mu.Lock()
	p.taken++
	want := ""
	if p.user != "" {
		want = "Basic " + base64.StdEncoding.EncodeToString([]byte(p.user+":"+p.pass))
	}
	p.mu.Unlock()
	if !p.keep(c) {
		return // Silent
	}
	br := bufio.NewReader(c)
	req, err := http.ReadRequest(br)
	if err != nil || req.Method != http.MethodConnect {
		p.done(c)
		return
	}
	answer := func(status string) { _, _ = io.WriteString(c, "HTTP/1.1 "+status+"\r\n\r\n") }
	if req.Header.Get("Proxy-Authorization") != want {
		answer("407 Proxy Authentication Required")
		p.done(c)
		return
	}
	var up net.Conn
	if addr := p.route(req.Host); addr != "" {
		up, err = net.Dial("tcp", addr)
	}
	if up == nil || err != nil {
		answer("502 Bad Gateway")
		p.done(c)
		return
	}
	if !p.keep(up) {
		return
	}
	p.mu.Lock()
	p.opened = append(p.opened, req.Host)
	p.mu.Unlock()
	answer("200 OK")
	go p.copy(c, up)
	p.copy(up, br)
}

// copy carries bytes until an end finishes, or the proxy dies: then nothing more, and nobody is told.
func (p *Proxy) copy(dst net.Conn, src io.Reader) {
	buf := make([]byte, 32<<10)
	for {
		n, err := src.Read(buf)
		if p.dead() {
			return
		}
		if n > 0 {
			_, _ = dst.Write(buf[:n])
		}
		if err == io.EOF {
			_ = dst.(*net.TCPConn).CloseWrite()
			return
		}
		if err != nil {
			p.done(dst)
			return
		}
	}
}

// Server is a TLS server on loopback with a certificate for whatever host it is asked for, signed by the CA in Roots.
type Server struct {
	*httptest.Server
	Roots *x509.CertPool
}

// NewServer starts one.
func NewServer(t testing.TB, h http.Handler) *Server {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	sign := func(serial int64, tmpl, parent *x509.Certificate) []byte {
		tmpl.SerialNumber = big.NewInt(serial)
		tmpl.NotBefore, tmpl.NotAfter = time.Now().Add(-time.Hour), time.Now().Add(24*time.Hour)
		der, err := x509.CreateCertificate(rand.Reader, tmpl, parent, &key.PublicKey, key)
		if err != nil {
			t.Error(err)
		}
		return der
	}
	ca := &x509.Certificate{Subject: pkix.Name{CommonName: "egresstest"}, IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	caCert, err := x509.ParseCertificate(sign(1, ca, ca))
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{Server: httptest.NewUnstartedServer(h), Roots: x509.NewCertPool()}
	s.Roots.AddCert(caCert)
	s.Config.ErrorLog = log.New(io.Discard, "", 0) // tunnels cut in the middle
	s.TLS = &tls.Config{GetCertificate: func(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
		leaf := &x509.Certificate{DNSNames: []string{hello.ServerName}, KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
		return &tls.Certificate{Certificate: [][]byte{sign(time.Now().UnixNano(), leaf, caCert)}, PrivateKey: key}, nil
	}}
	s.StartTLS()
	t.Cleanup(func() {
		// Close waits for every request, and a hung tunnel's never ends.
		s.CloseClientConnections()
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = s.Config.Shutdown(ctx)
	})
	return s
}

// Everywhere routes every host to the server.
func (s *Server) Everywhere(string) string { return s.Listener.Addr().String() }

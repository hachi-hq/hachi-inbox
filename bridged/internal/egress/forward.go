package egress

import (
	"context"
	"crypto/subtle"
	"io"
	stdlog "log"
	"net"
	"net/http"
	"net/http/httputil"
	"time"
)

// dialTimeout is how long a client's connection may take to open (the clients have shorter limits of their own).
const dialTimeout = 30 * time.Second

// halfOpen is how long a tunnel stays once one side finished: a client that is gone finishes too, and a silent far
// side would keep the tunnel for ever.
const halfOpen = 5 * time.Minute

// ServeHTTP is the proxy the networks' clients talk to.
func (f *Forwarder) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if subtle.ConstantTimeCompare([]byte(r.Header.Get("Proxy-Authorization")), []byte(basicAuth(f.user, f.pass))) != 1 {
		w.Header().Set("Proxy-Authenticate", `Basic realm="hachi"`)
		w.WriteHeader(http.StatusProxyAuthRequired)
		return
	}
	u, epoch := f.current()
	if r.Method != http.MethodConnect {
		f.plain(w, r, u, epoch)
		return
	}
	ctx, cancel := context.WithTimeout(epoch, dialTimeout)
	defer cancel()
	defer context.AfterFunc(r.Context(), cancel)()
	remote, err := u.dial(ctx, r.Host)
	if err != nil {
		f.failed(ctx)
		w.WriteHeader(http.StatusBadGateway)
		return
	}
	defer remote.Close()
	f.worked.Store(time.Now().UnixNano())
	local, buf, err := w.(http.Hijacker).Hijack()
	if err != nil {
		return
	}
	defer local.Close()
	// A move ends the epoch: the tunnel closes, even one whose far side hangs.
	defer context.AfterFunc(epoch, func() { local.Close(); remote.Close() })()
	if _, err = io.WriteString(local, "HTTP/1.1 200 Connection established\r\n\r\n"); err == nil {
		pipe(withBuffered(local, buf.Reader), remote)
	}
}

// failed: a client's connection could not be opened. It may be the site's fault: only the probes tell.
func (f *Forwarder) failed(dial context.Context) {
	if context.Cause(dial) == context.Canceled {
		return // the client gave up, or the address changed meanwhile
	}
	select {
	case f.kick <- struct{}{}:
	default:
	}
}

// pipe copies both ways until both sides finished. A side that finishes is told to the other (half-close); one that
// breaks breaks both.
func pipe(a, b net.Conn) {
	closeBoth := func() { a.Close(); b.Close() }
	done := make(chan struct{}, 2)
	copyTo := func(dst, src net.Conn) {
		if _, err := io.Copy(dst, src); err != nil || closeWrite(dst) != nil {
			closeBoth()
		}
		done <- struct{}{}
	}
	go copyTo(a, b)
	go copyTo(b, a)
	<-done
	defer time.AfterFunc(halfOpen, closeBoth).Stop()
	<-done
}

func closeWrite(c net.Conn) error {
	if h, ok := c.(interface{ CloseWrite() error }); ok {
		return h.CloseWrite()
	}
	return c.Close()
}

// plain passes on a request for an http:// link, its body as it comes.
func (f *Forwarder) plain(w http.ResponseWriter, r *http.Request, u *upstream, epoch context.Context) {
	if !r.URL.IsAbs() {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	defer context.AfterFunc(epoch, cancel)()
	(&httputil.ReverseProxy{
		Transport:     u.plain,
		Rewrite:       func(p *httputil.ProxyRequest) { p.Out.URL.RawQuery = p.In.URL.RawQuery },
		FlushInterval: -1,
		ErrorLog:      stdlog.New(io.Discard, "", 0), // its errors name the proxy
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, _ error) {
			f.failed(ctx)
			w.WriteHeader(http.StatusBadGateway)
		},
	}).ServeHTTP(w, r.WithContext(ctx))
}

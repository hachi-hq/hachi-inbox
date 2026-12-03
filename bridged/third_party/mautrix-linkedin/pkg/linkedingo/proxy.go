package linkedingo

// Hachi patch (bridged/third_party/README.md): one explicit proxy for every LinkedIn connection the bridge makes
// (the API, the realtime event stream, media, the password sign-in), set by the host program, so LinkedIn sees the
// inbox's own address and not the server's. Not the process's HTTPS_PROXY: that would move other networks too.

import (
	"errors"
	"net/http"
	"net/url"
	"sync/atomic"
)

var proxyURL atomic.Pointer[url.URL]

// SetProxy routes LinkedIn's connections through an http, https or socks5 proxy URL. "" connects directly. It
// applies to clients made before as well as after, from their next new connection.
func SetProxy(addr string) error {
	if addr == "" {
		proxyURL.Store(nil)
		return nil
	}
	u, err := url.Parse(addr)
	if err != nil || u.Host == "" {
		// The parse error repeats the URL, which may contain credentials.
		return errors.New("invalid LinkedIn proxy URL")
	}
	switch u.Scheme {
	case "http", "https", "socks5", "socks5h":
	default:
		return errors.New("unsupported LinkedIn proxy scheme")
	}
	proxyURL.Store(u)
	return nil
}

// proxyFunc is LinkedIn's http.Transport.Proxy: SetProxy's proxy, else the environment's (upstream's behavior).
func proxyFunc(req *http.Request) (*url.URL, error) {
	if u := proxyURL.Load(); u != nil {
		return u, nil
	}
	return http.ProxyFromEnvironment(req)
}

// errProxyTransport fails every request: a client whose transport cannot take the proxy must not go out straight.
type errProxyTransport struct{}

func (errProxyTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errors.New("LinkedIn proxy is set but this connection cannot use it")
}

// UseProxy makes client's connections go through SetProxy's proxy when one is set. client's transport must be an
// *http.Transport (it is cloned); any other transport is replaced by one that fails every request.
func UseProxy(client *http.Client) {
	if client == nil || proxyURL.Load() == nil {
		return
	}
	var t *http.Transport
	switch tr := client.Transport.(type) {
	case nil:
		t = http.DefaultTransport.(*http.Transport).Clone()
	case *http.Transport:
		t = tr.Clone()
	default:
		client.Transport = errProxyTransport{}
		return
	}
	t.Proxy = proxyFunc
	client.Transport = t
}

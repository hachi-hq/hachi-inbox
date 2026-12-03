package messenger_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/rs/zerolog"
	"go.mau.fi/mautrix-meta/pkg/messagix/dgw"
)

// Messenger's live socket dials with the dialer it is given at dial time (third_party patch GetDialOpts): one made
// before the proxy was set still goes through the proxy (task #160: it used to dial straight from the server).
func TestSocketDialsThroughTheProxySetAfterIt(t *testing.T) {
	hosts := make(chan string, 4)
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case hosts <- r.Host:
		default:
		}
		w.WriteHeader(http.StatusForbidden)
	}))
	defer proxy.Close()
	var dialer websocket.DialOptions // as the socket is made: no proxy yet
	s := dgw.NewSocket(dgw.SocketOptions{
		GetCookies:  func() string { return "" },
		WSURL:       "wss://gateway.facebook.example/ws/lightspeed",
		Origin:      "https://www.facebook.com",
		DialOpts:    dialer,
		GetDialOpts: func() websocket.DialOptions { return dialer },
		Log:         zerolog.Nop(),
		Facebook:    true,
	})
	pu, _ := url.Parse(proxy.URL)
	dialer = websocket.DialOptions{HTTPClient: &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(pu)}}} // the proxy, set later
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = s.Connect(ctx)
	select {
	case h := <-hosts:
		if h != "gateway.facebook.example:443" {
			t.Fatalf("through the proxy: %s", h)
		}
	default:
		t.Fatal("the socket did not dial through the proxy set after it was made")
	}
}

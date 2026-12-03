package twittermeow

// Hachi test (bridged/third_party/README.md): every connection a Client makes (X's API and media through c.HTTP,
// the XChat websocket through its own dialer) goes through SetProxy's proxy, none goes straight before SetProxy
// after RequireProxy. The websocket is checked on its real dial (runConnection): Messenger's once bypassed the proxy.

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/rs/zerolog"

	"go.mau.fi/mautrix-twitter/pkg/twittermeow/cookies"
	"go.mau.fi/mautrix-twitter/pkg/twittermeow/data/endpoints"
)

func TestHachiEveryConnectionGoesThroughTheProxy(t *testing.T) {
	hosts := make(chan string, 64)
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case hosts <- r.Host:
		default:
		}
		w.WriteHeader(http.StatusForbidden)
	}))
	defer proxy.Close()
	want := func(host string) {
		t.Helper()
		deadline := time.After(10 * time.Second)
		for {
			select {
			case h := <-hosts:
				if h == host {
					return
				}
			case <-deadline:
				t.Fatalf("nothing for %s reached the proxy", host)
			}
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	c := NewClient(cookies.NewCookies(map[string]string{"ct0": "csrf123", "auth_token": "tok456"}), nil, zerolog.Nop())

	// After RequireProxy and before SetProxy, nothing goes out.
	c.RequireProxy()
	// (The page load retries its failure until its context ends.)
	early, earlyCancel := context.WithTimeout(ctx, 2*time.Second)
	_, err := c.LoadMessagesPage(early)
	earlyCancel()
	if err == nil {
		t.Fatal("went out before SetProxy")
	}
	if _, err := c.xchat.runConnection(ctx, "token", zerolog.Nop(), nil); !errors.Is(err, ErrProxyNotSet) {
		t.Fatalf("websocket before SetProxy: %v", err)
	}
	select {
	case h := <-hosts:
		t.Fatalf("reached the proxy before SetProxy: %s", h)
	default:
	}

	if err := c.SetProxy(proxy.URL); err != nil {
		t.Fatal(err)
	}
	// X's API (and media: the same c.HTTP). The page load retries until its context ends.
	page, pageCancel := context.WithCancel(ctx)
	go func() { _, _ = c.LoadMessagesPage(page) }()
	want("x.com:443")
	pageCancel()
	// The XChat websocket.
	if _, err := c.xchat.runConnection(ctx, "token", zerolog.Nop(), nil); err == nil {
		t.Fatal("the proxy's refusal was not seen")
	}
	ws, _ := url.Parse(endpoints.XCHAT_WEBSOCKET_URL)
	want(ws.Hostname() + ":443")
}

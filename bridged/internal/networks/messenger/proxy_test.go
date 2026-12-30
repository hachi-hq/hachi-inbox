package messenger_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/rs/zerolog"

	"github.com/hachi-hq/hachi-inbox/bridged/internal/app"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/bridges"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/networks/messenger"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/testlog"
)

// With HACHI_META_PROXY set, a Messenger sign-in's requests to Facebook go to that proxy (it answers 403 here, so
// nothing reaches Facebook): the inbox never talks to Meta from the server's own address.
//
// It takes ~45 s: closing the app waits for the sign-in to give up on its retries (messagix, 5 with backoff).
func TestMessengerSignInGoesThroughTheProxy(t *testing.T) {
	hosts := make(chan string, 16)
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case hosts <- r.Host:
		default:
		}
		w.WriteHeader(http.StatusForbidden)
	}))
	defer proxy.Close()
	t.Setenv(bridges.MetaProxyEnv, proxy.URL)

	a, err := app.New(app.Options{DataDir: t.TempDir(), Listen: "127.0.0.1:0", Token: token, Networks: []bridges.Network{messenger.Network()},
		Log: testlog.New(t, zerolog.ErrorLevel)})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if err = a.StartBridges(context.Background()); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(a.Handler())
	defer srv.Close()
	// The sign-in retries for a while after the proxy refuses; the first request is all this test needs.
	go func() {
		req, _ := http.NewRequest("POST", srv.URL+"/v1/bridges/local-messenger/login-sessions", strings.NewReader("{}"))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		if res, err := http.DefaultClient.Do(req); err == nil {
			res.Body.Close()
		}
	}()
	select {
	case h := <-hosts:
		if !strings.HasSuffix(strings.TrimSuffix(h, ":443"), "facebook.com") {
			t.Fatalf("through the proxy: %s", h)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the sign-in sent nothing to the proxy")
	}
}

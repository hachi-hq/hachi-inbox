package twitter_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rs/zerolog"

	"github.com/hachi-hq/hachi-inbox/bridged/internal/app"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/bridges"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/networks/twitter"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/testlog"
)

// recordingProxy is an HTTP proxy that sends every host it is asked for (a CONNECT's host:port, or a plain request's
// host) to the channel and refuses it (403), so nothing goes further.
func recordingProxy(t *testing.T) (*httptest.Server, chan string) {
	hosts := make(chan string, 64)
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case hosts <- r.Host:
		default:
		}
		w.WriteHeader(http.StatusForbidden)
	}))
	t.Cleanup(proxy.Close)
	return proxy, hosts
}

// waitHost waits until want reached the proxy (a retry of an earlier request may come before it).
func waitHost(t *testing.T, hosts chan string, want string) {
	t.Helper()
	deadline := time.After(20 * time.Second)
	for {
		select {
		case h := <-hosts:
			if h == want {
				return
			}
		case <-deadline:
			t.Fatalf("nothing for %s reached the proxy", want)
		}
	}
}

func noProcessProxy(t *testing.T) {
	t.Helper()
	for _, k := range []string{"HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy", "ALL_PROXY", "all_proxy"} {
		if os.Getenv(k) != "" {
			t.Fatalf("%s was set for the whole process", k)
		}
	}
}

// The connector takes HACHI_META_PROXY as its proxy (every twittermeow client then goes through it: X's API, the
// XChat websocket, media, Juicebox), none when it is not set, and stops on one that is not a proxy URL rather than
// reach X from the server's address.
func TestXConnectorTakesTheProxy(t *testing.T) {
	// Go reads the process's proxy variables once per run (http.ProxyFromEnvironment): a run that has one cannot test
	// "straight when unset". The checks are for the code, not the machine running them.
	if runEnvProxy() {
		t.Skip("the test run itself has a proxy in its environment")
	}
	n := twitter.Network()
	t.Setenv(bridges.MetaProxyEnv, "socks5://u:p@proxy.example:1080")
	c, err := n.NewConnector()
	if err != nil {
		t.Fatal(err)
	}
	if cfg := c.(*twitter.Connector).Config; cfg.Proxy != "socks5://u:p@proxy.example:1080" || cfg.GetProxyURL != "" {
		t.Fatal("proxy not applied")
	}
	noProcessProxy(t)
	t.Setenv(bridges.MetaProxyEnv, "not a proxy")
	if _, err = n.NewConnector(); err == nil {
		t.Fatal("a bad proxy was accepted")
	}
	t.Setenv(bridges.MetaProxyEnv, "")
	if c, err = n.NewConnector(); err != nil {
		t.Fatal(err)
	} else if cfg := c.(*twitter.Connector).Config; cfg.Proxy != "" || cfg.GetProxyURL != "" {
		t.Fatal("a proxy without HACHI_META_PROXY")
	}
}

// With HACHI_META_PROXY set, an X cookies sign-in's requests to x.com go to that proxy (it answers 403 here, so
// nothing reaches X).
func TestXSignInGoesThroughTheProxy(t *testing.T) {
	// Go reads the process's proxy variables once per run (http.ProxyFromEnvironment): a run that has one cannot test
	// "straight when unset". The checks are for the code, not the machine running them.
	if runEnvProxy() {
		t.Skip("the test run itself has a proxy in its environment")
	}
	proxy, hosts := recordingProxy(t)
	t.Setenv(bridges.MetaProxyEnv, proxy.URL)
	a, err := app.New(app.Options{DataDir: t.TempDir(), Listen: "127.0.0.1:0", Token: token, Networks: []bridges.Network{twitter.Network()},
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
	base := srv.URL + "/v1/bridges/local-twitter/login-sessions"
	var sess struct{ LoginSessionID string }
	if st := call(t, "POST", base, `{"flowID":"cookies"}`, &sess); st != http.StatusOK {
		t.Fatalf("create: %d", st)
	}
	go func() {
		req, _ := http.NewRequest("POST", base+"/"+sess.LoginSessionID+"/steps/fi.mau.twitter.login.enter_cookies",
			strings.NewReader(`{"type":"cookies","fields":{"ct0":"csrf123","auth_token":"tok456"}}`))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		if res, err := http.DefaultClient.Do(req); err == nil {
			res.Body.Close()
		}
	}()
	waitHost(t, hosts, "x.com:443")
	noProcessProxy(t)
	// The sign-in would otherwise keep the request open while it retries.
	call(t, "DELETE", base+"/"+sess.LoginSessionID, "", nil)
}

// DirectHTTP (a sign-in run from the iPhone app: its requests to hosts other than X's own, X's scripts and the
// Juicebox realms) goes through HACHI_META_PROXY when it is set and straight when it is not.
func TestXDirectHTTPGoesThroughTheProxy(t *testing.T) {
	// Go reads the process's proxy variables once per run (http.ProxyFromEnvironment): a run that has one cannot test
	// "straight when unset". The checks are for the code, not the machine running them.
	if runEnvProxy() {
		t.Skip("the test run itself has a proxy in its environment")
	}
	proxy, hosts := recordingProxy(t)
	var direct atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		direct.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer target.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	get := func(rt http.RoundTripper, u string) (*http.Response, error) {
		req, _ := http.NewRequestWithContext(ctx, "GET", u, nil)
		return rt.RoundTrip(req)
	}

	t.Setenv(bridges.MetaProxyEnv, proxy.URL)
	rt := twitter.Network().DirectHTTP()
	if res, err := get(rt, "https://abs.twimg.com/responsive-web/client-web/main.js"); err == nil {
		res.Body.Close()
		t.Fatal("the proxy's refusal was not seen")
	}
	waitHost(t, hosts, "abs.twimg.com:443")
	if res, err := get(rt, target.URL+"/x"); err != nil {
		t.Fatal(err)
	} else if res.Body.Close(); res.StatusCode != http.StatusForbidden || direct.Load() != 0 {
		t.Fatalf("with the proxy: HTTP %d, %d at the server", res.StatusCode, direct.Load())
	}
	waitHost(t, hosts, strings.TrimPrefix(target.URL, "http://"))

	t.Setenv(bridges.MetaProxyEnv, "")
	if res, err := get(twitter.Network().DirectHTTP(), target.URL+"/x"); err != nil {
		t.Fatal(err)
	} else if res.Body.Close(); res.StatusCode != http.StatusNoContent || direct.Load() != 1 {
		t.Fatalf("straight: HTTP %d, %d at the server", res.StatusCode, direct.Load())
	}
	select {
	case h := <-hosts:
		t.Fatalf("went through the proxy without one set: %s", h)
	default:
	}

	t.Setenv(bridges.MetaProxyEnv, "ftp://proxy.example")
	if res, err := get(twitter.Network().DirectHTTP(), target.URL+"/x"); err == nil {
		res.Body.Close()
		t.Fatal("a bad proxy went out straight")
	} else if direct.Load() != 1 {
		t.Fatal("a bad proxy went out straight")
	}
}

// runEnvProxy says whether the test process was started with a proxy in its environment.
func runEnvProxy() bool {
	for _, k := range []string{"HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy", "ALL_PROXY", "all_proxy"} {
		if v, ok := os.LookupEnv(k); ok && v != "" {
			return true
		}
	}
	return false
}

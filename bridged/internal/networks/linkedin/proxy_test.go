package linkedin_test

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
	"go.mau.fi/mautrix-linkedin/pkg/linkedingo"

	"github.com/hachi-hq/hachi-inbox/bridged/internal/app"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/bridges"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/networks/linkedin"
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

// With HACHI_META_PROXY set, a LinkedIn password sign-in's requests to linkedin.com go to that proxy (it answers 403
// here, so nothing reaches LinkedIn), and the process's own proxy settings stay as they were (WhatsApp and Telegram
// do not move).
func TestLinkedInSignInGoesThroughTheProxy(t *testing.T) {
	// Go reads the process's proxy variables once per run (http.ProxyFromEnvironment): a run that has one cannot test
	// "straight when unset". The checks are for the code, not the machine running them.
	if runEnvProxy() {
		t.Skip("the test run itself has a proxy in its environment")
	}
	proxy, hosts := recordingProxy(t)
	t.Setenv(bridges.MetaProxyEnv, proxy.URL)
	t.Cleanup(func() { _ = linkedingo.SetProxy("") })

	a, err := app.New(app.Options{DataDir: t.TempDir(), Listen: "127.0.0.1:0", Token: token, Networks: []bridges.Network{linkedin.Network()},
		Log: testlog.New(t, zerolog.ErrorLevel)})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if err = a.StartBridges(context.Background()); err != nil {
		t.Fatal(err)
	}
	noProcessProxy(t)
	srv := httptest.NewServer(a.Handler())
	defer srv.Close()
	var sess struct {
		LoginSessionID string
		CurrentStep    struct{ StepID string }
	}
	if st := call(t, "POST", srv.URL+"/v1/bridges/local-linkedin/login-sessions", "{}", &sess); st != http.StatusOK {
		t.Fatalf("create: %d", st)
	}
	go func() {
		req, _ := http.NewRequest("POST", srv.URL+"/v1/bridges/local-linkedin/login-sessions/"+sess.LoginSessionID+"/steps/"+sess.CurrentStep.StepID,
			strings.NewReader(`{"type":"user_input","fields":{"identifier":"someone@example.com","password":"not-a-password"}}`))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		if res, err := http.DefaultClient.Do(req); err == nil {
			res.Body.Close()
		}
	}()
	waitHost(t, hosts, "www.linkedin.com:443")
	// The sign-in would otherwise keep the request open while it gives up.
	call(t, "DELETE", srv.URL+"/v1/bridges/local-linkedin/login-sessions/"+sess.LoginSessionID, "", nil)
}

// linkedingo's client (the API, the realtime event stream and media all use its one HTTP client) goes through
// HACHI_META_PROXY when it is set, and straight to the network when it is not.
func TestLinkedInClientGoesThroughTheProxy(t *testing.T) {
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
	t.Setenv(bridges.MetaProxyEnv, proxy.URL)
	t.Cleanup(func() { _ = linkedingo.SetProxy("") })
	if _, err := linkedin.Network().NewConnector(); err != nil {
		t.Fatal(err)
	}
	noProcessProxy(t)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	ctx = testlog.New(t, zerolog.ErrorLevel).WithContext(ctx)
	jar, err := linkedingo.NewJarFromCookieHeader(`JSESSIONID="ajax:0123456789"; li_at=not-a-session`)
	if err != nil {
		t.Fatal(err)
	}
	// A client made before or after the proxy is set uses it (it is read at each new connection).
	cli := linkedingo.NewClient(ctx, linkedingo.NewURN(""), jar, "", "", "", linkedingo.Handlers{})

	// Media (and every API call: the same client).
	mctx, mcancel := context.WithCancel(ctx)
	go func() {
		if resp, err := cli.DownloadHTTP(mctx, "https://media.licdn.com/dms/image/test"); err == nil {
			resp.Body.Close()
		}
	}()
	waitHost(t, hosts, "media.licdn.com:443")
	mcancel()

	// The realtime event stream.
	if err = cli.RealtimeConnect(ctx); err != nil {
		t.Fatal(err)
	}
	waitHost(t, hosts, "www.linkedin.com:443")
	cli.RealtimeDisconnect()

	// A plain request to a local server goes to the proxy too, not to the server.
	if resp, err := cli.DownloadHTTP(ctx, target.URL+"/x"); err == nil {
		resp.Body.Close()
		t.Fatal("the proxy's 403 was not seen")
	}
	waitHost(t, hosts, strings.TrimPrefix(target.URL, "http://"))
	if direct.Load() != 0 {
		t.Fatal("a request went straight with the proxy set")
	}

	// Unset: straight to the network.
	for len(hosts) > 0 {
		<-hosts
	}
	t.Setenv(bridges.MetaProxyEnv, "")
	if _, err = linkedin.Network().NewConnector(); err != nil {
		t.Fatal(err)
	}
	if resp, err := cli.DownloadHTTP(ctx, target.URL+"/x"); err != nil {
		t.Fatal(err)
	} else if resp.Body.Close(); resp.StatusCode != http.StatusNoContent || direct.Load() != 1 {
		t.Fatalf("straight: HTTP %d, %d at the server", resp.StatusCode, direct.Load())
	}
	select {
	case h := <-hosts:
		t.Fatalf("went through the proxy without one set: %s", h)
	default:
	}

	// A proxy that is not a URL stops the connector, rather than LinkedIn going out straight.
	t.Setenv(bridges.MetaProxyEnv, "not a proxy")
	if _, err = linkedin.Network().NewConnector(); err == nil {
		t.Fatal("a bad proxy was accepted")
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

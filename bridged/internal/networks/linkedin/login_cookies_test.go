package linkedin_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/rs/zerolog"
	"go.mau.fi/mautrix-linkedin/pkg/connector"
	"go.mau.fi/mautrix-linkedin/pkg/linkedingo"

	"github.com/hachi-hq/hachi-inbox/bridged/internal/app"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/bridges"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/networks/linkedin"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/testlog"
)

// A browser's sign-in needs LinkedIn's cookies only (task #363). X-LI-Track and X-LI-Page-Instance come from
// LinkedIn's own page, so a browser that has not had it open has neither: the sign-in goes to LinkedIn without them.
func TestCookieSignInNeedsOnlyTheCookies(t *testing.T) {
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
	srv := httptest.NewServer(a.Handler())
	defer srv.Close()

	var sess struct {
		LoginSessionID string
		CurrentStep    struct {
			StepID string
			Fields []struct {
				ID       string
				Optional bool
			}
		}
	}
	sessions := srv.URL + "/v1/bridges/local-linkedin/login-sessions"
	if st := call(t, "POST", sessions, `{"flowID":"`+connector.FlowIDCookies+`"}`, &sess); st != http.StatusOK {
		t.Fatalf("create: %d", st)
	}
	required := []string{}
	for _, f := range sess.CurrentStep.Fields {
		if !f.Optional {
			required = append(required, f.ID)
		}
	}
	if len(required) != 1 || required[0] != connector.CookieLoginCookieHeaderField {
		t.Fatalf("required: %v, want the cookies only", required)
	}

	step := sessions + "/" + sess.LoginSessionID + "/steps/" + sess.CurrentStep.StepID
	if st := call(t, "POST", step, `{"type":"cookies","fields":{}}`, nil); st != http.StatusBadRequest {
		t.Fatalf("without the cookies: %d, want 400", st)
	}
	// Taken, and asked of LinkedIn (the proxy refuses it, so nothing gets there).
	go func() {
		req, _ := http.NewRequest("POST", step, strings.NewReader(`{"type":"cookies","fields":{"`+connector.CookieLoginCookieHeaderField+`":"JSESSIONID=\"ajax:0123456789\"; li_at=not-a-session"}}`))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		if res, err := http.DefaultClient.Do(req); err == nil {
			res.Body.Close()
		}
	}()
	waitHost(t, hosts, "www.linkedin.com:443")
	// The sign-in would otherwise keep the request open while it tries again.
	call(t, "DELETE", sessions+"/"+sess.LoginSessionID, "", nil)
}

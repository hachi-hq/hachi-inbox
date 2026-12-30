package instagram_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"go.mau.fi/mautrix-meta/pkg/metaid"
	"maunium.net/go/mautrix/bridgev2/database"

	"github.com/hachi-hq/hachi-inbox/bridged/internal/app"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/bridges"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/networks/instagram"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/testlog"
)

const token = "test-token-0123456789"

func TestChatKind(t *testing.T) {
	for channel, want := range map[bool]string{true: "channel", false: ""} {
		if kind, _ := instagram.Network().ChatKind(&database.Portal{Metadata: &metaid.PortalMetadata{IsChannel: channel}}); kind != want {
			t.Errorf("channel %v is %q", channel, kind)
		}
	}
}

func call(t *testing.T, method, url, body string, out any) int {
	t.Helper()
	req, _ := http.NewRequest(method, url, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if out != nil {
		_ = json.NewDecoder(res.Body).Decode(out)
	}
	return res.StatusCode
}

// The real Instagram connector compiles in, starts with no login (offline), offers its three flows with
// Native Android first, and a Native Android login starts at the username and password form. Nothing
// is submitted: no request goes to Instagram.
func TestInstagramStartsAndOffersFlows(t *testing.T) {
	n := instagram.Network()
	if n.BridgeID != "local-instagram" || n.Type != "instagramgo" || n.ChatNetwork != "Instagram" {
		t.Fatalf("network: %+v", n)
	}
	if !n.KeepOverridden {
		t.Fatal("a reconnect as another account would sign the old one out (task #570)")
	}
	c, err := n.NewConnector()
	if err != nil {
		t.Fatal(err)
	}
	ig := c.(*instagram.Connector)
	if ig.Config.Proxy != "" || ig.Config.GetProxyFrom != "" || ig.Config.ThreadBackfill.BatchCount != 5 || ig.Config.DisplaynameTemplate == "" || !ig.Config.DisableViewOnce {
		t.Fatalf("settings not applied: %+v", ig.Config)
	}
	t.Setenv(bridges.MetaProxyEnv, "http://u:p@proxy.example:8080")
	pc, err := n.NewConnector()
	if err != nil {
		t.Fatal(err)
	}
	if cfg := pc.(*instagram.Connector).Config; cfg.Proxy != "http://u:p@proxy.example:8080" || cfg.GetProxyFrom != "" || !cfg.ProxyMedia || !cfg.ProxyOther {
		t.Fatalf("proxy not applied: %+v", cfg)
	}
	t.Setenv(bridges.MetaProxyEnv, "")
	a, err := app.New(app.Options{DataDir: t.TempDir(), Listen: "127.0.0.1:0", Token: token, Networks: []bridges.Network{n},
		Log: testlog.New(t, zerolog.WarnLevel)})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if err = a.StartBridges(context.Background()); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(a.Handler())
	defer srv.Close()

	var br struct {
		Items []struct{ ID, Type, Network, Status string }
	}
	call(t, "GET", srv.URL+"/v1/bridges", "", &br)
	if len(br.Items) != 1 || br.Items[0].ID != "local-instagram" || br.Items[0].Type != "instagramgo" || br.Items[0].Network != "Instagram" || br.Items[0].Status != "available" {
		t.Fatalf("bridges: %+v", br)
	}

	var flows struct{ Items []struct{ ID, Name string } }
	call(t, "GET", srv.URL+"/v1/bridges/local-instagram/login-flows", "", &flows)
	var got []string
	for _, f := range flows.Items {
		got = append(got, f.ID)
	}
	if strings.Join(got, ",") != "android,instagram,instagram-password" {
		t.Fatalf("flows: %+v", flows)
	}

	// No flowID: the first (Native Android).
	var sess struct {
		LoginSessionID string
		Status         string
		CurrentStep    struct {
			Type, StepID, Instructions string
			Fields                     []struct{ ID, Type, Label string }
		}
	}
	if st := call(t, "POST", srv.URL+"/v1/bridges/local-instagram/login-sessions", "{}", &sess); st != http.StatusOK {
		t.Fatalf("create: %d", st)
	}
	s := sess.CurrentStep
	if sess.Status != "waiting_for_input" || s.Type != "user_input" || s.StepID != "fi.mau.meta.instagram.credentials" || len(s.Fields) != 2 ||
		s.Fields[0].ID != "username" || s.Fields[0].Type != "username" || s.Fields[1].ID != "password" || s.Fields[1].Type != "password" {
		t.Fatalf("first step: %+v", sess)
	}
	// A missing field is refused before it reaches the connector.
	var e struct{ Code string }
	if st := call(t, "POST", srv.URL+"/v1/bridges/local-instagram/login-sessions/"+sess.LoginSessionID+"/steps/"+s.StepID,
		`{"type":"user_input","fields":{"username":"someone"}}`, &e); st != http.StatusBadRequest || e.Code != "VALIDATION_ERROR" {
		t.Fatalf("missing password: %d %+v", st, e)
	}
	if st := call(t, "DELETE", srv.URL+"/v1/bridges/local-instagram/login-sessions/"+sess.LoginSessionID, "", nil); st >= 300 {
		t.Fatalf("cancel: %d", st)
	}
	var after struct{ Status string }
	call(t, "GET", srv.URL+"/v1/bridges/local-instagram/login-sessions/"+sess.LoginSessionID, "", &after)
	if after.Status != "cancelled" {
		t.Fatalf("after cancel: %+v", after)
	}

	// The cookies flow starts at Instagram's sign-in page, shaped as Beeper's cookies step.
	var ck struct {
		LoginSessionID string
		Status         string
		CurrentStep    map[string]any
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		st := call(t, "POST", srv.URL+"/v1/bridges/local-instagram/login-sessions", `{"flowID":"instagram"}`, &ck)
		if st == http.StatusOK || time.Now().After(deadline) {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if ck.Status != "waiting_for_cookies" || ck.CurrentStep["type"] != "cookies" || ck.CurrentStep["url"] != "https://www.instagram.com/accounts/login/" {
		t.Fatalf("cookies step: %+v", ck)
	}
	call(t, "DELETE", srv.URL+"/v1/bridges/local-instagram/login-sessions/"+ck.LoginSessionID, "", nil)
}

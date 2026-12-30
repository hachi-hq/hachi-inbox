package messenger_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/rs/zerolog"
	"go.mau.fi/mautrix-meta/pkg/connector"
	"go.mau.fi/mautrix-meta/pkg/messagix/table"
	"go.mau.fi/mautrix-meta/pkg/metaid"
	"maunium.net/go/mautrix/bridgev2/database"

	"github.com/hachi-hq/hachi-inbox/bridged/internal/app"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/bridges"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/networks/messenger"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/testlog"
)

const token = "test-token-0123456789"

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

// The real Messenger connector compiles in, starts with no login, offers Messenger Android first, and
// a Messenger Android login starts at the email-or-phone and password form. Nothing is submitted: no
// request goes to Meta.
func TestMessengerStartsAndOffersFlows(t *testing.T) {
	n := messenger.Network()
	if n.BridgeID != "local-messenger" || n.Type != "facebookgo" || n.ChatNetwork != "Messenger" {
		t.Fatalf("network: %+v", n)
	}
	if !n.KeepOverridden {
		t.Fatal("a reconnect as another account would sign the old one out (task #570)")
	}
	c, err := n.NewConnector()
	if err != nil {
		t.Fatal(err)
	}
	mc := c.(*messenger.Connector)
	if mc.Config.Proxy != "" || !mc.Config.E2EEBackfill || mc.Config.ThreadBackfill.BatchCount != 5 || !mc.Config.DisableViewOnce {
		t.Fatalf("settings not applied: %+v", mc.Config)
	}
	if name := mc.Config.FormatDisplayname(connector.DisplaynameParams{ID: 1}); name != " " { // blank, and not empty: see newConnector
		t.Fatalf("somebody without a name is called %q", name)
	}
	for threadType, want := range map[table.ThreadType]string{table.COMMUNITY_BROADCAST_JOINED_THREAD: "channel", table.DISCOVERABLE_PUBLIC_BROADCAST_CHAT: "channel", table.GROUP_THREAD: "", table.ONE_TO_ONE: ""} {
		if kind, members := n.ChatKind(&database.Portal{Metadata: &metaid.PortalMetadata{ThreadType: threadType, MemberCount: 9}}); kind != want || (members == 9) != (want == "channel") {
			t.Fatalf("a chat of type %d is %q with %d", threadType, kind, members)
		}
	}
	t.Setenv(bridges.MetaProxyEnv, "socks5://u:p@proxy.example:1080")
	pc, err := n.NewConnector()
	if err != nil {
		t.Fatal(err)
	}
	cfg := pc.(*messenger.Connector).Config
	if cfg.Proxy != "socks5://u:p@proxy.example:1080" || cfg.GetProxyFrom != "" || !cfg.ProxyMedia || !cfg.ProxyE2EE || !cfg.ProxyMessengerLite || !cfg.ProxyOther {
		t.Fatalf("proxy not applied: %+v", cfg)
	}
	t.Setenv(bridges.MetaProxyEnv, "not a proxy")
	if _, err = n.NewConnector(); err == nil {
		t.Fatal("a bad proxy was accepted")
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
	if len(br.Items) != 1 || br.Items[0].ID != "local-messenger" || br.Items[0].Type != "facebookgo" || br.Items[0].Network != "Messenger" || br.Items[0].Status != "available" {
		t.Fatalf("bridges: %+v", br)
	}
	var flows struct{ Items []struct{ ID, Name string } }
	call(t, "GET", srv.URL+"/v1/bridges/local-messenger/login-flows", "", &flows)
	var got []string
	for _, f := range flows.Items {
		got = append(got, f.ID)
	}
	if strings.Join(got, ",") != "messenger-lite-android,messenger-lite,messenger,facebook" {
		t.Fatalf("flows: %+v", flows)
	}
	var sess struct {
		LoginSessionID string
		Status         string
		CurrentStep    struct {
			Type, StepID, Instructions string
			Fields                     []struct{ ID, Type, Label string }
		}
	}
	st := call(t, "POST", srv.URL+"/v1/bridges/local-messenger/login-sessions", "{}", &sess)
	if st != http.StatusOK {
		t.Fatalf("create: %d", st)
	}
	s := sess.CurrentStep
	if sess.Status != "waiting_for_input" || s.Type != "user_input" || len(s.Fields) != 2 || s.Fields[0].Type != "username" || s.Fields[1].Type != "password" {
		t.Fatalf("first step: %+v", sess)
	}
	t.Logf("first step %s fields %s,%s", s.StepID, s.Fields[0].ID, s.Fields[1].ID)
	if st := call(t, "DELETE", srv.URL+"/v1/bridges/local-messenger/login-sessions/"+sess.LoginSessionID, "", nil); st >= 300 {
		t.Fatalf("cancel: %d", st)
	}
}

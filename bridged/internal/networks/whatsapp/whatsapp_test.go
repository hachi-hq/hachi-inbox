package whatsapp_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/rs/zerolog"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/networkid"

	"github.com/hachi-hq/hachi-inbox/bridged/internal/app"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/bridges"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/networks/whatsapp"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/testlog"
)

// The real WhatsApp connector compiles in, starts with no login (offline) and offers its flows.
func TestWhatsAppStartsAndOffersFlows(t *testing.T) {
	n := whatsapp.Network()
	c, err := n.NewConnector()
	if err != nil {
		t.Fatal(err)
	}
	if wa := c.(*whatsapp.Connector); wa.Config.OSName != "HACHI" || wa.Config.ArchiveTag != "m.lowpriority" || wa.Config.PinnedTag != "m.favourite" || !wa.Config.DisableViewOnce {
		t.Fatalf("settings not applied: %+v", wa.Config)
	}
	for id, want := range map[networkid.PortalID]string{"1@newsletter": "channel", "2@g.us": "", "3@lid": ""} {
		if kind, _ := n.ChatKind(&database.Portal{PortalKey: networkid.PortalKey{ID: id}}); kind != want {
			t.Fatalf("%s is %q", id, kind)
		}
	}
	a, err := app.New(app.Options{DataDir: t.TempDir(), Listen: "127.0.0.1:0", Token: "test-token-0123456789", Networks: []bridges.Network{n},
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
	req, _ := http.NewRequest("GET", srv.URL+"/v1/bridges/local-whatsapp/login-flows", nil)
	req.Header.Set("Authorization", "Bearer test-token-0123456789")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var out struct{ Items []struct{ ID string } }
	_ = json.NewDecoder(res.Body).Decode(&out)
	if len(out.Items) != 2 || out.Items[0].ID != "qr" || out.Items[1].ID != "phone" {
		t.Fatalf("flows: %+v", out)
	}
}

// WhatsApp stays straight when the inbox has a proxy (HACHI_META_PROXY is for Messenger, Instagram, LinkedIn and X):
// the connector gets none, and nothing sets one for the whole process.
func TestWhatsAppIgnoresTheInboxProxy(t *testing.T) {
	// A proxy the test run itself has in its environment is not the code's doing: start from none.
	for _, k := range []string{"HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy", "ALL_PROXY", "all_proxy"} {
		t.Setenv(k, "")
	}
	t.Setenv(bridges.MetaProxyEnv, "http://u:p@proxy.example:8080")
	n := whatsapp.Network()
	c, err := n.NewConnector()
	if err != nil {
		t.Fatal(err)
	}
	n.NewConnector = func() (bridgev2.NetworkConnector, error) { return c, nil }
	a, err := app.New(app.Options{DataDir: t.TempDir(), Listen: "127.0.0.1:0", Token: "test-token-0123456789", Networks: []bridges.Network{n}, Log: zerolog.Nop()})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	// The connector asks its bridge for the proxy at each connection (upstream's proxy.go).
	for _, reason := range []string{"login", "connect"} {
		if p, err := c.(*whatsapp.Connector).Bridge.GetProxy(t.Context(), reason); p != "" || err != nil {
			t.Fatalf("WhatsApp took a proxy to %s: %v", reason, err)
		}
	}
	for _, k := range []string{"HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy", "ALL_PROXY", "all_proxy"} {
		if os.Getenv(k) != "" {
			t.Fatalf("%s was set for the whole process", k)
		}
	}
}

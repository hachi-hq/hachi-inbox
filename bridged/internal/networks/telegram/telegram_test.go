package telegram_test

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/networkid"

	"github.com/hachi-hq/hachi-inbox/bridged/internal/bridges"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/networks/telegram"
	"github.com/hachi-hq/hachi-inbox/bridged/third_party/mautrix-telegram/pkg/connector"
)

// Without the api_hash the network does not start (main leaves it out); with one it offers the QR code
// first and the phone number second, nothing else, and its settings are HACHI's. No request goes to Telegram.
func TestTelegramFlowsAndSettings(t *testing.T) {
	t.Setenv("HACHI_TELEGRAM_API_HASH", "")
	n := telegram.Network()
	if n.BridgeID != "local-telegram" || n.Type != "telegram" || n.ChatNetwork != "Telegram" {
		t.Fatalf("network: %+v", n)
	}
	if !n.KeepOverridden {
		t.Fatal("a reconnect as another account would sign the old one out (task #570)")
	}
	if telegram.APIHash() == "" {
		if _, err := n.NewConnector(); !errors.Is(err, telegram.ErrNoAPIHash) {
			t.Fatalf("no hash: %v", err)
		}
	}
	t.Setenv("HACHI_TELEGRAM_API_HASH", "0123456789abcdef0123456789abcdef")
	c, err := n.NewConnector()
	if err != nil {
		t.Fatal(err)
	}
	tc := c.(*telegram.Connector)
	cfg := tc.Config
	if cfg.APIID != telegram.APIID || cfg.APIHash != "0123456789abcdef0123456789abcdef" || cfg.DeviceInfo.DeviceModel != "HACHI" || cfg.Sync.CreateLimit != telegram.CreateLimit || cfg.AnimatedSticker.Target != "disable" || !cfg.DisableViewOnce {
		t.Fatalf("settings not applied: id=%d model=%q create=%d sticker=%q", cfg.APIID, cfg.DeviceInfo.DeviceModel, cfg.Sync.CreateLimit, cfg.AnimatedSticker.Target)
	}
	if name, gone := cfg.FormatDisplayname("Ada", "Chen", "", false, 1), cfg.FormatDisplayname("", "", "", true, 2); name != "Ada Chen" || gone != "" {
		t.Fatalf("names: %q, deleted %q", name, gone)
	}
	for id, want := range map[networkid.PortalID]string{"channel:7": "channel", "channel:8": "", "user:9": "", "chat:10": "", "channel:7:3": ""} {
		p := &database.Portal{PortalKey: networkid.PortalKey{ID: id}, Metadata: &connector.PortalMetadata{IsSuperGroup: id == "channel:8", ParticipantsCount: 5}}
		if kind, members := n.ChatKind(p); kind != want || members != 5 {
			t.Fatalf("%s is %q with %d people", id, kind, members)
		}
	}
	var ids []string
	for _, f := range tc.GetLoginFlows() {
		ids = append(ids, f.ID)
	}
	if len(ids) != 2 || ids[0] != "qr" || ids[1] != "phone" {
		t.Fatalf("flows: %v", ids)
	}
	if _, err := tc.CreateLogin(context.Background(), nil, "bot"); !errors.Is(err, bridgev2.ErrInvalidLoginFlowID) {
		t.Fatalf("bot flow: %v", err)
	}
}

// Telegram stays straight when the inbox has a proxy (HACHI_META_PROXY is for Messenger, Instagram, LinkedIn and X).
func TestTelegramIgnoresTheInboxProxy(t *testing.T) {
	// A proxy the test run itself has in its environment is not the code's doing: start from none.
	for _, k := range []string{"HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy", "ALL_PROXY", "all_proxy"} {
		t.Setenv(k, "")
	}
	t.Setenv("HACHI_TELEGRAM_API_HASH", "0123456789abcdef0123456789abcdef")
	t.Setenv(bridges.MetaProxyEnv, "socks5://u:p@proxy.example:1080")
	c, err := telegram.Network().NewConnector()
	if err != nil {
		t.Fatal(err)
	}
	if p := c.(*telegram.Connector).Config.ProxyConfig; p.Type != "disabled" || strings.Contains(p.Address, "proxy.example") {
		t.Fatal("Telegram took a proxy")
	}
	for _, k := range []string{"HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy", "ALL_PROXY", "all_proxy"} {
		if os.Getenv(k) != "" {
			t.Fatalf("%s was set for the whole process", k)
		}
	}
}

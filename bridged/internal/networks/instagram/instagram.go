// Package instagram is the Instagram network: mautrix-meta's Instagram bridgev2 connector
// (pkg/igconnector, instameow).
package instagram

import (
	"slices"
	"time"

	"go.mau.fi/mautrix-meta/pkg/igconnector"
	"go.mau.fi/mautrix-meta/pkg/metaid"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"

	"github.com/hachi-hq/hachi-inbox/bridged/internal/bridges"
)

// FlowOrder is the order GET .../login-flows lists igconnector's flows in; the first is the default.
// Native Android ("android": username and password through Instagram's Android API, then a code from
// an authenticator app when the account has two-step verification) first, as Beeper offers it. Then
// Cookies ("instagram": a web view on instagram.com hands over its cookies) and Native Web
// ("instagram-password", Instagram's web API), which stay available but are not the default.
var FlowOrder = []string{igconnector.FlowIDAndroidNative, igconnector.FlowIDCookies, igconnector.FlowIDWebNative}

// Network is Instagram as bridge local-instagram (type instagramgo, as Beeper names the bridge).
func Network() bridges.Network {
	return bridges.Network{
		Name: "instagram", BridgeID: "local-instagram", Type: "instagramgo", DisplayName: "Instagram", ChatNetwork: "Instagram",
		NewConnector: newConnector,
		// mautrix-meta says where a sign-in is (screen, state, checkpoint) only at debug level (task #158).
		LoginDebugKeep: bridges.MetaLoginDebugKeep,
		// The inbox (a page of chats) comes at the login, the next pages a few seconds apart
		// (thread_backfill), and each chat's messages through the backfill queue after that.
		FirstSyncQuiet: 45 * time.Second,
		FirstSyncMax:   10 * time.Minute,
		MetaProxy:      true,
		// A reconnect as another account adds it and leaves the old one as it was (task #570).
		KeepOverridden: true,
		ReelStream:     reelStream,
		ChatKind:       chatKind,
	}
}

// chatKind: Instagram gives a channel's own people alone, not how many follow it.
func chatKind(p *database.Portal) (string, int) {
	if meta, ok := p.Metadata.(*metaid.PortalMetadata); ok && meta.IsChannel {
		return "channel", 0
	}
	return "", 0
}

// Connector is igconnector's connector with its login flows in FlowOrder. Every other method
// (and every optional bridgev2 interface it implements) is igconnector's own.
type Connector struct {
	*igconnector.IGConnector
}

// GetLoginFlows lists the connector's flows in FlowOrder (any it adds later go after them).
func (c *Connector) GetLoginFlows() []bridgev2.LoginFlow {
	flows := c.IGConnector.GetLoginFlows()
	rank := func(f bridgev2.LoginFlow) int {
		if i := slices.Index(FlowOrder, f.ID); i >= 0 {
			return i
		}
		return len(FlowOrder)
	}
	slices.SortStableFunc(flows, func(a, b bridgev2.LoginFlow) int { return rank(a) - rank(b) })
	return flows
}

func newConnector() (bridgev2.NetworkConnector, error) {
	ig := &igconnector.IGConnector{}
	if err := bridges.DefaultConfig(ig); err != nil {
		return nil, err
	}
	cfg := &ig.Config
	// Instagram goes out through the inbox's own proxy when the host gives one (bridges.MetaProxy): the sign-in,
	// the connection and media alike. Otherwise straight from the container's own address.
	proxy, err := bridges.MetaProxy()
	if err != nil {
		return nil, err
	}
	cfg.Proxy, cfg.GetProxyFrom = proxy, ""
	cfg.ProxyMedia, cfg.ProxyOther = true, true
	// A view-once picture is opened in Instagram only.
	cfg.DisableViewOnce = true
	// The chat list beyond the inbox's first page, as WhatsApp's history: 5 more pages, 2 s apart
	// (Instagram limits how fast a new login may page through it). Messages come from the backfill queue.
	cfg.ThreadBackfill.BatchCount = 5
	cfg.ThreadBackfill.BatchDelay = 2 * time.Second
	if err := cfg.PostProcess(); err != nil {
		return nil, err
	}
	return &Connector{IGConnector: ig}, nil
}

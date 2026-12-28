// Package linkedin is the LinkedIn network: mautrix-linkedin's bridgev2 connector (pkg/connector,
// linkedingo).
package linkedin

import (
	"context"
	"slices"
	"time"

	"go.mau.fi/mautrix-linkedin/pkg/connector"
	"go.mau.fi/mautrix-linkedin/pkg/linkedingo"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/networkid"

	"github.com/hachi-hq/hachi-inbox/bridged/internal/bridges"
)

// FlowOrder is the order GET .../login-flows lists the connector's flows in; the first is the default.
// Email and password ("password": LinkedIn's own sign-in, then the check it asks for: a code by
// email, by text or from an authenticator app, or approval in the LinkedIn app) first, as it needs
// no browser. Cookies ("cookies": a browser's linkedin.com cookies) stays available, not the default.
var FlowOrder = []string{connector.FlowIDPassword, connector.FlowIDCookies}

// CreateLimit is how many of the most recent conversations become chats at the login (the
// connector's default is 10). The rest come as soon as someone writes in them.
const CreateLimit = 100

// Network is LinkedIn as bridge local-linkedin (type linkedin, as Beeper names the bridge).
func Network() bridges.Network {
	return bridges.Network{
		Name: "linkedin", BridgeID: "local-linkedin", Type: "linkedin", DisplayName: "LinkedIn", ChatNetwork: "LinkedIn",
		NewConnector: newConnector,
		// The conversations come at the login, each chat's messages through the backfill queue after that.
		FirstSyncQuiet: 45 * time.Second,
		FirstSyncMax:   10 * time.Minute,
		MetaProxy:      true,
		// A reconnect as another account adds it and leaves the old one as it was (task #570).
		KeepOverridden: true,
		HistoryUnread:  historyUnread,
	}
}

// historyUnread is the chat's unread count as LinkedIn said it at the last sync.
func historyUnread(_ context.Context, conn bridgev2.NetworkConnector, portal networkid.PortalKey) (int, bool, bool) {
	c, ok := conn.(*Connector)
	if !ok || c.Bridge == nil {
		return 0, false, false
	}
	login := c.Bridge.GetCachedUserLoginByID(portal.Receiver)
	if login == nil {
		return 0, false, false
	}
	client, ok := login.Client.(*connector.LinkedInClient)
	if !ok {
		return 0, false, false
	}
	return client.UnreadHistory(portal.ID)
}

// Connector is mautrix-linkedin's connector with its login flows in FlowOrder. Every other method
// (and every optional bridgev2 interface it implements) is the connector's own.
type Connector struct {
	*connector.LinkedInConnector
}

// GetLoginFlows lists the connector's flows in FlowOrder (any it adds later go after them).
func (c *Connector) GetLoginFlows() []bridgev2.LoginFlow {
	flows := c.LinkedInConnector.GetLoginFlows()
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
	// LinkedIn goes out through the inbox's own proxy when the host gives one (bridges.MetaProxy), as Messenger and
	// Instagram do: the API, the realtime event stream, media and the password sign-in (linkedingo.SetProxy, our
	// patch in third_party). A sign-in whose requests run on the person's phone (clientHTTP) stays on the phone.
	proxy, err := bridges.MetaProxy()
	if err != nil {
		return nil, err
	}
	if err = linkedingo.SetProxy(proxy); err != nil {
		return nil, err
	}
	li := &connector.LinkedInConnector{}
	if err := bridges.DefaultConfig(li); err != nil {
		return nil, err
	}
	cfg := &li.Config
	// A person's name as LinkedIn shows it, without the bridge's " (LinkedIn)" (the inbox shows the network itself).
	cfg.DisplaynameTemplate = `{{ with .Organization }}{{ . }}{{ else }}{{ .FirstName }} {{ .LastName }}{{ end }}`
	cfg.Sync.UpdateLimit = 0
	cfg.Sync.CreateLimit = CreateLimit
	// LinkedIn's answers to a sign-in, redacted (strings hashed), in the log: a sign-in that fails
	// on a page we can't read yet can then be fixed without asking the person to try again.
	cfg.LogRedactedLoginResponses = true
	if err := cfg.PostProcess(); err != nil {
		return nil, err
	}
	return &Connector{LinkedInConnector: li}, nil
}

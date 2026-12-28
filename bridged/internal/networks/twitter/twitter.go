// Package twitter is the X (Twitter) network: mautrix-twitter's bridgev2 connector (pkg/connector,
// twittermeow), X Chat included.
package twitter

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"time"

	"github.com/imroc/req/v3"

	"go.mau.fi/mautrix-twitter/pkg/connector"
	"go.mau.fi/mautrix-twitter/pkg/twittermeow"
	"maunium.net/go/mautrix/bridgev2"

	"github.com/hachi-hq/hachi-inbox/bridged/internal/bridges"
)

// FlowOrder is the order GET .../login-flows lists the connector's flows in; the first is the default.
// Cookies ("cookies": a web view on x.com/i/flow/login hands over its ct0 and auth_token cookies, then
// the X Chat passcode) first: it is the only one that works from the cloud. Username and password
// ("password") stays listed after it but is not used: it needs a Castle token that only a browser on
// the person's device makes, through hidden web view steps.
var FlowOrder = []string{connector.LoginFlowIDCookies, connector.LoginFlowIDPassword}

// Network is X as bridge local-twitter (type twitter, as Beeper names the bridge). Its chats' network
// is "Twitter/X", as Beeper's.
func Network() bridges.Network {
	return bridges.Network{
		Name: "twitter", BridgeID: "local-twitter", Type: "twitter", DisplayName: "X", ChatNetwork: "Twitter/X",
		NewConnector: newConnector,
		LoginError:   loginError,
		// A send X did not confirm waits for X's echo, never resent (task #544).
		ConfirmsUnknownSends: true,
		// From an app that can run them (the iPhone app), the sign-in's requests to X go out on the phone's network:
		// X's Cloudflare turns away sign-ins from Hachi's servers. X's scripts (abs.twimg.com) and X Chat's
		// passcode servers (Juicebox realms) are fetched by the bridge, with the connector's own Chrome-like
		// connection, through the inbox's proxy when it has one (directHTTP).
		ClientHTTPHosts: []string{"x.com", "twitter.com"},
		DirectHTTP:      directHTTP,
		// The inbox comes at the connect (X Chat's inbox, a page at a time), each chat's messages
		// through the backfill queue after that.
		FirstSyncQuiet: 45 * time.Second,
		FirstSyncMax:   10 * time.Minute,
		MetaProxy:      true,
		// A reconnect as another account adds it and leaves the old one as it was (task #570).
		KeepOverridden: true,
		// Task #371: a chat that is still a message request says so (X Chat's trust, the connector's chatsync.go), and a
		// reply accepts it first (request_hachi.go).
		MessageRequests: true,
	}
}

// ErrCloudflareChallenge is the sign-in error when X's Cloudflare answers the bridge with its challenge page
// ("Just a moment...", HTTP 403) instead of x.com: seen from Hachi's servers (the dev cloud, 2026-11-14 17:50Z),
// not from a Mac. The connector itself calls it "Internal error logging in to X".
var ErrCloudflareChallenge = bridgev2.RespError{
	ErrCode:    "HACHI.X_CLOUDFLARE_CHALLENGE",
	Err:        "X stopped this sign-in with a security check of the network it came from. Switch networks and try again.",
	StatusCode: http.StatusBadGateway,
}

// loginError says what a sign-in error means where the connector does not (its "Internal error" for everything else).
func loginError(err error) error {
	if errors.Is(err, twittermeow.ErrCloudflareChallenge) {
		return fmt.Errorf("%w: %w", ErrCloudflareChallenge, err)
	}
	return err
}

// Connector is mautrix-twitter's connector with its login flows in FlowOrder. Every other method
// (and every optional bridgev2 interface it implements) is the connector's own.
type Connector struct {
	*connector.TwitterConnector
}

// GetLoginFlows lists the connector's flows in FlowOrder (any it adds later go after them).
func (c *Connector) GetLoginFlows() []bridgev2.LoginFlow {
	flows := c.TwitterConnector.GetLoginFlows()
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
	tc := &connector.TwitterConnector{}
	if err := bridges.DefaultConfig(tc); err != nil {
		return nil, err
	}
	cfg := &tc.Config
	// X goes out through the inbox's own proxy when the host gives one (bridges.MetaProxy), as Messenger and
	// Instagram do: every request (sign-in, API, the XChat websocket, media, Juicebox) by twittermeow's client
	// (connector initProxy/applyProxy, twittermeow.Client.SetProxy). Empty: straight from the container's address.
	proxy, err := bridges.MetaProxy()
	if err != nil {
		return nil, err
	}
	cfg.Proxy, cfg.GetProxyURL = proxy, ""
	// A person's name as X shows it, without the bridge's " (Twitter)" (the inbox shows the network itself).
	cfg.DisplaynameTemplate = "{{ .DisplayName }}"
	// "X", not "Twitter", where the connector names the network (the bridge's name).
	cfg.X = true
	// Keep the session between restarts instead of syncing every chat again at each connect.
	cfg.CacheSession = true
	if err := cfg.PostProcess(); err != nil {
		return nil, err
	}
	return &Connector{TwitterConnector: tc}, nil
}

// directHTTP is a connection like twittermeow.NewClient's own (Chrome's TLS and HTTP/2 fingerprint), through the
// inbox's proxy (bridges.MetaProxy) when it has one, else straight. A proxy setting it cannot read fails every
// request rather than go out straight.
func directHTTP() http.RoundTripper {
	t := req.NewClient().ImpersonateChrome().DisableHTTP3().GetTransport()
	proxy, err := bridges.MetaProxy()
	if err != nil {
		return failTransport{err}
	}
	if proxy == "" {
		return t
	}
	u, err := url.Parse(proxy)
	if err != nil {
		return failTransport{errors.New("invalid proxy URL")}
	}
	return t.SetProxy(http.ProxyURL(u))
}

// failTransport fails every request with err.
type failTransport struct{ err error }

func (f failTransport) RoundTrip(*http.Request) (*http.Response, error) { return nil, f.err }

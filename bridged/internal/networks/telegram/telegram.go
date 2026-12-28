// Package telegram is the Telegram network: mautrix-telegram's bridgev2 connector, on Telegram's own
// client API (MTProto) with HACHI's registered app (api_id below, api_hash from the image).
package telegram

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/hachi-hq/hachi-inbox/bridged/third_party/mautrix-telegram/pkg/connector"
	"github.com/hachi-hq/hachi-inbox/bridged/third_party/mautrix-telegram/pkg/connector/ids"
	"go.mau.fi/mautrix-telegram/pkg/gotd/exchange"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"

	"github.com/hachi-hq/hachi-inbox/bridged/internal/bridges"
)

// APIID is HACHI's Telegram app ("Hachi Inbox", my.telegram.org). Not a secret; its api_hash is.
const APIID = 31391599

// APIHashFile is where the image keeps the app's api_hash (a build secret, never in the repo);
// HACHI_TELEGRAM_API_HASH overrides it.
const APIHashFile = "/etc/hachi/telegram-api-hash"

// ErrNoAPIHash: the image was built without the api_hash. The network cannot start.
var ErrNoAPIHash = errors.New("telegram: no api_hash (HACHI_TELEGRAM_API_HASH or " + APIHashFile + ")")

// APIHash is the app's api_hash, or "" when this image has none.
func APIHash() string {
	if h := strings.TrimSpace(os.Getenv("HACHI_TELEGRAM_API_HASH")); h != "" {
		return h
	}
	b, err := os.ReadFile(APIHashFile)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// FlowOrder is the order GET .../login-flows lists the connector's flows in; the first is the default.
// QR code first (scanned in Telegram on the phone, as WhatsApp's), then the phone number and the code
// Telegram sends. The bot-token and manual flows are not offered.
var FlowOrder = []string{connector.LoginFlowIDQR, connector.LoginFlowIDPhone}

// CreateLimit is how many of the most recently active chats become chats at the login (the
// connector's default is 15). The rest come as soon as someone writes in them.
const CreateLimit = 100

// Network is Telegram as bridge local-telegram (type telegram, as Beeper names the bridge).
func Network() bridges.Network {
	return bridges.Network{
		Name: "telegram", BridgeID: "local-telegram", Type: "telegram", DisplayName: "Telegram", ChatNetwork: "Telegram",
		NewConnector: newConnector,
		// The chats come at the login, each chat's messages through the backfill queue after that.
		FirstSyncQuiet: 45 * time.Second,
		FirstSyncMax:   10 * time.Minute,
		// A reconnect as another account adds it and leaves the old one as it was (task #570).
		KeepOverridden: true,
		ChatKind:       chatKind,
	}
}

func chatKind(p *database.Portal) (string, int) {
	peer, _, topic, err := ids.ParsePortalID(p.ID)
	meta, _ := p.Metadata.(*connector.PortalMetadata)
	if err != nil || meta == nil {
		return "", 0
	}
	if peer == ids.PeerTypeChannel && topic == 0 && !meta.IsSuperGroup {
		return "channel", meta.ParticipantsCount
	}
	return "", meta.ParticipantsCount
}

// Connector is mautrix-telegram's connector with only the flows in FlowOrder and HACHI's own sign-in for them (login).
// Every other method (and every optional bridgev2 interface it implements) is the connector's own.
type Connector struct {
	*connector.TelegramConnector

	keys   []exchange.PublicKey   // a test's own server; none: Telegram's
	turn   chan struct{}          // held by the one add that runs
	adding atomic.Pointer[adding] // the account it is making
}

// GetLoginFlows lists the flows in FlowOrder, in that order, and no others.
func (c *Connector) GetLoginFlows() []bridgev2.LoginFlow {
	var out []bridgev2.LoginFlow
	for _, f := range c.TelegramConnector.GetLoginFlows() {
		if slices.Contains(FlowOrder, f.ID) {
			out = append(out, f)
		}
	}
	slices.SortStableFunc(out, func(a, b bridgev2.LoginFlow) int {
		return slices.Index(FlowOrder, a.ID) - slices.Index(FlowOrder, b.ID)
	})
	return out
}

// CreateLogin is HACHI's own sign-in; the flows that are not offered are refused.
func (c *Connector) CreateLogin(ctx context.Context, user *bridgev2.User, flowID string) (bridgev2.LoginProcess, error) {
	if !slices.Contains(FlowOrder, flowID) {
		return nil, bridgev2.ErrInvalidLoginFlowID
	}
	l := newLogin(c.Bridge.BackgroundCtx, flowID)
	l.dial = c.dial
	l.add = func(ctx context.Context, session connector.UserLoginSession, phone string) (*bridgev2.LoginStep, error) {
		return c.add(ctx, user, session, flowID, phone)
	}
	return l, nil
}

func newConnector() (bridgev2.NetworkConnector, error) {
	hash := APIHash()
	if hash == "" {
		return nil, ErrNoAPIHash
	}
	tc := &connector.TelegramConnector{}
	if err := bridges.DefaultConfig(tc); err != nil {
		return nil, err
	}
	cfg := &tc.Config
	cfg.APIID, cfg.APIHash = APIID, hash
	// How the session shows in Telegram's list of devices (Settings › Devices).
	cfg.DeviceInfo.DeviceModel = "HACHI"
	cfg.DeviceInfo.SystemVersion = "Cloud"
	// Animated stickers come as Lottie; internal/mediacache draws them, one way for WhatsApp's and Telegram's.
	cfg.AnimatedSticker.Target = "disable"
	cfg.Sync.CreateLimit = CreateLimit
	// A view-once picture is opened in Telegram only.
	cfg.DisableViewOnce = true
	// A deleted account has no name (the page has the word for it).
	cfg.DisplaynameTemplate = `{{if not .Deleted}}{{.FullName}}{{end}}`
	cfg.ProxyConfig.Type = "disabled"
	if err := cfg.PostProcess(); err != nil {
		return nil, err
	}
	return &Connector{TelegramConnector: tc, turn: make(chan struct{}, 1)}, nil
}

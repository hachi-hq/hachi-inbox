// Package messenger is the Messenger network: mautrix-meta's Facebook Messenger bridgev2 connector
// (pkg/connector, messagix), the same bridge as Instagram's.
package messenger

import (
	"context"
	"crypto/ecdsa"
	"crypto/x509"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"go.mau.fi/mautrix-meta/pkg/connector"
	"go.mau.fi/mautrix-meta/pkg/messagix/bloks"
	"go.mau.fi/mautrix-meta/pkg/messagix/table"
	"go.mau.fi/mautrix-meta/pkg/metaid"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"

	"github.com/hachi-hq/hachi-inbox/bridged/internal/bridges"
)

// FlowOrder is the order GET .../login-flows lists the connector's flows in; the first is the default.
// Messenger Android ("messenger-lite-android": the email or phone and password through Messenger's
// Android API, then a code from an authenticator app when the account has two-step verification)
// first, as Instagram's Native Android. The iOS API and the cookie flows stay available, not the default.
var FlowOrder = []string{connector.FlowIDMessengerLiteAndroid, connector.FlowIDMessengerLiteIOS, connector.FlowIDMessengerCookies, connector.FlowIDFacebookCookies}

// Network is Messenger as bridge local-messenger (type facebookgo, as Beeper names the bridge).
func Network() bridges.Network {
	return bridges.Network{
		Name: "messenger", BridgeID: "local-messenger", Type: "facebookgo", DisplayName: "Messenger", ChatNetwork: "Messenger",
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
		LoginError:     loginError,
		ChatKind:       chatKind,
	}
}

func chatKind(p *database.Portal) (string, int) {
	if meta, ok := p.Metadata.(*metaid.PortalMetadata); ok {
		switch meta.ThreadType {
		case table.COMMUNITY_BROADCAST_JOINED_THREAD, table.DISCOVERABLE_PUBLIC_BROADCAST_CHAT:
			return "channel", meta.MemberCount
		}
	}
	return "", 0
}

// Refused is what a sign-in shows when Facebook turns it down without saying why (mautrix-meta's
// FI.MAU.META_UNINFORMATIVE_ERROR, often right after the picture code). Facebook then usually asks the person
// "Is this you?" in its app; with the same phone at every try (loginDevice), approving it lets the next try in.
var Refused = errors.New("Facebook turned down this sign-in. If Facebook asks \u201cIs this you?\u201d in its app, tap \u201cYes, it\u2019s me\u201d, then connect Messenger again.")

// loginError puts Refused's words on Facebook's refusal without a reason, keeping its code and status.
func loginError(err error) error {
	var re bridgev2.RespError
	if errors.As(err, &re) && re.ErrCode == "FI.MAU.META_UNINFORMATIVE_ERROR" {
		re.Err = Refused.Error()
		return re
	}
	return err
}

// Connector is mautrix-meta's Messenger connector with its login flows in FlowOrder. Every other method
// (and every optional bridgev2 interface it implements) is the connector's own.
type Connector struct {
	*connector.MetaConnector
}

// Init is the connector's own, then it signs in as the same phone every time (loginDevice).
func (c *Connector) Init(br *bridgev2.Bridge) {
	c.MetaConnector.Init(br)
	d := &loginDevice{kv: br.DB.KV}
	c.MetaConnector.NativeLoginDevice = d.get
}

// deviceKey is where the bridge's key-value store keeps the phone Messenger sign-ins present themselves as.
const deviceKey database.Key = "hachi_messenger_login_device"

// loginDevice is the one phone this inbox's Messenger sign-ins present themselves as (device IDs and attestation
// key), made at the first sign-in and kept in the bridge's database. mautrix-meta makes up a new phone at every
// try, so Facebook treats each try as a new device and an approval of the last one ("Is this you?") never counts.
type loginDevice struct {
	kv *database.KVQuery
	mu sync.Mutex
}

type storedDevice struct {
	DeviceID       string `json:"device_id"`
	FamilyDeviceID string `json:"family_device_id"`
	AttestationKey string `json:"attestation_key"` // PKCS #8, base64
}

func (d *loginDevice) get(ctx context.Context) (*bloks.DeviceIdentity, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	raw, err := d.kv.GetWithError(ctx, deviceKey)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if raw != "" {
		if dev, err := decodeDevice(raw); err == nil {
			return dev, nil
		}
		// Unreadable: make a new one, as if there were none.
	}
	dev, err := bloks.NewDeviceIdentity()
	if err != nil {
		return nil, err
	}
	der, err := x509.MarshalPKCS8PrivateKey(dev.AttestationKey)
	if err != nil {
		return nil, err
	}
	out, err := json.Marshal(storedDevice{DeviceID: dev.DeviceID, FamilyDeviceID: dev.FamilyDeviceID, AttestationKey: base64.StdEncoding.EncodeToString(der)})
	if err != nil {
		return nil, err
	}
	if err = d.kv.SetWithError(ctx, deviceKey, string(out)); err != nil {
		return nil, err
	}
	return dev, nil
}

func decodeDevice(raw string) (*bloks.DeviceIdentity, error) {
	var sd storedDevice
	if err := json.Unmarshal([]byte(raw), &sd); err != nil {
		return nil, err
	}
	der, err := base64.StdEncoding.DecodeString(sd.AttestationKey)
	if err != nil {
		return nil, err
	}
	k, err := x509.ParsePKCS8PrivateKey(der)
	if err != nil {
		return nil, err
	}
	key, ok := k.(*ecdsa.PrivateKey)
	if !ok || sd.DeviceID == "" || sd.FamilyDeviceID == "" {
		return nil, fmt.Errorf("stored device is incomplete")
	}
	return &bloks.DeviceIdentity{DeviceID: sd.DeviceID, FamilyDeviceID: sd.FamilyDeviceID, AttestationKey: key}, nil
}

// GetLoginFlows lists the connector's flows in FlowOrder (any it adds later go after them).
func (c *Connector) GetLoginFlows() []bridgev2.LoginFlow {
	flows := c.MetaConnector.GetLoginFlows()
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
	mc := &connector.MetaConnector{}
	if err := bridges.DefaultConfig(mc); err != nil {
		return nil, err
	}
	cfg := &mc.Config
	// Messenger goes out through the inbox's own proxy when the host gives one (bridges.MetaProxy): the sign-in,
	// the connection, media and encrypted chats alike, so Facebook sees one home address. Otherwise straight.
	proxy, err := bridges.MetaProxy()
	if err != nil {
		return nil, err
	}
	cfg.Proxy, cfg.GetProxyFrom = proxy, ""
	cfg.ProxyMedia, cfg.ProxyE2EE, cfg.ProxyMessengerLite, cfg.ProxyOther = true, true, true, true
	// Most Messenger chats are end-to-end encrypted: ask for the secure storage PIN at the login (it can
	// be left empty) so their history comes in too, not only what arrives after.
	cfg.E2EEBackfill = true
	// Who has no name gets a blank here, which the store keeps as none: the page has its own word for that, in the reader's
	// language. Not "": mautrix-meta then asks Facebook for the name again at each message, receipt and typing of theirs.
	cfg.DisplaynameTemplate = `{{or .DisplayName .Username " "}}`
	// A view-once picture is opened in Messenger only.
	cfg.DisableViewOnce = true
	// The chat list beyond the inbox's first page, as Instagram's: 5 more pages, 2 s apart.
	cfg.ThreadBackfill.BatchCount = 5
	cfg.ThreadBackfill.BatchDelay = 2 * time.Second
	if err := cfg.PostProcess(); err != nil {
		return nil, err
	}
	return &Connector{MetaConnector: mc}, nil
}

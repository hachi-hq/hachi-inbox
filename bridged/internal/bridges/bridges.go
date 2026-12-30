// Package bridges runs one bridgev2 Bridge per network, each with its own database
// (<data>/net/<network>.db, shared by bridgev2 and the network library) and its own localmatrix.
package bridges

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/rs/zerolog"
	"go.mau.fi/util/dbutil"
	_ "go.mau.fi/util/dbutil/litestream"
	"gopkg.in/yaml.v3"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/bridgeconfig"
	"maunium.net/go/mautrix/bridgev2/commands"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/bridgev2/status"
	"maunium.net/go/mautrix/event"

	"github.com/hachi-hq/hachi-inbox/bridged/internal/ids"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/localmatrix"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/store"
)

// Network describes one chat network hachi-bridged can run.
type Network struct {
	// Name is what --networks takes and names the database ("whatsapp").
	Name string
	// BridgeID is the Beeper bridge ID ("local-whatsapp").
	BridgeID string
	// Type is the Beeper bridge type ("whatsapp").
	Type string
	// DisplayName is the bridge's name in Beeper's bridge list ("WhatsApp").
	DisplayName string
	// ChatNetwork is the `network` field of chats and accounts ("WhatsApp").
	ChatNetwork string
	// NewConnector makes the connector with its settings filled in.
	NewConnector func() (bridgev2.NetworkConnector, error)
	// A login's first sync is over once it is CONNECTED and nothing new arrived for
	// FirstSyncQuiet, or FirstSyncMax after it connected. Whatever its state, it stops holding
	// readiness back FirstSyncMax after it was first seen (accounts.LoginReady).
	FirstSyncQuiet time.Duration
	FirstSyncMax   time.Duration
	// MetaProxy: the network goes out through the inbox's proxy (MetaProxyEnv). When that moves to its backup
	// address, a login that does not come back by itself is connected again (app.afterMoves).
	MetaProxy bool
	// HistoryUnread (optional) is the network's own unread count of a chat's history (see
	// localmatrix.Hooks.HistoryUnread).
	HistoryUnread func(ctx context.Context, conn bridgev2.NetworkConnector, portal networkid.PortalKey) (count int, markedUnread, ok bool)
	// ChatKind (optional) is what a chat is and how many people it has (see localmatrix.Hooks.ChatKind).
	ChatKind func(p *database.Portal) (kind string, members int)
	// RetrySubmit (optional) says a step's submit error is one the network answers on a second, same
	// submit (Instagram's first sign-in from a new device): the login sends the same fields once more.
	RetrySubmit func(stepID string, err error) bool
	// LoginError (optional) says what a sign-in error means where the connector's own words do not: it returns the
	// error to show (a bridgev2.RespError, wrapping the original), or err itself.
	LoginError func(err error) error
	// KeepOverridden: a reconnect that came back as another account adds it and leaves the old one as it was. Without it
	// the old one is logged out (as bridgev2's provisioning API does). WhatsApp (task #566).
	KeepOverridden bool
	// LoginHTTP (optional) is where a sign-in's own requests to the network go instead of straight from this
	// machine (bridgev2.LoginStartParams.HTTP), or nil for straight. It is asked at each sign-in start, with the
	// bridge's data directory. After the sign-in, the login's requests go straight again.
	LoginHTTP func(dataDir string) bridgev2.FingerprintingRoundTripper
	// ClientHTTPHosts (optional): a sign-in started by an app that can run its requests (login-sessions
	// clientHTTP, the iPhone app) sends its https requests to these hosts and their subdomains out through
	// the app, on the phone's network (login.clienthttp.go), for a network that turns away sign-ins from
	// servers' addresses (X's Cloudflare). Its other requests go to LoginHTTP, or DirectHTTP, or straight.
	ClientHTTPHosts []string
	// LoginDebugKeep (optional): the connector's own debug messages a sign-in logs while it runs (only then, only
	// these), for a connector whose sign-in says where it is only at debug level (mautrix-meta's Bloks steps). A
	// list of known messages, not all of debug: the connector's other debug lines carry response bodies.
	LoginDebugKeep []string
	// DirectHTTP (optional) is the transport for such a sign-in's other requests when LoginHTTP gives none:
	// the connector's own, when it is not Go's default.
	DirectHTTP func() http.RoundTripper
	// MessageRequests: the network's connector says which chats are message requests (someone else started the chat and
	// the owner has not accepted it), and accepts one before a reply goes (bridgev2's portal.MessageRequest): the chats
	// show it (isMessageRequest). X only for now (task #371).
	MessageRequests bool
	// ConfirmsUnknownSends: the connector never resends a send the network did not confirm. It waits for the
	// network's own echo of that send (matched by its request ID), reports an uncertain echo timeout when none comes
	// (UNKNOWN_OUTCOME), and a success when the echo does, even after that timeout or a restart: that success may
	// mark an UNKNOWN_OUTCOME send sent. X only (task #544).
	ConfirmsUnknownSends bool
	// AllHistory: every message of every chat comes, not the newest 1,000 or so: the network's history is on this computer
	// already (iMessage).
	AllHistory bool
	// NoReactions, NoReplies: the network has no way to react to a message, or to answer one message, from here
	// (iMessage without its helper program, hachi-messages). The API refuses them before anything is shown as done.
	NoReactions bool
	NoReplies   bool
	// ReelStream (optional) is the playable video link of a message sharing a reel (or a video post), looked
	// up on the network with the login's own session, nothing downloaded: Instagram's CDN, signed and
	// expiring. `content` is the message's stored Matrix content. ErrNotAReel when it shares no video.
	ReelStream func(ctx context.Context, login *bridgev2.UserLogin, msg *database.Message, content json.RawMessage) (*Stream, error)
}

// Actor is a connector of a network where what the owner does to a message is done, and checked, before it is shown (iMessage:
// Messages' window does it). The network's own echo then shows it. An error is a *Refused, an *Unsure or a fault.
type Actor interface {
	// React puts the owner's reaction on a message, or takes it off.
	React(ctx context.Context, login *bridgev2.UserLogin, m *database.Message, emoji string, on bool) error
	Edit(ctx context.Context, login *bridgev2.UserLogin, m *database.Message, text string) error
	Unsend(ctx context.Context, login *bridgev2.UserLogin, m *database.Message) error
	// Delete takes a message away for the owner only.
	Delete(ctx context.Context, login *bridgev2.UserLogin, m *database.Message) error
	// NewChat sends a first message to people by phone number or email, and gives the chat's ID.
	NewChat(ctx context.Context, login *bridgev2.UserLogin, people []string, text string) (networkid.PortalID, error)
	// MarkUnread marks a chat unread on the network too, in the background.
	MarkUnread(ctx context.Context, login *bridgev2.UserLogin, chat networkid.PortalID)
	// FetchFile gets a message's file that the network keeps elsewhere, so that it can be shown (iCloud's). Done already: nil.
	FetchFile(ctx context.Context, login *bridgev2.UserLogin, m *database.Message) error
}

// Refused: it was not done, and why, in words for the owner.
type Refused struct{ Message string }

func (e *Refused) Error() string { return e.Message }

// Unsure: it may or may not have been done.
type Unsure struct{ Message string }

func (e *Unsure) Error() string { return e.Message }

// Stream is a video's playable link on the network's CDN, for the owner's phone or page to play straight from
// there (ReelStream). ExpiresAt is when the link stops working (zero: not known).
type Stream struct {
	URL       string
	MimeType  string
	Width     int
	Height    int
	ExpiresAt time.Time
}

// ErrNotAReel: the message shares no video to play (a picture post, a link that is not a reel).
var ErrNotAReel = errors.New("not a reel")

// DefaultConfig loads a connector's example config as its settings (what a fresh config file
// generated by the bridge would hold).
func DefaultConfig(c bridgev2.NetworkConnector) error {
	example, data, _ := c.GetConfig()
	if data == nil || example == "" {
		return nil
	}
	if err := yaml.Unmarshal([]byte(example), data); err != nil {
		return fmt.Errorf("default network config: %w", err)
	}
	return nil
}

// BridgeConfig is the same for every network: one local user who may do everything, split
// portals (every chat belongs to exactly one login, so to one account), no spaces, tags and mutes
// taken from the network whenever its word changes (store.SetInboxFromNetwork), and chats removed when an account is removed by the owner.
func BridgeConfig() *bridgeconfig.BridgeConfig {
	del := bridgeconfig.CleanupOnLogout{Private: bridgeconfig.CleanupActionDelete, Relayed: bridgeconfig.CleanupActionDelete,
		SharedNoUsers: bridgeconfig.CleanupActionDelete, SharedHasUsers: bridgeconfig.CleanupActionDelete}
	keep := bridgeconfig.CleanupOnLogout{Private: bridgeconfig.CleanupActionNothing, Relayed: bridgeconfig.CleanupActionNothing,
		SharedNoUsers: bridgeconfig.CleanupActionNothing, SharedHasUsers: bridgeconfig.CleanupActionNothing}
	return &bridgeconfig.BridgeConfig{
		// Connectors register chat commands on the bridge bot; no message HACHI sends starts with NUL.
		CommandPrefix:                 "\x00hachi",
		PrivateChatPortalMeta:         true,
		SplitPortals:                  true,
		BridgeStatusNotices:           "none",
		UnknownErrorMaxAutoReconnects: 10,
		OnlyBridgeTags:                []event.RoomTag{event.RoomTagFavourite, event.RoomTagLowPriority},
		DeduplicateMatrixMessages:     true,
		// 0: portal events are handled in the caller's goroutine, in order. QueueMatrixEvent then
		// returns after the network answered, which the send path relies on.
		PortalEventBuffer:     0,
		KickMatrixUsers:       false,
		PhoneNumbersInProfile: true,
		CleanupOnLogout:       bridgeconfig.CleanupOnLogouts{Enabled: true, Manual: del, BadCredentials: keep},
		Permissions: bridgeconfig.PermissionConfig{
			"*": &bridgeconfig.Permissions{SendEvents: true, Login: true, DoublePuppet: true, Admin: true},
		},
		Backfill: bridgeconfig.BackfillConfig{
			Enabled: true, MaxInitialMessages: 100, MaxCatchupMessages: 500, UnreadHoursThreshold: 720,
			// Older history in the background, as Beeper's bridges do: a chat's first backfill is only what came first
			// (often one message per chat from WhatsApp's first payload). 10 batches of 100 = up to 1,000 per chat;
			// WhatsApp reads them from the history it already received, so the delay between batches can be short.
			Queue: bridgeconfig.BackfillQueueConfig{Enabled: true, BatchSize: 100, BatchDelay: 2, MaxBatches: 10},
		},
	}
}

// Hooks are what a running bridge reports up.
type Hooks struct {
	BridgeState   func(b *Bridge, state *status.BridgeState)
	MessageStatus func(b *Bridge, st *bridgev2.MessageStatus, info *bridgev2.MessageStatusEventInfo)
}

// Bridge is one running network.
type Bridge struct {
	Net       Network
	Connector bridgev2.NetworkConnector
	BR        *bridgev2.Bridge
	Matrix    *localmatrix.Matrix
	Store     *store.Store
	Log       zerolog.Logger
	// DataDir is hachi-bridged's data directory.
	DataDir string
	// ClearLeftovers: at the start, delete what removed accounts left on a network without an account (off: only where
	// one was removed since the last start, and the rest is counted, CountLeftovers).
	ClearLeftovers bool

	db       *dbutil.Database
	activity sync.Map // login ID -> time.Time of the last write into its rooms
}

// Open prepares a network's bridge (no network connection yet; see Start).
func Open(net Network, dataDir string, st *store.Store, log zerolog.Logger, hooks Hooks) (*Bridge, error) {
	log = log.With().Str("network", net.Name).Logger()
	conn, err := net.NewConnector()
	if err != nil {
		return nil, err
	}
	netDir, cacheDir := filepath.Join(dataDir, "net"), filepath.Join(dataDir, "cache")
	for _, d := range []string{netDir, cacheDir} {
		if err = os.MkdirAll(d, 0o700); err != nil {
			return nil, err
		}
	}
	// _secure_delete: the names of a removed account's people are overwritten in the file, as in store.db (task #626).
	db, err := dbutil.NewWithDialect("file:"+filepath.Join(netDir, net.Name+".db")+"?_txlock=immediate&_secure_delete=on", "sqlite3-fk-wal")
	if err != nil {
		return nil, err
	}
	db.Log = dbutil.ZeroLogger(log.With().Str("db", net.Name).Logger())
	b := &Bridge{Net: net, Connector: conn, Store: st, Log: log, DataDir: dataDir, db: db}
	b.Matrix = localmatrix.New(net.BridgeID, net.Name, st, cacheDir, localmatrix.Hooks{
		BridgeState: func(ctx context.Context, state *status.BridgeState) {
			if hooks.BridgeState != nil {
				hooks.BridgeState(b, state)
			}
		},
		MessageStatus: func(ctx context.Context, s *bridgev2.MessageStatus, info *bridgev2.MessageStatusEventInfo) {
			if hooks.MessageStatus != nil {
				hooks.MessageStatus(b, s, info)
			}
		},
		Activity: func(receiver string) { b.activity.Store(receiver, time.Now()) },
		ChatKind: net.ChatKind,
	})
	b.Matrix.MessageRequests = net.MessageRequests
	if net.HistoryUnread != nil {
		b.Matrix.Hooks.HistoryUnread = func(ctx context.Context, portal networkid.PortalKey) (int, bool, bool) {
			return net.HistoryUnread(ctx, conn, portal)
		}
	}
	cfg := BridgeConfig()
	if net.AllHistory {
		cfg.Backfill.Queue.BatchSize, cfg.Backfill.Queue.BatchDelay, cfg.Backfill.Queue.MaxBatches = 2000, 1, -1
	}
	b.BR = bridgev2.NewBridge(networkid.BridgeID(net.BridgeID), db, log, cfg, b.Matrix, conn,
		func(br *bridgev2.Bridge) bridgev2.CommandProcessor { return commands.NewProcessor(br) })
	return b, nil
}

// Start upgrades the database and connects every saved login. As bridgev2's own Start, with what removed accounts left
// cleared in between: bridgev2 has nobody in memory yet, and nothing writes.
func (b *Bridge) Start(ctx context.Context) error {
	ctx = b.BR.Log.WithContext(ctx)
	if err := b.BR.StartConnectors(ctx); err != nil {
		return err
	}
	b.BeforeLogins(ctx)
	if err := b.BR.StartLogins(ctx); err != nil {
		return err
	}
	go b.BR.PostStart(ctx)
	return nil
}

// Stop disconnects and closes the database.
func (b *Bridge) Stop() {
	b.BR.StopWithTimeout(5 * time.Second)
	_ = b.db.Close()
}

// User is the local owner as this bridge knows them.
func (b *Bridge) User(ctx context.Context) (*bridgev2.User, error) {
	return b.BR.GetUserByMXID(ctx, localmatrix.Me)
}

// Logins are the owner's logins on this network.
func (b *Bridge) Logins(ctx context.Context) []*bridgev2.UserLogin {
	u, err := b.User(ctx)
	if err != nil || u == nil {
		return nil
	}
	return u.GetUserLogins()
}

// Login finds a login by ID (nil when unknown).
func (b *Bridge) Login(loginID string) *bridgev2.UserLogin {
	return b.BR.GetCachedUserLoginByID(networkid.UserLoginID(loginID))
}

// AccountID is the Beeper account ID of a login.
func (b *Bridge) AccountID(loginID string) string { return ids.Account(b.Net.BridgeID, loginID) }

// LastActivity is when the login's rooms were last written to (zero when never since start).
func (b *Bridge) LastActivity(loginID string) time.Time {
	if v, ok := b.activity.Load(loginID); ok {
		return v.(time.Time)
	}
	return time.Time{}
}

// RemoteUser is the owner's own ghost MXID on this login. Connectors that do not say who the
// owner is (WhatsApp) use the owner's network user ID as the login ID, so that is the guess.
func (b *Bridge) RemoteUser(login *bridgev2.UserLogin) string {
	if c, ok := login.Client.(bridgev2.NetworkAPIWithUserID); ok {
		if uid := c.GetUserID(); uid != "" {
			return string(b.Matrix.FormatGhostMXID(uid))
		}
	}
	return string(b.Matrix.FormatGhostMXID(networkid.UserID(login.ID)))
}

// MetaLoginDebugKeep: mautrix-meta's (v0.2610) debug messages of a Messenger or Instagram sign-in that say where it
// is: the Bloks screens and states, the RPCs, dialogs (title and text), checkpoints, the field ids asked for, errors.
// Each was read: none carries what was typed, a token or a response body ("Logging redacted Bloks response" and
// "Request successful", with its URL, stay out).
var MetaLoginDebugKeep = []string{
	"Starting Messenger Lite login flow",
	"Making Bloks request",
	"Invoking RPC from Bloks",
	"Displaying new screen from Bloks",
	"Displaying native Bloks dialog",
	"Popping native Bloks screen",
	"Returning to previous Bloks screen",
	"Redirected explicitly back to same page",
	"Transitioned login step",
	"Executing login step",
	"Requesting user input",
	"Handling login response from Bloks",
	"Classified two-step verification entrypoint",
	"Got intra-screen error, remaining in current state",
	"Got error from username/password submission",
	"Got error from OTP code submission",
	"Got error from no-op captcha on_mount script",
	"Retrying code submission with guard flags cleared",
	"Instagram requested the logged-in reset password screen",
	"Exchanging login access token for session cookies",
	"Exchanged access token for session cookies",
	"Logging in with cookies",
}

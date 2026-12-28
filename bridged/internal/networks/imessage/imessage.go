// Package imessage is iMessage (with the SMS and RCS chats Messages has) on the owner's own Mac. It is not a client of
// Apple's servers: it reads the database Messages keeps on this Mac and asks Messages to send, so there is no sign-in,
// no Apple Account password and nothing new on the owner's account.
//
//   - Reading needs Full Disk Access for the program that started this one (Hachi Inbox). Contacts' names come with it.
//   - Sending needs macOS's one question, "Hachi Inbox wants to control Messages", at the first message.
//   - Answering one message, reacting, editing, unsending, marking read and fetching a file from iCloud go through
//     hachi-messages (helper.go), which drives Messages itself and needs the owner's permission to control it.
//
// The owner turns it on in the Mac app, which writes MarkerFile; the account then connects by itself as soon as the
// database can be read. Removing the account in Hachi removes the file.
package imessage

import (
	"context"
	"os"
	"os/user"
	"path/filepath"
	"sync"
	"time"

	"github.com/rs/zerolog"
	"go.mau.fi/util/configupgrade"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/bridgev2/status"

	"github.com/hachi-hq/hachi-inbox/bridged/internal/bridges"
)

// Name is the network's name (bridge local-imessage).
const Name = "imessage"

// MarkerFile, in the data directory, says the owner turned iMessage on (the Mac app writes it).
const MarkerFile = "imessage-on"

// NamesFile is the owner's Contacts as Hachi Inbox read them, when macOS keeps their databases closed.
const NamesFile = "imessage-names.json"

// DatabaseEnv names Messages' database when it is not the owner's own (tests).
const DatabaseEnv = "HACHI_MESSAGES_DB"

// loginID is the one account: the Mac's Messages. Never an address, which can change (chats are kept under it).
const loginID = networkid.UserLoginID("mac")

// selfID is the owner in every chat.
const selfID = networkid.UserID("me")

// noAccess is what the account says when macOS does not let us read.
const noAccess = "Turn on Full Disk Access for Hachi Inbox on your Mac (System Settings > Privacy & Security)"

// bootGrace: for a minute or so after a Mac starts, macOS 27 refuses reads it allows, and Hachi Inbox starts with the Mac.
const bootGrace = 2 * time.Minute

// Supported: this computer has Messages (or a test says where its database is).
func Supported() bool { return supported() || os.Getenv(DatabaseEnv) != "" }

// databasePath is the owner's chat.db. Not from $HOME: the Mac app gives the inbox a home folder of its own.
func databasePath() string {
	if p := os.Getenv(DatabaseEnv); p != "" {
		return p
	}
	if u, err := user.Current(); err == nil && u.HomeDir != "" {
		return filepath.Join(u.HomeDir, "Library", "Messages", "chat.db")
	}
	return ""
}

// Network is iMessage for an inbox with this data directory.
func Network(dataDir string) bridges.Network {
	path := databasePath()
	home := filepath.Dir(filepath.Dir(filepath.Dir(path)))
	return network(&Connector{hands: newHelper(filepath.Join(dataDir, "hachi-messages"), home), path: path, contacts: filepath.Join(home, "Library", "Application Support", "AddressBook"),
		marker: filepath.Join(dataDir, MarkerFile), mac: realMac{home}, every: pollEvery, retry: 2 * time.Second, grace: bootGrace, waits: realWaits})
}

func network(c *Connector) bridges.Network {
	return bridges.Network{
		Name: Name, BridgeID: "local-imessage", Type: "imessage", DisplayName: "iMessage", ChatNetwork: "iMessage",
		NewConnector: func() (bridgev2.NetworkConnector, error) { return c, nil },
		// Everything is on this disk already: the first sync is seconds.
		FirstSyncQuiet: 3 * time.Second,
		FirstSyncMax:   3 * time.Minute,
		HistoryUnread:  historyUnread,
		// A send Messages did not confirm may have gone: it is said to be unknown, and never sent again by itself.
		ConfirmsUnknownSends: true,
		AllHistory:           true,
		NoReactions:          c.hands == nil,
		NoReplies:            c.hands == nil,
	}
}

// waits are how long things are waited for (shorter in tests).
type waits struct{ look, words, confirm, unsure, slow, fetch time.Duration }

var realWaits = waits{look: lookEvery, words: wordsFor, confirm: confirmFor, unsure: unsureFor, slow: slowAfter, fetch: fetchFor}

// Connector is the network. It has at most one login.
type Connector struct {
	br       *bridgev2.Bridge
	path     string // Messages' chat.db
	contacts string // the owner's Contacts folder
	marker   string
	mac      mac
	hands    hands         // hachi-messages; nil where this computer has none
	every    time.Duration // how often the database is asked whether it changed
	retry    time.Duration // how often a missing permission is tried again
	grace    time.Duration // how long after a start a refused read is not yet said to the owner
	waits    waits
	direct   bool

	mu    sync.Mutex
	db    *messagesDB       // open while connected
	marks map[string]string // chats being marked read or unread in Messages, and which
}

var (
	_ bridgev2.NetworkConnector      = (*Connector)(nil)
	_ bridgev2.DirectMediableNetwork = (*Connector)(nil)
)

func (c *Connector) Init(br *bridgev2.Bridge) { c.br = br }

// Start never fails: an error here would stop the owner's other chat apps too. It waits, in the background, for the
// owner to turn iMessage on.
func (c *Connector) Start(ctx context.Context) error {
	go c.signInWhenOn(c.br.BackgroundCtx)
	return nil
}

func (c *Connector) on() bool {
	st, err := os.Stat(c.marker)
	return err == nil && st.Mode().IsRegular()
}

// signInWhenOn adds the account once the owner turned iMessage on and macOS lets us read; for as long as the bridge runs,
// since the owner can remove it and turn it on again.
func (c *Connector) signInWhenOn(ctx context.Context) {
	log := c.br.Log.With().Str("action", "imessage sign-in").Logger()
	said := ""
	for {
		// Asked of the database: at a start the bridge has not loaded its accounts yet, and a new sign-in forgets where the
		// last run stopped (addLogin).
		had, err := c.br.GetExistingUserLoginByID(ctx, loginID)
		if c.on() && had == nil {
			if err == nil {
				err = c.signIn(log.WithContext(ctx))
			}
			if err != nil && err.Error() != said {
				said = err.Error()
				log.Info().Err(err).Msg("iMessage is on but cannot be read yet")
			} else if err == nil {
				said = ""
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(c.retry):
		}
	}
}

func (c *Connector) signIn(ctx context.Context) error {
	db, err := openMessages(ctx, c.path)
	if err != nil {
		return err
	}
	owner := db.owner(ctx)
	db.close()
	u, err := c.br.GetUserByMXID(ctx, "@me:hachi.local")
	if err != nil {
		return err
	}
	_, err = c.addLogin(ctx, u, owner)
	return err
}

func (c *Connector) addLogin(ctx context.Context, u *bridgev2.User, owner string) (*bridgev2.UserLogin, error) {
	profile := status.RemoteProfile{Name: owner}
	for _, i := range identifiers(owner) {
		if i[0] == 't' {
			profile.Phone = owner
		} else {
			profile.Email = owner
		}
	}
	// Chats are read afresh: what an earlier account had seen is gone with it.
	c.br.DB.KV.Set(ctx, stateKey, "")
	ul, err := u.NewLogin(ctx, &database.UserLogin{ID: loginID, RemoteName: owner, RemoteProfile: profile}, &bridgev2.NewLoginParams{DeleteOnConflict: true})
	if err != nil {
		return nil, err
	}
	go ul.Client.Connect(ul.Log.WithContext(c.br.BackgroundCtx))
	return ul, nil
}

func (c *Connector) GetName() bridgev2.BridgeName {
	return bridgev2.BridgeName{DisplayName: "iMessage", NetworkURL: "https://support.apple.com/messages", NetworkID: Name, BeeperBridgeType: Name, DefaultCommandPrefix: "!" + Name}
}

func (c *Connector) GetDBMetaTypes() database.MetaTypes { return database.MetaTypes{} }
func (c *Connector) GetCapabilities() *bridgev2.NetworkGeneralCapabilities {
	return &bridgev2.NetworkGeneralCapabilities{}
}
func (c *Connector) GetConfig() (string, any, configupgrade.Upgrader) {
	return "", nil, configupgrade.NoopUpgrader
}
func (c *Connector) GetBridgeInfoVersion() (int, int) { return 1, 1 }

func (c *Connector) LoadUserLogin(ctx context.Context, login *bridgev2.UserLogin) error {
	login.Client = &Client{c: c, login: login, sending: map[string]int{}}
	return nil
}

// No sign-in runs from the page: the Mac app turns iMessage on.
func (c *Connector) GetLoginFlows() []bridgev2.LoginFlow { return nil }
func (c *Connector) CreateLogin(context.Context, *bridgev2.User, string) (bridgev2.LoginProcess, error) {
	return nil, bridgev2.ErrInvalidLoginFlowID
}

func (c *Connector) messages() *messagesDB {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.db
}

func (c *Connector) setMessages(db *messagesDB) {
	c.mu.Lock()
	c.db = db
	c.mu.Unlock()
}

// historyUnread is how many messages of a chat the owner has not read in Messages.
func historyUnread(ctx context.Context, conn bridgev2.NetworkConnector, portal networkid.PortalKey) (int, bool, bool) {
	c, ok := conn.(*Connector)
	if !ok {
		return 0, false, false
	}
	db := c.messages()
	if db == nil {
		return 0, false, false
	}
	n, err := db.unreadIn(ctx, string(portal.ID))
	if err != nil {
		zerolog.Ctx(ctx).Err(err).Msg("Failed to count a chat's unread messages")
		return 0, false, false
	}
	return n, false, true
}

func (c *Connector) namesFile() string { return filepath.Join(filepath.Dir(c.marker), NamesFile) }

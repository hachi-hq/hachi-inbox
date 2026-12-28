// Package fakenet is a scripted chat network for tests: a bridgev2 NetworkConnector whose
// "server" is this process. Tests (and the /_test routes of a -tags testcontrol build) create
// chats, make people write, and read back what was sent to the network. Login flows: "qr" (a
// display_and_wait QR step that completes when the test says the phone scanned it) and
// "password" (username + password, accepts "hunter2").
package fakenet

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"go.mau.fi/util/configupgrade"
	"maunium.net/go/mautrix"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/bridgev2/simplevent"
	"maunium.net/go/mautrix/bridgev2/status"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"
	"maunium.net/go/mautrix/mediaproxy"

	"github.com/hachi-hq/hachi-inbox/bridged/internal/bridges"
)

// Password is the one password the password flow accepts.
const Password = "hunter2"

// Network is fakenet's registry entry (bridge local-fakenet).
func Network(c *Connector) bridges.Network {
	return bridges.Network{
		Name: c.name, BridgeID: "local-" + c.name, Type: c.name, DisplayName: c.display, ChatNetwork: c.display,
		NewConnector:   func() (bridgev2.NetworkConnector, error) { return c, nil },
		FirstSyncQuiet: 0, FirstSyncMax: 0,
		ReelStream: c.reelStream,
	}
}

// reelStream plays a share (Incoming.Share) of a /reel/ link from a link on Instagram's CDN, an hour long, as
// Instagram's media info gives one; a "/gone/" one is refused; any other message shares no reel.
func (c *Connector) reelStream(ctx context.Context, login *bridgev2.UserLogin, msg *database.Message, content json.RawMessage) (*bridges.Stream, error) {
	c.mu.Lock()
	c.reelLookups++
	c.mu.Unlock()
	var x struct {
		ExternalURL string `json:"external_url"`
	}
	_ = json.Unmarshal(content, &x)
	switch {
	case strings.Contains(x.ExternalURL, "/gone/"):
		return nil, errors.New("media no longer available")
	case !strings.Contains(x.ExternalURL, "/reel/"):
		return nil, bridges.ErrNotAReel
	}
	exp := time.Now().Add(time.Hour).Truncate(time.Second)
	return &bridges.Stream{URL: fmt.Sprintf("https://scontent-sea1-1.cdninstagram.com/v/t50/%s.mp4?oe=%X", msg.ID, exp.Unix()), MimeType: "video/mp4", Width: 720, Height: 1280, ExpiresAt: exp}, nil
}

// ReelLookups counts the reels' links the bridge asked the network for (reelStream).
func (c *Connector) ReelLookups() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.reelLookups
}

type Participant struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// Chat is a conversation on the fake network.
type Chat struct {
	ID           string
	LoginID      string
	Title        string
	Group        bool
	Participants []Participant
	// MessageRequest: someone else started it and the owner has not accepted it (SetMessageRequest; a reply accepts it).
	MessageRequest bool `json:",omitempty"`
}

// Sent is a message the bridge sent to the network.
type Sent struct {
	ChatID     string `json:"chatID"`
	PortalID   string `json:"portalID"`
	EventID    string `json:"eventID"`
	NetworkID  string `json:"networkID"`
	Text       string `json:"text"`
	ReplyTo    string `json:"replyTo,omitempty"`
	Attachment *struct {
		URL  string `json:"url"`
		Name string `json:"name"`
		Mime string `json:"mime"`
	} `json:"attachment,omitempty"`
	TS int64 `json:"ts"`
}

// SentReaction is a reaction (or its removal) sent to the network.
type SentReaction struct {
	ChatID    string `json:"chatID"`
	MessageID string `json:"messageID"`
	Key       string `json:"key"`
	Removed   bool   `json:"removed"`
}

// SentReceipt is a read receipt sent to the network.
type SentReceipt struct {
	ChatID    string `json:"chatID"`
	MessageID string `json:"messageID"`
}

// SentLog is everything the bridge sent.
type SentLog struct {
	Messages     []Sent         `json:"messages"`
	Reactions    []SentReaction `json:"reactions"`
	ReadReceipts []SentReceipt  `json:"readReceipts"`
	// Accepted: the chats (network IDs) whose message request the bridge accepted.
	Accepted []string `json:"accepted,omitempty"`
}

type Connector struct {
	Bridge *bridgev2.Bridge

	// name and display: "fakenet" and "FakeNet", or another network built on this one (NewNamed: the Demo app).
	name, display string
	// onSent (SetOnSent) hears each message the bridge sent; afterStart (SetAfterStart) runs once Start is done.
	onSent     func(Sent)
	afterStart func()

	mu       sync.Mutex
	chats    map[string]*Chat // by network chat ID
	sent     SentLog
	n        int
	resolves int
	// direct: media given by reference (SetUseDirectMedia), kept here by media ID until Download asks;
	// downloads counts those asks.
	direct    bool
	media     map[string]fakeMedia
	downloads int
	// reelLookups counts reelStream calls.
	reelLookups int
	// By login ID: how many times it was connected (Connects), and whether its live connection is down (SetDown).
	connects map[string]int
	down     map[string]bool
}

type fakeMedia struct {
	data  []byte
	mime  string
	login networkid.UserLoginID
}

// SetUseDirectMedia: attachments that come from now on are given by reference (bridgev2's direct media).
func (c *Connector) SetUseDirectMedia() {
	c.mu.Lock()
	c.direct = true
	c.mu.Unlock()
}

// Download gives a media by reference, as the network still has it (MNotFound once ForgetMedia took it away).
func (c *Connector) Download(ctx context.Context, mediaID networkid.MediaID, params map[string]string) (mediaproxy.GetMediaResponse, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.downloads++
	m, ok := c.media[string(mediaID)]
	if !ok {
		return nil, mautrix.MNotFound.WithMessage("Media is no longer available")
	}
	// As the real networks: the media is fetched with its account's session, refused once it is gone.
	if c.Bridge != nil && c.Bridge.GetCachedUserLoginByID(m.login) == nil {
		return nil, fmt.Errorf("%w: user login %s not found", bridgev2.ErrNotLoggedIn, m.login)
	}
	return &mediaproxy.GetMediaResponseData{Reader: io.NopCloser(bytes.NewReader(m.data)), ContentType: m.mime, ContentLength: int64(len(m.data))}, nil
}

// Downloads counts the media the bridge asked the network for by reference.
func (c *Connector) Downloads() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.downloads
}

// ForgetMedia is the network no longer having any of the media it gave by reference.
func (c *Connector) ForgetMedia() {
	c.mu.Lock()
	c.media = nil
	c.mu.Unlock()
}

// keepMedia holds an attachment for Download; its ID.
func (c *Connector) keepMedia(data []byte, mime string, login networkid.UserLoginID) networkid.MediaID {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.n++
	id := fmt.Sprintf("media-%d", c.n)
	if c.media == nil {
		c.media = map[string]fakeMedia{}
	}
	c.media[id] = fakeMedia{data, mime, login}
	return networkid.MediaID(id)
}

func (c *Connector) isDirect() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.direct
}

// Resolves counts the media the bridge asked the network for (ResolveMedia).
func (c *Connector) Resolves() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.resolves
}

var (
	_ bridgev2.NetworkConnector = (*Connector)(nil)
	_ bridgev2.NetworkAPI       = (*Client)(nil)
)

func New() *Connector { return NewNamed("fakenet", "FakeNet") }

// NewNamed is the scripted network under another name (the --networks name, bridge local-<name>) and display
// name: the Demo chat app (internal/demo) is one.
func NewNamed(name, display string) *Connector {
	return &Connector{chats: map[string]*Chat{}, name: name, display: display, connects: map[string]int{}, down: map[string]bool{}}
}

// SetOnSent: f hears each message the bridge sends to the network, after it is recorded (not under the lock).
func (c *Connector) SetOnSent(f func(Sent)) { c.onSent = f }

// SetAfterStart: f runs, in its own goroutine, after Start loaded the network's world.
func (c *Connector) SetAfterStart(f func()) { c.afterStart = f }

// LogIn signs the owner in to the network as loginID (name shown), as the password flow would, without one.
func (c *Connector) LogIn(ctx context.Context, loginID, name string) error {
	if c.Bridge == nil {
		return errors.New(c.name + " is not running")
	}
	u, err := c.Bridge.GetUserByMXID(ctx, "@me:hachi.local")
	if err != nil {
		return err
	}
	_, err = c.complete(ctx, u, loginID, name)
	return err
}

// LoggedIn: the owner has a login on the network.
func (c *Connector) LoggedIn() bool {
	_, err := c.login("")
	return err == nil
}

func (c *Connector) Init(br *bridgev2.Bridge) { c.Bridge = br }

// Start loads the fake world from the bridge database (<data>/net/fakenet.db): a restart on the
// same data keeps its chats, and new network IDs never reuse old ones.
func (c *Connector) Start(ctx context.Context) error {
	db := c.Bridge.DB.Database
	for _, q := range []string{
		`CREATE TABLE IF NOT EXISTS fakenet_chat (id TEXT PRIMARY KEY, data TEXT NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS fakenet_counter (id INTEGER PRIMARY KEY CHECK (id = 1), n INTEGER NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS fakenet_sent (id INTEGER PRIMARY KEY CHECK (id = 1), data TEXT NOT NULL)`,
	} {
		if _, err := db.Exec(ctx, q); err != nil {
			return fmt.Errorf("fakenet tables: %w", err)
		}
	}
	rows, err := db.Query(ctx, `SELECT data FROM fakenet_chat`)
	if err != nil {
		return err
	}
	defer rows.Close()
	c.mu.Lock()
	defer c.mu.Unlock()
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return err
		}
		var ch Chat
		if json.Unmarshal([]byte(raw), &ch) == nil && ch.ID != "" {
			c.chats[ch.ID] = &ch
		}
	}
	_ = db.QueryRow(ctx, `SELECT n FROM fakenet_counter WHERE id = 1`).Scan(&c.n)
	var sent string
	if db.QueryRow(ctx, `SELECT data FROM fakenet_sent WHERE id = 1`).Scan(&sent) == nil {
		_ = json.Unmarshal([]byte(sent), &c.sent)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if c.afterStart != nil {
		go c.afterStart()
	}
	return nil
}

// saveSentLocked keeps what was sent across restarts, as a real network's server would (a test
// counts sends before and after a restart). The whole log in one row: fakenet's logs are small.
func (c *Connector) saveSentLocked() {
	if c.Bridge == nil {
		return
	}
	raw, _ := json.Marshal(c.sent)
	_, _ = c.Bridge.DB.Exec(context.Background(), `INSERT OR REPLACE INTO fakenet_sent (id, data) VALUES (1, $1)`, string(raw))
}

// saveChat keeps a chat across restarts. Errors only cost that (fakenet is for tests).
func (c *Connector) saveChat(ctx context.Context, chat *Chat) {
	raw, _ := json.Marshal(chat)
	_, _ = c.Bridge.DB.Exec(ctx, `INSERT OR REPLACE INTO fakenet_chat (id, data) VALUES ($1, $2)`, chat.ID, string(raw))
}

func (c *Connector) GetName() bridgev2.BridgeName {
	return bridgev2.BridgeName{DisplayName: c.display, NetworkURL: "https://" + c.name + ".invalid", NetworkID: c.name,
		BeeperBridgeType: c.name, DefaultCommandPrefix: "!" + c.name}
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
	login.Client = &Client{c: c, login: login}
	return nil
}

func (c *Connector) GetLoginFlows() []bridgev2.LoginFlow {
	return []bridgev2.LoginFlow{
		{ID: "qr", Name: "QR code", Description: "Scan a QR code with the FakeNet app"},
		{ID: "password", Name: "Password", Description: "Sign in with a username and password"},
	}
}

func (c *Connector) CreateLogin(ctx context.Context, user *bridgev2.User, flowID string) (bridgev2.LoginProcess, error) {
	switch flowID {
	case "qr":
		return &QRLogin{c: c, user: user, scanned: make(chan scan, 1), failed: make(chan string, 1)}, nil
	case "password":
		return &PasswordLogin{c: c, user: user}, nil
	}
	return nil, bridgev2.ErrInvalidLoginFlowID
}

// Reset forgets every chat and everything sent (the ID counter goes on).
func (c *Connector) Reset() {
	c.mu.Lock()
	c.chats = map[string]*Chat{}
	c.sent = SentLog{}
	c.mu.Unlock()
	if c.Bridge != nil {
		_, _ = c.Bridge.DB.Exec(context.Background(), `DELETE FROM fakenet_chat`)
		_, _ = c.Bridge.DB.Exec(context.Background(), `DELETE FROM fakenet_sent`)
	}
}

// Sent is a copy of what the bridge sent so far.
func (c *Connector) Sent() SentLog {
	c.mu.Lock()
	defer c.mu.Unlock()
	return SentLog{
		Messages:     append([]Sent{}, c.sent.Messages...),
		Reactions:    append([]SentReaction{}, c.sent.Reactions...),
		ReadReceipts: append([]SentReceipt{}, c.sent.ReadReceipts...),
		Accepted:     append([]string(nil), c.sent.Accepted...),
	}
}

func (c *Connector) next(prefix string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.n++
	if c.Bridge != nil {
		_, _ = c.Bridge.DB.Exec(context.Background(), `INSERT OR REPLACE INTO fakenet_counter (id, n) VALUES (1, $1)`, c.n)
	}
	return fmt.Sprintf("%s%d", prefix, c.n)
}

// SelfID is the owner's user ID on the fake network for a login.
func SelfID(loginID networkid.UserLoginID) networkid.UserID {
	return networkid.UserID("me-" + string(loginID))
}

func (c *Connector) login(loginID string) (*bridgev2.UserLogin, error) {
	if c.Bridge == nil {
		return nil, errors.New("fakenet is not running")
	}
	if loginID != "" {
		if ul := c.Bridge.GetCachedUserLoginByID(networkid.UserLoginID(loginID)); ul != nil {
			return ul, nil
		}
		return nil, fmt.Errorf("no login %q", loginID)
	}
	u, err := c.Bridge.GetUserByMXID(context.Background(), "@me:hachi.local")
	if err != nil {
		return nil, err
	}
	if ul := u.GetDefaultLogin(); ul != nil {
		return ul, nil
	}
	return nil, errors.New("no fakenet login: log in first")
}

// CreateChat adds a chat on the network for a login (the first one when loginID is empty) and
// makes the bridge create its room. Returns the chat with its network ID.
func (c *Connector) CreateChat(ctx context.Context, loginID, chatID, title string, group bool, people []Participant) (*Chat, error) {
	ul, err := c.login(loginID)
	if err != nil {
		return nil, err
	}
	if chatID == "" {
		chatID = c.next("chat")
	}
	chat := &Chat{ID: chatID, LoginID: string(ul.ID), Title: title, Group: group, Participants: people}
	c.mu.Lock()
	c.chats[chatID] = chat
	c.mu.Unlock()
	c.saveChat(ctx, chat)
	res := ul.QueueRemoteEvent(&simplevent.ChatResync{
		EventMeta: simplevent.EventMeta{Type: bridgev2.RemoteEventChatResync, PortalKey: c.key(chat), CreatePortal: true},
		GetChatInfoFunc: func(ctx context.Context, portal *bridgev2.Portal) (*bridgev2.ChatInfo, error) {
			return c.chatInfo(chat), nil
		},
	})
	if !res.Success {
		return nil, fmt.Errorf("chat resync failed: %v", res.Error)
	}
	return chat, nil
}

// SetMessageRequest makes a chat a message request on the network, or accepts it there (as in the network's own app),
// and tells the bridge, as a network's chat sync does.
func (c *Connector) SetMessageRequest(ctx context.Context, chatID string, request bool) error {
	chat := c.Chat(chatID)
	if chat == nil {
		return fmt.Errorf("no chat %q", chatID)
	}
	ul, err := c.login(chat.LoginID)
	if err != nil {
		return err
	}
	c.mu.Lock()
	chat.MessageRequest = request
	c.mu.Unlock()
	c.saveChat(ctx, chat)
	res := ul.QueueRemoteEvent(&simplevent.ChatResync{
		EventMeta: simplevent.EventMeta{Type: bridgev2.RemoteEventChatResync, PortalKey: c.key(chat)},
		ChatInfo:  &bridgev2.ChatInfo{MessageRequest: &request},
	})
	if !res.Success {
		return fmt.Errorf("chat resync failed: %v", res.Error)
	}
	return nil
}

func (c *Connector) key(chat *Chat) networkid.PortalKey {
	return networkid.PortalKey{ID: networkid.PortalID(chat.ID), Receiver: networkid.UserLoginID(chat.LoginID)}
}

// Chat finds a chat by its network ID (nil when unknown).
func (c *Connector) Chat(chatID string) *Chat {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.chats[chatID]
}

// Chats lists every chat.
func (c *Connector) Chats() []*Chat {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]*Chat, 0, len(c.chats))
	for _, ch := range c.chats {
		out = append(out, ch)
	}
	return out
}

func (c *Connector) chatInfo(chat *Chat) *bridgev2.ChatInfo {
	selfID := SelfID(networkid.UserLoginID(chat.LoginID))
	members := bridgev2.ChatMemberMap{}
	members.Set(bridgev2.ChatMember{EventSender: bridgev2.EventSender{IsFromMe: true, Sender: selfID}, Membership: event.MembershipJoin})
	for _, p := range chat.Participants {
		name := p.Name
		members.Set(bridgev2.ChatMember{EventSender: bridgev2.EventSender{Sender: networkid.UserID(p.ID)}, Membership: event.MembershipJoin,
			UserInfo: &bridgev2.UserInfo{Name: &name}})
	}
	roomType := database.RoomTypeDM
	if chat.Group {
		roomType = database.RoomTypeDefault
	}
	title := chat.Title
	request := chat.MessageRequest
	info := &bridgev2.ChatInfo{
		Name:           &title,
		Type:           &roomType,
		Members:        &bridgev2.ChatMemberList{IsFull: true, MemberMap: members, TotalMemberCount: len(members)},
		MessageRequest: &request,
	}
	if !chat.Group && len(chat.Participants) > 0 {
		info.Members.OtherUserID = networkid.UserID(chat.Participants[0].ID)
	}
	return info
}

// Incoming is a message someone writes on the network.
type Incoming struct {
	// ID is its network ID ("": a new one). A network that delivers a message again after a drop gives the same one.
	ID       string
	ChatID   string
	SenderID string // a participant ID, or "self"/"me" for the owner (another device)
	Text     string
	TS       time.Time
	// ReplyTo is the network ID of the message replied to.
	ReplyTo    string
	Attachment *Attachment
	// Share: a post or reel shared as Instagram's history gives one: Text is its link, Attachment its
	// preview picture, and the media itself comes only when the bridge asks (ResolveMedia), as a video.
	// A link with "/gone/" in it is one the network no longer gives.
	Share bool
}

type Attachment struct {
	Mime string `json:"mime"`
	Name string `json:"name"`
	// Base64 is the file, standard base64.
	Base64 string `json:"base64"`
}

func (c *Connector) sender(chat *Chat, senderID string) bridgev2.EventSender {
	if senderID == "" || senderID == "self" || senderID == "me" || networkid.UserID(senderID) == SelfID(networkid.UserLoginID(chat.LoginID)) {
		return bridgev2.EventSender{IsFromMe: true, Sender: SelfID(networkid.UserLoginID(chat.LoginID))}
	}
	return bridgev2.EventSender{Sender: networkid.UserID(senderID)}
}

// Receive delivers a message to the bridge as the network would. Returns its network message ID.
func (c *Connector) Receive(ctx context.Context, in Incoming) (*Chat, string, error) {
	chat := c.Chat(in.ChatID)
	if chat == nil {
		return nil, "", fmt.Errorf("no chat %q", in.ChatID)
	}
	ul, err := c.login(chat.LoginID)
	if err != nil {
		return nil, "", err
	}
	var data []byte
	if in.Attachment != nil {
		if data, err = base64.StdEncoding.DecodeString(in.Attachment.Base64); err != nil {
			return nil, "", fmt.Errorf("attachment.base64: %w", err)
		}
	}
	msgID := in.ID
	if msgID == "" {
		msgID = c.next("msg")
	}
	ts := in.TS
	if ts.IsZero() {
		ts = time.Now()
	}
	res := ul.QueueRemoteEvent(&simplevent.Message[Incoming]{
		EventMeta: simplevent.EventMeta{Type: bridgev2.RemoteEventMessage, PortalKey: c.key(chat), Sender: c.sender(chat, in.SenderID),
			CreatePortal: true, Timestamp: ts},
		Data: in,
		ID:   networkid.MessageID(msgID),
		ConvertMessageFunc: func(ctx context.Context, portal *bridgev2.Portal, intent bridgev2.MatrixAPI, in Incoming) (*bridgev2.ConvertedMessage, error) {
			content := &event.MessageEventContent{MsgType: event.MsgText, Body: in.Text}
			if a := in.Attachment; a != nil {
				var uri id.ContentURIString
				var err error
				if c.isDirect() {
					uri, err = portal.Bridge.Matrix.GenerateContentURI(ctx, c.keepMedia(data, a.Mime, ul.ID))
				} else {
					uri, _, err = intent.UploadMedia(ctx, portal.MXID, data, a.Name, a.Mime)
				}
				if err != nil {
					return nil, err
				}
				switch {
				case strings.HasPrefix(a.Mime, "image/"):
					content.MsgType = event.MsgImage
				case strings.HasPrefix(a.Mime, "video/"):
					content.MsgType = event.MsgVideo
				case strings.HasPrefix(a.Mime, "audio/"):
					content.MsgType = event.MsgAudio
				default:
					content.MsgType = event.MsgFile
				}
				content.URL = uri
				content.Info = &event.FileInfo{MimeType: a.Mime, Size: len(data)}
				content.FileName = a.Name
				if content.Body == "" {
					content.Body = a.Name
				}
			}
			part := &bridgev2.ConvertedMessagePart{Type: event.EventMessage, Content: content}
			if in.Share {
				base := &event.MessageEventContent{MsgType: content.MsgType, Body: content.Body, URL: content.URL, Info: content.Info}
				part.Extra = map[string]any{"external_url": in.Text,
					"com.beeper.unresolved_media": map[string]any{"kind": "permanent", "fi.mau.instagram.base_part": base}}
			}
			cm := &bridgev2.ConvertedMessage{Parts: []*bridgev2.ConvertedMessagePart{part}}
			if in.ReplyTo != "" {
				cm.ReplyTo = &networkid.MessageOptionalPartID{MessageID: networkid.MessageID(in.ReplyTo)}
			}
			return cm, nil
		},
	})
	if !res.Success {
		return nil, "", fmt.Errorf("message not taken: %v", res.Error)
	}
	return chat, msgID, nil
}

// React delivers someone's reaction to a network message.
func (c *Connector) React(ctx context.Context, chatID, senderID, targetMsgID, key string) error {
	chat := c.Chat(chatID)
	if chat == nil {
		return fmt.Errorf("no chat %q", chatID)
	}
	ul, err := c.login(chat.LoginID)
	if err != nil {
		return err
	}
	res := ul.QueueRemoteEvent(&simplevent.Reaction{
		EventMeta:     simplevent.EventMeta{Type: bridgev2.RemoteEventReaction, PortalKey: c.key(chat), Sender: c.sender(chat, senderID), Timestamp: time.Now()},
		TargetMessage: networkid.MessageID(targetMsgID),
		EmojiID:       networkid.EmojiID(key),
		Emoji:         key,
	})
	if !res.Success {
		return fmt.Errorf("reaction not taken: %v", res.Error)
	}
	return nil
}

// Typing delivers someone's typing notice: typing for timeout from now, or stopped (0), as a network says it.
func (c *Connector) Typing(ctx context.Context, chatID, senderID string, timeout time.Duration) error {
	chat := c.Chat(chatID)
	if chat == nil {
		return fmt.Errorf("no chat %q", chatID)
	}
	ul, err := c.login(chat.LoginID)
	if err != nil {
		return err
	}
	res := ul.QueueRemoteEvent(&simplevent.Typing{
		EventMeta: simplevent.EventMeta{Type: bridgev2.RemoteEventTyping, PortalKey: c.key(chat), Sender: c.sender(chat, senderID), Timestamp: time.Now()},
		Timeout:   timeout,
	})
	if !res.Success {
		return fmt.Errorf("typing not taken: %v", res.Error)
	}
	return nil
}

// Read delivers someone's read receipt: they read the chat up to a network message, at ts (now when
// zero). Sender "self" is the owner reading on another device.
func (c *Connector) Read(ctx context.Context, chatID, senderID, targetMsgID string, ts time.Time) error {
	chat := c.Chat(chatID)
	if chat == nil {
		return fmt.Errorf("no chat %q", chatID)
	}
	ul, err := c.login(chat.LoginID)
	if err != nil {
		return err
	}
	if ts.IsZero() {
		ts = time.Now()
	}
	res := ul.QueueRemoteEvent(&simplevent.Receipt{
		EventMeta:  simplevent.EventMeta{Type: bridgev2.RemoteEventReadReceipt, PortalKey: c.key(chat), Sender: c.sender(chat, senderID), Timestamp: ts},
		LastTarget: networkid.MessageID(targetMsgID),
	})
	if !res.Success {
		return fmt.Errorf("receipt not taken: %v", res.Error)
	}
	return nil
}

// Disconnect reports a login state (BAD_CREDENTIALS, TRANSIENT_DISCONNECT, CONNECTED, ...).
func (c *Connector) Disconnect(loginID, state, message string) error {
	ul, err := c.login(loginID)
	if err != nil {
		return err
	}
	ul.BridgeState.Send(status.BridgeState{StateEvent: status.BridgeStateEvent(state), Error: "fakenet-" + status.BridgeStateErrorCode(strings.ToLower(state)), Message: message})
	return nil
}

// Client is one login's connection to the fake network.
type Client struct {
	c     *Connector
	login *bridgev2.UserLogin
}

var (
	_ bridgev2.ReactionHandlingNetworkAPI        = (*Client)(nil)
	_ bridgev2.ReadReceiptHandlingNetworkAPI     = (*Client)(nil)
	_ bridgev2.NetworkAPIWithUserID              = (*Client)(nil)
	_ bridgev2.MediaResolvingNetworkAPI          = (*Client)(nil)
	_ bridgev2.DirectMediableNetwork             = (*Connector)(nil)
	_ bridgev2.MessageRequestAcceptingNetworkAPI = (*Client)(nil)
)

// HandleMatrixAcceptMessageRequest accepts a chat's message request on the network: bridgev2 asks before a reply goes
// (its capabilities say a request is accepted with a button, not by the message itself, as X's do).
func (cl *Client) HandleMatrixAcceptMessageRequest(ctx context.Context, msg *bridgev2.MatrixAcceptMessageRequest) error {
	chat := cl.c.Chat(string(msg.Portal.ID))
	if chat == nil {
		return fmt.Errorf("no chat %q", msg.Portal.ID)
	}
	cl.c.mu.Lock()
	chat.MessageRequest = false
	cl.c.sent.Accepted = append(cl.c.sent.Accepted, chat.ID)
	cl.c.saveSentLocked()
	cl.c.mu.Unlock()
	cl.c.saveChat(ctx, chat)
	return nil
}

// ResolveMedia gives a share's media (Incoming.Share) as mautrix-meta's Instagram does: the video in
// place of the preview, the link kept in body, the preview as its thumbnail, an edit not to show.
func (cl *Client) ResolveMedia(ctx context.Context, portal *bridgev2.Portal, msg *database.Message, unresolved json.RawMessage) (*bridgev2.ResolvedMedia, error) {
	cl.c.mu.Lock()
	cl.c.resolves++
	cl.c.mu.Unlock()
	var u struct {
		Base *event.MessageEventContent `json:"fi.mau.instagram.base_part"`
	}
	if err := json.Unmarshal(unresolved, &u); err != nil || u.Base == nil {
		return nil, fmt.Errorf("unrecognized unresolved media")
	}
	if strings.Contains(u.Base.Body, "/gone/") {
		return nil, errors.New("media no longer available")
	}
	uri, _, err := portal.Bridge.Bot.UploadMedia(ctx, portal.MXID, []byte("fake video"), "reel.mp4", "video/mp4")
	if err != nil {
		return nil, err
	}
	content := &event.MessageEventContent{MsgType: event.MsgVideo, Body: u.Base.Body, URL: uri,
		Info: &event.FileInfo{MimeType: "video/mp4", Size: len("fake video"), Width: 720, Height: 1280, Duration: 7000, ThumbnailURL: u.Base.URL}}
	return &bridgev2.ResolvedMedia{Edit: &bridgev2.ConvertedEditPart{Part: msg, Type: event.EventMessage, Content: content,
		Extra: map[string]any{"external_url": u.Base.Body}, TopLevelExtra: map[string]any{"com.beeper.dont_render_edited": true}}}, nil
}

// Connects says how many times a login was connected.
func (c *Connector) Connects(loginID string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.connects[loginID]
}

// SetDown drops a login's live connection without a word in its state, as X's client does.
func (c *Connector) SetDown(loginID string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.down[loginID] = true
}

// HachiDown is true after SetDown, until the next Connect.
func (cl *Client) HachiDown() bool {
	cl.c.mu.Lock()
	defer cl.c.mu.Unlock()
	return cl.c.down[string(cl.login.ID)]
}

func (cl *Client) Connect(ctx context.Context) {
	cl.c.mu.Lock()
	cl.c.connects[string(cl.login.ID)]++
	delete(cl.c.down, string(cl.login.ID))
	cl.c.mu.Unlock()
	cl.login.BridgeState.Send(status.BridgeState{StateEvent: status.StateConnected})
}
func (cl *Client) Disconnect()                      {}
func (cl *Client) IsLoggedIn() bool                 { return true }
func (cl *Client) LogoutRemote(ctx context.Context) {}
func (cl *Client) GetUserID() networkid.UserID      { return SelfID(cl.login.ID) }
func (cl *Client) IsThisUser(_ context.Context, u networkid.UserID) bool {
	return u == SelfID(cl.login.ID)
}

func (cl *Client) GetChatInfo(ctx context.Context, portal *bridgev2.Portal) (*bridgev2.ChatInfo, error) {
	chat := cl.c.Chat(string(portal.ID))
	if chat == nil {
		return nil, fmt.Errorf("no chat %q", portal.ID)
	}
	return cl.c.chatInfo(chat), nil
}

func (cl *Client) GetUserInfo(ctx context.Context, ghost *bridgev2.Ghost) (*bridgev2.UserInfo, error) {
	for _, chat := range cl.c.Chats() {
		for _, p := range chat.Participants {
			if networkid.UserID(p.ID) == ghost.ID {
				name := p.Name
				return &bridgev2.UserInfo{Name: &name}, nil
			}
		}
	}
	return nil, nil
}

func (cl *Client) GetCapabilities(ctx context.Context, portal *bridgev2.Portal) *event.RoomFeatures {
	file := &event.FileFeatures{MimeTypes: map[string]event.CapabilitySupportLevel{"*/*": event.CapLevelFullySupported},
		Caption: event.CapLevelFullySupported, MaxSize: 100 << 20}
	return &event.RoomFeatures{
		ID: "fakenet",
		File: event.FileFeatureMap{event.MsgImage: file, event.MsgVideo: file, event.MsgAudio: file, event.MsgFile: file,
			event.CapMsgVoice: file, event.CapMsgGIF: file, event.CapMsgSticker: file},
		Reply: event.CapLevelFullySupported, Reaction: event.CapLevelFullySupported, ReactionCount: 1, ReadReceipts: true,
		MessageRequest: &event.MessageRequestFeatures{AcceptWithButton: event.CapLevelFullySupported},
	}
}

// FailText makes HandleMatrixMessage fail, for testing the failure path.
const FailText = "fakenet:fail"

func (cl *Client) HandleMatrixMessage(ctx context.Context, msg *bridgev2.MatrixMessage) (*bridgev2.MatrixMessageResponse, error) {
	if msg.Content.Body == FailText {
		return nil, bridgev2.WrapErrorInStatus(errors.New("fakenet refused the message")).WithErrorReason(event.MessageStatusGenericError).WithStatus(event.MessageStatusFail).WithIsCertain(true)
	}
	netID := cl.c.next("sent")
	s := Sent{ChatID: string(msg.Portal.MXID), PortalID: string(msg.Portal.ID), EventID: string(msg.Event.ID), NetworkID: netID,
		Text: msg.Content.Body, TS: time.Now().UnixMilli()}
	if msg.ReplyTo != nil {
		s.ReplyTo = string(msg.ReplyTo.MXID)
	}
	if msg.Content.URL != "" {
		s.Attachment = &struct {
			URL  string `json:"url"`
			Name string `json:"name"`
			Mime string `json:"mime"`
		}{URL: string(msg.Content.URL), Name: msg.Content.FileName}
		if msg.Content.Info != nil {
			s.Attachment.Mime = msg.Content.Info.MimeType
		}
		// Prove the file is readable through the bridge, as a real connector would upload it.
		if _, err := cl.c.Bridge.Bot.DownloadMedia(ctx, msg.Content.URL, msg.Content.File); err != nil {
			return nil, fmt.Errorf("attachment unreadable: %w", err)
		}
	}
	cl.c.mu.Lock()
	cl.c.sent.Messages = append(cl.c.sent.Messages, s)
	cl.c.saveSentLocked()
	cl.c.mu.Unlock()
	if f := cl.c.onSent; f != nil {
		f(s)
	}
	return &bridgev2.MatrixMessageResponse{DB: &database.Message{ID: networkid.MessageID(netID), SenderID: SelfID(cl.login.ID), Timestamp: time.Now()}}, nil
}

func (cl *Client) PreHandleMatrixReaction(ctx context.Context, msg *bridgev2.MatrixReaction) (bridgev2.MatrixReactionPreResponse, error) {
	return bridgev2.MatrixReactionPreResponse{SenderID: SelfID(cl.login.ID), EmojiID: networkid.EmojiID(msg.Content.RelatesTo.Key),
		Emoji: msg.Content.RelatesTo.Key, MaxReactions: 1}, nil
}

func (cl *Client) HandleMatrixReaction(ctx context.Context, msg *bridgev2.MatrixReaction) (*database.Reaction, error) {
	cl.c.mu.Lock()
	cl.c.sent.Reactions = append(cl.c.sent.Reactions, SentReaction{ChatID: string(msg.Portal.MXID), MessageID: string(msg.TargetMessage.MXID), Key: msg.Content.RelatesTo.Key})
	cl.c.saveSentLocked()
	cl.c.mu.Unlock()
	return nil, nil
}

func (cl *Client) HandleMatrixReactionRemove(ctx context.Context, msg *bridgev2.MatrixReactionRemove) error {
	target := ""
	if m, err := cl.c.Bridge.DB.Message.GetPartByID(ctx, msg.Portal.Receiver, msg.TargetReaction.MessageID, msg.TargetReaction.MessagePartID); err == nil && m != nil {
		target = string(m.MXID)
	}
	cl.c.mu.Lock()
	cl.c.sent.Reactions = append(cl.c.sent.Reactions, SentReaction{ChatID: string(msg.Portal.MXID), MessageID: target, Key: string(msg.TargetReaction.EmojiID), Removed: true})
	cl.c.saveSentLocked()
	cl.c.mu.Unlock()
	return nil
}

func (cl *Client) HandleMatrixReadReceipt(ctx context.Context, msg *bridgev2.MatrixReadReceipt) error {
	cl.c.mu.Lock()
	cl.c.sent.ReadReceipts = append(cl.c.sent.ReadReceipts, SentReceipt{ChatID: string(msg.Portal.MXID), MessageID: string(msg.EventID)})
	cl.c.saveSentLocked()
	cl.c.mu.Unlock()
	return nil
}

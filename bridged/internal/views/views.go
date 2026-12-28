// Package views renders store rows as Beeper Desktop API JSON (Chat, Message, Account), field
// for field as vendor/beeper-client-api-spec.json and fake-beeper/src describe them, so the Bun
// connector's beeper-map.ts reads them unchanged.
package views

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"time"

	"maunium.net/go/mautrix/event"

	"github.com/hachi-hq/hachi-inbox/bridged/internal/ids"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/localmatrix"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/mediacache"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/store"
	"github.com/hachi-hq/hachi-inbox/bridged/msgpart"
)

// Self is the account owner as one login knows them.
type Self struct {
	// ID stands for the owner in senderID and participants of this account's chats.
	ID       string
	Name     string
	Avatar   string
	Phone    string
	Email    string
	Username string
	// RemoteUser is the owner's ghost MXID, if the network has one (it is the owner too).
	RemoteUser string
}

// Directory answers what the store does not know: bridges and their logins.
type Directory interface {
	// Network is the chat-facing network name of a bridge ("WhatsApp").
	Network(bridgeID string) string
	// Self is the owner of a login.
	Self(bridgeID, loginID string) Self
}

type Views struct {
	Store *store.Store
	Dir   Directory
	Now   func() time.Time
}

// ISO is Beeper's timestamp format (milliseconds, UTC).
func ISO(ms int64) string { return time.UnixMilli(ms).UTC().Format("2006-01-02T15:04:05.000Z") }

type Participant struct {
	ID           string `json:"id"`
	Username     string `json:"username,omitempty"`
	PhoneNumber  string `json:"phoneNumber,omitempty"`
	Email        string `json:"email,omitempty"`
	FullName     string `json:"fullName,omitempty"`
	ImgURL       string `json:"imgURL,omitempty"`
	IsSelf       bool   `json:"isSelf"`
	IsNetworkBot bool   `json:"isNetworkBot,omitempty"`
}

type Participants struct {
	Items   []Participant `json:"items"`
	HasMore bool          `json:"hasMore"`
	// Total is the network's count when it has one: a big group's members are not all known here. 0: a channel whose
	// count the network keeps to itself.
	Total int `json:"total"`
}

type Chat struct {
	ID                     string       `json:"id"`
	LocalChatID            *string      `json:"localChatID"`
	AccountID              string       `json:"accountID"`
	Network                string       `json:"network"`
	Title                  string       `json:"title"`
	Description            *string      `json:"description"`
	ImgURL                 *string      `json:"imgURL"`
	Type                   string       `json:"type"`
	IsReadOnly             bool         `json:"isReadOnly"`
	Participants           Participants `json:"participants"`
	LastActivity           string       `json:"lastActivity,omitempty"`
	UnreadCount            int          `json:"unreadCount"`
	UnreadMentionsCount    int          `json:"unreadMentionsCount"`
	LastReadMessageSortKey string       `json:"lastReadMessageSortKey,omitempty"`
	IsArchived             bool         `json:"isArchived"`
	IsMarkedUnread         bool         `json:"isMarkedUnread"`
	IsMuted                bool         `json:"isMuted"`
	IsPinned               bool         `json:"isPinned"`
	IsLowPriority          bool         `json:"isLowPriority"`
	// Kind (not Beeper's): "channel" (only its owners write), "self" (the owner's own notes), or absent.
	Kind  string `json:"kind,omitempty"`
	Facts *Facts `json:"facts,omitempty"`
	// IsMessageRequest (task #371, not Beeper's): someone else started the chat and the owner has not accepted it on the
	// network (X); replying accepts it. Only when true.
	IsMessageRequest bool     `json:"isMessageRequest,omitempty"`
	Preview          *Message `json:"preview,omitempty"`
}

// Facts are what the network says of a chat and takes there (protocol chatSummaryFacts; not Beeper's).
type Facts struct {
	AppURL      string     `json:"appURL,omitempty"`
	ReadOnlyWhy string     `json:"readOnlyWhy,omitempty"`
	Community   *Community `json:"community,omitempty"`
	// The rest only in the read of one chat (api.getChat).
	TextMax   int              `json:"textMax,omitempty"`
	Reactions *[]string        `json:"reactions,omitempty"` // empty: it takes none
	Files     map[string]Files `json:"files,omitzero"`      // by picture, video, audio, file; one that is missing is refused
}

type Community struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// Files are the MIME types of one kind that go, and the most bytes of one.
type Files struct {
	Types []string `json:"types"`
	Max   int64    `json:"max,omitempty"`
}

type Size struct {
	Width  int `json:"width"`
	Height int `json:"height"`
}

type Attachment struct {
	ID          string  `json:"id,omitempty"`
	Type        string  `json:"type"`
	SrcURL      string  `json:"srcURL,omitempty"`
	MimeType    string  `json:"mimeType,omitempty"`
	FileName    string  `json:"fileName,omitempty"`
	FileSize    int     `json:"fileSize,omitempty"`
	IsGif       bool    `json:"isGif,omitempty"`
	IsSticker   bool    `json:"isSticker,omitempty"`
	IsVoiceNote bool    `json:"isVoiceNote,omitempty"`
	Duration    float64 `json:"duration,omitempty"`
	Size        *Size   `json:"size,omitempty"`
	// PosterImg is a video's poster frame (Beeper's posterImg): its Matrix thumbnail, an mxc:// URL
	// served as SrcURL is. An Instagram reel fetched whole has the preview it came with here.
	PosterImg string `json:"posterImg,omitempty"`
}

// LinkPreview is Beeper's: the preview a network sent with a message for a link in it (Matrix's
// com.beeper.linkpreviews, MSC4095: WhatsApp, Instagram, Messenger, X and LinkedIn give the one the
// sender's app made). Img is an mxc:// URL served as an attachment's SrcURL is.
type LinkPreview struct {
	URL         string `json:"url"`
	OriginalURL string `json:"originalURL,omitempty"`
	Img         string `json:"img,omitempty"`
	ImgSize     *Size  `json:"imgSize,omitempty"`
	Title       string `json:"title"`
	Summary     string `json:"summary,omitempty"`
}

type Reaction struct {
	ID            string `json:"id"`
	ReactionKey   string `json:"reactionKey"`
	ParticipantID string `json:"participantID"`
	Emoji         bool   `json:"emoji"`
}

type SendStatus struct {
	Status    string `json:"status"`
	Timestamp string `json:"timestamp"`
	Reason    string `json:"reason,omitempty"`
	Message   string `json:"message,omitempty"`
}

type Message struct {
	ID         string `json:"id"`
	ChatID     string `json:"chatID"`
	AccountID  string `json:"accountID"`
	SenderID   string `json:"senderID"`
	SenderName string `json:"senderName,omitempty"`
	Timestamp  string `json:"timestamp"`
	SortKey    string `json:"sortKey"`
	Type       string `json:"type,omitempty"`
	Text       string `json:"text,omitempty"`
	// Content is what the words are (msgpart): their marks, what they answer or forward, what the message is.
	Content         *msgpart.Content `json:"content,omitempty"`
	EditedTimestamp string           `json:"editedTimestamp,omitempty"`
	IsSender        bool             `json:"isSender"`
	SendStatus      *SendStatus      `json:"sendStatus,omitempty"`
	IsHidden        bool             `json:"isHidden,omitempty"`
	IsDeleted       bool             `json:"isDeleted,omitempty"`
	Attachments     []Attachment     `json:"attachments,omitempty"`
	IsUnread        bool             `json:"isUnread,omitempty"`
	LinkedMessageID string           `json:"linkedMessageID,omitempty"`
	Links           []LinkPreview    `json:"links,omitempty"`
	Reactions       []Reaction       `json:"reactions,omitempty"`
	// Seen is Beeper's MessageSeen, on the owner's own messages only: in a one-to-one chat an ISO
	// time (or true when the time is unknown), in a group {participantID: time | true} of those who
	// read it. Absent while nobody is known to have read it.
	Seen any `json:"seen,omitempty"`
}

// AccountID is the Beeper account ID of a room.
func AccountID(r *store.Room) string { return ids.Account(r.BridgeID, r.Receiver) }

// Chat renders a room. maxParticipants < 0 means all of them.
func (v *Views) Chat(ctx context.Context, r *store.Room, maxParticipants int, withPreview bool) (*Chat, error) {
	self := v.Dir.Self(r.BridgeID, r.Receiver)
	// Task #508: only the members the chat shows are read (a list shows 20 of a group of hundreds), and one more, as the
	// owner may be among them twice (below). All of them are read, as before, when all are asked for, and when the
	// chat's title or picture comes from its members: a chat with no name, a one-to-one chat with no picture.
	limit := -1
	if maxParticipants >= 0 && r.Name != "" && (r.Avatar != "" || !r.IsDM) {
		limit = maxParticipants + 1
	}
	members, total, err := v.Store.Members(ctx, r.ID, limit)
	if err != nil {
		return nil, err
	}
	rest := total > len(members)
	var parts []Participant
	var others []Participant
	sawSelf, twice := false, false
	for _, m := range members {
		p := v.participant(m, self)
		if p.IsSelf {
			if sawSelf {
				// The owner as Me and as their own ghost: one person.
				twice = true
				continue
			}
			sawSelf = true
		} else {
			others = append(others, p)
		}
		parts = append(parts, p)
	}
	if !twice && rest {
		// Either may be among the members not read: the total is of people all the same.
		if twice, err = v.ownerTwice(ctx, r.ID, self); err != nil {
			return nil, err
		}
	}
	if twice {
		total--
	}
	// total is how many parts there are when all were read.
	hasMore := maxParticipants >= 0 && total > maxParticipants
	if hasMore {
		parts = parts[:maxParticipants]
	}
	kind := r.Kind
	if kind == "" && r.IsDM && sawSelf && total == 1 {
		kind = "self"
	}
	if total = max(total, r.MemberCount); kind == "channel" {
		total = r.MemberCount
	}
	if parts == nil {
		parts = []Participant{}
	}
	c := &Chat{
		ID:                  r.ID,
		AccountID:           AccountID(r),
		Network:             v.Dir.Network(r.BridgeID),
		Title:               strings.TrimSpace(r.Name),
		Type:                "group",
		IsReadOnly:          r.ReadOnly,
		Participants:        Participants{Items: parts, HasMore: hasMore, Total: total},
		UnreadCount:         r.Unread,
		UnreadMentionsCount: r.UnreadMentions,
		IsArchived:          r.Archived,
		IsMarkedUnread:      r.MarkedUnread,
		IsMuted:             r.IsMuted(v.Now().UnixMilli()),
		IsPinned:            r.Pinned,
		IsLowPriority:       r.LowPriority,
		Kind:                kind,
		IsMessageRequest:    r.MessageRequest,
	}
	// A chat with no messages yet has had no activity (Beeper's lastActivity is optional).
	if r.LastActivityMS > 0 {
		c.LastActivity = ISO(r.LastActivityMS)
	}
	if r.IsDM {
		c.Type = "single"
	}
	if r.Topic != "" {
		c.Description = &r.Topic
	}
	if r.LastReadSort > 0 {
		c.LastReadMessageSortKey = ids.FormatSortKey(r.LastReadSort)
	}
	img := r.Avatar
	if c.Title == "" || (img == "" && r.IsDM) {
		var names []string
		for _, p := range others {
			if p.FullName != "" {
				names = append(names, p.FullName)
			}
			if img == "" && r.IsDM && p.ImgURL != "" {
				img = p.ImgURL
			}
		}
		if c.Title == "" && len(names) > 0 {
			if len(names) > 4 {
				names = names[:4]
			}
			c.Title = strings.Join(names, ", ")
		}
	}
	if kind == "self" && self.Avatar != "" {
		img = self.Avatar
	}
	if img != "" {
		c.ImgURL = &img
	}
	if c.Facts, err = v.facts(ctx, r); err != nil {
		return nil, err
	}
	if withPreview {
		last, err := v.Store.LastEvent(ctx, r.ID)
		if err != nil {
			return nil, err
		}
		if last != nil {
			msgs, err := v.Messages(ctx, r, []*store.Event{last})
			if err != nil {
				return nil, err
			}
			c.Preview = &msgs[0]
		}
	}
	return c, nil
}

// xChatRE is the ID of an X chat that its web page opens: two people, or a group of X Chat.
var xChatRE = regexp.MustCompile(`^(?:[1-9]\d*-[1-9]\d*|g\d+)$`)

// facts are the ones a list has too. nil: none.
func (v *Views) facts(ctx context.Context, r *store.Room) (*Facts, error) {
	var f Facts
	if r.BridgeID == "local-twitter" && xChatRE.MatchString(r.PortalID) {
		f.AppURL = "https://x.com/i/chat/" + r.PortalID
	}
	if r.ReadOnly {
		var pl event.PowerLevelsEventContent
		_ = json.Unmarshal([]byte(r.PowerLevels), &pl)
		if level := pl.GetEventLevel(event.EventMessage); !r.IsDM && level > 0 && level < nobody {
			f.ReadOnlyWhy = "admins"
		} else if r.IsDM && r.BridgeID == "local-telegram" { // its connector closes a direct chat for this alone
			f.ReadOnlyWhy = "deleted"
		}
	}
	if r.BridgeID == "local-whatsapp" && r.ParentID != "" { // another network's parent is a list of topics
		id, name, err := v.Store.Space(ctx, r.BridgeID, r.Receiver, r.ParentID)
		if err != nil {
			return nil, err
		} else if name != "" {
			f.Community = &Community{ID: id, Name: name}
		}
	}
	if reflect.ValueOf(f).IsZero() {
		return nil, nil
	}
	return &f, nil
}

// nobody is the power level that nobody has (WhatsApp's and Telegram's connectors).
const nobody = 99

// ownerTwice says whether a room has the owner as a member both as Me and as their own ghost. A read that fails is
// the call's failure (as Members'), not "no": the total would be one too many.
func (v *Views) ownerTwice(ctx context.Context, roomID string, self Self) (bool, error) {
	if self.RemoteUser == "" || self.RemoteUser == string(localmatrix.Me) {
		return false, nil
	}
	n, err := v.Store.MembersAmong(ctx, roomID, string(localmatrix.Me), self.RemoteUser)
	return n == 2, err
}

func (v *Views) participant(m store.Member, self Self) Participant {
	if m.UserID == string(localmatrix.Me) || (self.RemoteUser != "" && m.UserID == self.RemoteUser) ||
		(self.Phone != "" && m.Phone == self.Phone) { // WhatsApp knows a person by two IDs
		return Participant{ID: self.ID, FullName: self.Name, PhoneNumber: self.Phone, Email: self.Email, Username: self.Username, ImgURL: self.Avatar, IsSelf: true}
	}
	name := strings.TrimSpace(m.Name)
	if name == "" {
		name = strings.TrimSpace(m.Person.Name)
	}
	img := m.Avatar
	if img == "" {
		img = m.Person.Avatar
	}
	return Participant{ID: m.UserID, FullName: name, PhoneNumber: m.Phone, Email: m.Email, Username: m.Username, ImgURL: img, IsNetworkBot: m.IsBot}
}

// Messages renders events of one room, in the given order.
func (v *Views) Messages(ctx context.Context, r *store.Room, evts []*store.Event) ([]Message, error) {
	self := v.Dir.Self(r.BridgeID, r.Receiver)
	idList := make([]string, len(evts))
	for i, e := range evts {
		idList[i] = e.ID
	}
	reactions, err := v.Store.Reactions(ctx, idList)
	if err != nil {
		return nil, err
	}
	receipts, err := v.receipts(ctx, r, evts, self)
	if err != nil {
		return nil, err
	}
	groups, err := v.Store.Groups(ctx, r.ID, evts)
	if err != nil {
		return nil, err
	}
	waiting, err := v.Store.Waiting(ctx, evts)
	if err != nil {
		return nil, err
	}
	names := map[string]string{}
	out := make([]Message, 0, len(evts))
	for _, e := range evts {
		m := Message{
			ID:              e.ID,
			ChatID:          e.RoomID,
			AccountID:       AccountID(r),
			SenderID:        e.Sender,
			Timestamp:       ISO(e.TSMS),
			SortKey:         ids.FormatSortKey(e.SortKey),
			IsSender:        e.IsSender,
			IsHidden:        e.Hidden,
			IsDeleted:       e.Deleted,
			LinkedMessageID: e.ReplyTo,
			IsUnread:        !e.IsSender && !e.Hidden && e.Type != store.Notice && e.SortKey > r.LastReadSort,
		}
		if e.IsSender || e.Sender == self.RemoteUser {
			m.SenderID, m.SenderName, m.IsSender = self.ID, self.Name, true
		} else {
			name, ok := names[e.Sender]
			if !ok {
				name = strings.TrimSpace(v.Store.Person(ctx, e.Sender).Name)
				if name == "" {
					name = v.memberName(ctx, r.ID, e.Sender)
				}
				names[e.Sender] = name
			}
			m.SenderName = name
		}
		if e.EditedMS > 0 {
			m.EditedTimestamp = ISO(e.EditedMS)
		}
		if e.SendStatus != "" {
			m.SendStatus = &SendStatus{Status: e.SendStatus, Timestamp: ISO(max(e.SendMS, e.TSMS)), Reason: e.SendReason, Message: e.SendMessage}
		}
		m.Type, m.Text = e.Type, e.Text
		if !e.Deleted {
			c := m.read(r.BridgeID, e)
			if groups[e.NetMsgID] {
				sum := sha256.Sum256([]byte(r.ID + "\n" + e.NetMsgID))
				c.Group = hex.EncodeToString(sum[:8])
			}
			c.Waiting = waiting[e.ID]
			if !reflect.ValueOf(c).IsZero() {
				m.Content = &c
			}
		}
		for _, rx := range reactions[e.ID] {
			who := rx.Sender
			if who == string(localmatrix.Me) || (self.RemoteUser != "" && who == self.RemoteUser) {
				who = self.ID
			}
			m.Reactions = append(m.Reactions, Reaction{ID: who + rx.Key, ReactionKey: rx.Key, ParticipantID: who, Emoji: isEmoji(rx.Key)})
		}
		if m.IsSender && !e.Hidden && !strings.HasPrefix(e.SendStatus, "FAIL") {
			m.Seen = seen(r.IsDM, receipts, e.SortKey)
		}
		out = append(out, m)
	}
	return out, nil
}

// receipts are the others' read receipts that cover any of the owner's messages among evts, newest
// first: one query per page, none when the page has no message of the owner's.
func (v *Views) receipts(ctx context.Context, r *store.Room, evts []*store.Event, self Self) ([]store.Receipt, error) {
	minSort := int64(-1)
	for _, e := range evts {
		if (e.IsSender || (self.RemoteUser != "" && e.Sender == self.RemoteUser)) && (minSort < 0 || e.SortKey < minSort) {
			minSort = e.SortKey
		}
	}
	if minSort < 0 {
		return nil, nil
	}
	all, err := v.Store.Receipts(ctx, r.ID, minSort)
	if err != nil {
		return nil, err
	}
	out := all[:0]
	for _, rc := range all {
		// The owner's own ghost reading is the owner, not someone seeing their message.
		if rc.UserID != string(localmatrix.Me) && (self.RemoteUser == "" || rc.UserID != self.RemoteUser) {
			out = append(out, rc)
		}
	}
	return out, nil
}

// seen is the MessageSeen of an owner's message at sortKey, from receipts newest first (nil: unseen).
func seen(isDM bool, receipts []store.Receipt, sortKey int64) any {
	var group map[string]any
	for _, rc := range receipts {
		if rc.SortKey < sortKey {
			break
		}
		var at any = true
		if rc.TSMS > 0 {
			at = ISO(rc.TSMS)
		}
		if isDM {
			return at
		}
		if group == nil {
			group = map[string]any{}
		}
		group[rc.UserID] = at
	}
	if group == nil {
		return nil
	}
	return group
}

// Typist is someone typing in a chat (the ws hub's chat.typing): their participant ID, as in senderID, and name.
type Typist struct {
	ID   string `json:"id"`
	Name string `json:"name,omitempty"`
}

// Typists names the people typing in a room, as their messages name them; the owner (their own ghost) is left out.
func (v *Views) Typists(ctx context.Context, r *store.Room, users []string) []Typist {
	self := v.Dir.Self(r.BridgeID, r.Receiver)
	out := make([]Typist, 0, len(users))
	for _, u := range users {
		if u == self.ID || (self.RemoteUser != "" && u == self.RemoteUser) {
			continue
		}
		name := strings.TrimSpace(v.Store.Person(ctx, u).Name)
		if name == "" {
			name = v.memberName(ctx, r.ID, u)
		}
		out = append(out, Typist{ID: u, Name: name})
	}
	return out
}

func (v *Views) memberName(ctx context.Context, roomID, userID string) string {
	members, err := v.Store.AllMembers(ctx, roomID)
	if err != nil {
		return ""
	}
	for _, m := range members {
		if m.UserID == userID {
			return m.Name
		}
	}
	return ""
}

// isEmoji tells a unicode emoji from a shortcode or custom image key.
func isEmoji(key string) bool {
	return !strings.HasPrefix(key, "mxc://") && !(strings.HasPrefix(key, ":") && strings.HasSuffix(key, ":") && len(key) > 2)
}

// read fills in what the message says from its Matrix content, and returns what its words are.
func (m *Message) read(bridgeID string, e *store.Event) msgpart.Content {
	evtType := event.EventMessage
	if e.Type == "STICKER" {
		evtType = event.EventSticker
	}
	said := localmatrix.Read(evtType, []byte(e.Content))
	if e.SendStatus != "" {
		said.ReadTyped(bridgeID)
	}
	if said.Type != "" {
		m.Type, m.Text = said.Type, said.Text
	}
	if a := attachment(m.Type, said.Matrix); a != nil {
		if mediacache.AsJPEG(a.MimeType, a.FileName) {
			said.Content.Original = &msgpart.File{URL: a.SrcURL, Name: a.FileName, MimeType: a.MimeType, Size: int64(a.FileSize)}
			a.Type, a.MimeType, a.SrcURL, a.FileSize = "img", "image/jpeg", a.SrcURL+mediacache.JPEG, 0
			a.FileName = strings.TrimSuffix(a.FileName, filepath.Ext(a.FileName)) + ".jpg"
		}
		m.Attachments = []Attachment{*a}
	}
	m.Links = links(said.Matrix)
	return said.Content
}

// links are the previews of a message (http(s) links only).
func links(c *event.MessageEventContent) []LinkPreview {
	var out []LinkPreview
	for _, p := range c.BeeperLinkPreviews {
		if p == nil {
			continue
		}
		url := p.CanonicalURL
		if url == "" {
			url = p.MatchedURL
		}
		if !strings.HasPrefix(url, "https://") && !strings.HasPrefix(url, "http://") {
			continue
		}
		l := LinkPreview{URL: url, Title: p.Title, Summary: p.Description, Img: string(p.ImageURL)}
		if p.MatchedURL != "" && p.MatchedURL != url {
			l.OriginalURL = p.MatchedURL
		}
		if p.ImageEncryption != nil {
			l.Img = string(p.ImageEncryption.URL)
		}
		if l.Img != "" && p.ImageWidth > 0 && p.ImageHeight > 0 {
			l.ImgSize = &Size{Width: int(p.ImageWidth), Height: int(p.ImageHeight)}
		}
		out = append(out, l)
	}
	return out
}

// attachment is the media of a message of type typ.
func attachment(typ string, c *event.MessageEventContent) *Attachment {
	switch typ {
	case "IMAGE", "VIDEO", "AUDIO", "VOICE", "FILE", "STICKER":
	default:
		return nil
	}
	url := string(c.URL)
	if url == "" && c.File != nil {
		url = string(c.File.URL)
	}
	if url == "" {
		return nil
	}
	a := &Attachment{ID: url, SrcURL: url, FileName: c.FileName, Type: "unknown"}
	if a.FileName == "" {
		a.FileName = c.Body
	}
	switch typ {
	case "IMAGE", "STICKER":
		a.Type = "img"
	case "VIDEO":
		a.Type = "video"
	case "AUDIO", "VOICE":
		a.Type = "audio"
	}
	a.IsSticker = typ == "STICKER"
	a.IsVoiceNote = typ == "VOICE"
	if info := c.Info; info != nil {
		a.MimeType = mediacache.ShownType(info.MimeType)
		a.FileSize = info.Size
		if moving, _ := info.Extra["fi.mau.telegram.animated_sticker"].(bool); moving {
			a.Type, a.IsSticker = "img", true
		}
		a.IsGif = !a.IsSticker && (info.MauGIF || info.MimeType == "image/gif")
		if info.Duration > 0 {
			a.Duration = float64(info.Duration) / 1000
		}
		if info.Width > 0 && info.Height > 0 {
			a.Size = &Size{Width: info.Width, Height: info.Height}
		}
		if a.Type == "video" {
			a.PosterImg = string(info.ThumbnailURL)
			if a.PosterImg == "" && info.ThumbnailFile != nil {
				a.PosterImg = string(info.ThumbnailFile.URL)
			}
		}
	}
	return a
}

package localmatrix

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"maunium.net/go/mautrix"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"

	"github.com/hachi-hq/hachi-inbox/bridged/internal/ids"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/store"
)

// Intent is one user acting in rooms: a ghost (someone on the network), the bridge bot, or Me
// (double puppet).
type Intent struct {
	m      *Matrix
	user   id.UserID
	double bool
}

var (
	_ bridgev2.MatrixAPI                       = (*Intent)(nil)
	_ bridgev2.MatrixAPIWithArbitraryRoomState = (*Intent)(nil)
)

func (in *Intent) GetMXID() id.UserID   { return in.user }
func (in *Intent) IsDoublePuppet() bool { return in.double }

// parse makes sure content.Parsed is set (bridgev2 sometimes sends only Raw).
func parse(content *event.Content, evtType event.Type) {
	if content.Parsed != nil {
		return
	}
	if content.VeryRaw == nil && content.Raw != nil {
		content.VeryRaw, _ = json.Marshal(content.Raw)
	}
	if content.VeryRaw != nil {
		_ = content.ParseRaw(evtType)
	}
}

// item is what one Matrix event means for the store.
type item struct {
	event    *store.Event
	reaction *store.Reaction
	edit     *store.Event // ID is the target; Text, Content, Type are the new values
	redacts  string
}

// convert turns a Matrix event into a store change (nothing for events we do not show).
func (in *Intent) convert(ctx context.Context, roomID id.RoomID, evtType event.Type, content *event.Content, tsMS int64, eventID id.EventID) (item, error) {
	if tsMS == 0 {
		tsMS = time.Now().UnixMilli()
	}
	parse(content, evtType)
	switch evtType {
	case event.EventReaction:
		rc, ok := content.Parsed.(*event.ReactionEventContent)
		if !ok {
			return item{}, nil
		}
		return item{reaction: &store.Reaction{EventID: string(eventID), RoomID: string(roomID), TargetID: string(rc.RelatesTo.EventID),
			Sender: string(in.user), Key: rc.RelatesTo.Key, TSMS: tsMS}}, nil
	case event.EventRedaction:
		target := ""
		if rc, ok := content.Parsed.(*event.RedactionEventContent); ok {
			target = string(rc.Redacts)
		}
		return item{redacts: target}, nil
	case event.EventMessage, event.EventSticker, event.EventUnstablePollStart:
	default:
		return item{}, nil
	}
	raw, err := json.Marshal(content)
	if err != nil {
		return item{}, err
	}
	e := &store.Event{ID: string(eventID), RoomID: string(roomID), Sender: string(in.user), TSMS: tsMS, Content: string(raw), IsSender: in.double}
	switch c := content.Parsed.(type) {
	case *event.MessageEventContent:
		if target := c.RelatesTo.GetReplaceID(); target != "" {
			newContent := c.NewContent
			if newContent == nil {
				newContent = c
			}
			rawNew, _ := json.Marshal(newContent)
			typ, text := Describe(evtType, newContent)
			if text == "" && sharesLink(content) {
				text = newContent.Body
			}
			// The media of a share fetched whole in place of its preview (bridgev2's resolve media) is
			// no edit the owner made or sees: the message keeps its edited time.
			if quiet, _ := content.Raw["com.beeper.dont_render_edited"].(bool); quiet {
				tsMS = 0
			}
			return item{edit: &store.Event{ID: string(target), Text: text, Type: typ, Content: string(rawNew), TSMS: tsMS}}, nil
		}
		e.Type, e.Text = Describe(evtType, c)
		if e.Text == "" && sharesLink(content) {
			e.Text = c.Body
		}
		e.ReplyTo = string(c.RelatesTo.GetReplyTo())
		if c.Mentions != nil && (c.Mentions.Room || c.Mentions.Has(Me)) {
			e.MentionsMe = true
		}
	case *event.PollStartEventContent:
		e.Type, e.Text = "TEXT", c.PollStart.Question.Text
	default:
		e.Type = "TEXT"
	}
	return item{event: e}, nil
}

// apply writes a converted event's non-message change.
func (in *Intent) apply(ctx context.Context, it item) error {
	st := in.m.Store
	switch {
	case it.event != nil:
		_, err := st.InsertEvent(ctx, it.event)
		return err
	case it.reaction != nil:
		return st.AddReaction(ctx, *it.reaction)
	case it.edit != nil:
		err := st.EditEvent(ctx, it.edit.ID, it.edit.Text, it.edit.Content, it.edit.Type, it.edit.TSMS)
		if errors.Is(err, store.ErrNotFound) {
			return nil
		}
		return err
	case it.redacts != "":
		if ok, err := st.RemoveReaction(ctx, it.redacts); ok || err != nil {
			return err
		}
		err := st.RedactEvent(ctx, it.redacts)
		if errors.Is(err, store.ErrNotFound) {
			return nil
		}
		return err
	}
	return nil
}

// sharesLink tells Meta's share of a post or reel (external_url beside the content, or beside the
// new content of an edit): its body is the link even on the media fetched whole, where Matrix would
// have the file name (mautrix-meta puts the link in body and leaves filename empty).
func sharesLink(content *event.Content) bool {
	if u, _ := content.Raw["external_url"].(string); u != "" {
		return true
	}
	nc, _ := content.Raw["m.new_content"].(map[string]any)
	u, _ := nc["external_url"].(string)
	return u != ""
}

// Describe is the Beeper message type and the text a message shows. Media keep only a caption
// (Matrix puts the file name in body when there is none).
func Describe(evtType event.Type, c *event.MessageEventContent) (typ, text string) {
	text = c.Body
	if evtType == event.EventSticker {
		return "STICKER", ""
	}
	isMedia := true
	switch c.MsgType {
	case event.MsgImage:
		typ = "IMAGE"
	case event.MsgVideo:
		typ = "VIDEO"
	case event.MsgAudio:
		typ = "AUDIO"
		if c.MSC3245Voice != nil {
			typ = "VOICE"
		}
	case event.MsgFile:
		typ = "FILE"
	case event.MsgNotice:
		typ, isMedia = "NOTICE", false
	case event.MsgLocation:
		typ, isMedia = "LOCATION", false
	default:
		typ, isMedia = "TEXT", false
	}
	if isMedia && (c.FileName == "" || c.FileName == c.Body) {
		text = ""
	}
	return typ, text
}

func (in *Intent) SendMessage(ctx context.Context, roomID id.RoomID, evtType event.Type, content *event.Content, extra *bridgev2.MatrixSendExtra) (*mautrix.RespSendEvent, error) {
	ts := time.Now()
	if extra != nil && !extra.Timestamp.IsZero() {
		ts = extra.Timestamp
	}
	if evtType.IsState() {
		return in.SendState(ctx, roomID, evtType, "", content, ts)
	}
	evtID := id.EventID(ids.Random("$"))
	if extra != nil && extra.MessageMeta != nil && evtType != event.EventRedaction {
		evtID = in.m.GenerateDeterministicEventID(roomID, extra.MessageMeta.Room, extra.MessageMeta.ID, extra.MessageMeta.PartID)
	} else if extra != nil && extra.ReactionMeta != nil && evtType == event.EventReaction {
		r := extra.ReactionMeta
		evtID = id.EventID(ids.Reaction(string(roomID), string(r.MessageID), string(r.MessagePartID), string(r.SenderID), string(r.EmojiID)))
	}
	it, err := in.convert(ctx, roomID, evtType, content, ts.UnixMilli(), evtID)
	if err != nil {
		return nil, err
	}
	if it.event != nil && extra != nil && extra.MessageMeta != nil {
		it.event.NetMsgID = string(extra.MessageMeta.ID)
		it.event.NetPartID = string(extra.MessageMeta.PartID)
	}
	if it.edit != nil {
		// An edit is not a message of its own: its event ID only needs to be unique.
		evtID = id.EventID(ids.Random("$"))
	}
	if err = in.apply(ctx, it); err != nil {
		return nil, err
	}
	in.m.noteActivity(ctx, roomID)
	// Their message ends their typing (bridgev2 says so too, but only for typing it passed on since it started).
	if it.event != nil {
		in.typing(roomID, 0)
	}
	// A picture or a sticker that came now (not history: that is BatchSend) is fetched at once, so it shows
	// without a wait; videos, voice notes and files wait to be opened.
	if it.event != nil && (it.event.Type == "IMAGE" || it.event.Type == "STICKER") && in.m.Hooks.Prefetch != nil {
		if c, ok := content.Parsed.(*event.MessageEventContent); ok {
			uri := string(c.URL)
			if uri == "" && c.File != nil {
				uri = string(c.File.URL)
			}
			if IsDirect(uri) {
				in.m.Hooks.Prefetch(uri)
			}
		}
	}
	return &mautrix.RespSendEvent{EventID: evtID}, nil
}

func (in *Intent) SendState(ctx context.Context, roomID id.RoomID, evtType event.Type, stateKey string, content *event.Content, ts time.Time) (*mautrix.RespSendEvent, error) {
	in.m.applyState(ctx, roomID, evtType, stateKey, content)
	return &mautrix.RespSendEvent{EventID: id.EventID(ids.Random("$"))}, nil
}

// applyState keeps the state the API shows: name, topic, avatar, members, power levels and, with MessageRequests,
// whether the chat is a message request (bridgev2's bridge info, m.bridge and uk.half-shot.bridge alike: the room's
// creation and every UpdateBridgeInfo, which bridgev2 calls when a request is accepted, by a reply or on the network).
func (m *Matrix) applyState(ctx context.Context, roomID id.RoomID, evtType event.Type, stateKey string, content *event.Content) {
	evtType.Class = event.StateEventType
	parse(content, evtType)
	room := string(roomID)
	switch c := content.Parsed.(type) {
	case *event.RoomNameEventContent:
		_ = m.Store.SetRoomField(ctx, room, "name", c.Name)
	case *event.TopicEventContent:
		_ = m.Store.SetRoomField(ctx, room, "topic", c.Topic)
	case *event.RoomAvatarEventContent:
		_ = m.Store.SetRoomField(ctx, room, "avatar", string(c.URL))
	case *event.MemberEventContent:
		user := id.UserID(stateKey)
		if user == "" || user == m.BotMXID() {
			return
		}
		membership := c.Membership
		if membership == event.MembershipInvite {
			// Everyone is auto-joined here (AutoJoinInvites).
			membership = event.MembershipJoin
		}
		_ = m.Store.SetMember(ctx, room, string(user), string(membership), c.Displayname, string(c.AvatarURL))
	case *event.PowerLevelsEventContent:
		raw, _ := json.Marshal(c)
		_ = m.Store.SetRoomField(ctx, room, "power_levels", string(raw))
		_ = m.Store.SetRoomField(ctx, room, "read_only", readOnly(c))
	case *event.BridgeEventContent:
		if m.MessageRequests {
			_ = m.Store.SetRoomField(ctx, room, "message_request", c.Channel.MessageRequest)
		}
	}
}

// readOnly says whether Me may not send messages under these power levels.
func readOnly(pl *event.PowerLevelsEventContent) bool {
	return pl.GetUserLevel(Me) < pl.GetEventLevel(event.EventMessage)
}

// MarkRead is a read receipt: the owner's (double puppet) moves the chat's read marker; anyone
// else's is kept as theirs, for `seen` on the owner's messages. ts is when they read it (bridgev2
// passes the receipt's time, or when it arrived). An event not stored yet is placed by ts.
func (in *Intent) MarkRead(ctx context.Context, roomID id.RoomID, eventID id.EventID, ts time.Time) error {
	if in.double {
		if e, err := in.m.Store.GetEvent(ctx, string(eventID)); err == nil {
			return in.m.Store.MarkRead(ctx, string(roomID), e.SortKey, false)
		}
		return in.m.Store.MarkReadAt(ctx, string(roomID), ts.UnixMilli())
	}
	if in.user == in.m.BotMXID() {
		return nil
	}
	tsMS := int64(0)
	if !ts.IsZero() {
		tsMS = ts.UnixMilli()
	}
	var key int64
	if e, err := in.m.Store.GetEvent(ctx, string(eventID)); err == nil && e.RoomID == string(roomID) {
		key = e.SortKey
	} else if tsMS > 0 {
		if key, err = in.m.Store.SortKeyAt(ctx, string(roomID), tsMS); err != nil {
			return err
		}
	}
	_, err := in.m.Store.SetReceipt(ctx, string(roomID), string(in.user), key, tsMS)
	return err
}

func (in *Intent) MarkUnread(ctx context.Context, roomID id.RoomID, unread bool) error {
	if !in.double {
		return nil
	}
	return in.m.Store.SetInbox(ctx, string(roomID), "marked_unread", unread, false)
}

// MarkTyping is someone typing in a room (bridgev2's typing events; timeout 0: stopped), for the ws hub's chat.typing.
// The owner's own typing on another device and the bridge bot's are not passed on.
func (in *Intent) MarkTyping(ctx context.Context, roomID id.RoomID, typingType bridgev2.TypingType, timeout time.Duration) error {
	in.typing(roomID, timeout)
	return nil
}

func (in *Intent) typing(roomID id.RoomID, timeout time.Duration) {
	if in.double || in.user == in.m.BotMXID() || in.m.Hooks.Typing == nil {
		return
	}
	in.m.Hooks.Typing(string(roomID), string(in.user), timeout)
}

func (in *Intent) DownloadMedia(ctx context.Context, uri id.ContentURIString, file *event.EncryptedFileInfo) ([]byte, error) {
	path, err := in.m.mediaPath(ctx, uri, file)
	if err != nil {
		return nil, err
	}
	return os.ReadFile(path)
}

func (in *Intent) DownloadMediaToFile(ctx context.Context, uri id.ContentURIString, file *event.EncryptedFileInfo, writable bool, callback func(*os.File) error) error {
	path, err := in.m.mediaPath(ctx, uri, file)
	if err != nil {
		return err
	}
	src, err := os.Open(path)
	if err != nil {
		return err
	}
	defer src.Close()
	if !writable {
		return callback(src)
	}
	// A writable copy, so the connector may change it without touching the stored file.
	tmp, err := os.CreateTemp(in.m.CacheDir, "dl-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	if _, err = io.Copy(tmp, src); err != nil {
		return err
	}
	if _, err = tmp.Seek(0, io.SeekStart); err != nil {
		return err
	}
	return callback(tmp)
}

func (m *Matrix) mediaPath(ctx context.Context, uri id.ContentURIString, file *event.EncryptedFileInfo) (string, error) {
	if file != nil && file.URL != "" {
		uri = file.URL
	}
	// A network's media by reference: the media cache's file, fetched now if it is not there.
	if IsDirect(string(uri)) {
		if m.Fetch == nil {
			return "", fmt.Errorf("direct media %s: no cache", uri)
		}
		return m.Fetch(ctx, string(uri))
	}
	media, err := m.Store.GetMedia(ctx, string(uri))
	if err != nil {
		return "", fmt.Errorf("unknown media %s: %w", uri, err)
	}
	return media.Path, nil
}

// MediaURI is the mxc:// URL of a new media file.
func MediaURI() (id.ContentURIString, string) {
	mediaID := ids.Random("m")
	return id.ContentURIString("mxc://" + ids.ServerName + "/" + mediaID), mediaID
}

// SaveMedia stores bytes as a media file of a room (none for avatars) and returns its mxc:// URL.
func SaveMedia(ctx context.Context, st *store.Store, roomID id.RoomID, data []byte, fileName, mimeType string) (id.ContentURIString, error) {
	uri, mediaID := MediaURI()
	path := filepath.Join(st.MediaDir(), mediaID)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return "", err
	}
	return uri, st.PutMedia(ctx, store.Media{MXC: string(uri), Path: path, Mime: mimeType, Name: fileName, Size: int64(len(data)), RoomID: string(roomID)})
}

func (in *Intent) UploadMedia(ctx context.Context, roomID id.RoomID, data []byte, fileName, mimeType string) (id.ContentURIString, *event.EncryptedFileInfo, error) {
	uri, err := SaveMedia(ctx, in.m.Store, roomID, data, fileName, mimeType)
	return uri, nil, err
}

func (in *Intent) UploadMediaStream(ctx context.Context, roomID id.RoomID, size int64, requireFile bool, cb bridgev2.FileStreamCallback) (id.ContentURIString, *event.EncryptedFileInfo, error) {
	// Read and write: a bridge writes the file, then may seek back and read it (mautrix-meta checks what it wrote).
	uri, mediaID := MediaURI()
	path := filepath.Join(in.m.Store.MediaDir(), mediaID)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|os.O_EXCL, 0o600)
	if err != nil {
		return "", nil, err
	}
	res, err := cb(f)
	_ = f.Close()
	if err != nil {
		_ = os.Remove(path)
		return "", nil, err
	}
	if res.ReplacementFile != "" {
		_ = os.Remove(path)
		if err = moveFile(res.ReplacementFile, path); err != nil {
			return "", nil, err
		}
	}
	info, err := os.Stat(path)
	if err != nil {
		return "", nil, err
	}
	err = in.m.Store.PutMedia(ctx, store.Media{MXC: string(uri), Path: path, Mime: res.MimeType, Name: res.FileName, Size: info.Size(), RoomID: string(roomID)})
	return uri, nil, err
}

func moveFile(src, dst string) error {
	if err := os.Rename(src, dst); err == nil {
		return nil
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err = io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	_ = os.Remove(src)
	return out.Close()
}

func (in *Intent) SetDisplayName(ctx context.Context, name string) error {
	return in.m.Store.UpdatePerson(ctx, string(in.user), store.PersonUpdate{Name: &name})
}

func (in *Intent) SetAvatarURL(ctx context.Context, avatarURL id.ContentURIString) error {
	avatar := string(avatarURL)
	return in.m.Store.UpdatePerson(ctx, string(in.user), store.PersonUpdate{Avatar: &avatar})
}

// profile is the part of a Beeper ghost profile we keep.
type profile struct {
	Displayname  *string  `json:"displayname"`
	AvatarURL    *string  `json:"avatar_url"`
	RemoteID     string   `json:"com.beeper.bridge.remote_id"`
	Identifiers  []string `json:"com.beeper.bridge.identifiers"`
	IsNetworkBot bool     `json:"com.beeper.bridge.is_network_bot"`
}

func (in *Intent) setProfile(ctx context.Context, data any, full bool) error {
	raw, err := json.Marshal(data)
	if err != nil {
		return err
	}
	var p profile
	if err = json.Unmarshal(raw, &p); err != nil {
		return err
	}
	u := store.PersonUpdate{IsBot: &p.IsNetworkBot}
	if p.RemoteID != "" {
		u.RemoteID = &p.RemoteID
	}
	if full {
		u.Name, u.Avatar = p.Displayname, p.AvatarURL
	}
	for _, ident := range p.Identifiers {
		scheme, value, _ := strings.Cut(ident, ":")
		switch scheme {
		case "tel":
			u.Phone = &value
		case "mailto", "email":
			u.Email = &value
		case "username":
			u.Username = &value
		}
	}
	return in.m.Store.UpdatePerson(ctx, string(in.user), u)
}

func (in *Intent) SetExtraProfileMeta(ctx context.Context, data any) error {
	return in.setProfile(ctx, data, false)
}

func (in *Intent) SetProfile(ctx context.Context, data any) error {
	return in.setProfile(ctx, data, true)
}

func (in *Intent) CreateRoom(ctx context.Context, req *mautrix.ReqCreateRoom) (id.RoomID, error) {
	roomID := req.BeeperLocalRoomID
	if roomID == "" {
		roomID = id.RoomID(ids.Random("!") + ":" + ids.ServerName)
	}
	r := store.Room{ID: string(roomID), BridgeID: in.m.BridgeID, Name: req.Name, Topic: req.Topic, IsDM: req.IsDirect}
	if key, ok := in.m.portalKey(ctx, roomID); ok {
		r.PortalID, r.Receiver = string(key.ID), string(key.Receiver)
	}
	if t, _ := req.CreationContent["type"].(string); t == string(event.RoomTypeSpace) {
		r.IsSpace = true
	}
	if _, err := in.m.Store.CreateRoom(ctx, r); err != nil {
		return "", err
	}
	if req.PowerLevelOverride != nil {
		in.m.applyState(ctx, roomID, event.StatePowerLevels, "", &event.Content{Parsed: req.PowerLevelOverride})
	}
	for _, evt := range req.InitialState {
		stateKey := ""
		if evt.StateKey != nil {
			stateKey = *evt.StateKey
		}
		in.m.applyState(ctx, roomID, evt.Type, stateKey, &evt.Content)
	}
	members := append(append([]id.UserID{in.user}, req.Invite...), req.BeeperInitialMembers...)
	for _, user := range members {
		if user != in.m.BotMXID() {
			_ = in.m.Store.SetMember(ctx, string(roomID), string(user), string(event.MembershipJoin), "", "")
		}
	}
	in.m.noteActivity(ctx, roomID)
	return roomID, nil
}

func (in *Intent) DeleteRoom(ctx context.Context, roomID id.RoomID, puppetsOnly bool) error {
	in.m.portals.Delete(roomID)
	return in.m.Store.DeleteRoom(ctx, string(roomID))
}

func (in *Intent) EnsureJoined(ctx context.Context, roomID id.RoomID, params ...bridgev2.EnsureJoinedParams) error {
	if in.user == in.m.BotMXID() {
		return nil
	}
	return in.m.Store.SetMember(ctx, string(roomID), string(in.user), string(event.MembershipJoin), "", "")
}

func (in *Intent) EnsureInvited(ctx context.Context, roomID id.RoomID, userID id.UserID) error {
	if userID == in.m.BotMXID() {
		return nil
	}
	return in.m.Store.SetMember(ctx, string(roomID), string(userID), string(event.MembershipJoin), "", "")
}

func (in *Intent) TagRoom(ctx context.Context, roomID id.RoomID, tag event.RoomTag, isTagged bool) error {
	if !in.double {
		return nil
	}
	switch tag {
	case event.RoomTagFavourite:
		return in.m.Store.SetInbox(ctx, string(roomID), "pinned", isTagged, false)
	case event.RoomTagLowPriority:
		// Beeper's archive is the m.lowpriority tag.
		return in.m.Store.SetInbox(ctx, string(roomID), "archived", isTagged, false)
	}
	return nil
}

func (in *Intent) MuteRoom(ctx context.Context, roomID id.RoomID, until time.Time) error {
	if !in.double {
		return nil
	}
	ms := int64(0)
	if until.After(time.Now()) {
		ms = until.UnixMilli()
		if until.Year() > 9000 {
			ms = 1<<62 - 1
		}
	}
	return in.m.Store.SetInbox(ctx, string(roomID), "muted_until_ms", ms, false)
}

func (in *Intent) GetEvent(ctx context.Context, roomID id.RoomID, eventID id.EventID) (*event.Event, error) {
	e, err := in.m.Store.GetEvent(ctx, string(eventID))
	if errors.Is(err, store.ErrNotFound) {
		return nil, mautrix.MNotFound
	} else if err != nil {
		return nil, err
	}
	evtType := event.EventMessage
	if e.Type == "STICKER" {
		evtType = event.EventSticker
	}
	evt := &event.Event{ID: id.EventID(e.ID), RoomID: id.RoomID(e.RoomID), Sender: id.UserID(e.Sender), Timestamp: e.TSMS, Type: evtType,
		Content: event.Content{VeryRaw: json.RawMessage(e.Content)}}
	_ = evt.Content.ParseRaw(evtType)
	return evt, nil
}

func (in *Intent) GetStateEvent(ctx context.Context, roomID id.RoomID, eventType event.Type, stateKey string) (*event.Event, error) {
	return in.m.GetStateEvent(ctx, roomID, eventType, stateKey)
}

// Package localmatrix stands in for a Matrix homeserver so stock bridgev2 network connectors can
// run with no Matrix at all. bridgev2 thinks it creates rooms, sends events and uploads media;
// all of that lands in our store (internal/store) instead. One Matrix per bridge (network).
package localmatrix

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/rs/zerolog"
	"maunium.net/go/mautrix"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/bridgev2/status"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"
	"maunium.net/go/mautrix/mediaproxy"

	"github.com/hachi-hq/hachi-inbox/bridged/internal/ids"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/store"
)

// Me is the one local Matrix user: the person whose accounts these are. bridgev2 sees it as a
// double puppet, so messages they send from their phone come in as theirs.
const Me = id.UserID("@me:" + ids.ServerName)

// Hooks are how the rest of hachi-bridged hears what bridgev2 reports.
type Hooks struct {
	// BridgeState is a login's (or the bridge's) connection state.
	BridgeState func(ctx context.Context, state *status.BridgeState)
	// MessageStatus is the network's answer to an event we queued (send, reaction, ...).
	MessageStatus func(ctx context.Context, st *bridgev2.MessageStatus, info *bridgev2.MessageStatusEventInfo)
	// Activity is any write into a login's rooms (for the first-sync quiet window).
	Activity func(receiver string)
	// HistoryUnread is how many messages of a chat's history the network counts as unread, and
	// whether the owner marked it unread (ok false when the network cannot tell). Used for the
	// first backfill of a chat that bridgev2 does not mark read.
	HistoryUnread func(ctx context.Context, portal networkid.PortalKey) (count int, markedUnread, ok bool)
	// ChatKind is what a chat is beyond one person or a group (store.Room.Kind) and how many people the network says it
	// has (0 when it does not).
	ChatKind func(p *database.Portal) (kind string, members int)
	// Prefetch is a live message's picture by reference (a direct-media URI), to fetch now.
	Prefetch func(uri string)
	// Typing is someone else typing in a room for timeout from now, or stopped (timeout 0): the ws hub's chat.typing.
	Typing func(roomID, user string, timeout time.Duration)
}

type Matrix struct {
	BridgeID string
	// Prefix starts ghost localparts ("whatsapp" → @whatsapp_<id>:hachi.local).
	Prefix   string
	Store    *store.Store
	CacheDir string
	Hooks    Hooks
	// DirectMedia asks the network connector, when it can (bridgev2.DirectMediableNetwork), to give its
	// media by reference (DirectURI) instead of downloading it as it comes: fetched when first shown
	// (internal/mediacache). Set before Start.
	DirectMedia bool
	// Fetch is the local file of a direct-media URI (the media cache's), for a connector that reads media
	// back (DownloadMedia). Set by the app.
	Fetch func(ctx context.Context, uri string) (string, error)
	// Key signs the direct-media references this bridge makes (HMAC-SHA256 with a key kept in the data
	// directory): a reference names a network's media ID, which its connector fetches with the owner's
	// session, so only references made here are taken (anyone else's could name any address). Unsigned tells
	// an unsigned reference made before references were signed, recorded at the first start since
	// (store.CollectUnsignedRefs). Set by the app.
	Key      []byte
	Unsigned func(ctx context.Context, uri string) bool
	// MessageRequests keeps whether each chat is a message request on the network (store.Room.MessageRequest), from
	// bridgev2's bridge info (its channel's com.beeper.message_request), for a network whose connector says so
	// truly (bridges.Network.MessageRequests). Set before Start.
	MessageRequests bool
	// direct: the connector gives media by reference (DirectMedia and it can).
	direct bool

	Br *bridgev2.Bridge

	// portals remembers which portal a deterministic room ID was made for: bridgev2 asks for
	// the ID right before CreateRoom, whose request does not carry the portal key.
	portals sync.Map // id.RoomID -> networkid.PortalKey
}

var (
	_ bridgev2.MatrixConnector                       = (*Matrix)(nil)
	_ bridgev2.MatrixConnectorWithArbitraryRoomState = (*Matrix)(nil)
	_ bridgev2.MatrixConnectorWithEventSizeLimit     = (*Matrix)(nil)
)

func New(bridgeID, prefix string, st *store.Store, cacheDir string, hooks Hooks) *Matrix {
	return &Matrix{BridgeID: bridgeID, Prefix: prefix, Store: st, CacheDir: cacheDir, Hooks: hooks}
}

func (m *Matrix) Init(br *bridgev2.Bridge) { m.Br = br }

// Start turns direct media on for a connector that has it, as bridgev2's own Matrix connector does in its
// Start (after the connector's Init made its message converter, before the connector starts),
// and takes what each chat is from the bridge's portals (before any login connects).
func (m *Matrix) Start(ctx context.Context) error {
	if dmn, ok := m.Br.Network.(bridgev2.DirectMediableNetwork); ok && m.DirectMedia {
		dmn.SetUseDirectMedia()
		m.direct = true
	}
	portals, err := m.Br.DB.Portal.GetAllWithMXID(ctx)
	if err != nil {
		return err
	}
	for _, p := range portals {
		m.keepPortal(ctx, string(p.MXID), p.RoomType == database.RoomTypeSpace, p.MessageRequest, p)
	}
	return nil
}

// keepPortal is the one writer of what a chat is on its network: a space (no chat), a message request, a channel or the
// owner's own notes, and how many people it has. bridgev2 says it only when it changes, so Start says it of every chat.
func (m *Matrix) keepPortal(ctx context.Context, roomID string, space, request bool, p *database.Portal) {
	facts := []any{"is_space", space}
	if p != nil {
		facts = append(facts, "parent_id", string(p.ParentKey.ID))
	}
	if m.MessageRequests && !space {
		facts = append(facts, "message_request", request)
	}
	if m.Hooks.ChatKind != nil && p != nil && !space {
		kind, members := m.Hooks.ChatKind(p)
		facts = append(facts, "kind", kind, "member_count", members)
	}
	for i := 0; i < len(facts); i += 2 {
		if err := m.Store.SetRoomField(ctx, roomID, facts[i].(string), facts[i+1]); err != nil {
			zerolog.Ctx(ctx).Err(err).Any("field", facts[i]).Msg("Failed to keep a chat's fact")
		}
	}
}

// GetEventSizeLimit: this store has no limit. Without a word bridgev2 takes a homeserver's 64 KB and cuts a long
// message's formatted text, then its end.
func (m *Matrix) GetEventSizeLimit(context.Context, id.RoomID) int { return math.MaxInt }

func (m *Matrix) PreStop()           {}
func (m *Matrix) Stop()              {}
func (m *Matrix) ServerName() string { return ids.ServerName }

func (m *Matrix) GetCapabilities() *bridgev2.MatrixCapabilities {
	return &bridgev2.MatrixCapabilities{
		AutoJoinInvites:       true,
		BatchSending:          true,
		ArbitraryMemberChange: true,
		ExtraProfileMeta:      true,
		ReplaceEntireProfile:  true,
	}
}

func (m *Matrix) ghostPrefix() string { return "@" + m.Prefix + "_" }

// BotMXID is the bridge bot. It never shows as a participant.
func (m *Matrix) BotMXID() id.UserID { return id.UserID("@" + m.Prefix + "bot:" + ids.ServerName) }

func (m *Matrix) ParseGhostMXID(userID id.UserID) (networkid.UserID, bool) {
	s := string(userID)
	suffix := ":" + ids.ServerName
	if !strings.HasPrefix(s, m.ghostPrefix()) || !strings.HasSuffix(s, suffix) {
		return "", false
	}
	decoded, err := id.DecodeUserLocalpart(strings.TrimSuffix(strings.TrimPrefix(s, m.ghostPrefix()), suffix))
	if err != nil {
		return "", false
	}
	return networkid.UserID(decoded), true
}

// GhostPrefix is what the user IDs of the network's people start with.
func (m *Matrix) GhostPrefix() string { return m.ghostPrefix() }

func (m *Matrix) FormatGhostMXID(userID networkid.UserID) id.UserID {
	return id.UserID(m.ghostPrefix() + id.EncodeUserLocalpart(string(userID)) + ":" + ids.ServerName)
}

func (m *Matrix) GhostIntent(userID networkid.UserID) bridgev2.MatrixAPI {
	return &Intent{m: m, user: m.FormatGhostMXID(userID)}
}

func (m *Matrix) NewUserIntent(ctx context.Context, userID id.UserID, accessToken string) (bridgev2.MatrixAPI, string, error) {
	if userID != Me {
		return nil, "", errors.New("no such local user " + string(userID))
	}
	return &Intent{m: m, user: Me, double: true}, "local", nil
}

func (m *Matrix) BotIntent() bridgev2.MatrixAPI { return &Intent{m: m, user: m.BotMXID()} }

func (m *Matrix) SendBridgeStatus(ctx context.Context, state *status.BridgeState) error {
	if m.Hooks.BridgeState != nil {
		m.Hooks.BridgeState(ctx, state)
	}
	return nil
}

// DropReply takes the quote off a message the network sent without it (iMessage).
func (m *Matrix) DropReply(ctx context.Context, eventID string) error {
	return m.Store.DropReply(ctx, eventID)
}

func (m *Matrix) SendMessageStatus(ctx context.Context, st *bridgev2.MessageStatus, info *bridgev2.MessageStatusEventInfo) {
	if st == nil || info == nil {
		return
	}
	if m.Hooks.MessageStatus != nil {
		m.Hooks.MessageStatus(ctx, st, info)
	}
}

// DirectPrefix starts every direct-media URI: mxc://hachi.local/d_<network>.<base64url(the network's media
// ID)>.<base64url(its MAC)>. Not a file of ours: the network's reference to its media, fetched when shown
// (internal/mediacache). "." is in neither a network's name nor base64url, so a URI names its bridge
// unambiguously.
const DirectPrefix = "mxc://" + ids.ServerName + "/d_"

// ErrBadReference: a direct-media URI this bridge did not make (a wrong or missing MAC).
var ErrBadReference = errors.New("not a media reference of this bridge")

// macLen is how much of the HMAC a reference carries (128 bits).
const macLen = 16

// mac is a reference's MAC over "<network>.<base64url ID>".
func (m *Matrix) mac(body string) string {
	h := hmac.New(sha256.New, m.Key)
	h.Write([]byte(body))
	return base64.RawURLEncoding.EncodeToString(h.Sum(nil)[:macLen])
}

// DirectPrefixOf starts every direct-media URI of one network (its media, by reference).
func DirectPrefixOf(network string) string { return DirectPrefix + network + "." }

// IsDirect tells a direct-media URI from a file of ours.
func IsDirect(uri string) bool { return strings.HasPrefix(uri, DirectPrefix) }

// DirectNetwork is the network a direct-media URI belongs to ("" when it is not one).
func DirectNetwork(uri string) string {
	if !IsDirect(uri) {
		return ""
	}
	name, _, ok := strings.Cut(strings.TrimPrefix(uri, DirectPrefix), ".")
	if !ok {
		return ""
	}
	return name
}

// GenerateContentURI is the URI of a network's media by reference, signed (with direct media on).
func (m *Matrix) GenerateContentURI(ctx context.Context, mediaID networkid.MediaID) (id.ContentURIString, error) {
	if !m.direct {
		return "", bridgev2.ErrDirectMediaNotEnabled
	}
	if len(m.Key) == 0 {
		return "", errors.New("direct media: no signing key")
	}
	body := m.Prefix + "." + base64.RawURLEncoding.EncodeToString(mediaID)
	return id.ContentURIString(DirectPrefix + body + "." + m.mac(body)), nil
}

// ParseContentURI is the network's media ID in one of this bridge's direct-media URIs: one it signed, or an
// unsigned one recorded from before signing. Turning direct media off (a rollback) only stops new
// references; those already shown keep being read.
func (m *Matrix) ParseContentURI(ctx context.Context, uri id.ContentURIString) (networkid.MediaID, error) {
	rest, ok := strings.CutPrefix(string(uri), DirectPrefix+m.Prefix+".")
	if !ok {
		return nil, ErrBadReference
	}
	encoded, sig, signed := strings.Cut(rest, ".")
	switch {
	case signed && len(m.Key) > 0 && hmac.Equal([]byte(sig), []byte(m.mac(m.Prefix+"."+encoded))):
	case !signed && m.Unsigned != nil && m.Unsigned(ctx, string(uri)):
	default:
		return nil, ErrBadReference
	}
	mediaID, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil || len(mediaID) == 0 {
		return nil, ErrBadReference
	}
	return mediaID, nil
}

// Download asks the network for the media a direct-media URI names (its connector's Download).
func (m *Matrix) Download(ctx context.Context, uri string) (mediaproxy.GetMediaResponse, error) {
	mediaID, err := m.ParseContentURI(ctx, id.ContentURIString(uri))
	if err != nil {
		return nil, err
	}
	dmn, ok := m.Br.Network.(bridgev2.DirectMediableNetwork)
	if !ok {
		return nil, bridgev2.ErrDirectMediaNotEnabled
	}
	return dmn.Download(m.Br.Log.With().Str("action", "direct media").Logger().WithContext(ctx), mediaID, nil)
}

func (m *Matrix) GetPowerLevels(ctx context.Context, roomID id.RoomID) (*event.PowerLevelsEventContent, error) {
	levels := &event.PowerLevelsEventContent{}
	if r, err := m.Store.GetRoom(ctx, string(roomID)); err == nil && r.PowerLevels != "" {
		_ = json.Unmarshal([]byte(r.PowerLevels), levels)
	}
	if levels.Users == nil {
		levels.Users = map[id.UserID]int{}
	}
	if _, ok := levels.Users[m.BotMXID()]; !ok {
		levels.Users[m.BotMXID()] = 100
	}
	return levels, nil
}

func (m *Matrix) GetMembers(ctx context.Context, roomID id.RoomID) (map[id.UserID]*event.MemberEventContent, error) {
	members, err := m.Store.AllMembers(ctx, string(roomID))
	if err != nil {
		return nil, err
	}
	out := make(map[id.UserID]*event.MemberEventContent, len(members))
	for _, mem := range members {
		out[id.UserID(mem.UserID)] = &event.MemberEventContent{
			Membership:  event.Membership(mem.Membership),
			Displayname: mem.Name,
			AvatarURL:   id.ContentURIString(mem.Avatar),
		}
	}
	return out, nil
}

func (m *Matrix) GetMemberInfo(ctx context.Context, roomID id.RoomID, userID id.UserID) (*event.MemberEventContent, error) {
	members, err := m.GetMembers(ctx, roomID)
	if err != nil {
		return nil, err
	}
	if mem, ok := members[userID]; ok {
		return mem, nil
	}
	return &event.MemberEventContent{Membership: event.MembershipLeave}, nil
}

// GetStateEvent answers the few state lookups bridgev2 makes (power levels, members, name).
func (m *Matrix) GetStateEvent(ctx context.Context, roomID id.RoomID, evtType event.Type, stateKey string) (*event.Event, error) {
	var parsed any
	switch evtType {
	case event.StatePowerLevels:
		pl, _ := m.GetPowerLevels(ctx, roomID)
		parsed = pl
	case event.StateMember:
		mem, _ := m.GetMemberInfo(ctx, roomID, id.UserID(stateKey))
		parsed = mem
	case event.StateRoomName:
		r, err := m.Store.GetRoom(ctx, string(roomID))
		if err != nil {
			return nil, mautrix.MNotFound
		}
		parsed = &event.RoomNameEventContent{Name: r.Name}
	default:
		return nil, mautrix.MNotFound
	}
	evtType.Class = event.StateEventType
	return &event.Event{Type: evtType, RoomID: roomID, StateKey: &stateKey, Content: event.Content{Parsed: parsed}}, nil
}

// BatchSend writes backfilled history. Its read state:
//   - MarkReadBy set (bridgev2: the chat is read on the network): all of it is read.
//   - Older history into a chat that has messages: read; what is unread is at the new end.
//   - The first history of a chat bridgev2 does not mark read: bridgev2 only knows "not read", so
//     the network says how many (HistoryUnread), and only that many of the newest messages stay
//     unread. Otherwise a WhatsApp group with 3 unread would show all 100 backfilled as unread.
func (m *Matrix) BatchSend(ctx context.Context, roomID id.RoomID, req *mautrix.ReqBeeperBatchSend, extras []*bridgev2.MatrixSendExtra) (*mautrix.RespBeeperBatchSend, error) {
	resp := &mautrix.RespBeeperBatchSend{EventIDs: make([]id.EventID, len(req.Events))}
	hadEvents, err := m.Store.HasEvents(ctx, string(roomID))
	if err != nil {
		return nil, err
	}
	markRead := req.MarkReadBy != "" || (hadEvents && !req.Forward)
	var msgs []*store.Event
	for i, evt := range req.Events {
		if evt.ID == "" {
			evt.ID = id.EventID(ids.Random("$"))
		}
		resp.EventIDs[i] = evt.ID
		var extra *bridgev2.MatrixSendExtra
		if i < len(extras) {
			extra = extras[i]
		}
		ts := evt.Timestamp
		if ts == 0 && extra != nil {
			ts = extra.Timestamp.UnixMilli()
		}
		in := &Intent{m: m, user: evt.Sender, double: evt.Sender == Me}
		item, err := in.convert(ctx, roomID, evt.Type, &evt.Content, ts, evt.ID)
		if err != nil {
			return nil, err
		}
		switch {
		case item.event != nil:
			if extra != nil && extra.MessageMeta != nil {
				item.event.NetMsgID, item.event.NetPartID = string(extra.MessageMeta.ID), string(extra.MessageMeta.PartID)
			}
			msgs = append(msgs, item.event)
		case item.reaction != nil:
			// Reactions need their target stored first: flush what came before.
			if _, err = m.Store.InsertEvents(ctx, msgs, markRead, true); err != nil {
				return nil, err
			}
			msgs = nil
			if err = in.apply(ctx, item); err != nil {
				return nil, err
			}
		default:
			if err = in.apply(ctx, item); err != nil {
				return nil, err
			}
		}
	}
	if _, err = m.Store.InsertEvents(ctx, msgs, markRead, true); err != nil {
		return nil, err
	}
	if !markRead && !hadEvents && m.Hooks.HistoryUnread != nil {
		if key, ok := m.portalKey(ctx, roomID); ok {
			if n, marked, ok := m.Hooks.HistoryUnread(ctx, key); ok {
				if err = m.Store.KeepNewestUnread(ctx, string(roomID), n); err != nil {
					return nil, err
				}
				if marked {
					if err = m.Store.SetInbox(ctx, string(roomID), "marked_unread", true, false); err != nil {
						return nil, err
					}
				}
			}
		}
	}
	m.noteActivity(ctx, roomID)
	return resp, nil
}

func (m *Matrix) GenerateDeterministicRoomID(key networkid.PortalKey) id.RoomID {
	roomID := id.RoomID(ids.Room(m.BridgeID, string(key.ID), string(key.Receiver)))
	m.portals.Store(roomID, key)
	return roomID
}

func (m *Matrix) GenerateDeterministicEventID(roomID id.RoomID, _ networkid.PortalKey, messageID networkid.MessageID, partID networkid.PartID) id.EventID {
	return id.EventID(ids.Event(string(roomID), string(messageID), string(partID)))
}

// GenerateReactionEventID is a reaction's event ID, from what it reacts to. bridgev2's backfill passes no target when a
// reaction names a part of its message that the batch does not have (portalbackfill.go compileBatchMessage, upstream's
// "TODO warning log and/or skip reaction?"): Instagram's backfill did so on dev (2026-11-23) and the whole batch failed
// on a nil pointer. Such a reaction gets an ID of its own instead.
func (m *Matrix) GenerateReactionEventID(roomID id.RoomID, target *database.Message, sender networkid.UserID, emojiID networkid.EmojiID) id.EventID {
	if target == nil {
		return id.EventID(ids.Random("$"))
	}
	return id.EventID(ids.Reaction(string(roomID), string(target.ID), string(target.PartID), string(sender), string(emojiID)))
}

// portalKey is the portal a room belongs to, from memory or bridgev2's database.
func (m *Matrix) portalKey(ctx context.Context, roomID id.RoomID) (networkid.PortalKey, bool) {
	if v, ok := m.portals.Load(roomID); ok {
		return v.(networkid.PortalKey), true
	}
	if m.Br == nil {
		return networkid.PortalKey{}, false
	}
	p, err := m.Br.GetPortalByMXID(ctx, roomID)
	if err != nil || p == nil {
		return networkid.PortalKey{}, false
	}
	m.portals.Store(roomID, p.PortalKey)
	return p.PortalKey, true
}

func (m *Matrix) noteActivity(ctx context.Context, roomID id.RoomID) {
	if m.Hooks.Activity == nil {
		return
	}
	if key, ok := m.portalKey(ctx, roomID); ok {
		m.Hooks.Activity(string(key.Receiver))
	}
}

// Hachi: calls and whether they were missed, a like on an own status, and a message that cannot be read, as facts
// (bridged/msgpart). And the picture of an event, on the event.
package connector

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"sync"
	"time"

	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/bridgev2/simplevent"
	"maunium.net/go/mautrix/event"

	"go.mau.fi/mautrix-whatsapp/pkg/msgconv"
	"go.mau.fi/mautrix-whatsapp/pkg/waid"

	"github.com/hachi-hq/hachi-inbox/bridged/msgpart"
)

// callLog remembers the calls that have not ended, by ID. Lost at a restart: such a call stays a plain call.
type callLog struct {
	sync.Mutex
	open map[string]*openCall
}

type openCall struct {
	video, group bool
	began        time.Time
	line         *simplevent.Message[string] // nil: too old to show
}

// followFacts takes what handleWAEvent drops or cannot name: how a call goes on, and a like on an own status.
func (wa *WhatsAppClient) followFacts(ctx context.Context, rawEvt any) {
	switch evt := rawEvt.(type) {
	case *events.CallOffer:
		_, video := evt.Data.GetOptionalChildByTag("video")
		wa.calls.offer(evt.CallID, video, !evt.GroupJID.IsEmpty(), evt.Timestamp)
	case *events.CallOfferNotice:
		wa.calls.offer(evt.CallID, evt.Media == "video", evt.Type == "group" || !evt.GroupJID.IsEmpty(), evt.Timestamp)
	case *events.CallTerminate:
		ms, _ := strconv.Atoi(evt.Data.AttrGetter().OptionalString("duration"))
		if line := wa.calls.end(evt.CallID, evt.Reason, ms/1000, evt.Timestamp); line != nil {
			wa.UserLogin.QueueRemoteEvent(line)
		}
	case *events.Message:
		if like := wa.statusLike(ctx, evt); like != nil {
			wa.UserLogin.QueueRemoteEvent(like)
		}
	}
}

func (l *callLog) offer(id string, video, group bool, at time.Time) {
	l.Lock()
	defer l.Unlock()
	if l.open == nil {
		l.open = map[string]*openCall{}
	}
	for old, call := range l.open {
		if at.Sub(call.began) > 24*time.Hour {
			delete(l.open, old)
		}
	}
	if l.open[id] == nil {
		l.open[id] = &openCall{video: video, group: group, began: at}
	}
}

// show gives line, the message of call id, its kind and keeps it for the result.
func (l *callLog) show(id string, line *simplevent.Message[string]) *simplevent.Message[string] {
	l.Lock()
	defer l.Unlock()
	kind := msgpart.Call
	if call := l.open[id]; call != nil {
		call.line = line
		if kind = msgpart.CallKind(call.video, false); call.group {
			kind = msgpart.GroupCall
		}
	}
	line.ConvertMessageFunc = func(context.Context, *bridgev2.Portal, bridgev2.MatrixAPI, string) (*bridgev2.ConvertedMessage, error) {
		return &bridgev2.ConvertedMessage{Parts: []*bridgev2.ConvertedMessagePart{msgpart.Of(kind, "")}}, nil
	}
	return line
}

// end is the edit that says call id was missed, or how many seconds it was. nil: neither is certain, the line stays a plain call.
func (l *callLog) end(id, reason string, seconds int, at time.Time) *simplevent.Message[string] {
	l.Lock()
	defer l.Unlock()
	call := l.open[id]
	delete(l.open, id)
	if call == nil || call.line == nil {
		return nil
	}
	missed := reason == "timeout" && !call.group && !call.line.Sender.IsFromMe
	if !missed && seconds <= 0 {
		return nil
	}
	kind := msgpart.CallKind(call.video, missed)
	if call.group {
		kind = msgpart.GroupCall
	}
	meta := call.line.EventMeta
	meta.Type, meta.CreatePortal, meta.Timestamp, meta.StreamOrder = bridgev2.RemoteEventEdit, false, at, 0
	return &simplevent.Message[string]{
		EventMeta:     meta,
		ID:            call.line.ID + "-end",
		TargetMessage: call.line.ID,
		ConvertEditFunc: func(_ context.Context, _ *bridgev2.Portal, _ bridgev2.MatrixAPI, existing []*database.Message, _ string) (*bridgev2.ConvertedEdit, error) {
			edit := msgpart.Of(kind, msgpart.Length(seconds)).ToEditPart(existing[0])
			edit.TopLevelExtra = map[string]any{"com.beeper.dont_render_edited": true}
			return &bridgev2.ConvertedEdit{ModifiedParts: []*bridgev2.ConvertedEditPart{edit}}, nil
		},
	}
}

// statusLike is the message for a reaction to an own status, in the chat with the one who reacted. nil: evt is not one.
func (wa *WhatsAppClient) statusLike(ctx context.Context, evt *events.Message) *simplevent.PreConvertedMessage {
	like := evt.Message.GetReactionMessage()
	if evt.Info.Chat != types.StatusBroadcastJID || evt.Info.IsFromMe || like.GetText() == "" {
		return nil
	}
	if owner, err := types.ParseJID(like.GetKey().GetParticipant()); err != nil || !owner.IsEmpty() && !wa.IsOwnJID(owner) {
		return nil
	}
	sender := wa.maybeConvertJIDToLID(ctx, evt.Info.Sender.ToNonAD())
	return &simplevent.PreConvertedMessage{
		EventMeta: simplevent.EventMeta{
			Type:         bridgev2.RemoteEventMessage,
			PortalKey:    wa.makeWAPortalKey(sender),
			Sender:       wa.makeEventSender(ctx, sender),
			CreatePortal: true,
			Timestamp:    evt.Info.Timestamp,
			StreamOrder:  evt.Info.Timestamp.Unix(),
		},
		ID:   waid.MakeFakeMessageID(sender, sender, "status-"+evt.Info.ID),
		Data: &bridgev2.ConvertedMessage{Parts: []*bridgev2.ConvertedMessagePart{msgpart.Of(msgpart.StoryReaction, like.GetText())}},
	}
}

// unreadable is the content of a message that WhatsApp did not let this device read. It says why in extra.
func unreadable(why events.UnavailableType, extra map[string]any) *event.MessageEventContent {
	kind := msgpart.Unreadable
	if why == events.UnavailableTypeViewOnce {
		kind = msgpart.ViewOnce
	}
	part := msgpart.Of(kind, "")
	extra[msgpart.Key] = part.Extra[msgpart.Key]
	return part.Content
}

// coverEvent puts evt, when it is the picture of an event, on the event's own message. false: evt is another message, or we do
// not have that event: it is shown as a message.
func (evt *WAMessageEvent) coverEvent(ctx context.Context, portal *bridgev2.Portal) bool {
	of := msgconv.CoveredEvent(ctx, evt.wa.Client, &evt.Info, evt.Message)
	if of == "" {
		return false
	}
	res := portal.Internal().HandleRemoteEdit(ctx, evt.wa.UserLogin, &coverEdit{evt, of})
	return res.Success && !res.Ignored
}

// coverEdit is evt, the picture of an event, as an edit of that event.
type coverEdit struct {
	*WAMessageEvent
	of networkid.MessageID
}

func (evt *coverEdit) GetType() bridgev2.RemoteEventType     { return bridgev2.RemoteEventEdit }
func (evt *coverEdit) GetTargetMessage() networkid.MessageID { return evt.of }

func (evt *coverEdit) ConvertEdit(ctx context.Context, portal *bridgev2.Portal, intent bridgev2.MatrixAPI, existing []*database.Message) (*bridgev2.ConvertedEdit, error) {
	card, said := evt.wa.stored(ctx, portal, existing[0])
	if !isEvent(said) {
		return nil, fmt.Errorf("%w (no event)", bridgev2.ErrIgnoringRemoteEvent)
	}
	part := evt.wa.coverOf(ctx, portal, intent, evt.of, evt.MsgEvent, evt.isViewOnce(), false)
	if part == nil {
		return nil, fmt.Errorf("%w (no picture)", bridgev2.ErrIgnoringRemoteEvent)
	}
	part.Content, part.Extra = msgconv.WithPicture(card, part.Content), map[string]any{msgpart.Key: said}
	edit := part.ToEditPart(existing[0])
	edit.TopLevelExtra = map[string]any{"com.beeper.dont_render_edited": true}
	return &bridgev2.ConvertedEdit{ModifiedParts: []*bridgev2.ConvertedEditPart{edit}}, nil
}

func isEvent(said msgpart.Content) bool {
	return said.Kind == msgpart.Event || said.Kind == msgpart.CallScheduled
}

// coverOf is the picture evt as one of the message of: under that name it is fetched later. nil: evt has none.
func (wa *WhatsAppClient) coverOf(ctx context.Context, portal *bridgev2.Portal, intent bridgev2.MatrixAPI, of networkid.MessageID, evt *events.Message, isViewOnce, isBackfill bool) *bridgev2.ConvertedMessagePart {
	id, err := waid.ParseMessageID(of)
	if err != nil {
		return nil
	}
	ctx = context.WithValue(ctx, msgconv.ContextKeyEditTargetID, id.ID)
	part := wa.Main.MsgConv.ToMatrix(ctx, portal, wa.Client, intent, evt.Message, evt.RawMessage, &evt.Info, isViewOnce, isBackfill, nil).Parts[0]
	if part.Content.MsgType != event.MsgImage {
		return nil
	}
	return part
}

// stored is a message as it is now, and what is said about it. Of one that is gone, nothing.
func (wa *WhatsAppClient) stored(ctx context.Context, portal *bridgev2.Portal, msg *database.Message) (*event.MessageEventContent, msgpart.Content) {
	var said struct {
		Content msgpart.Content `json:"im.hachi.content"`
	}
	evt, err := wa.Main.Bridge.Bot.GetEvent(ctx, portal.MXID, msg.MXID)
	if err != nil {
		return nil, said.Content
	}
	content, ok := evt.Content.Parsed.(*event.MessageEventContent)
	if !ok || json.Unmarshal(evt.Content.VeryRaw, &said) != nil {
		return nil, msgpart.Content{}
	}
	return content, said.Content
}

// keepCover keeps the picture that an event has when an edit, which does not bring it, changes the event's words.
func (wa *WhatsAppClient) keepCover(ctx context.Context, portal *bridgev2.Portal, existing *database.Message, part *bridgev2.ConvertedMessagePart) {
	if !isEvent(msgpart.From(part.Extra)) || part.Content.MsgType == event.MsgImage {
		return
	}
	if was, _ := wa.stored(ctx, portal, existing); was != nil && was.MsgType == event.MsgImage {
		part.Content = msgconv.WithPicture(part.Content, was)
	}
}

// cover is msg, the picture evt of the event of, in a chat's history.
type cover struct {
	msg *bridgev2.BackfillMessage
	of  networkid.MessageID
	evt *events.Message
}

// putCovers puts each cover on its event, when that is in messages too. The others stay messages.
func (wa *WhatsAppClient) putCovers(ctx context.Context, portal *bridgev2.Portal, messages []*bridgev2.BackfillMessage, covers []cover) []*bridgev2.BackfillMessage {
	for _, c := range covers {
		i := slices.IndexFunc(messages, func(m *bridgev2.BackfillMessage) bool { return m.ID == c.of })
		if i < 0 || !isEvent(msgpart.From(messages[i].Parts[0].Extra)) {
			continue
		}
		part := wa.coverOf(ctx, portal, wa.Main.Bridge.Bot, c.of, c.evt, false, true)
		if part == nil {
			continue
		}
		on := messages[i]
		on.Parts[0].Content = msgconv.WithPicture(on.Parts[0].Content, part.Content)
		on.Parts[0].DBMetadata.(*waid.MessageMetadata).CopyFrom(part.DBMetadata)
		on.Reactions = append(on.Reactions, c.msg.Reactions...)
		messages = slices.DeleteFunc(messages, func(m *bridgev2.BackfillMessage) bool { return m == c.msg })
	}
	return messages
}

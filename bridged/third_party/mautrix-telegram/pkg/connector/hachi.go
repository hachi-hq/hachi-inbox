// Hachi: what a Telegram message is and answers, as facts (bridged/msgpart), where this package has an English sentence or
// nothing. And what a message shows beside its words: buttons, the name of a song, a custom emoji as a plain one.
package connector

import (
	"cmp"
	"context"
	"hash"
	"math"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/rs/zerolog"
	"go.mau.fi/util/exsync"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/bridgev2/simplevent"
	"maunium.net/go/mautrix/event"

	"go.mau.fi/mautrix-telegram/pkg/gotd/tg"

	"github.com/hachi-hq/hachi-inbox/bridged/msgpart"
	"github.com/hachi-hq/hachi-inbox/bridged/third_party/mautrix-telegram/pkg/connector/emojis"
	"github.com/hachi-hq/hachi-inbox/bridged/third_party/mautrix-telegram/pkg/connector/ids"
)

// addFacts says what msg is, in place of the English line for it. What an edit can change goes into hasher too, and nothing
// that we had to ask for: without that answer the next time, the message is still the same one.
func (tc *TelegramClient) addFacts(ctx context.Context, portal *bridgev2.Portal, intent bridgev2.MatrixAPI, cm *bridgev2.ConvertedMessage, msg *tg.Message, hasher hash.Hash) {
	part := cm.Parts[len(cm.Parts)-1]
	kind, words, named := describe(msg.Media)
	live, isLive := msg.Media.(*tg.MessageMediaGeoLive)
	text, entities := msg.Message, msg.Entities
	if masked := loginCode.ReplaceAllStringFunc(text, hideDigits); masked != text && !msg.Out && isUser(msg.PeerID, 777000) {
		kind, text, named = msgpart.LoginCode, masked, true
	}
	if !named && part.Content.MsgType == event.MsgNotice {
		kind, named = msgpart.Unknown, true
		switch msg.Media.(type) {
		case *tg.MessageMediaPhoto, *tg.MessageMediaDocument, *tg.MessageMediaWebPage, *tg.MessageMediaPaidMedia:
			kind = msgpart.MediaFailed
		}
	}
	if named {
		hasher.Write([]byte(words))
		card := msg.Media
		switch m := card.(type) {
		case *tg.MessageMediaStory:
			card = tc.withStory(ctx, m)
			if _, words, _ = describe(card); !m.ViaMention {
				words = msgpart.Lines(tc.peerName(ctx, m.Peer), words)
			}
		case *tg.MessageMediaGiveawayResults:
			words = msgpart.Lines(words, tc.winners(ctx, m.Winners))
		}
		content := tc.parseBodyAndHTML(ctx, text, entities)
		msgpart.AddLine(content, words, "")
		part = &bridgev2.ConvertedMessagePart{Type: event.EventMessage, Content: content, Extra: part.Extra}
		if picture := tc.picture(ctx, portal, intent, msg, card); picture != nil { // the words are its caption
			picture.Type, picture.Content.FileName = event.EventMessage, picture.Content.GetFileName()
			picture.Content.Body, picture.Content.Format, picture.Content.FormattedBody = content.Body, content.Format, content.FormattedBody
			part = picture
		}
		cm.Parts = []*bridgev2.ConvertedMessagePart{part}
	}
	if m, ok := msg.Media.(*tg.MessageMediaDocument); ok && part.Content.MsgType == event.MsgAudio && songName(m) != "" {
		name := songName(m) + path.Ext(part.Content.GetFileName())
		if part.Content.GetCaption() == "" {
			part.Content.Body = name
		}
		part.Content.FileName = name
	}
	say := msgpart.Content{Kind: kind}
	if to, ok := msg.ReplyTo.(*tg.MessageReplyStoryHeader); ok {
		say.About = tc.storyReply(ctx, portal, intent, to)
	}
	if msg.Post {
		say.Post = tc.post(ctx, msg)
	}
	if part.Content.MsgType == event.MsgLocation {
		part.Content.Info = tc.mapPicture(ctx, portal, intent, msg)
	}
	if isLive {
		say.Kind = msgpart.LiveLocation
		if live.Period != foreverPeriod {
			say.At = time.Unix(int64(msg.Date+live.Period), 0)
		}
		hasher.Write(strconv.AppendInt(nil, int64(live.Period), 10)) // it changes when the sharing is stopped
	}
	if g, ok := msg.Media.(interface{ GetUntilDate() int }); ok { // a giveaway
		say.At = time.Unix(int64(g.GetUntilDate()), 0)
	}
	if g, ok := msg.Media.(interface{ GetMonths() (int, bool) }); ok {
		say.Months, _ = g.GetMonths()
	}
	lines, asks := buttons(msg.ReplyMarkup)
	say.Kind = cmp.Or(say.Kind, asks)
	if len(lines) > 0 && part.Type == event.EventSticker {
		part.Type, part.Content.MsgType = event.EventMessage, event.MsgImage
	}
	if len(lines) > 0 && part.Content.MsgType.IsMedia() && part.Content.GetCaption() == "" {
		part.Content.FileName, part.Content.Body = part.Content.GetFileName(), ""
	}
	for _, b := range lines {
		hasher.Write([]byte(b.Text + b.Link + b.Code))
		msgpart.AddChip(part.Content, b)
	}
	if say.Kind != "" || say.About != nil || say.Post != nil {
		msgpart.Say(part, say)
	}
}

// loginCode is a code Telegram sends to log in with: it is for the one who logs in, not for everyone who sees the inbox.
var loginCode = regexp.MustCompile(`\b\d{5,6}\b`)

func hideDigits(code string) string { return strings.Repeat("•", len(code)) }

func isUser(peer tg.PeerClass, id int64) bool {
	user, ok := peer.(*tg.PeerUser)
	return ok && user.UserID == id
}

// describe names the kinds that this package has no converter for, or only an English one, in the network's own words.
func describe(media tg.MessageMediaClass) (kind msgpart.Kind, words string, ok bool) {
	var lines []string
	switch m := media.(type) {
	case *tg.MessageMediaToDo:
		kind, lines = msgpart.Checklist, []string{m.Todo.Title.Text}
		for _, item := range m.Todo.List {
			box := "[ ] "
			if slices.ContainsFunc(m.Completions, func(c tg.TodoCompletion) bool { return c.ID == item.ID }) {
				box = "[x] "
			}
			lines = append(lines, box+item.Title.Text)
		}
	case *tg.MessageMediaPoll:
		kind, lines = msgpart.Poll, []string{m.Poll.Question.Text}
		for _, answer := range m.Poll.Answers {
			lines = append(lines, "- "+answer.GetText().Text)
		}
	case *tg.MessageMediaInvoice:
		kind, lines = msgpart.Invoice, []string{m.Title, m.Description, amount(m.TotalAmount, m.Currency)}
	case *tg.MessageMediaGiveaway:
		kind, lines = msgpart.Giveaway, []string{m.PrizeDescription, prize(m.Months, m.Stars), "× " + strconv.Itoa(m.Quantity)}
	case *tg.MessageMediaGiveawayResults:
		kind, lines = msgpart.GiveawayResult, []string{m.PrizeDescription, prize(m.Months, m.Stars), "🏆 " + strconv.Itoa(m.WinnersCount)}
	case *tg.MessageMediaPaidMedia:
		if len(bought(m)) > 0 {
			return "", "", false
		}
		kind, lines = msgpart.PaidMedia, []string{amount(m.StarsAmount, stars)}
		if n := len(m.ExtendedMedia); n > 1 {
			lines = append(lines, "× "+strconv.Itoa(n))
		}
	case *tg.MessageMediaVideoStream:
		kind = msgpart.Live
	case *tg.MessageMediaStory:
		kind = msgpart.Story
		if m.ViaMention {
			kind = msgpart.StoryMention
		}
		switch story := m.Story.(type) {
		case *tg.StoryItemDeleted:
			kind = msgpart.StoryExpired
		case *tg.StoryItem:
			lines = []string{story.Caption}
		}
	case *tg.MessageMediaContact:
		kind, lines = msgpart.Contact, []string{strings.TrimSpace(m.FirstName + " " + m.LastName)}
		if m.PhoneNumber != "" {
			lines = append(lines, "+"+strings.TrimPrefix(m.PhoneNumber, "+"))
		}
	case ttlable:
		if ttl, _ := m.GetTTLSeconds(); ttl != telegramViewOnceTTL {
			return "", "", false
		}
		kind = msgpart.ViewOnce
		if doc, ok := media.(*tg.MessageMediaDocument); ok && doc.Voice {
			kind = msgpart.ViewOnceVoice
		}
	default:
		return "", "", false
	}
	return kind, msgpart.Lines(lines...), true
}

// stars is the currency code of Telegram's own.
const stars = "XTR"

// foreverPeriod is the time of a live place that is shared until someone stops it.
const foreverPeriod = 0x7fffffff

// amount is a sum that Telegram gives in the smallest unit of its currency ("12.50 EUR"), "" for none.
func amount(total int64, currency string) string {
	digits := 2
	switch {
	case total <= 0 || currency == "":
		return ""
	case currency == stars:
		return "⭐ " + strconv.FormatInt(total, 10)
	case strings.Contains("BIF CLP DJF GNF ISK JPY KMF KRW MGA PYG RWF UGX VND VUV XAF XOF XPF", currency):
		digits = 0
	case strings.Contains("BHD IQD JOD KWD LYD OMR TND", currency):
		digits = 3
	}
	return strconv.FormatFloat(float64(total)/math.Pow10(digits), 'f', digits, 64) + " " + currency
}

// prize is what a giveaway gives: Telegram Premium or stars.
func prize(months int, count int64) string {
	if months > 0 {
		return "Telegram Premium"
	}
	return amount(count, stars)
}

// songName is what a player shows for an audio file that is a song.
func songName(m *tg.MessageMediaDocument) string {
	doc, _ := m.Document.(*tg.Document)
	if doc == nil {
		return ""
	}
	for _, attr := range doc.Attributes {
		if a, ok := attr.(*tg.DocumentAttributeAudio); ok && !a.Voice && a.Title != "" {
			if a.Performer == "" {
				return a.Title
			}
			return a.Performer + " - " + a.Title
		}
	}
	return ""
}

// buttons is one line for each button under a message, and what a keyboard asks the customer for. A key of a keyboard sends its
// words; what else a button does, only Telegram can do.
func buttons(markup tg.ReplyMarkupClass) (lines []msgpart.Chip, asks msgpart.Kind) {
	switch m := markup.(type) {
	case *tg.ReplyInlineMarkup:
		for _, row := range m.Rows {
			for _, b := range row.Buttons {
				line := msgpart.Chip{Kind: msgpart.Button, Text: b.Text}
				switch t := b.Type.(type) {
				case *tg.InlineButtonTypeURL:
					line.Link = t.URL
				case *tg.InlineButtonTypeURLAuth:
					line.Link = t.URL
				case *tg.InlineButtonTypeCopy:
					line.Code = t.CopyText
				}
				lines = append(lines, line)
			}
		}
	case *tg.ReplyKeyboardMarkup:
		for _, row := range m.Rows {
			for _, b := range row.Buttons {
				line := msgpart.Chip{Kind: msgpart.Button, Text: b.Text}
				switch b.Type.(type) {
				case *tg.ButtonTypeDefault:
					line.Kind = msgpart.Reply
				case *tg.ButtonTypeRequestPhone:
					asks = msgpart.PhoneRequest
				case *tg.ButtonTypeRequestGeoLocation:
					asks = msgpart.LocationRequest
				}
				lines = append(lines, line)
			}
		}
	}
	return lines, asks
}

// queueServiceFacts sends the line for the service messages that are a call, a payment or a gift. false: msg is another one.
func (tc *TelegramClient) queueServiceFacts(msg *tg.MessageService, meta simplevent.EventMeta) (bool, error) {
	part := serviceFacts(msg)
	if part == nil {
		switch msg.Action.(type) {
		case *tg.MessageActionSetChatTheme, *tg.MessageActionSetChatWallPaper: // how the chat looks in Telegram says nothing here
			return true, nil
		}
		return false, nil
	}
	return true, resultToError(tc.main.Bridge.QueueRemoteEvent(tc.userLogin, &simplevent.PreConvertedMessage{
		EventMeta: meta.WithType(bridgev2.RemoteEventMessage),
		ID:        ids.GetMessageIDFromMessage(msg),
		Data:      &bridgev2.ConvertedMessage{Parts: []*bridgev2.ConvertedMessagePart{part}},
	}))
}

func serviceFacts(msg *tg.MessageService) *bridgev2.ConvertedMessagePart {
	switch a := msg.Action.(type) {
	case *tg.MessageActionPhoneCall:
		_, missed := a.Reason.(*tg.PhoneCallDiscardReasonMissed)
		return msgpart.Of(msgpart.CallKind(a.Video, missed && !msg.Out), msgpart.Length(a.Duration))
	case *tg.MessageActionConferenceCall:
		return msgpart.Of(msgpart.CallKind(a.Video, a.Missed && !msg.Out), msgpart.Length(a.Duration))
	case *tg.MessageActionGroupCall:
		return msgpart.Of(msgpart.GroupCall, msgpart.Length(a.Duration))
	case *tg.MessageActionScreenshotTaken:
		return msgpart.Of(msgpart.Screenshot)
	case *tg.MessageActionContactSignUp:
		return msgpart.Of(msgpart.JoinedApp)
	case *tg.MessageActionPaymentSent, *tg.MessageActionPaymentSentMe:
		return msgpart.Of(msgpart.Payment)
	case *tg.MessageActionGiftPremium:
		return msgpart.Of(msgpart.Gift, a.Message.Text)
	case *tg.MessageActionGiftCode:
		return msgpart.Of(msgpart.Gift, a.Message.Text)
	case *tg.MessageActionStarGift:
		return msgpart.Of(msgpart.Gift, a.Message.Text)
	case *tg.MessageActionGiftStars:
		return msgpart.Of(msgpart.Gift)
	}
	return nil
}

// onFolderPeers follows a chat into Telegram's archive (folder 1) and out of it.
func (tc *TelegramClient) onFolderPeers(update *tg.UpdateFolderPeers) error {
	for _, p := range update.FolderPeers {
		if err := resultToError(tc.main.Bridge.QueueRemoteEvent(tc.userLogin, tc.folderChange(p))); err != nil {
			return err
		}
	}
	return nil
}

func (tc *TelegramClient) folderChange(p tg.FolderPeer) *simplevent.ChatInfoChange {
	var tag event.RoomTag
	if p.FolderID == 1 {
		tag = event.RoomTagLowPriority
	}
	return &simplevent.ChatInfoChange{
		EventMeta:      simplevent.EventMeta{Type: bridgev2.RemoteEventChatInfoChange, PortalKey: tc.makePortalKeyFromPeer(p.Peer, 0)},
		ChatInfoChange: &bridgev2.ChatInfoChange{ChatInfo: &bridgev2.ChatInfo{UserLocal: &bridgev2.UserLocalPortalInfo{Tag: &tag}}},
	}
}

// closeChat makes the chat with a deleted account read-only, if there is one. It does not wait: the chat may be what is asking
// (its history says that the account is deleted), and a chat does one thing at a time.
func (tc *TelegramClient) closeChat(ctx context.Context, userID int64) error {
	key := tc.makePortalKeyFromID(ids.PeerTypeUser, userID, 0)
	portal, err := tc.main.Bridge.GetExistingPortalByKey(ctx, key)
	if err != nil || portal == nil || portal.MXID == "" {
		return err
	}
	info, err := tc.getDMChatInfo(userID, true)
	if err != nil {
		return err
	}
	go tc.main.Bridge.QueueRemoteEvent(tc.userLogin, &simplevent.ChatResync{
		EventMeta: simplevent.EventMeta{Type: bridgev2.RemoteEventChatResync, PortalKey: key},
		ChatInfo:  info,
	})
	return nil
}

// adWords puts the title, the sponsor and the button of an ad around its words.
func adWords(content *event.MessageEventContent, msg tg.SponsoredMessage) {
	content.FormattedBody = "<strong>" + event.TextToHTML(msg.Title) + "</strong><br>" + content.FormattedBody
	content.Body = msgpart.Lines(msg.Title, content.Body)
	msgpart.AddLine(content, msg.SponsorInfo, "")
	msgpart.AddLine(content, msg.ButtonText, msg.URL)
}

// emojiAlts are the plain emojis that stand for the custom ones, by document ID. They never change.
var emojiAlts = exsync.NewMap[int64, string]()

// noEmoji stands for a custom emoji that Telegram does not name.
const noEmoji = "❔"

// plainEmojis is the plain emoji for every custom one: a reaction is shown as text here, not as a picture.
func plainEmojis(ctx context.Context, api *tg.Client, customIDs []int64) map[networkid.EmojiID]emojis.EmojiInfo {
	result, missing := emojis.ConvertKnownEmojis(customIDs)
	missing = slices.DeleteFunc(missing, func(id int64) bool { _, known := emojiAlts.Get(id); return known })
	if len(missing) > 0 {
		docs, err := api.MessagesGetCustomEmojiDocuments(ctx, missing)
		if err != nil {
			zerolog.Ctx(ctx).Err(err).Msg("Failed to get the plain emojis of custom reactions")
		}
		for _, d := range docs {
			doc, _ := d.(*tg.Document)
			if doc == nil {
				continue
			}
			for _, attr := range doc.Attributes {
				if a, ok := attr.(*tg.DocumentAttributeCustomEmoji); ok && a.Alt != "" {
					emojiAlts.Set(doc.ID, a.Alt)
				}
			}
		}
	}
	for _, id := range customIDs {
		key := ids.MakeEmojiIDFromDocumentID(id)
		if _, known := result[key]; !known {
			alt, _ := emojiAlts.Get(id)
			result[key] = emojis.EmojiInfo{Emoji: cmp.Or(alt, noEmoji), DocumentID: id}
		}
	}
	return result
}

// onStoryReaction shows a reaction to an own story in the chat with the one who reacted.
func (tc *TelegramClient) onStoryReaction(ctx context.Context, update *tg.UpdateNewStoryReaction) error {
	user, ok := update.Peer.(*tg.PeerUser)
	if !ok || user.UserID == tc.telegramUserID {
		return nil
	}
	var custom map[networkid.EmojiID]emojis.EmojiInfo
	if r, ok := update.Reaction.(*tg.ReactionCustomEmoji); ok {
		custom = plainEmojis(ctx, tc.client.API(), []int64{r.DocumentID})
	}
	emojiID, emoji, err := computeEmojiAndID(update.Reaction, custom)
	if err != nil { // taken back
		return nil
	}
	return resultToError(tc.main.Bridge.QueueRemoteEvent(tc.userLogin, &simplevent.PreConvertedMessage{
		EventMeta: simplevent.EventMeta{
			Type:         bridgev2.RemoteEventMessage,
			PortalKey:    tc.makePortalKeyFromID(ids.PeerTypeUser, user.UserID, 0),
			Sender:       tc.senderForUserID(user.UserID),
			CreatePortal: true,
			Timestamp:    time.Now(),
		},
		ID:   networkid.MessageID("story:" + strconv.Itoa(update.StoryID) + "-" + strconv.FormatInt(user.UserID, 10) + "-" + string(emojiID)),
		Data: &bridgev2.ConvertedMessage{Parts: []*bridgev2.ConvertedMessagePart{msgpart.Of(msgpart.StoryReaction, emoji)}},
	}))
}

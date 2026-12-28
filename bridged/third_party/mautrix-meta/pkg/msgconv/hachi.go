package msgconv

import (
	"cmp"
	"context"
	"net/url"
	"regexp"
	"strings"
	"sync"

	"github.com/rs/zerolog"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/armadilloutil"
	"go.mau.fi/whatsmeow/proto/waArmadilloApplication"
	"go.mau.fi/whatsmeow/proto/waArmadilloXMA"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waConsumerApplication"
	"go.mau.fi/whatsmeow/proto/waMediaTransport"
	"go.mau.fi/whatsmeow/proto/waMsgApplication"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/event"

	"github.com/hachi-hq/hachi-inbox/bridged/msgpart"
	"go.mau.fi/mautrix-meta/pkg/messagix/table"
	"go.mau.fi/mautrix-meta/pkg/msgconv/mediadl"
	"go.mau.fi/mautrix-meta/pkg/msgconv/textfmt"
)

// Hachi patches: what the page is told about a message (msgpart), for the plain and the encrypted chats of Messenger.

// card is what Messenger shows as a card: a share, an answer of a business, a call's button.
type card struct {
	kind        msgpart.Kind
	link        string
	title, rest string
	picture     *bridgev2.ConvertedMessagePart
	buttons     []button
	gone        bool // a story that Facebook sends nothing of
}

type button struct{ title, link string }

// on puts the card on the words that came with it: a link preview, or without a link its own words and picture.
func (c card) on(words *bridgev2.ConvertedMessagePart) *bridgev2.ConvertedMessagePart {
	if c.gone && words.Content.Body == "" {
		return msgpart.Of(msgpart.StoryExpired, "")
	}
	part := words
	if c.link != "" {
		if words.Content.Body == "" {
			words.Content.Body = c.link
		}
		preview := &event.BeeperLinkPreview{
			LinkPreview: event.LinkPreview{CanonicalURL: c.link, Title: c.title, Description: c.rest},
			MatchedURL:  c.link,
		}
		if c.picture != nil {
			textfmt.PreviewImage(preview, c.picture.Content)
			words.DBMetadata = c.picture.DBMetadata
		}
		words.Content.BeeperLinkPreviews = []*event.BeeperLinkPreview{preview}
	} else {
		msgpart.AddLine(words.Content, c.title, "")
		msgpart.AddLine(words.Content, c.rest, "")
	}
	for _, b := range c.buttons {
		if c.link == "" || textfmt.WebLink(b.link) != "" { // beside a card with a link, a button that leads nowhere says nothing
			textfmt.AddButton(words.Content, b.title, b.link, c.link)
		}
	}
	if c.link == "" && c.picture != nil {
		part = c.picture
		part.Content.FileName = part.Content.Body
		part.Content.Body, part.Content.Format, part.Content.FormattedBody = words.Content.Body, words.Content.Format, words.Content.FormattedBody
		part.Content.Mentions = words.Content.Mentions
	}
	if c.kind == "" && part.Content.Body == "" && c.picture == nil {
		c.kind = msgpart.Unknown
	}
	if c.kind != "" {
		msgpart.Say(part, msgpart.Content{Kind: c.kind})
	}
	return part
}

func plainWords() *bridgev2.ConvertedMessagePart {
	return &bridgev2.ConvertedMessagePart{Type: event.EventMessage, Content: &event.MessageEventContent{MsgType: event.MsgText}}
}

// xmaCard is a card of a plain chat, without its picture.
func xmaCard(att *table.WrappedXMA) card {
	c := card{link: textfmt.WebLink(att.ActionUrl)}
	for _, b := range []struct {
		id          int64
		title, kind string
	}{{att.AttachmentCta1Id, att.Cta1Title, att.Cta1Type}, {att.AttachmentCta2Id, att.Cta2Title, att.Cta2Type}, {att.AttachmentCta3Id, att.Cta3Title, att.Cta3Type}} {
		// Only one address comes with the card: the button's when the ID says so.
		link := ""
		if att.CTA != nil && b.id != 0 && b.id == att.CTA.CtaId {
			link = att.CTA.ActionUrl
		}
		c.buttons = append(c.buttons, button{b.title, link})
	}
	if att.CTA != nil {
		c.link = cmp.Or(textfmt.WebLink(att.CTA.ActionUrl), c.link)
	}
	c.title, c.rest = textfmt.CardWords(att.TitleText, att.HeaderTitle, att.HeaderSubtitleText, att.SubtitleText, att.DescriptionText,
		att.SourceText, att.CaptionBodyText, att.BodyText, att.ListItemsDescriptionText, att.ListItemTitleText1, att.ListItemTitleText2, att.ListItemTitleText3)
	c.gone = strings.Contains(c.link, "/stories/") && c.title == "" && att.PreviewUrl == "" && att.PlayableUrl == ""
	return c
}

// answered is what a plain message replies to besides a message of the chat, or passes on.
func answered(msg *table.WrappedMessage) (*msgpart.Quote, msgpart.Kind) {
	switch msg.ReplySourceTypeV2 {
	case table.ReplySourceTypeStory, table.ReplySourceTypeFBStoryShare, table.ReplySourceTypeIGStoryShare, table.ReplySourceTypeStoryBase64Encoded:
		if msg.Text == "" {
			if strings.Contains(strings.ToLower(msg.ReplySnippet), "mention") {
				return nil, msgpart.StoryMention
			}
			return nil, msgpart.Story
		}
		// The line above it is in the account's language, and no field tells a reaction from an answer.
		if strings.Contains(msg.ReplySnippet, "Reacted") || textfmt.OneEmoji(msg.Text) {
			return nil, msgpart.StoryReaction
		}
		return &msgpart.Quote{Of: msgpart.OfStory}, ""
	case table.ReplySourceTypeLightweightStatus, table.ReplySourceTypeLightweightStatusReaction, table.ReplySourceTypeIGNote, table.ReplySourceTypeCloseFriendsNoteReply:
		return &msgpart.Quote{Of: msgpart.OfNote, Text: msg.ReplyMessageText}, ""
	case table.ReplySourceTypeForward:
		return &msgpart.Quote{Of: msgpart.OfForward}, ""
	}
	text := msg.ReplyMessageText
	if len(msg.XMAAttachments) > 0 {
		text = cmp.Or(text, msg.ReplySnippet) // a post or an event: only this line says so
	}
	if text != "" {
		return &msgpart.Quote{Of: msgpart.OfMessage, Text: text}, ""
	}
	if msg.IsForwarded {
		return &msgpart.Quote{Of: msgpart.OfForward}, ""
	}
	return nil, ""
}

// targets are the cards of encrypted chats that are more than a link, by the name of their type: what they are, and what they
// answer. The first one that fits counts.
var targets = []struct {
	name  *regexp.Regexp
	kind  msgpart.Kind
	about string
}{
	{regexp.MustCompile(`STORY.*_REACTION|QUICKSNAP_REACTION`), msgpart.StoryReaction, msgpart.OfStory},
	{regexp.MustCompile(`(STORY|QUICKSNAP).*_REPLY`), "", msgpart.OfStory},
	{regexp.MustCompile(`(STATUS|NOTE)_REPLY`), "", msgpart.OfNote},
	{regexp.MustCompile(`STORY.*_MENTION`), msgpart.StoryMention, ""},
	{regexp.MustCompile(`STORY.*_SHARE`), msgpart.Story, ""},
	{regexp.MustCompile(`_PROFILE_`), msgpart.Profile, ""},
	{regexp.MustCompile(`_SHOP_`), msgpart.Product, ""},
	{regexp.MustCompile(`FB_EVENT`), msgpart.Event, ""},
	{regexp.MustCompile(`_PAYMENT`), msgpart.Payment, ""},
	{regexp.MustCompile(`_LOCATION_`), msgpart.LiveLocation, ""},
	{regexp.MustCompile(`_CONTACT|_PHONE_NUMBER`), msgpart.Contact, ""},
	{regexp.MustCompile(`_MUSIC_`), msgpart.Song, ""},
	{regexp.MustCompile(`_AI_(SEARCH_PLUGIN|RICH)_RESPONSE`), msgpart.AIReply, ""},
	{regexp.MustCompile(`RTC_MISSED_.*VIDEO`), msgpart.VideoCallMissed, ""},
	{regexp.MustCompile(`RTC_MISSED_`), msgpart.CallMissed, ""},
	{regexp.MustCompile(`RTC_ONGOING_.*VIDEO`), msgpart.VideoCallStarted, ""},
	{regexp.MustCompile(`RTC_ONGOING_`), msgpart.CallStarted, ""},
	{regexp.MustCompile(`RTC_.*VIDEO`), msgpart.VideoCall, ""},
	{regexp.MustCompile(`RTC_GROUP_`), msgpart.GroupCall, ""},
	{regexp.MustCompile(`RTC_`), msgpart.Call, ""},
}

func targetOf(target string) (msgpart.Kind, string) {
	for _, t := range targets {
		if t.name.MatchString(target) {
			return t.kind, t.about
		}
	}
	return "", ""
}

var loggedLines sync.Map

// lineToMatrix is a line of a plain chat itself. Facebook's type of it, not its sentence, says that it is a call or an event;
// the sentence is in the account's language.
func lineToMatrix(ctx context.Context, ctaType string, words *event.MessageEventContent) *bridgev2.ConvertedMessagePart {
	kind, _ := targetOf(strings.ToUpper(ctaType))
	if kind.System() {
		return msgpart.Of(kind, "")
	} else if timer, who := textfmt.TimerLine(words.Body); timer != "" {
		return msgpart.Of(timer, who)
	}
	words.MsgType = event.MsgNotice
	part := &bridgev2.ConvertedMessagePart{Type: event.EventMessage, Content: words}
	if kind == msgpart.Event {
		msgpart.Say(part, msgpart.Content{Kind: kind})
	} else if _, seen := loggedLines.LoadOrStore(ctaType, true); !seen && ctaType != "" {
		zerolog.Ctx(ctx).Info().Str("admin_msg_cta_type", ctaType).Msg("Messenger line of a type without a reader")
	}
	return part
}

var profileRegex = regexp.MustCompile(`^fb-messenger://profile/(\d+)/?$`)

// cardLink is where a button of an encrypted card leads, if a browser can go there. A person's page is known by its number.
func cardLink(native, action string) string {
	if m := profileRegex.FindStringSubmatch(native); m != nil {
		return "https://www.facebook.com/" + m[1]
	}
	return cmp.Or(textfmt.WebLink(native), textfmt.WebLink(action))
}

// mapPicture puts the picture of the map, if one came along, on a place.
func mapPicture(place, picture *bridgev2.ConvertedMessagePart) *bridgev2.ConvertedMessagePart {
	if picture != nil {
		place.Content.Info = &event.FileInfo{ThumbnailURL: picture.Content.URL, ThumbnailFile: picture.Content.File, ThumbnailInfo: picture.Content.Info}
		place.DBMetadata = picture.DBMetadata
	}
	return place
}

// waCardToMatrix converts a card of an encrypted chat. The message inside it, if any, is what the person said to it.
func (mc *MessageConverter) waCardToMatrix(ctx context.Context, content *waArmadilloXMA.ExtendedContentMessage) []*bridgev2.ConvertedMessagePart {
	kind, about := targetOf(content.GetTargetType().String())
	c := card{kind: kind}
	if c.kind.System() {
		length := "" // of a call that ended; other words stand there too ("Tap to call back")
		switch content.GetTargetType() {
		case waArmadilloXMA.ExtendedContentMessage_RTC_AUDIO_CALL, waArmadilloXMA.ExtendedContentMessage_RTC_VIDEO_CALL,
			waArmadilloXMA.ExtendedContentMessage_RTC_GROUP_AUDIO_CALL, waArmadilloXMA.ExtendedContentMessage_RTC_GROUP_VIDEO_CALL:
			if strings.ContainsAny(content.GetSubtitleText(), "0123456789") {
				length = content.GetSubtitleText()
			}
		}
		return []*bridgev2.ConvertedMessagePart{msgpart.Of(c.kind, length)}
	}
	for _, cta := range content.GetCtas() {
		link := cardLink(cta.GetNativeURL(), cta.GetActionURL())
		c.link = cmp.Or(c.link, link)
		c.buttons = append(c.buttons, button{cta.GetTitle(), link})
		if strings.Contains(cta.GetNativeURL(), "location_request") {
			c.kind = msgpart.LocationRequest
		}
	}
	c.title, c.rest = textfmt.CardWords(content.GetTitleText(), content.GetHeaderTitle(), content.GetHeaderSubtitle(), content.GetSubtitleText(),
		content.GetOverlayTitle(), content.GetOverlayDescription())
	parts := mc.waAssociatedToMatrix(ctx, content.GetAssociatedMessage())
	if len(parts) == 0 {
		parts = []*bridgev2.ConvertedMessagePart{mc.WhatsAppTextToMatrix(ctx, &waCommon.MessageText{
			Text:         content.MessageText,
			MentionedJID: content.GetMentionedJID(),
			Commands:     content.GetCommands(),
			Mentions:     content.GetMentions(),
		})}
	}
	if parts[0].Content.MsgType == event.MsgText && (about == "" || c.link != "") {
		c.picture = mc.waCardPicture(ctx, 2, content.GetPreviews()...)
		parts[0] = c.on(parts[0])
	}
	if about == msgpart.OfStory && (kind == msgpart.StoryReaction || textfmt.OneEmoji(parts[0].Content.Body)) {
		msgpart.Say(parts[0], msgpart.Content{Kind: msgpart.StoryReaction})
	} else if about != "" {
		msgpart.Say(parts[0], msgpart.Content{About: &msgpart.Quote{Of: about}})
	}
	return parts
}

func (mc *MessageConverter) waCardPicture(ctx context.Context, version int32, previews ...*waCommon.SubProtocol) *bridgev2.ConvertedMessagePart {
	for _, raw := range previews {
		image, err := armadilloutil.Unmarshal(&waMediaTransport.ImageTransport{}, raw, version)
		if err == nil && image.GetIntegral().GetTransport().GetIntegral().GetDirectPath() == "" {
			continue
		}
		var part *bridgev2.ConvertedMessagePart
		if err == nil {
			part, err = mc.reuploadWhatsAppAttachment(ctx, image.GetIntegral().GetTransport(), whatsmeow.MediaImage, "preview", nil)
		}
		if err != nil {
			zerolog.Ctx(ctx).Err(err).Msg("Failed to convert the picture of a card")
			continue
		}
		addImageMetadata(part, image.GetAncillary())
		return part
	}
	return nil
}

// waAssociatedToMatrix converts the message inside another one, nil when there is none that can be read.
func (mc *MessageConverter) waAssociatedToMatrix(ctx context.Context, raw *waCommon.SubProtocol) []*bridgev2.ConvertedMessagePart {
	if raw == nil {
		return nil
	}
	app, err := armadilloutil.Unmarshal(&waMsgApplication.MessageApplication{}, raw, whatsmeow.FBMessageApplicationVersion)
	if err != nil {
		zerolog.Ctx(ctx).Err(err).Msg("Failed to read the message inside a card")
		return nil
	}
	inner := consumerContent(app.GetPayload())
	if inner == nil {
		return nil
	}
	return mc.waConsumerToMatrix(ctx, inner)
}

func consumerContent(payload *waMsgApplication.MessageApplication_Payload) *waConsumerApplication.ConsumerApplication_Content {
	raw := payload.GetSubProtocol().GetConsumerMessage()
	if raw == nil {
		return nil
	}
	consumer, err := armadilloutil.Unmarshal(&waConsumerApplication.ConsumerApplication{}, raw, whatsmeow.FBConsumerMessageVersion)
	if err != nil {
		return nil
	}
	return consumer.GetPayload().GetContent()
}

// quotedWords is the text of the message that is replied to, when it came along.
func quotedWords(quoted *waMsgApplication.MessageApplication_Metadata_QuotedMessage) string {
	content := consumerContent(quoted.GetPayload())
	return cmp.Or(content.GetMessageText().GetText(), content.GetExtendedTextMessage().GetText().GetText(),
		content.GetImageMessage().GetCaption().GetText(), content.GetVideoMessage().GetCaption().GetText())
}

// waLinkToMatrix is a text with the page it links to.
func (mc *MessageConverter) waLinkToMatrix(ctx context.Context, msg *waConsumerApplication.ConsumerApplication_ExtendedTextMessage) *bridgev2.ConvertedMessagePart {
	words := mc.WhatsAppTextToMatrix(ctx, msg.GetText())
	link := cmp.Or(textfmt.WebLink(msg.GetCanonicalURL()), textfmt.WebLink(msg.GetMatchedText()))
	if link == "" || msg.GetTitle() == "" && msg.GetDescription() == "" {
		return words
	}
	c := card{link: link, title: msg.GetTitle(), rest: msg.GetDescription()}
	if msg.GetThumbnail() != nil {
		c.picture = mc.waCardPicture(ctx, waConsumerApplication.ImageTransportVersion, msg.GetThumbnail())
	}
	return c.on(words)
}

var vcardPhoneRegex = regexp.MustCompile(`(?im)^(?:item\d+\.)?TEL[^:\r\n]*:(?:tel:)?([^\r\n]+)`)

// contactLines are a contact's name and phone numbers.
func contactLines(contact *waConsumerApplication.ConsumerApplication_ContactMessage) []string {
	decoded, _ := contact.Decode()
	lines := []string{decoded.GetAncillary().GetDisplayName()}
	for _, tel := range vcardPhoneRegex.FindAllStringSubmatch(decoded.GetIntegral().GetVcard(), -1) {
		lines = append(lines, tel[1])
	}
	return lines
}

// waInviteToMatrix is a group's invitation: its name and picture on a card that leads there.
func (mc *MessageConverter) waInviteToMatrix(ctx context.Context, invite *waConsumerApplication.ConsumerApplication_GroupInviteMessage) *bridgev2.ConvertedMessagePart {
	words := mc.WhatsAppTextToMatrix(ctx, cmp.Or(invite.GetCaption(), &waCommon.MessageText{}))
	c := card{kind: msgpart.GroupInvite, title: invite.GetGroupName()}
	if code := invite.GetInviteCode(); code != "" {
		c.link = "https://m.me/j/" + url.PathEscape(code) + "/"
		c.picture = uploadPicture(ctx, invite.GetJPEGThumbnail())
	}
	return c.on(words)
}

// uploadPicture keeps a small picture that came inside a message, nil when there is none.
func uploadPicture(ctx context.Context, jpeg []byte) *bridgev2.ConvertedMessagePart {
	if len(jpeg) == 0 {
		return nil
	}
	intent := ctx.Value(mediadl.ContextKeyIntent).(bridgev2.MatrixAPI)
	content := &event.MessageEventContent{MsgType: event.MsgImage, Info: &event.FileInfo{MimeType: "image/jpeg", Size: len(jpeg)}}
	var err error
	if content.URL, content.File, err = intent.UploadMedia(ctx, ctx.Value(mediadl.ContextKeyPortal).(*bridgev2.Portal).MXID, jpeg, "preview.jpg", "image/jpeg"); err != nil {
		zerolog.Ctx(ctx).Err(err).Msg("Failed to keep the picture of an invitation")
		return nil
	}
	return &bridgev2.ConvertedMessagePart{Type: event.EventMessage, Content: content}
}

// waOtherToMatrix converts what upstream has no reader for. nil: Messenger has no message for it either.
func (mc *MessageConverter) waOtherToMatrix(ctx context.Context, rawContent *waConsumerApplication.ConsumerApplication_Content) *bridgev2.ConvertedMessagePart {
	var lines []string
	kind := msgpart.Unknown
	switch content := rawContent.GetContent().(type) {
	case *waConsumerApplication.ConsumerApplication_Content_ContactMessage:
		kind, lines = msgpart.Contact, contactLines(content.ContactMessage)
	case *waConsumerApplication.ConsumerApplication_Content_ContactsArrayMessage:
		kind = msgpart.Contact
		for _, contact := range content.ContactsArrayMessage.GetContacts() {
			lines = append(lines, contactLines(contact)...)
		}
	case *waConsumerApplication.ConsumerApplication_Content_GroupInviteMessage:
		return mc.waInviteToMatrix(ctx, content.GroupInviteMessage)
	case *waConsumerApplication.ConsumerApplication_Content_PollCreationMessage:
		kind, lines = msgpart.Poll, []string{content.PollCreationMessage.GetName()}
		for _, option := range content.PollCreationMessage.GetOptions() {
			lines = append(lines, "- "+option.GetOptionName())
		}
	case *waConsumerApplication.ConsumerApplication_Content_StatusTextMessage:
		return mc.waLinkToMatrix(ctx, content.StatusTextMessage.GetText())
	case *waConsumerApplication.ConsumerApplication_Content_PollUpdateMessage:
		return nil // a vote, which only its poll can count
	default:
		zerolog.Ctx(ctx).Warn().Type("content_type", content).Msg("Unrecognized content type")
	}
	return msgpart.Of(kind, lines...)
}

// waSignalToMatrix converts what upstream has no reader for in Messenger's own messages. nil as in waOtherToMatrix.
func (mc *MessageConverter) waSignalToMatrix(ctx context.Context, rawContent *waArmadilloApplication.Armadillo_Content) *bridgev2.ConvertedMessagePart {
	switch content := rawContent.GetContent().(type) {
	case *waArmadilloApplication.Armadillo_Content_CommonSticker_:
		part := plainWords()
		part.Content.Body = "👍"
		return part
	case *waArmadilloApplication.Armadillo_Content_ScreenshotAction_:
		return msgpart.Of(msgpart.Screenshot, "")
	case *waArmadilloApplication.Armadillo_Content_RavenActionNotifMessage_:
		switch content.RavenActionNotifMessage.GetActionType() {
		case waArmadilloApplication.Armadillo_Content_RavenActionNotifMessage_SCREENSHOT:
			return msgpart.Of(msgpart.Screenshot, "")
		case waArmadilloApplication.Armadillo_Content_RavenActionNotifMessage_PLAYED:
			return msgpart.Of(msgpart.ViewOpened, "")
		}
		return nil
	case *waArmadilloApplication.Armadillo_Content_PaymentsTransactionMessage_:
		pay := content.PaymentsTransactionMessage
		return msgpart.Of(paymentKind(pay.GetPaymentStatus().String()), strings.TrimSpace(pay.GetAmount()+" "+pay.GetCurrency()))
	case *waArmadilloApplication.Armadillo_Content_NetworkVerificationMessage_:
		return msgpart.Of(msgpart.Verification, content.NetworkVerificationMessage.GetCodeText())
	case *waArmadilloApplication.Armadillo_Content_NoteReplyMessage_:
		return mc.waNoteReplyToMatrix(ctx, content.NoteReplyMessage)
	case *waArmadilloApplication.Armadillo_Content_ExtendedMessageContentWithSear:
		return card{link: textfmt.WebLink(content.ExtendedMessageContentWithSear.GetNativeURL())}.on(plainWords())
	default:
		zerolog.Ctx(ctx).Warn().Type("content_type", content).Msg("Unrecognized armadillo content type")
		return msgpart.Of(msgpart.Unknown, "")
	}
}

// paymentKind: a refund, and money on its way, are a payment.
func paymentKind(status string) msgpart.Kind {
	switch status {
	case "REQUEST_DECLINED":
		return msgpart.PaymentDeclined
	case "REQUEST_CANCELED":
		return msgpart.PaymentCancelled
	case "REQUEST_INITED", "REQUEST_EXPIRED":
		return msgpart.PaymentRequest
	case "TRANSFER_COMPLETED", "REQUEST_TRANSFER_COMPLETED":
		return msgpart.PaymentDone
	case "REQUEST_TRANSFER_FAILED", "TRANSFER_CANCELED", "TRANSFER_EXPIRED", "TRANSFER_DECLINED", "TRANSFER_NO_RECEIVER_CREDENTIAL_NO_RTS_PENDING_CANCELED":
		return msgpart.PaymentFailed
	}
	return msgpart.Payment
}

func (mc *MessageConverter) waNoteReplyToMatrix(ctx context.Context, msg *waArmadilloApplication.Armadillo_Content_NoteReplyMessage) *bridgev2.ConvertedMessagePart {
	var content waConsumerApplication.ConsumerApplication_Content
	switch reply := msg.GetNoteReplyContent().(type) {
	case *waArmadilloApplication.Armadillo_Content_NoteReplyMessage_StickerContent:
		content.Content = &waConsumerApplication.ConsumerApplication_Content_StickerMessage{StickerMessage: &waConsumerApplication.ConsumerApplication_StickerMessage{Sticker: reply.StickerContent}}
	case *waArmadilloApplication.Armadillo_Content_NoteReplyMessage_VideoContent:
		content.Content = &waConsumerApplication.ConsumerApplication_Content_VideoMessage{VideoMessage: &waConsumerApplication.ConsumerApplication_VideoMessage{Video: reply.VideoContent}}
	default:
		content.Content = &waConsumerApplication.ConsumerApplication_Content_MessageText{MessageText: msg.GetTextContent()}
	}
	part := mc.waConsumerToMatrix(ctx, &content)[0]
	msgpart.Say(part, msgpart.Content{About: &msgpart.Quote{Of: msgpart.OfNote, Text: msg.GetNoteText().GetText()}})
	return part
}

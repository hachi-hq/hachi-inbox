// Hachi: what a message is and answers, as facts (bridged/msgpart), where the converters of this package have an English
// sentence, one line for every kind they do not know, or nothing.
package msgconv

import (
	"archive/zip"
	"bytes"
	"cmp"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/rs/zerolog"
	"go.mau.fi/util/exmime"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"

	"github.com/hachi-hq/hachi-inbox/bridged/msgpart"
)

// unnamed is the body convertUnknownMessage gives every kind it does not know.
const unnamed = "Unknown message type, please view it on the WhatsApp app"

// unwrap is the message inside the envelopes that only say how it was sent, and what those say.
func unwrap(msg *waE2E.Message) (*waE2E.Message, msgpart.Content) {
	var c msgpart.Content
	for {
		status := cmp.Or(msg.GetGroupStatusMessage(), msg.GetGroupStatusMessageV2()).GetMessage()
		spoiler := msg.GetSpoilerMessage().GetMessage()
		inner := cmp.Or(status, spoiler,
			msg.GetGroupMentionedMessage().GetMessage(), msg.GetNewsletterAdminProfileMessage().GetMessage(),
			msg.GetQuestionMessage().GetMessage(), msg.GetQuestionReplyMessage().GetMessage(),
			msg.GetBotForwardedMessage().GetMessage(), msg.GetAssociatedChildMessage().GetMessage(),
			msg.GetEventCoverImage().GetMessage(), msg.GetAudioStickerMessage().GetMessage(),
			msg.GetPollCreationMessageV4().GetMessage(), msg.GetPollCreationOptionImageMessage().GetMessage())
		if inner == nil {
			return msg, c
		}
		if status != nil {
			c.Kind = msgpart.Story
		}
		c.Hidden = c.Hidden || spoiler != nil
		msg = inner
	}
}

// description is a message in the network's own words: lines, of which the empty ones are left out.
type description struct {
	kind  msgpart.Kind
	at    time.Time
	end   time.Time // of an event
	call  string    // of a call to come: msgpart.CallVoice or CallVideo
	info  *waE2E.ContextInfo
	lines []string

	image MediaMessage // its picture
	thumb []byte       // or a small one that came with it
	pack  *waE2E.StickerPackMessage
	song  *waE2E.EmbeddedMusic // whose cover is not on a page of its own
}

// describe names the kinds that this package has no converter for, or only an English one. Another message is Unknown.
func describe(msg *waE2E.Message) description {
	result := cmp.Or(msg.PollResultSnapshotMessage, msg.PollResultSnapshotMessageV3)
	switch {
	case result != nil:
		d := description{kind: msgpart.PollResult, info: result.ContextInfo, lines: []string{result.GetName()}}
		for _, v := range result.GetPollVotes() {
			d.lines = append(d.lines, fmt.Sprintf("- %s: %d", v.GetOptionName(), v.GetOptionVoteCount()))
		}
		return d
	case msg.EventMessage != nil:
		e := msg.EventMessage
		d := description{kind: msgpart.Event, at: unix(e.GetStartTime()), end: unix(e.GetEndTime()), info: e.ContextInfo,
			lines: []string{struck(e.GetName(), e.GetIsCanceled()), e.GetLocation().GetName(), e.GetLocation().GetAddress(), e.GetDescription(), e.GetJoinLink()}}
		if e.GetIsScheduleCall() {
			d.kind = msgpart.CallScheduled
		}
		return d
	case msg.EventInviteMessage != nil:
		e := msg.EventInviteMessage
		return description{kind: msgpart.Event, at: unix(e.GetStartTime()), end: unix(e.GetEndTime()), info: e.ContextInfo,
			lines: []string{struck(e.GetEventTitle(), e.GetIsCanceled()), e.GetLocationName(), e.GetCaption(), e.GetCallLink()}, thumb: e.GetJPEGThumbnail()}
	case msg.ScheduledCallCreationMessage != nil:
		s := msg.ScheduledCallCreationMessage
		d := description{kind: msgpart.CallScheduled, at: unix(s.GetScheduledTimestampMS() / 1000), lines: []string{s.GetTitle()}}
		switch s.GetCallType() {
		case waE2E.ScheduledCallCreationMessage_VOICE:
			d.call = msgpart.CallVoice
		case waE2E.ScheduledCallCreationMessage_VIDEO:
			d.call = msgpart.CallVideo
		}
		return d
	case msg.ProductMessage != nil:
		m, p := msg.ProductMessage, msg.ProductMessage.GetProduct()
		d := description{kind: msgpart.Product, info: m.ContextInfo, lines: []string{p.GetTitle(),
			price(cmp.Or(p.GetSalePriceAmount1000(), p.GetPriceAmount1000()), p.GetCurrencyCode()), p.GetDescription(), m.GetBody(), m.GetFooter(), p.GetURL()}}
		if p.GetProductImage() != nil {
			d.image = p.GetProductImage()
		}
		return d
	case msg.OrderMessage != nil:
		o, count := msg.OrderMessage, ""
		if o.GetItemCount() > 0 {
			count = fmt.Sprintf("× %d", o.GetItemCount())
		}
		return description{kind: msgpart.Order, info: o.ContextInfo, lines: []string{o.GetOrderTitle(), count, price(o.GetTotalAmount1000(), o.GetTotalCurrencyCode()), o.GetMessage()}}
	case msg.InvoiceMessage != nil:
		i, file := msg.InvoiceMessage, ""
		if i.AttachmentType != nil && i.GetAttachmentType() == waE2E.InvoiceMessage_PDF {
			file = "PDF"
		}
		return description{kind: msgpart.Invoice, lines: []string{i.GetNote(), file}, thumb: i.GetAttachmentJPEGThumbnail()}
	case msg.SendPaymentMessage != nil, msg.PaymentDetailsMessage != nil:
		p := msg.PaymentDetailsMessage
		return description{kind: msgpart.Payment, info: p.GetContextInfo(), lines: []string{formatPaymentAmount(p.GetAmount(), 0, ""), words(msg.SendPaymentMessage.GetNoteMessage())}}
	case msg.RequestPaymentMessage != nil:
		r := msg.RequestPaymentMessage
		return description{kind: msgpart.PaymentRequest, lines: []string{formatPaymentAmount(r.GetAmount(), r.GetAmount1000(), r.GetCurrencyCodeIso4217()), words(r.GetNoteMessage())}}
	case msg.PaymentInviteMessage != nil:
		return description{kind: msgpart.PaymentInvite}
	case msg.DeclinePaymentRequestMessage != nil:
		return description{kind: msgpart.PaymentDeclined}
	case msg.CancelPaymentRequestMessage != nil:
		return description{kind: msgpart.PaymentCancelled}
	case msg.SplitPaymentMessage != nil:
		s := msg.SplitPaymentMessage
		return description{kind: msgpart.PaymentRequest, info: s.ContextInfo, lines: []string{formatPaymentAmount(s.GetTotalAmount(), 0, ""), s.GetDescription()}}
	case msg.StickerPackMessage != nil:
		s := msg.StickerPackMessage
		return description{kind: msgpart.StickerPack, info: s.ContextInfo, lines: []string{s.GetName(), s.GetPublisher(), s.GetCaption()}, pack: s}
	case msg.MusicMessage != nil:
		m, link := msg.MusicMessage, msg.MusicMessage.GetSongUri()
		if !strings.HasPrefix(link, "https://") && !strings.HasPrefix(link, "http://") {
			link = ""
		}
		d := description{kind: msgpart.Song, info: m.ContextInfo, lines: []string{m.GetEmbeddedMusic().GetTitle(), m.GetEmbeddedMusic().GetAuthor(), link}}
		if link == "" { // else the card of its page has one
			d.song = m.GetEmbeddedMusic()
		}
		return d
	case msg.GroupInviteMessage != nil:
		g := msg.GroupInviteMessage
		return description{kind: msgpart.GroupInvite, info: g.ContextInfo, lines: []string{g.GetGroupName(), g.GetCaption()}}
	case msg.NewsletterAdminInviteMessage != nil:
		n := msg.NewsletterAdminInviteMessage
		return description{kind: msgpart.AdminInvite, at: unix(n.GetInviteExpiration()), info: n.ContextInfo, lines: []string{n.GetNewsletterName(), n.GetCaption()}, thumb: n.GetJPEGThumbnail()}
	case msg.RequestPhoneNumberMessage != nil:
		return description{kind: msgpart.PhoneRequest, info: msg.RequestPhoneNumberMessage.ContextInfo}
	case msg.RequestLocationMessage != nil:
		return description{kind: msgpart.LocationRequest, info: msg.RequestLocationMessage.ContextInfo}
	case msg.StatusMentionMessage != nil:
		return description{kind: msgpart.StoryMention}
	case msg.GroupStatusMentionMessage != nil:
		return description{kind: msgpart.GroupStoryMention}
	case msg.CallLogMesssage != nil:
		c := msg.CallLogMesssage
		var missed bool
		switch c.GetCallOutcome() {
		case waE2E.CallLogMessage_MISSED, waE2E.CallLogMessage_SILENCED_BY_DND, waE2E.CallLogMessage_SILENCED_UNKNOWN_CALLER:
			missed = true
		}
		return description{kind: msgpart.CallKind(c.GetIsVideo(), missed), lines: []string{msgpart.Length(int(c.GetDurationSecs()))}}
	case msg.PlaceholderMessage != nil && msg.PlaceholderMessage.GetType() == waE2E.PlaceholderMessage_MASK_LINKED_DEVICES:
		return description{kind: msgpart.LoginCode}
	}
	invite := msg.GetNewsletterFollowerInviteMessageV2()
	return description{kind: msgpart.Unknown, info: invite.GetContextInfo(), lines: []string{words(msg), invite.GetNewsletterName(), invite.GetCaption()}}
}

// words is what a person wrote in msg.
func words(msg *waE2E.Message) string {
	return cmp.Or(msg.GetConversation(), msg.GetExtendedTextMessage().GetText(),
		msg.GetImageMessage().GetCaption(), msg.GetVideoMessage().GetCaption(), msg.GetDocumentMessage().GetCaption(),
		msg.GetStatusQuestionAnswerMessage().GetText(), msg.GetQuestionResponseMessage().GetText(), msg.GetStatusQuotedMessage().GetText())
}

func unix(s int64) time.Time {
	if s <= 0 {
		return time.Time{}
	}
	return time.Unix(s, 0)
}

func price(amount1000 int64, currency string) string {
	if amount1000 <= 0 || currency == "" {
		return ""
	}
	return formatMoney(float64(amount1000)/1000, 3, currency)
}

// struck is the name of an event, struck through (in WhatsApp's own signs) when it was called off.
func struck(name string, off bool) string {
	if off && name != "" {
		return "~" + name + "~"
	}
	return name
}

// addFacts says what part is, in place of the English line for it, and what the message came from: an ad, a status it answers.
func (mc *MessageConverter) addFacts(ctx context.Context, sent *types.MessageInfo, part *bridgev2.ConvertedMessagePart, info *waE2E.ContextInfo, msg *waE2E.Message, wrapped msgpart.Content, viewOnce bool) *waE2E.ContextInfo {
	media := msg.ImageMessage != nil || msg.VideoMessage != nil || msg.PtvMessage != nil || msg.AudioMessage != nil || msg.StickerMessage != nil || msg.DocumentMessage != nil
	viewOnce = viewOnce || msg.GetImageMessage().GetViewOnce() || msg.GetVideoMessage().GetViewOnce() || msg.GetPtvMessage().GetViewOnce() || msg.GetAudioMessage().GetViewOnce()
	d := describe(msg)
	switch notice := part.Content.MsgType == event.MsgNotice; {
	case d.kind != msgpart.Unknown:
		mc.say(ctx, sent, part, d)
	case media && notice && viewOnce && msg.AudioMessage != nil:
		mc.say(ctx, sent, part, description{kind: msgpart.ViewOnceVoice})
	case media && notice && viewOnce:
		mc.say(ctx, sent, part, description{kind: msgpart.ViewOnce})
	case media && notice:
		mc.say(ctx, sent, part, description{kind: msgpart.MediaFailed, lines: []string{words(msg)}})
	case msg.LiveLocationMessage != nil && notice:
		mc.say(ctx, sent, part, description{kind: msgpart.LiveLocation, lines: []string{msg.LiveLocationMessage.GetCaption()}})
	case part.Content.Body == unnamed:
		mc.say(ctx, sent, part, d)
	case notice && msg.EncCommentMessage != nil:
		mc.say(ctx, sent, part, description{kind: msgpart.Unreadable})
	}
	if info == nil {
		info = d.info
	}
	if info.GetIsSpoiler() || wrapped.Hidden {
		if media {
			wrapped.Hidden = true
		} else {
			wrapped.Hidden = false
			part.Content.EnsureHasHTML()
			part.Content.FormattedBody = "<span data-mx-spoiler>" + part.Content.FormattedBody + "</span>"
		}
	}
	if poll := cmp.Or(msg.PollCreationMessage, msg.PollCreationMessageV2, msg.PollCreationMessageV3, msg.PollCreationMessageV5, msg.PollCreationMessageV6); poll.GetPollType() == waE2E.PollType_QUIZ {
		wrapped.Kind = msgpart.Quiz // the reader writes its words, as a poll's
	}
	ad := info.GetExternalAdReply()
	if ad.GetShowAdAttribution() {
		wrapped.Kind = msgpart.Ad
	}
	if len(part.Content.BeeperLinkPreviews) == 0 {
		if url := cmp.Or(ad.GetSourceURL(), ad.GetMediaURL()); url != "" {
			part.Content.BeeperLinkPreviews = mc.convertURLPreviewToBeeper(ctx, &waE2E.ExtendedTextMessage{
				MatchedText: &url, Title: ad.Title, Description: ad.Body, JPEGThumbnail: ad.Thumbnail,
			})
		}
	}
	if info.GetRemoteJID() == types.StatusBroadcastJID.String() && info.GetStanzaID() != "" {
		status := info.GetQuotedMessage()
		wrapped.About = &msgpart.Quote{Of: msgpart.OfStory, Text: words(status)}
		if !status.GetImageMessage().GetViewOnce() && !status.GetVideoMessage().GetViewOnce() {
			small := slices.Concat(status.GetImageMessage().GetJPEGThumbnail(), status.GetVideoMessage().GetJPEGThumbnail(), status.GetExtendedTextMessage().GetJPEGThumbnail())
			if url, size := keepPicture(ctx, small); url != "" {
				wrapped.About.Picture = &msgpart.Picture{URL: string(url), Width: size.Width, Height: size.Height}
			}
		}
	} else if passedOn(sent, info) {
		wrapped.About = &msgpart.Quote{Of: msgpart.OfForward, Name: info.GetForwardedNewsletterMessageInfo().GetNewsletterName()}
		switch {
		case info.GetForwardOrigin() == waE2E.ContextInfo_STATUS:
			wrapped.About.How = msgpart.HowStory
		case info.GetForwardingScore() >= manyTimes && wrapped.About.Name == "":
			wrapped.About.How = msgpart.HowMany
		}
	}
	if by := info.GetForwardedNewsletterMessageInfo().GetProfileName(); by != "" {
		wrapped.Post = &msgpart.Post{By: by}
	}
	if video := cmp.Or(msg.VideoMessage, msg.PtvMessage); part.Content.MsgType == event.MsgVideo && !viewOnce && !wrapped.Hidden {
		if url, size := keepPicture(ctx, video.GetJPEGThumbnail()); url != "" {
			wrapped.Poster = &msgpart.Picture{URL: string(url), Width: size.Width, Height: size.Height}
		}
	}
	if wrapped.About != nil || wrapped.Post != nil || wrapped.Poster != nil || wrapped.Hidden || wrapped.Kind != "" && d.kind == msgpart.Unknown {
		msgpart.Say(part, wrapped)
	}
	return info
}

// manyTimes is the forwardingScore from which WhatsApp says "Forwarded many times": its help page says so of a message that went
// through a chain of five or more chats (faq.whatsapp.com, "About forwarding limits").
const manyTimes = 5

// passedOn says that a message is a forward. A channel's own post may carry the same mark, with the channel's own name.
func passedOn(sent *types.MessageInfo, info *waE2E.ContextInfo) bool {
	own := sent.Chat.Server == types.NewsletterServer && info.GetForwardedNewsletterMessageInfo().GetNewsletterJID() == sent.Chat.String()
	return info.GetIsForwarded() && !own
}

// say puts d in place of part's content: with a picture, the words are its caption. What the connector keeps beside it
// (Extra, DBMetadata) stays.
func (mc *MessageConverter) say(ctx context.Context, sent *types.MessageInfo, part *bridgev2.ConvertedMessagePart, d description) {
	said := msgpart.Of(d.kind, d.lines...).Content
	mc.parseFormatting(said, false, false)
	part.Content = said
	if picture := mc.picture(ctx, sent, d); picture != nil {
		part.Content = WithPicture(said, picture.Content)
		if picture.DBMetadata != nil {
			part.DBMetadata = picture.DBMetadata
		}
	}
	c := msgpart.Content{Kind: d.kind, At: d.at, End: d.end, Call: d.call}
	for _, small := range d.small(ctx) {
		if url, size := keepPicture(ctx, small); url != "" {
			c.Pictures = append(c.Pictures, msgpart.Picture{URL: string(url), Width: size.Width, Height: size.Height})
		}
	}
	msgpart.Say(part, c)
}

// WithPicture is card, a message in words, with a picture: the words are its caption.
func WithPicture(card, picture *event.MessageEventContent) *event.MessageEventContent {
	c := *card
	c.MsgType, c.FileName, c.URL, c.File, c.Info = event.MsgImage, picture.GetFileName(), picture.URL, picture.File, picture.Info
	return &c
}

// picture is the picture of d, nil for none.
func (mc *MessageConverter) picture(ctx context.Context, sent *types.MessageInfo, d description) *bridgev2.ConvertedMessagePart {
	if d.image != nil {
		if part, _ := mc.convertMediaMessage(ctx, d.image, "photo", sent, false, nil); part.Content.MsgType == event.MsgImage {
			return part
		}
	}
	url, info := keepPicture(ctx, d.thumb)
	if url == "" {
		return nil
	}
	name := "image" + exmime.ExtensionFromMimetype(info.MimeType)
	return &bridgev2.ConvertedMessagePart{Content: &event.MessageEventContent{MsgType: event.MsgImage, FileName: name, URL: url, Info: info}}
}

// keepPicture stores data if it is a picture.
func keepPicture(ctx context.Context, data []byte) (id.ContentURIString, *event.FileInfo) {
	info := &event.FileInfo{MimeType: http.DetectContentType(data), Size: len(data)}
	if !strings.HasPrefix(info.MimeType, "image/") {
		return "", nil
	}
	if size, _, err := image.DecodeConfig(bytes.NewReader(data)); err == nil {
		info.Width, info.Height = size.Width, size.Height
	}
	url, _, err := getIntent(ctx).UploadMedia(ctx, getPortal(ctx).MXID, data, "", info.MimeType)
	if err != nil {
		zerolog.Ctx(ctx).Err(err).Msg("Failed to keep a picture")
		return "", nil
	}
	return url, info
}

const (
	maxPack     = 10 << 20 // of a sticker pack that is fetched for its pictures
	maxPicture  = 1 << 20  // of one of them, and of a song's cover
	maxStickers = 6
	fetchTime   = 15 * time.Second
)

// small is the small pictures of d: some stickers of a pack (else its icon), or the cover of a song.
func (d description) small(ctx context.Context) (pictures [][]byte) {
	client := getClient(ctx)
	switch {
	case client == nil:
	case d.pack != nil && d.pack.GetFileLength() > 0 && d.pack.GetFileLength() <= maxPack:
		var names []string
		for _, s := range d.pack.GetStickers() {
			if !s.GetIsLottie() {
				names = append(names, s.GetFileName())
			}
		}
		fetch(ctx, "a sticker pack", maxPack, func(ctx context.Context, to whatsmeow.File) error {
			return client.DownloadToFile(ctx, d.pack, to)
		}, func(file io.ReaderAt, size int64) {
			if pictures = filesOf(file, size, names, maxStickers); pictures == nil {
				pictures = filesOf(file, size, []string{d.pack.GetTrayIconFileName()}, 1)
			}
		})
	case strings.HasPrefix(d.song.GetArtworkDirectPath(), "/"):
		fetch(ctx, "a song's cover", maxPicture, func(ctx context.Context, to whatsmeow.File) error {
			s := d.song
			return client.DownloadMediaWithPathToFile(ctx, s.GetArtworkDirectPath(), s.GetArtworkEncSHA256(), s.GetArtworkSHA256(), s.GetArtworkMediaKey(), artwork, "music-artwork", false, to)
		}, func(file io.ReaderAt, size int64) {
			if cover, err := io.ReadAll(io.NewSectionReader(file, 0, size)); err == nil {
				pictures = [][]byte{cover}
			}
		})
	}
	return pictures
}

// artwork is the key of a song's cover, which whatsmeow does not know (from github.com/oxidezap/whatsapp-rust, wacore/src/download.rs).
const artwork whatsmeow.MediaType = "WhatsApp Music Artwork Keys"

// fetch gives read a file of up to max bytes that get writes. Without it the message is complete: a failure is only noted.
func fetch(ctx context.Context, what string, max int, get func(context.Context, whatsmeow.File) error, read func(file io.ReaderAt, size int64)) {
	ctx, cancel := context.WithTimeout(ctx, fetchTime)
	defer cancel()
	file, err := os.CreateTemp("", "hachi-*")
	if err != nil {
		zerolog.Ctx(ctx).Err(err).Msg("Failed to make a file for " + what)
		return
	}
	defer os.Remove(file.Name())
	defer file.Close()
	if err = get(ctx, &smallFile{File: file, left: max + 1024}); err != nil {
		zerolog.Ctx(ctx).Warn().Err(err).Msg("Failed to get " + what)
		return
	}
	if info, err := file.Stat(); err == nil {
		read(file, info.Size())
	}
}

// smallFile takes no more than left bytes: how long a file is, only its sender says before it comes.
type smallFile struct {
	whatsmeow.File
	left int
}

func (f *smallFile) Write(data []byte) (int, error) {
	if f.left -= len(data); f.left < 0 {
		return 0, errors.New("the file is larger than its message says")
	}
	return f.File.Write(data)
}

// filesOf is the first most files of a ZIP file that have one of names. nil: none.
func filesOf(pack io.ReaderAt, size int64, names []string, most int) (found [][]byte) {
	files, err := zip.NewReader(pack, size)
	if err != nil {
		return nil
	}
	for _, name := range names {
		if len(found) == most {
			break
		}
		f, err := files.Open(name)
		if err != nil {
			continue
		}
		data, err := io.ReadAll(io.LimitReader(f, maxPicture+1))
		_ = f.Close()
		if err == nil && len(data) <= maxPicture {
			found = append(found, data)
		}
	}
	return found
}

// CoveredEvent is the event that msg is the picture of, "" for another message.
func CoveredEvent(ctx context.Context, client *whatsmeow.Client, sent *types.MessageInfo, msg *waE2E.Message) networkid.MessageID {
	of := msg.GetMessageContextInfo().GetMessageAssociation()
	if of.GetAssociationType() != waE2E.MessageAssociation_EVENT_COVER_IMAGE {
		return ""
	}
	return KeyToMessageID(ctx, client, sent.Chat, sent.Sender, of.GetParentMessageKey())
}

// parent is the event or the poll that a picture belongs to, which came as a message of its own.
// Which option a poll's picture is of is not said: whether its messageIndex counts from 0 or from 1 was never seen.
func parent(ctx context.Context, sent *types.MessageInfo, of *waE2E.MessageAssociation) *networkid.MessageOptionalPartID {
	kind := of.GetAssociationType()
	if kind != waE2E.MessageAssociation_EVENT_COVER_IMAGE && kind != waE2E.MessageAssociation_MEDIA_POLL {
		return nil
	}
	messageID := KeyToMessageID(ctx, getClient(ctx), sent.Chat, sent.Sender, of.GetParentMessageKey())
	if messageID == "" {
		return nil
	}
	return &networkid.MessageOptionalPartID{MessageID: messageID}
}

// Named reads a message that was stored as body before this package could name it: data is its
// fi.mau.whatsapp.unsupported_message_data, "" when it was too large to keep. ok: words and c go in the place of body.
func Named(body, data string) (words string, c msgpart.Content, ok bool) {
	if body != unnamed {
		return "", c, false
	}
	c.Kind = msgpart.Unknown
	var raw waE2E.Message
	if b, err := base64.StdEncoding.DecodeString(data); err != nil || proto.Unmarshal(b, &raw) != nil {
		return "", c, true
	}
	msg, wrapped := unwrap((&events.Message{RawMessage: &raw}).UnwrapRaw().Message)
	d := describe(msg)
	c.Kind, c.At, c.End, c.Call, c.Hidden = d.kind, d.at, d.end, d.call, wrapped.Hidden
	if msg.Conversation != nil || msg.ExtendedTextMessage != nil {
		c.Kind = wrapped.Kind
	}
	return msgpart.Lines(d.lines...), c, true
}

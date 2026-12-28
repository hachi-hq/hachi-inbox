package igconv

import (
	"cmp"
	"context"
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"github.com/rs/zerolog"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/event"

	"github.com/hachi-hq/hachi-inbox/bridged/msgpart"
	"go.mau.fi/mautrix-meta/pkg/instameow/slidetypes"
	"go.mau.fi/mautrix-meta/pkg/messagix/table"
	"go.mau.fi/mautrix-meta/pkg/metaid"
	"go.mau.fi/mautrix-meta/pkg/msgconv/mediadl"
	"go.mau.fi/mautrix-meta/pkg/msgconv/textfmt"
)

// Hachi patches: what the page is told about a message (msgpart).

// kinds are what a message is by a word in the name of its content (SlideMessageLiveLocationContent) or in its content_type
// (LIVE_LOCATION_XMA). typeOnly: the word alone in a content_type would be a guess.
var kinds = []struct {
	word     string
	kind     msgpart.Kind
	typeOnly bool
}{
	{"POLL", msgpart.Poll, false}, {"PAYMENT", msgpart.Payment, false}, {"GIFT", msgpart.Gift, false}, {"LIVELOCATION", msgpart.LiveLocation, false},
	{"RAVEN", msgpart.ViewOnce, true}, {"PRODUCT", msgpart.Product, true}, {"MUSIC", msgpart.Song, true}, {"AUDIO", msgpart.Song, true},
}

// storyType is the content_type of a shared story.
const storyType = "MONTAGE_SHARE_XMA"

func kindOf(typeName, contentType string) msgpart.Kind {
	typeName, contentType = strings.ToUpper(typeName), strings.ReplaceAll(contentType, "_", "")
	for _, k := range kinds {
		if strings.Contains(typeName, k.word) || !k.typeOnly && strings.Contains(contentType, k.word) {
			return k.kind
		}
	}
	return ""
}

// unknown is a message without a reader: its kind if a name says one, and the raw content for a later look.
func unknown(content any, contentType string) *bridgev2.ConvertedMessagePart {
	typeName := ""
	if raw, ok := content.(slidetypes.MessageContentUnknown); ok {
		typeName, _ = raw["__typename"].(string)
	}
	part := msgpart.Of(cmp.Or(kindOf(typeName, contentType), msgpart.Unknown), "")
	if raw, err := json.Marshal(content); err == nil && len(raw) <= 50000 {
		part.Extra["fi.mau.meta.unsupported_slide_content"] = content
	}
	return part
}

// wrapUnknown reads the card inside a content without a struct ("a gift": its title), else says its kind alone.
func (mc *MessageConverter) wrapUnknown(ctx context.Context, content slidetypes.MessageContentUnknown, msg *slidetypes.Message) []*bridgev2.ConvertedMessagePart {
	typeName, _ := content["__typename"].(string)
	if _, ok := content["xma"].(map[string]any); ok && kindOf(typeName, msg.ContentType) != msgpart.ViewOnce { // its picture is for the phone alone
		var card slidetypes.MessageContentXMA
		if raw, err := json.Marshal(content); err == nil && json.Unmarshal(raw, &card) == nil {
			if parts := mc.wrapXMA(ctx, &card, msg); msgpart.From(parts[0].Extra).Kind != msgpart.Unknown {
				if kind := kindOf(typeName, msg.ContentType); kind != "" {
					msgpart.Say(parts[0], msgpart.Content{Kind: kind})
				}
				return parts
			}
		}
	}
	return []*bridgev2.ConvertedMessagePart{unknown(content, msg.ContentType)}
}

var logged sync.Map

// logNewFields says once for each content_type which fields of a card nobody reads here: names and types, never a value.
func logNewFields(ctx context.Context, msg *slidetypes.Message) {
	if fields := msg.Content.NewFields; len(fields) > 0 {
		if _, seen := logged.LoadOrStore(msg.ContentType+strings.Join(fields, ","), true); !seen {
			zerolog.Ctx(ctx).Info().Str("content_type", msg.ContentType).Strs("fields", fields).Msg("Instagram card with fields without a reader")
		}
	}
}

// tellAll says what is true of the message as a whole: what it answers or passes on, and when it goes away.
func tellAll(cm *bridgev2.ConvertedMessage, msg *slidetypes.Message) *bridgev2.ConvertedMessage {
	msgpart.Complete(cm)
	first := cm.Parts[0]
	if msg.IsAIGenerated && msgpart.From(first.Extra).Kind == "" {
		msgpart.Say(first, msgpart.Content{Kind: msgpart.AIReply})
	}
	if to := msg.RepliedToMessage; to != nil {
		quote := msgpart.Quote{Of: msgpart.OfMessage, Text: to.TextBody}
		if to.Sender != nil {
			quote.Name = to.Sender.Name
		}
		msgpart.About(cm, quote)
	} else if msg.IGDIsForwarded {
		msgpart.About(cm, msgpart.Quote{Of: msgpart.OfForward})
	}
	if ends := msg.ExpirationTimestampMS.Time; ends.After(msg.TimestampMS.Time) {
		cm.Disappear = database.DisappearingSetting{
			Type:        event.DisappearingTypeAfterSend,
			Timer:       ends.Sub(msg.TimestampMS.Time),
			DisappearAt: ends,
		}
	}
	return cm
}

var webLinkRegex = regexp.MustCompile(`https?://\S+`)

func cardWords(xma *slidetypes.XMAContent, eyebrow string) (title, rest string) {
	return textfmt.CardWords(xma.TitleText, xma.HeaderTitleText, xma.HeaderSubtitleText, xma.SubtitleText, xma.CaptionBodyText, eyebrow)
}

// wrapXMA converts what Instagram shows as a card. A post or a story stays a picture (its video is fetched on demand) with
// its link beside it, any other thing is a link preview. What the person said to a story is the words of its picture, what they
// said to a post a message of its own. An answer to a story or a note says so.
func (mc *MessageConverter) wrapXMA(ctx context.Context, content *slidetypes.MessageContentXMA, msg *slidetypes.Message) []*bridgev2.ConvertedMessagePart {
	words, xma := mc.wrapText(ctx, content.XMATextBody, msg.Mentions), content.XMA
	if xma == nil && msg.ContentType == storyType { // a story that is gone may come without any card
		xma = &slidetypes.XMAContent{}
	} else if xma == nil {
		if content.XMATextBody == "" {
			return []*bridgev2.ConvertedMessagePart{unknown(content, msg.ContentType)}
		}
		return []*bridgev2.ConvertedMessagePart{words}
	}
	link := cmp.Or(textfmt.WebLink(xma.TargetURL), webLinkRegex.FindString(content.XMATextBody))
	kind := kindOf("", msg.ContentType)
	eyebrow := strings.ToLower(xma.EyebrowText)
	isStory := storyOwnerRegex.MatchString(link) || strings.Contains(eyebrow, "story") || msg.ContentType == storyType
	title, rest := cardWords(xma, xma.EyebrowText)
	if isStory {
		title, rest = cardWords(xma, "")
		title = cmp.Or(title, storyOwner(link))
		switch {
		case content.XMATextBody != "":
			if strings.HasPrefix(eyebrow, "react") || textfmt.OneEmoji(content.XMATextBody) {
				msgpart.Say(words, msgpart.Content{Kind: msgpart.StoryReaction})
			} else {
				about := &msgpart.Quote{Of: msgpart.OfStory, Name: storyOwner(link)}
				if login, _ := ctx.Value(mediadl.ContextKeyUserLogin).(*bridgev2.UserLogin); login != nil && about.Name != "" && strings.EqualFold(about.Name, login.RemoteProfile.Username) {
					about.Name, about.How = "", msgpart.HowMine
				}
				msgpart.Say(words, msgpart.Content{About: about})
			}
		case link == "" && xma.Picture() == nil:
			return []*bridgev2.ConvertedMessagePart{msgpart.Of(msgpart.StoryExpired, "")}
		case strings.Contains(eyebrow, "mention"):
			kind = msgpart.StoryMention
		default:
			kind = msgpart.Story
		}
	} else if content.XMATextBody != "" && link == "" && xma.EyebrowText != "" {
		if noteOnly, _ := cardWords(xma, ""); noteOnly == "" {
			msgpart.Say(words, msgpart.Content{About: &msgpart.Quote{Of: msgpart.OfNote, Text: xma.EyebrowText}})
			return []*bridgev2.ConvertedMessagePart{words}
		}
	}
	card := event.LinkPreview{CanonicalURL: link, Title: title, Description: rest}
	if targetID, _ := strconv.ParseInt(xma.TargetID, 10, 64); isStory || link != "" && targetID != 0 {
		if poster := mc.wrapXMAPreviewImage(ctx, xma); poster != nil {
			poster.Content.EnsureHasHTML()
			poster.Content.FormattedBody, poster.Content.Format = "", ""
			if isStory {
				said := words.Content
				poster.Content.Body, poster.Content.FormattedBody, poster.Content.Format, poster.Content.Mentions = said.Body, said.FormattedBody, said.Format, said.Mentions
				msgpart.Say(poster, msgpart.From(words.Extra))
			} else {
				poster.Content.Body = link
			}
			if link != "" {
				poster.Content.BeeperLinkPreviews = []*event.BeeperLinkPreview{{LinkPreview: card, MatchedURL: link}}
			}
			addButtons(poster.Content, link, xma.CTAButtons)
			if kind != "" {
				msgpart.Say(poster, msgpart.Content{Kind: kind})
			}
			parts := []*bridgev2.ConvertedMessagePart{mc.fetchXMA(ctx, xma, poster)}
			if content.XMATextBody != "" && !isStory {
				words.ID = "xma-text-body"
				parts = append(parts, words)
			}
			return parts
		}
	}
	if link == "" && isStory && words.Content.Body != "" {
		return []*bridgev2.ConvertedMessagePart{words}
	} else if link == "" {
		msgpart.AddLine(words.Content, title, "")
		msgpart.AddLine(words.Content, rest, "")
	} else {
		if words.Content.Body == "" {
			words.Content.Body = link
		}
		preview, dbMeta := mc.wrapLinkPreview(ctx, xma, card)
		words.Content.BeeperLinkPreviews = []*event.BeeperLinkPreview{preview}
		words.DBMetadata = dbMeta
		mc.addPictures(ctx, words, xma.ExtraPictures()...)
		if xma.IsProfile() {
			kind = cmp.Or(kind, msgpart.Profile)
		}
	}
	addButtons(words.Content, link, xma.CTAButtons)
	if words.Content.Body == "" && kind == "" {
		return []*bridgev2.ConvertedMessagePart{unknown(content, msg.ContentType)}
	}
	if said := msgpart.From(words.Extra); kind != "" && said.About == nil && said.Kind == "" {
		msgpart.Say(words, msgpart.Content{Kind: kind})
	}
	return []*bridgev2.ConvertedMessagePart{words}
}

var storyOwnerRegex = regexp.MustCompile(`/stories/([^/?]+)`)

func storyOwner(link string) string {
	if m := storyOwnerRegex.FindStringSubmatch(link); m != nil && m[1] != "direct" && m[1] != "highlights" {
		return m[1]
	}
	return ""
}

func addButtons(content *event.MessageEventContent, card string, buttons []*slidetypes.CTAButton) {
	for _, b := range buttons {
		if b != nil {
			textfmt.AddButton(content, b.Title, b.ActionURL, card)
		}
	}
}

// wrapXMAPreviewImage is the picture of a card, nil when it has none that can be had.
func (mc *MessageConverter) wrapXMAPreviewImage(ctx context.Context, xma *slidetypes.XMAContent) *bridgev2.ConvertedMessagePart {
	img := xma.Picture()
	if img == nil {
		return nil
	}
	part := mc.wrapMedia(ctx, "xma preview image", 0, mediadl.ReuploadParams{
		AttachmentType: table.AttachmentTypeImage,
		URL:            img.URL,
		PreviewWidth:   img.Width,
		PreviewHeight:  img.Height,
	})
	if msgpart.From(part.Extra).Kind == msgpart.MediaFailed {
		return nil
	}
	return part
}

// wrapLinkPreview adds the picture to a card. The part that shows the card keeps the metadata, so the picture is found again.
func (mc *MessageConverter) wrapLinkPreview(ctx context.Context, xma *slidetypes.XMAContent, card event.LinkPreview) (*event.BeeperLinkPreview, any) {
	preview := &event.BeeperLinkPreview{LinkPreview: card, MatchedURL: card.CanonicalURL}
	pic := mc.wrapXMAPreviewImage(ctx, xma)
	if pic == nil {
		return preview, nil
	}
	textfmt.PreviewImage(preview, pic.Content)
	return preview, pic.DBMetadata
}

// addPictures puts small pictures beside a part. Each has an address and metadata of its own (MessageMetadata.Pictures).
func (mc *MessageConverter) addPictures(ctx context.Context, part *bridgev2.ConvertedMessagePart, urls ...string) {
	var pictures []msgpart.Picture
	var metas []json.RawMessage
	for i, link := range urls {
		if link == "" || i == maxPictures {
			break
		}
		pic := mc.wrapMedia(ctx, "picture", 0, mediadl.ReuploadParams{AttachmentType: table.AttachmentTypeImage, URL: link, Picture: i + 1})
		if msgpart.From(pic.Extra).Kind == msgpart.MediaFailed {
			break
		}
		meta := pic.DBMetadata.(*metaid.MessageMetadata)
		pictures, metas = append(pictures, msgpart.Picture{URL: string(pic.Content.URL)}), append(metas, meta.DirectMediaMeta)
	}
	if len(pictures) == 0 {
		return
	}
	msgpart.Say(part, msgpart.Content{Pictures: pictures})
	meta, ok := part.DBMetadata.(*metaid.MessageMetadata)
	if !ok || meta == nil {
		meta = &metaid.MessageMetadata{}
		part.DBMetadata = meta
	}
	if mc.DirectMedia {
		meta.Pictures = metas
	}
}

// maxPictures is what the page takes beside a card.
const maxPictures = 6

// wrapSong is a music sticker: a playable part of the song, or its name alone.
func (mc *MessageConverter) wrapSong(ctx context.Context, song *slidetypes.MessageContentMusicSticker) *bridgev2.ConvertedMessagePart {
	name := strings.Trim(song.AudioTrack.Title+"\n"+song.AudioTrack.DisplayArtist, "\n")
	part := mc.wrapMedia(ctx, "music sticker", 0, mc.musicStickerReuploadParams(song))
	if msgpart.From(part.Extra).Kind == msgpart.MediaFailed {
		zerolog.Ctx(ctx).Debug().Msg("Showing a music sticker without its sound")
		part = msgpart.Of(msgpart.Song, name)
	} else {
		if name != "" { // its file has only a machine name; the title is the file's name, and the artist is what it says
			part.Content.FileName, part.Content.Body = cmp.Or(song.AudioTrack.Title, name), cmp.Or(song.AudioTrack.DisplayArtist, name)
		}
		part.Content.MSC3245Voice = nil
		msgpart.Say(part, msgpart.Content{Kind: msgpart.Song})
	}
	mc.addPictures(ctx, part, song.PreviewURL)
	return part
}

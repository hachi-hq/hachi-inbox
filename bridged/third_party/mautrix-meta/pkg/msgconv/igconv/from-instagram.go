// mautrix-meta - A Matrix-Facebook Messenger and Instagram DM puppeting bridge.
// Copyright (C) 2026 Tulir Asokan
//
// This program is free software: you can redistribute it and/or modify
// it under the terms of the GNU Affero General Public License as published by
// the Free Software Foundation, either version 3 of the License, or
// (at your option) any later version.
//
// This program is distributed in the hope that it will be useful,
// but WITHOUT ANY WARRANTY; without even the implied warranty of
// MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
// GNU Affero General Public License for more details.
//
// You should have received a copy of the GNU Affero General Public License
// along with this program.  If not, see <https://www.gnu.org/licenses/>.

package igconv

import (
	"cmp"
	"context"
	"fmt"
	"html"
	"strings"

	"github.com/rs/zerolog"
	"go.mau.fi/util/ptr"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/format"
	"maunium.net/go/mautrix/id"

	"github.com/hachi-hq/hachi-inbox/bridged/msgpart"
	"go.mau.fi/mautrix-meta/pkg/instameow"
	"go.mau.fi/mautrix-meta/pkg/instameow/slidetypes"
	"go.mau.fi/mautrix-meta/pkg/messagix/table"
	"go.mau.fi/mautrix-meta/pkg/metaid"
	"go.mau.fi/mautrix-meta/pkg/msgconv/mediadl"
	"go.mau.fi/mautrix-meta/pkg/msgconv/textfmt"
)

func (mc *MessageConverter) getBasicUserInfo(ctx context.Context, user networkid.UserID) (id.UserID, string, error) {
	ghost, err := mc.Bridge.GetGhostByID(ctx, user)
	if err != nil {
		return "", "", fmt.Errorf("failed to get ghost by ID: %w", err)
	}
	login := mc.Bridge.GetCachedUserLoginByID(networkid.UserLoginID(user))
	if login != nil {
		return login.UserMXID, ghost.Name, nil
	}
	return ghost.Intent.GetMXID(), ghost.Name, nil
}

func (mc *MessageConverter) ToMatrix(
	ctx context.Context,
	portal *bridgev2.Portal,
	client *instameow.Client,
	userLogin *bridgev2.UserLogin,
	intent bridgev2.MatrixAPI,
	messageID networkid.MessageID,
	msg *slidetypes.Message,
	disableXMA bool,
) *bridgev2.ConvertedMessage {
	ctx = context.WithValue(ctx, mediadl.ContextKeyIGClient, client)
	ctx = context.WithValue(ctx, mediadl.ContextKeyIntent, intent)
	ctx = context.WithValue(ctx, mediadl.ContextKeyUserLogin, userLogin)
	ctx = context.WithValue(ctx, mediadl.ContextKeyPortal, portal)
	ctx = context.WithValue(ctx, mediadl.ContextKeyFetchXMA, !disableXMA)
	ctx = context.WithValue(ctx, mediadl.ContextKeyMsgID, messageID)
	cm := &bridgev2.ConvertedMessage{
		Parts: make([]*bridgev2.ConvertedMessagePart, 0),
	}
	if msg.RepliedToMessageID != "" {
		cm.ReplyTo = &networkid.MessageOptionalPartID{
			MessageID: metaid.MakeFBMessageID(msg.RepliedToMessageID),
		}
		if msg.RepliedToMessage != nil {
			cm.ReplyToUser = metaid.MakeUserID(msg.RepliedToMessage.SenderFBID)
			cm.ReplyToLogin = metaid.MakeUserLoginID(msg.RepliedToMessage.SenderFBID)
		}
	}
	logNewFields(ctx, msg) // Hachi patch
	switch content := msg.Content.Content.(type) {
	case *slidetypes.MessageContentText:
		cm.Parts = append(cm.Parts, mc.wrapText(ctx, content.TextBody, msg.Mentions))
	case *slidetypes.MessageContentAdminText:
		adminText := mc.wrapAdminText(content.TextFragments, msg.IGDSnippet)
		adminText.DontBridge = content.IsReactionActionLog // the reaction is on its message already
		cm.Parts = append(cm.Parts, adminText)
	case *slidetypes.MessageContentImage:
		for i, att := range content.Attachments {
			cm.Parts = append(cm.Parts, mc.wrapMedia(ctx, "image", i, mc.attachmentReuploadParams(att, table.AttachmentTypeImage)))
		}
	case *slidetypes.MessageContentVideo:
		for i, att := range content.Videos {
			cm.Parts = append(cm.Parts, mc.wrapMedia(ctx, "video", i, mc.attachmentReuploadParams(att, table.AttachmentTypeVideo)))
		}
	case *slidetypes.MessageContentAudio:
		for i, att := range content.AudioAttachments {
			cm.Parts = append(cm.Parts, mc.wrapMedia(ctx, "audio", i, mc.audioReuploadParams(att)))
		}
	case *slidetypes.MessageContentMultiMedia:
		for i, att := range content.Attachments {
			cm.Parts = append(cm.Parts, mc.wrapMedia(ctx, "multimedia", i, mc.attachmentReuploadParams(att, table.AttachmentTypeNone)))
		}
	case *slidetypes.MessageContentAnimatedMedia:
		for i, att := range content.AnimatedMedia {
			cm.Parts = append(cm.Parts, mc.wrapMedia(ctx, "animated media", i, mc.animatedMediaReuploadParams(att)))
		}
	case *slidetypes.MessageContentRavenImage:
		if (content.Attachment == nil || mc.DisableViewOnce) && content.ViewMode.ViewType() != "" {
			cm.Parts = append(cm.Parts, msgpart.Of(msgpart.ViewOnce, ""))
		} else {
			cm.Parts = append(cm.Parts, mc.wrapMedia(ctx, "raven image", 0, mc.attachmentReuploadParams(content.Attachment, table.AttachmentTypeImage)))
		}
	case *slidetypes.MessageContentRavenVideo:
		if (content.Attachment == nil || mc.DisableViewOnce) && content.ViewMode.ViewType() != "" {
			cm.Parts = append(cm.Parts, msgpart.Of(msgpart.ViewOnce, ""))
		} else {
			cm.Parts = append(cm.Parts, mc.wrapMedia(ctx, "raven video", 0, mc.attachmentReuploadParams(content.Attachment, table.AttachmentTypeVideo)))
		}
	case *slidetypes.MessageContentSticker:
		cm.Parts = append(cm.Parts, mc.wrapMedia(ctx, "sticker", 0, mc.stickerReuploadParams(content)))
	case *slidetypes.MessageContentMusicSticker:
		cm.Parts = append(cm.Parts, mc.wrapSong(ctx, content))
	case *slidetypes.MessageContentXMA:
		cm.Parts = append(cm.Parts, mc.wrapXMA(ctx, content, msg)...)
	case *slidetypes.MessageContentAIRichResponse:
		// TODO the AI types haven't been observed in the wild to confirm the schema
		cm.Parts = append(cm.Parts, mc.wrapText(ctx, content.UnifiedResponse, nil))
		msgpart.Say(cm.Parts[0], msgpart.Content{Kind: msgpart.AIReply})
	case *slidetypes.MessageContentAISearchResponse:
		answer := mc.wrapText(ctx, content.MessageTextBody, nil)
		for _, source := range content.SearchSources {
			msgpart.AddLine(answer.Content, cmp.Or(source.SourceTitle, source.SourceURL), textfmt.WebLink(source.SourceURL))
		}
		msgpart.Say(answer, msgpart.Content{Kind: msgpart.AIReply})
		cm.Parts = append(cm.Parts, answer)
	case slidetypes.MessageContentUnknown:
		cm.Parts = append(cm.Parts, mc.wrapUnknown(ctx, content, msg)...)
	default:
		// This shouldn't happen since all the structs are defined in our code
		zerolog.Ctx(ctx).Warn().Type("content_struct", content).Msg("Unrecognized content struct in message")
		cm.Parts = append(cm.Parts, unknown(content, msg.ContentType))
	}
	return tellAll(cm, msg)
}

func (mc *MessageConverter) MetaToMatrixText(ctx context.Context, text string, mentions slidetypes.MentionList) *event.MessageEventContent {
	return textfmt.IGToMatrixText(ctx, text, mentions.ToSocket(), mc.getBasicUserInfo)
}

func (mc *MessageConverter) wrapText(ctx context.Context, text string, mentions slidetypes.MentionList) *bridgev2.ConvertedMessagePart {
	return &bridgev2.ConvertedMessagePart{
		Type:    event.EventMessage,
		Content: mc.MetaToMatrixText(ctx, text, mentions),
	}
}

func (mc *MessageConverter) wrapAdminText(fragments []slidetypes.TextFragment, snippet string) *bridgev2.ConvertedMessagePart {
	var buf strings.Builder
	for _, f := range fragments {
		htmlText := event.TextToHTML(f.Plaintext)
		uri := ptr.Val(f.LinkFragment).URI
		if strings.HasPrefix(uri, "instagram://thread/") {
			continue // a button of the app ("Customize chat")
		}
		// TODO convert instagram://user?username=... links into mentions?
		if strings.HasPrefix(uri, "http") {
			_, _ = buf.WriteString(fmt.Sprintf(`<a href="%s">%s</a>`, html.EscapeString(uri), htmlText))
		} else {
			buf.WriteString(htmlText)
		}
	}
	content := format.HTMLToContent(cmp.Or(buf.String(), event.TextToHTML(snippet)))
	content.MsgType = event.MsgNotice
	if kind, who := textfmt.TimerLine(content.Body); kind != "" { // Hachi patch
		return msgpart.Of(kind, who)
	}
	return &bridgev2.ConvertedMessagePart{
		Type:    event.EventMessage,
		Content: &content,
	}
}

func (mc *MessageConverter) wrapMedia(
	ctx context.Context,
	typeName string,
	index int,
	params mediadl.ReuploadParams,
) *bridgev2.ConvertedMessagePart {
	params.DirectMedia = mc.DirectMedia
	params.MaxFileSize = mc.MaxFileSize
	if params.RefreshMeta == nil {
		params.RefreshMeta = &mediadl.MediaRefreshMeta{}
	}
	params.RefreshMeta.PartIndex = index

	partID := networkid.PartID(fmt.Sprintf("%s-%d", strings.ReplaceAll(typeName, " ", ""), index))
	if index == 0 {
		partID = ""
	}
	ctx = context.WithValue(ctx, mediadl.ContextKeyPartID, partID)
	return msgpart.Try(ctx, partID, msgpart.MediaFailed, func(ctx context.Context) (*bridgev2.ConvertedMessagePart, error) {
		return mediadl.ReuploadFileToMatrix(ctx, params)
	})
}

func (mc *MessageConverter) attachmentReuploadParams(att *slidetypes.Attachment, typ table.AttachmentType) mediadl.ReuploadParams {
	if att == nil {
		return mediadl.ReuploadParams{}
	}
	return mediadl.ReuploadParams{
		AttachmentType: typ,
		URL:            cmp.Or(att.AttachmentCDNURL, att.PreviewCDNURL),
		PreviewWidth:   att.PreviewWidth,
		PreviewHeight:  att.PreviewHeight,
		RefreshMeta:    &mediadl.MediaRefreshMeta{AttachmentFBID: att.AttachmentFBID},
	}
}

func (mc *MessageConverter) audioReuploadParams(att *slidetypes.AudioAttachment) mediadl.ReuploadParams {
	if att == nil {
		return mediadl.ReuploadParams{}
	}
	return mediadl.ReuploadParams{
		AttachmentType: table.AttachmentTypeAudio,
		URL:            att.AttachmentCDNURL,
		Duration:       att.PlayableDurationMS,
		RefreshMeta:    &mediadl.MediaRefreshMeta{AttachmentFBID: att.AttachmentFBID},
	}
}

func (mc *MessageConverter) animatedMediaReuploadParams(att *slidetypes.AnimatedAttachment) mediadl.ReuploadParams {
	if att == nil {
		return mediadl.ReuploadParams{}
	}
	var typ table.AttachmentType
	var filename, url, mimeType string
	if att.AttachmentWebpURL != "" && (att.IsSticker || att.AttachmentMP4URL == "") {
		typ = table.AttachmentTypeSticker
		filename = att.AltText
		url = att.AttachmentWebpURL
		mimeType = "image/webp"
	} else if att.AttachmentMP4URL != "" {
		typ = table.AttachmentTypeAnimatedImage
		url = att.AttachmentMP4URL
		mimeType = "video/mp4"
	} else if att.PreviewCDNURL != "" {
		typ = table.AttachmentTypeImage
		url = att.PreviewCDNURL
	}
	return mediadl.ReuploadParams{
		AttachmentType: typ,
		URL:            url,
		PreviewWidth:   att.PreviewWidth,
		PreviewHeight:  att.PreviewHeight,
		MimeType:       mimeType,
		FileName:       filename,
	}
}

func (mc *MessageConverter) stickerReuploadParams(att *slidetypes.MessageContentSticker) mediadl.ReuploadParams {
	if att == nil {
		return mediadl.ReuploadParams{}
	}
	return mediadl.ReuploadParams{
		AttachmentType: table.AttachmentTypeSticker,
		URL:            att.PreviewURL,
		FileName:       att.AltText,
		PreviewWidth:   att.PreviewWidth,
		PreviewHeight:  att.PreviewHeight,
	}
}

func (mc *MessageConverter) musicStickerReuploadParams(att *slidetypes.MessageContentMusicSticker) mediadl.ReuploadParams {
	if att == nil {
		return mediadl.ReuploadParams{}
	}
	return mediadl.ReuploadParams{
		AttachmentType: table.AttachmentTypeAudio,
		URL:            att.AudioTrack.Web30SPreviewDownloadURL,
		RefreshMeta:    &mediadl.MediaRefreshMeta{AttachmentFBID: att.MediaContentFBID},
	}
}

// mautrix-meta - A Matrix-Facebook Messenger and Instagram DM puppeting bridge.
// Copyright (C) 2024 Tulir Asokan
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

package msgconv

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"net/url"
	"strings"
	"time"

	"github.com/rs/zerolog"
	"go.mau.fi/util/exmime"
	"go.mau.fi/util/ffmpeg"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/instamadilloAddMessage"
	"go.mau.fi/whatsmeow/proto/waArmadilloApplication"
	"go.mau.fi/whatsmeow/proto/waArmadilloXMA"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waConsumerApplication"
	"go.mau.fi/whatsmeow/proto/waMediaTransport"
	"go.mau.fi/whatsmeow/proto/waMsgApplication"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	_ "golang.org/x/image/webp"
	"google.golang.org/protobuf/proto"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/event"

	"github.com/hachi-hq/hachi-inbox/bridged/msgpart"
	"go.mau.fi/mautrix-meta/pkg/messagix"
	"go.mau.fi/mautrix-meta/pkg/messagix/table"
	"go.mau.fi/mautrix-meta/pkg/metaid"
	"go.mau.fi/mautrix-meta/pkg/msgconv/mediadl"
	"go.mau.fi/mautrix-meta/pkg/msgconv/textfmt"
)

func (mc *MessageConverter) WhatsAppTextToMatrix(ctx context.Context, text *waCommon.MessageText) *bridgev2.ConvertedMessagePart {
	content := textfmt.MetaToMatrixText(ctx, text.GetText(), nil, mc.getBasicUserInfo)
	silent := false
	if len(text.Commands) > 0 {
		for _, cmd := range text.Commands {
			switch cmd.GetCommandType() {
			case waCommon.Command_SILENT:
				silent = true
				content.Mentions.Room = false
			case waCommon.Command_EVERYONE:
				if !silent {
					content.Mentions.Room = true
				}
			case waCommon.Command_AI:
				// TODO ???
			}
		}
	}
	if len(text.GetMentionedJID()) > 0 {
		content.Format = event.FormatHTML
		content.FormattedBody = event.TextToHTML(content.Body)
		for _, jid := range text.GetMentionedJID() {
			parsed, err := types.ParseJID(jid)
			if err != nil {
				zerolog.Ctx(ctx).Err(err).Str("jid", jid).Msg("Failed to parse mentioned JID")
				continue
			}
			mxid, displayname, err := mc.getBasicUserInfo(ctx, metaid.MakeWAUserID(parsed))
			if err != nil {
				zerolog.Ctx(ctx).Err(err).Str("jid", jid).Msg("Failed to get user info for mentioned JID")
				continue
			}
			if !silent {
				content.Mentions.UserIDs = append(content.Mentions.UserIDs, mxid)
			}
			mentionText := "@" + jid
			content.Body = strings.ReplaceAll(content.Body, mentionText, displayname)
			content.FormattedBody = strings.ReplaceAll(content.FormattedBody, mentionText, fmt.Sprintf(`<a href="%s">%s</a>`, mxid.URI().MatrixToURL(), event.TextToHTML(displayname)))
		}
	}
	return &bridgev2.ConvertedMessagePart{
		Type:    event.EventMessage,
		Content: content,
	}
}

type MediaTransportContainer interface {
	GetTransport() *waMediaTransport.WAMediaTransport
}

type AttachmentTransport[Integral MediaTransportContainer, Ancillary any] interface {
	GetIntegral() Integral
	GetAncillary() Ancillary
}

type AttachmentMessage[Integral MediaTransportContainer, Ancillary any, Transport AttachmentTransport[Integral, Ancillary]] interface {
	Decode() (Transport, error)
}

type AttachmentMessageWithCaption[Integral MediaTransportContainer, Ancillary any, Transport AttachmentTransport[Integral, Ancillary]] interface {
	GetCaption() *waCommon.MessageText
}

type DirectMediaWhatsApp struct {
	Key        []byte              `json:"key"`
	Type       whatsmeow.MediaType `json:"type"`
	SHA256     []byte              `json:"sha256"`
	EncSHA256  []byte              `json:"enc_sha256"`
	DirectPath string              `json:"direct_path"`
}

func (f *DirectMediaWhatsApp) GetDirectPath() string {
	return f.DirectPath
}

func (f *DirectMediaWhatsApp) GetMediaType() whatsmeow.MediaType {
	return f.Type
}

func (f *DirectMediaWhatsApp) GetMediaKey() []byte {
	return f.Key
}

func (f *DirectMediaWhatsApp) GetFileSHA256() []byte {
	return f.SHA256
}

func (f *DirectMediaWhatsApp) GetFileEncSHA256() []byte {
	return f.EncSHA256
}

var (
	_ whatsmeow.DownloadableMessage = (*DirectMediaWhatsApp)(nil)
	_ whatsmeow.MediaTypeable       = (*DirectMediaWhatsApp)(nil)
)

type convertFunc func(ctx context.Context, data []byte, mimeType, fileName string) ([]byte, string, string, error)

func convertWhatsAppAttachment[
	Transport AttachmentTransport[Integral, Ancillary],
	Integral MediaTransportContainer,
	Ancillary any,
](
	ctx context.Context,
	mc *MessageConverter,
	msg AttachmentMessage[Integral, Ancillary, Transport],
	mediaType whatsmeow.MediaType,
	fileName string,
	convert convertFunc,
) (metadata Ancillary, media, caption *bridgev2.ConvertedMessagePart, err error) {
	var typedTransport Transport
	typedTransport, err = msg.Decode()
	if err != nil {
		return
	}
	untypedTransport := any(typedTransport)
	if stickerTransport, ok := untypedTransport.(*waMediaTransport.StickerTransport); ok {
		if receiverFetchID := stickerTransport.Ancillary.GetReceiverFetchID(); receiverFetchID != "" {
			metadata = typedTransport.GetAncillary()
			media, err = mc.reuploadReceiverFetchSticker(ctx, receiverFetchID)
			return
		}
	}
	msgWithCaption, ok := msg.(AttachmentMessageWithCaption[Integral, Ancillary, Transport])
	if ok && len(msgWithCaption.GetCaption().GetText()) > 0 {
		caption = mc.WhatsAppTextToMatrix(ctx, msgWithCaption.GetCaption())
		caption.Content.MsgType = event.MsgText
	}
	metadata = typedTransport.GetAncillary()
	transport := typedTransport.GetIntegral().GetTransport()
	media, err = mc.reuploadWhatsAppAttachment(ctx, transport, mediaType, fileName, convert)
	return
}

func (mc *MessageConverter) reuploadReceiverFetchSticker(ctx context.Context, receiverFetchID string) (*bridgev2.ConvertedMessagePart, error) {
	client := ctx.Value(mediadl.ContextKeyFBClient).(*messagix.Client)
	media, err := client.FetchReceiverFetchMedia(ctx, receiverFetchID)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch sticker %s: %w", receiverFetchID, err)
	}
	return mediadl.ReuploadFileToMatrix(ctx, mediadl.ReuploadParams{
		AttachmentType: table.AttachmentTypeSticker,
		URL:            media.URL,
		MimeType:       media.MimeType,
		Width:          media.Width,
		Height:         media.Height,
		MaxFileSize:    mc.MaxFileSize,
	})
}

func (mc *MessageConverter) reuploadWhatsAppAttachment(
	ctx context.Context,
	transport *waMediaTransport.WAMediaTransport,
	mediaType whatsmeow.MediaType,
	fileName string,
	convert convertFunc,
) (*bridgev2.ConvertedMessagePart, error) {
	client := ctx.Value(mediadl.ContextKeyWAClient).(*whatsmeow.Client)
	intent := ctx.Value(mediadl.ContextKeyIntent).(bridgev2.MatrixAPI)
	portal := ctx.Value(mediadl.ContextKeyPortal).(*bridgev2.Portal)
	paths, _ := ctx.Value(mediadl.ContextKeyWAMediaPaths).(map[string]string)
	if path := paths[transport.GetAncillary().GetObjectID()]; path != "" && transport.GetIntegral() != nil {
		transport = proto.CloneOf(transport)
		transport.Integral.DirectPath = proto.String(path)
	}
	mimeType := transport.GetAncillary().GetMimetype()
	if !strings.ContainsRune(fileName, '.') {
		fileName += exmime.ExtensionFromMimetype(mimeType)
	}

	if mc.DirectMedia {
		msgID := ctx.Value(mediadl.ContextKeyMsgID).(networkid.MessageID)
		var partID networkid.PartID
		if ctx.Value(mediadl.ContextKeyPartID) != nil {
			partID = ctx.Value(mediadl.ContextKeyPartID).(networkid.PartID)
		}
		loginID := portal.Receiver
		login, ok := ctx.Value(mediadl.ContextKeyUserLogin).(*bridgev2.UserLogin)
		if ok {
			loginID = login.ID
		}
		mediaID := metaid.MakeMediaID(metaid.DirectMediaTypeWhatsAppV2, loginID, msgID, partID)
		content := &event.MessageEventContent{
			Body: fileName,
			Info: &event.FileInfo{
				MimeType: mimeType,
				Size:     int(transport.GetAncillary().GetFileLength()),
			},
		}
		var err error
		content.URL, err = mc.Bridge.Matrix.GenerateContentURI(ctx, mediaID)
		if err != nil {
			return nil, err
		}
		directMediaMeta, err := json.Marshal(DirectMediaWhatsApp{
			Key:        transport.Integral.MediaKey,
			Type:       mediaType,
			SHA256:     transport.Integral.FileSHA256,
			EncSHA256:  transport.Integral.FileEncSHA256,
			DirectPath: transport.GetIntegral().GetDirectPath(),
		})
		if err != nil {
			return nil, err
		}
		return &bridgev2.ConvertedMessagePart{
			Type:    event.EventMessage,
			Content: content,
			DBMetadata: &metaid.MessageMetadata{
				DirectMediaMeta: directMediaMeta,
			},
			Extra: make(map[string]any),
		}, nil
	}
	data, err := client.DownloadFB(ctx, transport.GetIntegral(), mediaType)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", bridgev2.ErrMediaDownloadFailed, err)
	}
	if convert != nil {
		data, mimeType, fileName, err = convert(ctx, data, mimeType, fileName)
		if err != nil {
			return nil, err
		}
	}
	mxc, file, err := intent.UploadMedia(ctx, portal.MXID, data, fileName, mimeType)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", bridgev2.ErrMediaReuploadFailed, err)
	}
	return &bridgev2.ConvertedMessagePart{
		Type: event.EventMessage,
		Content: &event.MessageEventContent{
			Body: fileName,
			URL:  mxc,
			Info: &event.FileInfo{
				MimeType: mimeType,
				Size:     len(data),
			},
			File: file,
		},
		Extra: make(map[string]any),
	}, nil
}

func (mc *MessageConverter) convertWhatsAppImage(ctx context.Context, image *waConsumerApplication.ConsumerApplication_ImageMessage) (converted, caption *bridgev2.ConvertedMessagePart, err error) {
	metadata, converted, caption, err := convertWhatsAppAttachment[*waMediaTransport.ImageTransport](ctx, mc, image, whatsmeow.MediaImage, "image", nil)
	addImageMetadata(converted, metadata)
	return
}

func addImageMetadata(converted *bridgev2.ConvertedMessagePart, metadata *waMediaTransport.ImageTransport_Ancillary) {
	if converted == nil {
		return
	}
	converted.Content.MsgType = event.MsgImage
	converted.Content.Info.Width = int(metadata.GetWidth())
	converted.Content.Info.Height = int(metadata.GetHeight())
}

func (mc *MessageConverter) convertWhatsAppSticker(ctx context.Context, sticker *waConsumerApplication.ConsumerApplication_StickerMessage) (converted, caption *bridgev2.ConvertedMessagePart, err error) {
	metadata, converted, caption, err := convertWhatsAppAttachment[*waMediaTransport.StickerTransport](ctx, mc, sticker, whatsmeow.MediaImage, "sticker", nil)
	addStickerMetadata(converted, metadata)
	return
}

func addStickerMetadata(converted *bridgev2.ConvertedMessagePart, metadata *waMediaTransport.StickerTransport_Ancillary) {
	if converted == nil {
		return
	}
	converted.Type = event.EventSticker
	if metadata.GetReceiverFetchID() == "" || converted.Content.Info.Width == 0 {
		converted.Content.Info.Width = int(metadata.GetWidth())
	}
	if metadata.GetReceiverFetchID() == "" || converted.Content.Info.Height == 0 {
		converted.Content.Info.Height = int(metadata.GetHeight())
	}
}

func (mc *MessageConverter) convertWhatsAppDocument(ctx context.Context, document *waConsumerApplication.ConsumerApplication_DocumentMessage) (converted, caption *bridgev2.ConvertedMessagePart, err error) {
	_, converted, caption, err = convertWhatsAppAttachment[*waMediaTransport.DocumentTransport](ctx, mc, document, whatsmeow.MediaDocument, cmp.Or(document.GetFileName(), "file"), nil)
	if converted != nil {
		converted.Content.MsgType = event.MsgFile
		if strings.HasPrefix(converted.Content.Info.MimeType, "audio/") { // Hachi patch
			converted.Content.MsgType = event.MsgAudio
		}
	}
	return
}

func (mc *MessageConverter) convertWhatsAppAudio(ctx context.Context, audio *waConsumerApplication.ConsumerApplication_AudioMessage) (converted, caption *bridgev2.ConvertedMessagePart, err error) {
	// Treat all audio messages as voice messages, official clients don't set the flag for some reason
	isVoiceMessage := true // audio.GetPTT()
	metadata, converted, caption, err := convertWhatsAppAttachment[*waMediaTransport.AudioTransport](ctx, mc, audio, whatsmeow.MediaAudio, "audio", func(ctx context.Context, data []byte, mimeType, fileName string) ([]byte, string, string, error) {
		if isVoiceMessage && !strings.HasPrefix(mimeType, "audio/ogg") {
			data, err = ffmpeg.ConvertBytes(ctx, data, ".ogg", []string{}, []string{"-c:a", "libopus"}, mimeType)
			if err != nil {
				return data, mimeType, fileName, fmt.Errorf("%w audio to ogg/opus: %w", bridgev2.ErrMediaConvertFailed, err)
			}
			fileName += ".ogg"
			mimeType = "audio/ogg"
		}
		return data, mimeType, fileName, nil
	})
	if converted != nil {
		converted.Content.MsgType = event.MsgAudio
		converted.Content.Info.Duration = int(metadata.GetSeconds() * 1000)
		if isVoiceMessage {
			converted.Content.MSC3245Voice = &event.MSC3245Voice{}
			converted.Content.MSC1767Audio = &event.MSC1767Audio{
				Duration: converted.Content.Info.Duration,
				Waveform: []int{},
			}
		}
	}
	return
}

func (mc *MessageConverter) convertWhatsAppVideo(ctx context.Context, video *waConsumerApplication.ConsumerApplication_VideoMessage) (converted, caption *bridgev2.ConvertedMessagePart, err error) {
	metadata, converted, caption, err := convertWhatsAppAttachment[*waMediaTransport.VideoTransport](ctx, mc, video, whatsmeow.MediaVideo, "video", nil)
	addVideoMetadata(converted, metadata)
	return
}

func addVideoMetadata(converted *bridgev2.ConvertedMessagePart, metadata *waMediaTransport.VideoTransport_Ancillary) {
	if converted == nil {
		return
	}
	converted.Content.MsgType = event.MsgVideo
	converted.Content.Info.Width = int(metadata.GetWidth())
	converted.Content.Info.Height = int(metadata.GetHeight())
	converted.Content.Info.Duration = int(metadata.GetSeconds() * 1000)
	// FB is annoying and sends images in video containers sometimes
	if strings.HasPrefix(converted.Content.Info.MimeType, "image/") {
		converted.Content.MsgType = event.MsgImage
	} else if metadata.GetGifPlayback() {
		converted.Extra["info"] = map[string]any{
			"fi.mau.gif":           true,
			"fi.mau.loop":          true,
			"fi.mau.autoplay":      true,
			"fi.mau.hide_controls": true,
			"fi.mau.no_audio":      true,
		}
	}
}

func (mc *MessageConverter) convertWhatsAppMedia(ctx context.Context, rawContent *waConsumerApplication.ConsumerApplication_Content) (converted, caption *bridgev2.ConvertedMessagePart, err error) {
	switch content := rawContent.GetContent().(type) {
	case *waConsumerApplication.ConsumerApplication_Content_ImageMessage:
		return mc.convertWhatsAppImage(ctx, content.ImageMessage)
	case *waConsumerApplication.ConsumerApplication_Content_StickerMessage:
		return mc.convertWhatsAppSticker(ctx, content.StickerMessage)
	case *waConsumerApplication.ConsumerApplication_Content_ViewOnceMessage:
		switch realContent := content.ViewOnceMessage.GetViewOnceContent().(type) {
		case *waConsumerApplication.ConsumerApplication_ViewOnceMessage_ImageMessage:
			return mc.convertWhatsAppImage(ctx, realContent.ImageMessage)
		case *waConsumerApplication.ConsumerApplication_ViewOnceMessage_VideoMessage:
			return mc.convertWhatsAppVideo(ctx, realContent.VideoMessage)
		default:
			return nil, nil, fmt.Errorf("unrecognized view once message type %T", realContent)
		}
	case *waConsumerApplication.ConsumerApplication_Content_DocumentMessage:
		return mc.convertWhatsAppDocument(ctx, content.DocumentMessage)
	case *waConsumerApplication.ConsumerApplication_Content_AudioMessage:
		return mc.convertWhatsAppAudio(ctx, content.AudioMessage)
	case *waConsumerApplication.ConsumerApplication_Content_VideoMessage:
		return mc.convertWhatsAppVideo(ctx, content.VideoMessage)
	default:
		return nil, nil, fmt.Errorf("unrecognized media message type %T", content)
	}
}

func (mc *MessageConverter) waConsumerToMatrix(ctx context.Context, rawContent *waConsumerApplication.ConsumerApplication_Content) (parts []*bridgev2.ConvertedMessagePart) {
	parts = make([]*bridgev2.ConvertedMessagePart, 0, 2)
	switch content := rawContent.GetContent().(type) {
	case *waConsumerApplication.ConsumerApplication_Content_MessageText:
		parts = append(parts, mc.WhatsAppTextToMatrix(ctx, content.MessageText))
	case *waConsumerApplication.ConsumerApplication_Content_ExtendedTextMessage:
		parts = append(parts, mc.waLinkToMatrix(ctx, content.ExtendedTextMessage))
	case *waConsumerApplication.ConsumerApplication_Content_ImageMessage,
		*waConsumerApplication.ConsumerApplication_Content_StickerMessage,
		*waConsumerApplication.ConsumerApplication_Content_ViewOnceMessage,
		*waConsumerApplication.ConsumerApplication_Content_DocumentMessage,
		*waConsumerApplication.ConsumerApplication_Content_AudioMessage,
		*waConsumerApplication.ConsumerApplication_Content_VideoMessage:
		if mc.DisableViewOnce && rawContent.GetViewOnceMessage() != nil {
			parts = append(parts, msgpart.Of(msgpart.ViewOnce, ""))
			break
		}
		var caption *bridgev2.ConvertedMessagePart
		parts = append(parts, msgpart.Try(ctx, "", msgpart.MediaFailed, func(ctx context.Context) (converted *bridgev2.ConvertedMessagePart, err error) {
			converted, caption, err = mc.convertWhatsAppMedia(ctx, rawContent)
			return
		}))
		if caption != nil {
			parts = append(parts, caption)
		}
	case *waConsumerApplication.ConsumerApplication_Content_LocationMessage:
		parts = append(parts, &bridgev2.ConvertedMessagePart{
			Type: event.EventMessage,
			Content: &event.MessageEventContent{
				MsgType: event.MsgLocation,
				Body:    strings.TrimSpace(content.LocationMessage.GetLocation().GetName() + "\n" + content.LocationMessage.GetAddress()),
				GeoURI:  fmt.Sprintf("geo:%f,%f", content.LocationMessage.GetLocation().GetDegreesLatitude(), content.LocationMessage.GetLocation().GetDegreesLongitude()),
			},
		})
	case *waConsumerApplication.ConsumerApplication_Content_LiveLocationMessage:
		part := msgpart.Of(msgpart.LiveLocation, content.LiveLocationMessage.GetCaption().GetText())
		part.Content.MsgType = event.MsgLocation
		part.Content.GeoURI = fmt.Sprintf("geo:%f,%f", content.LiveLocationMessage.GetLocation().GetDegreesLatitude(), content.LiveLocationMessage.GetLocation().GetDegreesLongitude())
		parts = append(parts, part)
	default:
		if part := mc.waOtherToMatrix(ctx, rawContent); part != nil {
			parts = append(parts, part)
		}
	}
	return
}

func (mc *MessageConverter) waLocationMessageToMatrix(ctx context.Context, content *waArmadilloXMA.ExtendedContentMessage, parsedURL *url.URL) (parts []*bridgev2.ConvertedMessagePart) {
	lat := parsedURL.Query().Get("lat")
	long := parsedURL.Query().Get("long")
	return []*bridgev2.ConvertedMessagePart{mapPicture(&bridgev2.ConvertedMessagePart{
		Type: event.EventMessage,
		Content: &event.MessageEventContent{
			MsgType: event.MsgLocation,
			GeoURI:  fmt.Sprintf("geo:%s,%s", lat, long),
			Body:    msgpart.Lines(content.GetTitleText(), content.GetSubtitleText()),
		},
	}, mc.waCardPicture(ctx, 2, content.GetPreviews()...))}
}

func (mc *MessageConverter) waExtendedContentMessageToMatrix(ctx context.Context, content *waArmadilloXMA.ExtendedContentMessage) (parts []*bridgev2.ConvertedMessagePart) {
	for _, cta := range content.GetCtas() {
		parsedURL, err := url.Parse(cta.GetNativeURL())
		if err == nil && parsedURL.Scheme == "messenger" && parsedURL.Host == "location_share" {
			return mc.waLocationMessageToMatrix(ctx, content, parsedURL)
		}
	}
	return mc.waCardToMatrix(ctx, content)
}

func (mc *MessageConverter) waRavenMessageToMatrix(ctx context.Context, message *waArmadilloApplication.Armadillo_Content_RavenMessage) (*bridgev2.ConvertedMessagePart, error) {
	if mc.DisableViewOnce && (message.GetEphemeralType() == waArmadilloApplication.Armadillo_Content_RavenMessage_VIEW_ONCE || message.GetEphemeralType() == waArmadilloApplication.Armadillo_Content_RavenMessage_ALLOW_REPLAY) {
		return msgpart.Of(msgpart.ViewOnce, ""), nil
	}
	switch message.GetMediaContent().(type) {
	case *waArmadilloApplication.Armadillo_Content_RavenMessage_ImageMessage:
		img, err := message.DecodeImageMessage()
		if err != nil {
			return nil, fmt.Errorf("failed to decode raven image message: %w", err)
		}
		converted, err := mc.reuploadWhatsAppAttachment(ctx, img.GetIntegral().GetTransport(), whatsmeow.MediaImage, "image", nil)
		if err != nil {
			return nil, err
		}
		addImageMetadata(converted, img.GetAncillary())
		return converted, nil
	case *waArmadilloApplication.Armadillo_Content_RavenMessage_VideoMessage:
		video, err := message.DecodeVideoMessage()
		if err != nil {
			return nil, fmt.Errorf("failed to decode raven video message: %w", err)
		}
		converted, err := mc.reuploadWhatsAppAttachment(ctx, video.GetIntegral().GetTransport(), whatsmeow.MediaVideo, "video", nil)
		if err != nil {
			return nil, err
		}
		addVideoMetadata(converted, video.GetAncillary())
		return converted, nil
	default:
		return nil, fmt.Errorf("unrecognized raven media %T", message.GetMediaContent())
	}
}

func (mc *MessageConverter) waArmadilloGalleryToMatrix(ctx context.Context, message *waArmadilloApplication.Armadillo_Content_ImageGalleryMessage) []*bridgev2.ConvertedMessagePart {
	images, err := message.Decode()
	if err != nil {
		zerolog.Ctx(ctx).Err(err).Msg("Failed to decode gallery")
		return []*bridgev2.ConvertedMessagePart{msgpart.Of(msgpart.MediaFailed, "")}
	}
	parts := make([]*bridgev2.ConvertedMessagePart, len(images))
	for i, img := range images {
		partID := metaid.MakeMessagePartID(i)
		// Hachi patch: without the ID each picture's address leads to the first one.
		ctx := context.WithValue(ctx, mediadl.ContextKeyPartID, partID)
		parts[i] = msgpart.Try(ctx, partID, msgpart.MediaFailed, func(ctx context.Context) (*bridgev2.ConvertedMessagePart, error) {
			converted, err := mc.reuploadWhatsAppAttachment(ctx, img.GetIntegral().GetTransport(), whatsmeow.MediaImage, "image", nil)
			addImageMetadata(converted, img.GetAncillary())
			return converted, err
		})
	}
	return parts
}

func (mc *MessageConverter) waArmadilloToMatrix(ctx context.Context, rawContent *waArmadilloApplication.Armadillo_Content) (parts []*bridgev2.ConvertedMessagePart, replyOverride *waCommon.MessageKey) {
	parts = make([]*bridgev2.ConvertedMessagePart, 0, 2)
	switch content := rawContent.GetContent().(type) {
	case *waArmadilloApplication.Armadillo_Content_ExtendedContentMessage:
		return mc.waExtendedContentMessageToMatrix(ctx, content.ExtendedContentMessage), nil
	case *waArmadilloApplication.Armadillo_Content_BumpExistingMessage_:
		parts = append(parts, &bridgev2.ConvertedMessagePart{
			Type: event.EventMessage,
			Content: &event.MessageEventContent{
				MsgType: event.MsgText,
				Body:    "👆", // the message it answers is what is meant
			},
		})
		replyOverride = content.BumpExistingMessage.GetKey()
	case *waArmadilloApplication.Armadillo_Content_RavenMessage_, *waArmadilloApplication.Armadillo_Content_RavenMessageMsgr:
		parts = append(parts, msgpart.Try(ctx, "", msgpart.MediaFailed, func(ctx context.Context) (*bridgev2.ConvertedMessagePart, error) {
			return mc.waRavenMessageToMatrix(ctx, cmp.Or(rawContent.GetRavenMessage(), rawContent.GetRavenMessageMsgr()))
		}))
	case *waArmadilloApplication.Armadillo_Content_ImageGalleryMessage_:
		return mc.waArmadilloGalleryToMatrix(ctx, content.ImageGalleryMessage), nil
	default:
		if part := mc.waSignalToMatrix(ctx, rawContent); part != nil {
			parts = append(parts, part)
		}
	}
	return
}

func (mc *MessageConverter) WhatsAppToMatrix(
	ctx context.Context,
	portal *bridgev2.Portal,
	plainClient *messagix.Client,
	client *whatsmeow.Client,
	userLogin *bridgev2.UserLogin,
	intent bridgev2.MatrixAPI,
	messageID networkid.MessageID,
	evt *events.FBMessage,
) *bridgev2.ConvertedMessage {
	ctx = context.WithValue(ctx, mediadl.ContextKeyFBClient, plainClient)
	ctx = context.WithValue(ctx, mediadl.ContextKeyWAClient, client)
	ctx = context.WithValue(ctx, mediadl.ContextKeyIntent, intent)
	ctx = context.WithValue(ctx, mediadl.ContextKeyUserLogin, userLogin)
	ctx = context.WithValue(ctx, mediadl.ContextKeyPortal, portal)
	ctx = context.WithValue(ctx, mediadl.ContextKeyMsgID, messageID)
	cm := &bridgev2.ConvertedMessage{}
	if disappear := evt.FBApplication.GetMetadata().GetChatEphemeralSetting(); disappear != nil {
		cm.Disappear = database.DisappearingSetting{
			Timer: time.Duration(disappear.GetEphemeralExpiration()) * time.Second,
		}
		switch disappear.GetEphemeralityType() {
		case waMsgApplication.MessageApplication_EphemeralSetting_SEEN_BASED_WITH_TIMER:
			cm.Disappear.Type = event.DisappearingTypeAfterRead
		case waMsgApplication.MessageApplication_EphemeralSetting_SEND_BASED_WITH_TIMER,
			waMsgApplication.MessageApplication_EphemeralSetting_UNKNOWN:
			cm.Disappear.Type = event.DisappearingTypeAfterSend
		case waMsgApplication.MessageApplication_EphemeralSetting_SEEN_ONCE:
			cm.Disappear.Timer = 5 * time.Minute
			cm.Disappear.Type = event.DisappearingTypeAfterRead
		}
		if cm.Disappear.Timer == 0 {
			cm.Disappear.Type = event.DisappearingTypeNone
		}
		meta := portal.Metadata.(*metaid.PortalMetadata)
		if evt.Message != nil && cm.Disappear != portal.Disappear && disappear.EphemeralSettingTimestamp != nil && *disappear.EphemeralSettingTimestamp > meta.EphemeralSettingTimestamp {
			meta.EphemeralSettingTimestamp = *disappear.EphemeralSettingTimestamp
			portal.UpdateDisappearingSetting(ctx, cm.Disappear, bridgev2.UpdateDisappearingSettingOpts{
				Sender:     intent,
				Timestamp:  evt.Info.Timestamp,
				Implicit:   true,
				Save:       true,
				SendNotice: true,
			})
		}
	}

	var replyOverride *waCommon.MessageKey
	switch typedMsg := evt.Message.(type) {
	case *waConsumerApplication.ConsumerApplication:
		cm.Parts = mc.waConsumerToMatrix(ctx, typedMsg.GetPayload().GetContent())
	case *waArmadilloApplication.Armadillo:
		cm.Parts, replyOverride = mc.waArmadilloToMatrix(ctx, typedMsg.GetPayload().GetContent())
	case *instamadilloAddMessage.AddMessagePayload:
		cm.Parts = []*bridgev2.ConvertedMessagePart{msgpart.Of(msgpart.Unknown)}
		if disappear := typedMsg.GetMetadata().GetEphemeralityParams(); disappear != nil {
			cm.Disappear = database.DisappearingSetting{
				Timer: time.Duration(disappear.GetEphemeralDurationSec()) * time.Second,
				Type:  event.DisappearingTypeAfterSend,
			}
		}
	default:
		if disappear := evt.FBApplication.GetMetadata().GetChatEphemeralSetting(); evt.Message == nil && disappear != nil {
			meta := portal.Metadata.(*metaid.PortalMetadata)
			dontBridge := cm.Disappear == portal.Disappear
			if disappear.EphemeralSettingTimestamp == nil || disappear.GetEphemeralSettingTimestamp() > meta.EphemeralSettingTimestamp {
				meta.EphemeralSettingTimestamp = disappear.GetEphemeralSettingTimestamp()
				portal.UpdateDisappearingSetting(ctx, cm.Disappear, bridgev2.UpdateDisappearingSettingOpts{
					Sender:    intent,
					Timestamp: evt.Info.Timestamp,
					Save:      true,
				})
			} else {
				dontBridge = true
				zerolog.Ctx(ctx).Debug().
					Int64("setting_timestamp", disappear.GetEphemeralSettingTimestamp()).
					Int64("portal_setting_timestamp", meta.EphemeralSettingTimestamp).
					Msg("Ignoring outdated disappearing timer change")
			}
			cm.Parts = []*bridgev2.ConvertedMessagePart{{
				Type:    event.EventMessage,
				Content: bridgev2.DisappearingMessageNotice(cm.Disappear.Timer, false),
				Extra: map[string]any{
					"com.beeper.action_message": map[string]any{
						"type":       "disappearing_timer",
						"timer":      cm.Disappear.Timer.Milliseconds(),
						"timer_type": cm.Disappear.Type,
						"implicit":   false,
					},
				},
				DontBridge: dontBridge,
			}}
		} else {
			cm.Parts = []*bridgev2.ConvertedMessagePart{msgpart.Of(msgpart.Unknown, "")}
		}
	}
	if qm := evt.FBApplication.GetMetadata().GetQuotedMessage(); qm != nil {
		pcp, _ := types.ParseJID(qm.GetParticipant())
		// TODO what if participant is not set?
		cm.ReplyTo = &networkid.MessageOptionalPartID{
			MessageID: metaid.MakeWAMessageID(evt.Info.Chat, pcp, qm.GetStanzaID()),
		}
		if words := quotedWords(qm); words != "" {
			msgpart.About(cm, msgpart.Quote{Of: msgpart.OfMessage, Text: words})
		}
	} else if replyOverride != nil {
		pcp, _ := types.ParseJID(replyOverride.GetParticipant())
		// TODO what if participant is not set?
		cm.ReplyTo = &networkid.MessageOptionalPartID{
			MessageID: metaid.MakeWAMessageID(evt.Info.Chat, pcp, replyOverride.GetID()),
		}
	}
	if evt.FBApplication.GetMetadata().GetIsForwarded() {
		msgpart.About(cm, msgpart.Quote{Of: msgpart.OfForward})
	}
	for i, part := range cm.Parts {
		part.ID = metaid.MakeMessagePartID(i)
		if part.Content.Mentions == nil {
			part.Content.Mentions = &event.Mentions{}
		}
	}
	return cm
}

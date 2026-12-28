// mautrix-linkedin - A Matrix-LinkedIn puppeting bridge.
// Copyright (C) 2025 Sumner Evans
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

package connector

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"slices"
	"strings"

	"github.com/rs/zerolog"
	"go.mau.fi/util/jsontime"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/event"

	"github.com/hachi-hq/hachi-inbox/bridged/msgpart"
	"go.mau.fi/mautrix-linkedin/pkg/connector/linkedinfmt"
	"go.mau.fi/mautrix-linkedin/pkg/linkedingo"
)

type contextKey int

const (
	contextKeyMsgID contextKey = iota
	contextKeyPartID
)

func (l *LinkedInClient) convertToMatrix(ctx context.Context, portal *bridgev2.Portal, intent bridgev2.MatrixAPI, msg linkedingo.Message) (*bridgev2.ConvertedMessage, error) {
	var cm bridgev2.ConvertedMessage
	content, err := linkedinfmt.Parse(ctx, msg.Body.Text, msg.Body.Attributes, l.linkedinFmtParams)
	if err != nil {
		return nil, err
	}
	// Every part but a file goes into the text: one message there is one message here.
	text := &bridgev2.ConvertedMessagePart{Type: event.EventMessage, Content: content}

	if msg.Subject != "" {
		content.EnsureHasHTML()
		subjectHTML := fmt.Sprintf("<strong>%s</strong>", html.EscapeString(msg.Subject))
		if content.Body == "" {
			content.Body = msg.Subject
			content.FormattedBody = subjectHTML
		} else {
			content.Body = msg.Subject + "\n\n" + content.Body
			content.FormattedBody = subjectHTML + "<br><br>" + content.FormattedBody
		}
	}

	var forwarded *bridgev2.ConvertedMessagePart
	var forward *msgpart.Quote
	var said msgpart.Content
	ctx = context.WithValue(ctx, contextKeyMsgID, msg.MessageID())
	for i, rc := range msg.RenderContent {
		partID := networkid.PartID(fmt.Sprintf("part_%d", i))
		ctx := context.WithValue(ctx, contextKeyPartID, partID)
		media := func(convert func(context.Context) (*bridgev2.ConvertedMessagePart, error)) {
			cm.Parts = append(cm.Parts, msgpart.Try(ctx, partID, msgpart.MediaFailed, convert))
		}
		switch {
		case rc.Audio != nil:
			media(func(ctx context.Context) (*bridgev2.ConvertedMessagePart, error) {
				return l.convertAudioToMatrix(ctx, portal, intent, rc.Audio)
			})
		case rc.ExternalMedia != nil:
			media(func(ctx context.Context) (*bridgev2.ConvertedMessagePart, error) {
				return l.convertExternalMediaToMatrix(ctx, portal, intent, rc.ExternalMedia)
			})
		case rc.File != nil:
			media(func(ctx context.Context) (*bridgev2.ConvertedMessagePart, error) {
				return l.convertFileToMatrix(ctx, portal, intent, rc.File)
			})
		case rc.VectorImage != nil:
			media(func(ctx context.Context) (*bridgev2.ConvertedMessagePart, error) {
				return l.convertVectorImageToMatrix(ctx, portal, intent, rc.VectorImage)
			})
		case rc.Video != nil:
			media(func(ctx context.Context) (*bridgev2.ConvertedMessagePart, error) {
				return l.convertVideoToMatrix(ctx, portal, intent, rc.Video)
			})
		case rc.ForwardedMessage != nil:
			body, err := linkedinfmt.Parse(ctx, rc.ForwardedMessage.ForwardedBody.Text, rc.ForwardedMessage.ForwardedBody.Attributes, l.linkedinFmtParams)
			if err != nil {
				return nil, err
			}
			forwarded = &bridgev2.ConvertedMessagePart{ID: partID, Type: event.EventMessage, Content: body}
			forward = &msgpart.Quote{Of: msgpart.OfForward, Name: participantName(rc.ForwardedMessage.OriginalSender)}
		case rc.RepliedMessageContent != nil:
			original := rc.RepliedMessageContent.OriginalMessage
			if !original.EntityURN.IsEmpty() {
				cm.ReplyTo = &networkid.MessageOptionalPartID{MessageID: original.MessageID()}
			}
			said.About = &msgpart.Quote{Of: msgpart.OfMessage, Name: participantName(original.Sender), Text: original.Body.Text}
		case rc.HostURNData != nil && rc.HostURNData.Type == "FEED_UPDATE" && !rc.HostURNData.HostURN.IsEmpty():
			l.addPost(ctx, portal, intent, rc.HostURNData.HostURN, content)
		default:
			zerolog.Ctx(ctx).Debug().Str("card", rc.Other).Any("host_urn_data", rc.HostURNData).Msg("Card without a converter")
			card, picture := l.addCard(ctx, content, rc)
			if said.Kind == "" {
				said.Kind, said.At = card.Kind, card.At
			}
			if picture != nil {
				part := msgpart.Try(ctx, partID, msgpart.MediaFailed, func(ctx context.Context) (*bridgev2.ConvertedMessagePart, error) {
					return l.convertVectorImageToMatrix(ctx, portal, intent, picture)
				})
				if msgpart.From(part.Extra).Kind != msgpart.MediaFailed { // an ad says enough without its banner
					cm.Parts = append(cm.Parts, part)
				}
			}
		}
	}
	if said.Kind == "" && msg.MustAnswer() && !l.makeSender(msg.Sender).IsFromMe {
		said.Kind = msgpart.AnswerInApp
	}

	if forwarded != nil {
		if content.Body == "" {
			text, forwarded.ID, said.About = forwarded, "", forward
		} else {
			msgpart.Say(forwarded, msgpart.Content{About: forward})
			cm.Parts = append([]*bridgev2.ConvertedMessagePart{forwarded}, cm.Parts...)
		}
	}
	if text.Content.Body != "" || (len(cm.Parts) == 0 && (said.Kind != "" || said.About != nil)) {
		cm.Parts = append([]*bridgev2.ConvertedMessagePart{text}, cm.Parts...)
	} else if len(cm.Parts) == 0 && msg.MessageBodyRenderFormat == linkedingo.MessageBodyRenderFormatSystem {
		return nil, fmt.Errorf("%w: a system message without words", bridgev2.ErrIgnoringRemoteEvent)
	}
	cm.MergeCaption()
	msgpart.Complete(&cm)
	if said.Kind != "" || said.About != nil {
		msgpart.Say(cm.Parts[0], said)
	}
	if cm.Parts[0].Content.MsgType == event.MsgText && msg.MessageBodyRenderFormat == linkedingo.MessageBodyRenderFormatSystem {
		cm.Parts[0].Content.MsgType = event.MsgNotice
	}
	return &cm, nil
}

func (l *LinkedInClient) convertEditToMatrix(ctx context.Context, portal *bridgev2.Portal, intent bridgev2.MatrixAPI, existing []*database.Message, msg linkedingo.Message) (*bridgev2.ConvertedEdit, error) {
	bodyJSON, err := json.Marshal(msg.Body)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal edit body: %w", err)
	}
	// Hachi patch: only the part with the words changes. It has no ID; a picture alone gets its words by the edit.
	words := existing[0]
	if i := slices.IndexFunc(existing, func(part *database.Message) bool { return part.PartID == "" }); i >= 0 {
		words = existing[i]
	} else if len(existing) > 1 {
		words = nil
	}
	editHash := sha256.Sum256(bodyJSON)
	if words != nil {
		if existingMeta, ok := words.Metadata.(*MessageMetadata); ok && bytes.Equal(existingMeta.EditHash, editHash[:]) {
			return nil, fmt.Errorf("%w: edit body is unchanged", bridgev2.ErrIgnoringRemoteEvent)
		}
	}
	converted, err := l.convertToMatrix(ctx, portal, intent, msg)
	if err != nil {
		return nil, err
	}
	part := converted.Parts[0]
	switch {
	case part.ID != "" && len(existing) > 1 && words != nil:
		return &bridgev2.ConvertedEdit{DeletedParts: []*database.Message{words}}, nil
	case part.ID != "" && len(existing) > 1:
		return nil, fmt.Errorf("%w: edit without words", bridgev2.ErrIgnoringRemoteEvent)
	case words == nil:
		return &bridgev2.ConvertedEdit{AddedParts: &bridgev2.ConvertedMessage{Parts: []*bridgev2.ConvertedMessagePart{part}}}, nil
	}

	editPart := part.ToEditPart(words)
	meta, ok := editPart.Part.Metadata.(*MessageMetadata)
	if !ok || meta == nil {
		meta = &MessageMetadata{}
		editPart.Part.Metadata = meta
	}
	meta.EditHash = editHash[:]
	return &bridgev2.ConvertedEdit{
		ModifiedParts: []*bridgev2.ConvertedEditPart{editPart},
	}, nil
}

func (l *LinkedInClient) convertToDirectMedia(ctx context.Context, portal *bridgev2.Portal, content *event.MessageEventContent, url string, expiresAt jsontime.UnixMilli) (*bridgev2.ConvertedMessagePart, error) {
	msgID := ctx.Value(contextKeyMsgID).(networkid.MessageID)
	var partID networkid.PartID
	if ctx.Value(contextKeyPartID) != nil {
		partID = ctx.Value(contextKeyPartID).(networkid.PartID)
	}
	mediaID := MakeMediaID(l.userLogin.ID, msgID, partID)
	var err error
	content.URL, err = l.main.Bridge.Matrix.GenerateContentURI(ctx, mediaID)
	if err != nil {
		return nil, err
	}
	directMediaMeta := &DirectMediaMeta{
		MimeType:  content.Info.MimeType,
		URL:       url,
		ExpiresAt: expiresAt,
	}
	return &bridgev2.ConvertedMessagePart{
		ID:      partID,
		Type:    event.EventMessage,
		Content: content,
		DBMetadata: &MessageMetadata{
			DirectMediaMeta: directMediaMeta,
		},
	}, nil
}

func (l *LinkedInClient) convertAudioToMatrix(ctx context.Context, portal *bridgev2.Portal, intent bridgev2.MatrixAPI, audio *linkedingo.AudioMetadata) (cmp *bridgev2.ConvertedMessagePart, err error) {
	info, filename, err := l.client.GetAudioFileInfo(ctx, audio)
	if err != nil {
		return nil, err
	}
	info.Duration = int(audio.Duration.Milliseconds())
	content := &event.MessageEventContent{
		Info:    &info,
		MsgType: event.MsgAudio,
		Body:    filename,
		MSC1767Audio: &event.MSC1767Audio{
			Duration: int(audio.Duration.Milliseconds()),
		},
		MSC3245Voice: &event.MSC3245Voice{},
	}

	if l.main.DirectMedia {
		return l.convertToDirectMedia(ctx, portal, content, audio.URL, jsontime.UnixMilli{})
	}

	content.URL, content.File, err = intent.UploadMediaStream(ctx, portal.MXID, 0, true, func(w io.Writer) (*bridgev2.FileStreamResult, error) {
		err := l.client.Download(ctx, w, audio.URL)
		return &bridgev2.FileStreamResult{MimeType: content.Info.MimeType}, err
	})

	return &bridgev2.ConvertedMessagePart{
		Type:    event.EventMessage,
		Content: content,
	}, err
}

func (l *LinkedInClient) convertExternalMediaToMatrix(ctx context.Context, portal *bridgev2.Portal, intent bridgev2.MatrixAPI, media *linkedingo.ExternalMedia) (cmp *bridgev2.ConvertedMessagePart, err error) {
	content := &event.MessageEventContent{
		Info:    &event.FileInfo{MimeType: "image/gif"},
		MsgType: event.MsgImage,
		Body:    media.Title,
	}

	if l.main.DirectMedia {
		return l.convertToDirectMedia(ctx, portal, content, media.Media.URL, jsontime.UnixMilli{})
	}

	content.URL, content.File, err = intent.UploadMediaStream(ctx, portal.MXID, 0, true, func(w io.Writer) (*bridgev2.FileStreamResult, error) {
		err := l.client.Download(ctx, w, media.Media.URL)
		return &bridgev2.FileStreamResult{MimeType: content.Info.MimeType}, err
	})

	return &bridgev2.ConvertedMessagePart{
		Type:    event.EventMessage,
		Content: content,
	}, err
}

func (l *LinkedInClient) convertFileToMatrix(ctx context.Context, portal *bridgev2.Portal, intent bridgev2.MatrixAPI, attachment *linkedingo.FileAttachment) (cmp *bridgev2.ConvertedMessagePart, err error) {
	content := &event.MessageEventContent{
		Info: &event.FileInfo{
			MimeType: attachment.MediaType,
			Size:     attachment.ByteSize,
		},
		MsgType: event.MsgFile,
		Body:    attachment.Name,
	}

	if l.main.DirectMedia {
		return l.convertToDirectMedia(ctx, portal, content, attachment.URL, jsontime.UnixMilli{})
	}

	content.URL, content.File, err = intent.UploadMediaStream(ctx, portal.MXID, int64(attachment.ByteSize), true, func(w io.Writer) (*bridgev2.FileStreamResult, error) {
		err := l.client.Download(ctx, w, attachment.URL)
		return &bridgev2.FileStreamResult{
			FileName: attachment.Name,
			MimeType: content.Info.MimeType,
		}, err
	})

	return &bridgev2.ConvertedMessagePart{
		Type:    event.EventMessage,
		Content: content,
	}, err
}

// addPost puts a shared post's address and its card into the message's text.
func (l *LinkedInClient) addPost(ctx context.Context, portal *bridgev2.Portal, intent bridgev2.MatrixAPI, hostURN linkedingo.URN, textContent *event.MessageEventContent) {
	data, err := l.client.GetFeedDashUpdates(ctx, hostURN)
	if err != nil {
		zerolog.Ctx(ctx).Err(err).Msg("Failed to get a shared post, showing its address only")
		data = &linkedingo.IncludedData{}
	}

	// urn:li:fsd_update:(urn:li:activity:id,MESSAGING_RESHARE,EMPTY,DEFAULT,false)
	updateID := hostURN.String()
	updateID, _, _ = strings.Cut(updateID[strings.Index(updateID, "(")+1:], ",")

	url := "https://www.linkedin.com/feed/update/" + updateID
	linkPreview := event.BeeperLinkPreview{
		LinkPreview: event.LinkPreview{
			CanonicalURL: url,
		},
		MatchedURL: url,
	}
	if data.Actor != nil && data.Actor.Name != nil {
		linkPreview.Title = data.Actor.Name.Text
	}
	if data.Commentary != nil {
		text, ok := data.Commentary.Text.(string)
		if !ok {
			if commentary, ok := data.Commentary.Text.(map[string]any); ok {
				text, _ = commentary["text"].(string)
			}
		}
		linkPreview.LinkPreview.Description = text
	}
	var imageURL string
	if data.Thumbnail != nil {
		imageURL = data.Thumbnail.GetLargestArtifactURL()
	} else if data.Content != nil {
		var image *linkedingo.Image
		if data.Content.ArticleComponent != nil && data.Content.ArticleComponent.LargeImage != nil {
			image = data.Content.ArticleComponent.LargeImage
		} else if data.Content.ImageComponent != nil && len(data.Content.ImageComponent.Images) > 0 {
			image = &data.Content.ImageComponent.Images[0]
		}
		if image != nil && len(image.Attributes) > 0 && image.Attributes[0].DetailData != nil && image.Attributes[0].DetailData.VectorImage != nil {
			imageURL = image.Attributes[0].DetailData.VectorImage.GetLargestArtifactURL()
		}
	}
	if imageURL != "" {
		linkPreview.LinkPreview.ImageURL, linkPreview.ImageEncryption, err = intent.UploadMediaStream(ctx, portal.MXID, 0, false, func(w io.Writer) (*bridgev2.FileStreamResult, error) {
			err := l.client.Download(ctx, w, imageURL)
			if err != nil {
				return nil, err
			}
			return &bridgev2.FileStreamResult{
				MimeType: linkPreview.ImageType,
				FileName: "image.jpeg",
			}, nil
		})
		if err != nil {
			zerolog.Ctx(ctx).Err(err).Msg("failed to upload post thumbnail")
		}
	}

	if textContent.Body != "" {
		textContent.Body += " "
		if textContent.FormattedBody != "" {
			textContent.FormattedBody += " "
		}
	}
	textContent.Body += url
	if textContent.FormattedBody != "" {
		textContent.FormattedBody += fmt.Sprintf(`<a href="%s">%s</a>`, html.EscapeString(url), html.EscapeString(url))
	}
	textContent.BeeperLinkPreviews = append(textContent.BeeperLinkPreviews, &linkPreview)
}

func (l *LinkedInClient) convertVectorImageToMatrix(ctx context.Context, portal *bridgev2.Portal, intent bridgev2.MatrixAPI, img *linkedingo.VectorImage) (cmp *bridgev2.ConvertedMessagePart, err error) {
	info, filename, err := l.client.GetVectorImageFileInfo(ctx, img)
	if err != nil {
		return nil, err
	}
	content := &event.MessageEventContent{
		Info:    &info,
		MsgType: event.MsgImage,
		Body:    filename,
	}

	if l.main.DirectMedia {
		return l.convertToDirectMedia(ctx, portal, content, img.GetLargestArtifactURL(), img.GetLargestArtifact().ExpiresAt)
	}

	// TODO use smallest artifact version for thumbnail?

	content.URL, content.File, err = intent.UploadMediaStream(ctx, portal.MXID, int64(info.Size), true, func(w io.Writer) (*bridgev2.FileStreamResult, error) {
		err := l.client.Download(ctx, w, img.GetLargestArtifactURL())
		return &bridgev2.FileStreamResult{MimeType: content.Info.MimeType}, err
	})

	return &bridgev2.ConvertedMessagePart{
		Type:    event.EventMessage,
		Content: content,
	}, err
}

func (l *LinkedInClient) convertVideoToMatrix(ctx context.Context, portal *bridgev2.Portal, intent bridgev2.MatrixAPI, video *linkedingo.VideoPlayMetadata) (cmp *bridgev2.ConvertedMessagePart, err error) {
	if len(video.ProgressiveStreams) == 0 {
		return nil, fmt.Errorf("VideoPlayMetadata had no ProgressiveStreams")
	}
	stream := video.ProgressiveStreams[0]
	if len(stream.StreamingLocations) == 0 {
		return nil, fmt.Errorf("VideoPlayMetadata had no StreamingLocations")
	}

	content := &event.MessageEventContent{
		Info: &event.FileInfo{
			MimeType: stream.MediaType,
			Width:    stream.Width,
			Height:   stream.Height,
			Duration: int(video.Duration.Milliseconds()),
			Size:     stream.Size,
		},
		MsgType: event.MsgVideo,
		Body:    "video",
	}

	if video.Thumbnail != nil {
		part, err := l.convertVectorImageToMatrix(ctx, portal, intent, video.Thumbnail)
		if err != nil {
			return nil, err
		}
		content.Info.ThumbnailInfo = part.Content.Info
		content.Info.ThumbnailURL = part.Content.URL
		content.Info.ThumbnailFile = part.Content.File
	}

	if l.main.DirectMedia {
		return l.convertToDirectMedia(ctx, portal, content, stream.StreamingLocations[0].URL, jsontime.UnixMilli{})
	}

	content.URL, content.File, err = intent.UploadMediaStream(ctx, portal.MXID, 0, true, func(w io.Writer) (*bridgev2.FileStreamResult, error) {
		err := l.client.Download(ctx, w, stream.StreamingLocations[0].URL)
		return &bridgev2.FileStreamResult{MimeType: content.Info.MimeType}, err
	})

	return &bridgev2.ConvertedMessagePart{
		Type:    event.EventMessage,
		Content: content,
	}, err
}

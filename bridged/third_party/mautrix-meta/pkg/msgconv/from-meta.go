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
	"context"
	"encoding/json"
	"fmt"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"strings"

	"github.com/rs/zerolog"
	"go.mau.fi/util/jsontime"
	"go.mau.fi/util/ptr"
	_ "golang.org/x/image/webp"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"

	"github.com/hachi-hq/hachi-inbox/bridged/msgpart"
	"go.mau.fi/mautrix-meta/pkg/messagix"
	"go.mau.fi/mautrix-meta/pkg/messagix/bloks"
	"go.mau.fi/mautrix-meta/pkg/messagix/socket"
	"go.mau.fi/mautrix-meta/pkg/messagix/table"
	"go.mau.fi/mautrix-meta/pkg/metaid"
	"go.mau.fi/mautrix-meta/pkg/msgconv/mediadl"
	"go.mau.fi/mautrix-meta/pkg/msgconv/textfmt"
)

func isProbablyURLPreview(xma *table.WrappedXMA) bool {
	return xma.CTA != nil &&
		xma.CTA.Type_ == "xma_web_url" &&
		xma.CTA.TargetId == 0 &&
		xma.CTA.NativeUrl == "" &&
		strings.Contains(xma.CTA.ActionUrl, "/l.php?")
}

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

// The fake stickers that are sent when someone presses the thumbs-up
// button in Messenger. They are handled specially by the Messenger
// web client instead of being displayed as normal stickers. There are
// three variants depending on how long the sending user held down the
// send button.
const (
	facebookThumbsUpSmallStickerID  = 369239263222822
	facebookThumbsUpMediumStickerID = 369239343222814
	facebookThumbsUpLargeStickerID  = 369239383222810
)

func (mc *MessageConverter) MetaToMatrixText(ctx context.Context, text string, mentions []socket.Mention) *event.MessageEventContent {
	return textfmt.MetaToMatrixText(ctx, text, mentions, mc.getBasicUserInfo)
}

func (mc *MessageConverter) ToMatrix(
	ctx context.Context,
	portal *bridgev2.Portal,
	client *messagix.Client,
	userLogin *bridgev2.UserLogin,
	intent bridgev2.MatrixAPI,
	messageID networkid.MessageID,
	msg *table.WrappedMessage,
) (*bridgev2.ConvertedMessage, error) {
	ctx = context.WithValue(ctx, mediadl.ContextKeyFBClient, client)
	ctx = context.WithValue(ctx, mediadl.ContextKeyIntent, intent)
	ctx = context.WithValue(ctx, mediadl.ContextKeyUserLogin, userLogin)
	ctx = context.WithValue(ctx, mediadl.ContextKeyPortal, portal)
	ctx = context.WithValue(ctx, mediadl.ContextKeyMsgID, messageID)
	cm := &bridgev2.ConvertedMessage{
		Parts: make([]*bridgev2.ConvertedMessagePart, 0),
	}
	if msg.IsUnsent {
		return cm, nil
	}
	if msg.PollID != 0 {
		return mc.convertPoll(ctx, portal, msg)
	}
	// Display the thumbs-up sticker as a simple emoji message,
	// which is the same way that it is displayed for encrypted
	// chats, to be consistent between the two types of chats.
	switch msg.StickerId {
	case facebookThumbsUpLargeStickerID, facebookThumbsUpMediumStickerID, facebookThumbsUpSmallStickerID:
		if len(msg.Stickers) == 1 {
			msg.Text = "👍"
			msg.Stickers = nil
		}
	}
	// Keep track of any part IDs that are important and must be
	// kept the same in order for the message to render correctly.
	// We have to ensure that these part IDs are not overwritten
	// by later code.
	importantPartIDs := []networkid.PartID{}
	seenBlobFBIDs := map[string]bool{}
	for i, blobAtt := range msg.BlobAttachments {
		// Sometimes Facebook literally sends two exact copies
		// of LSInsertBlobAttachment, byte for byte identical,
		// for the same media, one right after the other. This
		// in particular seems to happen with the initial
		// Lightspeed table if the latest message in a thread
		// in your inbox happens to be a media. Detect this
		// and don't include two copies of the media. Note: if
		// you literally attach the exact same image to your
		// message twice, it shows up as different fbids in
		// LSInsertBlobAttachment, so that use case won't be
		// affected by this check.
		if blobAtt.AttachmentFbid != "" && seenBlobFBIDs[blobAtt.AttachmentFbid] {
			continue
		} else {
			seenBlobFBIDs[blobAtt.AttachmentFbid] = true
		}
		partID := networkid.PartID(fmt.Sprintf("blob_attachment_%d", i))
		ctx := context.WithValue(ctx, mediadl.ContextKeyPartID, partID)
		cm.Parts = append(cm.Parts, mc.blobAttachmentToMatrix(ctx, blobAtt, i))
		importantPartIDs = append(importantPartIDs, partID)
	}
	for i, legacyAtt := range msg.Attachments {
		partID := networkid.PartID(fmt.Sprintf("attachment_%d", i))
		ctx := context.WithValue(ctx, mediadl.ContextKeyPartID, partID)
		cm.Parts = append(cm.Parts, mc.legacyAttachmentToMatrix(ctx, legacyAtt, i))
		importantPartIDs = append(importantPartIDs, partID)
	}
	var urlPreviews []*table.WrappedXMA
	hasCard := false
	for i, xmaAtt := range msg.XMAAttachments {
		partID := networkid.PartID(fmt.Sprintf("xma_attachment_%d", i))
		ctx := context.WithValue(ctx, mediadl.ContextKeyPartID, partID)
		if isProbablyURLPreview(xmaAtt) {
			// URL previews are handled in the text section
			urlPreviews = append(urlPreviews, xmaAtt)
			continue
		}
		part := msgpart.Try(ctx, partID, msgpart.MediaFailed, func(ctx context.Context) (*bridgev2.ConvertedMessagePart, error) {
			return mc.xmaAttachmentToMatrix(ctx, xmaAtt)
		})
		if msgpart.From(part.Extra).Kind == msgpart.Poll && (msg.IsAdminMessage || msg.Text != "") {
			continue // the line says it, the poll is a message of its own
		}
		hasCard = true
		cm.Parts = append(cm.Parts, part)
		importantPartIDs = append(importantPartIDs, partID)
	}
	for i, sticker := range msg.Stickers {
		partID := networkid.PartID(fmt.Sprintf("sticker_%d", i))
		ctx := context.WithValue(ctx, mediadl.ContextKeyPartID, partID)
		cm.Parts = append(cm.Parts, mc.stickerToMatrix(ctx, sticker))
		importantPartIDs = append(importantPartIDs, partID)
	}
	about, kind := answered(msg)
	if msg.Text != "" || len(urlPreviews) > 0 {
		mentions, _ := (&socket.MentionData{
			MentionIDs:     msg.MentionIds,
			MentionOffsets: msg.MentionOffsets,
			MentionLengths: msg.MentionLengths,
			MentionTypes:   msg.MentionTypes,
		}).Parse()
		part := &bridgev2.ConvertedMessagePart{Type: event.EventMessage, Content: mc.MetaToMatrixText(ctx, msg.Text, mentions)}
		if msg.IsAdminMessage {
			part = lineToMatrix(ctx, msg.AdminMsgCtaType, part.Content)
		}
		for i, preview := range urlPreviews {
			c := xmaCard(preview)
			if i == 0 && len(cm.Parts) == 0 {
				// Hachi patch: the picture is kept under the part that shows it, and a part keeps one picture.
				c.picture = mc.xmaPicture(context.WithValue(ctx, mediadl.ContextKeyPartID, metaid.MakeMessagePartID(0)), preview)
			}
			others := part.Content.BeeperLinkPreviews
			part = c.on(part)
			part.Content.BeeperLinkPreviews = append(others, part.Content.BeeperLinkPreviews...)
		}
		if len(cm.Parts) == 1 && isBareCard(cm.Parts[0]) {
			// The words go with the card they were sent with.
			cm.Parts[0].Content.Body, cm.Parts[0].Content.Format, cm.Parts[0].Content.FormattedBody = part.Content.Body, part.Content.Format, part.Content.FormattedBody
			cm.Parts[0].Content.Mentions = part.Content.Mentions
			if about != nil {
				delete(cm.Parts[0].Extra, msgpart.Key) // the card is what is answered, not what is sent
			}
		} else {
			cm.Parts = append(cm.Parts, part)
		}
	}
	msgpart.Complete(cm)
	if msg.ReplySourceId != "" {
		cm.ReplyTo = &networkid.MessageOptionalPartID{MessageID: metaid.MakeFBMessageID(msg.ReplySourceId)}
		if msg.IsSubthreadStart {
			cm.ThreadRoot = &cm.ReplyTo.MessageID
			cm.ReplyTo = nil
		}
	}
	if msg.ThreadID != "" {
		cm.ThreadRoot = ptr.Ptr(metaid.MakeFBMessageID(msg.ThreadID))
	}

	for i, part := range cm.Parts {
		if part.DBMetadata == nil {
			part.DBMetadata = &metaid.MessageMetadata{}
		}
		part.DBMetadata.(*metaid.MessageMetadata).FBThreadKey = msg.ThreadKey
		// If part ID is already assigned, use the one that is given, as some code paths
		// above generate message fragments with specific part IDs so that media can refer
		// to those part IDs. Otherwise, assign a sequential integer. It is okay to my
		// knowledge for two different schemas to co-exist in the same message for part IDs,
		// as long as they are all mutually unique.
		if part.ID == "" {
			part.ID = metaid.MakeMessagePartID(i)
		}
		if part.Content.Mentions == nil {
			part.Content.Mentions = &event.Mentions{}
		}
	}

	// Hachi patch: a card's own link and words stay apart from the person's.
	if !hasCard && cm.MergeCaption() {
		// The MergeCaption method only does something if there are exactly two
		// parts in the message, and we don't add text parts to the "important"
		// slice, so we are safe to assume that if it returns true, then there is
		// exactly one item in the slice and it is the media part ID.
		cm.Parts[0].ID = importantPartIDs[0]
	}
	last := cm.Parts[len(cm.Parts)-1] // the person's words, if any
	if about != nil {
		msgpart.Say(last, msgpart.Content{About: about})
	}
	if kind != "" && msgpart.From(last.Extra).Kind != msgpart.StoryExpired {
		msgpart.Say(last, msgpart.Content{Kind: kind})
	}
	return cm, nil
}

func (mc *MessageConverter) blobAttachmentToMatrix(ctx context.Context, att *table.LSInsertBlobAttachment, partIndex int) *bridgev2.ConvertedMessagePart {
	url := att.PlayableUrl
	mime := att.PlayableUrlMimeType
	if mime == "" {
		mime = att.AttachmentMimeType
	}
	duration := att.PlayableDurationMs
	var width, height int64
	expiresAt := att.PlayableUrlExpirationTimestampMs
	if url == "" {
		url = att.PreviewUrl
		mime = att.PreviewUrlMimeType
		width, height = att.PreviewWidth, att.PreviewHeight
		expiresAt = att.PreviewUrlExpirationTimestampMs
	}

	refreshMeta := &mediadl.MediaRefreshMeta{
		ExpiresAt:      jsontime.UMInt(expiresAt),
		AttachmentFBID: att.AttachmentFbid,
		PartIndex:      partIndex,
	}

	converted, err := mc.reuploadAttachment(
		ctx, att.AttachmentType, url, att.Filename, mime, int(att.Filesize), int(width), int(height), int(duration),
		refreshMeta,
	)
	if err != nil {
		zerolog.Ctx(ctx).Err(err).Msg("Failed to transfer blob media")
		return msgpart.Of(msgpart.MediaFailed, "")
	}
	return converted
}

func (mc *MessageConverter) legacyAttachmentToMatrix(ctx context.Context, att *table.LSInsertAttachment, partIndex int) *bridgev2.ConvertedMessagePart {
	if mc.DisableViewOnce && (att.EphemeralMediaViewMode == table.EphemeralMediaViewOnce || att.EphemeralMediaViewMode == table.EphemeralMediaReplayable) {
		return msgpart.Of(msgpart.ViewOnce, "")
	}
	url := att.PlayableUrl
	mime := att.PlayableUrlMimeType
	if mime == "" {
		mime = att.AttachmentMimeType
	}
	duration := att.PlayableDurationMs
	var width, height int64
	expiresAt := att.PlayableUrlExpirationTimestampMs
	if url == "" {
		url = att.PreviewUrl
		mime = att.PreviewUrlMimeType
		width, height = att.PreviewWidth, att.PreviewHeight
		expiresAt = att.PreviewUrlExpirationTimestampMs
	}

	refreshMeta := &mediadl.MediaRefreshMeta{
		ExpiresAt:      jsontime.UMInt(expiresAt),
		AttachmentFBID: att.AttachmentFbid,
		PartIndex:      partIndex,
	}

	converted, err := mc.reuploadAttachment(
		ctx, att.AttachmentType, url, att.Filename, mime, int(att.Filesize), int(width), int(height), int(duration),
		refreshMeta,
	)
	if err != nil {
		zerolog.Ctx(ctx).Err(err).Msg("Failed to transfer media")
		return msgpart.Of(msgpart.MediaFailed, "")
	}
	return converted
}

// All stickers are rendered in the Messenger web client as 96x96
// pixels no matter what. For example you'll have a 240x240 pixel
// sticker image, and the PreviewWidth attribute says it's 128x128,
// nonetheless it's displayed at 96x96 like everything else.
const stickerSize = 96

func (mc *MessageConverter) stickerToMatrix(ctx context.Context, att *table.LSInsertStickerAttachment) *bridgev2.ConvertedMessagePart {
	url := att.PlayableUrl
	mime := att.PlayableUrlMimeType
	if url == "" {
		url = att.PreviewUrl
		mime = att.PreviewUrlMimeType
	}
	// Stickers don't typically expire, so no refresh metadata needed
	converted, err := mc.reuploadAttachment(
		ctx, table.AttachmentTypeSticker, url, att.AccessibilitySummaryText, mime, 0, stickerSize, stickerSize, 0,
		nil,
	)
	if err != nil {
		zerolog.Ctx(ctx).Err(err).Msg("Failed to transfer sticker media")
		return msgpart.Of(msgpart.MediaFailed, "")
	}
	return converted
}

func (mc *MessageConverter) xmaLocationToMatrix(ctx context.Context, att *table.WrappedXMA) *bridgev2.ConvertedMessagePart {
	if att.CTA.NativeUrl == "" {
		return msgpart.Of(msgpart.LiveLocation, att.TitleText, att.SubtitleText) // no point on the map comes with it
	}
	return mapPicture(&bridgev2.ConvertedMessagePart{
		Type: event.EventMessage,
		Content: &event.MessageEventContent{
			MsgType: event.MsgLocation,
			GeoURI:  fmt.Sprintf("geo:%s", att.CTA.NativeUrl),
			Body:    msgpart.Lines(att.TitleText, att.SubtitleText),
		},
	}, mc.xmaPicture(ctx, att))
}

// xmaPicture is the picture of a card, nil without one.
func (mc *MessageConverter) xmaPicture(ctx context.Context, att *table.WrappedXMA) *bridgev2.ConvertedMessagePart {
	if att.PreviewUrl == "" {
		return nil
	}
	converted, err := mc.reuploadAttachment(
		ctx, table.AttachmentTypeImage, att.PreviewUrl, "preview", att.PreviewUrlMimeType, 0, int(att.PreviewWidth), int(att.PreviewHeight), 0,
		&mediadl.MediaRefreshMeta{
			ExpiresAt:      jsontime.UMInt(att.PreviewUrlExpirationTimestampMs),
			AttachmentFBID: att.AttachmentFbid,
		},
	)
	if err != nil {
		zerolog.Ctx(ctx).Err(err).Msg("Failed to reupload the picture of a card")
		return nil
	}
	return converted
}

// isBareCard says that part is a card without words of its own.
func isBareCard(part *bridgev2.ConvertedMessagePart) bool {
	previews := part.Content.BeeperLinkPreviews
	return part.Content.MsgType == event.MsgText && len(previews) == 1 && part.Content.Body == previews[0].CanonicalURL
}

func (mc *MessageConverter) xmaAttachmentToMatrix(ctx context.Context, att *table.WrappedXMA) (*bridgev2.ConvertedMessagePart, error) {
	c := xmaCard(att)
	if att.CTA != nil && att.CTA.Type_ == "xma_live_location_sharing" {
		return mc.xmaLocationToMatrix(ctx, att), nil
	} else if att.CTA != nil && strings.HasPrefix(att.CTA.Type_, "xma_poll_") {
		return msgpart.Of(msgpart.Poll, c.title, c.rest), nil
	}
	if att.PlayableUrl == "" && !att.ShouldAutoplayVideo {
		c.picture = mc.xmaPicture(ctx, att)
		if c.link == "" && c.title == "" && c.picture == nil && att.XmaDataclass != "" {
			if part := mc.xmaBloksTemplateToMatrix(ctx, att.XmaDataclass); part != nil {
				return part, nil
			}
		}
		if att.PreviewUrl != "" && c.picture == nil && c.link == "" && c.title == "" {
			return nil, fmt.Errorf("the picture is all there is")
		}
		return c.on(plainWords()), nil
	}
	// Slightly hacky hack to make reuploadAttachment add gif metadata if the shouldAutoplayVideo flag is set.
	// No idea why Instagram has two different ways of flagging gifs.
	if att.ShouldAutoplayVideo {
		att.AttachmentType = table.AttachmentTypeAnimatedImage
	}
	url, mime, width, height, expiresAt := att.PlayableUrl, att.PlayableUrlMimeType, int64(0), int64(0), att.PlayableUrlExpirationTimestampMs
	if url == "" {
		url, mime, width, height, expiresAt = att.PreviewUrl, att.PreviewUrlMimeType, att.PreviewWidth, att.PreviewHeight, att.PreviewUrlExpirationTimestampMs
	}
	converted, err := mc.reuploadAttachment(
		ctx, att.AttachmentType, url, att.Filename, mime, int(att.Filesize), int(width), int(height), 0,
		&mediadl.MediaRefreshMeta{
			ExpiresAt:      jsontime.UMInt(expiresAt),
			AttachmentFBID: att.AttachmentFbid,
		},
	)
	if err != nil && (c.link != "" || c.title != "") {
		zerolog.Ctx(ctx).Err(err).Msg("Failed to transfer the video of a card")
		return c.on(plainWords()), nil
	} else if err != nil {
		return nil, err
	}
	if c.link != "" {
		converted.Content.FileName, converted.Content.Body = converted.Content.Body, ""
		return c.on(converted), nil
	}
	return converted, nil
}

type xmaTemplateDataclass struct {
	Content struct {
		CustomTemplateData *struct {
			Payload string `json:"payload"`
		} `json:"custom_template_data"`
	} `json:"content"`
}

func findBloksCall(node *bloks.BloksScriptNode, fn bloks.BloksFunctionID) *bloks.BloksScriptFuncall {
	if node == nil {
		return nil
	}
	call, ok := node.Content.(*bloks.BloksScriptFuncall)
	if !ok {
		return nil
	} else if call.Function == fn {
		return call
	}
	for idx := range call.Args {
		if found := findBloksCall(&call.Args[idx], fn); found != nil {
			return found
		}
	}
	return nil
}

func findBloksOnClick(comp *bloks.BloksTreeComponent, fn bloks.BloksFunctionID) *bloks.BloksScriptFuncall {
	script := comp.GetScript("on_click")
	if script == nil {
		return nil
	}
	return findBloksCall(&script.AST, fn)
}

func (mc *MessageConverter) xmaBloksTemplateToMatrix(ctx context.Context, dataclass string) *bridgev2.ConvertedMessagePart {
	var dc xmaTemplateDataclass
	var bundle bloks.BloksBundle
	if err := json.Unmarshal([]byte(dataclass), &dc); err != nil || dc.Content.CustomTemplateData == nil {
		return nil
	} else if err = json.Unmarshal([]byte(dc.Content.CustomTemplateData.Payload), &bundle); err != nil {
		zerolog.Ctx(ctx).Err(err).Msg("Failed to parse XMA Bloks template")
		return nil
	}
	var lines, buttons []string
	texts := bundle.FindDescendants(func(comp *bloks.BloksTreeComponent) bool {
		return comp.ComponentID == "bk.components.Text"
	})
	for _, text := range texts {
		str := text.GetAttribute("text")
		if str == "" {
			continue
		}
		isButton := text.FindAncestor(func(comp *bloks.BloksTreeComponent) bool {
			return findBloksOnClick(comp, "bk.action.xs.SendTextMessageCTA") != nil
		}) != nil
		if isButton {
			buttons = append(buttons, str)
		} else {
			lines = append(lines, str)
		}
	}
	if len(lines) == 0 && len(buttons) == 0 {
		return nil
	}
	c := card{title: strings.Join(lines, "\n")}
	for _, title := range buttons {
		c.buttons = append(c.buttons, button{title: title})
	}
	var externalURL string
	bundle.FindDescendant(func(comp *bloks.BloksTreeComponent) bool {
		if call := findBloksOnClick(comp, "bk.action.navigation.OpenUrlV2"); call != nil && len(call.Args) > 0 {
			if lit, ok := call.Args[0].Content.(*bloks.BloksScriptLiteral); ok {
				externalURL, _ = lit.Value().(string)
			}
		}
		return externalURL != ""
	})
	imageURL := bundle.FindDescendant(func(comp *bloks.BloksTreeComponent) bool {
		return comp.ComponentID == "bk.components.Image"
	}).GetAttribute("url")

	if imageURL != "" {
		var err error
		c.picture, err = mc.reuploadAttachment(ctx, table.AttachmentTypeImage, imageURL, "", "", 0, 0, 0, 0, nil)
		if err != nil {
			zerolog.Ctx(ctx).Err(err).Msg("Failed to transfer XMA template image")
		}
	}
	part := c.on(plainWords())
	if link := textfmt.WebLink(externalURL); link != "" {
		msgpart.AddLine(part.Content, link, link)
	}
	return part
}

func (mc *MessageConverter) reuploadAttachment(
	ctx context.Context, attachmentType table.AttachmentType,
	url, fileName, mimeType string,
	fileSize, width, height, duration int,
	refreshMeta *mediadl.MediaRefreshMeta,
) (*bridgev2.ConvertedMessagePart, error) {
	return mediadl.ReuploadFileToMatrix(ctx, mediadl.ReuploadParams{
		AttachmentType: attachmentType,
		URL:            url,
		FileName:       fileName,
		MimeType:       mimeType,
		FileSize:       fileSize,
		Width:          width,
		Height:         height,
		Duration:       duration,
		RefreshMeta:    refreshMeta,
		DirectMedia:    mc.DirectMedia,
		MaxFileSize:    mc.MaxFileSize,
	})
}

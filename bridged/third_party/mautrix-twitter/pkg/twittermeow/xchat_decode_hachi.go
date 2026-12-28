package twittermeow

// Hachi (task #602, bridged/third_party/README.md): the one reader of an X Chat event that stands in the chat, for live
// events and for history. What is not a message of words and files (a call, a payment, an answer of the AI, a message
// no key opens) is a types.Message with a Kind, so it takes the way of every other message.

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"go.mau.fi/util/ptr"

	"github.com/hachi-hq/hachi-inbox/bridged/msgpart"
	"go.mau.fi/mautrix-twitter/pkg/twittermeow/crypto"
	"go.mau.fi/mautrix-twitter/pkg/twittermeow/data/payload"
	"go.mau.fi/mautrix-twitter/pkg/twittermeow/data/types"
)

// Unreadable is the line for a message that cannot be opened here. It names no key version: nothing must wait for it.
func Unreadable(evt *payload.MessageEvent) *types.Message {
	return messageOfKind(evt, msgpart.Unreadable, "")
}

func messageOfKind(evt *payload.MessageEvent, kind msgpart.Kind, text string) *types.Message {
	msg := convertXChatMessageToTwitterMessage(evt, &payload.MessageContents{MessageText: &text}, "")
	msg.MessageData.Kind = kind
	return msg
}

// StandsInChat says whether DecodeChatEvent reads the event.
func StandsInChat(detail *payload.MessageEventDetail) bool {
	return detail.MessageCreateEvent != nil || detail.GrokMessageEvent != nil || detail.GrokResponseEvent != nil ||
		detail.GrokSearchResponseEvent != nil || timerChange(detail) != nil
}

func timerChange(detail *payload.MessageEventDetail) *payload.ConversationMetadataChange {
	if detail.ConversationMetadataChangeEvent == nil {
		return nil
	}
	change := detail.ConversationMetadataChangeEvent.ConversationMetadataChange
	if change == nil || change.MessageDurationChange == nil && change.MessageDurationRemove == nil {
		return nil
	}
	return change
}

// DecodeChatEvent reads an event for which StandsInChat is true. The answer is a message, or the contents that are not
// one (a reaction, an edit, nothing), or neither for the account's own settings. An error may pass: the event has to be
// read again. askForKeys (RefreshConversationKeys) runs when a key is missing; crypto.ErrKeyNotFound is for a key X did
// not have when it was asked.
func (c *Client) DecodeChatEvent(ctx context.Context, evt *payload.MessageEvent, askForKeys func() error) (*types.Message, *payload.MessageEntryContents, error) {
	detail := evt.Detail
	mce := detail.MessageCreateEvent
	if mce == nil {
		return decodeEventWithoutContents(evt), nil, nil
	}
	encrypted := isEncryptedMessageCreateEvent(mce)
	if encrypted && mce.IsUserMetadata() {
		return nil, nil, nil
	} else if !crypto.SupportsContentsEncryption(mce) {
		return Unreadable(evt), nil, nil
	} else if len(mce.Contents) == 0 {
		return nil, &payload.MessageEntryContents{}, nil
	}

	var contents *payload.MessageEntryContents
	var err error
	if encrypted {
		var key *crypto.ConversationKey
		key, err = c.conversationKeyFor(ctx, evt, askForKeys)
		if errors.Is(err, crypto.ErrKeyNotForUs) {
			return Unreadable(evt), nil, nil
		} else if err != nil {
			return nil, nil, fmt.Errorf("get XChat conversation key: %w", err)
		}
		var contentsKey []byte
		if contentsKey, err = crypto.MessageContentsKey(key.Key, evt, mce); err == nil {
			contents, err = crypto.DecryptMessageEntryContentsBytesDebug(mce.Contents, contentsKey, &c.Logger)
		}
	} else {
		contents, err = crypto.ParseMessageEntryContentsBytes(mce.Contents)
	}
	if err != nil || contents == nil {
		// The key is there and the bytes stay as they are: reading them again gives the same.
		c.Logger.Warn().Err(err).
			Str("sequence_id", ptr.Val(evt.SequenceId)).
			Str("conversation_id", ptr.Val(evt.ConversationId)).
			Int16("contents_encryption_version", ptr.Val(mce.ContentsEncryptionVersion)).
			Msg("Failed to read XChat message contents")
		return Unreadable(evt), nil, nil
	}

	if fields := payload.NewFields(); len(fields) > 0 {
		c.Logger.Info().Strs("fields", fields).Msg("X sent fields without a name")
	}

	group := strings.HasPrefix(ptr.Val(evt.ConversationId), "g")
	var msg *types.Message
	switch {
	case contents.Message != nil && hasContent(contents.Message):
		msg = convertXChatMessageToTwitterMessage(evt, contents.Message, ptr.Val(mce.ConversationKeyVersion))
	case contents.AvCallStarted != nil:
		msg = messageOfKind(evt, startedKind(contents.AvCallStarted.IsAudioOnly, group), "")
	case contents.AvCallEnded != nil:
		msg = messageOfKind(evt, callKind(contents.AvCallEnded.IsAudioOnly, group, false),
			msgpart.Length(int(ptr.Val(contents.AvCallEnded.DurationSeconds))))
	case contents.AvCallMissed != nil:
		msg = messageOfKind(evt, callKind(contents.AvCallMissed.IsAudioOnly, group, true), "")
	case contents.ScreenCaptureDetected != nil:
		msg = messageOfKind(evt, msgpart.Screenshot, "")
	default:
		return nil, contents, nil
	}
	msg.MessageData.TTL = time.Duration(ptr.Val(mce.TtlMsec)) * time.Millisecond
	return msg, nil, nil
}

// decodeEventWithoutContents: the words of the AI's answers are not in the events X sends.
func decodeEventWithoutContents(evt *payload.MessageEvent) *types.Message {
	detail := evt.Detail
	if change := timerChange(detail); change != nil {
		msg := messageOfKind(evt, msgpart.TimerOff, "")
		if change.MessageDurationChange != nil && ptr.Val(change.MessageDurationChange.TtlMsec) > 0 {
			msg.MessageData.Kind = msgpart.TimerOn
			msg.MessageData.TTL = time.Duration(*change.MessageDurationChange.TtlMsec) * time.Millisecond
		}
		return msg
	} else if detail.GrokMessageEvent != nil {
		return messageOfKind(evt, msgpart.Unknown, "") // it does not say who wrote it
	}
	msg := messageOfKind(evt, msgpart.AIReply, "")
	if detail.GrokResponseEvent != nil {
		msg.MessageData.ReplyData.ID = ptr.Val(detail.GrokResponseEvent.ReplyingToMessageSequenceId)
	}
	return msg
}

func (c *Client) conversationKeyFor(ctx context.Context, evt *payload.MessageEvent, askForKeys func() error) (*crypto.ConversationKey, error) {
	conversationID, version := ptr.Val(evt.ConversationId), ptr.Val(evt.Detail.MessageCreateEvent.ConversationKeyVersion)
	get := func() (*crypto.ConversationKey, error) {
		key, err := c.keyManager.GetConversationKey(ctx, conversationID, version)
		if err == nil && (key == nil || len(key.Key) == 0) {
			err = crypto.ErrKeyNotFound
		}
		return key, err
	}
	key, err := get()
	if !errors.Is(err, crypto.ErrKeyNotFound) {
		return key, err
	}
	// The answer can bring this key even when another one in it was malformed.
	askErr := askForKeys()
	if key, err = get(); !errors.Is(err, crypto.ErrKeyNotFound) {
		return key, err
	} else if isKeyNotForUs(askErr, version) {
		return nil, crypto.ErrKeyNotForUs
	} else if askErr != nil {
		return nil, askErr
	}
	return nil, err
}

func hasContent(m *payload.MessageContents) bool {
	return m.MessageText != nil || len(m.Attachments) > 0 || (m.ForwardedMessage != nil && ptr.Val(m.ForwardedMessage.MessageText) != "") || len(m.Ctas) > 0 || m.QuickReply != nil
}

func startedKind(audioOnly *bool, group bool) msgpart.Kind {
	if group {
		return msgpart.GroupCall
	} else if audioOnly != nil && !*audioOnly {
		return msgpart.VideoCallStarted
	}
	return msgpart.CallStarted
}

func callKind(audioOnly *bool, group, missed bool) msgpart.Kind {
	if group && !missed {
		return msgpart.GroupCall
	}
	return msgpart.CallKind(audioOnly != nil && !*audioOnly, missed)
}

// addKindAndButtons reads what a message has besides its words and files.
func addKindAndButtons(msg *types.MessageData, contents *payload.MessageContents) {
	for _, att := range contents.Attachments {
		if att == nil {
			continue
		}
		switch {
		case att.Payment != nil:
			msg.Kind = msgpart.Payment
		case att.Money != nil:
			msg.Kind = msgpart.Money // sent or asked for: X says it only in words
			if words := ptr.Val(att.Money.FallbackText); !strings.Contains(msg.Text, words) {
				msg.Text = strings.TrimPrefix(msg.Text+"\n"+words, "\n")
			}
		case att.Jetfuel != nil && msg.Text == ptr.Val(att.Jetfuel.Url):
			msg.Kind = msgpart.Unknown // its address says nothing to a person
		case att.BotMessage != nil:
			msg.Kind = msgpart.AIReply
		}
	}
	msg.Buttons = contents.Ctas
	if contents.QuickReply != nil && contents.QuickReply.Request != nil && contents.QuickReply.Request.Options != nil {
		msg.Choices = contents.QuickReply.Request.Options
	}
}

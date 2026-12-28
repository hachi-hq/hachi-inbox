package connector

import (
	"cmp"
	"context"
	"strings"

	"go.mau.fi/util/ptr"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/status"
	"maunium.net/go/mautrix/event"

	"github.com/hachi-hq/hachi-inbox/bridged/msgpart"
	"go.mau.fi/mautrix-twitter/pkg/connector/twitterfmt"
	"go.mau.fi/mautrix-twitter/pkg/twittermeow/data/payload"
	"go.mau.fi/mautrix-twitter/pkg/twittermeow/data/types"
)

// Hachi patches (task #602): what the page is told about a message (msgpart).

// wordsToMatrix is what the message says. Forwarded words stand apart from those the sender added to them.
func (tc *TwitterClient) wordsToMatrix(ctx context.Context, portal *bridgev2.Portal, msg *types.MessageData) *event.MessageEventContent {
	tc.populateMentionIDs(msg)
	words := twitterfmt.Parse(ctx, portal, msg)
	if msg.ForwardedText == "" {
		return words
	}
	forwarded := &types.MessageData{Text: msg.ForwardedText, Entities: msg.ForwardedEntities}
	tc.populateMentionIDs(forwarded)
	content := twitterfmt.Parse(ctx, portal, forwarded)
	if words.Body != "" {
		content.EnsureHasHTML()
		words.EnsureHasHTML()
		content.Body += "\n\n" + words.Body
		content.FormattedBody = "<blockquote>" + content.FormattedBody + "</blockquote>" + words.FormattedBody
		content.Mentions = content.Mentions.Merge(words.Mentions)
	}
	return content
}

// addButtons puts the buttons and the answers it offers under the words, a line each.
func addButtons(content *event.MessageEventContent, msg *types.MessageData) {
	for _, b := range msg.Buttons {
		if b != nil {
			msgpart.AddChip(content, msgpart.Chip{Kind: msgpart.Button, Text: cmp.Or(ptr.Val(b.Label), ptr.Val(b.Url)), Link: ptr.Val(b.Url)})
		}
	}
	if msg.Choices == nil {
		return
	}
	for _, choice := range msg.Choices.Options {
		if choice != nil && ptr.Val(choice.Label) != "" {
			msgpart.AddChip(content, msgpart.Chip{Kind: msgpart.Reply, Text: *choice.Label})
			msgpart.AddLine(content, ptr.Val(choice.Description), "")
		}
	}
}

// answerTo is the choice whose words an answer is, nil when they are nobody's or two choices'.
func answerTo(offered *payload.QuickReplyOptionsRequest, words string) *payload.QuickReply {
	var chosen *payload.QuickReplyOption
	if offered == nil {
		return nil
	}
	for _, choice := range offered.Options {
		if choice != nil && choice.Id != nil && strings.TrimSpace(ptr.Val(choice.Label)) == strings.TrimSpace(words) {
			if chosen != nil {
				return nil
			}
			chosen = choice
		}
	}
	if chosen == nil {
		return nil
	}
	return &payload.QuickReply{Response: &payload.QuickReplyResponse{Options: &payload.QuickReplyOptionsResponse{
		RequestId: offered.Id, Metadata: chosen.Metadata, SelectedOptionId: chosen.Id,
	}}}
}

func lifetime(msg *types.MessageData) database.DisappearingSetting {
	if msg.TTL <= 0 {
		return database.DisappearingSetting{}
	}
	return database.DisappearingSetting{Type: event.DisappearingTypeAfterSend, Timer: msg.TTL}
}

// chatLineToMatrix converts what X itself says in the chat, nil for a message.
func chatLineToMatrix(msg *types.MessageData) *bridgev2.ConvertedMessage {
	if !msg.Kind.System() {
		return nil
	}
	part := msgpart.Of(msg.Kind, msg.Text)
	part.DBMetadata = &MessageMetadata{}
	cm := &bridgev2.ConvertedMessage{Parts: []*bridgev2.ConvertedMessagePart{part}}
	if msg.Kind == msgpart.TimerOn || msg.Kind == msgpart.TimerOff {
		// As bridgev2 writes a changed timer.
		part.Extra = map[string]any{"com.beeper.action_message": map[string]any{"type": "disappearing_timer", "timer": msg.TTL.Milliseconds()}}
	} else {
		cm.Disappear = lifetime(msg)
	}
	return cm
}

// applyTimer makes a change of the timer the chat's own setting. Live events only: history brings old ones.
func applyTimer(ctx context.Context, portal *bridgev2.Portal, intent bridgev2.MatrixAPI, msg *types.MessageData) {
	if msg.Kind == msgpart.TimerOn || msg.Kind == msgpart.TimerOff {
		portal.UpdateDisappearingSetting(ctx, lifetime(msg), bridgev2.UpdateDisappearingSettingOpts{Sender: intent, Save: true})
	}
}

// aboutMessage says what the message answers, in the words that came with it, and what it is.
func aboutMessage(cm *bridgev2.ConvertedMessage, words *bridgev2.ConvertedMessagePart, msg *types.MessageData) {
	if msg.Kind != "" {
		msgpart.Say(words, msgpart.Content{Kind: msg.Kind})
	}
	if msg.ReplyData.Text != "" || msg.ReplyData.SenderName != "" {
		msgpart.About(cm, msgpart.Quote{Of: msgpart.OfMessage, Name: msg.ReplyData.SenderName, Text: msg.ReplyData.Text})
	}
}

// reportLink says that the network is gone or back, so what is sent in between waits for it.
func (tc *TwitterClient) reportLink(lost bool) {
	if !tc.IsLoggedIn() {
		return
	}
	state := status.BridgeState{StateEvent: status.StateConnected}
	if lost {
		state = status.BridgeState{StateEvent: status.StateTransientDisconnect, Error: "twitter-network-error"}
	}
	tc.userLogin.BridgeState.Send(state)
}

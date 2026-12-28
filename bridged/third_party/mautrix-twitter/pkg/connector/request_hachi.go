package connector

// Hachi (task #371, bridged/third_party/README.md): replying to a new 1:1 X Chat message request. A chat first seen
// over REST (backfill, polling) has no X Chat token, so the bridge sends the reply over REST and accepts the request
// over REST, and X refuses that reply with error 349 ("You cannot send messages to this user") until the request is
// accepted the way x.com does it, over X Chat. Here the bridge asks X Chat for the chat's token, accepts over X
// Chat, and sends once more.

import (
	"context"
	"errors"

	"github.com/rs/zerolog"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/event"

	"go.mau.fi/mautrix-twitter/pkg/twittermeow"
	"go.mau.fi/mautrix-twitter/pkg/twittermeow/crypto"
	"go.mau.fi/mautrix-twitter/pkg/twittermeow/data/response"
)

// errCannotDMUser is X's error 349, "You cannot send messages to this user."
var errCannotDMUser error = twittermeow.TwitterError{Code: 349}

// hachiRequestRetryKey marks the one send that follows an accept, so a second refusal is returned as it is.
type hachiRequestRetryKey struct{}

// isRefusedRequestReply says whether a REST send to a 1:1 chat was refused as a reply to a request, and is worth
// one accept over X Chat and one more send.
func isRefusedRequestReply(ctx context.Context, err error, otherUserID string) bool {
	return err != nil && otherUserID != "" && ctx.Value(hachiRequestRetryKey{}) == nil && errors.Is(err, errCannotDMUser)
}

// lookUpXChatToken asks X Chat for the token of a 1:1 chat that has none. It is true when the chat has one after.
func (tc *TwitterClient) lookUpXChatToken(ctx context.Context, portal *bridgev2.Portal) bool {
	if portal == nil {
		return false
	}
	meta, ok := portal.Metadata.(*PortalMetadata)
	if !ok || meta == nil {
		return false
	} else if meta.IsXChatConversation() {
		return true
	} else if dmOtherUserID(portal.ID, ParseUserLoginID(tc.userLogin.ID)) == "" {
		return false
	}
	log := zerolog.Ctx(ctx).With().Str("hachi", "x_request").Logger()
	token, err := tc.client.EnsureConversationToken(ctx, ParsePortalID(portal.ID))
	if err != nil {
		if errors.Is(err, crypto.ErrKeyNotFound) || errors.Is(err, response.ErrConversationDataMissing) {
			log.Debug().Err(err).Msg("Chat has no X Chat token")
		} else {
			log.Warn().Err(err).Msg("Failed to get the chat's X Chat token")
		}
		return false
	} else if token == "" {
		return false
	}
	// The key store saves the token on the portal; this is the same portal unless the cache gave another copy.
	if meta.ConversationToken == "" {
		meta.ConversationToken = token
		if err = portal.Save(ctx); err != nil {
			log.Warn().Err(err).Msg("Failed to save the chat's X Chat token")
		}
	}
	log.Info().Msg("Found the chat's X Chat token")
	return true
}

// acceptRequestAfterRefusedReply accepts a 1:1 chat's request over X Chat after X refused a REST reply to it. It is
// true when the request is accepted and the chat now sends over X Chat, so the reply can be sent once more.
func (tc *TwitterClient) acceptRequestAfterRefusedReply(ctx context.Context, msg *bridgev2.MatrixMessage, sendErr error) bool {
	if msg == nil || msg.Portal == nil {
		return false
	}
	otherUserID := dmOtherUserID(msg.Portal.ID, ParseUserLoginID(tc.userLogin.ID))
	if !isRefusedRequestReply(ctx, sendErr, otherUserID) {
		return false
	}
	log := zerolog.Ctx(ctx).With().Str("hachi", "x_request").Logger()
	if !tc.lookUpXChatToken(ctx, msg.Portal) {
		log.Info().Msg("X refused the reply and the chat has no X Chat token: not accepting")
		return false
	}
	err := tc.HandleMatrixAcceptMessageRequest(ctx, &bridgev2.MatrixAcceptMessageRequest{
		Event:      msg.Event,
		Content:    &event.BeeperAcceptMessageRequestEventContent{IsImplicit: true},
		Portal:     msg.Portal,
		OrigSender: msg.OrigSender,
	})
	if err != nil {
		log.Warn().Err(err).Msg("Failed to accept the request over X Chat after X refused the reply")
		return false
	}
	if msg.Portal.MessageRequest {
		msg.Portal.MessageRequest = false
		msg.Portal.UpdateBridgeInfo(ctx)
		if err = msg.Portal.Save(ctx); err != nil {
			log.Warn().Err(err).Msg("Failed to save the chat after accepting its request")
		}
	}
	log.Info().Msg("Accepted the request over X Chat after X refused the reply; sending again")
	return true
}

// createKeyAfterRefusedSend gives a 1:1 chat its X Chat key after X refused a REST send to it (task #419). X makes a
// new chat an X Chat conversation with no key and no token, and from then on refuses REST. It is true when the chat
// has a key now, so the message can be sent once more, encrypted.
func (tc *TwitterClient) createKeyAfterRefusedSend(ctx context.Context, msg *bridgev2.MatrixMessage, sendErr error) bool {
	if msg == nil || msg.Portal == nil ||
		!isRefusedRequestReply(ctx, sendErr, dmOtherUserID(msg.Portal.ID, ParseUserLoginID(tc.userLogin.ID))) {
		return false
	}
	log := zerolog.Ctx(ctx).With().Str("hachi", "x_request").Logger()
	if err := tc.client.CreateXChatDMKey(ctx, ParsePortalID(msg.Portal.ID)); errors.Is(err, twittermeow.ErrCantDMOnXChat) {
		log.Info().Msg("X refused the send and says this person can't be messaged on X Chat")
		return false
	} else if err != nil {
		log.Warn().Err(err).Msg("Failed to create the chat's X Chat key after X refused the send")
		return false
	}
	meta, ok := msg.Portal.Metadata.(*PortalMetadata)
	if !ok || !meta.CanUseXChat() {
		log.Warn().Msg("The chat's new X Chat key is not on this portal: not sending again")
		return false
	}
	log.Info().Msg("The chat has an X Chat key now; sending again")
	return true
}

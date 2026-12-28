package twittermeow

// Backport of upstream 1b0d360 (#279, "create a conversation key before sending to a DM that has none") without its
// group code, for connector/request_hachi.go. Why: bridged/third_party/README.md, task:419.

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"go.mau.fi/util/ptr"

	"go.mau.fi/mautrix-twitter/pkg/twittermeow/crypto"
	"go.mau.fi/mautrix-twitter/pkg/twittermeow/data/endpoints"
	"go.mau.fi/mautrix-twitter/pkg/twittermeow/data/payload"
	"go.mau.fi/mautrix-twitter/pkg/twittermeow/data/response"
	"go.mau.fi/mautrix-twitter/pkg/twittermeow/data/types"
)

// ErrCantDMOnXChat is a person X says this account can't message on X Chat.
var ErrCantDMOnXChat = errors.New("user can't be messaged on X Chat")

type newConversationKey struct {
	key             *crypto.ConversationKey
	participantKeys []*payload.ConversationParticipantKey
}

// CreateXChatDMKey gives a 1:1 X Chat conversation its encryption key, as x.com does before the first encrypted
// message. A key the conversation already has is fetched and kept instead.
func (c *Client) CreateXChatDMKey(ctx context.Context, conversationID string) error {
	selfID := c.GetCurrentUserID()
	members := slices.Compact(strings.Split(conversationID, ":"))
	if len(members) > 2 || !slices.Contains(members, selfID) {
		return fmt.Errorf("%s isn't a DM with the current user", conversationID)
	}
	refreshErr := c.RefreshConversationKeys(ctx, conversationID)
	if existingKey, err := c.keyManager.GetLatestConversationKey(ctx, conversationID); err == nil && existingKey != nil && len(existingKey.Key) > 0 {
		return nil
	} else if refreshErr != nil && !errors.Is(refreshErr, response.ErrConversationDataMissing) {
		return fmt.Errorf("refresh existing conversation keys: %w", refreshErr)
	} else if err != nil && !errors.Is(err, crypto.ErrKeyNotFound) {
		return fmt.Errorf("check existing conversation keys: %w", err)
	}
	keysResp, err := c.GetPublicKeys(ctx, members)
	if err != nil {
		return fmt.Errorf("fetch public keys: %w", err)
	}
	if len(members) > 1 {
		otherID := members[0]
		if otherID == selfID {
			otherID = members[1]
		}
		canDM, err := c.canDMUserOnXChat(ctx, otherID, keysResp)
		if err != nil {
			return err
		} else if !canDM {
			return ErrCantDMOnXChat
		}
	}
	rotated, err := newXChatConversationKey(conversationID, members, keysResp)
	if err != nil {
		return err
	}
	keySig, err := c.signXChatKeyChange(ctx, conversationID, rotated)
	if err != nil {
		return err
	}
	keys := make([]payload.GroupParticipantKey, len(rotated.participantKeys))
	for i, k := range rotated.participantKeys {
		keys[i] = payload.GroupParticipantKey{
			EncryptedConversationKey: *k.EncryptedConversationKey,
			PublicKeyVersion:         *k.PublicKeyVersion,
			UserID:                   *k.UserId,
		}
	}
	jsonBody, err := json.Marshal(payload.NewAddEncryptedConversationKeysMutationPayload(payload.AddEncryptedConversationKeysMutationVariables{
		ConversationID:              conversationID,
		ConversationKeyVersion:      rotated.key.KeyVersion,
		ConversationParticipantKeys: keys,
		ActionSignatures:            []payload.DeleteMessageActionSignature{*keySig},
	}))
	if err != nil {
		return err
	}
	_, respBody, err := c.makeAPIRequest(ctx, apiRequestOpts{
		URL:            endpoints.ADD_CONVERSATION_KEYS_URL,
		Method:         http.MethodPost,
		WithClientUUID: true,
		Origin:         endpoints.BASE_URL,
		ContentType:    types.ContentTypeJSON,
		Body:           jsonBody,
	})
	if err != nil {
		return err
	} else if err = parseAddConversationKeysResponse(respBody); err != nil {
		return err
	}
	return c.keyManager.PutConversationKey(ctx, rotated.key)
}

// newXChatConversationKey makes a key and wraps it for every member's newest public key.
func newXChatConversationKey(conversationID string, members []string, keysResp *response.GetPublicKeysResponse) (*newConversationKey, error) {
	latest := make(map[string]response.XChatPublicKeyWithMeta, len(members))
	for _, user := range keysResp.Data.UserResultsByRestIDs {
		for _, k := range user.Result.GetPublicKeys.PublicKeysWithTokenMap {
			current, ok := latest[user.RestID]
			if !ok || compareNumericStrings(k.PublicKeyWithMetadata.Version, current.Version) > 0 {
				latest[user.RestID] = k.PublicKeyWithMetadata
			}
		}
	}

	newKey := make([]byte, 32)
	if _, err := io.ReadFull(rand.Reader, newKey); err != nil {
		return nil, err
	}
	rotated := &newConversationKey{key: &crypto.ConversationKey{
		ConversationID: conversationID,
		KeyVersion:     strconv.FormatInt(time.Now().UnixMilli(), 10),
		Key:            newKey,
		CreatedAt:      time.Now(),
	}}
	for _, userID := range members {
		pk, ok := latest[userID]
		if !ok || pk.PublicKey.PublicKey == "" {
			return nil, fmt.Errorf("no X Chat public key for member %s", userID)
		}
		wrapped, err := crypto.WrapConversationKey(newKey, pk.PublicKey.PublicKey)
		if err != nil {
			return nil, fmt.Errorf("wrap key for %s: %w", userID, err)
		}
		rotated.participantKeys = append(rotated.participantKeys, &payload.ConversationParticipantKey{
			UserId:                   ptr.Ptr(userID),
			EncryptedConversationKey: ptr.Ptr(wrapped),
			PublicKeyVersion:         ptr.Ptr(pk.Version),
		})
	}
	return rotated, nil
}

// signXChatKeyChange signs the new key the way x.com does. The signed text holds the key itself, so it is never sent.
func (c *Client) signXChatKeyChange(ctx context.Context, conversationID string, k *newConversationKey) (*payload.DeleteMessageActionSignature, error) {
	const eventName = "ConversationKeyChangeEvent"
	senderID := c.GetCurrentUserID()
	keyPair, err := c.keyManager.GetOwnSigningKey(ctx)
	if err != nil {
		return nil, fmt.Errorf("get signing key: %w", err)
	} else if keyPair == nil || keyPair.SigningKey == nil || keyPair.KeyVersion == "" {
		return nil, errors.New("missing signing key")
	}
	messageID := uuid.NewString()
	encodedDetail, err := crypto.EncodeMessageEventDetail(&payload.MessageEventDetail{
		ConversationKeyChangeEvent: &payload.ConversationKeyChangeEvent{
			ConversationKeyVersion:      &k.key.KeyVersion,
			ConversationParticipantKeys: k.participantKeys,
			ForKeyRotation:              ptr.Ptr(false),
		},
	})
	if err != nil {
		return nil, fmt.Errorf("encode key change: %w", err)
	}
	signature, err := crypto.Sign(keyPair.SigningKey, []byte(strings.Join([]string{
		eventName, messageID, senderID, conversationID,
		k.key.KeyVersion, base64.RawStdEncoding.EncodeToString(k.key.Key),
	}, ",")))
	if err != nil {
		return nil, fmt.Errorf("sign key change: %w", err)
	}
	return &payload.DeleteMessageActionSignature{
		MessageID:                 messageID,
		EncodedMessageEventDetail: encodedDetail,
		MessageEventSignature: &payload.DeleteMessageEventSignatureJSON{
			Signature:        signature,
			PublicKeyVersion: keyPair.KeyVersion,
			SignatureVersion: crypto.SignatureVersion7,
		},
	}, nil
}

func parseAddConversationKeysResponse(respBody []byte) error {
	var resp struct {
		Data struct {
			Result *struct {
				ErrorCode string `json:"error_code"`
			} `json:"xchat_add_encrypted_conversation_key"`
		} `json:"data"`
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	if err := json.Unmarshal(respBody, &resp); err != nil {
		return fmt.Errorf("decode add conversation key response: %w", err)
	} else if len(resp.Errors) > 0 {
		return fmt.Errorf("add conversation key error: %s", resp.Errors[0].Message)
	} else if resp.Data.Result == nil {
		return errors.New("add conversation key returned no result")
	} else if resp.Data.Result.ErrorCode != "" {
		return fmt.Errorf("add conversation key failed: %s", resp.Data.Result.ErrorCode)
	}
	return nil
}

func (c *Client) canDMUserOnXChat(ctx context.Context, otherID string, keysResp *response.GetPublicKeysResponse) (bool, error) {
	for _, user := range keysResp.Data.UserResultsByRestIDs {
		if user.RestID == otherID && user.Result.ChatPermissions != nil {
			return user.Result.ChatPermissions.CanDMOnXChat, nil
		}
	}
	usersResp, err := c.GetUsersByIdsForXChat(ctx, payload.NewGetUsersByIdsForXChatVariables([]string{otherID}))
	if err != nil {
		return false, fmt.Errorf("fetch DM permissions: %w", err)
	}
	for _, r := range usersResp.Data.GetMemberResults.Results {
		if r.ID == otherID && r.MemberResults != nil && r.MemberResults.Result != nil && r.MemberResults.Result.ChatPermissions != nil {
			return r.MemberResults.Result.ChatPermissions.CanDMOnXChat, nil
		}
	}
	return false, nil
}

func compareNumericStrings(a, b string) int {
	if len(a) != len(b) {
		return len(a) - len(b)
	}
	if a < b {
		return -1
	} else if a > b {
		return 1
	}
	return 0
}

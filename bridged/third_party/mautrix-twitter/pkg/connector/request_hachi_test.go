package connector

// Hachi test (bridged/third_party/README.md, task #371): a REST reply X refused with error 349 in a 1:1 chat gets
// one accept over X Chat and one more send; any other refusal, a group, or the send after the accept does not. A chat
// that already has an X Chat token is not looked up again, and a group or a chat with oneself is never looked up.

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/event"

	"go.mau.fi/mautrix-twitter/pkg/twittermeow"
)

// restRefusal is the error twittermeow's MakeRequestFull gives for a refused REST call (http.go).
func restRefusal(code int, message string) error {
	return fmt.Errorf("HTTP 403: %w", &twittermeow.TwitterErrors{Errors: []twittermeow.TwitterError{{Code: code, Message: message}}, StatusCode: 403})
}

func TestHachiRefusedRequestReply(t *testing.T) {
	ctx := context.Background()
	refused := restRefusal(349, "You cannot send messages to this user.")
	retried := context.WithValue(ctx, hachiRequestRetryKey{}, true)
	for _, c := range []struct {
		name  string
		ctx   context.Context
		err   error
		other string
		want  bool
	}{
		{"349 in a 1:1 chat", ctx, refused, "2009540015605600256", true},
		{"349 as the send returns it", ctx, wrapTwitterMatrixError(refused), "2009540015605600256", true},
		{"349 among other errors", ctx, fmt.Errorf("HTTP 403: %w", &twittermeow.TwitterErrors{Errors: []twittermeow.TwitterError{{Code: 150}, {Code: 349}}}), "2", true},
		{"349 after the accept", retried, refused, "2", false},
		{"349 in a group", ctx, refused, "", false},
		{"another code", ctx, restRefusal(279, "Conversation does not exist"), "2", false},
		{"no body", ctx, errors.New("HTTP 403 (no response body)"), "2", false},
		{"rate limit", ctx, fmt.Errorf("HTTP 429: %w", twittermeow.ErrRatelimitExceeded), "2", false},
		{"no error", ctx, nil, "2", false},
	} {
		if got := isRefusedRequestReply(c.ctx, c.err, c.other); got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}

// A TwitterClient with no X client: a test that reaches X panics on the nil client.
func hachiOfflineClient(self string) *TwitterClient {
	return &TwitterClient{userLogin: &bridgev2.UserLogin{UserLogin: &database.UserLogin{ID: MakeUserLoginID(self)}}}
}

func hachiPortal(id string, meta *PortalMetadata) *bridgev2.Portal {
	return &bridgev2.Portal{Portal: &database.Portal{PortalKey: networkid.PortalKey{ID: networkid.PortalID(id)}, Metadata: meta}}
}

func TestHachiTokenLookUpOnlyForAOneToOneChatWithoutOne(t *testing.T) {
	ctx := context.Background()
	tc := hachiOfflineClient("1560347335166726144")
	if !tc.lookUpXChatToken(ctx, hachiPortal("1560347335166726144-2009540015605600256", &PortalMetadata{ConversationToken: "token"})) {
		t.Error("a 1:1 chat with a token: want true without asking X")
	}
	if !tc.lookUpXChatToken(ctx, hachiPortal("1560347335166726144-2009540015605600256", &PortalMetadata{ConversationKeys: map[string]*ConversationKeyData{"1": {}}})) {
		t.Error("a 1:1 chat with keys: want true without asking X")
	}
	for _, id := range []string{"g1234567890", "1560347335166726144-1560347335166726144", "111-222"} {
		if tc.lookUpXChatToken(ctx, hachiPortal(id, &PortalMetadata{})) {
			t.Errorf("%s: want false without asking X", id)
		}
	}
	if tc.lookUpXChatToken(ctx, nil) || tc.lookUpXChatToken(ctx, hachiPortal("1-2", nil)) {
		t.Error("no portal or no metadata: want false")
	}
	refused := restRefusal(349, "You cannot send messages to this user.")
	if tc.acceptRequestAfterRefusedReply(ctx, &bridgev2.MatrixMessage{MatrixEventBase: bridgev2.MatrixEventBase[*event.MessageEventContent]{Portal: hachiPortal("g1234567890", &PortalMetadata{})}}, refused) {
		t.Error("a group: want no accept")
	}
}

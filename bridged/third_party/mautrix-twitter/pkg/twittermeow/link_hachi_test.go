package twittermeow

// Hachi tests (task #602).

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/rs/zerolog"

	"go.mau.fi/mautrix-twitter/pkg/twittermeow/cookies"
	"go.mau.fi/mautrix-twitter/pkg/twittermeow/crypto"
	"go.mau.fi/mautrix-twitter/pkg/twittermeow/data/payload"
)

// The network going away is said once, and its return once the missed messages are here. X's own answers are neither.
func TestHachiTheLinkSaysWhenTheNetworkIsGone(t *testing.T) {
	gone := fmt.Errorf("read: %w", &net.OpError{Op: "read", Err: io.ErrClosedPipe})
	for _, c := range []struct {
		name  string
		drops []error // one attempt each; the last one stays
		want  []bool
	}{
		{"network gone", []error{gone, gone}, []bool{true, false}},
		{"cut", []error{fmt.Errorf("read: %w", io.EOF)}, []bool{true, false}},
		{"no more ping", []error{context.Canceled}, []bool{true, false}},
		{"X closes it", []error{fmt.Errorf("read: %w", websocket.CloseError{Code: websocket.StatusGoingAway})}, nil},
		{"rate limit", []error{ErrRatelimitExceeded}, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			client := NewClient(cookies.NewCookies(map[string]string{}), &crypto.NoOpKeyStore{}, zerolog.Nop())
			var mu sync.Mutex
			var got []bool
			client.SetXChatLinkHandler(func(lost bool) {
				mu.Lock()
				defer mu.Unlock()
				got = append(got, lost)
			})
			steady := make(chan struct{})
			attempt := 0
			client.xchat.initialRetryDelay, client.xchat.maximumRetryDelay = time.Millisecond, time.Millisecond
			client.xchat.tokenProvider = func(context.Context, bool) (string, error) { return "t", nil }
			client.xchat.connectionRunner = func(ctx context.Context, _ string, _ zerolog.Logger, connected func(context.Context, XChatLiveDrain) error) (bool, error) {
				if attempt++; attempt == 1 || attempt > len(c.drops) { // the first one connects, those after it do not until the network is back
					if err := connected(ctx, nil); err != nil {
						return false, err
					}
				}
				if attempt > len(c.drops) {
					close(steady)
					<-ctx.Done()
					return false, ctx.Err()
				}
				return false, c.drops[attempt-1]
			}
			if err := client.StartXChatWebsocket(ctx); err != nil {
				t.Fatal(err)
			}
			select {
			case <-steady:
			case <-time.After(30 * time.Second):
				t.Fatal("not connected again")
			}
			mu.Lock()
			defer mu.Unlock()
			if !slices.Equal(got, c.want) {
				t.Errorf("got %v, want %v", got, c.want)
			}
		})
	}
	if isNetworkError(nil) || isNetworkError(errors.New("bad answer")) {
		t.Error("not every error is the network")
	}
}

// The choice an answer names goes with it.
func TestHachiAnAnswerCarriesItsChoice(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	answer := &payload.QuickReply{Response: &payload.QuickReplyResponse{Options: &payload.QuickReplyOptionsResponse{SelectedOptionId: new("1")}}}
	sent, err := buildUnencryptedMessageMutationPayload(context.Background(), SendEncryptedMessageOpts{ConversationID: "1-2", Text: "Move it", QuickReply: answer}, "1", &crypto.SigningKeyPair{KeyVersion: "1", SigningKey: key})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := base64.StdEncoding.DecodeString(sent.Variables.EncodedMessageCreateEvent)
	if err != nil {
		t.Fatal(err)
	}
	var evt payload.MessageCreateEvent
	if err = payload.Decode(raw, &evt); err != nil {
		t.Fatal(err)
	}
	contents, err := crypto.ParseMessageEntryContentsBytes(evt.Contents)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := json.Marshal(contents.Message.QuickReply); string(got) != `{"response":{"options":{"selected_option_id":"1"}}}` {
		t.Errorf("%s", got)
	}
}

func TestHachiNewFieldsAreNamedOnly(t *testing.T) {
	type wider struct {
		Text  *string `thrift:"message_text,1"`
		Later *string `thrift:"later,99"`
	}
	raw, err := payload.Encode(&wider{Text: new("hi"), Later: new("secret")})
	if err != nil {
		t.Fatal(err)
	}
	payload.NewFields()
	for range 2 {
		if err = payload.Decode(raw, new(payload.MessageContents)); err != nil {
			t.Fatal(err)
		}
	}
	if got, _ := json.Marshal(payload.NewFields()); string(got) != `["MessageContents.99:STRING"]` {
		t.Errorf("%s", got)
	}
}

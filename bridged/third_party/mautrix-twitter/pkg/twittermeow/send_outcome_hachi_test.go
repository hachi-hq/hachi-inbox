package twittermeow

// Hachi test (task #544): a message send is never replayed. When X's answer is lost or unreadable, the send returns
// ErrSendOutcomeUnknown after exactly one request (X may already have the message); a send X never received or
// refused stays a plain error; other requests keep their retries.

import (
	"context"
	"encoding/base64"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/rs/zerolog"

	"go.mau.fi/mautrix-twitter/pkg/twittermeow/cookies"
	"go.mau.fi/mautrix-twitter/pkg/twittermeow/crypto"
	"go.mau.fi/mautrix-twitter/pkg/twittermeow/data/payload"
	"go.mau.fi/mautrix-twitter/pkg/twittermeow/data/types"
)

type hachiRoundTrip func(*http.Request) (*http.Response, error)

func (f hachiRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// hachiTokenStore knows one X Chat conversation token, so a send mutation goes straight to X.
type hachiTokenStore struct{ *crypto.NoOpKeyStore }

func (hachiTokenStore) GetConversationToken(context.Context, string) (string, error) {
	return "token", nil
}

// hachiSendClient is a Client whose requests all go to answer, which sees each request's body. It returns the bodies.
func hachiSendClient(t *testing.T, answer func(n int, r *http.Request) (*http.Response, error)) (*Client, func() []string) {
	t.Helper()
	var mu sync.Mutex
	var bodies []string
	c := NewClient(cookies.NewCookies(map[string]string{}), hachiTokenStore{&crypto.NoOpKeyStore{}}, zerolog.Nop())
	c.HTTP = &http.Client{Transport: hachiRoundTrip(func(r *http.Request) (*http.Response, error) {
		var b []byte
		if r.Body != nil {
			b, _ = io.ReadAll(r.Body)
			_ = r.Body.Close()
		}
		mu.Lock()
		bodies = append(bodies, string(b))
		n := len(bodies)
		mu.Unlock()
		return answer(n, r)
	})}
	return c, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), bodies...)
	}
}

func hachiReply(r *http.Request, code int, body string) (*http.Response, error) {
	return &http.Response{StatusCode: code, Header: http.Header{}, Request: r, Body: io.NopCloser(strings.NewReader(body))}, nil
}

func TestHachiMessageSendIsNeverReplayed(t *testing.T) {
	cases := []struct {
		name    string
		answer  func(r *http.Request) (*http.Response, error)
		unknown bool // ErrSendOutcomeUnknown (X may have it), else a plain error (X does not have it)
	}{
		{"connection lost after sending", func(*http.Request) (*http.Response, error) { return nil, io.ErrUnexpectedEOF }, true},
		{"X answered 503", func(r *http.Request) (*http.Response, error) { return hachiReply(r, 503, "unavailable") }, true},
		{"X answered 500 with an error body", func(r *http.Request) (*http.Response, error) {
			return hachiReply(r, 500, `{"errors":[{"code":131,"message":"Internal error"}]}`)
		}, true},
		{"X refused it (400)", func(r *http.Request) (*http.Response, error) {
			return hachiReply(r, 400, `{"errors":[{"code":349,"message":"You cannot send messages to this user."}]}`)
		}, false},
		{"never connected", func(*http.Request) (*http.Response, error) {
			return nil, &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connection refused")}
		}, false},
		{"proxy never connected", func(*http.Request) (*http.Response, error) {
			return nil, &net.OpError{Op: "proxyconnect", Net: "tcp", Err: errors.New("connection refused")}
		}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			cli, bodies := hachiSendClient(t, func(_ int, r *http.Request) (*http.Response, error) { return c.answer(r) })
			const pl = `{"text":"sample reply","request_id":"req-1"}`
			_, _, err := cli.MakeRequestFull(context.Background(), MakeRequestParams{
				URL: "https://x.com/i/api/1.1/dm/new2.json", Method: http.MethodPost, Headers: http.Header{},
				Payload: strings.NewReader(pl), ContentType: types.ContentTypeJSON, MessageSend: true,
			})
			if err == nil {
				t.Fatal("no error")
			}
			if got := errors.Is(err, ErrSendOutcomeUnknown); got != c.unknown {
				t.Fatalf("outcome unknown = %v, want %v (%v)", got, c.unknown, err)
			}
			if b := bodies(); len(b) != 1 || b[0] != pl {
				t.Fatalf("requests %q, want the one full send", b)
			}
		})
	}
}

func TestHachiRedirectedSendIsARefusal(t *testing.T) {
	cli, bodies := hachiSendClient(t, func(_ int, r *http.Request) (*http.Response, error) {
		resp, _ := hachiReply(r, http.StatusFound, "")
		resp.Header.Set("Location", "https://x.com/account/access")
		return resp, nil
	})
	cli.HTTP.CheckRedirect = func(*http.Request, []*http.Request) error { return ErrRedirectAttempted }
	_, _, err := cli.MakeRequestFull(context.Background(), MakeRequestParams{
		URL: "https://x.com/i/api/1.1/dm/new2.json", Method: http.MethodPost, Headers: http.Header{},
		Payload: strings.NewReader("{}"), ContentType: types.ContentTypeJSON, MessageSend: true,
	})
	if !errors.Is(err, ErrRedirectAttempted) || errors.Is(err, ErrSendOutcomeUnknown) {
		t.Fatalf("err = %v", err)
	}
	if n := len(bodies()); n != 1 {
		t.Fatalf("%d requests", n)
	}
}

// Requests other than message sends keep their retries (unchanged by task #544).
func TestHachiOtherRequestsStillRetry(t *testing.T) {
	cli, bodies := hachiSendClient(t, func(n int, r *http.Request) (*http.Response, error) {
		if n == 1 {
			return hachiReply(r, 503, "unavailable")
		}
		return hachiReply(r, 200, "{}")
	})
	_, _, err := cli.MakeRequestFull(context.Background(), MakeRequestParams{
		URL: "https://x.com/i/api/1.1/dm/inbox_initial_state.json", Method: http.MethodGet, Headers: http.Header{},
	})
	if err != nil {
		t.Fatal(err)
	}
	if n := len(bodies()); n != 2 {
		t.Fatalf("%d requests, want a retry", n)
	}
}

func TestHachiSendDirectMessageConfirmation(t *testing.T) {
	cases := []struct {
		name    string
		code    int
		body    string
		unknown bool
		err     bool
	}{
		{"unreadable 200", 200, "<html>gateway</html>", true, true},
		{"truncated 200", 200, `{"entries":[{"message":`, true, true},
		{"readable 200", 200, "{}", false, false}, // the connector decides whether it holds the message
		{"lost", 0, "", true, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			cli, bodies := hachiSendClient(t, func(_ int, r *http.Request) (*http.Response, error) {
				if c.code == 0 {
					return nil, io.ErrUnexpectedEOF
				}
				return hachiReply(r, c.code, c.body)
			})
			_, err := cli.SendDirectMessage(context.Background(), &payload.SendDirectMessagePayload{
				ConversationID: "1-2", RequestID: "req-1", Text: "sample reply",
			})
			if (err != nil) != c.err || errors.Is(err, ErrSendOutcomeUnknown) != c.unknown {
				t.Fatalf("err = %v", err)
			}
			b := bodies()
			if len(b) != 1 || !strings.Contains(b[0], `"request_id":"req-1"`) {
				t.Fatalf("requests %q", b)
			}
		})
	}
}

func TestHachiSendMutationConfirmation(t *testing.T) {
	cases := []struct {
		name        string
		code        int
		body        string
		messageSend bool
		unknown     bool
	}{
		{"unreadable 200", 200, "not json", true, true},
		{"no message event", 200, `{"data":{}}`, true, true},
		{"undecodable message event", 200, `{"data":{"xchat_send_create_message_event":{"encoded_message_event":"%%%"}}}`, true, true},
		// GraphQL errors in a 200: only a clear refusal is definite (send_errors_hachi.go).
		{"GraphQL refusal by kind", 200, `{"errors":[{"message":"Authorization: Denied by access control","kind":"Permissions","source":"Client"}]}`, true, false},
		{"GraphQL refusal under extensions", 200, `{"errors":[{"message":"Bad request","extensions":{"kind":"Validation"}}]}`, true, false},
		{"GraphQL refusal by code", 200, `{"errors":[{"code":349,"message":"You cannot send messages to this user."}]}`, true, false},
		{"GraphQL refusal with a text code under extensions", 200, `{"errors":[{"message":"Denied","extensions":{"code":"FORBIDDEN","kind":"Permissions"}}]}`, true, false},
		{"GraphQL refusal by a code written as text", 200, `{"errors":[{"message":"You cannot send messages to this user.","extensions":{"code":"349"}}]}`, true, false},
		{"GraphQL timeout with a text code", 200, `{"errors":[{"message":"Timeout","extensions":{"code":"TIMEOUT","source":"Server"}}]}`, true, true},
		{"GraphQL timeout", 200, `{"errors":[{"code":29,"message":"Timeout: Unspecified","kind":"Operational","name":"TimeoutError","source":"Server"}]}`, true, true},
		{"GraphQL internal error", 200, `{"errors":[{"code":131,"message":"Internal error","extensions":{"source":"Server"}}]}`, true, true},
		{"GraphQL error that says nothing more", 200, `{"errors":[{"message":"Something went wrong"}]}`, true, true},
		{"GraphQL error on an edit", 200, `{"errors":[{"code":29,"message":"Timeout: Unspecified"}]}`, false, false},
		{"lost", 0, "", true, true},
		{"503", 503, "unavailable", true, true},
		{"refused", 403, `{"errors":[{"code":200,"message":"Forbidden."}]}`, true, false},
		// A reaction, edit or pin is not a message send: unchanged.
		{"reaction without a message event", 200, `{"data":{}}`, false, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			cli, bodies := hachiSendClient(t, func(_ int, r *http.Request) (*http.Response, error) {
				if c.code == 0 {
					return nil, io.ErrUnexpectedEOF
				}
				return hachiReply(r, c.code, c.body)
			})
			pl := payload.NewSendMessageMutationPayload(payload.SendMessageMutationVariables{ConversationID: "1-2", MessageID: "req-1"})
			_, err := cli.sendMessageMutation(context.Background(), pl, c.messageSend)
			if err == nil {
				t.Fatal("no error")
			}
			if errors.Is(err, ErrSendOutcomeUnknown) != c.unknown {
				t.Fatalf("outcome unknown = %v, want %v (%v)", !c.unknown, c.unknown, err)
			}
			if c.messageSend {
				if n := len(bodies()); n != 1 {
					t.Fatalf("%d requests, want one", n)
				}
			}
		})
	}
}

// A message event in the answer confirms the send, even with GraphQL errors next to it.
func TestHachiSendMutationEventWinsOverErrors(t *testing.T) {
	encoded := hachiEncodedSentEvent(t, "1234567890")
	cli, bodies := hachiSendClient(t, func(_ int, r *http.Request) (*http.Response, error) {
		return hachiReply(r, 200, `{"data":{"xchat_send_create_message_event":{"encoded_message_event":"`+encoded+`"}},"errors":[{"code":29,"message":"Timeout: Unspecified"}]}`)
	})
	pl := payload.NewSendMessageMutationPayload(payload.SendMessageMutationVariables{ConversationID: "1-2", MessageID: "req-1"})
	resp, err := cli.sendMessageMutation(context.Background(), pl, true)
	if err != nil {
		t.Fatalf("send failed: %v", err)
	}
	if resp.Data.XChatSendCreateMessageEvent.EncodedMessageEvent != encoded {
		t.Fatal("the message event was not returned")
	}
	if n := len(bodies()); n != 1 {
		t.Fatalf("%d requests, want one", n)
	}
}

// hachiEncodedSentEvent is the encoded message event X returns for a send it took.
func hachiEncodedSentEvent(t *testing.T, sequenceID string) string {
	t.Helper()
	raw, err := payload.Encode(&payload.MessageEvent{
		SequenceId: &sequenceID,
		Detail:     &payload.MessageEventDetail{MessageCreateEvent: &payload.MessageCreateEvent{}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(raw)
}

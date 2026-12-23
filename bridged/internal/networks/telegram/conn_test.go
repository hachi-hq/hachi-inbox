package telegram

import (
	"context"
	"errors"
	"io"
	"testing"
	"testing/synctest"
	"time"

	"go.mau.fi/mautrix-telegram/pkg/gotd/bin"
	"go.mau.fi/mautrix-telegram/pkg/gotd/tg"
	"go.mau.fi/mautrix-telegram/pkg/gotd/tgerr"
	"go.mau.fi/mautrix-telegram/pkg/gotd/tgmock"
	"maunium.net/go/mautrix/bridgev2/status"
)

func answering(answers ...any) (requests, *int) {
	n := new(int)
	return newRequests(tgmock.Invoker(func(bin.Encoder) (bin.Encoder, error) {
		a := answers[*n]
		*n++
		if err, ok := a.(error); ok {
			return nil, err
		}
		return a.(bin.Encoder), nil
	}), APIID, "hash", func(context.Context, int) error { return errors.New("no way there") }), n
}

func loginToken(s string) *tg.AuthLoginToken {
	return &tg.AuthLoginToken{Expires: int(time.Now().Add(time.Hour).Unix()), Token: []byte(s)}
}

func TestAFailureOfTelegramsIsAskedOnceMore(t *testing.T) {
	r, n := answering(tgerr.New(500, "AUTH_RESTART"), inApp("h"))
	if _, err := r.SendCode(t.Context(), "+15550177"); err != nil || *n != 2 {
		t.Fatal(err, *n)
	}
	r, n = answering(tgerr.New(500, "AUTH_RESTART"), tgerr.New(500, "AUTH_RESTART"))
	if _, err := r.SendCode(t.Context(), "+15550177"); !tgerr.Is(err, "AUTH_RESTART") || errors.Is(err, errLost) || *n != 2 {
		t.Fatal(err, *n)
	}
	r, n = answering(tgerr.New(400, "PHONE_NUMBER_INVALID"))
	if _, err := r.SendCode(t.Context(), "+15550177"); !tgerr.Is(err, "PHONE_NUMBER_INVALID") || *n != 1 {
		t.Fatal(err, *n)
	}
	r, n = answering(io.ErrUnexpectedEOF)
	if err := r.SignIn(t.Context(), "+15550177", "1", "h"); !errors.Is(err, errLost) || *n != 1 {
		t.Fatal(err, *n)
	}
}

func TestQRCodeOverTelegramsAnswers(t *testing.T) {
	var shown []string
	show := func(url string) { shown = append(shown, url) }
	scanned := 0
	yes := &tg.AuthLoginTokenSuccess{Authorization: &tg.AuthAuthorization{User: &tg.User{ID: 1}}}

	r, _ := answering(loginToken("a"), yes)
	r.yes <- struct{}{}
	if err := r.QR(t.Context(), show, func() { scanned++ }); err != nil || scanned != 1 || len(shown) != 1 {
		t.Fatal(err, scanned, shown)
	}
	// Accepted by an account of another data center, which cannot be reached.
	r, _ = answering(loginToken("a"), &tg.AuthLoginTokenMigrateTo{DCID: 4, Token: []byte("b")})
	r.yes <- struct{}{}
	if err := r.QR(t.Context(), show, func() {}); !errors.Is(err, errLost) {
		t.Fatal(err)
	}
	r, _ = answering(loginToken("a"), tgerr.New(401, "SESSION_PASSWORD_NEEDED"))
	r.yes <- struct{}{}
	if err := r.QR(t.Context(), show, func() {}); !tgerr.Is(err, "SESSION_PASSWORD_NEEDED") {
		t.Fatal(err)
	}
}

// A new account's first connection decides; one that is still connecting at the limit counts as added.
func TestSignedOut(t *testing.T) {
	connecting, bad := status.BridgeState{StateEvent: status.StateConnecting}, status.BridgeState{StateEvent: status.StateBadCredentials}
	connected, cut := status.BridgeState{StateEvent: status.StateConnected}, status.BridgeState{StateEvent: status.StateTransientDisconnect}
	gone := bad
	gone.Info = map[string]any{"go_error": "rpc error code 401: USER_DEACTIVATED_BAN"}
	synctest.Test(t, func(t *testing.T) {
		for name, c := range map[string]struct {
			states []status.BridgeState
			want   string
		}{
			"connected":                      {[]status.BridgeState{connecting, connected}, ""},
			"cut off":                        {[]status.BridgeState{connecting, cut, bad}, ""},
			"slow":                           {[]status.BridgeState{connecting}, ""},
			"signed out":                     {[]status.BridgeState{connecting, bad}, "AUTH_KEY_UNREGISTERED"},
			"deactivated":                    {[]status.BridgeState{connecting, gone}, "USER_DEACTIVATED"},
			"a reconnect, the old one's end": {[]status.BridgeState{bad, connecting, connected}, ""},
		} {
			states := make(chan status.BridgeState, 3)
			for _, s := range c.states {
				states <- s
			}
			if err := signedOut(t.Context(), states); typeOf(err) != c.want {
				t.Errorf("%s: %v", name, err)
			}
		}
	})
}

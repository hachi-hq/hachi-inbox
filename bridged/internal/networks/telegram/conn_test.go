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

// A new account's first connection decides: connected with its first answer from Telegram, or refused, in whichever order
// they are heard. One that is neither at the limit counts as added.
func TestSignedOut(t *testing.T) {
	is := func(e status.BridgeStateEvent) status.BridgeState { return status.BridgeState{StateEvent: e} }
	connecting, connected := is(status.StateConnecting), is(status.StateConnected)
	bad, cut, failed := is(status.StateBadCredentials), is(status.StateTransientDisconnect), is(status.StateUnknownError)
	gone := bad
	gone.Info = map[string]any{"go_error": "rpc error code 401: USER_DEACTIVATED_BAN"}
	const never = time.Hour
	for name, c := range map[string]struct {
		states []status.BridgeState // one a second, from the start
		taken  time.Duration        // when Telegram's first answer is there
		want   string
		at     time.Duration // when it is settled
	}{
		"connected, then answered":     {[]status.BridgeState{connecting, connected}, 1500 * time.Millisecond, "", 1500 * time.Millisecond},
		"answered, then connected":     {[]status.BridgeState{connecting, connected}, 0, "", time.Second},
		"connected, then signed out":   {[]status.BridgeState{connecting, connected, bad}, never, "AUTH_KEY_UNREGISTERED", 2 * time.Second},
		"signed out, then connected":   {[]status.BridgeState{connecting, bad, connected}, never, "AUTH_KEY_UNREGISTERED", time.Second},
		"answered, then signed out":    {[]status.BridgeState{connecting, bad}, 0, "AUTH_KEY_UNREGISTERED", time.Second},
		"connected, then deactivated":  {[]status.BridgeState{connecting, connected, gone}, never, "USER_DEACTIVATED", 2 * time.Second},
		"deactivated":                  {[]status.BridgeState{connecting, gone}, never, "USER_DEACTIVATED", time.Second},
		"cut, then back":               {[]status.BridgeState{connecting, cut, connected}, 1500 * time.Millisecond, "", 2 * time.Second},
		"connected, cut, answered":     {[]status.BridgeState{connecting, connected, cut}, 2500 * time.Millisecond, "", 2500 * time.Millisecond},
		"cut, then signed out":         {[]status.BridgeState{connecting, cut, bad}, never, "AUTH_KEY_UNREGISTERED", 2 * time.Second},
		"cut, and not back":            {[]status.BridgeState{connecting, cut}, never, "", stateLimit},
		"failed otherwise":             {[]status.BridgeState{connecting, failed}, never, "", time.Second},
		"slow":                         {[]status.BridgeState{connecting}, never, "", stateLimit},
		"connected, never answered":    {[]status.BridgeState{connecting, connected}, never, "", stateLimit},
		"a reconnect, the old's end":   {[]status.BridgeState{bad, connecting, connected}, 0, "", 2 * time.Second},
		"a reconnect, the old's state": {[]status.BridgeState{connected, failed, connecting, bad}, 0, "AUTH_KEY_UNREGISTERED", 3 * time.Second},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				start := time.Now()
				states := make(chan status.BridgeState, len(c.states))
				go func() {
					for i, s := range c.states {
						time.Sleep(time.Until(start.Add(time.Duration(i) * time.Second)))
						states <- s
					}
				}()
				err := signedOut(t.Context(), states, func(context.Context) bool { return time.Since(start) >= c.taken })
				if typeOf(err) != c.want {
					t.Errorf("%v", err)
				}
				if took := time.Since(start); took < c.at || took > c.at+takenEvery {
					t.Errorf("settled after %s, not %s", took, c.at)
				}
				time.Sleep(time.Minute) // the rest of the states, for synctest
			})
		})
	}
}

// A sign-in that is given up does not wait for the first connection.
func TestSignedOutGivenUp(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		ctx, stop := context.WithTimeout(t.Context(), time.Second)
		defer stop()
		states := make(chan status.BridgeState, 2)
		states <- status.BridgeState{StateEvent: status.StateConnecting}
		states <- status.BridgeState{StateEvent: status.StateConnected}
		if err := signedOut(ctx, states, func(context.Context) bool { return false }); err != nil || time.Since(start) != time.Second {
			t.Fatal(err, time.Since(start))
		}
	})
}

// A database read that hangs, even one that does not mind its context, holds up neither a refusal, nor the limit, nor
// giving up.
func TestSignedOutWhileTheReadHangs(t *testing.T) {
	for name, c := range map[string]struct {
		refused, givenUp time.Duration
		want             string
		at               time.Duration
	}{
		"refused":   {2 * time.Second, time.Hour, "AUTH_KEY_UNREGISTERED", 2 * time.Second},
		"the limit": {time.Hour, time.Hour, "", stateLimit},
		"given up":  {time.Hour, 3 * time.Second, "", 3 * time.Second},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				start := time.Now()
				ctx, stop := context.WithTimeout(t.Context(), c.givenUp)
				defer stop()
				states := make(chan status.BridgeState, 3)
				states <- status.BridgeState{StateEvent: status.StateConnecting}
				states <- status.BridgeState{StateEvent: status.StateConnected}
				time.AfterFunc(c.refused, func() { states <- status.BridgeState{StateEvent: status.StateBadCredentials} })
				hang, reads := make(chan struct{}), 0
				err := signedOut(ctx, states, func(ctx context.Context) bool {
					if end, ok := ctx.Deadline(); !ok || end.After(start.Add(stateLimit)) {
						t.Error("the read has more than the time left")
					}
					reads++
					<-hang
					return false
				})
				if typeOf(err) != c.want || time.Since(start) != c.at {
					t.Errorf("%v after %s", err, time.Since(start))
				}
				close(hang)
				synctest.Wait()
				if reads != 1 {
					t.Errorf("%d reads at once", reads)
				}
			})
		})
	}
}

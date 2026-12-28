package whatsapp

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"go.mau.fi/mautrix-whatsapp/pkg/connector"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types/events"
	"maunium.net/go/mautrix"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
)

// script is one connector process of a scripted sign-in: what its Start, its code request and its Wait come back with.
type script struct {
	phone    bool  // the phone flow: Start gives the form
	start    error // Start fails
	submit   error // the code request fails
	hold     time.Duration
	wait     error               // what Wait ends with (nil: done)
	webauthn bool                // Wait gives the passkey step
	during   func(n *login)      // while Wait holds
	done     *bridgev2.LoginStep // what Wait gives when wait is nil
}

type fake struct {
	script
	w         *world
	n         int
	connected bool
	cancelled bool
}

type world struct {
	mu      sync.Mutex
	scripts []script
	made    []*fake
	l       *login
}

func (w *world) create(context.Context) (bridgev2.LoginProcess, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.made) == len(w.scripts) {
		return nil, errors.New("no more tries were expected")
	}
	f := &fake{script: w.scripts[len(w.made)], w: w, n: len(w.made) + 1}
	w.made = append(w.made, f)
	return f, nil
}

func sign(t *testing.T, scripts ...script) *world {
	t.Helper()
	w := &world{scripts: scripts}
	first, err := w.create(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	w.l = wrapLogin(first, w.create).(*login)
	return w
}

func shown(id string, typ bridgev2.LoginDisplayType, data string) *bridgev2.LoginStep {
	return &bridgev2.LoginStep{Type: bridgev2.LoginStepTypeDisplayAndWait, StepID: id, DisplayAndWaitParams: &bridgev2.LoginDisplayAndWaitParams{Type: typ, Data: data}}
}

func (f *fake) name() string { return string(rune('0' + f.n)) }

// failed is how the connector gives a request to WhatsApp that failed: under a Matrix error of its own words.
func failed(err error) error {
	if codeOf(err) != "" {
		return err
	}
	return fmt.Errorf("%w: %w", bridgev2.RespError(mautrix.MUnknown.WithMessage("Request to WhatsApp failed")), err)
}

func (f *fake) Start(ctx context.Context) (*bridgev2.LoginStep, error) {
	if f.start != nil {
		return nil, failed(f.start)
	}
	if f.phone {
		return &bridgev2.LoginStep{Type: bridgev2.LoginStepTypeUserInput, StepID: connector.LoginStepIDPhoneNumber}, nil
	}
	f.connected = true
	return shown(connector.LoginStepIDQR, bridgev2.LoginDisplayTypeQR, "qr-"+f.name()), nil
}

// As the connector's: it connects at each submit, and a second one on the same process is refused.
func (f *fake) SubmitUserInput(ctx context.Context, in map[string]string) (*bridgev2.LoginStep, error) {
	if f.connected {
		return nil, failed(whatsmeow.ErrAlreadyConnected)
	}
	f.connected = true
	if f.submit != nil {
		return nil, failed(f.submit)
	}
	return shown(connector.LoginStepIDCode, bridgev2.LoginDisplayTypeCode, "code-"+f.name()+"-"+in["phone_number"]), nil
}

func (f *fake) Wait(ctx context.Context) (*bridgev2.LoginStep, error) {
	if f.during != nil {
		f.during(f.w.l)
	}
	select {
	case <-time.After(f.hold):
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	if f.webauthn {
		return &bridgev2.LoginStep{Type: bridgev2.LoginStepTypeWebAuthn, StepID: connector.LoginStepIDPasskey}, nil
	}
	if f.wait != nil {
		return nil, f.wait
	}
	return &bridgev2.LoginStep{Type: bridgev2.LoginStepTypeComplete, StepID: connector.LoginStepIDComplete}, nil
}

func (f *fake) Cancel() { f.cancelled = true }

func data(s *bridgev2.LoginStep) string {
	if s == nil || s.DisplayAndWaitParams == nil {
		return ""
	}
	return s.DisplayAndWaitParams.Data
}

var ranOut = script{hold: 160 * time.Second, wait: connector.ErrLoginTimeout}

func TestCodesThatRanOutAreReplaced(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := sign(t, ranOut, ranOut, script{hold: time.Second})
		step, err := w.l.Start(t.Context())
		if err != nil || data(step) != "qr-1" {
			t.Fatal(step, err)
		}
		for _, want := range []string{"qr-2", "qr-3"} {
			if step, err = w.l.Wait(t.Context()); err != nil || data(step) != want || step.StepID != connector.LoginStepIDQR {
				t.Fatal(step, err)
			}
		}
		if step, err = w.l.Wait(t.Context()); err != nil || step.Type != bridgev2.LoginStepTypeComplete {
			t.Fatal(step, err)
		}
		if !w.made[0].cancelled || !w.made[1].cancelled || w.made[2].cancelled {
			t.Fatal("a used connection was left open, or the live one was closed")
		}
	})
}

func TestAPairingCodeThatRanOutIsReplacedForTheSameNumber(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		first := ranOut
		first.phone = true
		w := sign(t, first, script{phone: true, hold: time.Second})
		if _, err := w.l.Start(t.Context()); err != nil {
			t.Fatal(err)
		}
		step, err := w.l.SubmitUserInput(t.Context(), map[string]string{"phone_number": "+15550100200"})
		if err != nil || data(step) != "code-1-+15550100200" {
			t.Fatal(step, err)
		}
		if step, err = w.l.Wait(t.Context()); err != nil || data(step) != "code-2-+15550100200" {
			t.Fatal(step, err)
		}
	})
}

func TestACutConnectionIsNotReplacedForEver(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cut := script{hold: time.Second, wait: connector.ErrLoginTimeout}
		w := sign(t, cut, cut)
		if _, err := w.l.Start(t.Context()); err != nil {
			t.Fatal(err)
		}
		if step, err := w.l.Wait(t.Context()); err != nil || data(step) != "qr-2" {
			t.Fatal(step, err)
		}
		if _, err := w.l.Wait(t.Context()); codeOf(err) != codeUnreachable {
			t.Fatal(err)
		}
	})
}

func TestAWrongNumberIsAskedForAgain(t *testing.T) {
	for _, c := range []struct {
		name, number, code string
		refused            error
		tries              int
	}{
		{"too short", "+123", "FI.MAU.WHATSAPP.PHONE_NUMBER_TOO_SHORT", nil, 1},
		{"no country code", "0791234567", "FI.MAU.WHATSAPP.PHONE_NUMBER_NOT_INTERNATIONAL", nil, 1},
		{"refused by WhatsApp", "+15550100000", codeNumberRefused, whatsmeow.ErrIQBadRequest, 2},
		{"too many tries", "+15550100000", "FI.MAU.WHATSAPP.RATE_LIMITED", connector.ErrRateLimitedByWhatsApp, 2},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := sign(t, script{phone: true, submit: c.refused}, script{phone: true})
			if _, err := w.l.Start(t.Context()); err != nil {
				t.Fatal(err)
			}
			_, err := w.l.SubmitUserInput(t.Context(), map[string]string{"phone_number": c.number})
			var re bridgev2.RespError
			if !errors.As(err, &re) || re.ErrCode != c.code || re.StatusCode/100 != 4 {
				t.Fatalf("%v (login.go keeps the form open for a 4xx only)", err)
			}
			step, err := w.l.SubmitUserInput(t.Context(), map[string]string{"phone_number": "+15550100200"})
			if err != nil || !strings.HasSuffix(data(step), "+15550100200") || len(w.made) != c.tries {
				t.Fatal(step, err, len(w.made))
			}
		})
	}
}

func TestNotReachingWhatsAppIsTriedOnceMore(t *testing.T) {
	down := errors.New("dial tcp: connection refused")
	w := sign(t, script{start: down}, script{})
	if step, err := w.l.Start(t.Context()); err != nil || data(step) != "qr-2" {
		t.Fatal(step, err)
	}
	w = sign(t, script{start: down}, script{start: down})
	if _, err := w.l.Start(t.Context()); codeOf(err) != codeUnreachable {
		t.Fatal(err)
	}
	w = sign(t, script{phone: true, submit: down}, script{phone: true})
	if _, err := w.l.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	if step, err := w.l.SubmitUserInput(t.Context(), map[string]string{"phone_number": "+15550100200"}); err != nil || data(step) != "code-2-+15550100200" {
		t.Fatal(step, err)
	}
	w = sign(t, script{start: connector.ErrLoginClientOutdated})
	if _, err := w.l.Start(t.Context()); codeOf(err) != connector.ErrLoginClientOutdated.ErrCode {
		t.Fatal(err)
	}
}

func TestWhatEndedItIsSaid(t *testing.T) {
	hear := func(evt any) func(*login) { return func(l *login) { l.notes.hear(evt) } }
	raw := bridgev2.RespError{ErrCode: "FI.MAU.WHATSAPP.PAIR_ERROR", Err: "failed to verify ADV: invalid signature", StatusCode: 500}
	for _, c := range []struct {
		name string
		s    script
		code string
	}{
		{"banned", script{wait: connector.ErrUnexpectedDisconnect, during: hear(&events.TemporaryBan{Expire: time.Hour})}, codeTempBanned},
		{"logged out", script{wait: connector.ErrUnexpectedDisconnect, during: hear(&events.LoggedOut{})}, codeCutOff},
		{"nothing heard", script{wait: connector.ErrUnexpectedDisconnect}, codeCutOff},
		{"pair error", script{wait: raw}, "FI.MAU.WHATSAPP.PAIR_ERROR"},
		{"outdated", script{wait: connector.ErrLoginClientOutdated}, "FI.MAU.WHATSAPP.CLIENT_OUTDATED"},
		{"no multidevice", script{wait: connector.ErrLoginMultideviceNotEnabled}, "FI.MAU.WHATSAPP.MULTIDEVICE_NOT_ENABLED"},
		{"passkey", script{webauthn: true}, codePasskey},
		{"never seen", script{wait: errors.New("timed out waiting for 515")}, codeCutOff},
	} {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := sign(t, c.s)
				if _, err := w.l.Start(t.Context()); err != nil {
					t.Fatal(err)
				}
				_, err := w.l.Wait(t.Context())
				var re bridgev2.RespError
				if !errors.As(err, &re) || re.ErrCode != c.code || strings.Contains(re.Err, "ADV") {
					t.Fatalf("%v", err)
				}
			})
		})
	}
}

func TestThePhoneSayingYesIsShown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := sign(t, script{hold: 3 * time.Second, during: func(l *login) { l.notes.hear(&events.PairSuccess{}) }})
		if _, err := w.l.Start(t.Context()); err != nil {
			t.Fatal(err)
		}
		step, err := w.l.Wait(t.Context())
		if err != nil || step.StepID != stepFinishing || step.DisplayAndWaitParams.Type != bridgev2.LoginDisplayTypeNothing {
			t.Fatal(step, err)
		}
		if step, err = w.l.Wait(t.Context()); err != nil || step.Type != bridgev2.LoginStepTypeComplete {
			t.Fatal(step, err)
		}
	})
}

func TestAReconnectAsksForItsOwnNumbersCode(t *testing.T) {
	old := &bridgev2.UserLogin{UserLogin: &database.UserLogin{ID: "15550100200"}}
	w := sign(t, script{phone: true})
	if step, err := w.l.StartWithOverride(t.Context(), old); err != nil || data(step) != "code-1-+15550100200" {
		t.Fatal(step, err)
	}
	// The number is not WhatsApp's any more: the form, for the new one.
	w = sign(t, script{phone: true, submit: whatsmeow.ErrIQNotFound}, script{phone: true})
	if step, err := w.l.StartWithOverride(t.Context(), old); err != nil || step.StepID != connector.LoginStepIDPhoneNumber {
		t.Fatal(step, err)
	}
	if step, err := w.l.SubmitUserInput(t.Context(), map[string]string{"phone_number": "+15550100300"}); err != nil || data(step) != "code-2-+15550100300" {
		t.Fatal(step, err)
	}
	w = sign(t, script{})
	if step, err := w.l.StartWithOverride(t.Context(), old); err != nil || data(step) != "qr-1" {
		t.Fatal(step, err)
	}
}

func TestCancelStopsTheConnectionInUse(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := sign(t, ranOut, script{hold: time.Hour})
		ctx, stop := context.WithCancel(t.Context())
		if _, err := w.l.Start(ctx); err != nil {
			t.Fatal(err)
		}
		if _, err := w.l.Wait(ctx); err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() { _, err := w.l.Wait(ctx); done <- err }()
		synctest.Wait()
		w.l.Cancel()
		stop()
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		if !w.made[1].cancelled {
			t.Fatal("the second connection was left open")
		}
		if _, err := w.l.next(t.Context()); err == nil || slices.Contains([]string{codeUnreachable}, codeOf(err)) {
			t.Fatal("a cancelled sign-in started again:", err)
		}
	})
}

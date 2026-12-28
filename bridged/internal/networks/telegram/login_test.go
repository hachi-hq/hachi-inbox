package telegram

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/hachi-hq/hachi-inbox/bridged/third_party/mautrix-telegram/pkg/connector"
	"go.mau.fi/mautrix-telegram/pkg/gotd/telegram/auth"
	"go.mau.fi/mautrix-telegram/pkg/gotd/tg"
	"go.mau.fi/mautrix-telegram/pkg/gotd/tgerr"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/status"
)

// world is a scripted Telegram: what it answers to each request, in order, and what it was asked.
type world struct {
	answers []any // error, a sent code, or nil for yes
	asked   []string
	dials   int
	noDial  error
	dead    bool
	qr      []func(show func(string), scanned func()) error
	adds    []error // what adding the account comes back with; past the end: added
	added   []string
	l       *login
}

func (w *world) next(asked string) (tg.AuthSentCodeClass, error) {
	w.asked = append(w.asked, asked)
	if len(w.answers) == 0 {
		return nil, fmt.Errorf("nothing scripted for %s", asked)
	}
	a := w.answers[0]
	w.answers = w.answers[1:]
	switch a := a.(type) {
	case error:
		return nil, a
	case tg.AuthSentCodeClass:
		return a, nil
	}
	return nil, nil
}

func (w *world) SendCode(_ context.Context, phone string) (tg.AuthSentCodeClass, error) {
	return w.next("send " + phone)
}
func (w *world) ResendCode(_ context.Context, phone, hash string) (tg.AuthSentCodeClass, error) {
	return w.next("resend " + phone + " " + hash)
}
func (w *world) SignIn(_ context.Context, phone, code, hash string) error {
	_, err := w.next("code " + phone + " " + code + " " + hash)
	return err
}
func (w *world) Password(_ context.Context, password string) error {
	_, err := w.next("password " + password)
	return err
}
func (w *world) QR(ctx context.Context, show func(string), scanned func()) error {
	if len(w.qr) == 0 {
		<-ctx.Done()
		return ctx.Err()
	}
	f := w.qr[0]
	w.qr = w.qr[1:]
	return f(show, scanned)
}
func (w *world) Dead() bool                        { return w.dead }
func (w *world) Close() connector.UserLoginSession { return connector.UserLoginSession{Datacenter: 2} }

func sign(t *testing.T, flow string, answers ...any) *world {
	t.Helper()
	w := &world{answers: answers}
	w.l = newLogin(context.Background(), flow)
	w.l.dial = func(context.Context, context.Context, connector.UserLoginSession) (conn, error) {
		w.dials++
		w.dead = false
		return w, w.noDial
	}
	w.l.add = func(_ context.Context, _ connector.UserLoginSession, phone string) (*bridgev2.LoginStep, error) {
		w.added = append(w.added, phone)
		if n := len(w.added); n <= len(w.adds) && w.adds[n-1] != nil {
			return nil, w.adds[n-1]
		}
		return &bridgev2.LoginStep{Type: bridgev2.LoginStepTypeComplete, StepID: connector.LoginStepIDComplete}, nil
	}
	t.Cleanup(w.l.Cancel)
	return w
}

func refused(code int, name string) error { return fmt.Errorf("send code: %w", tgerr.New(code, name)) }

var lost = fmt.Errorf("%w: connection reset", errLost)

func by(way tg.AuthSentCodeTypeClass, hash string, more bool) *tg.AuthSentCode {
	s := &tg.AuthSentCode{Type: way, PhoneCodeHash: hash}
	if more {
		s.NextType = &tg.AuthCodeTypeSMS{}
	}
	return s
}

func inApp(hash string) *tg.AuthSentCode {
	return by(&tg.AuthSentCodeTypeApp{Length: 5}, hash, true)
}

func codeOf(err error) string {
	var re bridgev2.RespError
	if errors.As(err, &re) {
		return re.ErrCode
	}
	return ""
}

func (w *world) number(t *testing.T, phone string) (*bridgev2.LoginStep, error) {
	t.Helper()
	return w.l.SubmitUserInput(t.Context(), map[string]string{connector.LoginStepIDPhoneNumber: phone})
}
func (w *world) code(t *testing.T, code string) (*bridgev2.LoginStep, error) {
	t.Helper()
	return w.l.SubmitUserInput(t.Context(), map[string]string{connector.LoginStepIDCode: code})
}
func (w *world) password(t *testing.T, password string) (*bridgev2.LoginStep, error) {
	t.Helper()
	return w.l.SubmitUserInput(t.Context(), map[string]string{connector.LoginStepIDPassword: password})
}

// at checks a step and gives it back.
func at(t *testing.T, step *bridgev2.LoginStep, err error, id string) *bridgev2.LoginStep {
	t.Helper()
	if err != nil || step == nil || step.StepID != id {
		t.Fatalf("want step %s, got %+v, %v", id, step, err)
	}
	return step
}

// kept checks an error that keeps the step for another try; over one that ends the sign-in.
func kept(t *testing.T, err error, code string) {
	t.Helper()
	if codeOf(err) != code || statusOf(err) < 400 || statusOf(err) >= 500 {
		t.Fatalf("want %s with the step kept, got %q %d (%v)", code, codeOf(err), statusOf(err), err)
	}
}
func over(t *testing.T, err error, code string) {
	t.Helper()
	if codeOf(err) != code || statusOf(err) >= 400 && statusOf(err) < 500 {
		t.Fatalf("want %s ending it, got %q %d (%v)", code, codeOf(err), statusOf(err), err)
	}
}

func (w *world) wasAsked(t *testing.T, want ...string) {
	t.Helper()
	if !slices.Equal(w.asked, want) {
		t.Fatalf("asked %q, want %q", w.asked, want)
	}
}

// The bug this began with: after a refused number, the next one was never sent.
func TestARefusedNumberIsAskedAgainAndTheNextOneIsSent(t *testing.T) {
	w := sign(t, "phone", refused(406, "PHONE_NUMBER_INVALID"), inApp("h1"), nil)
	step, err := w.l.Start(t.Context())
	at(t, step, err, connector.LoginStepIDPhoneNumber)
	_, err = w.number(t, "+15550100")
	kept(t, err, codeNumberInvalid)
	step, err = w.number(t, "+15550177")
	at(t, step, err, stepCodeApp)
	step, err = w.code(t, " 40718 ")
	at(t, step, err, stepFinishing)
	step, err = w.l.Wait(t.Context())
	at(t, step, err, connector.LoginStepIDComplete)
	w.wasAsked(t, "send +15550100", "send +15550177", "code +15550177 40718 h1")
	if w.dials != 1 || !slices.Equal(w.added, []string{"+15550177"}) {
		t.Fatal(w.dials, w.added)
	}
}

func TestEachWayOfACodeIsAStepOfItsOwn(t *testing.T) {
	for _, c := range []struct {
		way    tg.AuthSentCodeTypeClass
		id     string
		length int
		where  string
	}{
		{&tg.AuthSentCodeTypeApp{Length: 5}, stepCodeApp, 5, ""},
		{&tg.AuthSentCodeTypeApp{}, stepCodeApp, 0, ""},
		{&tg.AuthSentCodeTypeSMS{Length: 6}, stepCodeSMS, 6, ""},
		{&tg.AuthSentCodeTypeFirebaseSMS{Length: 6}, stepCodeSMS, 6, ""},
		{&tg.AuthSentCodeTypeCall{Length: 5}, stepCodeCall, 5, ""},
		{&tg.AuthSentCodeTypeEmailCode{Length: 6, EmailPattern: "l***@example.com"}, stepCodeEmail, 6, "l***@example.com"},
		{&tg.AuthSentCodeTypeFragmentSMS{Length: 5, URL: "https://fragment.com/number/1"}, stepCodeFragment, 5, "https://fragment.com/number/1"},
		{&tg.AuthSentCodeTypeFragmentSMS{Length: 5, URL: "https://fragment.com.example/"}, stepCodeFragment, 5, ""},
		{&tg.AuthSentCodeTypeSMSWord{Beginning: "m"}, stepCodeWord, 0, ""},
		{&tg.AuthSentCodeTypeSMSPhrase{}, stepCodeWord, 0, ""},
	} {
		w := sign(t, "phone", by(c.way, "h", false))
		step, err := w.number(t, "+15550177")
		f := at(t, step, err, c.id).UserInputParams.Fields[0]
		if f.ID != connector.LoginStepIDCode || f.Type != bridgev2.LoginInputFieldType2FACode || f.MinLength != c.length || f.MaxLength != c.length || step.Instructions != c.where || !strings.Contains(f.Description, " ") {
			t.Errorf("%T: %+v, instructions %q", c.way, f, step.Instructions)
		}
	}
	for want, sent := range map[string]tg.AuthSentCodeClass{
		connector.ErrLoginEmailRequired.ErrCode: by(&tg.AuthSentCodeTypeSetUpEmailRequired{}, "", false),
		codeCodeUnsupported:                     by(&tg.AuthSentCodeTypeMissedCall{Length: 4}, "", false),
		connector.ErrSignUpNotSupported.ErrCode: &tg.AuthSentCodeSuccess{Authorization: &tg.AuthAuthorizationSignUpRequired{}},
	} {
		w := sign(t, "phone", sent, inApp("h"))
		_, err := w.number(t, "+15550177")
		kept(t, err, want)
		step, err := w.number(t, "+15550178") // the number is still asked for
		at(t, step, err, stepCodeApp)
	}
	w := sign(t, "phone", &tg.AuthSentCodePaymentRequired{})
	_, err := w.number(t, "+15550177")
	kept(t, err, codeCodeUnsupported)
	w = sign(t, "phone", &tg.AuthSentCodeSuccess{Authorization: &tg.AuthAuthorization{}}) // no code needed
	step, err := w.number(t, "+15550177")
	at(t, step, err, stepFinishing)
}

// What Telegram says to a number, a code and a password: each its own code, and the step stays.
func TestRefusalsKeepTheirOwnCodeAndTheStep(t *testing.T) {
	for name, want := range map[string]string{
		"PHONE_NUMBER_INVALID": codeNumberInvalid, "PHONE_NUMBER_BANNED": codeNumberBanned,
		"PHONE_NUMBER_APP_SIGNUP_FORBIDDEN": connector.ErrSignUpNotSupported.ErrCode, "SMS_CODE_CREATE_FAILED": codeCodeNotSent,
		"PHONE_NUMBER_FLOOD": codeCodeFlood, "PHONE_PASSWORD_FLOOD": codeCodeFlood, "FLOOD_WAIT_43200": codeCodeFlood,
		"PHONE_PASSWORD_PROTECTED": "FI.MAU.TELEGRAM.PHONE_PASSWORD_PROTECTED",
	} {
		status := 400
		if strings.HasPrefix(name, "FLOOD") {
			status = 420
		}
		w := sign(t, "phone", refused(status, name), inApp("h"))
		_, err := w.number(t, "+15550177")
		kept(t, err, want)
		if strings.Contains(err.(interface{ Unwrap() []error }).Unwrap()[0].Error(), "43200") {
			t.Errorf("%s: a time is said", name)
		}
		step, err := w.number(t, "+15550177")
		at(t, step, err, stepCodeApp)
	}
	for want, err := range map[string]error{
		codeCodeInvalid: auth.ErrPhoneCodeInvalid, codeCodeExpired: refused(400, "PHONE_CODE_EXPIRED"),
		connector.ErrSignUpNotSupported.ErrCode: &auth.SignUpRequired{}, codeCodeFlood: refused(420, "FLOOD_WAIT_9"), codeUnreachable: lost,
	} {
		w := sign(t, "phone", inApp("h"), err, nil)
		_, _ = w.number(t, "+15550177")
		_, err = w.code(t, "11111")
		kept(t, err, want)
		step, err := w.code(t, "22222")
		at(t, step, err, stepFinishing)
	}
	w := sign(t, "phone", inApp("h"), refused(400, "PHONE_NUMBER_UNOCCUPIED"))
	_, _ = w.number(t, "+15550177")
	_, err := w.code(t, "11111")
	kept(t, err, connector.ErrSignUpNotSupported.ErrCode)

	for want, err := range map[string]error{
		connector.ErrInvalidPassword.ErrCode: auth.ErrPasswordInvalid, codeNotChecked: refused(400, "SRP_PASSWORD_CHANGED"),
		codeRateLimited: refused(420, "FLOOD_WAIT_300"), codeUnreachable: lost,
	} {
		w := sign(t, "phone", inApp("h"), auth.ErrPasswordAuthNeeded, err, nil)
		_, _ = w.number(t, "+15550177")
		step, cerr := w.code(t, "40718")
		at(t, step, cerr, connector.LoginStepIDPassword)
		_, err = w.password(t, "one")
		kept(t, err, want)
		step, err = w.password(t, "two")
		at(t, step, err, stepFinishing)
	}
	for name, want := range map[string]string{"API_ID_INVALID": codeOurs, "API_ID_PUBLISHED_FLOOD": codeOurs, "UPDATE_APP_TO_LOGIN": codeOurs, "AUTH_RESTART": codeStopped} {
		status := 400
		if want == codeStopped {
			status = 500
		}
		w := sign(t, "phone", refused(status, name))
		_, err := w.number(t, "+15550177")
		over(t, err, want)
	}
}

func TestSendAgainAndChangeNumber(t *testing.T) {
	w := sign(t, "phone", inApp("h1"), by(&tg.AuthSentCodeTypeSMS{Length: 5}, "h2", true),
		refused(406, "SEND_CODE_UNAVAILABLE"), by(&tg.AuthSentCodeTypeSMS{Length: 5}, "h3", false), // no way left: asked for anew
		inApp("h4"),                                                      // Telegram named no next way: asked for anew at once
		refused(400, "PHONE_CODE_EXPIRED"), refused(420, "FLOOD_WAIT_9"), // too old, and too many
		inApp("h5"), nil)
	if len(w.l.Actions()) != 0 {
		t.Fatal(w.l.Actions())
	}
	_, _ = w.number(t, "+15550100")
	if !slices.Equal(w.l.Actions(), []string{actionResend, actionChangeNumber}) {
		t.Fatal(w.l.Actions())
	}
	for _, id := range []string{stepCodeSMS, stepCodeSMS, stepCodeApp} {
		step, err := w.l.Act(t.Context(), actionResend)
		at(t, step, err, id)
	}
	_, err := w.l.Act(t.Context(), actionResend)
	kept(t, err, codeCodeFlood)
	_, err = w.l.Act(t.Context(), "delete")
	kept(t, err, "VALIDATION_ERROR")
	step, err := w.l.Act(t.Context(), actionChangeNumber)
	at(t, step, err, connector.LoginStepIDPhoneNumber)
	_, err = w.l.Act(t.Context(), actionResend) // nothing was sent to this number yet
	kept(t, err, "VALIDATION_ERROR")
	_, _ = w.number(t, "+15550177")
	step, err = w.code(t, "40718")
	at(t, step, err, stepFinishing)
	w.wasAsked(t, "send +15550100", "resend +15550100 h1", "resend +15550100 h2", "send +15550100", "send +15550100",
		"resend +15550100 h4", "send +15550100", "send +15550177", "code +15550177 40718 h5")
}

func TestThePasswordStepOfThePhoneFlowCanGoBackToTheNumber(t *testing.T) {
	w := sign(t, "phone", inApp("h"), auth.ErrPasswordAuthNeeded)
	_, _ = w.number(t, "+15550100")
	_, _ = w.code(t, "40718")
	if !slices.Equal(w.l.Actions(), []string{actionChangeNumber}) {
		t.Fatal(w.l.Actions())
	}
	step, err := w.l.Act(t.Context(), actionChangeNumber)
	at(t, step, err, connector.LoginStepIDPhoneNumber)
}

func TestAConnectionThatEndedIsMadeAgain(t *testing.T) {
	w := sign(t, "phone", inApp("h"), nil)
	_, _ = w.number(t, "+15550100")
	w.dead = true
	step, err := w.code(t, "40718")
	at(t, step, err, stepFinishing)
	if w.dials != 2 {
		t.Fatal(w.dials)
	}
	w = sign(t, "phone")
	w.noDial = lost
	_, err = w.number(t, "+15550100")
	kept(t, err, codeUnreachable)
}

func TestReconnectSendsTheSavedNumber(t *testing.T) {
	old := &bridgev2.UserLogin{UserLogin: &database.UserLogin{
		RemoteProfile: status.RemoteProfile{Phone: "+15550199"}, Metadata: &connector.UserLoginMetadata{LoginPhone: "+15550100"},
	}}
	w := sign(t, "phone", inApp("h"))
	step, err := w.l.StartWithOverride(t.Context(), old)
	at(t, step, err, stepCodeApp)
	w.wasAsked(t, "send +15550100")

	// Not taken: the form, and why.
	w = sign(t, "phone", refused(400, "PHONE_NUMBER_BANNED"), inApp("h"))
	step, err = w.l.StartWithOverride(t.Context(), old)
	kept(t, err, codeNumberBanned)
	at(t, step, nil, connector.LoginStepIDPhoneNumber)
	step, err = w.number(t, "+15550177")
	at(t, step, err, stepCodeApp)

	w = sign(t, "phone", refused(400, "API_ID_INVALID"))
	step, err = w.l.StartWithOverride(t.Context(), old)
	over(t, err, codeOurs)
	if step != nil {
		t.Fatal(step)
	}
	w = sign(t, "phone")
	old.Metadata, old.RemoteProfile = &connector.UserLoginMetadata{}, status.RemoteProfile{} // signed in by QR code, no number shown
	step, err = w.l.StartWithOverride(t.Context(), old)
	at(t, step, err, connector.LoginStepIDPhoneNumber)
}

func TestQRCode(t *testing.T) {
	type qr = func(show func(string), scanned func()) error
	scan := func(after time.Duration, err error) qr {
		return func(show func(string), scanned func()) error {
			show("qr-1")
			time.Sleep(10 * time.Second)
			show("qr-2")
			time.Sleep(10 * time.Second)
			scanned()
			time.Sleep(after)
			return err
		}
	}
	for name, c := range map[string]struct {
		qr   qr
		want []string
		ends string
	}{
		"scanned":                  {scan(0, nil), []string{stepFinishing, connector.LoginStepIDComplete}, ""},
		"scanned, slow":            {scan(5*time.Second, nil), []string{stepFinishing, connector.LoginStepIDComplete}, ""},
		"with a password":          {scan(time.Second, refused(401, "SESSION_PASSWORD_NEEDED")), []string{connector.LoginStepIDPassword}, ""},
		"with a password, slow":    {scan(5*time.Second, refused(401, "SESSION_PASSWORD_NEEDED")), []string{stepFinishing, connector.LoginStepIDPassword}, ""},
		"a code that ran out":      {scan(0, refused(400, "AUTH_TOKEN_EXPIRED")), nil, codeQRFailed},
		"too many":                 {scan(0, refused(420, "FLOOD_WAIT_300")), nil, codeRateLimited},
		"lost after the phone yes": {scan(0, lost), nil, codeUnreachable},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := sign(t, "qr", nil)
				w.qr = []qr{c.qr}
				step, err := w.l.Start(t.Context())
				if at(t, step, err, connector.LoginStepIDShowQR).DisplayAndWaitParams.Data != "qr-1" {
					t.Fatal(step)
				}
				step, err = w.l.Wait(t.Context())
				if at(t, step, err, connector.LoginStepIDShowQR).DisplayAndWaitParams.Data != "qr-2" {
					t.Fatal(step)
				}
				for _, id := range c.want {
					step, err = w.l.Wait(t.Context())
					at(t, step, err, id)
				}
				if c.ends != "" {
					_, err = w.l.Wait(t.Context())
					over(t, err, c.ends)
				}
				if step.StepID == connector.LoginStepIDPassword {
					if len(w.l.Actions()) != 0 {
						t.Fatal("a QR sign-in has no number to change")
					}
					step, err = w.password(t, "x")
					at(t, step, err, stepFinishing)
					step, err = w.l.Wait(t.Context())
					at(t, step, err, connector.LoginStepIDComplete)
				}
				w.l.Cancel()
			})
		})
	}
}

// A connection that is lost while a code is on show begins a new code; one that is lost again at once is said.
func TestQRCodeAfterALostConnection(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		one := func(code string, held time.Duration) func(func(string), func()) error {
			return func(show func(string), _ func()) error { show(code); time.Sleep(held); return lost }
		}
		w := sign(t, "qr")
		w.qr = []func(func(string), func()) error{one("a", time.Minute), one("b", time.Minute), one("c", time.Second), one("d", time.Second)}
		step, err := w.l.Start(t.Context())
		at(t, step, err, connector.LoginStepIDShowQR)
		for _, want := range []string{"b", "c"} {
			step, err = w.l.Wait(t.Context())
			if at(t, step, err, connector.LoginStepIDShowQR).DisplayAndWaitParams.Data != want {
				t.Fatal(step.DisplayAndWaitParams.Data, want)
			}
		}
		_, err = w.l.Wait(t.Context())
		over(t, err, codeUnreachable)
		w.l.Cancel()
	})
}

func TestStartThatCannotReachTelegram(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := sign(t, "qr") // connected, but no code comes
		_, err := w.l.Start(t.Context())
		over(t, err, codeUnreachable)
		w.l.Cancel()
		w = sign(t, "qr")
		w.noDial = lost
		_, err = w.l.Start(t.Context())
		over(t, err, codeUnreachable)
		w.l.Cancel()
	})
}

func TestAddingTheAccount(t *testing.T) {
	said := func(code string) error { return bridgev2.RespError{ErrCode: code, Err: "raw", StatusCode: 400} }
	for name, c := range map[string]struct {
		adds []error
		want string
		n    int
	}{
		"lost once":       {[]error{errors.New("failed to connect to Telegram: eof")}, "", 2},
		"lost":            {[]error{errors.New("failed to connect to Telegram: eof"), errors.New("failed to connect to Telegram: eof")}, codeUnreachable, 2},
		"signed out":      {[]error{said("FI.MAU.TELEGRAM.AUTH_KEY_UNREGISTERED")}, codeSignedOut, 1},
		"deactivated":     {[]error{said("FI.MAU.TELEGRAM.USER_DEACTIVATED_BAN")}, codeDeactivated, 1},
		"flood":           {[]error{said("M_LIMIT_EXCEEDED")}, codeRateLimited, 1},
		"our own failure": {[]error{errors.New("failed to save new login: disk full")}, codeStopped, 1},
	} {
		t.Run(name, func(t *testing.T) {
			w := sign(t, "phone", inApp("h"), nil)
			w.adds = c.adds
			_, _ = w.number(t, "+15550177")
			_, _ = w.code(t, "40718")
			step, err := w.l.Wait(t.Context())
			if c.want == "" {
				at(t, step, err, connector.LoginStepIDComplete)
			} else {
				over(t, err, c.want)
			}
			if len(w.added) != c.n {
				t.Fatal(w.added)
			}
		})
	}
}

func TestTenMinutesAndCancel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := sign(t, "qr")
		w.qr = []func(func(string), func()) error{func(show func(string), _ func()) error { show("a"); time.Sleep(time.Hour); return nil }}
		_, _ = w.l.Start(t.Context())
		_, err := w.l.Wait(t.Context())
		if codeOf(err) != connector.ErrLoginTimedOut.ErrCode {
			t.Fatal(err)
		}
		time.Sleep(2 * time.Hour)
		w = sign(t, "phone", inApp("h"))
		w.l.Cancel()
		w.noDial = lost
		if _, err = w.number(t, "+15550177"); !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	})
}

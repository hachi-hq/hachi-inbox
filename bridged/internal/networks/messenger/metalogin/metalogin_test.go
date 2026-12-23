package metalogin

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"go.mau.fi/mautrix-meta/pkg/messagix/bloks"
	"go.mau.fi/mautrix-meta/pkg/messagix/httpclient"
	"go.mau.fi/mautrix-meta/pkg/messagix/loginerrors"
	"maunium.net/go/mautrix/bridgev2"

	"github.com/hachi-hq/hachi-inbox/bridged/internal/login"
)

var _ login.Actor = (*Login)(nil)
var _ bridgev2.LoginProcessWithParams = (*Login)(nil)
var _ bridgev2.LoginProcessCookies = (*Login)(nil)
var _ bridgev2.LoginProcessDisplayAndWait = (*Login)(nil)
var _ Browser = (*bloks.Browser)(nil)

// answer is one thing the connector gives.
type answer struct {
	step  *bridgev2.LoginStep
	err   error
	cause error  // under err
	why   string // asked again for this
}

// fake is a connector's sign-in that gives its answers in turn and writes down what it was asked.
type fake struct {
	t       *testing.T
	answers []answer
	asked   []string
	now     answer

	noPage           bool
	way, resend      bool
	button, sent     bool // a button of its own for a new code, which works
	leaveFails       bool
	signedIn         bool
	waiting, waitEnd chan struct{}
}

func (f *fake) next(what string) (*bridgev2.LoginStep, error) {
	f.asked = append(f.asked, what)
	if len(f.answers) == 0 {
		f.t.Fatalf("asked too much: %v", f.asked)
	}
	f.now, f.answers = f.answers[0], f.answers[1:]
	return f.now.step, f.now.err
}

func (f *fake) Start(context.Context) (*bridgev2.LoginStep, error) { return f.next("start") }
func (f *fake) StartWithParams(context.Context, bridgev2.LoginStartParams) (*bridgev2.LoginStep, error) {
	return f.next("start")
}
func (f *fake) Cancel() {}
func (f *fake) SubmitUserInput(_ context.Context, input map[string]string) (*bridgev2.LoginStep, error) {
	var keys []string
	for k, v := range input {
		if k == "password" || k == "username" {
			v = "x"
		}
		keys = append(keys, k+"="+v)
		delete(input, k)
	}
	slices.Sort(keys)
	return f.next("submit " + strings.Join(keys, ","))
}
func (f *fake) SubmitCookies(context.Context, map[string]string) (*bridgev2.LoginStep, error) {
	return f.next("cookies")
}
func (f *fake) Wait(ctx context.Context) (*bridgev2.LoginStep, error) {
	if f.waiting != nil {
		f.waiting <- struct{}{}
		select {
		case <-ctx.Done():
			return nil, context.Cause(ctx)
		case <-f.waitEnd:
		}
	}
	return f.next("wait")
}
func (f *fake) Page() Browser {
	if f.noPage {
		return nil
	}
	return f
}
func (f *fake) SignedIn() bool                                        { return f.signedIn }
func (f *fake) Continue(context.Context) (*bridgev2.LoginStep, error) { return f.next("continue") }
func (f *fake) StartOver(context.Context) error                       { f.asked = append(f.asked, "start over"); return nil }
func (f *fake) Cause(err error) error {
	if f.now.cause != nil {
		return f.now.cause
	}
	return err
}
func (f *fake) AskedAgain() string     { return f.now.why }
func (f *fake) CanTryAnotherWay() bool { return f.way }
func (f *fake) CanResend() bool        { return f.resend || f.button }
func (f *fake) TryAnotherWay(context.Context) error {
	f.asked = append(f.asked, "another way")
	if f.leaveFails {
		return errors.New("synthetic")
	}
	return nil
}
func (f *fake) ResendCode(context.Context) (bool, error) {
	if !f.button {
		return false, nil
	}
	f.asked = append(f.asked, "resend button")
	if !f.sent {
		return true, errors.New("synthetic")
	}
	return true, nil
}

const up = "fi.mau.meta.instagram.caa."

func ask(id, instructions string, fields ...string) answer {
	if !strings.HasPrefix(id, "fi.") {
		id = up + id
	}
	p := &bridgev2.LoginUserInputParams{}
	for _, f := range fields {
		name, options, _ := strings.Cut(f, "=")
		field := bridgev2.LoginInputDataField{ID: name, Type: bridgev2.LoginInputFieldType2FACode}
		if options != "" {
			field.Type, field.Options = bridgev2.LoginInputFieldTypeSelect, strings.Split(options, "|")
		}
		p.Fields = append(p.Fields, field)
	}
	return answer{step: &bridgev2.LoginStep{Type: bridgev2.LoginStepTypeUserInput, StepID: id, Instructions: instructions, UserInputParams: p}}
}

func approval(words string) answer {
	return answer{step: &bridgev2.LoginStep{Type: bridgev2.LoginStepTypeDisplayAndWait, StepID: up + "afad_wait", Instructions: words, DisplayAndWaitParams: &bridgev2.LoginDisplayAndWaitParams{Type: bridgev2.LoginDisplayTypeNothing}}}
}

func (a answer) because(why string) answer { a.why = why; return a }

var (
	form     = ask("fi.mau.meta.instagram.credentials", "", "username", "password")
	formBack = ask("email_password", "", "username", "password")
	picker   = ask("mfa_type", "", "mfatype=Text message|Notification on another device|Email")
	sms      = ask("sms", "Enter the code we sent to +1 ***-***-**12", "sms_code")
	done     = answer{step: &bridgev2.LoginStep{Type: bridgev2.LoginStepTypeComplete, StepID: "fi.mau.meta.complete"}}
	details  = map[string]string{"username": "someone", "password": "synthetic"}
	caa      = bridgev2.RespError{ErrCode: "FI.MAU.META_CAA_FAILED", Err: "x", StatusCode: 400}
)

func fails(err, cause error) answer { return answer{err: err, cause: cause} }
func box(words string) error        { return fmt.Errorf("tapping: %w", &bloks.DialogError{Message: words}) }

// at is a sign-in that shows the last of the steps given.
func at(t *testing.T, f *fake, steps ...answer) *Login {
	t.Helper()
	l := New(f, Options{Network: "instagram", App: "Instagram", Form: "fi.mau.meta.instagram.credentials", Resubmit: func(id string, err error) bool {
		return id == "fi.mau.meta.instagram.credentials" && codeOf(err) == caa.ErrCode
	}})
	f.t = t
	rest := f.answers
	f.answers = append(slices.Clone(steps), rest...)
	if _, err := l.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	for range steps[1:] {
		if _, err := l.SubmitUserInput(t.Context(), map[string]string{"go": "on"}); err != nil {
			t.Fatal(err)
		}
	}
	f.asked = nil
	return l
}

func expect(t *testing.T, what string, step *bridgev2.LoginStep, err error, stepID, code string, st int) {
	t.Helper()
	got := ""
	if step != nil {
		got = step.StepID
	}
	if got != stepID || codeOf(err) != code || status(err) != st {
		t.Errorf("%s: step %q, code %q, status %d (%v); want %q, %q, %d", what, got, codeOf(err), status(err), err, stepID, code, st)
	}
	if err != nil && strings.Contains(err.Error(), "synthetic") {
		t.Errorf("%s: the error has words that are not ours: %v", what, err)
	}
}

func TestRefusedDetails(t *testing.T) {
	odd := errors.New("unexpected new screen com.bloks.www.caa.assistive_login_confirmation")
	const twice = "submit password=x,username=x submit password=x,username=x"
	for _, tc := range []struct {
		name  string
		gives []answer
		code  string
		st    int
		asked string
	}{
		{"Meta's sentence", []answer{formBack.because("Invalid username or password")}, codeWrongPassword, 400, ""},
		{"an unknown name", []answer{formBack.because("That username is not connected to a Instagram account")}, codeUnknownName, 400, ""},
		{"no reason", []answer{formBack.because("Instagram rejected that login")}, codeRefused, 400, ""},
		{"the form again", []answer{formBack}, codeRefused, 400, ""},
		{"a box about the password", []answer{ask("dialog", "Incorrect password\n\nThe password you entered is incorrect. Please try again.", "dialog_action=OK|Forgot password?")}, codeWrongPassword, 400, "start over"},
		{"a box about the name", []answer{ask("dialog", "Can't find account\n\nWe can't find an account with synthetic.", "dialog_action=OK")}, codeUnknownName, 400, "start over"},
		{"a box to wait", []answer{ask("dialog", "Try again later", "dialog_action=OK")}, loginerrors.RateLimited.ErrCode, 502, ""},
		{"a wrong password is never sent twice", []answer{fails(caa, box("Sorry, your password was incorrect."))}, codeWrongPassword, 400, "start over"},
		{"nor after too many tries", []answer{fails(caa, box("Please wait a few minutes before you try again."))}, loginerrors.RateLimited.ErrCode, 502, ""},
		{"the odd first answer, then wrong", []answer{fails(caa, errors.New("synthetic")), formBack.because("Invalid username or password")}, codeWrongPassword, 400, twice},
		{"the odd first answer, then in", []answer{fails(caa, odd), sms}, "", 0, twice},
		{"the odd answer twice", []answer{fails(caa, odd), fails(caa, odd)}, codeUnknownName, 400, twice + " start over"},
		{"the odd answer, then another error", []answer{fails(caa, odd), fails(caa, errors.New("synthetic"))}, codeStopped, 502, twice},
		{"no way to Instagram", []answer{fails(bridgev2.RespError{ErrCode: "FI.MAU.META_CAA_REQUEST_FAILED", StatusCode: 400}, fmt.Errorf("synthetic: %w", httpclient.ErrRequestFailed))}, codeUnreachable, 400, "submit password=x,username=x start over"},
		{"a number", []answer{fails(loginerrors.PhoneNumber, nil)}, loginerrors.PhoneNumber.ErrCode, 400, ""},
		{"a screen nobody knows", []answer{fails(errors.New("unexpected new screen com.bloks.synthetic"), nil)}, codeUnknownScreen, 502, ""},
		{"rate limited", []answer{fails(loginerrors.RateLimited, nil)}, loginerrors.RateLimited.ErrCode, 502, ""},
		{"suspended, by its words", []answer{fails(errors.New("x"), box("Your account has been suspended synthetic"))}, loginerrors.AccountSuspended.ErrCode, 502, ""},
		{"a check in the app stays as it is", []answer{fails(loginerrors.Checkpoint, nil)}, loginerrors.Checkpoint.ErrCode, 400, ""},
		{"anything else", []answer{fails(errors.New("synthetic"), nil)}, codeStopped, 502, ""},
	} {
		f := &fake{answers: tc.gives}
		l := at(t, f, form)
		step, err := l.SubmitUserInput(t.Context(), map[string]string{"username": "someone", "password": "synthetic"})
		id := ""
		if tc.code == "" {
			id = "hachi.instagram.login.code.sms"
		}
		expect(t, tc.name, step, err, id, tc.code, tc.st)
		if asked := strings.Join(f.asked, " "); tc.asked != "" && !strings.HasSuffix(asked, tc.asked) {
			t.Errorf("%s: asked %q, want %q", tc.name, asked, tc.asked)
		}
		if n := strings.Count(strings.Join(f.asked, " "), "password"); n > len(tc.gives) {
			t.Errorf("%s: the password was sent %d times", tc.name, n)
		}
	}
}

func TestCodeSteps(t *testing.T) {
	for _, tc := range []struct {
		gives answer
		id    string
		n     int
	}{
		{ask("totp", "Enter a six-digit code from your authenticator app", "totp_code"), "hachi.instagram.login.code.totp+another-way", 6},
		{sms, "hachi.instagram.login.code.sms+resend+another-way", 6},
		{ask("whatsapp", "", "whatsapp_code"), "hachi.instagram.login.code.whatsapp+resend+another-way", 6},
		{ask("otp_code", "We sent a code to n***@example.com", "otp_code"), "hachi.instagram.login.code.email+resend+another-way", 0},
		{ask("otp_code", "Enter the 8-digit code from your email", "otp_code"), "hachi.instagram.login.code.email+resend+another-way", 8},
		{ask("otp_code", "Check your text messages. Enter the code we sent", "otp_code"), "hachi.instagram.login.code.sms+resend+another-way", 0},
		{ask("backup_code", "Enter one of your 8-digit codes", "backup_code"), "hachi.instagram.login.code.backup+another-way", 0},
		{approval("Check your notifications on another device"), "hachi.instagram.login.approve+resend+another-way", 0},
		{approval("Open the notification, then tap 74 to verify it's you"), "hachi.instagram.login.approve.number+resend+another-way", 0},
	} {
		f := &fake{way: true, resend: true, answers: []answer{tc.gives}}
		step, err := at(t, f, form).SubmitUserInput(t.Context(), like(details))
		expect(t, tc.id, step, err, tc.id, "", 0)
		if err == nil && step.UserInputParams != nil && (step.UserInputParams.Fields[0].MinLength != tc.n || step.UserInputParams.Fields[0].MaxLength != tc.n) {
			t.Errorf("%s: %+v", tc.id, step.UserInputParams.Fields[0])
		}
		if tc.gives.step.StepID == step.StepID || step.Instructions != tc.gives.step.Instructions {
			t.Errorf("%s: the connector's own step was changed", tc.id)
		}
	}
	// No way out: no actions, and the id says so.
	f := &fake{answers: []answer{sms}}
	l := at(t, f, form)
	step, err := l.SubmitUserInput(t.Context(), like(details))
	expect(t, "no actions", step, err, "hachi.instagram.login.code.sms", "", 0)
	if len(l.Actions()) != 0 {
		t.Error(l.Actions())
	}
}

func like(m map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range m {
		out[k] = v
	}
	return out
}

// HAC: an error after a code only looks like a wrong code. Each says what it was.
func TestAfterACode(t *testing.T) {
	for _, tc := range []struct {
		name  string
		gives []answer
		code  string
		st    int
	}{
		{"wrong", []answer{sms.because("Instagram rejected that code")}, codeWrongCode, 400},
		{"never went out", []answer{sms.because("That code was not sent to Instagram; please try again")}, codeNotChecked, 400},
		{"too many, on the page", []answer{sms.because("You've tried too many times. Wait a few minutes.")}, loginerrors.RateLimited.ErrCode, 400},
		{"wrong, in a box over the page", []answer{ask("dialog", "Check the security code and try again.", "dialog_action=OK"), sms}, codeWrongCode, 400},
		{"not reached", []answer{fails(fmt.Errorf("x: %w", httpclient.ErrRequestFailed), nil)}, codeUnreachable, 502},
		{"a new password first", []answer{fails(loginerrors.PasswordResetRequired("Instagram"), nil)}, "FI.MAU.META_PASSWORD_RESET_REQUIRED", 502},
		{"signed out", []answer{fails(loginerrors.TokenInvalidated, nil)}, loginerrors.TokenInvalidated.ErrCode, 502},
		{"an unknown screen", []answer{fails(caa, errors.New("can't handle new screen synthetic in state x"))}, codeUnknownScreen, 502},
		{"half", []answer{fails(loginerrors.MissingCookies.AppendMessage(". synthetic"), nil)}, codeHalfSignedIn, 502},
		{"no reason", []answer{fails(loginerrors.Uninformative("synthetic words", "x"), nil)}, "FI.MAU.META_UNINFORMATIVE_ERROR", 502},
		{"anything else", []answer{fails(caa, errors.New("synthetic"))}, codeStoppedAtCode, 502},
	} {
		f := &fake{answers: tc.gives}
		step, err := at(t, f, form, sms).SubmitUserInput(t.Context(), map[string]string{"sms_code": "000000"})
		if tc.name == "no reason" { // the connector's own sentence for this one, which messenger.go words anew
			err = ends(codeOf(err), "")
		}
		expect(t, tc.name, step, err, "", tc.code, tc.st)
		if strings.Count(strings.Join(f.asked, " "), "sms_code") != 1 {
			t.Errorf("%s: the code was sent again: %v", tc.name, f.asked)
		}
	}
	// Google's page can only fail: it is not shown.
	f := &fake{answers: []answer{{step: &bridgev2.LoginStep{Type: bridgev2.LoginStepTypeCookies, StepID: "fi.mau.meta.messengerlite.google_oauth"}}}}
	step, err := at(t, f, form).SubmitUserInput(t.Context(), like(details))
	expect(t, "google", step, err, "", loginerrors.MandatoryOAuth.ErrCode, 502)
}

func TestActionsOnACode(t *testing.T) {
	const smsID = "hachi.instagram.login.code.sms+resend+another-way"
	t.Run("another way", func(t *testing.T) {
		f := &fake{way: true, resend: true, answers: []answer{picker}}
		step, err := at(t, f, form, sms).Act(t.Context(), actionAnotherWay)
		expect(t, "", step, err, up+"mfa_type", "", 0)
	})
	t.Run("there is none", func(t *testing.T) {
		f := &fake{way: true, resend: true, leaveFails: true}
		l := at(t, f, form, sms)
		step, err := l.Act(t.Context(), actionAnotherWay)
		expect(t, "", step, err, "", codeNoOtherWay, 400)
		step, err = l.Act(t.Context(), actionResend)
		expect(t, "", step, err, "", codeNotSent, 400)
		if l.at != atSMS {
			t.Error("the code can not be typed any more", l.at)
		}
	})
	t.Run("resend by the page's button", func(t *testing.T) {
		f := &fake{way: true, button: true, sent: true, answers: []answer{sms}}
		step, err := at(t, f, form, sms).Act(t.Context(), actionResend)
		expect(t, "sent again is no wrong code", step, err, smsID, "", 0)
	})
	t.Run("the button did not work", func(t *testing.T) {
		f := &fake{way: true, button: true}
		step, err := at(t, f, form, sms).Act(t.Context(), actionResend)
		expect(t, "", step, err, "", codeNotSent, 400)
	})
	t.Run("resend by the same way and number again", func(t *testing.T) {
		numbers := ask("choose_contact_point", "", "contact_point=+1 *** 11|+1 *** 12")
		f := &fake{way: true, resend: true, answers: []answer{picker, numbers, sms, picker, numbers, sms}}
		l := at(t, f, form)
		for _, in := range []map[string]string{details, {"mfatype": "Text message"}, {"contact_point": "+1 *** 12"}} {
			if _, err := l.SubmitUserInput(t.Context(), like(in)); err != nil {
				t.Fatal(err)
			}
		}
		f.asked = nil
		step, err := l.Act(t.Context(), actionResend)
		expect(t, "", step, err, smsID, "", 0)
		if got := strings.Join(f.asked, ", "); got != "another way, continue, submit mfatype=Text message, submit contact_point=+1 *** 12" {
			t.Error(got)
		}
	})
	t.Run("no text can be sent", func(t *testing.T) {
		f := &fake{way: true, resend: true, answers: []answer{fails(loginerrors.WithMessage(loginerrors.NoSMSAvailable, "synthetic"), nil), picker}}
		l := at(t, f, form, picker)
		step, err := l.SubmitUserInput(t.Context(), map[string]string{"mfatype": "Text message"})
		expect(t, "", step, err, "hachi.instagram.login.sms_unavailable", "", 0)
		step, err = l.SubmitUserInput(t.Context(), map[string]string{againField: againAnother})
		expect(t, "", step, err, up+"mfa_type", "", 0)
	})
	t.Run("instagram's list before the code page", func(t *testing.T) {
		code := ask("otp_code", "Check your email", "otp_code")
		f := &fake{way: true, button: true, answers: []answer{ask("code_action", "", "code_action=Enter code|Get a new code|Try another way"), code}}
		step, err := at(t, f, form).SubmitUserInput(t.Context(), like(details))
		expect(t, "", step, err, "hachi.instagram.login.code.email+resend+another-way", "", 0)
	})
}

func waitingFake(answers ...answer) *fake {
	return &fake{way: true, resend: true, answers: answers, waiting: make(chan struct{}, 1), waitEnd: make(chan struct{})}
}

type result struct {
	step *bridgev2.LoginStep
	err  error
}

func wait(l *Login, ctx context.Context) chan result {
	out := make(chan result, 1)
	go func() {
		step, err := l.Wait(ctx)
		out <- result{step, err}
	}()
	return out
}

func TestApproval(t *testing.T) {
	push := approval("Check your notifications")
	const pushID = "hachi.instagram.login.approve+resend+another-way"
	got := func(t *testing.T, ch chan result) (*bridgev2.LoginStep, error) {
		select {
		case r := <-ch:
			return r.step, r.err
		case <-time.After(10 * time.Second):
			t.Fatal("still waiting")
			return nil, nil
		}
	}
	t.Run("approved", func(t *testing.T) {
		f := waitingFake(done)
		l := at(t, f, form, push)
		ch := wait(l, t.Context())
		<-f.waiting
		close(f.waitEnd)
		step, err := got(t, ch)
		expect(t, "", step, err, "fi.mau.meta.complete", "", 0)
	})
	t.Run("another way while it waits", func(t *testing.T) {
		f := waitingFake(picker)
		l := at(t, f, form, push)
		ch := wait(l, t.Context())
		<-f.waiting
		if step, err := l.Act(t.Context(), actionAnotherWay); step != nil || err != nil {
			t.Fatal(step, err)
		}
		step, err := got(t, ch)
		expect(t, "", step, err, up+"mfa_type", "", 0)
	})
	t.Run("asked before the wait began", func(t *testing.T) {
		f := waitingFake(picker)
		l := at(t, f, form, push)
		if _, err := l.Act(t.Context(), actionAnotherWay); err != nil {
			t.Fatal(err)
		}
		step, err := got(t, wait(l, t.Context()))
		expect(t, "", step, err, up+"mfa_type", "", 0)
	})
	t.Run("sent again", func(t *testing.T) {
		f := waitingFake(picker, push)
		l := at(t, f, form, push)
		ch := wait(l, t.Context())
		<-f.waiting
		_, _ = l.Act(t.Context(), actionResend)
		step, err := got(t, ch)
		expect(t, "", step, err, pushID, "", 0)
		if a := strings.Join(f.asked, ", "); a != "another way, continue, submit mfatype=Notification on another device" {
			t.Error(a)
		}
	})
	t.Run("no other way: it goes on", func(t *testing.T) {
		f := waitingFake(done)
		f.leaveFails = true
		l := at(t, f, form, push)
		ch := wait(l, t.Context())
		<-f.waiting
		_, _ = l.Act(t.Context(), actionAnotherWay)
		step, err := got(t, ch)
		expect(t, "", step, err, pushID, "", 0)
		ch = wait(l, t.Context())
		<-f.waiting
		close(f.waitEnd)
		step, err = got(t, ch)
		expect(t, "", step, err, "fi.mau.meta.complete", "", 0)
	})
	t.Run("cancelled", func(t *testing.T) {
		f := waitingFake()
		l := at(t, f, form, push)
		ctx, cancel := context.WithCancel(t.Context())
		ch := wait(l, ctx)
		<-f.waiting
		cancel()
		if _, err := got(t, ch); !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	})
	t.Run("refused, then sent again", func(t *testing.T) {
		f := &fake{way: true, resend: true, answers: []answer{fails(loginerrors.AFADStopped, nil), picker, push}}
		l := at(t, f, form, push)
		step, err := l.Wait(t.Context())
		expect(t, "", step, err, "hachi.instagram.login.approve_refused", "", 0)
		if o := step.UserInputParams.Fields[0].Options; !slices.Equal(o, []string{againResend, againAnother}) {
			t.Error(o)
		}
		step, err = l.SubmitUserInput(t.Context(), map[string]string{againField: againResend})
		expect(t, "", step, err, pushID, "", 0)
	})
	t.Run("refused, nothing else to do", func(t *testing.T) {
		f := &fake{answers: []answer{fails(loginerrors.AFADStopped, nil)}}
		step, err := at(t, f, form, push).Wait(t.Context())
		expect(t, "", step, err, "", loginerrors.AFADStopped.ErrCode, 502)
	})
}

func TestInboxIsLoadedAgainWithoutASignIn(t *testing.T) {
	notLoaded := fails(fmt.Errorf("%w: synthetic", loginerrors.InboxLoadFailed), nil)
	f := &fake{signedIn: true, answers: []answer{notLoaded, notLoaded, done}}
	l := at(t, f, form, sms)
	const id = "fi.mau.meta.instagram.inbox_retry"
	step, err := l.SubmitUserInput(t.Context(), map[string]string{"sms_code": "000000"})
	expect(t, "", step, err, id, "", 0)
	step, err = l.SubmitUserInput(t.Context(), map[string]string{inboxField: inboxAgain})
	expect(t, "", step, err, id, "", 0)
	step, err = l.SubmitUserInput(t.Context(), map[string]string{inboxField: inboxAgain})
	expect(t, "", step, err, "fi.mau.meta.complete", "", 0)
	if got := strings.Join(f.asked, ", "); got != "submit sms_code=000000, submit , submit " {
		t.Error(got)
	}
}

func TestProfileWithItsOwnLogin(t *testing.T) {
	profiles := ask("fi.mau.meta.instagram.account_manager", "", "account=one|two")
	f := &fake{answers: []answer{form, formBack.because("Invalid username or password")}}
	l := at(t, f, form, profiles)
	step, err := l.SubmitUserInput(t.Context(), map[string]string{"account": "two"})
	expect(t, "", step, err, "hachi.instagram.login.profile_password", "", 0)
	if v := step.UserInputParams.Fields[0].DefaultValue; v != "two" {
		t.Error("the name is not filled in:", v)
	}
	step, err = l.SubmitUserInput(t.Context(), like(details))
	expect(t, "", step, err, "", codeWrongPassword, 400)
}

func TestCaptchaAgainHasItsNewPicture(t *testing.T) {
	first, second := ask("captcha", "", "captcha_code"), ask("captcha", "", "captcha_code")
	f := &fake{answers: []answer{second}}
	step, err := at(t, f, form, first).SubmitUserInput(t.Context(), map[string]string{"captcha_code": "x"})
	expect(t, "", step, err, up+"captcha", codeCaptchaWrong, 400)
	if step.UserInputParams != second.step.UserInputParams {
		t.Error("the old picture")
	}
}

func TestReconnectFillsInTheName(t *testing.T) {
	f := &fake{t: t, answers: []answer{form}}
	l := New(f, Options{Network: "messenger", App: "Facebook", Form: "f", SavedName: func(*bridgev2.UserLogin) string { return "someone" }})
	step, err := l.StartWithParams(t.Context(), bridgev2.LoginStartParams{Override: &bridgev2.UserLogin{}})
	expect(t, "", step, err, "f", "", 0)
	if f := step.UserInputParams.Fields; f[0].DefaultValue != "someone" || f[1].DefaultValue != "" {
		t.Errorf("%+v", f)
	}
	if form.step.UserInputParams.Fields[0].DefaultValue != "" {
		t.Error("the connector's step was changed")
	}
}

func TestSentences(t *testing.T) {
	for text, want := range map[string]string{
		"Sorry, your password was incorrect. Please double-check your password.":        codeWrongPassword,
		"The login information you entered is incorrect. Find your account and log in.": codeWrongPassword,
		"Invalid username or password": codeWrongPassword,
		"The username you entered doesn't belong to an account. Please check your username and try again.": codeUnknownName,
		"The email address you entered isn’t connected to an account.":                                     codeUnknownName,
		"That email address is not connected to a Facebook account":                                        codeUnknownName,
		"We need to check that it's you":                                                                   "",
		"Create a new password":                                                                            "",
		"Instagram rejected that login":                                                                    "",
		"Save your login information?":                                                                     "",
	} {
		if got := blame(text); got != want {
			t.Errorf("%q: %q, want %q", text, got, want)
		}
	}
}

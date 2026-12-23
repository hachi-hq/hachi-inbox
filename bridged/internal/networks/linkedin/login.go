package linkedin

import (
	"context"
	"errors"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/rs/zerolog"
	"go.mau.fi/mautrix-linkedin/pkg/connector"
	"go.mau.fi/mautrix-linkedin/pkg/linkedingo"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/status"
)

// Our own sign-in codes, beside the connector's (login_states.json lists them all). The page words each one; the English
// here is for a page older than its words.
const (
	codeDetailsRefused  = "HACHI.LINKEDIN.DETAILS_REFUSED"
	codeCodeRefused     = "HACHI.LINKEDIN.CODE_REFUSED"
	codeRecoveryRefused = "HACHI.LINKEDIN.RECOVERY_CODE_REFUSED"
	codeApprovalExpired = "HACHI.LINKEDIN.APPROVAL_EXPIRED"
	codeApprovalRefused = "HACHI.LINKEDIN.APPROVAL_REFUSED"
	codeCheckOnWebsite  = "HACHI.LINKEDIN.CHECK_ON_WEBSITE"
	codeCaptcha         = "HACHI.LINKEDIN.CAPTCHA"
	codeRestricted      = "HACHI.LINKEDIN.RESTRICTED"
	codeUnknownCheck    = "HACHI.LINKEDIN.UNKNOWN_CHECK"
	codePageUnreadable  = "HACHI.LINKEDIN.PAGE_UNREADABLE"
	codeRegion          = "HACHI.LINKEDIN.REGION"
	codeNotFinished     = "HACHI.LINKEDIN.VERIFIED_NOT_FINISHED"
	codeStoppedAtCode   = "HACHI.LINKEDIN.STOPPED_AT_CODE"
	codeStopped         = "HACHI.LINKEDIN.STOPPED"
	codeSignedOut       = "HACHI.LINKEDIN.SIGNED_OUT"
)

// Our own steps. Their names also tell the page that this bridge takes Actions.
const (
	stepTOTPRecovery  = "hachi.linkedin.login.totp_code.recovery" // the page also takes a recovery code
	stepRecovery      = "hachi.linkedin.login.recovery_code"
	stepApprove       = "hachi.linkedin.login.approve"
	stepApproveOrCode = "hachi.linkedin.login.approve.or_code" // LinkedIn offers another way
	stepFinishing     = "hachi.linkedin.login.finishing"

	// What the page may ask for in place of an answer (login.ActionField).
	actionUseCode     = "use-code"
	actionUseRecovery = "use-recovery-code"
	actionUseAppCode  = "use-app-code"

	fieldRecovery = "recovery_code"
)

// stays is an error the person can fix on the step on show (internal/login's retryable). It goes with that step: a step
// alone would say nothing to a poll, and an answer later than the submit's call would be lost.
func stays(code, words string) bridgev2.RespError {
	return bridgev2.RespError{ErrCode: code, Err: words, StatusCode: http.StatusBadRequest}
}

// ends is an error that ends the sign-in.
func ends(code, words string) bridgev2.RespError {
	return bridgev2.RespError{ErrCode: code, Err: words, StatusCode: http.StatusBadGateway}
}

func over(e bridgev2.RespError) bridgev2.RespError {
	e.StatusCode = http.StatusBadGateway
	return e
}

var (
	errDetailsRefused  = stays(codeDetailsRefused, "Wrong email, phone number or password.")
	errCodeRefused     = stays(codeCodeRefused, "That code is not right. Use the newest one.")
	errRecoveryRefused = stays(codeRecoveryRefused, "That recovery code is not right.")
	errApprovalExpired = ends(codeApprovalExpired, "LinkedIn's request to approve this sign-in expired. Sign in again.")
	errApprovalRefused = ends(codeApprovalRefused, "This sign-in wasn't approved in the LinkedIn app.")
	errCheckOnWebsite  = ends(codeCheckOnWebsite, "LinkedIn wants a check that only works on its website.")
	errCaptcha         = ends(codeCaptcha, "LinkedIn wants to check on its website that you are a person.")
	errRestricted      = ends(codeRestricted, "LinkedIn has restricted this account. Only LinkedIn can lift it.")
	errUnknownCheck    = ends(codeUnknownCheck, "LinkedIn asked for a step that Hachi can't show yet.")
	errPageUnreadable  = ends(codePageUnreadable, "Hachi couldn't read LinkedIn's sign-in page. Your password isn't the problem.")
	errRegion          = ends(codeRegion, "LinkedIn sent Hachi to its China site.")
	errNotFinished     = ends(codeNotFinished, "LinkedIn verified your sign-in but could not finish logging in.")
	errStoppedAtCode   = ends(codeStoppedAtCode, "The sign-in stopped. It wasn't the code.")
	errStopped         = ends(codeStopped, "LinkedIn stopped this sign-in. Try again.")
	errSignedOut       = ends(codeSignedOut, "LinkedIn signed Hachi out right away. Try again.")
)

// Variables for the tests.
var (
	// stateLimit bounds the wait for a new account's first connection; one still connecting then counts as added.
	stateLimit = 10 * time.Second
	// pollAgain: how long after a poll for the approval that did not get through the next one goes, pollTries times.
	pollAgain = 3 * time.Second
)

const pollTries = 5

// login is HACHI's own LinkedIn password sign-in, on linkedingo's exported client. The connector's gives one and the same
// step (browser_fallback) for eight different endings, reads a stop at a code as a wrong code, asks LinkedIn for the
// approval only once a button was pressed and then has no way back to a code. Here each ending has its code, the approval
// is asked for at once and a code can be had meanwhile (Actions), a saved recovery code is taken, and finishing is shown
// from LinkedIn's yes until the account is here. The account itself is made by the connector (add).
//
// The password goes to LinkedIn once for each time the person submits it, and is not kept.
type login struct {
	name   string // the account's saved sign-in name, then the one typed
	client func() *linkedingo.PasswordLoginClient
	add    func(ctx context.Context, session *linkedingo.PasswordLoginSession, name string) (*bridgev2.LoginStep, error)

	check   *linkedingo.PasswordCheckpoint
	session *linkedingo.PasswordLoginSession
	useCode chan struct{}

	mu   sync.Mutex // Actions and Act are called while Wait runs
	at   string     // the step on show
	acts []string
}

func newLogin(name string) *login { return &login{name: name, useCode: make(chan struct{}, 1)} }

func (l *login) Start(context.Context) (*bridgev2.LoginStep, error) { return l.password(), nil }
func (l *login) Cancel()                                            {}

// show notes the step that is shown from now on and what it takes.
func (l *login) show(step *bridgev2.LoginStep, acts ...string) *bridgev2.LoginStep {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.at, l.acts = step.StepID, acts
	return step
}

func (l *login) on() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.at
}

func (l *login) Actions() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.acts)
}

func form(id, words string, fields ...bridgev2.LoginInputDataField) *bridgev2.LoginStep {
	return &bridgev2.LoginStep{Type: bridgev2.LoginStepTypeUserInput, StepID: id, Instructions: words, UserInputParams: &bridgev2.LoginUserInputParams{Fields: fields}}
}

func display(id, words string) *bridgev2.LoginStep {
	return &bridgev2.LoginStep{Type: bridgev2.LoginStepTypeDisplayAndWait, StepID: id, Instructions: words,
		DisplayAndWaitParams: &bridgev2.LoginDisplayAndWaitParams{Type: bridgev2.LoginDisplayTypeNothing}}
}

func (l *login) password() *bridgev2.LoginStep {
	l.check = nil
	return l.show(form(connector.PasswordLoginStepID, "Enter your LinkedIn email or phone number and password.",
		bridgev2.LoginInputDataField{Type: bridgev2.LoginInputFieldTypeUsername, ID: "identifier", Name: "Email or phone number", DefaultValue: l.name},
		bridgev2.LoginInputDataField{Type: bridgev2.LoginInputFieldTypePassword, ID: "password", Name: "Password"}))
}

func (l *login) code(id, name, words string, acts ...string) *bridgev2.LoginStep {
	return l.show(form(id, words, bridgev2.LoginInputDataField{
		Type: bridgev2.LoginInputFieldType2FACode, ID: "code", Name: name, Pattern: `^[0-9]{6}$`, MinLength: 6, MaxLength: 6,
	}), acts...)
}

// checkStep is the step for the check LinkedIn asks for now, nil when it is one Hachi cannot do.
func (l *login) checkStep() *bridgev2.LoginStep {
	switch l.check.Kind() {
	case linkedingo.PasswordCheckpointEmail:
		return l.code(connector.PasswordLoginEmailCodeStepID, "Email verification code", "LinkedIn sent a verification code to your email address. Enter the six-digit code to finish signing in.")
	case linkedingo.PasswordCheckpointSMS:
		return l.code(connector.PasswordLoginSMSCodeStepID, "SMS verification code", "LinkedIn sent a text message to your phone. Enter the six-digit code to finish signing in.")
	case linkedingo.PasswordCheckpointTOTP:
		id, acts := connector.PasswordLoginTOTPCodeStepID, []string(nil)
		if l.check.CanUseRecoveryCode() {
			id, acts = stepTOTPRecovery, []string{actionUseRecovery}
		}
		return l.code(id, "Authenticator app code", "Enter the current six-digit LinkedIn code from your authenticator app to finish signing in.", acts...)
	case linkedingo.PasswordCheckpointApp:
		select { // one asked for at an earlier approval
		case <-l.useCode:
		default:
		}
		const words = "LinkedIn sent a sign-in request to the LinkedIn app on your phone. Approve it there."
		if l.check.CanTryAnotherWay() {
			return l.show(display(stepApproveOrCode, words), actionUseCode)
		}
		return l.show(display(stepApprove, words))
	}
	return nil
}

func (l *login) recovery() *bridgev2.LoginStep {
	var acts []string
	if l.check.Kind() == linkedingo.PasswordCheckpointTOTP {
		acts = []string{actionUseAppCode}
	}
	return l.show(form(stepRecovery, "Enter one of the recovery codes you saved from LinkedIn.",
		// Not bridgev2's "token": the page would hide what is typed.
		bridgev2.LoginInputDataField{Type: bridgev2.LoginInputFieldTypeUsername, ID: fieldRecovery, Name: "Recovery code"}), acts...)
}

func (l *login) SubmitUserInput(ctx context.Context, in map[string]string) (*bridgev2.LoginStep, error) {
	switch l.on() {
	case connector.PasswordLoginStepID:
		name, password := strings.TrimSpace(in["identifier"]), in["password"]
		if name == "" || password == "" {
			return l.password(), errDetailsRefused
		}
		l.name, l.check = name, nil
		return l.outcome(ctx)(l.client().Login(ctx, name, password))
	case stepRecovery:
		return l.outcome(ctx)(l.check.SubmitRecoveryCode(ctx, in[fieldRecovery]))
	case connector.PasswordLoginEmailCodeStepID, connector.PasswordLoginSMSCodeStepID, connector.PasswordLoginTOTPCodeStepID, stepTOTPRecovery:
		return l.outcome(ctx)(l.check.SubmitCode(ctx, strings.TrimSpace(in["code"])))
	}
	return nil, errStopped
}

// Act does what the page asked for in place of an answer. use-code comes while Wait runs, which then gives the next step.
func (l *login) Act(_ context.Context, action string) (*bridgev2.LoginStep, error) {
	switch action {
	case actionUseCode:
		select {
		case l.useCode <- struct{}{}:
		default:
		}
		return nil, nil
	case actionUseRecovery:
		return l.recovery(), nil
	case actionUseAppCode:
		return l.checkStep(), nil
	}
	return nil, errStopped
}

func (l *login) Wait(ctx context.Context) (*bridgev2.LoginStep, error) {
	switch l.on() {
	case stepFinishing:
		return l.add(ctx, l.session, l.name)
	case stepApprove, stepApproveOrCode:
		return l.outcome(ctx)(l.approval(ctx))
	}
	return nil, errStopped
}

// approval waits for the answer in the LinkedIn app, or until a code is asked for instead.
func (l *login) approval(ctx context.Context) (*linkedingo.PasswordLoginSession, error) {
	poll, stop := context.WithCancel(ctx)
	defer stop()
	asked := make(chan struct{})
	over := make(chan struct{})
	defer close(over)
	go func() {
		select {
		case <-l.useCode:
			close(asked)
			stop()
		case <-over:
		}
	}()
	for tries := 1; ; tries++ {
		session, err := l.check.WaitForApp(poll)
		var e *linkedingo.PasswordLoginError
		lost := errors.As(err, &e) && e.Kind == linkedingo.PasswordLoginUnavailable && e.Stage == "app_poll"
		if lost && tries < pollTries {
			// A poll that did not get through is not an answer.
			select {
			case <-time.After(pollAgain):
				continue
			case <-poll.Done():
			}
		}
		select {
		case <-asked:
			if ctx.Err() == nil && (lost || errors.Is(err, context.Canceled)) {
				return l.check.TryAnotherWay(ctx)
			}
		default:
		}
		return session, err
	}
}

// open says that the form on show can be answered again.
func (l *login) open() bool {
	switch l.on() {
	case connector.PasswordLoginStepID:
		return true
	case stepRecovery:
		return l.check.CanUseRecoveryCode()
	case stepApprove, stepApproveOrCode:
		return false
	}
	return l.check.Kind() != "" && l.check.Kind() != linkedingo.PasswordCheckpointApp
}

// keep is e for a form that can be answered again, else e as the end.
func (l *login) keep(e bridgev2.RespError) error {
	if l.open() {
		return e
	}
	return over(e)
}

// outcome is what follows LinkedIn's answer to the step on show.
func (l *login) outcome(ctx context.Context) func(*linkedingo.PasswordLoginSession, error) (*bridgev2.LoginStep, error) {
	return func(session *linkedingo.PasswordLoginSession, err error) (*bridgev2.LoginStep, error) {
		if err == nil {
			l.session, l.check = session, nil
			return l.show(display(stepFinishing, "LinkedIn said yes. Signing in…")), nil
		}
		if ctx.Err() != nil {
			return nil, context.Cause(ctx)
		}
		var e *linkedingo.PasswordLoginError
		if !errors.As(err, &e) {
			return nil, l.keep(connector.ErrLoginUnavailable)
		}
		at := l.on()
		atCode := at != connector.PasswordLoginStepID && at != stepApprove && at != stepApproveOrCode
		zerolog.Ctx(ctx).Warn().Str("kind", string(e.Kind)).Str("stage", e.Stage).Int("status", e.Status).Str("at_step", at).
			Msg("LinkedIn sign-in did not go through")
		stopped := errStopped
		if atCode {
			stopped = errStoppedAtCode
		}
		switch e.Kind {
		case linkedingo.PasswordLoginRateLimited:
			return nil, l.keep(connector.ErrLoginRateLimited)
		case linkedingo.PasswordLoginUnavailable:
			return nil, l.keep(connector.ErrLoginUnavailable)
		case linkedingo.PasswordLoginBlocked:
			return nil, over(connector.ErrLoginBlocked)
		case linkedingo.PasswordLoginRegionLocked:
			return nil, errRegion
		case linkedingo.PasswordLoginRejected:
			switch e.Stage {
			case "authenticate", "input":
				return l.password(), errDetailsRefused
			case "email_code", "sms_code", "totp_code":
				if at != stepRecovery {
					return l.checkStep(), errCodeRefused
				} else if l.check.CanUseRecoveryCode() {
					return l.recovery(), errRecoveryRefused
				}
				return l.checkStep(), errRecoveryRefused // only the six-digit form is left
			case "recovery_code":
				return l.recovery(), errRecoveryRefused
			case "app_approval_expired":
				return nil, errApprovalExpired
			case "app_approval_rejected":
				return nil, errApprovalRefused
			case "checkpoint_complete", "app_complete", "code_complete":
				return nil, errNotFinished
			}
			return nil, stopped
		case linkedingo.PasswordLoginChallenge:
			return l.challenge(e, atCode)
		}
		if at != connector.PasswordLoginStepID && slices.Contains([]string{"checkpoint_complete", "app_complete", "code_complete", "completion", "bootstrap_headers"}, e.Stage) {
			return nil, errNotFinished
		}
		return nil, errPageUnreadable
	}
}

// challenge is what follows when LinkedIn wants (another) check.
func (l *login) challenge(e *linkedingo.PasswordLoginError, atCode bool) (*bridgev2.LoginStep, error) {
	check := e.Checkpoint()
	if check == nil {
		if e.Stage == "app_poll" {
			return nil, errApprovalRefused
		} else if e.Stage == "app_verify" {
			return nil, errNotFinished // approved, and LinkedIn did not go on from it
		}
		return nil, errUnknownCheck
	}
	if check.Kind() != "" {
		l.check = check
		return l.checkStep(), nil
	}
	switch why := check.LoadError(); {
	case linkedingo.IsPasswordLoginError(why, linkedingo.PasswordLoginRateLimited):
		return nil, over(connector.ErrLoginRateLimited)
	case linkedingo.IsPasswordLoginError(why, linkedingo.PasswordLoginUnavailable):
		return nil, over(connector.ErrLoginUnavailable)
	}
	switch check.Page() {
	case linkedingo.PasswordCheckpointPageCaptcha:
		return nil, errCaptcha
	case linkedingo.PasswordCheckpointPageRestricted:
		return nil, errRestricted
	}
	if atCode && e.Status >= http.StatusBadRequest {
		return nil, errStoppedAtCode // the code's form was refused, with no page that asks for anything
	}
	return nil, errCheckOnWebsite
}

// added is what follows once the connector made the account, or could not: an account LinkedIn signs out as it first
// connects is not connected (its row stays in the list, asking to sign in again).
func added(ctx context.Context, step *bridgev2.LoginStep, err error) (*bridgev2.LoginStep, error) {
	if err != nil {
		var re bridgev2.RespError
		if known := errors.As(err, &re); (!known || re.ErrCode == connector.ErrLoginUnknown.ErrCode) && noAnswer(err) {
			re = connector.ErrLoginUnavailable
		} else if !known {
			return nil, err
		}
		zerolog.Ctx(ctx).Warn().Err(err).Msg("LinkedIn account could not be read after the sign-in")
		return nil, over(re)
	}
	if step == nil || step.CompleteParams == nil || step.CompleteParams.UserLogin == nil {
		return step, nil
	}
	if signedOut(ctx, step.CompleteParams.UserLogin.BridgeState.GetPrev) {
		return nil, errSignedOut
	}
	return step, nil
}

func noAnswer(err error) bool {
	var ne net.Error // *url.Error, which every failed request is, is one
	return errors.As(err, &ne) || errors.Is(err, context.DeadlineExceeded)
}

// signedOut waits (stateLimit at most) for a new account's first connection and says whether LinkedIn refused it.
func signedOut(ctx context.Context, state func() status.BridgeState) bool {
	for deadline := time.Now().Add(stateLimit); ; {
		switch state().StateEvent {
		case status.StateBadCredentials:
			return true
		case status.StateConnecting, "":
		default:
			return false
		}
		if ctx.Err() != nil || time.Now().After(deadline) {
			return false
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// website is the connector's sign-in with linkedin.com's own cookies (the iPhone app's sheet), with added's endings.
type website struct{ bridgev2.LoginProcessCookies }

func (w website) SubmitCookies(ctx context.Context, cookies map[string]string) (*bridgev2.LoginStep, error) {
	step, err := w.LoginProcessCookies.SubmitCookies(ctx, cookies)
	return added(ctx, step, err)
}

// CreateLogin is HACHI's own password sign-in, and the connector's for every other flow.
func (c *Connector) CreateLogin(ctx context.Context, user *bridgev2.User, flowID string) (bridgev2.LoginProcess, error) {
	p, err := c.LinkedInConnector.CreateLogin(ctx, user, flowID)
	if err != nil {
		return nil, err
	}
	if flowID != connector.FlowIDPassword {
		if cookies, ok := p.(bridgev2.LoginProcessCookies); ok {
			return website{cookies}, nil
		}
		return p, nil
	}
	l := newLogin("")
	l.client = c.signInClient
	l.add = func(ctx context.Context, session *linkedingo.PasswordLoginSession, name string) (*bridgev2.LoginStep, error) {
		step, err := c.CompletePasswordLogin(ctx, user, session, name)
		return added(ctx, step, err)
	}
	return l, nil
}

// StartWithOverride fills in the name of the account that signs in again (never a password: none is kept).
func (l *login) StartWithOverride(ctx context.Context, account *bridgev2.UserLogin) (*bridgev2.LoginStep, error) {
	if meta, ok := account.Metadata.(*connector.UserLoginMetadata); ok && meta != nil {
		l.name = meta.SignInName
	}
	return l.Start(ctx)
}

// signInClient is the connector's own (its newLoginClient, which is not exported): through the inbox's proxy.
func (c *Connector) signInClient() *linkedingo.PasswordLoginClient {
	http := c.Bridge.GetHTTPClientSettings().Compile()
	linkedingo.UseProxy(http)
	client := linkedingo.NewPasswordLoginClient(http)
	client.LogRedactedLoginResponses = c.Config.LogRedactedLoginResponses
	return client
}

var (
	_ bridgev2.LoginProcessWithOverride   = (*login)(nil)
	_ bridgev2.LoginProcessUserInput      = (*login)(nil)
	_ bridgev2.LoginProcessDisplayAndWait = (*login)(nil)
)

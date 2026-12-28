package telegram

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync/atomic"
	"time"

	"github.com/hachi-hq/hachi-inbox/bridged/third_party/mautrix-telegram/pkg/connector"
	"go.mau.fi/mautrix-telegram/pkg/gotd/telegram/auth"
	"go.mau.fi/mautrix-telegram/pkg/gotd/tg"
	"go.mau.fi/mautrix-telegram/pkg/gotd/tgerr"
	"maunium.net/go/mautrix/bridgev2"
)

// Our own sign-in codes, beside Telegram's and the connector's (login_states.json lists them all). The page words each
// one; the English here is for a page older than its words.
const (
	codeUnreachable     = "HACHI.TELEGRAM.UNREACHABLE"
	codeRateLimited     = "HACHI.TELEGRAM.RATE_LIMITED"
	codeCodeFlood       = "HACHI.TELEGRAM.CODE_FLOOD"
	codeCodeNotSent     = "HACHI.TELEGRAM.CODE_NOT_SENT"
	codeCodeUnsupported = "HACHI.TELEGRAM.CODE_UNSUPPORTED"
	codeNotChecked      = "HACHI.TELEGRAM.PASSWORD_NOT_CHECKED"
	codeQRFailed        = "HACHI.TELEGRAM.QR_FAILED"
	codeOurs            = "HACHI.TELEGRAM.OURS"
	codeSignedOut       = "HACHI.TELEGRAM.SIGNED_OUT"
	codeDeactivated     = "HACHI.TELEGRAM.DEACTIVATED"
	codeStopped         = "HACHI.TELEGRAM.STOPPED"

	codeNumberInvalid = "FI.MAU.TELEGRAM.PHONE_NUMBER_INVALID"
	codeNumberBanned  = "FI.MAU.TELEGRAM.PHONE_NUMBER_BANNED"
	codeCodeInvalid   = "FI.MAU.TELEGRAM.PHONE_CODE_INVALID"
	codeCodeExpired   = "FI.MAU.TELEGRAM.PHONE_CODE_EXPIRED"
)

// The code steps, one for each way Telegram sends a code. Their names also tell the page that this bridge takes Actions.
const (
	stepCodeApp      = "hachi.telegram.login.code.app"
	stepCodeSMS      = "hachi.telegram.login.code.sms"
	stepCodeCall     = "hachi.telegram.login.code.call"
	stepCodeEmail    = "hachi.telegram.login.code.email"
	stepCodeFragment = "hachi.telegram.login.code.fragment"
	stepCodeWord     = "hachi.telegram.login.code.word"
	// stepFinishing: Telegram (or the phone) said yes, the account is not here yet.
	stepFinishing = "hachi.telegram.login.finishing"

	// actionResend, actionChangeNumber: what the page may ask for in place of an answer (login.ActionField).
	actionResend       = "resend"
	actionChangeNumber = "change-number"
)

// Statuses: a 4xx keeps the step for another try (internal/login's retryable), anything else ends the sign-in.
func stays(code, words string) bridgev2.RespError {
	return bridgev2.RespError{ErrCode: code, Err: words, StatusCode: http.StatusBadRequest}
}

func ends(code, words string) bridgev2.RespError {
	return bridgev2.RespError{ErrCode: code, Err: words, StatusCode: http.StatusBadGateway}
}

const unreachableWords = "Telegram could not be reached just now. Try again in a minute."

var (
	errUnreachable      = ends(codeUnreachable, unreachableWords)
	errUnreachableStays = stays(codeUnreachable, unreachableWords)
	errRateLimited      = ends(codeRateLimited, "Telegram saw too many tries. Try again later.")
	errRateLimitedStays = stays(codeRateLimited, errRateLimited.Err)
	errQRFailed         = ends(codeQRFailed, "Telegram did not take that scan. Try again with a new code.")
	errOurs             = ends(codeOurs, "Telegram cannot be connected right now. This one is on us.")
	errSignedOut        = ends(codeSignedOut, "Telegram signed Hachi out right away. Try again.")
	errDeactivated      = ends(codeDeactivated, "Telegram has suspended this account.")
	errStopped          = ends(codeStopped, "Telegram stopped this sign-in. Try again.")

	errCodeFlood       = stays(codeCodeFlood, "Telegram was asked for too many codes for this number. Try again later.")
	errCodeNotSent     = stays(codeCodeNotSent, "Telegram could not send a code to this number.")
	errCodeUnsupported = stays(codeCodeUnsupported, "Telegram wants to check this number in a way Hachi can't show yet.")
	errNumberInvalid   = stays(codeNumberInvalid, "Telegram did not accept this number. Check it and try again.")
	errNumberBanned    = stays(codeNumberBanned, "Telegram has banned this number.")
	errNotRegistered   = stays(connector.ErrSignUpNotSupported.ErrCode, "This number has no Telegram account.")
	errEmailRequired   = stays(connector.ErrLoginEmailRequired.ErrCode, "Telegram wants a login email set up for this account first.")
	errCodeInvalid     = stays(codeCodeInvalid, "That code is not right.")
	errCodeExpired     = stays(codeCodeExpired, "That code has expired.")
	errPassword        = stays(connector.ErrInvalidPassword.ErrCode, "That password is not right. Try again, or reset it in the Telegram app.")
	errNotChecked      = stays(codeNotChecked, "Telegram could not check the password. Try again.")
)

// Variables for the tests.
var (
	// startLimit bounds a sign-in's start: the page's own call has 15 s, and past it the owner would read that the inbox
	// is down.
	startLimit = 12 * time.Second
	// addLimit bounds adding the account once Telegram said yes.
	addLimit = 40 * time.Second
	// stateLimit bounds the wait for a new account's first connection; one still connecting then counts as added.
	stateLimit = 10 * time.Second
	// takenEvery: how often a new account that is connected is looked at for Telegram's first answer (signedOut).
	takenEvery = 50 * time.Millisecond
	// scanGrace: how long after the phone's yes Telegram has to ask for the password (or finish) before finishing is
	// shown, so an account with a password does not see "signing in" first.
	scanGrace = 1500 * time.Millisecond
	// quickFailure: QR codes that failed sooner than this after they began, twice in a row, are not tried a third time.
	quickFailure = 15 * time.Second
)

// login is HACHI's own Telegram sign-in, by QR code or phone number, on the connector's exported Telegram client. The
// connector's keeps its client, code type and code to itself and gives up where a person could go on, so wrapping it (as
// internal/networks/whatsapp does) could not send a code again, say its length, or keep a password step alive. Here:
//   - a refused number is asked for again, and the next one is really sent;
//   - a code can be sent again, or the number changed (Actions);
//   - what Telegram refuses has a code of its own, and no answer is told apart from a refusal;
//   - finishing is shown from Telegram's yes until the account is here.
//
// The account itself is still made by the connector (Connector.add).
type login struct {
	flow string
	dial func(ctx, life context.Context, session connector.UserLoginSession) (conn, error)
	add  func(ctx context.Context, session connector.UserLoginSession, phone string) (*bridgev2.LoginStep, error)

	life context.Context // the whole sign-in; Cancel ends it
	end  context.CancelFunc

	// One step is answered at a time (login.Session), so only what the QR code's own goroutine touches needs care: it
	// speaks through the channels.
	conn conn
	at   string // the step on show: atNumber, atCode, atPassword or atYes

	phone string
	hash  string // Telegram's name for the code it sent
	next  bool   // Telegram has another way to send it

	codes     chan string
	scanned   chan struct{}
	over      chan error
	finishing bool // stepFinishing was shown after the scan
}

const (
	atNumber   = "number"
	atCode     = "code"
	atPassword = "password"
	atYes      = "yes"
)

var (
	_ bridgev2.LoginProcessDisplayAndWait = (*login)(nil)
	_ bridgev2.LoginProcessUserInput      = (*login)(nil)
	_ bridgev2.LoginProcessWithOverride   = (*login)(nil)
)

func newLogin(life context.Context, flowID string) *login {
	l := &login{flow: flowID, at: atNumber, scanned: make(chan struct{}), codes: make(chan string), over: make(chan error, 1)}
	l.life, l.end = context.WithTimeoutCause(life, connector.LoginTimeout, connector.ErrLoginTimeout)
	return l
}

func (l *login) Cancel() { l.end() }

// during is ctx, ended when the sign-in is.
func (l *login) during(ctx context.Context) (context.Context, context.CancelFunc) {
	ctx, stop := context.WithCancel(ctx)
	off := context.AfterFunc(l.life, stop)
	return ctx, func() { off(); stop() }
}

// open is the connection, made again if it ended. keep goes on with the session it had: a code belongs to it.
func (l *login) open(ctx context.Context, keep bool) (conn, error) {
	var session connector.UserLoginSession
	if l.conn != nil {
		if !l.conn.Dead() {
			return l.conn, nil
		}
		if old := l.conn.Close(); keep {
			session = old
		}
		l.conn = nil
	}
	c, err := l.dial(ctx, l.life, session)
	if err != nil {
		return nil, err
	}
	l.conn = c
	return c, nil
}

func (l *login) Start(ctx context.Context) (*bridgev2.LoginStep, error) {
	if l.flow == connector.LoginFlowIDPhone {
		return numberStep(), nil
	}
	ctx, stop := l.during(ctx)
	defer stop()
	limited, stopLimit := context.WithTimeout(ctx, startLimit)
	defer stopLimit()
	c, err := l.open(limited, false)
	if err != nil {
		return nil, l.word(ctx, err)
	}
	go l.showCodes(c)
	select {
	case code := <-l.codes:
		return qrStep(code), nil
	case err = <-l.over:
		return l.scanOver(ctx, err)
	case <-limited.Done():
		return nil, l.word(ctx, errLost)
	}
}

// StartWithOverride signs an account in again: on the phone flow its number is known, so the code is asked for at once.
// When Telegram does not take that number, the form is shown with why (both a step and an error).
func (l *login) StartWithOverride(ctx context.Context, old *bridgev2.UserLogin) (*bridgev2.LoginStep, error) {
	phone := ""
	if old != nil {
		phone = old.RemoteProfile.Phone
		if meta, ok := old.Metadata.(*connector.UserLoginMetadata); ok {
			phone = cmp.Or(meta.LoginPhone, phone)
		}
	}
	if l.flow != connector.LoginFlowIDPhone || phone == "" {
		return l.Start(ctx)
	}
	ctx, off := l.during(ctx)
	defer off()
	limited, stop := context.WithTimeout(ctx, startLimit)
	defer stop()
	step, err := l.submitNumber(limited, phone)
	if err == nil {
		return step, nil
	}
	if err = l.word(ctx, err); statusOf(err) == http.StatusBadRequest {
		return numberStep(), err
	}
	return nil, err
}

// Actions says what the page may ask for at the step on show, in place of an answer (login.ActionField).
func (l *login) Actions() []string {
	switch {
	case l.at == atCode:
		return []string{actionResend, actionChangeNumber}
	case l.at == atPassword && l.flow == connector.LoginFlowIDPhone:
		return []string{actionChangeNumber}
	}
	return nil
}

// Act does one of Actions.
func (l *login) Act(ctx context.Context, action string) (*bridgev2.LoginStep, error) {
	ctx, stop := l.during(ctx)
	defer stop()
	switch {
	case action == actionChangeNumber && (l.at == atCode || l.at == atPassword):
		l.at = atNumber
		return numberStep(), nil
	case action == actionResend && l.at == atCode:
		step, err := l.resend(ctx)
		if err != nil {
			return nil, l.word(ctx, err)
		}
		return step, nil
	}
	return nil, stays("VALIDATION_ERROR", "This step has no such action.")
}

func (l *login) SubmitUserInput(ctx context.Context, input map[string]string) (*bridgev2.LoginStep, error) {
	ctx, stop := l.during(ctx)
	defer stop()
	var step *bridgev2.LoginStep
	var err error
	switch l.at {
	case atNumber:
		step, err = l.submitNumber(ctx, input[connector.LoginStepIDPhoneNumber])
	case atCode:
		step, err = l.submitCode(ctx, input[connector.LoginStepIDCode])
	case atPassword:
		step, err = l.submitPassword(ctx, input[connector.LoginStepIDPassword])
	default:
		err = errStopped
	}
	if err != nil {
		return nil, l.word(ctx, err)
	}
	return step, nil
}

func (l *login) submitNumber(ctx context.Context, phone string) (*bridgev2.LoginStep, error) {
	if phone == "" {
		return nil, errNumberInvalid
	}
	c, err := l.open(ctx, false)
	if err != nil {
		return nil, err
	}
	sent, err := c.SendCode(ctx, phone)
	if err != nil {
		return nil, err
	}
	return l.sent(phone, sent)
}

// sent is the step for a code Telegram just sent.
func (l *login) sent(phone string, sent tg.AuthSentCodeClass) (*bridgev2.LoginStep, error) {
	switch s := sent.(type) {
	case *tg.AuthSentCode:
		step, err := codeStep(s.Type)
		if err != nil {
			return nil, err
		}
		l.at, l.phone, l.hash, l.next = atCode, phone, s.PhoneCodeHash, s.NextType != nil
		return step, nil
	case *tg.AuthSentCodeSuccess:
		if _, ok := s.Authorization.(*tg.AuthAuthorization); !ok {
			return nil, errNotRegistered
		}
		l.phone = phone
		return l.yes(), nil
	default: // AuthSentCodePaymentRequired: a text the person would have to pay for
		return nil, errCodeUnsupported
	}
}

// resend asks for the code by Telegram's next way to send it. When it has none, or the code is too old for that, a new
// one is asked for.
func (l *login) resend(ctx context.Context) (*bridgev2.LoginStep, error) {
	c, err := l.open(ctx, true)
	if err != nil {
		return nil, err
	}
	var sent tg.AuthSentCodeClass
	if l.next {
		sent, err = c.ResendCode(ctx, l.phone, l.hash)
	}
	if !l.next || tgerr.Is(err, "SEND_CODE_UNAVAILABLE", "PHONE_CODE_EXPIRED", "PHONE_CODE_EMPTY", "PHONE_CODE_HASH_EMPTY") {
		sent, err = c.SendCode(ctx, l.phone)
	}
	if err != nil {
		return nil, err
	}
	return l.sent(l.phone, sent)
}

func (l *login) submitCode(ctx context.Context, code string) (*bridgev2.LoginStep, error) {
	c, err := l.open(ctx, true)
	if err != nil {
		return nil, err
	}
	err = c.SignIn(ctx, l.phone, strings.TrimSpace(code), l.hash)
	if errors.Is(err, auth.ErrPasswordAuthNeeded) {
		l.at = atPassword
		return passwordStep(), nil
	} else if err != nil {
		return nil, err
	}
	return l.yes(), nil
}

func (l *login) submitPassword(ctx context.Context, password string) (*bridgev2.LoginStep, error) {
	c, err := l.open(ctx, true)
	if err != nil {
		return nil, err
	}
	if err = c.Password(ctx, password); err != nil {
		return nil, err
	}
	return l.yes(), nil
}

// yes: Telegram signed the session in. Wait adds the account.
func (l *login) yes() *bridgev2.LoginStep {
	l.at = atYes
	return finishingStep()
}

// showCodes shows QR codes until one is used. One that fails with no answer from Telegram is begun again.
func (l *login) showCodes(c conn) {
	for quick := 0; ; {
		began := time.Now()
		var used atomic.Bool
		err := c.QR(l.life, func(code string) {
			select {
			case l.codes <- code:
			case <-l.life.Done():
			}
		}, func() {
			used.Store(true)
			select {
			case l.scanned <- struct{}{}:
			case <-l.life.Done():
			}
		})
		if time.Since(began) >= quickFailure {
			quick = 0
		}
		if quick++; err == nil || used.Load() || !errors.Is(err, errLost) || quick >= 2 || c.Dead() || l.life.Err() != nil {
			l.over <- err
			return
		}
	}
}

// scanOver is what comes after the QR code: the password, the account, or why not.
func (l *login) scanOver(ctx context.Context, err error) (*bridgev2.LoginStep, error) {
	switch {
	case tgerr.Is(err, "SESSION_PASSWORD_NEEDED"):
		l.at = atPassword
		return passwordStep(), nil
	case err != nil:
		return nil, l.word(ctx, err)
	case l.finishing:
		l.at = atYes
		return l.finish(ctx)
	default:
		return l.yes(), nil
	}
}

func (l *login) Wait(ctx context.Context) (*bridgev2.LoginStep, error) {
	ctx, stop := l.during(ctx)
	defer stop()
	if l.at == atYes {
		return l.finish(ctx)
	}
	var grace <-chan time.Time
	scanned := l.scanned
	for {
		select {
		case code := <-l.codes:
			return qrStep(code), nil
		case <-scanned:
			scanned, grace = nil, time.After(scanGrace)
		case <-grace:
			l.finishing = true
			return finishingStep(), nil
		case err := <-l.over:
			return l.scanOver(ctx, err)
		case <-ctx.Done():
			return nil, l.word(ctx, ctx.Err())
		}
	}
}

// finish adds the account. One that did not get through to Telegram is tried once more: the session is signed in, and
// ending here would leave it in the person's list of devices with nothing to show for it.
func (l *login) finish(ctx context.Context) (*bridgev2.LoginStep, error) {
	if l.conn == nil {
		return nil, errStopped
	}
	defer l.end()
	session := l.conn.Close()
	var err error
	for range 2 {
		var step *bridgev2.LoginStep
		limited, stop := context.WithTimeout(ctx, addLimit)
		step, err = l.add(limited, session, l.phone)
		if err != nil && limited.Err() != nil {
			err = fmt.Errorf("%w: %w", errLost, err)
		}
		stop()
		if err == nil {
			return step, nil
		}
		if ctx.Err() != nil || typeOf(err) != "" || strings.Contains(err.Error(), "failed to save") {
			break
		}
	}
	return nil, l.word(ctx, err)
}

func numberStep() *bridgev2.LoginStep {
	return form(connector.LoginStepIDPhoneNumber, bridgev2.LoginInputDataField{
		Type: bridgev2.LoginInputFieldTypePhoneNumber, ID: connector.LoginStepIDPhoneNumber, Name: "Phone number",
		Description: "Include the country code with +",
	})
}

func passwordStep() *bridgev2.LoginStep {
	s := form(connector.LoginStepIDPassword, bridgev2.LoginInputDataField{
		Type: bridgev2.LoginInputFieldTypePassword, ID: connector.LoginStepIDPassword, Name: "Password",
	})
	s.Instructions = "You have two-factor authentication enabled."
	return s
}

func form(id string, field bridgev2.LoginInputDataField) *bridgev2.LoginStep {
	return &bridgev2.LoginStep{
		Type: bridgev2.LoginStepTypeUserInput, StepID: id,
		UserInputParams: &bridgev2.LoginUserInputParams{Fields: []bridgev2.LoginInputDataField{field}},
	}
}

func qrStep(code string) *bridgev2.LoginStep {
	return &bridgev2.LoginStep{
		Type: bridgev2.LoginStepTypeDisplayAndWait, StepID: connector.LoginStepIDShowQR,
		Instructions:         "Scan the QR code on your phone to log in",
		DisplayAndWaitParams: &bridgev2.LoginDisplayAndWaitParams{Type: bridgev2.LoginDisplayTypeQR, Data: code},
	}
}

func finishingStep() *bridgev2.LoginStep {
	return &bridgev2.LoginStep{
		Type: bridgev2.LoginStepTypeDisplayAndWait, StepID: stepFinishing,
		Instructions:         "Telegram said yes. Connecting…",
		DisplayAndWaitParams: &bridgev2.LoginDisplayAndWaitParams{Type: bridgev2.LoginDisplayTypeNothing},
	}
}

// codeStep asks for a code, by the way Telegram sent it: the step's name says which, the field how long it is (when
// Telegram says), and the instructions only where it went, for the page to put in its own sentence. The field's
// description is a whole English sentence for a page from before that.
func codeStep(way tg.AuthSentCodeTypeClass) (*bridgev2.LoginStep, error) {
	var id, said, where string
	var length int
	switch t := way.(type) {
	case *tg.AuthSentCodeTypeApp:
		id, length, said = stepCodeApp, t.Length, "The code was sent to the Telegram app on your phone"
	case *tg.AuthSentCodeTypeSMS:
		id, length, said = stepCodeSMS, t.Length, "The code was sent to your phone via SMS"
	case *tg.AuthSentCodeTypeFirebaseSMS:
		id, length, said = stepCodeSMS, t.Length, "The code was sent to your phone via SMS"
	case *tg.AuthSentCodeTypeSMSWord, *tg.AuthSentCodeTypeSMSPhrase:
		id, said = stepCodeWord, "A word was sent to your phone via SMS"
	case *tg.AuthSentCodeTypeCall:
		id, length, said = stepCodeCall, t.Length, "The code will be read to you in a phone call"
	case *tg.AuthSentCodeTypeEmailCode:
		id, length, where, said = stepCodeEmail, t.Length, t.EmailPattern, "The code was sent to your email"
	case *tg.AuthSentCodeTypeFragmentSMS:
		id, length, said = stepCodeFragment, t.Length, "The code was sent to your Fragment account"
		if u, err := url.Parse(t.URL); err == nil && u.Scheme == "https" && (u.Host == "fragment.com" || strings.HasSuffix(u.Host, ".fragment.com")) {
			where = t.URL
		}
	case *tg.AuthSentCodeTypeSetUpEmailRequired:
		return nil, errEmailRequired
	default: // a flash or missed call: the code is the number that rang, and we never ask for those
		return nil, errCodeUnsupported
	}
	if where != "" {
		said += " (" + where + ")"
	}
	field := bridgev2.LoginInputDataField{
		Type: bridgev2.LoginInputFieldType2FACode, ID: connector.LoginStepIDCode, Name: "Code", Description: said,
	}
	if length > 0 {
		field.MinLength, field.MaxLength = length, length
	}
	step := form(id, field)
	step.Instructions = where
	return step, nil
}

func statusOf(err error) int {
	var re bridgev2.RespError
	if errors.As(err, &re) {
		return re.StatusCode
	}
	return 0
}

// typeOf is Telegram's own name for an error, "" when Telegram did not answer. The connector passes it on in its code.
func typeOf(err error) string {
	if e, ok := tgerr.As(err); ok {
		return e.Type
	}
	var re bridgev2.RespError
	if errors.As(err, &re) {
		if t, ok := strings.CutPrefix(re.ErrCode, "FI.MAU.TELEGRAM."); ok {
			return t
		}
		if re.ErrCode == "M_LIMIT_EXCEEDED" {
			return "FLOOD_WAIT"
		}
	}
	return ""
}

var plainType = regexp.MustCompile(`^[A-Z][A-Z0-9_]{1,60}$`)

// word gives an error the code the page knows it by, for the step it came at.
func (l *login) word(ctx context.Context, err error) error {
	if errors.Is(context.Cause(l.life), connector.ErrLoginTimeout) {
		return as(connector.ErrLoginTimedOut, err)
	}
	if l.life.Err() != nil || errors.Is(ctx.Err(), context.Canceled) {
		return cmp.Or(ctx.Err(), l.life.Err(), err)
	}
	var ours bridgev2.RespError
	if errors.As(err, &ours) && typeOf(err) == "" && ours.ErrCode != "M_UNKNOWN" {
		return err
	}
	form := l.flow == connector.LoginFlowIDPhone && l.at != atYes || l.at == atPassword
	pick := func(onForm, atEnd bridgev2.RespError) error {
		if form {
			return as(onForm, err)
		}
		return as(atEnd, err)
	}
	switch t := typeOf(err); t {
	case "":
	case "API_ID_INVALID", "API_ID_PUBLISHED_FLOOD", "UPDATE_APP_TO_LOGIN":
		return as(errOurs, err)
	case "USER_DEACTIVATED", "USER_DEACTIVATED_BAN":
		return as(errDeactivated, err)
	case "AUTH_KEY_UNREGISTERED", "AUTH_KEY_DUPLICATED", "SESSION_REVOKED", "SESSION_EXPIRED":
		if l.at == atYes {
			return as(errSignedOut, err)
		}
		return as(errStopped, err)
	case "PHONE_NUMBER_INVALID":
		return as(errNumberInvalid, err)
	case "PHONE_NUMBER_BANNED":
		return as(errNumberBanned, err)
	case "PHONE_NUMBER_UNOCCUPIED", "PHONE_NUMBER_APP_SIGNUP_FORBIDDEN", "SIGN_UP_NOT_SUPPORTED":
		return as(errNotRegistered, err)
	case "LOGIN_EMAIL_REQUIRED":
		return as(errEmailRequired, err)
	case "SMS_CODE_CREATE_FAILED", "SEND_CODE_UNAVAILABLE":
		return as(errCodeNotSent, err)
	case "PHONE_CODE_INVALID", "PHONE_CODE_EMPTY":
		return as(errCodeInvalid, err)
	case "PHONE_CODE_EXPIRED", "PHONE_CODE_HASH_EMPTY":
		return as(errCodeExpired, err)
	case "PASSWORD_HASH_INVALID", "INVALID_PASSWORD":
		return as(errPassword, err)
	case "SRP_ID_INVALID", "SRP_PASSWORD_CHANGED":
		return as(errNotChecked, err)
	default:
		e, _ := tgerr.As(err)
		switch {
		case e != nil && e.Code == 420, strings.HasSuffix(t, "_FLOOD"), strings.HasPrefix(t, "FLOOD_"):
			if form && l.at != atPassword {
				return as(errCodeFlood, err)
			}
			return pick(errRateLimitedStays, errRateLimited)
		case strings.HasPrefix(t, "AUTH_TOKEN_"):
			return as(errQRFailed, err)
		case e != nil && e.Code >= 400 && e.Code < 500 && plainType.MatchString(t):
			said := errStopped
			said.ErrCode = "FI.MAU.TELEGRAM." + t
			if form {
				said.StatusCode = http.StatusBadRequest
			}
			return as(said, err)
		}
		return as(errStopped, err)
	}
	switch {
	case errors.Is(err, auth.ErrPhoneCodeInvalid):
		return as(errCodeInvalid, err)
	case errors.Is(err, &auth.SignUpRequired{}):
		return as(errNotRegistered, err)
	case errors.Is(err, auth.ErrPasswordInvalid):
		return as(errPassword, err)
	case errors.Is(err, errLost), errors.Is(err, context.DeadlineExceeded), l.at == atYes && strings.Contains(err.Error(), "failed to connect"):
		return pick(errUnreachableStays, errUnreachable)
	case l.at == atPassword:
		return as(errNotChecked, err)
	}
	return as(errStopped, err)
}

func as(said bridgev2.RespError, err error) error { return fmt.Errorf("%w: %w", said, err) }

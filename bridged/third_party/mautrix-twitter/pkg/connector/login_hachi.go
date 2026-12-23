package connector

// Hachi patch (bridged/third_party/README.md, task:570): a cookie sign-in says with a code of its own
// where it stopped, and only a sign-in that is really over ends.
//   - What X refuses after x.com (the session, a locked or suspended account, too many tries, no account ID, the phone gone)
//     ends the sign-in with its code. Upstream keeps the cookies step for another try, which nobody can answer: the app's
//     sheet has closed, so the page waited for ten minutes.
//   - Everything about the X Chat passcode keeps the step, so the person does not sign in on x.com again, and says which it
//     is; a wrong one also how many tries are left.
//   - A passcode is only registered with X from the step that asks for a new one (LoginStepPINCreate). Upstream registered
//     what was typed to open an existing passcode when the account turned out to have none.

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"maunium.net/go/mautrix/bridgev2"

	"go.mau.fi/mautrix-twitter/pkg/juiceboxgo"
	"go.mau.fi/mautrix-twitter/pkg/twittermeow"
)

// The passcode step is LoginStepJuiceboxPIN for an account that has one, and:
const (
	LoginStepPINCreate = "hachi.twitter.login.passcode_create" // it has none: what is typed becomes it
	LoginStepPINUnread = "hachi.twitter.login.passcode_unread" // whether it has one could not be read

	// loginActionReadAgain, on LoginStepPINUnread, asks X again (bridged's login.Actor).
	loginActionReadAgain = "read-again"
)

// The passcode servers (Juicebox), changed in tests only.
var (
	checkPasscode = CheckJuiceboxRegistration
	openPasscode  = RecoverKeysFromJuicebox
	savePasscode  = RegisterSecretToJuicebox
)

func hachiStays(code, words string) bridgev2.RespError {
	return bridgev2.RespError{ErrCode: code, Err: words, StatusCode: http.StatusBadRequest}
}

var (
	errPasscodeWrong        = hachiStays("HACHI.TWITTER.PASSCODE_WRONG", "Invalid passcode.")
	errPasscodeLastTry      = hachiStays("HACHI.TWITTER.PASSCODE_LAST_TRY", "Invalid passcode. You have 1 guess remaining.")
	errPasscodeLockedBefore = hachiStays("HACHI.TWITTER.PASSCODE_LOCKED_BEFORE", ErrJuiceboxLocked.Err)
	errPasscodeNotChecked   = hachiStays("HACHI.TWITTER.PASSCODE_NOT_CHECKED", "Couldn't check your passcode. Please try again.")
	errPasscodeNotSaved     = hachiStays("HACHI.TWITTER.PASSCODE_NOT_SAVED", "X didn't save the passcode. Please try again.")
	errNotAnswered          = hachiStays("HACHI.TWITTER.NOT_ANSWERED", "X Chat isn't answering. Please try again.")
	errPhoneLeft            = hachiStays("HACHI.TWITTER.PHONE_LEFT", clientHTTPFailureInstructions)
)

// wrongPasscode is the refusal of a passcode with left tries to go (nil: X did not say).
func wrongPasscode(left *uint16) bridgev2.RespError {
	switch {
	case left == nil:
		return errPasscodeWrong
	case *left == 0:
		return ErrJuiceboxLocked
	case *left == 1:
		return errPasscodeLastTry
	}
	e := errPasscodeWrong
	e.Err = fmt.Sprintf("Invalid passcode. You have %d guesses remaining.", *left)
	if *left < 100 { // a record takes no longer number (protocol's loginConstant)
		e.ErrCode = fmt.Sprintf("%s.%d", e.ErrCode, *left)
	}
	return e
}

// ends is err as the end of the sign-in (a 4xx keeps the step for another try).
func ends(err error) error {
	var re bridgev2.RespError
	if !errors.As(err, &re) {
		return err
	}
	re.StatusCode = http.StatusBadGateway
	return fmt.Errorf("%w: %w", re, err)
}

// websiteError is why x.com's session cannot be used.
func websiteError(err error) error {
	if twittermeow.IsClientHTTPError(err) {
		return ends(fmt.Errorf("%w: %w", errPhoneLeft, err))
	}
	return ends(wrapTwitterLoginError(err))
}

// chatError is why X did not answer about X Chat: other when it is none of X's known refusals. The session itself refused
// ends the sign-in, anything else can be tried again.
func chatError(err error, other bridgev2.RespError) error {
	var re bridgev2.RespError
	wrapped := wrapTwitterLoginError(err)
	switch {
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return err
	case twittermeow.IsClientHTTPError(err):
		return fmt.Errorf("%w: %w", errPhoneLeft, err)
	case errors.Is(err, twittermeow.ErrCloudflareChallenge), !errors.As(wrapped, &re):
		return ends(wrapped)
	case re.ErrCode == ErrLoginRateLimited.ErrCode:
		return wrapped
	case re.ErrCode == ErrLoginUnknown.ErrCode:
		return fmt.Errorf("%w: %w", other, err)
	}
	return ends(wrapped)
}

// passcodeError is why a passcode server did not open, or take, the passcode; other when it is none of the known reasons.
func passcodeError(err error, other bridgev2.RespError) error {
	mapped := mapCommonJuiceboxError(err)
	switch {
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return err
	case mapped != nil:
	case errors.Is(err, juiceboxgo.ErrNotRegistered):
		mapped = ErrJuiceboxNotRegistered
	case twittermeow.IsClientHTTPError(err):
		mapped = errPhoneLeft
	default:
		mapped = other
	}
	return fmt.Errorf("%w: %w", mapped, err)
}

// pinStep is the passcode step for what is known of the account.
func (t *TwitterLogin) pinStep() *bridgev2.LoginStep {
	step := makePINStep("", t.needsPINSetup)
	if t.pinUnread {
		step.StepID = LoginStepPINUnread
	}
	return step
}

// pinIs notes whether the account has a passcode, and says that the step on show asks for the other thing.
func (t *TwitterLogin) pinIs(create bool) (otherStep bool) {
	otherStep = create != t.needsPINSetup
	t.needsPINSetup, t.pinUnread = create, false
	return otherStep
}

// Actions and Act are bridged's login.Actor.
func (t *TwitterLogin) Actions() []string {
	if t.pinUnread {
		return []string{loginActionReadAgain}
	}
	return nil
}

func (t *TwitterLogin) Act(ctx context.Context, action string) (*bridgev2.LoginStep, error) {
	if action != loginActionReadAgain || !t.pinUnread || t.client == nil {
		return nil, ErrMissingLoginInput
	}
	defer t.attachLoginHTTPTransportForPIN()()
	if err := t.refreshPINSetupState(ctx, "Still failed to determine PIN setup state"); err != nil {
		return t.pinStep(), chatError(err, errNotAnswered)
	}
	return t.pinStep(), nil
}

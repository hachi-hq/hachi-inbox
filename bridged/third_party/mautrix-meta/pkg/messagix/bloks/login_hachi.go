package bloks

import (
	"context"
	"errors"
	"fmt"
	"regexp"

	"github.com/rs/zerolog"
)

// hachi patch (task #570): what a sign-in screen needs to know of the browser beside its steps. Why a question is asked
// again (AskedAgain) in place of a sentence put before the instructions, and two things the page on show can do that
// upstream does not offer, or offers only on some pages: another way, and a new code.

// AskedAgain is why the step just returned asks the same thing again (Meta's words or ours), or "".
func (b *Browser) AskedAgain() string { return b.askedAgain }

// DialogError is a box of Meta's own (bk.action.dialog.OpenDialog). Its text is Meta's, so it may go through a rule but
// never to a log line or a page of ours (withoutWords).
type DialogError struct{ Message string }

func (e *DialogError) Error() string { return e.Message }

// redactedError says msg and keeps the cause for errors.As.
type redactedError struct {
	msg   string
	cause error
}

func (e *redactedError) Error() string { return e.msg }
func (e *redactedError) Unwrap() error { return e.cause }

// withoutWords is err for a log line and for those outside this package: one that holds Meta's own sentence (a box, a
// refusal's title and message) says only where it came up and what kind it is, and keeps its cause. Any other is as it was.
func withoutWords(err error, state BrowserState) error {
	var (
		redacted *redactedError
		box      *DialogError
		refusal  CheckpointError
		kind     string
	)
	switch {
	case errors.As(err, &redacted):
		return err
	case errors.As(err, &box):
		kind = "dialog"
	case errors.As(err, &refusal):
		kind = "server_rejection"
	default:
		return err
	}
	return &redactedError{fmt.Sprintf("login step %s failed (%s)", state, kind), err}
}

var (
	// wrongCodeText, tooManyText: Meta's sentences about a code, as its boxes say them.
	wrongCodeText = regexp.MustCompile(`(?i)(incorrect|invalid|wrong|expired)( [\w-]+){0,2} code|code( [\w'’-]+){0,6} (incorrect|invalid|wrong|expired|not valid|isn['’]t (right|valid|correct)|doesn['’]t match|didn['’]t match|didn['’]t work)|re-?enter|check the( [\w-]+){0,2} code`)
	tooManyText   = regexp.MustCompile(`(?i)try again later|wait a few|a few minutes|too many|temporarily (blocked|limited|restricted|locked)|limit how often`)
)

// SaysWrongCode: a sentence of Meta's says that the code typed is not right.
func SaysWrongCode(text string) bool { return wrongCodeText.MatchString(text) }

// SaysTooMany: a sentence of Meta's asks to wait.
func SaysTooMany(text string) bool { return tooManyText.MatchString(text) }

// codeRefused: Meta answered a code with a box about the code (or about too many tries). The page is still there, so the
// code is asked for again; upstream ended the whole sign-in.
func (b *Browser) codeRefused(err error) bool {
	var dialog *DialogError
	if !errors.As(err, &dialog) || (!SaysWrongCode(dialog.Message) && !SaysTooMany(dialog.Message)) {
		return false
	}
	b.LastError = dialog.Message
	return true
}

func (b *Browser) labelled(labels ...string) *BloksTreeComponent {
	if b.CurrentPage == nil {
		return nil
	}
	for _, label := range labels {
		if btn := b.CurrentPage.FindDescendant(FilterByAttribute("bk.data.TextSpan", "text", label)).FindContainingButton(); btn != nil {
			return btn
		}
	}
	return nil
}

func (b *Browser) atCode() bool {
	switch b.State {
	case StateCodeEntryPage, StateAuthenticationCodePage, StateSMSPage, StateSMSPageAfterSend, StateWhatsAppPage, StateWhatsAppPageAfterSend:
		return true
	}
	return false
}

// canGoBackToPicker: the list of ways was the page before this one.
func (b *Browser) canGoBackToPicker() bool {
	return b.PreviousPage != nil && b.PreviousPageState == StateChooseMFAPage
}

func (b *Browser) canLeaveWay() bool {
	switch b.State {
	case StateBackupCodePage, StateTOTPPage, StateAFADPage, StateAFADPageWaiting:
	default:
		if !b.atCode() {
			return false
		}
	}
	return b.labelled(authCodeActionAnother) != nil || b.canGoBackToPicker()
}

// CanTryAnotherWay: the person can go from this code or approval to another way to confirm.
func (b *Browser) CanTryAnotherWay() bool { return !b.onlyWay && b.canLeaveWay() }

var resendLabels = []string{authCodeActionResend, "Get new code", "Resend code", "Send new code", "Send a new code", "Send code again"}

// CanResend: a new code or notification can be asked for: by the page's own button, or by picking the same way again.
func (b *Browser) CanResend() bool {
	return (b.atCode() && b.labelled(resendLabels...) != nil) || b.canLeaveWay()
}

// TryAnotherWay leaves this code or approval page: by its "Try another way", else back to the list before it (as the
// app's back button does). The next DoLoginStep says what comes.
func (b *Browser) TryAnotherWay(ctx context.Context) error {
	if !b.canLeaveWay() {
		return errors.New("no other way on this page")
	}
	if btn := b.labelled(authCodeActionAnother); btn != nil {
		pages, state := b.PageTransitionCount, b.State
		err := btn.TapButton(ctx, b.CurrentPage.Interpreter)
		if err == nil && (b.PageTransitionCount != pages || b.State != state) {
			b.leftWay()
			return nil
		} else if !b.canGoBackToPicker() {
			return errors.Join(errors.New("the page did not go to another way"), err)
		}
	}
	b.CurrentPage, b.State = b.PreviousPage, b.PreviousPageState
	b.PreviousPage, b.PreviousPageState = nil, StateUnknown
	b.leftWay()
	return nil
}

func (b *Browser) leftWay() {
	b.LastError, b.MFACanGoBack, b.AuthCodeEntryChosen = "", false, false
	b.AFADInterval, b.AFADCallback = 0, nil
}

// ResendCode presses the page's own button for a new code. pressed is false when it has none: then the same way has to be
// picked again (TryAnotherWay). An error: Meta did not confirm it, and the page is still there.
func (b *Browser) ResendCode(ctx context.Context) (pressed bool, err error) {
	if !b.atCode() {
		return false, nil
	}
	btn := b.labelled(resendLabels...)
	if btn == nil {
		return false, nil
	}
	calls, pages, state := b.ActionRPCCount, b.PageTransitionCount, b.State
	err = btn.TapButton(ctx, b.CurrentPage.Interpreter)
	b.LastError = ""
	if b.State != state || b.PageTransitionCount != pages {
		return true, nil // a page or a box of Meta's: the next DoLoginStep shows it
	}
	if err != nil || b.ActionRPCCount == calls {
		zerolog.Ctx(ctx).Warn().Bool("asked", b.ActionRPCCount != calls).Msg("Resend code request did not complete")
		return true, errors.New("the new code was not confirmed")
	}
	b.AuthCodeEntryChosen = b.State == StateAuthenticationCodePage
	return true, nil
}

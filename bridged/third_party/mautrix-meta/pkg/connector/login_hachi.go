package connector

import (
	"context"

	"maunium.net/go/mautrix/bridgev2"

	"go.mau.fi/mautrix-meta/pkg/messagix/bloks"
)

// hachi patch (task #570): what internal/networks/messenger needs of the native sign-in beside its steps.

// Browser is the browser of the sign-in in progress, or nil.
func (m *MetaNativeLogin) Browser() *bloks.Browser {
	if m.SavedClient == nil || m.SavedClient.MessengerLite == nil {
		return nil
	}
	return m.SavedClient.MessengerLite.LoginBrowser()
}

// SignedIn: Facebook said yes, only the account and its inbox are still to be loaded. An empty submit then loads them
// (again).
func (m *MetaNativeLogin) SignedIn() bool {
	b := m.Browser()
	return b != nil && b.State == bloks.StateSuccess && m.historyComplete == nil
}

// Continue shows where the browser is now, after something was done in it directly.
func (m *MetaNativeLogin) Continue(ctx context.Context) (*bridgev2.LoginStep, error) {
	return m.proceed(ctx, map[string]string{})
}

// StartOver forgets the last try: the next username and password go to a fresh login page.
func (m *MetaNativeLogin) StartOver(context.Context) error {
	if m.SavedClient != nil {
		m.SavedClient.MessengerLite.ForgetLoginBrowser()
	}
	return nil
}

type loginNameKey struct{}

// WithLoginName gives a sign-in the name that was typed, to be kept with the account (never the password).
func WithLoginName(ctx context.Context, name string) context.Context {
	return context.WithValue(ctx, loginNameKey{}, name)
}

func loginNameOf(ctx context.Context) string {
	name, _ := ctx.Value(loginNameKey{}).(string)
	return name
}

// PINProblem is why the history PIN is asked for again, or "" the first time.
type PINProblem string

const (
	PINUnread        PINProblem = "unread"         // the backup could not be read yet, no PIN was typed
	PINWrong         PINProblem = "wrong"          // PINTriesLeft says how many are left
	PINLocked        PINProblem = "locked"         // no tries left
	PINNotChecked    PINProblem = "not-checked"    // it never went to Messenger
	PINRestoreFailed PINProblem = "restore-failed" // it may be right
	PINUnconfirmed   PINProblem = "unconfirmed"    // Messenger did not confirm this device; another PIN changes nothing
	PINNotSaved      PINProblem = "not-saved"      // it was right; an empty submit saves again
)

// PINProblem is the last answer's, with the tries left when it is PINWrong.
func (m *MessengerHistoryLogin) PINProblem() (PINProblem, int) { return m.pinProblem, m.pinTriesLeft }

// AtPIN: the account is here, only its history PIN is asked for.
func (m *MessengerHistoryLogin) AtPIN() bool { return m.historyComplete != nil }

// historyPINProblem is the PIN step with why it is asked again.
func (m *MessengerHistoryLogin) historyPINProblem(problem PINProblem, message string) *bridgev2.LoginStep {
	m.pinProblem = problem
	return historyPINStep(message)
}

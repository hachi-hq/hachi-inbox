package connector

// Hachi patch (task:570): Hachi runs the password sign-in itself, on linkedingo's exported client
// (bridged/internal/networks/linkedin/login.go); making the account is still this connector's.

import (
	"context"

	"maunium.net/go/mautrix/bridgev2"

	"go.mau.fi/mautrix-linkedin/pkg/linkedingo"
)

// CompletePasswordLogin makes the account of a session a password sign-in ended with, as PasswordLogin does. signInName
// is what the person typed as their email or phone number (UserLoginMetadata.SignInName).
func (lc *LinkedInConnector) CompletePasswordLogin(ctx context.Context, user *bridgev2.User, session *linkedingo.PasswordLoginSession, signInName string) (*bridgev2.LoginStep, error) {
	if session == nil || session.Cookies == nil {
		return nil, ErrLoginUnknown
	}
	return lc.completeLinkedInLogin(ctx, user, session.Cookies, "", "", session.BrowserHeaders, signInName)
}

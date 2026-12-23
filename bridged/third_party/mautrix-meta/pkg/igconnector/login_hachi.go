package igconnector

import (
	"context"
	"errors"

	"maunium.net/go/mautrix/bridgev2"

	"go.mau.fi/mautrix-meta/pkg/messagix/bloks"
	"go.mau.fi/mautrix-meta/pkg/messagix/loginerrors"
)

// hachi patch (task #570): what internal/networks/instagram needs of the native sign-in beside its steps.

// keepsCAALogin: errors after which the page in the browser is still good, so the person can go another way (the approval
// ran out or was refused; no text message can be sent). Upstream threw the whole sign-in away.
func keepsCAALogin(err error) bool {
	var re bridgev2.RespError
	return errors.As(err, &re) && (re.ErrCode == loginerrors.AFADStopped.ErrCode || re.ErrCode == loginerrors.NoSMSAvailable.ErrCode)
}

// Browser is the browser of the sign-in in progress, or nil.
func (m *MetaNativeLogin) Browser() *bloks.Browser {
	if m.client == nil || m.caaIdentifier == "" {
		return nil
	}
	return m.client.InstagramCAABrowser()
}

// SignedIn: Instagram said yes, only the inbox is still to be loaded. An empty submit then loads it (again).
func (m *MetaNativeLogin) SignedIn() bool {
	return m.nativeLogin && m.client != nil && m.caaIdentifier == "" && m.client.GetInstagramNativeSession() != nil
}

// Failure is what the last failed step really was (its text can hold Instagram's own words: never log or show it).
func (m *MetaNativeLogin) Failure() error { return m.failure }

// StartOver forgets the last try: the next username and password start a new one.
func (m *MetaNativeLogin) StartOver(ctx context.Context) error {
	_, err := m.start(ctx, "")
	return err
}

// Continue shows where the browser is now, after something was done in it directly.
func (m *MetaNativeLogin) Continue(ctx context.Context) (*bridgev2.LoginStep, error) {
	if m.client == nil || m.caaIdentifier == "" {
		return nil, bridgev2.ErrLoginStepCancelled
	}
	return m.continueCAAFallback(ctx, map[string]string{})
}

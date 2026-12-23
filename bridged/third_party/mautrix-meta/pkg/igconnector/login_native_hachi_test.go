package igconnector

// HAC-256 (task #554): what the login says when switching to the chosen Instagram profile does not go through.
// The errors are shaped as instameow returns them (pkg/instameow/login_account_manager_hachi_test.go runs the
// switch itself against a synthetic Instagram).

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/rs/zerolog"
	"maunium.net/go/mautrix/bridgev2"

	"go.mau.fi/mautrix-meta/pkg/instameow"
	"go.mau.fi/mautrix-meta/pkg/messagix/cookies"
	"go.mau.fi/mautrix-meta/pkg/messagix/httpclient"
	"go.mau.fi/mautrix-meta/pkg/messagix/loginerrors"
	"go.mau.fi/mautrix-meta/pkg/messagix/types"
)

func TestInstagramSecurityCheckSaysToFinishItInInstagram(t *testing.T) {
	switchErr := func(kind error) error {
		return fmt.Errorf("failed to switch Instagram Account Manager profile: Instagram asked for a security check: %w (HTTP 400)", kind)
	}
	for _, tc := range []struct {
		name string
		err  error
		code string
	}{
		{"challenge (the answer seen on 2026-12-21)", switchErr(httpclient.ErrChallengeRequired), "FI.MAU.META_UNSUPPORTED_WEB_CHECKPOINT"},
		{"checkpoint", switchErr(httpclient.ErrCheckpointRequired), "FI.MAU.META_UNSUPPORTED_WEB_CHECKPOINT"},
		{"consent", switchErr(httpclient.ErrConsentRequired), loginerrors.Consent.ErrCode},
		{"a challenge redirect", fmt.Errorf("x: %w", httpclient.RedirectedError{Type: httpclient.ErrChallengeRequired, URL: "https://www.instagram.com/challenge/synthetic/"}), "FI.MAU.META_UNSUPPORTED_WEB_CHECKPOINT"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var re bridgev2.RespError
			if err := instagramSecurityCheckError(tc.err); !errors.As(err, &re) {
				t.Fatalf("not a login error: %v", err)
			} else if re.ErrCode != tc.code {
				t.Errorf("code %s, want %s", re.ErrCode, tc.code)
			} else if re.ErrCode == errCAAFlowFailed.ErrCode || strings.Contains(re.Err, "synthetic") {
				t.Errorf("wrong error: %+v", re)
			}
			if _, restart := instagramAccountManagerRestart(tc.err); restart {
				t.Error("a security check sends the person back to the password step")
			}
		})
	}
	for _, err := range []error{
		errors.New("failed to switch Instagram Account Manager profile: Instagram returned HTTP 500"),
		fmt.Errorf("%w: app login returned the wrong profile", instameow.ErrInstagramAccountManagerSwitchFailed),
		fmt.Errorf("%w 400", httpclient.ErrUnexpectedError),
	} {
		if got := instagramSecurityCheckError(err); got != nil {
			t.Errorf("%v is not a security check, got %v", err, got)
		}
	}
}

func TestInstagramAccountManagerRestart(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want string
	}{
		{fmt.Errorf("%w: app login returned the wrong profile", instameow.ErrInstagramAccountManagerSwitchFailed), "Instagram didn't switch to that profile."},
		{fmt.Errorf("%w: web login returned the wrong profile", instameow.ErrInstagramAccountManagerSwitchFailed), "Instagram didn't switch to that profile."},
		{instameow.ErrInstagramAccountManagerTwoFactorRequired, "That profile uses two-factor authentication."},
	} {
		instructions, ok := instagramAccountManagerRestart(tc.err)
		if !ok || !strings.HasPrefix(instructions, tc.want) || !strings.Contains(instructions, "its own username and password") {
			t.Errorf("%v: %q, %v", tc.err, instructions, ok)
		}
		if strings.Contains(instructions, "Beeper") {
			t.Errorf("%q names Beeper", instructions)
		}
	}
	if _, ok := instagramAccountManagerRestart(errors.New("invalid Instagram Account Manager profile selection")); ok {
		t.Error("an unknown profile name restarts the login")
	}
}

// The order of continueCAAFallback's answers: a profile switch's security check (the production answer, HAC-256)
// must not fall through to the generic "Try again", which sends the person back to the password step.
func TestCAAFallbackFailureOrder(t *testing.T) {
	securityCheck := fmt.Errorf("failed to switch Instagram Account Manager profile: Instagram asked for a security check: %w (HTTP 400)", httpclient.ErrChallengeRequired)
	clientHTTP := errors.New("error from client: synthetic")
	for _, tc := range []struct {
		name            string
		err             error
		webSessionReady bool
		restart         string
		failure         error
		logged          string
	}{
		{name: "profile switch security check", err: securityCheck, failure: errInstagramWebCheckpointUnsupported, logged: `"check":"challenge"`},
		{name: "checkpoint", err: fmt.Errorf("x: %w", httpclient.ErrCheckpointRequired), failure: errInstagramWebCheckpointUnsupported, logged: `"check":"checkpoint"`},
		{name: "consent redirect, logged without its URL", err: fmt.Errorf("x: %w", httpclient.RedirectedError{Type: httpclient.ErrConsentRequired, URL: "https://www.instagram.com/consent/synthetic/"}), failure: loginerrors.Consent, logged: `"check":"consent"`},
		{name: "a security check before a failed request", err: fmt.Errorf("%w: %w", httpclient.ErrChallengeRequired, httpclient.ErrRequestFailed), failure: errInstagramWebCheckpointUnsupported, logged: `"check":"challenge"`},
		{name: "wrong profile restarts", err: fmt.Errorf("%w: app login returned the wrong profile", instameow.ErrInstagramAccountManagerSwitchFailed), restart: "Instagram didn't switch to that profile."},
		{name: "a login error stays as it is", err: fmt.Errorf("x: %w", errInstagramRiskyContactPoint), failure: errInstagramRiskyContactPoint},
		{name: "rate limit first", err: fmt.Errorf("%w: %w", httpclient.ErrRateLimited, httpclient.ErrChallengeRequired), failure: loginerrors.RateLimited},
		{name: "client HTTP before the web session", err: clientHTTP, restart: "The request did not complete on this device."},
		{name: "client HTTP after the web session", err: clientHTTP, webSessionReady: true, failure: errCAAClientHTTPFailed},
		{name: "unsafe account step", err: instameow.ErrInstagramCAAUnsafeAccountStep, failure: errInstagramCAAUnsupportedStep},
		{name: "failed request", err: fmt.Errorf("x: %w", httpclient.ErrRequestFailed), failure: errCAARequestFailed},
		{name: "anything else", err: fmt.Errorf("%w 400", httpclient.ErrUnexpectedError), failure: errCAAFlowFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var logs strings.Builder
			log := zerolog.New(&logs)
			restart, failure := caaFallbackFailure(context.Background(), &log, tc.err, tc.webSessionReady)
			if tc.restart != "" {
				if failure != nil || !strings.HasPrefix(restart, tc.restart) {
					t.Fatalf("got restart %q, failure %v; want restart %q", restart, failure, tc.restart)
				}
				return
			}
			if restart != "" || !errors.Is(failure, tc.failure) {
				t.Fatalf("got restart %q, failure %v; want %v", restart, failure, tc.failure)
			}
			if got := isInstagramSecurityCheckError(failure); got != (tc.logged != "") {
				t.Errorf("security check: %v", got)
			}
			if !strings.Contains(logs.String(), tc.logged) || strings.Contains(logs.String(), "synthetic") {
				t.Errorf("log %q, want %s", logs.String(), tc.logged)
			}
		})
	}
}

// Where the sign-in stays open after a security check (a Mac window), choosing again gets the password form; it
// says to finish the check in Instagram first, until another answer, a password or a new login.
func TestPasswordFormAfterASecurityCheck(t *testing.T) {
	ctx := context.Background()
	newClient := func() *instameow.Client {
		return instameow.NewClient(instameow.ClientParams{Cookies: &cookies.Cookies{Platform: types.Instagram}, Log: zerolog.Nop()})
	}
	choose := func(m *MetaNativeLogin) string {
		t.Helper()
		step, err := m.SubmitUserInput(ctx, map[string]string{"account": "synthetic_b"})
		if err != nil || step.StepID != LoginStepIDCredentials {
			t.Fatalf("got %+v, %v", step, err)
		}
		return step.Instructions
	}
	m := &MetaNativeLogin{User: &bridgev2.User{Log: zerolog.Nop()}, client: newClient(), nativeLogin: true}
	securityCheck := fmt.Errorf("failed to switch Instagram Account Manager profile: Instagram asked for a security check: %w (HTTP 400)", httpclient.ErrChallengeRequired)
	if _, err := m.caaFailed(ctx, securityCheck); !errors.Is(err, errInstagramWebCheckpointUnsupported) {
		t.Fatalf("got %v", err)
	}
	if got := choose(m); got != instagramSecurityCheckInstructions {
		t.Errorf("after a security check: %q", got)
	}
	if _, err := m.caaFailed(ctx, fmt.Errorf("%w 400", httpclient.ErrUnexpectedError)); !errors.Is(err, errCAAFlowFailed) {
		t.Fatalf("got %v", err)
	}
	if got := choose(m); got != "Enter both your Instagram email or username and password." {
		t.Errorf("after another failure: %q", got)
	}
	m.securityCheckFirst = true
	m.Cancel()
	m.client = newClient()
	if got := choose(m); got != "Enter both your Instagram email or username and password." {
		t.Errorf("after cancelling: %q", got)
	}
}

// Task #570: after a refused approval or a text that can't be sent the page in the browser is still good; every other
// failure still clears the sign-in, and says to the caller what it was.
func TestKeepsCAALogin(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want bool
	}{
		{fmt.Errorf("AFAD callback: %w", loginerrors.AFADStopped), true},
		{loginerrors.WithMessage(loginerrors.NoSMSAvailable, "Instagram's own words"), true},
		{loginerrors.RateLimited, false},
		{errors.New("synthetic"), false},
	} {
		if got := keepsCAALogin(tc.err); got != tc.want {
			t.Errorf("%v: %v", tc.err, got)
		}
	}
	m := &MetaNativeLogin{}
	if m.Browser() != nil || m.SignedIn() || m.Failure() != nil {
		t.Fatal("a sign-in that has not begun")
	}
}

package instameow

// HAC-256 (task #554): on 2026-12-21 Instagram answered every profile choice of one sign-in with HTTP 400
// checkpoint_challenge_required, and the login showed a generic "Try again" and went back to the password step.
// These tests run the Account Manager's profile switch against a synthetic Instagram with two profiles on one
// login: no network, no real account, no Instagram words or challenge URL in what the login keeps.

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/rs/zerolog"

	"go.mau.fi/mautrix-meta/pkg/messagix/bloks"
	"go.mau.fi/mautrix-meta/pkg/messagix/cookies"
	"go.mau.fi/mautrix-meta/pkg/messagix/httpclient"
	"go.mau.fi/mautrix-meta/pkg/messagix/types"
)

type syntheticProfile struct{ id, username string }

var (
	profileA = syntheticProfile{"1001", "synthetic_a"} // the profile the password signed in to
	profileB = syntheticProfile{"2002", "synthetic_b"} // the other profile on the same login
	profileC = syntheticProfile{"3003", "synthetic_c"} // neither: what a wrong answer is about
)

// The secret part of the synthetic challenge: it must never reach an error.
const syntheticChallengeToken = "synthetic-challenge-token"

// The body Instagram sent (shape only): a challenge with its URL, its own words and the error type.
var challengeBody = fmt.Sprintf(`{"message":"challenge_required","challenge":{"url":"https://i.instagram.com/challenge/%[1]s/","api_path":"/challenge/%[1]s/","lock":true,"native_flow":true},"status":"fail","error_type":"checkpoint_challenge_required"}`, syntheticChallengeToken)
var checkpointBody = fmt.Sprintf(`{"message":"checkpoint_required","checkpoint_url":"https://i.instagram.com/challenge/%[1]s/","lock":true,"status":"fail","error_type":"checkpoint_challenge_required"}`, syntheticChallengeToken)

// fakeInstagram answers the Account Manager's requests. appSwitch and webSwitch say how each half of the switch goes:
// "ok", "wrong" (a profile other than the chosen one), "challenge" or "checkpoint". inboxChallengeFor: that profile's
// inbox page is a redirect to a security check.
type fakeInstagram struct {
	t                 *testing.T
	appSwitch         string
	webSwitch         string
	inboxChallengeFor string
	lock              sync.Mutex
	webProfile        syntheticProfile
	requests          []string
}

func (f *fakeInstagram) RoundTrip(req *http.Request) (*http.Response, error) {
	f.lock.Lock()
	defer f.lock.Unlock()
	where := req.URL.Host + req.URL.Path
	f.requests = append(f.requests, req.Method+" "+where)
	switch where {
	case "i.instagram.com/api/v1/fxcal/get_sso_accounts/":
		return reply(req, http.StatusOK, fmt.Sprintf(`{"result":[{"token":{"account_type":"Instagram"},"connected_accounts":[{"is_sso_enabled":true,"user_fbid":"9%[1]s","user":{"pk":%[1]s,"username":%[2]q}}]}],"status":"ok"}`, profileB.id, profileB.username), nil), nil
	case "i.instagram.com/api/v1/fxcal/sso_login/":
		switch f.appSwitch {
		case "ok":
			return appLogin(req, profileB), nil
		case "wrong":
			return appLogin(req, profileC), nil
		case "challenge":
			return reply(req, http.StatusBadRequest, challengeBody, nil), nil
		case "checkpoint":
			return reply(req, http.StatusBadRequest, checkpointBody, nil), nil
		}
	case "www.instagram.com/api/v1/web/fxcal/ig_sso_login/":
		switch f.webSwitch {
		case "ok":
			if err := req.ParseForm(); err != nil {
				f.t.Errorf("web switch form: %v", err)
			}
			to, ok := map[string]syntheticProfile{profileA.username: profileA, profileB.username: profileB}[req.PostForm.Get("igUsername")]
			if !ok {
				f.t.Errorf("web switch to an unknown profile %q", req.PostForm.Get("igUsername"))
			}
			f.webProfile = to
			return reply(req, http.StatusOK, `{"authenticated":true,"status":"ok"}`, http.Header{"Set-Cookie": {
				"sessionid=" + to.id + "%3Asynthetic-web; Path=/; Secure", "ds_user_id=" + to.id + "; Path=/; Secure",
			}}), nil
		case "wrong":
			return reply(req, http.StatusOK, `{"authenticated":true,"status":"ok"}`, nil), nil
		case "challenge":
			return reply(req, http.StatusBadRequest, challengeBody, nil), nil
		}
	case "www.instagram.com/api/v1/web/fxcal/ig_sso_users/":
		return reply(req, http.StatusOK, fmt.Sprintf(`{"igAccounts":[{"username":%q},{"username":%q}],"status":"ok"}`, profileA.username, profileB.username), nil), nil
	case "www.instagram.com/direct/inbox/":
		if f.inboxChallengeFor != "" && f.inboxChallengeFor == f.webProfile.username {
			return reply(req, http.StatusFound, ``, http.Header{"Location": {"https://www.instagram.com/challenge/" + syntheticChallengeToken + "/"}}), nil
		}
		// The inbox page, only as much of it as says whose it is.
		page := fmt.Sprintf(`<html><body><script type="application/json">{"require":[["ScheduledServerJS","handle",null,[{"__bbox":{"define":[["PolarisViewer",[],{"data":{"username":%q},"id":%q},101]]}}]]]}</script></body></html>`, f.webProfile.username, f.webProfile.id)
		return reply(req, http.StatusOK, page, http.Header{"Content-Type": {"text/html"}}), nil
	}
	f.t.Errorf("unexpected request to the synthetic Instagram: %s %s", req.Method, where)
	return reply(req, http.StatusNotFound, `{}`, nil), nil
}

func (f *fakeInstagram) sent() []string {
	f.lock.Lock()
	defer f.lock.Unlock()
	return append([]string(nil), f.requests...)
}

func reply(req *http.Request, status int, body string, header http.Header) *http.Response {
	if header == nil {
		header = http.Header{}
	}
	if header.Get("Content-Type") == "" {
		header.Set("Content-Type", "application/json")
	}
	return &http.Response{StatusCode: status, Status: fmt.Sprintf("%d %s", status, http.StatusText(status)), Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1, Header: header, Body: io.NopCloser(strings.NewReader(body)), Request: req}
}

// appLogin is the app's answer to a profile switch that worked: that profile's authorization and user.
func appLogin(req *http.Request, to syntheticProfile) *http.Response {
	auth, _ := json.Marshal(map[string]string{"ds_user_id": to.id, "sessionid": to.id + "%3Asynthetic-app"})
	header := http.Header{
		"Ig-Set-Authorization":   {"Bearer IGT:2:" + base64.StdEncoding.EncodeToString(auth)},
		"Ig-Set-Ig-U-Ds-User-Id": {to.id},
	}
	return reply(req, http.StatusOK, fmt.Sprintf(`{"logged_in_user":{"pk":%s,"username":%q},"status":"ok"}`, to.id, to.username), header)
}

// signedInToA is a client after the password and the email code: the app and the web session on profile A,
// the Account Manager not asked yet.
func signedInToA(t *testing.T, appSwitch, webSwitch string) (*Client, *fakeInstagram) {
	t.Helper()
	fake := &fakeInstagram{t: t, appSwitch: appSwitch, webSwitch: webSwitch, webProfile: profileA}
	jar := &cookies.Cookies{Platform: types.Instagram}
	jar.UpdateValues(map[cookies.MetaCookieName]string{
		cookies.IGCookieSessionID: profileA.id + "%3Asynthetic",
		cookies.IGCookieDSUserID:  profileA.id,
		cookies.IGCookieCSRFToken: "synthetic-csrf",
		cookies.IGCookieMachineID: "synthetic-mid",
	})
	c := NewClient(ClientParams{Cookies: jar, Log: zerolog.Nop()})
	c.http.SetTransportOverride(fake)
	c.SetInstagramNativeSession(&types.InstagramNativeSession{Authorization: "Bearer IGT:2:synthetic-a", UserID: profileA.id, Username: profileA.username})
	c.caaLogin = &instagramCAALoginState{
		Browser: &bloks.Browser{State: bloks.StateSuccess},
		Mobile: &mobileLoginState{
			PhoneID: "synthetic-phone", DeviceID: "synthetic-device", AdvertisingID: "synthetic-adid",
			AndroidDeviceID: "android-synthetic", CSRFToken: "synthetic-csrf", MachineID: "synthetic-mid",
		},
		Complete: true,
	}
	return c, fake
}

// chooseProfile asks for the profile list, checks it offers both profiles, then picks one.
func chooseProfile(t *testing.T, c *Client, username string) error {
	t.Helper()
	ctx := context.Background()
	step, err := c.DoInstagramCAALoginSteps(ctx, map[string]string{})
	if err != nil {
		t.Fatalf("listing the profiles failed: %v", err)
	} else if step == nil || step.UserInputParams == nil || len(step.UserInputParams.Fields) != 1 {
		t.Fatalf("no profile choice: %+v", step)
	}
	if got := step.UserInputParams.Fields[0].Options; strings.Join(got, ",") != profileA.username+","+profileB.username {
		t.Fatalf("profile choice offers %v", got)
	}
	step, err = c.DoInstagramCAALoginSteps(ctx, map[string]string{instagramAccountManagerField: username})
	if step != nil {
		t.Fatalf("choosing a profile asked again: %+v", step)
	}
	return err
}

func assertNoProviderDetails(t *testing.T, err error) {
	t.Helper()
	for _, leak := range []string{syntheticChallengeToken, "/challenge/", "challenge_required", "checkpoint_required", "checkpoint_challenge_required"} {
		if strings.Contains(err.Error(), leak) {
			t.Errorf("the error keeps Instagram's details (%q): %v", leak, err)
		}
	}
}

func assertNoChallengeFollowed(t *testing.T, fake *fakeInstagram) {
	t.Helper()
	for _, request := range fake.sent() {
		if strings.Contains(request, "/challenge/") || strings.Contains(request, "/checkpoint/") {
			t.Errorf("the login went to the challenge itself: %s", request)
		}
	}
}

func TestAccountManagerSwitchesToTheChosenProfile(t *testing.T) {
	c, fake := signedInToA(t, "ok", "ok")
	if err := chooseProfile(t, c, profileB.username); err != nil {
		t.Fatalf("switch failed: %v", err)
	}
	if session := c.GetInstagramNativeSession(); session == nil || session.UserID != profileB.id || session.Username != profileB.username {
		t.Errorf("the app session is not profile B: %+v", session)
	}
	if got := c.configs.BrowserConfigTable.PolarisViewer.GetUsername(); got != profileB.username {
		t.Errorf("the web session is on %q", got)
	}
	if got := c.cookies.Get(cookies.IGCookieDSUserID); got != profileB.id {
		t.Errorf("ds_user_id is %q", got)
	}
	if !c.caaLogin.AccountManagerComplete {
		t.Error("the profile choice is not done")
	}
	if got := strings.Join(fake.sent(), "\n"); !strings.Contains(got, "fxcal/sso_login/") || !strings.Contains(got, "fxcal/ig_sso_login/") {
		t.Errorf("both halves of the switch were not made:\n%s", got)
	}
}

func TestAccountManagerKeepsTheCurrentProfileWithoutASwitch(t *testing.T) {
	c, fake := signedInToA(t, "challenge", "challenge")
	if err := chooseProfile(t, c, profileA.username); err != nil {
		t.Fatalf("keeping the current profile failed: %v", err)
	}
	for _, request := range fake.sent() {
		if strings.Contains(request, "sso_login") {
			t.Errorf("a switch was made for the current profile: %s", request)
		}
	}
	if session := c.GetInstagramNativeSession(); session.UserID != profileA.id {
		t.Errorf("the app session moved to %s", session.UserID)
	}
}

func TestAccountManagerWrongProfileIsNotConnected(t *testing.T) {
	for _, tc := range []struct{ name, app, web string }{
		{"the app switch answers with another profile", "wrong", "ok"},
		{"the web switch stays on the first profile", "ok", "wrong"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := signedInToA(t, tc.app, tc.web)
			err := chooseProfile(t, c, profileB.username)
			if !errors.Is(err, ErrInstagramAccountManagerSwitchFailed) {
				t.Fatalf("want the switch-failed error, got %v", err)
			}
			if errors.Is(err, httpclient.ErrChallengeRequired) || errors.Is(err, httpclient.ErrCheckpointRequired) {
				t.Errorf("a wrong profile is not a security check: %v", err)
			}
			if c.caaLogin.AccountManagerComplete {
				t.Error("the profile choice was marked done")
			}
		})
	}
}

func TestAccountManagerSecurityCheckStaysTyped(t *testing.T) {
	for _, tc := range []struct {
		name, app, web string
		want           error
	}{
		// The answer seen on 2026-12-21: HTTP 400 checkpoint_challenge_required on the app's switch.
		{"the app switch gets a challenge", "challenge", "ok", httpclient.ErrChallengeRequired},
		{"the app switch gets a checkpoint", "checkpoint", "ok", httpclient.ErrCheckpointRequired},
		{"the web switch gets a challenge", "ok", "challenge", httpclient.ErrChallengeRequired},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, fake := signedInToA(t, tc.app, tc.web)
			err := chooseProfile(t, c, profileB.username)
			if !errors.Is(err, tc.want) {
				t.Fatalf("want %v, got %v", tc.want, err)
			}
			if errors.Is(err, ErrInstagramAccountManagerSwitchFailed) {
				t.Errorf("a security check is not a failed switch: %v", err)
			}
			if _, handoff := InstagramWebRedirectChallengeURL(err); handoff {
				t.Errorf("the security check carries a challenge URL: %v", err)
			}
			assertNoProviderDetails(t, err)
			assertNoChallengeFollowed(t, fake)
			if c.caaLogin.AccountManagerComplete {
				t.Error("the profile choice was marked done")
			}
		})
	}
}

// The web login's Account Manager (DoInstagramWebAccountManagerSteps), from its profile list on.
func TestWebAccountManagerSwitch(t *testing.T) {
	for _, tc := range []struct {
		name, web string
		want      error
	}{
		{"the chosen profile", "ok", nil},
		{"the wrong profile", "wrong", ErrInstagramAccountManagerSwitchFailed},
		{"a security check", "challenge", httpclient.ErrChallengeRequired},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, fake := signedInToA(t, "", tc.web)
			c.webAccountManager = &instagramWebAccountManagerState{
				Accounts:  []instagramAccountManagerAccount{{Username: profileA.username}, {Username: profileB.username}},
				CSRFToken: "synthetic-csrf",
			}
			step, err := c.DoInstagramWebAccountManagerSteps(context.Background(), map[string]string{instagramAccountManagerField: profileB.username})
			if step != nil {
				t.Fatalf("choosing a profile asked again: %+v", step)
			}
			if tc.want == nil {
				if err != nil || !c.webAccountManager.Complete || c.configs.BrowserConfigTable.PolarisViewer.GetUsername() != profileB.username {
					t.Fatalf("switch failed: %v", err)
				}
				return
			}
			if !errors.Is(err, tc.want) {
				t.Fatalf("want %v, got %v", tc.want, err)
			}
			if c.webAccountManager.Complete {
				t.Error("the profile choice was marked done")
			}
			if got := c.cookies.Get(cookies.IGCookieDSUserID); got != profileA.id {
				t.Errorf("after the failed switch the web session is user %s, not profile A's", got)
			}
			if tc.want == httpclient.ErrChallengeRequired {
				if errors.Is(err, ErrInstagramAccountManagerSwitchFailed) {
					t.Errorf("a security check is not a failed switch: %v", err)
				}
				if _, handoff := InstagramWebRedirectChallengeURL(err); handoff {
					t.Errorf("the security check carries a challenge URL: %v", err)
				}
				assertNoProviderDetails(t, err)
				assertNoChallengeFollowed(t, fake)
			}
		})
	}
}

func TestAccountManagerRequestErrorKinds(t *testing.T) {
	failed := &http.Response{StatusCode: http.StatusBadRequest}
	requestErr := fmt.Errorf("%w %d", httpclient.ErrUnexpectedError, http.StatusBadRequest)
	for _, tc := range []struct {
		name, body string
		want       error
	}{
		{"challenge", challengeBody, httpclient.ErrChallengeRequired},
		{"checkpoint", checkpointBody, httpclient.ErrCheckpointRequired},
		{"only the error type", `{"error_type":"checkpoint_challenge_required"}`, httpclient.ErrChallengeRequired},
		{"consent", `{"message":"consent_required","status":"fail"}`, httpclient.ErrConsentRequired},
		{"something else", `{"message":"Please wait a few minutes before you try again.","error_type":"feedback_required"}`, nil},
		{"no body", ``, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := instagramAccountManagerRequestError("switching", failed, []byte(tc.body), requestErr)
			for _, kind := range []error{httpclient.ErrChallengeRequired, httpclient.ErrCheckpointRequired, httpclient.ErrConsentRequired} {
				if errors.Is(err, kind) != (kind == tc.want) {
					t.Errorf("errors.Is(%v) = %v: %v", kind, errors.Is(err, kind), err)
				}
			}
			if tc.want != nil {
				assertNoProviderDetails(t, err)
			}
		})
	}
	// A redirect to a challenge keeps its own typed error, as before.
	redirected := httpclient.RedirectedError{Type: httpclient.ErrChallengeRequired, URL: "https://www.instagram.com/challenge/" + syntheticChallengeToken + "/"}
	if err := instagramAccountManagerRequestError("switching", failed, nil, redirected); !errors.Is(err, httpclient.ErrChallengeRequired) {
		t.Errorf("a challenge redirect lost its type: %v", err)
	}
}

// The web session switched to profile B, then B's inbox page wanted a security check. The session goes back to
// profile A: choosing A next connects A, not B, and choosing B again gets the same check, never its URL.
func TestWebAccountManagerChoiceAfterAFailedSwitch(t *testing.T) {
	c, fake := signedInToA(t, "", "ok")
	fake.inboxChallengeFor = profileB.username
	ctx := context.Background()
	step, err := c.DoInstagramWebAccountManagerSteps(ctx, nil)
	if err != nil || step == nil || strings.Join(step.UserInputParams.Fields[0].Options, ",") != profileA.username+","+profileB.username {
		t.Fatalf("the profile list: %+v, %v", step, err)
	}
	for range 2 {
		_, err = c.DoInstagramWebAccountManagerSteps(ctx, map[string]string{instagramAccountManagerField: profileB.username})
		if !errors.Is(err, httpclient.ErrChallengeRequired) || errors.Is(err, ErrInstagramAccountManagerSwitchFailed) {
			t.Fatalf("want a security check, got %v", err)
		}
		if _, handoff := InstagramWebRedirectChallengeURL(err); handoff {
			t.Errorf("the security check carries a challenge URL: %v", err)
		}
		assertNoProviderDetails(t, err)
		if got := c.cookies.Get(cookies.IGCookieDSUserID); got != profileA.id {
			t.Fatalf("after the failed switch the web session is user %s, not profile A's", got)
		}
	}
	before := len(fake.sent())
	step, err = c.DoInstagramWebAccountManagerSteps(ctx, map[string]string{instagramAccountManagerField: profileA.username})
	if err != nil || step != nil || !c.webAccountManager.Complete {
		t.Fatalf("choosing profile A: %+v, %v", step, err)
	}
	if got := c.configs.BrowserConfigTable.PolarisViewer.GetUsername(); got != profileA.username || c.cookies.Get(cookies.IGCookieDSUserID) != profileA.id {
		t.Fatalf("chose profile A, the web session is %q (user %s)", got, c.cookies.Get(cookies.IGCookieDSUserID))
	}
	if after := fake.sent()[before:]; len(after) != 0 {
		t.Errorf("choosing the current profile sent %v", after)
	}
	assertNoChallengeFollowed(t, fake)
}

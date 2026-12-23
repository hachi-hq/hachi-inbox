package connector

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/rs/zerolog"
	"maunium.net/go/mautrix/bridgev2"

	"go.mau.fi/mautrix-twitter/pkg/juiceboxgo"
	"go.mau.fi/mautrix-twitter/pkg/twittermeow"
)

const (
	hachiHasKey   = `{"data":{"user_results_by_rest_ids":[{"rest_id":"1","result":{"get_public_keys":{"public_keys_with_token_map":[{"public_key_with_metadata":{"version":"7"},"token_map":{"key_store_token_map_json":"{}","token_map":[{"key":"aa","value":{"token":"t"}}]}}]}}}]}}`
	hachiNoKey    = `{"data":{"user_results_by_rest_ids":[{"rest_id":"1","result":{"get_public_keys":{}}}]}}`
	hachiAdded    = `{"data":{"user_add_public_key":{"version":"8","token_map":{"key_store_token_map_json":"{}","token_map":[{"key":"aa","value":{"token":"t"}}]}}}}`
	hachiSignedIn = `<html><head><meta name="twitter-site-verification" content="v1"></head><body><script>window.__INITIAL_STATE__={"country":"US"}</script></body></html>`
)

// hachiX is X and its passcode servers, answering as a test says.
type hachiX struct {
	page, keys, add       string // a body, or "!" + an error's words
	pageStatus, keyStatus int
	twid                  string
	check, open, save     error
	opened, saved, added  int
}

func (x *hachiX) RoundTrip(r *http.Request) (*http.Response, error) {
	body, status := "{}", http.StatusOK
	switch {
	case r.Method == http.MethodPost && strings.Contains(r.URL.Path, "/graphql/"):
		x.added++
		body = x.add
	case strings.Contains(r.URL.Path, "GetPublicKeys"):
		body = x.keys
		if x.keyStatus != 0 {
			status = x.keyStatus
		}
	case strings.HasPrefix(r.URL.Path, "/messages"):
		body = x.page
		if x.pageStatus != 0 {
			status = x.pageStatus
		}
	}
	if words, failed := strings.CutPrefix(body, "!"); failed {
		return nil, errors.New(words)
	}
	h := http.Header{"Content-Type": {"application/json"}, "Set-Cookie": {"guest_id=v1%3A1; Domain=x.com; Path=/"}}
	if x.twid != "" {
		h.Add("Set-Cookie", "twid="+x.twid+"; Domain=x.com; Path=/")
	}
	return &http.Response{StatusCode: status, Header: h, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
}
func (x *hachiX) SetFingerprint(string) {}

func newHachiX(t *testing.T) (*hachiX, *TwitterLogin) {
	x := &hachiX{page: hachiSignedIn, keys: hachiHasKey, add: hachiAdded, twid: "u%3D1948"}
	c, o, s := checkPasscode, openPasscode, savePasscode
	t.Cleanup(func() { checkPasscode, openPasscode, savePasscode = c, o, s })
	checkPasscode = func(context.Context, string, map[string]string, *http.Client, zerolog.Logger) error { return x.check }
	openPasscode = func(context.Context, string, map[string]string, string, string, *http.Client, zerolog.Logger) (*KeyBackupData, error) {
		x.opened++
		if x.open != nil {
			return nil, x.open
		}
		return &KeyBackupData{SecretKey: "not a key"}, nil // stops right after, before an account is made
	}
	savePasscode = func(context.Context, string, map[string]string, string, string, []byte, int, *http.Client, zerolog.Logger) error {
		x.saved++
		return x.save
	}
	login := &TwitterLogin{User: &bridgev2.User{Log: zerolog.Nop()}, tc: &TwitterConnector{}, useCookieLogin: true}
	if _, err := login.StartWithParams(t.Context(), bridgev2.LoginStartParams{HTTP: x}); err != nil {
		t.Fatal(err)
	}
	return x, login
}

func hachiCookies(t *testing.T, l *TwitterLogin) (*bridgev2.LoginStep, error) {
	t.Helper()
	return l.SubmitCookies(t.Context(), map[string]string{"ct0": "c", "auth_token": "a"})
}

func hachiPIN(t *testing.T, l *TwitterLogin) (*bridgev2.LoginStep, error) {
	t.Helper()
	return l.SubmitUserInput(t.Context(), map[string]string{"pin": "0000"})
}

func wantStep(t *testing.T, step *bridgev2.LoginStep, err error, id string) {
	t.Helper()
	if err != nil || step == nil || step.StepID != id {
		t.Fatalf("want %s, got %+v %v", id, step, err)
	}
}

func wantCode(t *testing.T, err error, code string, stays bool) {
	t.Helper()
	var re bridgev2.RespError
	if !errors.As(err, &re) || re.ErrCode != code || (re.StatusCode >= 400 && re.StatusCode < 500) != stays {
		t.Fatalf("want %s (stays %v), got %+v %v", code, stays, re, err)
	}
}

// What X says no to after x.com is the end, with its code: the sheet that could answer the cookies step again has closed.
func TestHachiWebsiteEndings(t *testing.T) {
	for name, c := range map[string]struct {
		set  func(*hachiX)
		code string
	}{
		"bad cookies": {func(x *hachiX) { x.page, x.pageStatus = `{"errors":[{"code":32,"message":"x"}]}`, 401 }, ErrLoginBadCookies.ErrCode},
		"locked":      {func(x *hachiX) { x.page, x.pageStatus = `{"errors":[{"code":326,"message":"x"}]}`, 403 }, ErrLoginAccountLocked.ErrCode},
		"suspended":   {func(x *hachiX) { x.page, x.pageStatus = `{"errors":[{"code":63,"message":"x"}]}`, 403 }, ErrLoginAccountSuspended.ErrCode},
		"rate":        {func(x *hachiX) { x.page, x.pageStatus = `{"errors":[{"code":88,"message":"x"}]}`, 429 }, ErrLoginRateLimited.ErrCode},
		"no account":  {func(x *hachiX) { x.twid = "" }, ErrMissingUserID.ErrCode},
		"phone left":  {func(x *hachiX) { x.page = "!error from client: gone" }, "HACHI.TWITTER.PHONE_LEFT"},
	} {
		t.Run(name, func(t *testing.T) {
			x, l := newHachiX(t)
			c.set(x)
			step, err := hachiCookies(t, l)
			if step != nil {
				t.Fatalf("a step: %+v", step)
			}
			wantCode(t, err, c.code, false)
		})
	}
	x, l := newHachiX(t)
	x.page, x.pageStatus = "window._cf_chl_opt={}", 403
	if _, err := hachiCookies(t, l); !errors.Is(err, twittermeow.ErrCloudflareChallenge) {
		t.Fatal(err)
	}
}

// Each passcode refusal keeps the step and says which it is, on a step that is still the passcode's.
func TestHachiPasscodeStays(t *testing.T) {
	left := func(n uint16) error { return juiceboxgo.ErrInvalidPin(n) }
	for name, c := range map[string]struct {
		set    func(*hachiX)
		code   string
		opened int
	}{
		"wrong 5":        {func(x *hachiX) { x.open = left(5) }, "HACHI.TWITTER.PASSCODE_WRONG.5", 1},
		"wrong 250":      {func(x *hachiX) { x.open = left(250) }, "HACHI.TWITTER.PASSCODE_WRONG", 1},
		"wrong unknown":  {func(x *hachiX) { x.open = &juiceboxgo.RecoverError{Reason: errors.New("x")} }, "HACHI.TWITTER.PASSCODE_WRONG", 1},
		"last":           {func(x *hachiX) { x.open = left(1) }, "HACHI.TWITTER.PASSCODE_LAST_TRY", 1},
		"locked":         {func(x *hachiX) { x.open = left(0) }, ErrJuiceboxLocked.ErrCode, 1},
		"locked before":  {func(x *hachiX) { x.check = left(0) }, "HACHI.TWITTER.PASSCODE_LOCKED_BEFORE", 0},
		"not registered": {func(x *hachiX) { x.check = juiceboxgo.ErrNotRegistered }, ErrJuiceboxNotRegistered.ErrCode, 0},
		"rate":           {func(x *hachiX) { x.open = juiceboxgo.ErrRateLimitExceeded }, ErrJuiceboxRateLimited.ErrCode, 1},
		"auth":           {func(x *hachiX) { x.open = juiceboxgo.ErrInvalidAuth }, ErrJuiceboxInvalidAuth.ErrCode, 1},
		"transient":      {func(x *hachiX) { x.check = juiceboxgo.ErrTransient }, ErrJuiceboxTransient.ErrCode, 0},
		"upgrade":        {func(x *hachiX) { x.open = juiceboxgo.ErrUpgradeRequired }, ErrJuiceboxUpgradeRequired.ErrCode, 1},
		"not checked":    {func(x *hachiX) { x.open = errors.New("x") }, "HACHI.TWITTER.PASSCODE_NOT_CHECKED", 1},
		"not answered":   {func(x *hachiX) { x.keys = "nothing" }, "HACHI.TWITTER.NOT_ANSWERED", 0},
		"phone left":     {func(x *hachiX) { x.keys = "!error from client: gone" }, "HACHI.TWITTER.PHONE_LEFT", 0},
		"x rate":         {func(x *hachiX) { x.keys, x.keyStatus = `{"errors":[{"code":88,"message":"x"}]}`, 429 }, ErrLoginRateLimited.ErrCode, 0},
	} {
		t.Run(name, func(t *testing.T) {
			x, l := newHachiX(t)
			step, err := hachiCookies(t, l)
			wantStep(t, step, err, LoginStepJuiceboxPIN)
			c.set(x)
			step, err = hachiPIN(t, l)
			wantCode(t, err, c.code, true)
			wantStep(t, step, nil, LoginStepJuiceboxPIN)
			if x.opened != c.opened || x.added+x.saved != 0 {
				t.Fatalf("opened %d, added %d, saved %d", x.opened, x.added, x.saved)
			}
			// The same sign-in then takes the right one.
			x.keys, x.keyStatus, x.check, x.open = hachiHasKey, 0, nil, nil
			opened := x.opened
			if _, err = hachiPIN(t, l); err == nil || x.opened != opened+1 || !strings.Contains(err.Error(), "secret key") {
				t.Fatalf("not opened: %v", err)
			}
		})
	}
	// The words older pages read the tries from.
	if got := wrongPasscode(new(uint16(3))).Err; got != "Invalid passcode. You have 3 guesses remaining." {
		t.Fatal(got)
	}
}

// The x.com session itself refused at the passcode is the end.
func TestHachiPasscodeEndings(t *testing.T) {
	for code, body := range map[string]string{
		ErrLoginBadCookies.ErrCode:       `{"errors":[{"code":32,"message":"x"}]}`,
		ErrLoginAccountLocked.ErrCode:    `{"errors":[{"code":326,"message":"x"}]}`,
		ErrLoginAccountSuspended.ErrCode: `{"errors":[{"code":63,"message":"x"}]}`,
	} {
		x, l := newHachiX(t)
		step, err := hachiCookies(t, l)
		wantStep(t, step, err, LoginStepJuiceboxPIN)
		x.keys, x.keyStatus = body, 403
		_, err = hachiPIN(t, l)
		wantCode(t, err, code, false)
	}
}

// A passcode is made only from the step that asks for a new one, and what is typed there is never a try at an old one.
func TestHachiPasscodeCreate(t *testing.T) {
	x, l := newHachiX(t)
	x.keys = hachiNoKey
	step, err := hachiCookies(t, l)
	wantStep(t, step, err, LoginStepPINCreate)
	// X takes the key, the passcode servers do not take the passcode: again, on the same step.
	x.save = errors.New("x")
	step, err = hachiPIN(t, l)
	wantCode(t, err, "HACHI.TWITTER.PASSCODE_NOT_SAVED", true)
	wantStep(t, step, nil, LoginStepPINCreate)
	// Now the account has a key with no passcode behind it. The next try makes one, it is not "not registered".
	x.keys, x.check, x.save = hachiHasKey, juiceboxgo.ErrNotRegistered, juiceboxgo.ErrTransient
	_, err = hachiPIN(t, l)
	wantCode(t, err, ErrJuiceboxTransient.ErrCode, true)
	if x.saved != 2 || x.opened != 0 {
		t.Fatalf("saved %d opened %d", x.saved, x.opened)
	}
	// Made elsewhere meanwhile: the other step, and nothing tried.
	x.check = nil
	step, err = hachiPIN(t, l)
	wantStep(t, step, err, LoginStepJuiceboxPIN)
	if x.saved != 2 || x.opened != 0 {
		t.Fatalf("saved %d opened %d", x.saved, x.opened)
	}
	// And the other way round.
	x.keys = hachiNoKey
	step, err = hachiPIN(t, l)
	wantStep(t, step, err, LoginStepPINCreate)
	if x.saved != 2 || x.opened != 0 {
		t.Fatalf("saved %d opened %d", x.saved, x.opened)
	}
	x.add = `{"errors":[{"message":"x"}]}`
	_, err = hachiPIN(t, l)
	wantCode(t, err, "HACHI.TWITTER.PASSCODE_NOT_SAVED", true)
}

// Whether there is a passcode could not be read: a step that says so, with an action to read again.
func TestHachiPasscodeUnread(t *testing.T) {
	x, l := newHachiX(t)
	x.keys = "nothing"
	step, err := hachiCookies(t, l)
	wantStep(t, step, err, LoginStepPINUnread)
	if a := l.Actions(); len(a) != 1 || a[0] != "read-again" {
		t.Fatal(a)
	}
	step, err = l.Act(t.Context(), "read-again")
	wantCode(t, err, "HACHI.TWITTER.NOT_ANSWERED", true)
	wantStep(t, step, nil, LoginStepPINUnread)
	x.keys = hachiNoKey
	step, err = l.Act(t.Context(), "read-again")
	wantStep(t, step, err, LoginStepPINCreate)
	if len(l.Actions()) != 0 {
		t.Fatal("an action on a step that has none")
	}
	// A passcode typed on it is taken as an existing one; refused, it comes back on the step for those.
	x, l = newHachiX(t)
	x.keys = "nothing"
	step, err = hachiCookies(t, l)
	wantStep(t, step, err, LoginStepPINUnread)
	x.keys, x.open = hachiHasKey, juiceboxgo.ErrInvalidPin(4)
	step, err = hachiPIN(t, l)
	wantCode(t, err, "HACHI.TWITTER.PASSCODE_WRONG.4", true)
	wantStep(t, step, nil, LoginStepJuiceboxPIN)
}

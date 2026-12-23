package linkedin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"go.mau.fi/mautrix-linkedin/pkg/connector"
	"go.mau.fi/mautrix-linkedin/pkg/linkedingo"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/status"

	hachi "github.com/hachi-hq/hachi-inbox/bridged/internal/login"
)

// The sign-in runs on linkedingo's real client against a scripted LinkedIn: only the pages are made up.

const (
	postLogin = "POST /flagship-web/rsc-action/actions/server-request"
	postCode  = "POST /checkpoint/challenge/verify"
	getCheck  = "GET /checkpoint/challenge/x"
	postPoll  = "POST /checkpoint/challengesV2/poll/c1"
	postApp   = "POST /checkpoint/challenge/verifyV2"
	postSaved = "POST /checkpoint/challenge/verifyCode"

	hidden = `<input type="hidden" name="csrfToken" value="t"><input type="hidden" name="challengeId" value="c1">`
	// recoveryForm: its field's name is made up; the real one was never seen.
	recoveryForm = `<form id="two-step-challenge-recovery-code" method="post" action="/checkpoint/challenge/verifyCode">` + hidden + `<input type="text" name="saved"><button type="submit">Go</button></form>`
	emailPage    = `<form id="email-pin-challenge" method="post" action="/checkpoint/challenge/verify">` + hidden + `<input name="pin" maxlength="6" autocomplete="one-time-code"></form>`
	phonePage    = `<form id="two-step-challenge" method="post" action="/checkpoint/challenge/verify">` + hidden + `<input id="input__phone_verification_pin" type="tel" name="pin" maxlength="6"></form>`
)

func appPage(ttl int, more string) string {
	return fmt.Sprintf(`<code id="flavour"><!--"CONSUMER_LOGIN"--></code><code id="startTimestampInMillis">%d</code><code id="totalPollingTimeInSeconds">%d</code><code id="pollingFrequencyInSeconds">1</code>`,
		time.Now().UnixMilli(), ttl) + `<form id="in-app-challenge" method="post" action="/checkpoint/challenge/verifyV2">` + hidden + `<input type="hidden" name="userResponse" value=""></form>` + more
}

const otherWay = `<a id="try-another-way">Another way</a>`

type reply struct {
	status int
	body   string
	header map[string]string
	err    error
}

func page(body string) reply {
	return reply{status: 200, body: "<html><body>" + body + "</body></html>"}
}
func code(status int) reply  { return reply{status: status} }
func goTo(path string) reply { return reply{status: 302, header: map[string]string{"Location": path}} }

var gone = reply{err: errors.New("connection reset")}

// says is LinkedIn's answer to a login action: it leads to path.
func says(path string) reply {
	return reply{status: 200, body: `0:{"response":{"completionAction":{"actions":[{"$type":"x","value":{"content":{"url":{"urlValue":{"url":"` + path + `"}}}}}]}}}` + "\n",
		header: map[string]string{"Set-Cookie": "li_at=s; Path=/"}}
}

var (
	refuses = reply{status: 200, body: `0:{"response":{"errors":[{}]}}` + "\n"}
	feed    = says("/feed/")
	wants   = says("/checkpoint/challenge/x")
)

type fakeLinkedIn struct {
	mu      sync.Mutex
	answers map[string][]reply // by request, in order; the last one goes on
	asked   []string
	forms   []url.Values
	adds    []string
	l       *login
}

func (f *fakeLinkedIn) RoundTrip(req *http.Request) (*http.Response, error) {
	if err := req.Context().Err(); err != nil {
		return nil, err
	}
	raw, _ := io.ReadAll(req.Body)
	f.mu.Lock()
	defer f.mu.Unlock()
	key := req.Method + " " + req.URL.Path
	f.asked = append(f.asked, key)
	if v, err := url.ParseQuery(string(raw)); err == nil && strings.Contains(req.Header.Get("Content-Type"), "urlencoded") {
		f.forms = append(f.forms, v)
	}
	list := f.answers[key]
	if len(list) == 0 {
		return nil, errors.New("nothing scripted for " + key)
	}
	r := list[0]
	if len(list) > 1 {
		f.answers[key] = list[1:]
	}
	if r.err != nil {
		return nil, r.err
	}
	h := http.Header{}
	h.Set("X-Li-Application-Version", "1.0")
	if key == "GET /login" {
		h.Add("Set-Cookie", `JSESSIONID="ajax:1"; Path=/`)
	}
	for k, v := range r.header {
		h.Add(k, v)
	}
	return &http.Response{StatusCode: r.status, Header: h, Body: io.NopCloser(strings.NewReader(r.body)), Request: req}, nil
}

func (f *fakeLinkedIn) count(key string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, a := range f.asked {
		if a == key {
			n++
		}
	}
	return n
}

const row = `1:{"requestId":"com.linkedin.sdui.requests.login.authenticate","requestedArguments":{"payload":{"authenticationType":"AuthenticationType_PASSWORD","isLoginWithProfile":false,` +
	`"rememberMeOptInCheckboxState":{"key":"r","namespace":"MemoryNamespace"},"apfc":{"key":"a","namespace":"MemoryNamespace"},` +
	`"identifier":{"key":"i","namespace":"MemoryNamespace"},"password":{"key":"p","namespace":"MemoryNamespace"}}}}` + "\n"

func sign(t *testing.T, answers map[string][]reply) *fakeLinkedIn {
	t.Helper()
	f := &fakeLinkedIn{answers: answers}
	if answers["GET /login"] == nil {
		chunk, _ := json.Marshal(row)
		answers["GET /login"] = []reply{{status: 200, body: `<html><head><script id="rehydrate-data">window.__como_rehydration__ = [ ` + string(chunk) + ` ]</script></head></html>`}}
	}
	f.l = newLogin("")
	f.l.client = func() *linkedingo.PasswordLoginClient {
		return linkedingo.NewPasswordLoginClient(&http.Client{Transport: f})
	}
	f.l.add = func(_ context.Context, s *linkedingo.PasswordLoginSession, name string) (*bridgev2.LoginStep, error) {
		if s == nil || s.Cookies.GetCookie("li_at") == "" {
			t.Error("no session to add")
		}
		f.adds = append(f.adds, name)
		return &bridgev2.LoginStep{Type: bridgev2.LoginStepTypeComplete, StepID: connector.CookieLoginStepIDComplete}, nil
	}
	step, err := f.l.Start(t.Context())
	at(t, step, err, connector.PasswordLoginStepID)
	return f
}

func (f *fakeLinkedIn) password(t *testing.T) (*bridgev2.LoginStep, error) {
	t.Helper()
	return f.l.SubmitUserInput(t.Context(), map[string]string{"identifier": " probe@example.invalid ", "password": "pw"})
}
func (f *fakeLinkedIn) code(t *testing.T) (*bridgev2.LoginStep, error) {
	t.Helper()
	return f.l.SubmitUserInput(t.Context(), map[string]string{"code": "000000"})
}

func at(t *testing.T, step *bridgev2.LoginStep, err error, id string) {
	t.Helper()
	if err != nil || step == nil || step.StepID != id {
		t.Fatalf("want step %s, got %+v, %v", id, step, err)
	}
}

func refused(t *testing.T, step *bridgev2.LoginStep, err error, code string, stays bool) {
	t.Helper()
	var re bridgev2.RespError
	if step != nil || !errors.As(err, &re) || re.ErrCode != code || (re.StatusCode >= 400 && re.StatusCode < 500) != stays {
		t.Fatalf("want %s (stays %v), got %+v, %v %d", code, stays, step, err, re.StatusCode)
	}
}

// again: the form is asked for again, with why.
func again(t *testing.T, step *bridgev2.LoginStep, err error, id, code string) {
	t.Helper()
	at(t, step, nil, id)
	refused(t, nil, err, code, true)
}

func (f *fakeLinkedIn) done(t *testing.T, step *bridgev2.LoginStep, err error) {
	t.Helper()
	at(t, step, err, stepFinishing)
	step, err = f.l.Wait(t.Context())
	at(t, step, err, connector.CookieLoginStepIDComplete)
	if len(f.adds) != 1 || f.adds[0] != "probe@example.invalid" {
		t.Fatal(f.adds)
	}
}

func TestPasswordThenConnected(t *testing.T) {
	f := sign(t, map[string][]reply{postLogin: {refuses, feed}})
	step, err := f.password(t)
	again(t, step, err, connector.PasswordLoginStepID, codeDetailsRefused)
	step, err = f.password(t)
	f.done(t, step, err)
	if f.count(postLogin) != 2 {
		t.Fatal("the password went out more often than it was submitted", f.asked)
	}
}

func TestPasswordErrors(t *testing.T) {
	china := goTo("/zh-cn/customer/x")
	for name, c := range map[string]struct {
		answers map[string][]reply
		code    string
		stays   bool
	}{
		"too many":        {map[string][]reply{postLogin: {code(429)}}, "FI.MAU.LINKEDIN.RATE_LIMITED", true},
		"no answer":       {map[string][]reply{postLogin: {gone}}, "FI.MAU.LINKEDIN.LOGIN_UNAVAILABLE", true},
		"server error":    {map[string][]reply{"GET /login": {code(502)}}, "FI.MAU.LINKEDIN.LOGIN_UNAVAILABLE", true},
		"blocked":         {map[string][]reply{postLogin: {code(999)}}, "FI.MAU.LINKEDIN.LOGIN_BLOCKED", false},
		"china":           {map[string][]reply{"GET /login": {china}}, codeRegion, false},
		"page unknown":    {map[string][]reply{"GET /login": {page("hello")}}, codePageUnreadable, false},
		"answer unknown":  {map[string][]reply{postLogin: {page("hello")}}, codePageUnreadable, false},
		"no page there":   {map[string][]reply{"GET /login": {code(404)}}, codeStopped, false},
		"other redirect":  {map[string][]reply{postLogin: {goTo("/somewhere")}}, codeUnknownCheck, false},
		"website check":   {map[string][]reply{postLogin: {wants}, getCheck: {page("<h1>Confirm it's you</h1>")}}, codeCheckOnWebsite, false},
		"captcha":         {map[string][]reply{postLogin: {wants}, getCheck: {page(`<iframe id="captcha-internal"></iframe>`)}}, codeCaptcha, false},
		"restricted":      {map[string][]reply{postLogin: {wants}, getCheck: {page("<h1>Your account is <b>restricted</b></h1>")}}, codeRestricted, false},
		"check not there": {map[string][]reply{postLogin: {wants}, getCheck: {gone}}, "FI.MAU.LINKEDIN.LOGIN_UNAVAILABLE", false},
		"check blocked":   {map[string][]reply{postLogin: {wants}, getCheck: {code(403)}}, codeCheckOnWebsite, false},
	} {
		t.Run(name, func(t *testing.T) {
			f := sign(t, c.answers)
			step, err := f.password(t)
			refused(t, step, err, c.code, c.stays)
		})
	}
}

func TestCodes(t *testing.T) {
	for id, body := range map[string]string{connector.PasswordLoginEmailCodeStepID: emailPage, connector.PasswordLoginSMSCodeStepID: phonePage} {
		f := sign(t, map[string][]reply{postLogin: {wants}, getCheck: {page(body)}, postCode: {page(body), gone, code(429), goTo("/feed/")}, "GET /feed/": {page("")}})
		step, err := f.password(t)
		at(t, step, err, id)
		if fl := step.UserInputParams.Fields[0]; fl.MinLength != 6 || fl.MaxLength != 6 || len(f.l.Actions()) != 0 {
			t.Fatal(fl, f.l.Actions())
		}
		step, err = f.code(t)
		again(t, step, err, id, codeCodeRefused)
		step, err = f.code(t)
		refused(t, step, err, "FI.MAU.LINKEDIN.LOGIN_UNAVAILABLE", true)
		step, err = f.code(t)
		refused(t, step, err, "FI.MAU.LINKEDIN.RATE_LIMITED", true)
		step, err = f.code(t)
		f.done(t, step, err)
		if f.count(postLogin) != 1 || f.forms[0].Get("pin") != "000000" {
			t.Fatal(f.asked)
		}
	}
}

// What goes wrong at a code and is not the code never says that the code was wrong.
func TestStopsAtACode(t *testing.T) {
	for name, c := range map[string]struct {
		after []reply
		next  []reply
		code  string
	}{
		"another check, on the website": {[]reply{page("<h1>One more thing</h1>")}, nil, codeCheckOnWebsite},
		"refused":                       {[]reply{code(400)}, nil, codeStoppedAtCode},
		"blocked":                       {[]reply{code(403)}, nil, "FI.MAU.LINKEDIN.LOGIN_BLOCKED"},
		"taken, then nothing":           {[]reply{goTo("/checkpoint/challenge/y")}, []reply{gone}, "FI.MAU.LINKEDIN.LOGIN_UNAVAILABLE"},
		"taken, then too many":          {[]reply{goTo("/checkpoint/challenge/y")}, []reply{code(429)}, "FI.MAU.LINKEDIN.RATE_LIMITED"},
		"taken, then a page we can't":   {[]reply{goTo("/checkpoint/challenge/y")}, []reply{code(204)}, codePageUnreadable},
		"never replayed":                {[]reply{{status: 307, header: map[string]string{"Location": "/x"}}}, nil, codeUnknownCheck},
	} {
		t.Run(name, func(t *testing.T) {
			f := sign(t, map[string][]reply{postLogin: {wants}, getCheck: {page(emailPage)}, postCode: c.after, "GET /checkpoint/challenge/y": c.next})
			step, err := f.password(t)
			at(t, step, err, connector.PasswordLoginEmailCodeStepID)
			step, err = f.code(t)
			refused(t, step, err, c.code, false)
		})
	}
}

// The check passed; the action that finishes the sign-in did not.
func TestVerifiedNotFinished(t *testing.T) {
	chunk, _ := json.Marshal(`1:{"screenId":"com.linkedin.sdui.x","onAppear":{"actions":[{"$type":"proto.sdui.actions.core.ServerRequest","value":{"requestId":"com.linkedin.sdui.requests.login.authenticate",` +
		`"requestedArguments":{"requestedStateKeys":[],"payload":{"authenticationType":"AuthenticationType_UNKNOWN","chpToken":"a","vcd":"b"}}}}]}}` + "\n")
	last := page(`<script id="rehydrate-data">window.__como_rehydration__ = [ ` + string(chunk) + ` ]</script>`)
	for name, finish := range map[string]reply{"refused": refuses, "unknown": says("/elsewhere")} {
		t.Run(name, func(t *testing.T) {
			f := sign(t, map[string][]reply{postLogin: {wants, finish}, getCheck: {page(emailPage)}, postCode: {last}})
			_, _ = f.password(t)
			step, err := f.code(t)
			refused(t, step, err, codeNotFinished, false)
		})
	}
}

func TestSeveralChecks(t *testing.T) {
	f := sign(t, map[string][]reply{postLogin: {wants}, getCheck: {page(emailPage)}, postCode: {page(phonePage), goTo("/feed/")}, "GET /feed/": {page("")}})
	step, err := f.password(t)
	at(t, step, err, connector.PasswordLoginEmailCodeStepID)
	step, err = f.code(t)
	at(t, step, err, connector.PasswordLoginSMSCodeStepID)
	step, err = f.code(t)
	f.done(t, step, err)
}

func TestRecoveryCode(t *testing.T) {
	both := page(phonePage + recoveryForm)
	f := sign(t, map[string][]reply{postLogin: {wants}, getCheck: {both}, postSaved: {both, page(recoveryForm), gone, goTo("/feed/")}, "GET /feed/": {page("")}})
	act := func(name, id string) {
		t.Helper()
		if !slices.Contains(f.l.Actions(), name) {
			t.Fatal(name, "is not offered:", f.l.Actions())
		}
		step, err := f.l.Act(t.Context(), name)
		at(t, step, err, id)
	}
	step, err := f.password(t)
	at(t, step, err, stepTOTPRecovery)
	act(actionUseRecovery, stepRecovery)
	act(actionUseAppCode, stepTOTPRecovery)
	act(actionUseRecovery, stepRecovery)
	saved := func() (*bridgev2.LoginStep, error) {
		return f.l.SubmitUserInput(t.Context(), map[string]string{fieldRecovery: " abc-def "})
	}
	for range 2 { // refused with the whole page, then with only its own form
		step, err = saved()
		again(t, step, err, stepRecovery, codeRecoveryRefused)
	}
	if len(f.l.Actions()) != 0 {
		t.Fatal("the page has no six-digit form any more")
	}
	step, err = saved()
	refused(t, step, err, "FI.MAU.LINKEDIN.LOGIN_UNAVAILABLE", true)
	step, err = saved()
	f.done(t, step, err)
	if v := f.forms[0]; v.Get("saved") != "abc-def" || v.Get("csrfToken") != "t" || v.Has("pin") || f.count(postCode) != 0 {
		t.Fatal(v, f.asked)
	}
}

func TestAuthenticatorWithoutRecovery(t *testing.T) {
	// A recovery form of a shape we do not know is not offered, and nothing is sent to it.
	odd := strings.Replace(recoveryForm, `name="saved"`, `name="saved"><input name="more"`, 1)
	f := sign(t, map[string][]reply{postLogin: {wants}, getCheck: {page(phonePage + odd)}})
	step, err := f.password(t)
	at(t, step, err, connector.PasswordLoginTOTPCodeStepID)
	if len(f.l.Actions()) != 0 {
		t.Fatal(f.l.Actions())
	}
}

// A recovery code refused with a page whose only form we know takes six digits: that form is shown, and what was wrong was
// the recovery code.
func TestRecoveryCodeRefusedForGood(t *testing.T) {
	odd := strings.Replace(recoveryForm, `name="saved"`, `name="saved"><input name="more"`, 1)
	f := sign(t, map[string][]reply{postLogin: {wants}, getCheck: {page(phonePage + recoveryForm)}, postSaved: {page(phonePage + odd)}})
	_, _ = f.password(t)
	step, err := f.l.Act(t.Context(), actionUseRecovery)
	at(t, step, err, stepRecovery)
	step, err = f.l.SubmitUserInput(t.Context(), map[string]string{fieldRecovery: "abc-def"})
	again(t, step, err, connector.PasswordLoginTOTPCodeStepID, codeRecoveryRefused)
}

func state(s string) reply {
	return reply{status: 200, body: `{"pollingResponseChallengeStateV2":` + strconv.Quote(s) + `}`}
}

func TestApproval(t *testing.T) {
	pollAgain = time.Millisecond
	t.Cleanup(func() { pollAgain = 3 * time.Second })
	start := func(t *testing.T, ttl int, poll ...reply) *fakeLinkedIn {
		f := sign(t, map[string][]reply{postLogin: {wants}, getCheck: {page(appPage(ttl, ""))}, postPoll: poll, postApp: {goTo("/feed/")}, "GET /feed/": {page("")}})
		step, err := f.password(t)
		at(t, step, err, stepApprove)
		if len(f.l.Actions()) != 0 {
			t.Fatal("LinkedIn offers no other way", f.l.Actions())
		}
		return f
	}
	t.Run("yes, after a poll that was lost", func(t *testing.T) {
		f := start(t, 60, gone, state("SOLVED"))
		step, err := f.l.Wait(t.Context())
		f.done(t, step, err)
	})
	for name, c := range map[string]struct {
		ttl  int
		poll reply
		code string
	}{
		"no":        {60, state("DENIED"), codeApprovalRefused},
		"nobody":    {1, state("SHOWN"), codeApprovalExpired},
		"never":     {60, gone, "FI.MAU.LINKEDIN.LOGIN_UNAVAILABLE"},
		"too many":  {60, code(429), "FI.MAU.LINKEDIN.RATE_LIMITED"},
		"not known": {60, page("x"), codePageUnreadable},
	} {
		t.Run(name, func(t *testing.T) {
			f := start(t, c.ttl, c.poll)
			step, err := f.l.Wait(t.Context())
			refused(t, step, err, c.code, false)
		})
	}
	t.Run("cancelled", func(t *testing.T) {
		f := start(t, 60, state("SHOWN"))
		ctx, cancel := context.WithCancel(t.Context())
		time.AfterFunc(20*time.Millisecond, cancel)
		if step, err := f.l.Wait(ctx); step != nil || !errors.Is(err, context.Canceled) {
			t.Fatal(step, err)
		}
	})
}

func TestCodeInsteadOfApproval(t *testing.T) {
	f := sign(t, map[string][]reply{postLogin: {wants}, getCheck: {page(appPage(60, otherWay))}, postPoll: {state("SHOWN")}, postApp: {page(phonePage)}})
	step, err := f.password(t)
	at(t, step, err, stepApproveOrCode)
	if a := f.l.Actions(); len(a) != 1 || a[0] != actionUseCode {
		t.Fatal(a)
	}
	time.AfterFunc(20*time.Millisecond, func() { _, _ = f.l.Act(context.Background(), actionUseCode) })
	step, err = f.l.Wait(t.Context())
	at(t, step, err, connector.PasswordLoginSMSCodeStepID)
	if v := f.forms[len(f.forms)-1]; v.Get("userResponse") != "TRY_ANOTHER_WAY" {
		t.Fatal(v)
	}
}

func TestReconnectFillsInTheName(t *testing.T) {
	for _, name := range []string{"", "probe@example.invalid"} { // none: an account from before the name was kept
		account := &bridgev2.UserLogin{UserLogin: &database.UserLogin{Metadata: &connector.UserLoginMetadata{SignInName: name}}}
		step, err := newLogin("").StartWithOverride(t.Context(), account)
		at(t, step, err, connector.PasswordLoginStepID)
		if fields := step.UserInputParams.Fields; fields[0].DefaultValue != name || fields[1].DefaultValue != "" {
			t.Fatalf("%+v", fields)
		}
	}
}

func TestAdded(t *testing.T) {
	lost := &url.Error{Op: "Get", URL: "https://www.linkedin.com", Err: errors.New("reset")}
	for _, c := range []struct {
		err  error
		code string
	}{
		{fmt.Errorf("%w: %w", connector.ErrLoginBadCookies, errors.New("x")), "FI.MAU.LINKEDIN.BAD_COOKIES"},
		{fmt.Errorf("%w: %w", connector.ErrLoginBlocked, errors.New("x")), "FI.MAU.LINKEDIN.LOGIN_BLOCKED"},
		{fmt.Errorf("%w: %w", connector.ErrLoginUnknown, lost), "FI.MAU.LINKEDIN.LOGIN_UNAVAILABLE"},
		{fmt.Errorf("%w: %w", connector.ErrLoginUnknown, errors.New("not JSON")), "M_UNKNOWN"},
	} {
		step, err := added(t.Context(), nil, c.err)
		refused(t, step, err, c.code, false)
	}
}

func TestSignedOutAtOnce(t *testing.T) {
	stateLimit = 200 * time.Millisecond
	t.Cleanup(func() { stateLimit = 10 * time.Second })
	for _, c := range []struct {
		states []status.BridgeStateEvent
		want   bool
	}{
		{[]status.BridgeStateEvent{status.StateConnecting, status.StateBadCredentials}, true},
		{[]status.BridgeStateEvent{status.StateConnecting, status.StateConnected}, false},
		{[]status.BridgeStateEvent{status.StateConnecting}, false},
	} {
		n := 0
		got := signedOut(t.Context(), func() status.BridgeState {
			s := c.states[min(n, len(c.states)-1)]
			n++
			return status.BridgeState{StateEvent: s}
		})
		if got != c.want {
			t.Error(c.states, got)
		}
	}
}

var _ hachi.Actor = (*login)(nil)

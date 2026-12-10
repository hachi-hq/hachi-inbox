package login

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"maunium.net/go/mautrix/bridgev2"

	"github.com/hachi-hq/hachi-inbox/bridged/internal/bridges"
)

func TestStepJSON(t *testing.T) {
	cases := []struct {
		name string
		step *bridgev2.LoginStep
		want string
	}{
		{"qr", &bridgev2.LoginStep{Type: bridgev2.LoginStepTypeDisplayAndWait, StepID: "fi.mau.whatsapp.login.qr", Instructions: "Scan it",
			DisplayAndWaitParams: &bridgev2.LoginDisplayAndWaitParams{Type: bridgev2.LoginDisplayTypeQR, Data: "2@abc"}},
			`{"display":{"data":"2@abc","type":"qr"},"instructions":"Scan it","stepID":"fi.mau.whatsapp.login.qr","type":"display_and_wait"}`},
		{"pairing code", &bridgev2.LoginStep{Type: bridgev2.LoginStepTypeDisplayAndWait, StepID: "c",
			DisplayAndWaitParams: &bridgev2.LoginDisplayAndWaitParams{Type: bridgev2.LoginDisplayTypeCode, Data: "ABCD-EFGH"}},
			`{"display":{"data":"ABCD-EFGH","type":"code"},"stepID":"c","type":"display_and_wait"}`},
		{"emoji", &bridgev2.LoginStep{Type: bridgev2.LoginStepTypeDisplayAndWait, StepID: "e",
			DisplayAndWaitParams: &bridgev2.LoginDisplayAndWaitParams{Type: bridgev2.LoginDisplayTypeEmoji, Data: "🐱", ImageURL: "https://x/cat.png"}},
			`{"display":{"imageURL":"https://x/cat.png","type":"emoji"},"stepID":"e","type":"display_and_wait"}`},
		{"user input", &bridgev2.LoginStep{Type: bridgev2.LoginStepTypeUserInput, StepID: "fi.mau.whatsapp.login.phone",
			UserInputParams: &bridgev2.LoginUserInputParams{Fields: []bridgev2.LoginInputDataField{
				{Type: bridgev2.LoginInputFieldTypePhoneNumber, ID: "phone_number", Name: "Phone number", Description: "In international format"},
				{Type: bridgev2.LoginInputFieldTypeToken, ID: "t", Name: "Token", Optional: true, DefaultValue: "x"},
			}}},
			`{"fields":[{"id":"phone_number","label":"Phone number","placeholder":"In international format","type":"phone_number"},{"id":"t","initialValue":"x","label":"Token","optional":true,"type":"token"}],"stepID":"fi.mau.whatsapp.login.phone","type":"user_input"}`},
		{"cookies", &bridgev2.LoginStep{Type: bridgev2.LoginStepTypeCookies, StepID: "k",
			CookiesParams: &bridgev2.LoginCookiesParams{URL: "https://x.com/login", UserAgent: "UA", WaitForURLPattern: "^https://x.com/home", ExtractJS: "js()",
				Fields: []bridgev2.LoginCookieField{
					{ID: "auth", Required: true, Sources: []bridgev2.LoginCookieFieldSource{{Type: bridgev2.LoginCookieTypeCookie, Name: "auth_token"}}},
					{ID: "csrf", Sources: []bridgev2.LoginCookieFieldSource{{Type: bridgev2.LoginCookieTypeRequestHeader, Name: "x-csrf-token"}}},
				}}},
			`{"expectedFinalURLRegex":"^https://x.com/home","extractJS":"js()","fields":[{"id":"auth","name":"auth_token","type":"cookie"},{"id":"csrf","name":"x-csrf-token","optional":true,"type":"header"}],"stepID":"k","type":"cookies","url":"https://x.com/login","userAgent":"UA"}`},
		// mautrix-meta's Instagram steps: a 2FA code, a select (its first option is the initial value), a captcha picture.
		{"2fa code", &bridgev2.LoginStep{Type: bridgev2.LoginStepTypeUserInput, StepID: "fi.mau.meta.instagram.web_two_factor", Instructions: "Enter the code",
			UserInputParams: &bridgev2.LoginUserInputParams{Fields: []bridgev2.LoginInputDataField{
				{Type: bridgev2.LoginInputFieldType2FACode, ID: "verification_code", Name: "Verification code"},
			}}},
			`{"fields":[{"id":"verification_code","label":"Verification code","type":"2fa_code"}],"instructions":"Enter the code","stepID":"fi.mau.meta.instagram.web_two_factor","type":"user_input"}`},
		// mautrix-twitter's X Chat passcode: 4 digits.
		{"passcode", &bridgev2.LoginStep{Type: bridgev2.LoginStepTypeUserInput, StepID: "fi.mau.twitter.juicebox_pin",
			UserInputParams: &bridgev2.LoginUserInputParams{Fields: []bridgev2.LoginInputDataField{
				{Type: bridgev2.LoginInputFieldType2FACode, ID: "pin", Name: "Passcode", Pattern: "^[0-9]{4}$", MinLength: 4, MaxLength: 4},
			}}},
			`{"fields":[{"id":"pin","label":"Passcode","maxLength":4,"minLength":4,"pattern":"^[0-9]{4}$","type":"2fa_code"}],"stepID":"fi.mau.twitter.juicebox_pin","type":"user_input"}`},
		{"select", &bridgev2.LoginStep{Type: bridgev2.LoginStepTypeUserInput, StepID: "fi.mau.meta.instagram.inbox_retry",
			UserInputParams: &bridgev2.LoginUserInputParams{Fields: []bridgev2.LoginInputDataField{
				{Type: bridgev2.LoginInputFieldTypeSelect, ID: "retry", Name: "Finish signing in", Options: []string{"Retry loading inbox"}},
				{Type: bridgev2.LoginInputFieldTypeSelect, ID: "m", Name: "Method", Options: []string{"SMS", "Email"}, DefaultValue: "Email"},
			}}},
			`{"fields":[{"id":"retry","initialValue":"Retry loading inbox","label":"Finish signing in","options":["Retry loading inbox"],"type":"select"},{"id":"m","initialValue":"Email","label":"Method","options":["SMS","Email"],"type":"select"}],"stepID":"fi.mau.meta.instagram.inbox_retry","type":"user_input"}`},
		{"captcha picture", &bridgev2.LoginStep{Type: bridgev2.LoginStepTypeUserInput, StepID: "cap",
			UserInputParams: &bridgev2.LoginUserInputParams{
				Fields:      []bridgev2.LoginInputDataField{{Type: bridgev2.LoginInputFieldTypeCaptchaCode, ID: "captcha_code", Name: "Captcha code"}},
				Attachments: []*bridgev2.LoginUserInputAttachment{{Type: "m.image", FileName: "captcha.png", Content: []byte("PNG"), Info: bridgev2.LoginUserInputAttachmentInfo{MimeType: "image/png"}}},
			}},
			`{"attachments":[{"fileName":"captcha.png","mimeType":"image/png","type":"m.image","url":"data:image/png;base64,UE5H"}],"fields":[{"id":"captcha_code","label":"Captcha code","type":"captcha_code"}],"stepID":"cap","type":"user_input"}`},
		{"web challenge", &bridgev2.LoginStep{Type: bridgev2.LoginStepTypeCookies, StepID: "fi.mau.meta.instagram.web_challenge", Instructions: "Verify",
			CookiesParams: &bridgev2.LoginCookiesParams{URL: "https://www.instagram.com/challenge/x/", WaitForURLPattern: "^https://www\\.instagram\\.com/",
				Fields: []bridgev2.LoginCookieField{{ID: "sessionid", Required: true, Sources: []bridgev2.LoginCookieFieldSource{{Type: bridgev2.LoginCookieTypeCookie, Name: "sessionid", CookieDomain: "instagram.com"}}}}}},
			`{"expectedFinalURLRegex":"^https://www\\.instagram\\.com/","fields":[{"id":"sessionid","name":"sessionid","type":"cookie"}],"instructions":"Verify","stepID":"fi.mau.meta.instagram.web_challenge","type":"cookies","url":"https://www.instagram.com/challenge/x/"}`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			raw, _ := json.Marshal(StepJSON(c.step))
			if string(raw) != c.want {
				t.Fatalf("got  %s\nwant %s", raw, c.want)
			}
		})
	}
}

func TestValidate(t *testing.T) {
	step := &bridgev2.LoginStep{Type: bridgev2.LoginStepTypeUserInput, UserInputParams: &bridgev2.LoginUserInputParams{Fields: []bridgev2.LoginInputDataField{
		{Type: bridgev2.LoginInputFieldTypePhoneNumber, ID: "phone"},
		{Type: bridgev2.LoginInputFieldTypeUsername, ID: "nick", Optional: true},
		{Type: bridgev2.LoginInputFieldTypeSelect, ID: "method", Optional: true, Options: []string{"SMS", "Email"}},
	}}}
	cases := []struct {
		name   string
		fields map[string]string
		ok     bool
		phone  string
	}{
		{"cleaned phone", map[string]string{"phone": "+1 (555) 010-0100"}, true, "+15550100100"},
		{"missing", map[string]string{"nick": "x"}, false, ""},
		{"not a phone", map[string]string{"phone": "555"}, false, ""},
		{"an option", map[string]string{"phone": "+15550100100", "method": "Email"}, true, "+15550100100"},
		{"not an option", map[string]string{"phone": "+15550100100", "method": "Pigeon"}, false, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := validate(step, c.fields)
			if (err == nil) != c.ok {
				t.Fatalf("err = %v", err)
			}
			if c.ok && got["phone"] != c.phone {
				t.Fatalf("phone = %q", got["phone"])
			}
		})
	}
}

// While a submit runs on a clientHTTP session and no request waits for the app, the session shows no step: the
// step on hand is the one already submitted, and a client would take it as asked again.
func TestViewBetweenClientRequests(t *testing.T) {
	step := &bridgev2.LoginStep{Type: bridgev2.LoginStepTypeCookies, StepID: "fi.mau.twitter.login.enter_cookies", CookiesParams: &bridgev2.LoginCookiesParams{URL: "https://x.com/i/flow/login"}}
	s := &Session{ID: "s1", Bridge: &bridges.Bridge{Net: bridges.Network{BridgeID: "local-twitter"}}, status: WaitingCookies, step: step, clientHTTP: true, busy: true}
	v := s.View()
	if v["status"] != WaitingRequest || v["currentStep"] != nil {
		t.Fatalf("between requests: %v", v)
	}
	s.pending = &pendingHTTP{id: "r2", step: map[string]any{"type": "http_request", "stepID": "r2"}}
	if v = s.View(); v["status"] != WaitingRequest || v["currentStep"].(map[string]any)["stepID"] != "r2" {
		t.Fatalf("a request waiting: %v", v)
	}
	s.pending, s.busy = nil, false
	if v = s.View(); v["status"] != WaitingCookies || v["currentStep"].(map[string]any)["stepID"] != step.StepID {
		t.Fatalf("no submit running: %v", v)
	}
	s.clientHTTP, s.busy = false, true
	if v = s.View(); v["status"] != WaitingCookies {
		t.Fatalf("not clientHTTP: %v", v)
	}
}

// Task #419: X's passcode screen came back for a few seconds after it was answered: the login was complete and
// settling (finish waits for it to stop connecting), and the step on show was still the passcode. While it settles,
// no step is shown, for any login; afterwards, the submitted step shows again until the next one is set.
func TestViewWhileSettling(t *testing.T) {
	step := &bridgev2.LoginStep{Type: bridgev2.LoginStepTypeUserInput, StepID: "fi.mau.twitter.login.passcode", UserInputParams: &bridgev2.LoginUserInputParams{Fields: []bridgev2.LoginInputDataField{{Type: bridgev2.LoginInputFieldTypePassword, ID: "passcode", Name: "Passcode"}}}}
	for _, clientHTTP := range []bool{true, false} {
		s := &Session{ID: "s1", Bridge: &bridges.Bridge{Net: bridges.Network{BridgeID: "local-twitter"}}, status: WaitingInput, step: step, clientHTTP: clientHTTP, settling: true}
		if v := s.View(); v["status"] != WaitingRequest || v["currentStep"] != nil {
			t.Fatalf("settling (clientHTTP %v): %v", clientHTTP, v)
		}
		s.settling = false
		if v := s.View(); v["status"] != WaitingInput || v["currentStep"].(map[string]any)["stepID"] != step.StepID {
			t.Fatalf("not settling (clientHTTP %v): %v", clientHTTP, v)
		}
	}
}

// Task #158: a network with LoginDebugKeep logs those debug messages of its connector while the sign-in lasts,
// never after it and never another debug message; other networks stay at the bridge's level.
func TestLoginLogCtx(t *testing.T) {
	var buf bytes.Buffer
	base := zerolog.New(&buf).Level(zerolog.InfoLevel)
	parent := base.WithContext(context.Background())
	net := bridges.Network{Name: "messenger", LoginDebugKeep: bridges.MetaLoginDebugKeep}

	session, cancel := context.WithCancel(parent)
	ctx := loginLogCtx(session, net)
	zerolog.Ctx(ctx).Debug().Str("screen", "two_factor").Msg("Displaying new screen from Bloks")
	zerolog.Ctx(ctx).Debug().Msg("Logging redacted Bloks response")
	zerolog.Ctx(ctx).Debug().Str("respBody", "secret inbox").Msg("LS response with no data and no error")
	zerolog.Ctx(ctx).Trace().Msg("Found image captcha")
	zerolog.Ctx(ctx).Info().Msg("Picked MFA method")
	kept := zerolog.Ctx(ctx).With().Str("component", "messagix").Logger() // as a connector keeps it in a client
	cancel()
	kept.Debug().Msg("Transitioned login step") // a kept message, but the sign-in is over
	kept.Info().Msg("info after")
	zerolog.Ctx(parent).Debug().Msg("bridge debug")

	other := loginLogCtx(parent, bridges.Network{Name: "whatsapp"})
	zerolog.Ctx(other).Debug().Msg("whatsapp debug")

	got := buf.String()
	for _, want := range []string{"Displaying new screen from Bloks", "two_factor", "Picked MFA method", "info after"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in\n%s", want, got)
		}
	}
	for _, not := range []string{"redacted Bloks", "captcha", "Transitioned", "secret inbox", "bridge debug", "whatsapp debug"} {
		if strings.Contains(got, not) {
			t.Errorf("should not log %q:\n%s", not, got)
		}
	}
}

// Task #158: a start or submit that does not come back says so every stillRunningEvery, until stopped.
func TestWatchLogsStillRunning(t *testing.T) {
	old := stillRunningEvery
	stillRunningEvery = 10 * time.Millisecond
	defer func() { stillRunningEvery = old }()
	var mu sync.Mutex
	var buf bytes.Buffer
	w := zerolog.SyncWriter(writerFunc(func(p []byte) (int, error) { mu.Lock(); defer mu.Unlock(); return buf.Write(p) }))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := &Session{ID: "ls_1", FlowID: "messenger-lite-android", Bridge: &bridges.Bridge{Net: bridges.Network{Name: "messenger"}}, m: &Manager{Log: zerolog.New(w)}, ctx: ctx}
	stop := s.watch("submit", "fi.mau.meta.credentials", time.Now())
	time.Sleep(35 * time.Millisecond)
	stop()
	stop() // twice is fine
	mu.Lock()
	n := strings.Count(buf.String(), "Login still running")
	got := buf.String()
	mu.Unlock()
	if n < 2 || !strings.Contains(got, `"step":"fi.mau.meta.credentials"`) || !strings.Contains(got, `"what":"submit"`) {
		t.Fatalf("got %d lines:\n%s", n, got)
	}
	time.Sleep(30 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	if strings.Count(buf.String(), "Login still running") != n {
		t.Fatalf("logged after stop:\n%s", buf.String())
	}
}

type writerFunc func(p []byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }

func TestFieldNamesNeverValues(t *testing.T) {
	got := fieldNames(map[string]string{"password": "hunter2", "email": "a@b.c"})
	if strings.Join(got, ",") != "email,password" {
		t.Fatalf("got %v", got)
	}
}

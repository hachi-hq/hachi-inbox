package connector

// Hachi test (bridged/third_party/README.md, task #198): a cookie sign-in through the app (params.HTTP) asks the
// sheet for X's page as clientHTTPLoginUserAgent and for Cloudflare's cookies too; its requests through the phone
// present as that browser (no Chrome client hints) with those cookies; the cookies are never saved, and after the
// login the client is back to twittermeow's default headers. Without params.HTTP nothing changes.

import (
	"context"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/rs/zerolog"
	"maunium.net/go/mautrix/bridgev2"

	"go.mau.fi/mautrix-twitter/pkg/twittermeow"
	twitCookies "go.mau.fi/mautrix-twitter/pkg/twittermeow/cookies"
)

type hachiRoundTripper func(*http.Request) (*http.Response, error)

func (f hachiRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func (hachiRoundTripper) SetFingerprint(string)                               {}

func hasCookie(cookieStr, name string) bool {
	for _, part := range strings.Split(cookieStr, "; ") {
		if n, _, _ := strings.Cut(part, "="); n == name {
			return true
		}
	}
	return false
}

func TestHachiCookieStepAsksForTheSheetsBrowser(t *testing.T) {
	web, err := (&TwitterLogin{useCookieLogin: true}).Start(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if p := web.CookiesParams; p.UserAgent != "" || len(p.Fields) != 2 || p.Fields[0].ID != "ct0" || p.Fields[1].ID != "auth_token" {
		t.Fatalf("web sign-in step changed: %+v", p)
	}

	app := &TwitterLogin{useCookieLogin: true}
	step, err := app.StartWithParams(context.Background(), bridgev2.LoginStartParams{HTTP: hachiRoundTripper(func(*http.Request) (*http.Response, error) { return nil, io.EOF })})
	if err != nil {
		t.Fatal(err)
	}
	p := step.CookiesParams
	if p.UserAgent != clientHTTPLoginUserAgent || !strings.Contains(p.UserAgent, "iPhone") || strings.Contains(p.UserAgent, "Chrome") {
		t.Fatalf("user agent: %q", p.UserAgent)
	}
	var ids []string
	for _, f := range p.Fields {
		ids = append(ids, f.ID)
		required := f.ID == "ct0" || f.ID == "auth_token"
		if f.Required != required || len(f.Sources) != 1 || f.Sources[0].Type != bridgev2.LoginCookieTypeCookie || f.Sources[0].Name != f.ID {
			t.Fatalf("field %+v", f)
		}
	}
	if strings.Join(ids, ",") != "ct0,auth_token,__cf_bm,cf_clearance,_cfuvid,guest_id,guest_id_ads,guest_id_marketing,personalization_id,twid" {
		t.Fatalf("fields: %v", ids)
	}
}

func TestHachiClientHTTPLoginRequestsPresentAsTheSheet(t *testing.T) {
	var got *http.Request
	transport := hachiRoundTripper(func(r *http.Request) (*http.Response, error) {
		if got == nil {
			got = r
		}
		return &http.Response{StatusCode: http.StatusForbidden, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("window._cf_chl_opt={}")), Request: r}, nil
	})
	login := &TwitterLogin{User: &bridgev2.User{Log: zerolog.Nop()}, useCookieLogin: true}
	if _, err := login.StartWithParams(context.Background(), bridgev2.LoginStartParams{HTTP: transport}); err != nil {
		t.Fatal(err)
	}
	_, err := login.SubmitCookies(context.Background(), map[string]string{
		"ct0": "csrf1", "auth_token": "tok2", "__cf_bm": "bm3", "cf_clearance": "cl4", "_cfuvid": "uv5",
	})
	if !errors.Is(err, twittermeow.ErrCloudflareChallenge) {
		t.Fatalf("want the challenge error, got %v", err)
	}
	if got == nil || got.URL.Host != "x.com" {
		t.Fatalf("no request to x.com through the app: %v", got)
	}
	if ua := got.Header.Get("User-Agent"); ua != clientHTTPLoginUserAgent {
		t.Fatalf("user agent: %q", ua)
	}
	for _, name := range []string{"Sec-Ch-Ua", "Sec-Ch-Ua-Mobile", "Sec-Ch-Ua-Platform"} {
		if _, ok := got.Header[name]; ok {
			t.Fatalf("%s sent", name)
		}
	}
	cookie := got.Header.Get("Cookie")
	for _, name := range []string{"ct0", "auth_token", "__cf_bm", "cf_clearance", "_cfuvid"} {
		if !hasCookie(cookie, name) {
			t.Fatalf("cookie %s not sent", name)
		}
	}
	for _, name := range clientHTTPCloudflareCookieNames {
		if hasCookie(login.Cookies, name) {
			t.Fatalf("cookie %s kept for the session", name)
		}
	}
}

func TestHachiClientHTTPCloudflareCookiesAreNotKept(t *testing.T) {
	login := &TwitterLogin{
		loginHTTPTransport: hachiRoundTripper(func(*http.Request) (*http.Response, error) { return nil, io.EOF }),
		clientHTTPCookies:  map[string]string{"__cf_bm": "bm", "cf_clearance": "cl"},
	}
	client := twittermeow.NewClient(twitCookies.NewCookies(map[string]string{"ct0": "c", "auth_token": "a", "twid": "u%3D42"}), nil, zerolog.Nop())
	login.client = client
	login.clientHTTPBrowser = login.useClientHTTPBrowser(client)
	client.SetCookies(map[string]string{"_cfuvid": "uv", "guest_id": "g"}) // as X's Set-Cookie on a phone request would

	login.persistClientCookiesAndUserID()
	for _, name := range []string{"ct0", "auth_token", "twid", "guest_id"} {
		if !hasCookie(login.Cookies, name) {
			t.Fatalf("cookie %s not kept", name)
		}
	}
	for _, name := range clientHTTPCloudflareCookieNames {
		if hasCookie(login.Cookies, name) {
			t.Fatalf("cookie %s kept", name)
		}
		if !slices.Contains(client.GetCookieNames(), name) {
			t.Fatalf("cookie %s gone before the login's requests are done", name)
		}
	}
	if client.GetBaseHeaders().Get("User-Agent") != clientHTTPLoginUserAgent {
		t.Fatal("not the sheet's browser during the login")
	}

	// The login is done: the session's client has no Cloudflare cookies and today's headers (none saved).
	login.dropClientHTTPBrowser()
	for _, name := range clientHTTPCloudflareCookieNames {
		if slices.Contains(client.GetCookieNames(), name) {
			t.Fatalf("cookie %s still used after the login", name)
		}
	}
	if client.GetBrowserHeaders() != (twittermeow.BrowserHeaders{}) {
		t.Fatalf("browser headers kept: %+v", client.GetBrowserHeaders())
	}
	h := client.GetBaseHeaders()
	if h.Get("User-Agent") != twittermeow.UserAgent || h.Get("Sec-Ch-Ua") != twittermeow.SecCHUserAgent {
		t.Fatal("not twittermeow's default headers after the login")
	}
}

func TestHachiWithoutClientHTTPHeadersUnchanged(t *testing.T) {
	login := &TwitterLogin{clientHTTPCookies: map[string]string{"__cf_bm": "bm"}}
	client := twittermeow.NewClient(twitCookies.NewCookies(map[string]string{"ct0": "c", "auth_token": "a"}), nil, zerolog.Nop())
	if login.useClientHTTPBrowser(client) {
		t.Fatal("used the sheet's browser without client HTTP")
	}
	h := client.GetBaseHeaders()
	if h.Get("User-Agent") != twittermeow.UserAgent || h.Get("Sec-Ch-Ua") != twittermeow.SecCHUserAgent || h.Get("Sec-Ch-Ua-Platform") != twittermeow.SecCHPlatform {
		t.Fatal("default headers changed")
	}
	if slices.Contains(client.GetCookieNames(), "__cf_bm") {
		t.Fatal("cookie added")
	}
}

func TestHachiWithoutCookies(t *testing.T) {
	for in, want := range map[string]string{
		"":                                  "",
		"__cf_bm=x":                         "",
		"ct0=a; __cf_bm=x; auth_token=b":    "ct0=a; auth_token=b",
		"cf_clearance=1; _cfuvid=2; twid=3": "twid=3",
	} {
		if got := withoutCookies(in, clientHTTPCloudflareCookieNames); got != want {
			t.Errorf("withoutCookies(%q) = %q, want %q", in, got, want)
		}
	}
}

// Task:17 (2026-12-07): the phone's GET /messages answers without Set-Cookie: guest_id (the sheet had
// it already, and the app's browser path hands back only cookies that request changed). The guest_id the sheet gave
// with the login is enough; without it the login fails at the messages page, as it did for every iPhone X sign-in.
func TestHachiClientHTTPGuestIDFromTheSheet(t *testing.T) {
	submit := func(cookies map[string]string) error {
		transport := hachiRoundTripper(func(r *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"text/html"}}, Body: io.NopCloser(strings.NewReader("<html></html>")), Request: r}, nil
		})
		login := &TwitterLogin{User: &bridgev2.User{Log: zerolog.Nop()}, useCookieLogin: true}
		if _, err := login.StartWithParams(context.Background(), bridgev2.LoginStartParams{HTTP: transport}); err != nil {
			t.Fatal(err)
		}
		_, err := login.SubmitCookies(context.Background(), cookies)
		return err
	}
	base := map[string]string{"ct0": "csrf1", "auth_token": "tok2", "__cf_bm": "bm3", "cf_clearance": "cl4"}
	if err := submit(base); err == nil || !strings.Contains(err.Error(), "guest_id") {
		t.Fatalf("without the sheet's guest_id: want the guest_id error, got %v", err)
	}
	with := map[string]string{"guest_id": "v1%3A1", "guest_id_ads": "v1%3A1", "guest_id_marketing": "v1%3A1", "personalization_id": "\"v1_x\""}
	for k, v := range base {
		with[k] = v
	}
	if err := submit(with); err != nil && strings.Contains(err.Error(), "guest_id") {
		t.Fatalf("with the sheet's guest_id: still %v", err)
	}
}

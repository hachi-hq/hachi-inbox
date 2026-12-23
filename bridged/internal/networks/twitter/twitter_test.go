package twitter_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/rs/zerolog"
	"go.mau.fi/mautrix-twitter/pkg/connector"
	"go.mau.fi/mautrix-twitter/pkg/twittermeow"
	"maunium.net/go/mautrix/bridgev2"

	"github.com/hachi-hq/hachi-inbox/bridged/internal/app"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/bridges"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/networks/twitter"
)

const token = "test-token-0123456789"

func call(t *testing.T, method, url, body string, out any) int {
	t.Helper()
	req, _ := http.NewRequest(method, url, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if out != nil {
		_ = json.NewDecoder(res.Body).Decode(out)
	}
	return res.StatusCode
}

// The real X connector compiles in, starts with no login, offers Cookies first, and a Cookies login
// starts at x.com's sign-in page asking for the ct0 and auth_token cookies, shaped as Beeper's cookies
// step. Nothing is submitted: no request goes to X.
func TestTwitterStartsAndOffersFlows(t *testing.T) {
	n := twitter.Network()
	if n.BridgeID != "local-twitter" || n.Type != "twitter" || n.ChatNetwork != "Twitter/X" {
		t.Fatalf("network: %+v", n)
	}
	if !n.KeepOverridden {
		t.Fatal("a reconnect as another account would sign the old one out (task #570)")
	}
	c, err := n.NewConnector()
	if err != nil {
		t.Fatal(err)
	}
	tc := c.(*twitter.Connector)
	if tc.Config.Proxy != "" || !tc.Config.X || !tc.Config.CacheSession || tc.Config.FormatDisplayname("someone", "Some One") != "Some One" {
		t.Fatalf("settings not applied: %+v", tc.Config)
	}
	a, err := app.New(app.Options{DataDir: t.TempDir(), Listen: "127.0.0.1:0", Token: token, Networks: []bridges.Network{n},
		Log: zerolog.New(zerolog.NewTestWriter(t)).Level(zerolog.WarnLevel)})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if err = a.StartBridges(context.Background()); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(a.Handler())
	defer srv.Close()

	var br struct {
		Items []struct{ ID, Type, Network, Status string }
	}
	call(t, "GET", srv.URL+"/v1/bridges", "", &br)
	if len(br.Items) != 1 || br.Items[0].ID != "local-twitter" || br.Items[0].Type != "twitter" || br.Items[0].Network != "Twitter/X" || br.Items[0].Status != "available" {
		t.Fatalf("bridges: %+v", br)
	}
	var flows struct{ Items []struct{ ID, Name string } }
	call(t, "GET", srv.URL+"/v1/bridges/local-twitter/login-flows", "", &flows)
	var got []string
	for _, f := range flows.Items {
		got = append(got, f.ID)
	}
	if strings.Join(got, ",") != "cookies,password" {
		t.Fatalf("flows: %+v", flows)
	}

	var sess struct {
		LoginSessionID string
		Status         string
		CurrentStep    struct {
			Type, StepID, URL, UserAgent, ExpectedFinalURLRegex, ExtractJS string
			Fields                                                         []struct{ ID, Type, Name string }
		}
	}
	if st := call(t, "POST", srv.URL+"/v1/bridges/local-twitter/login-sessions", `{"flowID":"cookies"}`, &sess); st != http.StatusOK {
		t.Fatalf("create: %d", st)
	}
	s := sess.CurrentStep
	if sess.Status != "waiting_for_cookies" || s.Type != "cookies" || s.StepID != "fi.mau.twitter.login.enter_cookies" || s.URL != "https://x.com/i/flow/login" ||
		s.UserAgent != "" || s.ExpectedFinalURLRegex != "" || s.ExtractJS != "" || len(s.Fields) != 2 ||
		s.Fields[0] != (struct{ ID, Type, Name string }{"ct0", "cookie", "ct0"}) || s.Fields[1] != (struct{ ID, Type, Name string }{"auth_token", "cookie", "auth_token"}) {
		t.Fatalf("cookies step: %+v", sess)
	}
	// A missing cookie is refused before it reaches the connector.
	var e struct{ Code string }
	if st := call(t, "POST", srv.URL+"/v1/bridges/local-twitter/login-sessions/"+sess.LoginSessionID+"/steps/"+s.StepID,
		`{"type":"cookies","fields":{"ct0":"abc"}}`, &e); st != http.StatusBadRequest || e.Code != "VALIDATION_ERROR" {
		t.Fatalf("missing auth_token: %d %+v", st, e)
	}
	if st := call(t, "DELETE", srv.URL+"/v1/bridges/local-twitter/login-sessions/"+sess.LoginSessionID, "", nil); st >= 300 {
		t.Fatalf("cancel: %d", st)
	}
	var after struct{ Status string }
	call(t, "GET", srv.URL+"/v1/bridges/local-twitter/login-sessions/"+sess.LoginSessionID, "", &after)
	if after.Status != "cancelled" {
		t.Fatalf("after cancel: %+v", after)
	}
}

// X's Cloudflare challenge page (from a server's address) is said as such, not as the connector's
// "Internal error logging in to X"; any other error is left as it is.
func TestLoginErrorCloudflare(t *testing.T) {
	le := twitter.Network().LoginError
	if le == nil {
		t.Fatal("no LoginError")
	}
	cf := fmt.Errorf("%w: %w", connector.ErrLoginUnknown, fmt.Errorf("failed to send main page request: %w", fmt.Errorf("%w: %w", twittermeow.ErrCloudflareChallenge, errors.New("HTTP 403"))))
	var re bridgev2.RespError
	if got := le(cf); !errors.As(got, &re) || re.ErrCode != "HACHI.X_CLOUDFLARE_CHALLENGE" || strings.Contains(re.Err, "Mac") || !strings.Contains(re.Err, "security check") || re.StatusCode != http.StatusBadGateway {
		t.Fatalf("cloudflare: got %v (%+v)", got, re)
	} else if !errors.Is(got, twittermeow.ErrCloudflareChallenge) {
		t.Fatal("the original error is not kept")
	}
	other := fmt.Errorf("%w: %w", connector.ErrLoginBadCookies, errors.New("bad"))
	if got := le(other); got != other {
		t.Fatalf("other: got %v", got)
	}
}

type httpStep struct {
	Type, StepID string
	Request      struct {
		Method, URL, BodyBase64 string
		Headers                 [][2]string
	}
}

type clientSession struct {
	LoginSessionID string
	Status         string
	CurrentStep    httpStep
	Error          *struct{ Code, Message string }
}

func header(h [][2]string, name string) string {
	for _, kv := range h {
		if strings.EqualFold(kv[0], name) {
			return kv[1]
		}
	}
	return ""
}

// A sign-in started with clientHTTP sends its requests to X through the app: after the cookies, the session
// shows each as an http_request step (x.com, https, the sign-in's own Cookie header), one at a time, and moves
// on with each http_response. An answer to a step that is not the current one is refused; the same answer sent
// twice is not. Nothing goes to X: every request is answered here.
// Task #198: the sheet shows X as an iPhone's Safari and also returns Cloudflare's cookies (optional); every request
// through the app presents as that browser (its user agent, no Chrome client hints), the first with those cookies.
func TestClientHTTPSignIn(t *testing.T) {
	a, err := app.New(app.Options{DataDir: t.TempDir(), Listen: "127.0.0.1:0", Token: token, Networks: []bridges.Network{twitter.Network()},
		Log: zerolog.New(zerolog.NewTestWriter(t)).Level(zerolog.WarnLevel)})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if err = a.StartBridges(context.Background()); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(a.Handler())
	defer srv.Close()
	base := srv.URL + "/v1/bridges/local-twitter/login-sessions"

	var sess clientSession
	if st := call(t, "POST", base, `{"flowID":"cookies","clientHTTP":true}`, &sess); st != http.StatusOK || sess.Status != "waiting_for_cookies" {
		t.Fatalf("create: %d %+v", st, sess)
	}
	id := sess.LoginSessionID
	var asked struct {
		CurrentStep struct {
			UserAgent string
			Fields    []struct {
				ID, Type, Name string
				Optional       bool
			}
		}
	}
	call(t, "GET", base+"/"+id, "", &asked)
	ua := asked.CurrentStep.UserAgent
	if !strings.Contains(ua, "iPhone") || !strings.Contains(ua, "Safari/") || strings.Contains(ua, "Chrome") {
		t.Fatalf("cookies step user agent: %q", ua)
	}
	var fields []string
	for _, f := range asked.CurrentStep.Fields {
		fields = append(fields, fmt.Sprintf("%s:%s:%s:%v", f.ID, f.Type, f.Name, f.Optional))
	}
	if strings.Join(fields, ",") != "ct0:cookie:ct0:false,auth_token:cookie:auth_token:false,__cf_bm:cookie:__cf_bm:true,cf_clearance:cookie:cf_clearance:true,_cfuvid:cookie:_cfuvid:true,guest_id:cookie:guest_id:true,guest_id_ads:cookie:guest_id_ads:true,guest_id_marketing:cookie:guest_id_marketing:true,personalization_id:cookie:personalization_id:true,twid:cookie:twid:true" {
		t.Fatalf("cookies step fields: %v", fields)
	}
	if st := call(t, "POST", base+"/"+id+"/steps/fi.mau.twitter.login.enter_cookies",
		`{"type":"cookies","fields":{"ct0":"csrf123","auth_token":"tok456","__cf_bm":"bm789","cf_clearance":"cl012"}}`, &sess); st != http.StatusOK {
		t.Fatalf("cookies: %d %+v", st, sess)
	}
	if sess.Status != "waiting_for_request" || sess.CurrentStep.Type != "http_request" {
		t.Fatalf("after cookies: %+v", sess)
	}
	first := sess.CurrentStep
	if first.Request.Method != "GET" || !strings.HasPrefix(first.Request.URL, "https://x.com/messages") ||
		!strings.Contains(header(first.Request.Headers, "Cookie"), "auth_token=tok456") ||
		!strings.Contains(header(first.Request.Headers, "Cookie"), "__cf_bm=bm789") || !strings.Contains(header(first.Request.Headers, "Cookie"), "cf_clearance=cl012") {
		t.Fatalf("first request: %+v", first)
	}
	asTheSheet := func(step httpStep) {
		t.Helper()
		if got := header(step.Request.Headers, "User-Agent"); got != ua {
			t.Fatalf("%s: user agent %q, not the sheet's", step.Request.URL, got)
		}
		for _, h := range step.Request.Headers {
			if strings.HasPrefix(strings.ToLower(h[0]), "sec-ch-ua") {
				t.Fatalf("%s: %s sent", step.Request.URL, h[0])
			}
		}
	}
	asTheSheet(first)
	var again clientSession
	call(t, "GET", base+"/"+id, "", &again)
	if again.CurrentStep.StepID != first.StepID || again.Status != "waiting_for_request" {
		t.Fatalf("GET while waiting: %+v", again)
	}
	var e struct{ Code string }
	if st := call(t, "POST", base+"/"+id+"/steps/nope", `{"type":"http_response","status":200}`, &e); st != http.StatusConflict || e.Code != "CONFLICT" {
		t.Fatalf("wrong step: %d %+v", st, e)
	}
	if st := call(t, "POST", base+"/"+id+"/steps/"+first.StepID, `{"type":"http_response","status":99}`, &e); st != http.StatusBadRequest {
		t.Fatalf("bad status: %d %+v", st, e)
	}
	// The messages page, signed in: a guest_id cookie, no scripts to fetch.
	page := `{"type":"http_response","status":200,"url":"https://x.com/messages","headers":[["Content-Type","text/html"],["Set-Cookie","guest_id=v1%3A1; Domain=x.com; Path=/"],["Set-Cookie","twid=u%3D1948; Domain=x.com; Path=/; Expires=Wed, 21 Oct 2037 07:28:00 GMT"],["Content-Encoding","gzip"]],"bodyBase64":"` +
		base64.StdEncoding.EncodeToString([]byte(`<html><head><meta name="twitter-site-verification" content="v1"></head><body><script>window.__INITIAL_STATE__={"country":"US"}</script></body></html>`)) + `"}`
	if st := call(t, "POST", base+"/"+id+"/steps/"+first.StepID, page, &sess); st != http.StatusOK {
		t.Fatalf("answer: %d %+v", st, sess)
	}
	var retried clientSession
	if st := call(t, "POST", base+"/"+id+"/steps/"+first.StepID, page, &retried); st != http.StatusOK {
		t.Fatalf("same answer again: %d %+v", st, retried)
	}
	// Whatever X's bridge asks next, the app cannot run it: each says so, until the sign-in stops asking.
	seen := []string{first.Request.URL}
	for i := 0; sess.Status == "waiting_for_request" && i < 20; i++ {
		u, _ := url.Parse(sess.CurrentStep.Request.URL)
		if u == nil || u.Scheme != "https" || !(u.Host == "x.com" || strings.HasSuffix(u.Host, ".x.com") || strings.HasSuffix(u.Host, "twitter.com")) {
			t.Fatalf("request to a host that is not X's: %+v", sess.CurrentStep)
		}
		asTheSheet(sess.CurrentStep)
		seen = append(seen, sess.CurrentStep.Request.Method+" "+u.Host+u.Path)
		if st := call(t, "POST", base+"/"+id+"/steps/"+sess.CurrentStep.StepID, `{"type":"http_response","failed":true,"code":"ERR_RAW_REQUEST_NETWORK"}`, &sess); st != http.StatusOK {
			t.Fatalf("failed answer: %d %+v", st, sess)
		}
	}
	t.Logf("requests through the app: %d %v; then %s", len(seen), seen, sess.Status)
	// The passcode step comes next, the one that says X's key list could not be read (task #570).
	if sess.Status != "waiting_for_input" || len(seen) < 2 || sess.CurrentStep.StepID != connector.LoginStepPINUnread {
		t.Fatalf("after the requests: %d %+v", len(seen), sess)
	}
	// Its action reads the list again, through the phone; an account with no passcode is asked for a new one.
	answer := func(body string) {
		t.Helper()
		if sess.Status != "waiting_for_request" {
			t.Fatalf("no request to answer: %+v", sess)
		}
		step := sess.CurrentStep.StepID
		sess = clientSession{}
		if st := call(t, "POST", base+"/"+id+"/steps/"+step, body, &sess); st != http.StatusOK {
			t.Fatalf("answer: %d %+v", st, sess)
		}
	}
	send := func(step, fields string) {
		t.Helper()
		sess = clientSession{}
		if st := call(t, "POST", base+"/"+id+"/steps/"+step, `{"type":"user_input","fields":`+fields+`}`, &sess); st != http.StatusOK {
			t.Fatalf("%s: %d %+v", step, st, sess)
		}
	}
	const gone = `{"type":"http_response","failed":true,"code":"ERR_RAW_REQUEST_NETWORK"}`
	stays := func(step, code string) {
		t.Helper()
		if sess.Status != "waiting_for_input" || sess.CurrentStep.StepID != step || sess.Error == nil || sess.Error.Code != code {
			t.Fatalf("want %s with %s: %+v %+v", step, code, sess, sess.Error)
		}
	}
	send(connector.LoginStepPINUnread, `{"hachi.action":"read-again"}`)
	answer(gone)
	stays(connector.LoginStepPINUnread, "HACHI.TWITTER.PHONE_LEFT")
	send(connector.LoginStepPINUnread, `{"hachi.action":"read-again"}`)
	answer(`{"type":"http_response","status":200,"headers":[["Content-Type","application/json"]],"bodyBase64":"` +
		base64.StdEncoding.EncodeToString([]byte(`{"data":{"user_results_by_rest_ids":[{"rest_id":"1948","result":{"get_public_keys":{}}}]}}`)) + `"}`)
	if sess.Status != "waiting_for_input" || sess.CurrentStep.StepID != connector.LoginStepPINCreate || sess.Error != nil {
		t.Fatalf("read again: %+v %+v", sess, sess.Error)
	}
	// The phone goes away over a passcode: the step stays and says so.
	send(connector.LoginStepPINCreate, `{"pin":"0000"}`)
	answer(gone)
	stays(connector.LoginStepPINCreate, "HACHI.TWITTER.PHONE_LEFT")
	// X refuses the session itself: the end.
	send(connector.LoginStepPINCreate, `{"pin":"0000"}`)
	answer(`{"type":"http_response","status":401,"headers":[["Content-Type","application/json"]],"bodyBase64":"` +
		base64.StdEncoding.EncodeToString([]byte(`{"errors":[{"code":32,"message":"x"}]}`)) + `"}`)
	if sess.Status != "failed" || sess.Error == nil || sess.Error.Code != "FI.MAU.TWITTER.BAD_COOKIES" {
		t.Fatalf("session refused: %+v %+v", sess, sess.Error)
	}
}

// The phone goes away while x.com's session is checked: the sign-in ends and says so (task #570). It used to show x.com's
// step again, which nobody could answer.
func TestPhoneLeavesAfterTheWebsite(t *testing.T) {
	a, err := app.New(app.Options{DataDir: t.TempDir(), Listen: "127.0.0.1:0", Token: token, Networks: []bridges.Network{twitter.Network()},
		Log: zerolog.New(zerolog.NewTestWriter(t)).Level(zerolog.ErrorLevel)})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if err = a.StartBridges(t.Context()); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(a.Handler())
	defer srv.Close()
	base := srv.URL + "/v1/bridges/local-twitter/login-sessions"
	var sess clientSession
	call(t, "POST", base, `{"flowID":"cookies","clientHTTP":true}`, &sess)
	id := sess.LoginSessionID
	call(t, "POST", base+"/"+id+"/steps/fi.mau.twitter.login.enter_cookies", `{"type":"cookies","fields":{"ct0":"c","auth_token":"a"}}`, &sess)
	for i := 0; sess.Status == "waiting_for_request" && i < 5; i++ {
		step := sess.CurrentStep.StepID
		sess = clientSession{}
		call(t, "POST", base+"/"+id+"/steps/"+step, `{"type":"http_response","failed":true,"code":"ERR_RAW_REQUEST_NETWORK"}`, &sess)
	}
	if sess.Status != "failed" || sess.Error == nil || sess.Error.Code != "HACHI.TWITTER.PHONE_LEFT" {
		t.Fatalf("%+v %+v", sess, sess.Error)
	}
}

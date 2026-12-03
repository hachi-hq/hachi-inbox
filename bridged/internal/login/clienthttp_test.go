package login

import (
	"bytes"
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/hachi-hq/hachi-inbox/bridged/internal/bridges"
	"github.com/rs/zerolog"
)

func TestHostAllowed(t *testing.T) {
	hosts := []string{"x.com", "twitter.com"}
	for raw, want := range map[string]bool{
		"https://x.com/messages":          true,
		"https://api.x.com/graphql/a":     true,
		"https://X.COM/":                  true,
		"https://mobile.twitter.com/":     true,
		"http://x.com/":                   false,
		"https://abs.twimg.com/main.js":   false,
		"https://evilx.com/":              false,
		"https://x.com.evil.example/":     false,
		"https://user:pw@x.com/":          false,
		"wss://x.com/":                    false,
		"https://juicebox.example.net/r1": false,
		"https://x.com:443/":              true,
		"https://x.com:8443/":             false,
	} {
		u, _ := url.Parse(raw)
		if got := HostAllowed(u, hosts); got != want {
			t.Errorf("%s: %v, want %v", raw, got, want)
		}
	}
}

type rtFunc func(*http.Request) (*http.Response, error)

func (f rtFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// Requests to other hosts go to the other transport, never to the app; plain http to the network's own hosts is refused.
func TestClientTransportRoutes(t *testing.T) {
	var other []string
	tr := clientTransport{hosts: []string{"x.com"}, other: rtFunc(func(r *http.Request) (*http.Response, error) {
		other = append(other, r.URL.String())
		return &http.Response{StatusCode: 204, Body: http.NoBody}, nil
	})}
	req, _ := http.NewRequest("GET", "https://abs.twimg.com/responsive-web/main.js", nil)
	if res, err := tr.RoundTrip(req); err != nil || res.StatusCode != 204 || len(other) != 1 {
		t.Fatalf("other host: %v %v %v", res, err, other)
	}
	// The network's own hosts never go straight: plain http, another port or a user part is refused.
	for _, raw := range []string{"http://x.com/messages", "https://x.com:8443/messages", "https://u:p@api.x.com/"} {
		req, _ = http.NewRequest("GET", raw, nil)
		if _, err := tr.RoundTrip(req); err == nil || len(other) != 1 {
			t.Fatalf("%s: %v %v", raw, err, other)
		}
	}
}

// The answer's URL becomes the response's request URL (the base for what X asks next) only on the network's own
// hosts: the app follows no redirect, so any other is not the request's and is not taken.
func TestClientAnswerURL(t *testing.T) {
	for answered, want := range map[string]string{
		"https://x.com/i/flow/login?x=1": "https://x.com/i/flow/login?x=1",
		"https://evil.example/steal":     "https://x.com/messages",
		"https://x.com:8443/messages":    "https://x.com/messages",
		"not a url":                      "https://x.com/messages",
		"":                               "https://x.com/messages",
	} {
		s := &Session{ID: "s1", m: &Manager{Log: zerolog.Nop()}, ctx: context.Background(), status: WaitingCookies,
			changed: make(chan struct{}), clientHTTP: true,
			Bridge: &bridges.Bridge{Net: bridges.Network{Name: "twitter", ClientHTTPHosts: []string{"x.com", "twitter.com"}}}}
		go func() {
			for {
				s.mu.Lock()
				p := s.pending
				s.mu.Unlock()
				if p != nil {
					p.answer <- &HTTPAnswer{Status: 200, URL: answered}
					return
				}
				time.Sleep(time.Millisecond)
			}
		}()
		req, _ := http.NewRequest("GET", "https://x.com/messages", nil)
		res, err := s.clientRequest(req)
		if err != nil {
			t.Fatalf("%q: %v", answered, err)
		}
		if got := res.Request.URL.String(); got != want {
			t.Errorf("%q: request URL %s, want %s", answered, got, want)
		}
	}
}

// Task #198: Cloudflare's check page is known by its header, or (in a body the app gave back) by its own marker.
func TestChallenge(t *testing.T) {
	h := http.Header{}
	if ChallengeHeader(h) {
		t.Fatal("no header: not a challenge")
	}
	h.Set("cf-mitigated", " Challenge ")
	if !ChallengeHeader(h) {
		t.Fatal("cf-mitigated: challenge is one")
	}
	if !challengeAnswer(&HTTPAnswer{Status: 403, Body: []byte(`<script>window._cf_chl_opt={}</script>`)}) {
		t.Fatal("the page's marker is one")
	}
	if !challengeAnswer(&HTTPAnswer{Status: 403, Headers: [][2]string{{"Cf-Mitigated", "challenge"}}}) {
		t.Fatal("the header in the app's answer is one")
	}
	if challengeAnswer(&HTTPAnswer{Status: 200, Body: []byte("<html>x</html>")}) {
		t.Fatal("a plain page is not")
	}
}

// Task #198: a sign-in request that does not go through the app is logged with where it went, its status and
// whether it was Cloudflare's check; never its query, headers or body.
func TestClientTransportLogsOtherRoute(t *testing.T) {
	var buf bytes.Buffer
	s := &Session{ID: "s1", m: &Manager{Log: zerolog.New(&buf)}, ctx: context.Background(),
		Bridge: &bridges.Bridge{Net: bridges.Network{Name: "twitter"}}}
	tr := clientTransport{s: s, hosts: []string{"x.com"}, otherVia: "proxy", other: rtFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 403, Header: http.Header{"Cf-Mitigated": {"challenge"}}, Body: http.NoBody}, nil
	})}
	req, _ := http.NewRequest("GET", "https://abs.twimg.com/main.js?token=SECRET", nil)
	req.Header.Set("Cookie", "auth_token=SECRET")
	if _, err := tr.RoundTrip(req); err != nil {
		t.Fatal(err)
	}
	line := buf.String()
	for _, want := range []string{`"via":"proxy"`, `"host":"abs.twimg.com"`, `"path":"/main.js"`, `"status":403`, `"challenge":true`, `"network":"twitter"`} {
		if !strings.Contains(line, want) {
			t.Errorf("log %s: missing %s", line, want)
		}
	}
	if strings.Contains(line, "SECRET") {
		t.Errorf("log carries the query or a header: %s", line)
	}
}

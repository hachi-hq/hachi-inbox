package login

// Client HTTP: a sign-in whose network turns away requests from a server's address (X's Cloudflare) sends its
// requests out through the owner's app instead, the way Beeper's own clients run them (bridgev2's client_http
// step). The session shows each request as an http_request step; the app runs it on the phone's network and
// posts back an http_response; the connector gets that as its http.Response. One request at a time, each
// waited on for at most ClientHTTPWait.
//
// Only a session started with clientHTTP (the app said it can) does this, and only for the network's own hosts
// (bridges.Network.ClientHTTPHosts, https only): the phone must not become a proxy for whatever else the sign-in
// fetches (X's scripts on abs.twimg.com, the Juicebox realms of X Chat's passcode), which go straight.

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

// WaitingRequest is the session's status while an http_request step waits for the app's answer.
const WaitingRequest = "waiting_for_request"

// ClientHTTPWait bounds how long a request waits for its answer, from when the step shows: the app's poll
// interval plus the phone's own 30 s. Replaceable for tests.
var ClientHTTPWait = 60 * time.Second

// MaxClientHTTPBody bounds a request's body and an answer's (decoded) body, as bridgev2's client HTTP does.
const MaxClientHTTPBody = 10 << 20

// clientHTTPError starts the error the connector gets when the app could not run a request: bridgev2's
// matrix.ErrorFromClientPrefix, which mautrix-twitter checks (twittermeow.IsClientHTTPError) to say "The request
// did not complete on this device". clientHTTPProto is bridgev2's clientHTTPProto. Copied, not imported:
// bridgev2/matrix is the Matrix appservice side, which hachi-bridged does not use.
const (
	clientHTTPError = "error from client: "
	clientHTTPProto = "MauClientHTTP/1.0"
)

// HTTPAnswer is the app's http_response.
type HTTPAnswer struct {
	Status  int
	URL     string
	Headers [][2]string
	Body    []byte
	Failed  bool
	Message string
}

type pendingHTTP struct {
	id     string
	step   map[string]any
	answer chan *HTTPAnswer
}

// HostAllowed says a URL is https on one of hosts or a subdomain of one.
// A port other than 443 is not allowed: the app's own check (signinRequestURL) refuses every port, so such a
// request would only end the sign-in on the phone (review of #237).
func HostAllowed(u *url.URL, hosts []string) bool {
	if u == nil || u.Scheme != "https" || u.User != nil || (u.Port() != "" && u.Port() != "443") {
		return false
	}
	return onHosts(u.Hostname(), hosts)
}

// onHosts says a host name is one of hosts or a subdomain of one.
func onHosts(host string, hosts []string) bool {
	h := strings.ToLower(host)
	for _, allowed := range hosts {
		allowed = strings.ToLower(allowed)
		if h == allowed || strings.HasSuffix(h, "."+allowed) {
			return true
		}
	}
	return false
}

// clientTransport is a clientHTTP session's sign-in transport.
type clientTransport struct {
	s     *Session
	hosts []string
	other http.RoundTripper
	// otherVia names where `other` sends a request, for the log (task #198): "proxy" (the inbox's proxy address)
	// or "direct" (this machine's own address).
	otherVia string
}

func (clientTransport) SetFingerprint(string) {}

func (t clientTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if !HostAllowed(req.URL, t.hosts) {
		// The network's own hosts never go straight from here (that is what the app is for): plain http, another
		// port or a user part is refused instead.
		if req.URL != nil && onHosts(req.URL.Hostname(), t.hosts) {
			return nil, errors.New("refusing a sign-in request the app cannot make to " + req.URL.Host)
		}
		return t.otherRequest(req)
	}
	return t.s.clientRequest(req)
}

// otherRequest sends a sign-in request that does not go through the app, and logs where it went and what came back
// (task #198: which request of a sign-in a network's check stopped, and from which address). Never its headers, its
// body or its query: they can carry the sign-in's cookies and tokens.
func (t clientTransport) otherRequest(req *http.Request) (*http.Response, error) {
	began := time.Now()
	resp, err := t.other.RoundTrip(req)
	if t.s == nil || t.s.m == nil || t.s.Bridge == nil {
		return resp, err
	}
	ev := t.s.m.Log.Info()
	if err != nil {
		ev = t.s.m.Log.Warn().Err(err)
	}
	ev = ev.Str("session", t.s.ID).Str("network", t.s.Bridge.Net.Name).Str("via", t.otherVia).
		Str("method", req.Method).Str("host", req.URL.Host).Str("path", req.URL.Path)
	if resp != nil {
		ev = ev.Int("status", resp.StatusCode).Bool("challenge", ChallengeHeader(resp.Header))
	}
	ev.Dur("took", time.Since(began)).Msg("Login request sent from the inbox")
	return resp, err
}

// ChallengeHeader says a response is Cloudflare's check page (a "managed challenge"): Cloudflare marks it with
// cf-mitigated: challenge.
func ChallengeHeader(h http.Header) bool {
	return strings.EqualFold(strings.TrimSpace(h.Get("Cf-Mitigated")), "challenge")
}

// challengeAnswer says the app's answer is Cloudflare's check page: the header, or the page's own marker (cf_chl_opt,
// what mautrix-twitter looks for) in a body the app gave back.
func challengeAnswer(a *HTTPAnswer) bool {
	h := make(http.Header, len(a.Headers))
	for _, kv := range a.Headers {
		h.Add(kv[0], kv[1])
	}
	return ChallengeHeader(h) || bytes.Contains(a.Body, []byte("cf_chl_opt"))
}

func (s *Session) clientRequest(req *http.Request) (*http.Response, error) {
	if strings.EqualFold(req.Header.Get("Upgrade"), "websocket") {
		return nil, errors.New("a sign-in websocket cannot go through the app")
	}
	var body []byte
	if req.Body != nil {
		b, err := io.ReadAll(io.LimitReader(req.Body, MaxClientHTTPBody+1))
		_ = req.Body.Close()
		if err != nil {
			return nil, fmt.Errorf("read sign-in request body: %w", err)
		}
		if len(b) > MaxClientHTTPBody {
			return nil, errors.New("sign-in request body too large")
		}
		body = b
	}
	// One at a time: the step shows one request.
	s.reqMu.Lock()
	defer s.reqMu.Unlock()

	headers := make([][2]string, 0, len(req.Header))
	for name, values := range req.Header {
		for _, v := range values {
			headers = append(headers, [2]string{name, v})
		}
	}
	// Stable order (Go's header map has none), so the same request shows the same step.
	sort.SliceStable(headers, func(i, j int) bool { return headers[i][0] < headers[j][0] })
	request := map[string]any{"method": req.Method, "url": req.URL.String(), "headers": headers}
	if len(body) > 0 {
		request["bodyBase64"] = base64.StdEncoding.EncodeToString(body)
	}
	s.mu.Lock()
	if !active(s.status) {
		s.mu.Unlock()
		return nil, errors.New("the login session ended")
	}
	s.reqN++
	p := &pendingHTTP{id: "hachi.client_http." + strconv.Itoa(s.reqN), answer: make(chan *HTTPAnswer, 1)}
	p.step = map[string]any{"type": "http_request", "stepID": p.id, "request": request}
	s.pending = p
	s.signalLocked()
	s.mu.Unlock()

	began := time.Now()
	// Never the headers or the body: they carry the sign-in's cookies.
	s.m.Log.Info().Str("session", s.ID).Str("network", s.Bridge.Net.Name).Str("request", p.id).
		Str("method", req.Method).Str("host", req.URL.Host).Str("path", req.URL.Path).Int("body_length", len(body)).
		Msg("Login request sent to the app")

	timer := time.NewTimer(ClientHTTPWait)
	defer timer.Stop()
	var a *HTTPAnswer
	var err error
	select {
	case a = <-p.answer:
	case <-timer.C:
		err = errors.New(clientHTTPError + "the app did not answer in time")
	case <-req.Context().Done():
		err = req.Context().Err()
	case <-s.ctx.Done():
		err = fmt.Errorf("the login session ended: %w", s.ctx.Err())
	}
	if err != nil {
		s.mu.Lock()
		if s.pending == p {
			s.pending = nil
			s.signalLocked()
		}
		s.mu.Unlock()
		s.m.Log.Warn().Err(err).Str("session", s.ID).Str("request", p.id).Dur("took", time.Since(began)).Msg("Login request got no answer")
		return nil, err
	}
	if a.Failed {
		s.m.Log.Warn().Str("session", s.ID).Str("request", p.id).Str("reason", a.Message).Dur("took", time.Since(began)).Msg("Login request failed on the app")
		msg := a.Message
		if msg == "" {
			msg = "the request failed"
		}
		return nil, errors.New(clientHTTPError + msg)
	}
	s.m.Log.Info().Str("session", s.ID).Str("network", s.Bridge.Net.Name).Str("via", "phone").Str("request", p.id).
		Str("host", req.URL.Host).Str("path", req.URL.Path).Int("status", a.Status).Bool("challenge", challengeAnswer(a)).
		Int("body_length", len(a.Body)).Dur("took", time.Since(began)).Msg("Login request answered")

	h := make(http.Header, len(a.Headers))
	for _, kv := range a.Headers {
		h.Add(kv[0], kv[1])
	}
	// The app gives the body decoded (iOS undoes gzip and br): headers about the wire bytes do not apply.
	h.Del("Content-Encoding")
	h.Del("Content-Length")
	// The app follows no redirect, so its URL is the request's own; one on another host is not taken (it would
	// become the base for the next request's relative address and cookies; review of #237).
	final := req.URL
	if a.URL != "" {
		if u, perr := url.Parse(a.URL); perr == nil && HostAllowed(u, s.Bridge.Net.ClientHTTPHosts) {
			final = u
		}
	}
	return &http.Response{
		Status:        strconv.Itoa(a.Status) + " " + http.StatusText(a.Status),
		StatusCode:    a.Status,
		Proto:         clientHTTPProto,
		ProtoMajor:    1,
		Header:        h,
		Body:          io.NopCloser(bytes.NewReader(a.Body)),
		ContentLength: int64(len(a.Body)),
		Request:       &http.Request{Method: req.Method, URL: final, Header: req.Header},
	}, nil
}

// SubmitHTTP answers the current http_request step, then waits (at most MaxWait or until ctx ends) for what
// comes next: another request, the next step, or the end. The same answer posted again (a retried request) only
// waits.
func (s *Session) SubmitHTTP(ctx context.Context, stepID string, a *HTTPAnswer) error {
	if !a.Failed && (a.Status < 100 || a.Status > 599) {
		return apiErr(http.StatusBadRequest, "VALIDATION_ERROR", "status must be an HTTP status")
	}
	if len(a.Body) > MaxClientHTTPBody {
		return apiErr(http.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE", "Body too large")
	}
	s.mu.Lock()
	p := s.pending
	if p == nil || p.id != stepID {
		answered := s.lastAnswered == stepID && stepID != ""
		// Already moved on since that answer (another request, the next step, the end): nothing to wait for.
		moved := s.gen != s.answeredGen
		changed := s.changed
		s.mu.Unlock()
		if !answered {
			return apiErr(http.StatusConflict, "CONFLICT", "Not the current step")
		}
		if !moved {
			wait(ctx, changed, MaxWait)
		}
		return nil
	}
	s.pending, s.lastAnswered, s.answeredGen = nil, stepID, s.gen
	changed := s.changed
	p.answer <- a
	s.mu.Unlock()
	wait(ctx, changed, MaxWait)
	return nil
}

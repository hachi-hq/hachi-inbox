// Package login maps bridgev2 LoginProcesses onto Beeper's login-session API
// (POST /v1/bridges/{b}/login-sessions, GET/DELETE .../{s}, POST .../{s}/steps/{step}).
//
// One session per bridge runs at a time (409 otherwise) and lives at most 10 minutes. A
// display_and_wait step (QR code, pairing code) is waited on in the background for as long as it
// is shown, so the phone may act while no client is polling; POST .../steps {display_and_wait}
// holds up to 120 s for the session to change and then answers it.
package login

import (
	"context"
	"encoding/base64"
	"errors"
	"maps"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/rs/zerolog"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/status"

	"github.com/hachi-hq/hachi-inbox/bridged/internal/bridges"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/ids"
)

const (
	MaxAge     = 10 * time.Minute
	MaxWait    = 120 * time.Second
	keepEnded  = 10 * time.Minute
	startLimit = 60 * time.Second
	// settleLimit bounds how long a finished login may stay "connecting" before the session says
	// complete anyway. Beeper answers complete with a connected account.
	settleLimit = 20 * time.Second
)

// stillRunningEvery: how often a start or submit that has not come back yet logs that it is still running
// (task #158: a sign-in that hangs said nothing at all). A variable for the tests.
var stillRunningEvery = 30 * time.Second

// Session statuses (LoginSession.status).
const (
	WaitingInput   = "waiting_for_input"
	WaitingCookies = "waiting_for_cookies"
	WaitingDisplay = "waiting_for_display"
	Complete       = "complete"
	Cancelled      = "cancelled"
	Failed         = "failed"
)

// Error is an API error with an HTTP status (Beeper's {message, code}).
type Error struct {
	Status  int
	Code    string
	Message string
}

func (e *Error) Error() string { return e.Message }

func apiErr(status int, code, msg string) *Error {
	return &Error{Status: status, Code: code, Message: msg}
}

// fromErr is the package fromErr after the network's own LoginError (when it has one) says what the error means.
func (s *Session) fromErr(err error) *Error {
	if err != nil && s.Bridge != nil && s.Bridge.Net.LoginError != nil {
		err = s.Bridge.Net.LoginError(err)
	}
	return fromErr(err)
}

// fromErr turns a connector error into the session's error: RespError keeps its code.
func fromErr(err error) *Error {
	var re bridgev2.RespError
	if errors.As(err, &re) {
		st := re.StatusCode
		if st == 0 {
			st = http.StatusBadRequest
		}
		return apiErr(st, re.ErrCode, re.Err)
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return apiErr(http.StatusGatewayTimeout, "TIMEOUT", "The network did not answer in time")
	}
	return apiErr(http.StatusInternalServerError, "FI.MAU.LOGIN_FAILED", err.Error())
}

// ActionField, sent as a step's only field, asks for one of its actions in place of an answer to it ("send the code
// again"). A bridge from before this answers it as a missing field and changes nothing.
const ActionField = "hachi.action"

// Actor is a login process whose steps take actions.
type Actor interface {
	bridgev2.LoginProcessUserInput
	// Actions are those the step on show takes.
	Actions() []string
	// Act does one. On a form step it gives what comes next. On a display step Wait is running meanwhile (LinkedIn's
	// approval, "use a code instead"): Act only tells it, and Wait gives what comes next.
	Act(ctx context.Context, action string) (*bridgev2.LoginStep, error)
}

type Manager struct {
	Log zerolog.Logger
	// Account renders a finished login as a Beeper Account.
	Account func(b *bridges.Bridge, login *bridgev2.UserLogin) any
	// Connecting says a new login is still connecting; complete waits (settleLimit) for it to end.
	Connecting func(b *bridges.Bridge, login *bridgev2.UserLogin) bool
	// Now is replaceable for tests.
	Now func() time.Time

	mu       sync.Mutex
	sessions map[string]*Session
}

func NewManager(log zerolog.Logger, account func(b *bridges.Bridge, login *bridgev2.UserLogin) any) *Manager {
	return &Manager{Log: log, Account: account, Now: time.Now, sessions: map[string]*Session{}}
}

type Session struct {
	ID        string
	Bridge    *bridges.Bridge
	FlowID    string
	AccountID string
	LoginID   string

	m        *Manager
	process  bridgev2.LoginProcess
	override *bridgev2.UserLogin
	ctx      context.Context
	cancel   context.CancelFunc
	aborted  sync.Once

	mu      sync.Mutex
	status  string
	step    *bridgev2.LoginStep
	err     *Error
	login   *bridgev2.UserLogin
	waiting bool // a background Wait() is running
	busy    bool // a user_input/cookies submit is running
	changed chan struct{}

	// settling: the login is complete and finish waits for it to stop connecting (settle, at most settleLimit). The step
	// on show is still the one submitted, so View shows none (task #419: X's passcode screen came back for a few seconds
	// after it was answered, then the sign-in said connected).
	settling bool

	// Client HTTP (clienthttp.go): the sign-in's requests to the network go out through the owner's app.
	clientHTTP   bool
	reqMu        sync.Mutex   // one request at a time
	reqN         int          // requests so far (each step's ID)
	pending      *pendingHTTP // the request the app is to run, shown as the current step
	lastAnswered string       // the last request answered (a retried answer only waits)
	answeredGen  uint64       // gen when it was answered
	gen          uint64       // changes so far (signalLocked)
	expires      time.Time
	finished     time.Time
}

func active(status string) bool {
	return status == WaitingInput || status == WaitingCookies || status == WaitingDisplay
}

// Process is the session's bridgev2 login process (test control drives fakenet's).
func (s *Session) Process() bridgev2.LoginProcess { return s.process }

// Get finds a session of a bridge (nil when unknown or expired).
func (m *Manager) Get(bridgeID, sessionID string) *Session {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.gcLocked()
	s := m.sessions[sessionID]
	if s == nil || (bridgeID != "" && s.Bridge.Net.BridgeID != bridgeID) {
		return nil
	}
	return s
}

// gcLocked forgets sessions that expired or ended a while ago.
func (m *Manager) gcLocked() {
	now := m.Now()
	for id, s := range m.sessions {
		s.mu.Lock()
		expired := active(s.status) && now.After(s.expires)
		old := !active(s.status) && !s.finished.IsZero() && now.Sub(s.finished) > keepEnded
		s.mu.Unlock()
		if expired {
			// Beeper forgets an expired session (404), it does not report it failed.
			s.abort()
		}
		if expired || old {
			delete(m.sessions, id)
		}
	}
}

// Create starts a login (or a reconnect of accountID/loginID) and returns once its first step is known.
// clientHTTP says the caller's app can run the sign-in's requests (clienthttp.go): when the network takes that
// (bridges.Network.ClientHTTPHosts), its requests to its own hosts go through the app.
func (m *Manager) Create(ctx context.Context, b *bridges.Bridge, flowID, accountID, loginID string, clientHTTP bool) (*Session, error) {
	flows := b.Connector.GetLoginFlows()
	if flowID == "" {
		if len(flows) == 0 {
			return nil, apiErr(http.StatusUnprocessableEntity, "UNPROCESSABLE", "This bridge has no login flow")
		}
		flowID = flows[0].ID
	} else if !slices.ContainsFunc(flows, func(f bridgev2.LoginFlow) bool { return f.ID == flowID }) {
		return nil, apiErr(http.StatusBadRequest, "VALIDATION_ERROR", "Unknown flowID")
	}
	var override *bridgev2.UserLogin
	if accountID != "" {
		bridgeID, l, ok := ids.SplitAccount(accountID, []string{b.Net.BridgeID})
		if !ok || bridgeID != b.Net.BridgeID || (loginID != "" && loginID != l) {
			return nil, apiErr(http.StatusNotFound, "NOT_FOUND", "Account not found")
		}
		loginID = l
	}
	if loginID != "" {
		if override = b.Login(loginID); override == nil {
			return nil, apiErr(http.StatusNotFound, "NOT_FOUND", "Account not found")
		}
	}
	m.mu.Lock()
	m.gcLocked()
	for _, s := range m.sessions {
		s.mu.Lock()
		busy := s.Bridge == b && active(s.status)
		s.mu.Unlock()
		if busy {
			m.mu.Unlock()
			return nil, apiErr(http.StatusConflict, "CONFLICT", "A login session is already in progress for this bridge")
		}
	}
	sctx, cancel := context.WithTimeout(b.BR.BackgroundCtx, MaxAge)
	sctx = loginLogCtx(sctx, b.Net)
	s := &Session{
		ID: "ls_" + ids.Random(""), Bridge: b, FlowID: flowID, m: m, override: override, ctx: sctx, cancel: cancel,
		status: WaitingInput, changed: make(chan struct{}), expires: m.Now().Add(MaxAge),
		clientHTTP: clientHTTP && len(b.Net.ClientHTTPHosts) > 0,
	}
	if override != nil {
		s.LoginID, s.AccountID = string(override.ID), b.AccountID(string(override.ID))
	}
	// Registered before Start, so a second create meanwhile gets 409.
	m.sessions[s.ID] = s
	m.mu.Unlock()

	user, err := b.User(ctx)
	if err == nil {
		s.process, err = b.Connector.CreateLogin(sctx, user, flowID)
	}
	if err != nil {
		e := s.fromErr(err)
		s.fail(e)
		return nil, e
	}
	type result struct {
		step *bridgev2.LoginStep
		err  error
	}
	done := make(chan result, 1)
	s.mu.Lock()
	changed := s.changed
	s.mu.Unlock()
	go func() {
		defer func() {
			if r := recover(); r != nil {
				done <- result{err: errors.New("the login stopped unexpectedly")}
			}
		}()
		var step *bridgev2.LoginStep
		var err error
		var via bridgev2.FingerprintingRoundTripper
		if b.Net.LoginHTTP != nil {
			via = b.Net.LoginHTTP(b.DataDir)
		}
		if s.clientHTTP {
			var other http.RoundTripper = http.DefaultTransport
			// Where `other` sends a request, for the log (task #198): only DirectHTTP goes through the inbox's proxy
			// (Go's default transport reads no HACHI_META_PROXY).
			otherVia := "direct"
			if via != nil {
				other = via
				otherVia = "login-http"
			} else if b.Net.DirectHTTP != nil {
				other = b.Net.DirectHTTP()
				if proxy, perr := bridges.MetaProxy(); perr == nil && proxy != "" {
					otherVia = "proxy"
				}
			}
			via = clientTransport{s: s, hosts: b.Net.ClientHTTPHosts, other: other, otherVia: otherVia}
		}
		if p, ok := s.process.(bridgev2.LoginProcessWithParams); ok {
			step, err = p.StartWithParams(sctx, bridgev2.LoginStartParams{Override: override, HTTP: via})
		} else if p, ok := s.process.(bridgev2.LoginProcessWithOverride); ok && override != nil {
			step, err = p.StartWithOverride(sctx, override)
		} else {
			step, err = s.process.Start(sctx)
		}
		done <- result{step, err}
	}()
	began := time.Now()
	s.m.Log.Info().Str("session", s.ID).Str("network", b.Net.Name).Str("flow", flowID).Bool("client_http", s.clientHTTP).Bool("reconnect", override != nil).Msg("Login starting")
	stopWatch := s.watch("start", "", began)
	select {
	case r := <-done:
		stopWatch()
		s.logStep("started", "", r.step, r.err, time.Since(began))
		s.started(r.step, r.err)
	case <-changed:
		// The start sent a request to the app (or the session ended): answer with it, finish when it does.
		go func() {
			r := <-done
			stopWatch()
			s.logStep("started", "", r.step, r.err, time.Since(began))
			s.started(r.step, r.err)
		}()
	case <-time.After(startLimit):
		stopWatch()
		s.m.Log.Warn().Str("session", s.ID).Str("network", b.Net.Name).Str("flow", flowID).Msg("Login start timed out")
		s.fail(apiErr(http.StatusGatewayTimeout, "TIMEOUT", "The network did not answer in time"))
	}
	s.mu.Lock()
	failed := s.status == Failed
	e := s.err
	s.mu.Unlock()
	if failed && e != nil {
		return nil, e
	}
	return s, nil
}

// logStep logs what a sign-in step came back as: the next step's ID and type (a cookies step's URL and whether
// it is hidden), or the error. Never the fields that were sent (passwords, codes, cookies), and never the step's
// instructions: a Complete step's name who signed in ("Successfully logged in as +<phone>").
func (s *Session) logStep(what, from string, next *bridgev2.LoginStep, err error, took time.Duration) {
	ev := s.m.Log.Info()
	if err != nil {
		ev = s.m.Log.Warn().Err(err).Bool("retryable", retryable(err))
	}
	ev = ev.Str("session", s.ID).Str("network", s.Bridge.Net.Name).Str("flow", s.FlowID).Dur("took", took)
	if from != "" {
		ev = ev.Str("from_step", from)
	}
	if next != nil {
		ev = ev.Str("step", next.StepID).Str("type", string(next.Type))
		if next.CookiesParams != nil {
			ev = ev.Str("url", next.CookiesParams.URL).Bool("hidden", next.CookiesParams.Hidden)
		}
	}
	ev.Msg("Login " + what)
}

// signalLocked wakes everyone waiting for a change.
func (s *Session) signalLocked() {
	close(s.changed)
	s.changed = make(chan struct{})
	s.gen++
}

func (s *Session) fail(e *Error) {
	s.mu.Lock()
	if active(s.status) {
		ev := s.m.Log.Warn().Str("session", s.ID).Str("network", s.Bridge.Net.Name).Str("flow", s.FlowID).Str("code", e.Code).Str("message", e.Message)
		if s.step != nil {
			ev = ev.Str("at_step", s.step.StepID)
		}
		ev.Msg("Login failed")
		s.status, s.step, s.err, s.finished = Failed, nil, e, s.m.Now()
		s.signalLocked()
	}
	s.mu.Unlock()
	s.abort()
}

// abort stops the process and its context, once (a session that failed can be cancelled while it still stops).
func (s *Session) abort() {
	s.aborted.Do(func() {
		if s.process != nil {
			s.process.Cancel()
		}
		s.cancel()
	})
}

// finish applies a step's outcome.
func (s *Session) finish(next *bridgev2.LoginStep, err error) { s.show(next, nil, err) }

// show is finish for a step that comes with why the person is asked for it (why; nil: nothing was wrong).
func (s *Session) show(next *bridgev2.LoginStep, why *Error, err error) {
	s.mu.Lock()
	if !active(s.status) {
		s.mu.Unlock()
		return
	}
	if err == nil && next == nil {
		err = errors.New("the login gave no next step")
	}
	if err != nil {
		s.mu.Unlock()
		s.fail(s.fromErr(err))
		return
	}
	if next.Type == bridgev2.LoginStepTypeComplete {
		s.settling = true
		s.mu.Unlock()
		s.settle(next)
		s.mu.Lock()
		s.settling = false
		if !active(s.status) {
			s.mu.Unlock()
			return
		}
	}
	s.err = why
	s.step = next
	startWait := false
	switch next.Type {
	case bridgev2.LoginStepTypeUserInput:
		s.status = WaitingInput
	case bridgev2.LoginStepTypeCookies:
		s.status = WaitingCookies
	case bridgev2.LoginStepTypeDisplayAndWait:
		s.status = WaitingDisplay
		startWait = !s.waiting
		s.waiting = s.waiting || startWait
	case bridgev2.LoginStepTypeComplete:
		s.status, s.finished = Complete, s.m.Now()
		if next.CompleteParams != nil {
			s.login = next.CompleteParams.UserLogin
			if s.login == nil && next.CompleteParams.UserLoginID != "" {
				s.login = s.Bridge.Login(string(next.CompleteParams.UserLoginID))
			}
		}
	default:
		s.mu.Unlock()
		s.fail(apiErr(http.StatusNotImplemented, "UNSUPPORTED_STEP", "This sign-in needs a step hachi-bridged cannot show ("+string(next.Type)+")"))
		return
	}
	s.signalLocked()
	completed := s.status == Complete
	login := s.login
	s.mu.Unlock()
	if completed {
		s.completed(login)
	}
	if startWait {
		go s.waitLoop()
	}
}

// started applies the outcome of a start or a submit: finish, but one that gives both a form and an error the person can
// fix (a reconnect whose saved number the network refuses, a wrong PIN whose form changed) shows that form with the error.
func (s *Session) started(next *bridgev2.LoginStep, err error) {
	if next != nil && next.Type == bridgev2.LoginStepTypeUserInput && retryable(err) {
		s.show(next, s.fromErr(err), nil)
		return
	}
	s.finish(next, err)
}

// settle waits (at most settleLimit, or until the session ends) for a just-finished login to stop
// connecting, so complete carries a connected account the way Beeper's does.
func (s *Session) settle(next *bridgev2.LoginStep) {
	if s.m.Connecting == nil || next.CompleteParams == nil {
		return
	}
	login := next.CompleteParams.UserLogin
	if login == nil && next.CompleteParams.UserLoginID != "" {
		login = s.Bridge.Login(string(next.CompleteParams.UserLoginID))
	}
	if login == nil {
		return
	}
	deadline := time.Now().Add(settleLimit)
	for s.m.Connecting(s.Bridge, login) && time.Now().Before(deadline) {
		s.mu.Lock()
		ended := !active(s.status)
		s.mu.Unlock()
		if ended {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// retryable says a submit error is the user's to fix (a wrong password or code): Beeper shows the
// same step again with the error rather than failing the session.
func retryable(err error) bool {
	var re bridgev2.RespError
	return errors.As(err, &re) && re.StatusCode >= 400 && re.StatusCode < 500
}

// completed cleans up after a finished login: a reconnect that came back as another account
// logs the old one out (as bridgev2's provisioning API does), unless the network keeps both (KeepOverridden).
func (s *Session) completed(login *bridgev2.UserLogin) {
	s.cancel()
	if s.override != nil && login != nil && s.override.ID != login.ID && !s.Bridge.Net.KeepOverridden {
		s.override.Delete(s.Bridge.BR.BackgroundCtx, status.BridgeState{StateEvent: status.StateLoggedOut, Reason: "LOGIN_OVERRIDDEN"},
			bridgev2.DeleteOpts{LogoutRemote: true})
	}
}

// waitLoop runs Wait() for as long as the session shows a display step.
func (s *Session) waitLoop() {
	defer func() {
		if r := recover(); r != nil {
			s.mu.Lock()
			s.waiting = false
			s.mu.Unlock()
			s.fail(apiErr(http.StatusInternalServerError, "FI.MAU.LOGIN_FAILED", "the login stopped unexpectedly"))
		}
	}()
	for {
		s.mu.Lock()
		if s.status != WaitingDisplay {
			s.waiting = false
			s.mu.Unlock()
			return
		}
		s.mu.Unlock()
		waiter, ok := s.process.(bridgev2.LoginProcessDisplayAndWait)
		if !ok {
			s.mu.Lock()
			s.waiting = false
			s.mu.Unlock()
			s.fail(apiErr(http.StatusInternalServerError, "FI.MAU.LOGIN_FAILED", "the login cannot wait"))
			return
		}
		began := time.Now()
		next, err := waiter.Wait(s.ctx)
		if s.ctx.Err() == nil {
			s.logStep("wait ended", "", next, err, time.Since(began))
		}
		if err != nil && s.ctx.Err() != nil {
			// Cancelled or expired: the session already says so.
			s.mu.Lock()
			s.waiting = false
			s.mu.Unlock()
			return
		}
		s.mu.Lock()
		again := err == nil && next != nil && next.Type == bridgev2.LoginStepTypeDisplayAndWait
		if !again {
			s.waiting = false
		}
		s.mu.Unlock()
		s.finish(next, err)
		if !again {
			return
		}
	}
}

// Submit answers the current step. For display_and_wait it waits (at most MaxWait or until ctx
// ends) for the session to change.
func (s *Session) Submit(ctx context.Context, stepID, typ string, fields map[string]string) error {
	s.mu.Lock()
	if !active(s.status) || s.step == nil {
		s.mu.Unlock()
		return apiErr(http.StatusConflict, "CONFLICT", "The login session is not waiting for a step")
	}
	step := s.step
	if step.StepID != stepID {
		s.mu.Unlock()
		return apiErr(http.StatusConflict, "CONFLICT", "Not the current step")
	}
	if string(step.Type) != typ {
		s.mu.Unlock()
		return apiErr(http.StatusBadRequest, "VALIDATION_ERROR", "This step takes type "+string(step.Type))
	}
	changed := s.changed
	actor, _ := s.process.(Actor)
	action := fields[ActionField]
	acts := actor != nil && action != "" && len(fields) == 1
	if step.Type == bridgev2.LoginStepTypeDisplayAndWait {
		if acts && !slices.Contains(actor.Actions(), action) {
			s.mu.Unlock()
			return apiErr(http.StatusBadRequest, "VALIDATION_ERROR", "This step has no such action")
		}
		s.mu.Unlock()
		if acts {
			s.m.Log.Info().Str("session", s.ID).Str("network", s.Bridge.Net.Name).Str("flow", s.FlowID).Str("step", stepID).Str("action", action).Msg("Login step action")
			if _, err := actor.Act(s.ctx, action); err != nil {
				return s.fromErr(err)
			}
		}
		wait(ctx, changed, MaxWait)
		return nil
	}
	if s.busy {
		// The same step submitted twice (a retried request): wait for the first one.
		s.mu.Unlock()
		wait(ctx, changed, MaxWait)
		return nil
	}
	clean, verr := fields, (*Error)(nil)
	if !acts {
		clean, verr = validate(step, fields)
	} else if !slices.Contains(actor.Actions(), action) {
		verr = apiErr(http.StatusBadRequest, "VALIDATION_ERROR", "This step has no such action")
	}
	if verr != nil {
		s.mu.Unlock()
		return verr
	}
	s.busy = true
	s.mu.Unlock()
	began := time.Now()
	s.m.Log.Info().Str("session", s.ID).Str("network", s.Bridge.Net.Name).Str("flow", s.FlowID).
		Str("step", step.StepID).Str("type", string(step.Type)).Strs("fields", fieldNames(clean)).Msg("Login step submitting")
	stopWatch := s.watch("submit", step.StepID, began)
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer stopWatch()
		var next *bridgev2.LoginStep
		var err error
		func() {
			defer func() {
				if r := recover(); r != nil {
					err = errors.New("the login stopped unexpectedly")
				}
			}()
			if acts {
				next, err = actor.Act(s.ctx, action)
				return
			}
			switch step.Type {
			case bridgev2.LoginStepTypeUserInput:
				p, ok := s.process.(bridgev2.LoginProcessUserInput)
				if !ok {
					err = errors.New("the login takes no input")
					return
				}
				again := maps.Clone(clean) // the connector may take fields out of what it is given
				next, err = p.SubmitUserInput(s.ctx, clean)
				if err != nil && s.Bridge.Net.RetrySubmit != nil && s.Bridge.Net.RetrySubmit(step.StepID, err) {
					next, err = p.SubmitUserInput(s.ctx, again)
				}
			case bridgev2.LoginStepTypeCookies:
				p, ok := s.process.(bridgev2.LoginProcessCookies)
				if !ok {
					err = errors.New("the login takes no cookies")
					return
				}
				next, err = p.SubmitCookies(s.ctx, clean)
			}
		}()
		s.logStep("step submitted", step.StepID, next, err, time.Since(began))
		s.mu.Lock()
		s.busy = false
		if retryable(err) && active(s.status) && (next == nil || next.Type != bridgev2.LoginStepTypeUserInput) {
			s.err = s.fromErr(err)
			s.signalLocked()
			s.mu.Unlock()
			return
		}
		s.mu.Unlock()
		s.started(next, err)
	}()
	select {
	case <-done:
	case <-changed: // a request for the app (clienthttp.go), or the session ended
	case <-ctx.Done():
	case <-time.After(MaxWait):
	}
	return nil
}

// watch logs, every stillRunningEvery until stop is called (or the session's context ends), that a start or a
// submit has not come back yet: where a sign-in hangs, with nothing else to say so.
func (s *Session) watch(what, step string, began time.Time) (stop func()) {
	quit := make(chan struct{})
	every := stillRunningEvery
	var once sync.Once
	go func() {
		t := time.NewTicker(every)
		defer t.Stop()
		for {
			select {
			case <-quit:
				return
			case <-s.ctx.Done():
				return
			case <-t.C:
				ev := s.m.Log.Warn().Str("session", s.ID).Str("network", s.Bridge.Net.Name).Str("flow", s.FlowID).Str("what", what).Dur("running", time.Since(began))
				if step != "" {
					ev = ev.Str("step", step)
				}
				ev.Msg("Login still running")
			}
		}
	}()
	return func() { once.Do(func() { close(quit) }) }
}

// fieldNames: the ids of the fields a step was answered with, sorted (never their values).
func fieldNames(fields map[string]string) []string {
	out := slices.Collect(maps.Keys(fields))
	slices.Sort(out)
	return out
}

// loginLogCtx is a sign-in's context (session, its own timeout): for a network with LoginDebugKeep its logger also
// lets those debug messages of the connector through, but only until session ends (the connector may keep the
// logger in a client it goes on using after the sign-in). Its other debug lines and trace stay out.
func loginLogCtx(session context.Context, net bridges.Network) context.Context {
	if len(net.LoginDebugKeep) == 0 {
		return session
	}
	base := *zerolog.Ctx(session)
	if base.GetLevel() <= zerolog.DebugLevel {
		return session // debug is on anyway
	}
	hook := zerolog.HookFunc(func(e *zerolog.Event, level zerolog.Level, msg string) {
		if level < zerolog.InfoLevel && (session.Err() != nil || !slices.Contains(net.LoginDebugKeep, msg)) {
			e.Discard()
		}
	})
	return base.Level(zerolog.DebugLevel).Hook(hook).WithContext(session)
}

func wait(ctx context.Context, ch <-chan struct{}, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ch:
	case <-ctx.Done():
	case <-t.C:
	}
}

// validate checks a step's fields the way bridgev2's provisioning API does.
func validate(step *bridgev2.LoginStep, fields map[string]string) (map[string]string, *Error) {
	clean := make(map[string]string, len(fields))
	for k, v := range fields {
		clean[k] = v
	}
	switch {
	case step.UserInputParams != nil:
		for i := range step.UserInputParams.Fields {
			f := step.UserInputParams.Fields[i]
			v, ok := clean[f.ID]
			if !ok || v == "" {
				if f.Optional {
					continue
				}
				return nil, apiErr(http.StatusBadRequest, "VALIDATION_ERROR", "Missing field "+f.ID)
			}
			if f.Type == bridgev2.LoginInputFieldTypeSelect && len(f.Options) > 0 && !slices.Contains(f.Options, v) {
				return nil, apiErr(http.StatusBadRequest, "VALIDATION_ERROR", f.ID+": not one of the options")
			}
			f.FillDefaultValidate()
			cv, err := f.Validate(v)
			if err != nil {
				return nil, apiErr(http.StatusBadRequest, "VALIDATION_ERROR", f.ID+": "+err.Error())
			}
			clean[f.ID] = cv
		}
	case step.CookiesParams != nil:
		for _, f := range step.CookiesParams.Fields {
			if f.Required && clean[f.ID] == "" {
				return nil, apiErr(http.StatusBadRequest, "VALIDATION_ERROR", "Missing field "+f.ID)
			}
		}
	}
	return clean, nil
}

// Cancel stops a session. It keeps answering GET as cancelled.
func (s *Session) Cancel() {
	s.mu.Lock()
	if active(s.status) {
		s.m.Log.Info().Str("session", s.ID).Str("network", s.Bridge.Net.Name).Msg("Login cancelled")
		s.status, s.step, s.finished = Cancelled, nil, s.m.Now()
		s.signalLocked()
	}
	s.mu.Unlock()
	s.abort()
}

// View is the LoginSession body.
func (s *Session) View() map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[string]any{"bridgeID": s.Bridge.Net.BridgeID, "loginSessionID": s.ID, "status": s.status}
	if s.pending != nil && active(s.status) {
		out["status"], out["currentStep"] = WaitingRequest, s.pending.step
	} else if (s.clientHTTP && s.busy || s.settling) && active(s.status) {
		// A submit is running and its requests go through the app: between two of them (the app's answer taken,
		// the next request not asked yet) the step on show would be the one already submitted (X's cookies), which
		// a client would take as asked again. Nothing to do but wait (hachi's review of #222, 2026-11-16). The same
		// once the login is complete and settles (settling, any login: task #419).
		out["status"] = WaitingRequest
	} else if s.step != nil && active(s.status) {
		out["currentStep"] = StepJSON(s.step)
	}
	if s.status == Complete {
		step := map[string]any{"type": "complete", "instructions": "Connected"}
		if s.step != nil {
			step["stepID"] = s.step.StepID
			if s.step.Instructions != "" {
				step["instructions"] = s.step.Instructions
			}
		}
		if s.login != nil && s.m.Account != nil {
			acc := s.m.Account(s.Bridge, s.login)
			step["account"] = acc
			out["account"] = acc
			out["loginID"] = string(s.login.ID)
			out["accountID"] = s.Bridge.AccountID(string(s.login.ID))
		}
		out["currentStep"] = step
	}
	if s.AccountID != "" {
		out["accountID"] = s.AccountID
	}
	if s.LoginID != "" {
		out["loginID"] = s.LoginID
	}
	// While an answer is with the app, the refusal of the one before it is over: shown still, a second refusal that says the
	// same could not be told from the first (task #570).
	if s.err != nil && s.pending == nil && !s.busy {
		out["error"] = map[string]any{"code": s.err.Code, "message": s.err.Message}
	}
	return out
}

// StepJSON renders a bridgev2 step as a Beeper LoginStep.
func StepJSON(step *bridgev2.LoginStep) map[string]any {
	out := map[string]any{"type": string(step.Type), "stepID": step.StepID}
	if step.Instructions != "" {
		out["instructions"] = step.Instructions
	}
	switch {
	case step.UserInputParams != nil:
		fields := make([]map[string]any, 0, len(step.UserInputParams.Fields))
		for _, f := range step.UserInputParams.Fields {
			field := map[string]any{"id": f.ID, "type": string(f.Type), "label": f.Name}
			if f.Description != "" {
				field["placeholder"] = f.Description
			}
			if f.DefaultValue != "" {
				field["initialValue"] = f.DefaultValue
			}
			if f.Optional {
				field["optional"] = true
			}
			// Not in Beeper's shape: what the network accepts (X Chat's passcode: 4 digits, ^[0-9]{4}$), so a
			// page can ask for exactly that instead of guessing. The submit checks them too (validate).
			if f.MinLength > 0 {
				field["minLength"] = f.MinLength
			}
			if f.MaxLength > 0 {
				field["maxLength"] = f.MaxLength
			}
			if f.Pattern != "" && len(f.Options) == 0 {
				field["pattern"] = f.Pattern
			}
			if len(f.Options) > 0 {
				// A select (an Instagram verification method, "Retry loading inbox"): Beeper's field has no
				// options, so they go in "options", and the first is the initial value when the network gave none.
				field["options"] = f.Options
				if f.DefaultValue == "" {
					field["initialValue"] = f.Options[0]
				}
			}
			fields = append(fields, field)
		}
		out["fields"] = fields
		// Pictures that go with the form (a captcha), as data: URLs.
		var atts []map[string]any
		for _, att := range step.UserInputParams.Attachments {
			if att == nil || len(att.Content) == 0 {
				continue
			}
			mime := att.Info.MimeType
			if mime == "" {
				mime = "application/octet-stream"
			}
			item := map[string]any{"type": string(att.Type), "mimeType": mime, "url": "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(att.Content)}
			if att.FileName != "" {
				item["fileName"] = att.FileName
			}
			atts = append(atts, item)
		}
		if len(atts) > 0 {
			out["attachments"] = atts
		}
	case step.CookiesParams != nil:
		p := step.CookiesParams
		fields := make([]map[string]any, 0, len(p.Fields))
		for _, f := range p.Fields {
			field := map[string]any{"id": f.ID}
			// Not in Beeper's shape: a field the bridge can do without (Instagram's rur, shbid, mid...), so a sign-in
			// window does not wait for a cookie the site may never set. Absent: required, as Beeper's always are.
			if !f.Required {
				field["optional"] = true
			}
			if len(f.Sources) > 0 {
				src := f.Sources[0]
				kind := string(src.Type)
				if src.Type == bridgev2.LoginCookieTypeRequestHeader {
					kind = "header"
				}
				field["type"], field["name"] = kind, src.Name
			}
			fields = append(fields, field)
		}
		out["fields"] = fields
		out["url"] = p.URL
		if p.UserAgent != "" {
			out["userAgent"] = p.UserAgent
		}
		if p.WaitForURLPattern != "" {
			out["expectedFinalURLRegex"] = p.WaitForURLPattern
		}
		if p.ExtractJS != "" {
			out["extractJS"] = p.ExtractJS
		}
	case step.DisplayAndWaitParams != nil:
		p := step.DisplayAndWaitParams
		display := map[string]any{"type": string(p.Type)}
		switch p.Type {
		case bridgev2.LoginDisplayTypeEmoji:
			display["imageURL"] = p.ImageURL
		case bridgev2.LoginDisplayTypeNothing:
		default:
			display["data"] = p.Data
		}
		out["display"] = display
	}
	return out
}

// Cleanup stops every session (shutdown).
func (m *Manager) Cleanup() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, s := range m.sessions {
		s.Cancel()
		delete(m.sessions, id)
	}
}

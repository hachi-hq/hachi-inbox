package whatsapp

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"go.mau.fi/mautrix-whatsapp/pkg/connector"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types/events"
	"maunium.net/go/mautrix/bridgev2"
)

// Our own sign-in codes, beside the connector's (login_states.json lists them all). The page words each one
// (web/src/chats/connect.tsx saidBy); the English here is for a page older than its words.
const (
	codeUnreachable   = "HACHI.WHATSAPP.UNREACHABLE"
	codeTempBanned    = "HACHI.WHATSAPP.TEMP_BANNED"
	codeCutOff        = "HACHI.WHATSAPP.CUT_OFF"
	codeNumberRefused = "HACHI.WHATSAPP.NUMBER_REFUSED"
	codePasskey       = "HACHI.WHATSAPP.PASSKEY"

	// stepFinishing: the phone said yes, the account is not here yet. The connector says nothing in between, so its QR
	// code stayed on show as if nothing had been scanned.
	stepFinishing = "hachi.whatsapp.login.finishing"
)

var (
	errUnreachable = bridgev2.RespError{ErrCode: codeUnreachable, StatusCode: http.StatusBadGateway,
		Err: "WhatsApp could not be reached just now. Try again in a minute."}
	errTempBanned = bridgev2.RespError{ErrCode: codeTempBanned, StatusCode: http.StatusForbidden,
		Err: "WhatsApp has temporarily blocked this account. Open WhatsApp on your phone to see for how long."}
	errCutOff = bridgev2.RespError{ErrCode: codeCutOff, StatusCode: http.StatusBadGateway,
		Err: "WhatsApp stopped this sign-in before it finished. Try again."}
	errNumberRefused = bridgev2.RespError{ErrCode: codeNumberRefused, StatusCode: http.StatusBadRequest,
		Err: "WhatsApp did not accept this number. Check it and try again."}
	errPasskey = bridgev2.RespError{ErrCode: codePasskey, StatusCode: http.StatusNotImplemented,
		Err: "WhatsApp asked for your passkey to finish this sign-in, and Hachi can't use a passkey yet."}
	errPair = bridgev2.RespError{ErrCode: "FI.MAU.WHATSAPP.PAIR_ERROR", StatusCode: http.StatusBadGateway,
		Err: "Your phone and Hachi could not finish linking. Try again."}
)

const (
	// quickFailure: a code over sooner than this did not run out of time, the connection was cut. It is replaced once;
	// a second one in a row is said.
	quickFailure = 15 * time.Second
	// startLimit bounds a sign-in's start, a second try included: the page's own call has 15 s, and past it the owner
	// would read that the inbox is down. retryWithin: a start that failed this soon is made once more.
	startLimit  = 12 * time.Second
	retryWithin = 5 * time.Second
	// noteWait: how long after the connector's own error to wait for what WhatsApp said (events reach the connector's
	// handler first, then ours).
	noteWait = time.Second
)

// login runs the connector's WhatsApp sign-in and keeps it going where the connector gives up:
//   - codes that ran out are replaced by new ones, for as long as the session lives (login.MaxAge);
//   - a wrong number is asked for again, on a connection of its own (the connector connects at each submit, and a second
//     submit failed with "websocket is already connected", which ended the sign-in);
//   - a try that did not get through to WhatsApp is made once more;
//   - what ended it is said by a code of its own (login_states.json).
//
// Each try is a new connector process (create): a used one cannot start again.
type login struct {
	create func(ctx context.Context) (bridgev2.LoginProcess, error)

	mu        sync.Mutex
	inner     bridgev2.LoginProcess
	started   time.Time // when inner started (or asked for its code)
	ready     bool      // inner's Start returned: it has a client to stop
	cancelled bool
	notes     *notes
	phone     string // the number a code was asked for, "" on the QR flow: a new code needs it again
	wait      chan outcome
	finishing bool // stepFinishing was shown for this inner
	quick     int  // quick failures in a row
}

type outcome struct {
	step *bridgev2.LoginStep
	err  error
}

var (
	_ bridgev2.LoginProcessDisplayAndWait = (*login)(nil)
	_ bridgev2.LoginProcessUserInput      = (*login)(nil)
	_ bridgev2.LoginProcessWithOverride   = (*login)(nil)
)

func wrapLogin(first bridgev2.LoginProcess, create func(ctx context.Context) (bridgev2.LoginProcess, error)) bridgev2.LoginProcess {
	return &login{inner: first, create: create, notes: newNotes()}
}

// Connector is mautrix-whatsapp's connector with its sign-in wrapped (login).
type Connector struct{ *connector.WhatsAppConnector }

func (c *Connector) CreateLogin(ctx context.Context, user *bridgev2.User, flowID string) (bridgev2.LoginProcess, error) {
	create := func(ctx context.Context) (bridgev2.LoginProcess, error) {
		return c.WhatsAppConnector.CreateLogin(ctx, user, flowID)
	}
	first, err := create(ctx)
	if err != nil {
		return nil, err
	}
	return wrapLogin(first, create), nil
}

// notes is what WhatsApp said during one try that the connector does not pass on.
type notes struct {
	paired chan struct{} // the phone said yes
	ended  chan struct{} // WhatsApp ended it: banned says whether for a ban
	once   [2]sync.Once
	banned bool
}

func newNotes() *notes { return &notes{paired: make(chan struct{}), ended: make(chan struct{})} }

func (n *notes) hear(evt any) {
	switch evt.(type) {
	case *events.PairSuccess:
		n.once[0].Do(func() { close(n.paired) })
	case *events.TemporaryBan:
		n.once[1].Do(func() { n.banned = true; close(n.ended) })
	case *events.ConnectFailure, *events.LoggedOut:
		n.once[1].Do(func() { close(n.ended) })
	}
}

// listen hears the try's own events (the connector's client exists once Start returned).
func (n *notes) listen(p bridgev2.LoginProcess) {
	if wl, ok := p.(*connector.WALogin); ok && wl.Client != nil {
		wl.Client.AddEventHandler(n.hear)
	}
}

// codeOf is the sign-in code err carries, if any. A Matrix code (M_UNKNOWN: the connector puts one on every request to
// WhatsApp that failed) is none: it does not say what to tell the owner.
func codeOf(err error) string {
	var re bridgev2.RespError
	if errors.As(err, &re) && !strings.HasPrefix(re.ErrCode, "M_") {
		return re.ErrCode
	}
	return ""
}

func as(said bridgev2.RespError, err error) error { return fmt.Errorf("%w: %w", said, err) }

// next puts a new connector process in place of the used one and starts it.
func (l *login) next(ctx context.Context) (*bridgev2.LoginStep, error) {
	p, err := l.create(ctx)
	if err != nil {
		return nil, err
	}
	l.mu.Lock()
	old, wasReady := l.inner, l.ready
	l.inner, l.notes, l.wait, l.finishing, l.ready = p, newNotes(), nil, false, false
	l.mu.Unlock()
	if wasReady {
		old.Cancel()
	}
	return l.begin(ctx)
}

func (l *login) begin(ctx context.Context) (*bridgev2.LoginStep, error) {
	l.mu.Lock()
	p, n := l.inner, l.notes
	if l.cancelled {
		l.mu.Unlock()
		return nil, context.Canceled
	}
	l.started = time.Now()
	l.mu.Unlock()
	step, err := start(ctx, p)
	if err != nil {
		return nil, err
	}
	n.listen(p)
	l.mu.Lock()
	l.ready = true
	cancelled := l.cancelled
	l.mu.Unlock()
	if cancelled { // while it started: Cancel left it to us
		p.Cancel()
		return nil, context.Canceled
	}
	return step, nil
}

// start is the connector's Start, but an error WhatsApp answers with is returned at once: the connector only waits for
// its QR codes there, so an outdated client was a wait of 30 s and then a timeout.
func start(ctx context.Context, p bridgev2.LoginProcess) (*bridgev2.LoginStep, error) {
	wl, ok := p.(*connector.WALogin)
	if !ok {
		return p.Start(ctx)
	}
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	done := make(chan outcome, 1)
	go func() {
		step, err := p.Start(ctx)
		done <- outcome{step, err}
	}()
	select {
	case o := <-done:
		return o.step, o.err
	case <-wl.LoginComplete.GetChan():
		stop()
		o := <-done
		if o.err != nil && wl.LoginError != nil {
			return nil, wl.LoginError
		}
		return o.step, o.err
	}
}

// within says whether the try that just failed began less than d ago.
func (l *login) within(d time.Duration) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return time.Since(l.started) < d
}

func (l *login) Start(ctx context.Context) (*bridgev2.LoginStep, error) {
	limited, stop := context.WithTimeout(ctx, startLimit)
	defer stop()
	step, err := l.begin(limited)
	if err != nil && codeOf(err) == "" && limited.Err() == nil && l.within(retryWithin) {
		step, err = l.next(limited)
	}
	if err != nil {
		return nil, l.connectError(ctx, err)
	}
	return step, nil
}

// StartWithOverride signs an account in again: on the phone flow its number is known, so the code is asked for at once.
func (l *login) StartWithOverride(ctx context.Context, old *bridgev2.UserLogin) (*bridgev2.LoginStep, error) {
	step, err := l.Start(ctx)
	if err != nil || old == nil || step.StepID != connector.LoginStepIDPhoneNumber {
		return step, err
	}
	code, err := l.SubmitUserInput(ctx, map[string]string{"phone_number": "+" + string(old.ID)})
	if codeOf(err) == codeNumberRefused {
		return step, nil // the number changed: the form asks for it
	}
	return code, err
}

// connectError words an error met while reaching WhatsApp or asking it for a code.
func (l *login) connectError(ctx context.Context, err error) error {
	if codeOf(err) != "" || errors.Is(ctx.Err(), context.Canceled) {
		return err
	}
	var iq *whatsmeow.IQError
	if errors.As(err, &iq) && iq.Code >= 400 && iq.Code < 500 {
		return as(errNumberRefused, err)
	}
	return as(errUnreachable, err)
}

// checkNumber is whatsmeow's own check of a number (PairPhone), made before anything connects.
func checkNumber(phone string) error {
	digits := strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, phone)
	if len(digits) <= 6 {
		return connector.ErrPhoneNumberTooShort
	} else if strings.HasPrefix(digits, "0") {
		return connector.ErrPhoneNumberIsNotInternational
	}
	return nil
}

func (l *login) SubmitUserInput(ctx context.Context, input map[string]string) (*bridgev2.LoginStep, error) {
	phone := input["phone_number"]
	if err := checkNumber(phone); err != nil {
		return nil, err
	}
	step, err := l.askCode(ctx, phone)
	if err != nil && codeOf(err) == "" && ctx.Err() == nil {
		var iq *whatsmeow.IQError
		if !errors.As(err, &iq) && l.within(quickFailure) {
			if _, err = l.next(ctx); err == nil {
				step, err = l.askCode(ctx, phone)
			}
		}
	}
	if err == nil {
		l.mu.Lock()
		l.phone = phone
		l.mu.Unlock()
		return step, nil
	}
	err = l.connectError(ctx, err)
	var re bridgev2.RespError
	if errors.As(err, &re) && re.StatusCode < 500 && ctx.Err() == nil {
		// The form stays for another number: that needs a process that has not connected yet.
		if _, nerr := l.next(ctx); nerr != nil {
			return nil, as(errUnreachable, nerr)
		}
	}
	return nil, err
}

func (l *login) askCode(ctx context.Context, phone string) (*bridgev2.LoginStep, error) {
	l.mu.Lock()
	p := l.inner
	l.started = time.Now()
	l.mu.Unlock()
	in, ok := p.(bridgev2.LoginProcessUserInput)
	if !ok {
		return nil, errors.New("the login takes no input")
	}
	return in.SubmitUserInput(ctx, map[string]string{"phone_number": phone})
}

func (l *login) Wait(ctx context.Context) (*bridgev2.LoginStep, error) {
	l.mu.Lock()
	p, n, wait, finishing := l.inner, l.notes, l.wait, l.finishing
	if wait == nil {
		wait = make(chan outcome, 1)
		l.wait = wait
		go func() {
			defer func() {
				if r := recover(); r != nil {
					wait <- outcome{err: fmt.Errorf("the login stopped unexpectedly: %v", r)}
				}
			}()
			w, ok := p.(bridgev2.LoginProcessDisplayAndWait)
			if !ok {
				wait <- outcome{err: errors.New("the login cannot wait")}
				return
			}
			step, err := w.Wait(ctx)
			wait <- outcome{step, err}
		}()
	}
	l.mu.Unlock()
	paired := n.paired
	if finishing {
		paired = nil
	}
	select {
	case <-paired:
		l.mu.Lock()
		l.finishing = true
		l.mu.Unlock()
		return &bridgev2.LoginStep{
			Type: bridgev2.LoginStepTypeDisplayAndWait, StepID: stepFinishing,
			Instructions:         "Your phone is linked. Connecting…",
			DisplayAndWaitParams: &bridgev2.LoginDisplayAndWaitParams{Type: bridgev2.LoginDisplayTypeNothing},
		}, nil
	case o := <-wait:
		l.mu.Lock()
		l.wait = nil
		l.mu.Unlock()
		if o.err == nil && o.step != nil && o.step.Type == bridgev2.LoginStepTypeWebAuthn {
			return nil, errPasskey
		}
		if o.err == nil || ctx.Err() != nil {
			return o.step, o.err
		}
		if codeOf(o.err) == connector.ErrLoginTimeout.ErrCode && !finishing {
			return l.renew(ctx, o.err)
		}
		return nil, waitError(n, o.err)
	}
}

// renew shows a new code in place of one that ran out.
func (l *login) renew(ctx context.Context, ranOut error) (*bridgev2.LoginStep, error) {
	quick := l.within(quickFailure)
	l.mu.Lock()
	if quick {
		l.quick++
	} else {
		l.quick = 0
	}
	again, phone := l.quick < 2, l.phone
	l.mu.Unlock()
	if !again {
		return nil, as(errUnreachable, ranOut)
	}
	step, err := l.next(ctx)
	if err == nil && phone != "" {
		step, err = l.askCode(ctx, phone)
	}
	if err != nil {
		return nil, l.connectError(ctx, err)
	}
	return step, nil
}

// waitError words what ended a sign-in while its code was on show, or after the phone said yes.
func waitError(n *notes, err error) error {
	switch code := codeOf(err); code {
	case connector.ErrUnexpectedDisconnect.ErrCode:
		select {
		case <-n.ended:
			if n.banned {
				return as(errTempBanned, err)
			}
		case <-time.After(noteWait):
		}
		return as(errCutOff, err)
	case errPair.ErrCode:
		return as(errPair, err)
	case "", connector.ErrLoginTimeout.ErrCode:
		return as(errCutOff, err)
	default:
		return err
	}
}

func (l *login) Cancel() {
	l.mu.Lock()
	p, ready := l.inner, l.ready
	l.cancelled = true
	l.mu.Unlock()
	if ready {
		p.Cancel()
	}
}

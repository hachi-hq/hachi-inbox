package telegram

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	"github.com/hachi-hq/hachi-inbox/bridged/third_party/mautrix-telegram/pkg/connector"
	"github.com/hachi-hq/hachi-inbox/bridged/third_party/mautrix-telegram/pkg/connector/ids"
	"go.mau.fi/mautrix-telegram/pkg/gotd/bin"
	"go.mau.fi/mautrix-telegram/pkg/gotd/crypto"
	"go.mau.fi/mautrix-telegram/pkg/gotd/telegram"
	"go.mau.fi/mautrix-telegram/pkg/gotd/telegram/auth"
	"go.mau.fi/mautrix-telegram/pkg/gotd/telegram/auth/qrlogin"
	"go.mau.fi/mautrix-telegram/pkg/gotd/telegram/updates"
	"go.mau.fi/mautrix-telegram/pkg/gotd/tg"
	"go.mau.fi/mautrix-telegram/pkg/gotd/tgerr"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/bridgev2/status"

	"github.com/hachi-hq/hachi-inbox/bridged/internal/localmatrix"
)

// requestLimit bounds one request to Telegram, a move to another of its data centers included.
const requestLimit = 20 * time.Second

// errLost: a request got no answer from Telegram (as against an answer that refuses it).
var errLost = errors.New("no answer from Telegram")

// conn is one connection to Telegram that nobody is signed in on yet (tgConn; a fake in the tests).
type conn interface {
	SendCode(ctx context.Context, phone string) (tg.AuthSentCodeClass, error)
	ResendCode(ctx context.Context, phone, hash string) (tg.AuthSentCodeClass, error)
	SignIn(ctx context.Context, phone, code, hash string) error
	Password(ctx context.Context, password string) error
	// QR shows codes until one is used (or it fails); scanned is called when the phone said yes.
	QR(ctx context.Context, show func(url string), scanned func()) error
	// Dead: the connection ended for good (one that is only cut comes back by itself).
	Dead() bool
	// Close ends the connection and gives its session, signed in or not.
	Close() connector.UserLoginSession
}

// requests are the sign-in's requests to Telegram.
type requests struct {
	api  *tg.Client
	auth *auth.Client
	qr   qrlogin.QR
	yes  chan struct{} // Telegram says the QR code was accepted (updateLoginToken)
}

func newRequests(via tg.Invoker, id int, hash string, migrate func(context.Context, int) error) requests {
	api := tg.NewClient(limited{via})
	return requests{
		api: api, auth: auth.NewClient(api, crypto.DefaultRand(), id, hash),
		qr: qrlogin.NewQR(api, id, hash, qrlogin.Options{Migrate: func(ctx context.Context, dc int) error {
			if err := migrate(ctx, dc); err != nil {
				return fmt.Errorf("%w: %w", errLost, err)
			}
			return nil
		}}),
		yes: make(chan struct{}, 1),
	}
}

// limited gives each request its own time limit, makes one that Telegram failed on (its 500s say "repeat the call") once
// more, and tells no answer apart from a refusal.
type limited struct{ next tg.Invoker }

func (l limited) Invoke(ctx context.Context, in bin.Encoder, out bin.Decoder) error {
	ctx, stop := context.WithTimeout(ctx, requestLimit)
	defer stop()
	err := l.next.Invoke(ctx, in, out)
	if e, ok := tgerr.As(err); ok && e.Code >= 500 {
		err = l.next.Invoke(ctx, in, out)
	}
	if _, ok := tgerr.As(err); err != nil && !ok {
		return fmt.Errorf("%w: %w", errLost, err)
	}
	return err
}

func (r requests) SendCode(ctx context.Context, phone string) (tg.AuthSentCodeClass, error) {
	return r.auth.SendCode(ctx, phone, auth.SendCodeOptions{})
}

func (r requests) ResendCode(ctx context.Context, phone, hash string) (tg.AuthSentCodeClass, error) {
	return r.api.AuthResendCode(ctx, &tg.AuthResendCodeRequest{PhoneNumber: phone, PhoneCodeHash: hash})
}

func (r requests) SignIn(ctx context.Context, phone, code, hash string) error {
	_, err := r.auth.SignIn(ctx, phone, code, hash)
	return err
}

func (r requests) Password(ctx context.Context, password string) error {
	_, err := r.auth.Password(ctx, password)
	if tgerr.Is(err, "SRP_ID_INVALID") {
		// What the check is made from had changed in between: asked for again (Password does that).
		_, err = r.auth.Password(ctx, password)
	}
	return err
}

func (r requests) QR(ctx context.Context, show func(url string), scanned func()) error {
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	accepted := make(chan struct{})
	go func() {
		select {
		case <-r.yes:
			scanned()
			close(accepted)
		case <-ctx.Done():
		}
	}()
	_, err := r.qr.Auth(ctx, accepted, func(_ context.Context, token qrlogin.Token) error {
		show(token.URL())
		return nil
	})
	var move *qrlogin.MigrationNeededError
	if errors.As(err, &move) {
		// The code was accepted just as it was being renewed, by an account of another data center.
		_, err = r.qr.Import(ctx)
	}
	return err
}

type tgConn struct {
	requests
	session *connector.UserLoginSession
	stop    context.CancelFunc
	done    chan struct{}
}

func (c *tgConn) Dead() bool {
	select {
	case <-c.done:
		return true
	default:
		return false
	}
}

func (c *tgConn) Close() connector.UserLoginSession {
	c.stop()
	<-c.done // it writes the session while it runs
	return *c.session
}

// dial connects to Telegram as the connector's own sign-in does (its makeClient, which is not exported). life bounds the
// connection, ctx only the wait for it. session: a connection's session to go on with, or an empty one.
func (c *Connector) dial(ctx, life context.Context, session connector.UserLoginSession) (conn, error) {
	cfg := &c.Config
	resolver, err := connector.GetProxyResolver(cfg.ProxyConfig)
	if err != nil {
		return nil, err
	}
	out := &tgConn{session: &session, done: make(chan struct{})}
	dispatcher := tg.NewUpdateDispatcher()
	dispatcher.OnLoginToken(func(context.Context, tg.Entities, *tg.UpdateLoginToken) error {
		select {
		case out.yes <- struct{}{}:
		default:
		}
		return nil
	})
	client := telegram.NewClient(cfg.APIID, cfg.APIHash, telegram.Options{
		Resolver:             resolver,
		PublicKeys:           c.keys,
		CustomSessionStorage: out.session,
		Device: telegram.DeviceConfig{
			DeviceModel: cfg.DeviceInfo.DeviceModel, SystemVersion: cfg.DeviceInfo.SystemVersion, AppVersion: cfg.DeviceInfo.AppVersion,
			SystemLangCode: cfg.DeviceInfo.SystemLangCode, LangCode: cfg.DeviceInfo.LangCode,
		},
		UpdateHandler: updates.New(updates.Config{Handler: dispatcher}),
		NoUpdates:     true,
	})
	out.requests = newRequests(client, cfg.APIID, cfg.APIHash, client.MigrateTo)
	life, out.stop = context.WithCancel(life)
	ready := make(chan struct{})
	var ended error
	go func() {
		defer close(out.done)
		ended = client.Run(life, func(ctx context.Context) error {
			close(ready)
			<-ctx.Done()
			return ctx.Err()
		})
	}()
	select {
	case <-ready:
		return out, nil
	case <-out.done:
		out.stop()
		if _, ok := tgerr.As(ended); ok {
			return nil, ended
		}
		return nil, fmt.Errorf("%w: %w", errLost, errors.Join(ended, life.Err()))
	case <-ctx.Done():
		out.stop()
		return nil, fmt.Errorf("%w: %w", errLost, ctx.Err())
	}
}

// add makes the account of a session that is signed in. What the connector does then (the account's row, its first sync,
// takeout) is not exported, so the session goes in by its "manual" flow, which is: it connects with the session, asks who
// it is, and does the rest. HACHI offers that flow to nobody (FlowOrder).
func (c *Connector) add(ctx context.Context, user *bridgev2.User, session connector.UserLoginSession, flowID, phone string) (*bridgev2.LoginStep, error) {
	input, err := manualInput(session)
	if err != nil {
		return nil, err
	}
	p, err := c.TelegramConnector.CreateLogin(ctx, user, connector.LoginFlowIDManual)
	if err != nil {
		return nil, err
	}
	select { // one at a time: LoadUserLogin knows the account being added only by its method, "manual"
	case c.turn <- struct{}{}:
		defer func() { <-c.turn }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	now := &adding{method: flowID, phone: phone, session: session, states: make(chan status.BridgeState, 16)}
	c.adding.Store(now)
	defer c.adding.Store(nil)
	step, err := p.(bridgev2.LoginProcessUserInput).SubmitUserInput(ctx, input)
	if err == nil {
		err = signedOut(ctx, now.states, now.taken)
	}
	if err != nil {
		return nil, err
	}
	return step, nil
}

// adding is the account add is making.
type adding struct {
	method, phone string // how it really signed in; the number is what a reconnect sends
	session       connector.UserLoginSession
	id            atomic.Pointer[networkid.UserLoginID] // once it is known
	states        chan status.BridgeState               // what its connection reports
	taken         func(context.Context) bool            // Telegram took its session (firstAnswer); nil: not known
}

// signedOut waits (stateLimit at most) for a new account's first connection, and is Telegram's refusal when it ended the
// session right there: "connected" would be wrong. The account's row stays, asking to sign in again; trying again uses it.
//
// "Connected" alone does not settle it: the connector says so once Telegram told it who this is, while its first request
// for updates is still out, and that one's refusal can come a moment later. So the account is added once it is connected
// and that request was answered too (taken). Being cut meanwhile settles nothing: the connection comes back by itself.
func signedOut(ctx context.Context, states <-chan status.BridgeState, taken func(context.Context) bool) error {
	ctx, stop := context.WithTimeout(ctx, stateLimit)
	defer stop()
	look := time.NewTicker(takenEvery)
	defer look.Stop()
	// taken reads the database, on the side: a slow read holds up neither the limit nor a refusal.
	answer := make(chan bool, 1)
	connecting, connected := false, false
	answered, asking, due := taken == nil, false, true
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-look.C:
			due = true
		case answered = <-answer:
			asking = false
		case s := <-states:
			switch s.StateEvent {
			case status.StateConnecting:
				connecting = true
			case status.StateConnected:
				connected = connecting // before that, it is still the connection it had (a reconnect)
			case status.StateTransientDisconnect:
			case status.StateBadCredentials:
				if !connecting {
					continue
				}
				if why, _ := s.Info["go_error"].(string); strings.Contains(why, "USER_DEACTIVATED") {
					return tgerr.New(401, "USER_DEACTIVATED")
				}
				return tgerr.New(401, "AUTH_KEY_UNREGISTERED")
			default:
				if connecting {
					return nil
				}
			}
		}
		if connected && answered && len(states) == 0 { // a refusal already heard comes first
			return nil
		}
		if connected && !answered && !asking && due {
			asking, due = true, false
			go func() { answer <- taken(ctx) }()
		}
	}
}

// firstAnswer says whether Telegram answered the first request for updates of an account being added: the connector saves
// where they stand only then. It makes that request where nothing is saved yet, or a place of zero. An account added again
// with a place saved goes on from there without it: nil, its being connected is all there is to go by.
func firstAnswer(ctx context.Context, login *bridgev2.UserLogin) func(context.Context) bool {
	client, ok := login.Client.(*connector.TelegramClient)
	id, err := ids.ParseUserLoginID(login.ID)
	if !ok || err != nil || client.ScopedStore == nil {
		return nil
	}
	ctx, stop := context.WithTimeout(ctx, stateLimit)
	defer stop()
	before, found, err := client.ScopedStore.GetState(ctx, id)
	if err == nil && found && before.Pts != 0 {
		return nil
	}
	return func(ctx context.Context) bool {
		now, found, err := client.ScopedStore.GetState(ctx, id)
		return err == nil && found && now != before // the answer has Telegram's date, so it differs from a zero place
	}
}

// Init is the connector's; add also hears what an account's connection reports.
func (c *Connector) Init(bridge *bridgev2.Bridge) {
	c.TelegramConnector.Init(bridge)
	m, ok := bridge.Matrix.(*localmatrix.Matrix)
	if !ok {
		return
	}
	next := m.Hooks.BridgeState
	m.Hooks.BridgeState = func(ctx context.Context, state *status.BridgeState) {
		if next != nil {
			next(ctx, state)
		}
		if now := c.adding.Load(); now != nil {
			if id := now.id.Load(); id != nil && *id == state.RemoteID {
				select {
				case now.states <- *state:
				default:
				}
			}
		}
	}
}

// LoadUserLogin is the connector's. bridgev2 calls it for a new account before it is saved or connects, so this is where
// one that add makes gets how it signed in: the manual flow would have it down as "manual", with no number. Its session is
// put in anew too: the manual flow's is still being written by the connection it was checked on, which nobody waits for.
func (c *Connector) LoadUserLogin(ctx context.Context, login *bridgev2.UserLogin) error {
	var now *adding
	if meta, ok := login.Metadata.(*connector.UserLoginMetadata); ok && meta.LoginMethod == connector.LoginFlowIDManual {
		if now = c.adding.Load(); now != nil {
			meta.LoginMethod, meta.LoginPhone, meta.Session = now.method, now.phone, now.session
			now.id.Store(&login.ID)
		}
	}
	err := c.TelegramConnector.LoadUserLogin(ctx, login)
	if err == nil && now != nil {
		now.taken = firstAnswer(ctx, login) // the connection it had is closed by now, the new one not yet open
	}
	return err
}

func manualInput(session connector.UserLoginSession) (map[string]string, error) {
	if !session.HasAuthKey() || session.Datacenter == 0 {
		return nil, errors.New("the sign-in left no session")
	}
	if session.ServerAddress == "" {
		// The manual flow wants one, but the client never fills it in nor connects by it (it goes by the data center).
		session.ServerAddress = fmt.Sprintf("dc%d", session.Datacenter)
	}
	raw, err := json.Marshal(session)
	if err != nil {
		return nil, err
	}
	return map[string]string{connector.LoginStepIDManualSession: string(raw)}, nil
}

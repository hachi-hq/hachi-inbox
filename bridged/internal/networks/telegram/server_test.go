package telegram

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/hex"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hachi-hq/hachi-inbox/bridged/third_party/mautrix-telegram/pkg/connector"
	"go.mau.fi/mautrix-telegram/pkg/gotd/exchange"
	"go.mau.fi/mautrix-telegram/pkg/gotd/telegram/updates"
	"go.mau.fi/mautrix-telegram/pkg/gotd/tg"
	"go.mau.fi/mautrix-telegram/pkg/gotd/tgerr"
	"go.mau.fi/mautrix-telegram/pkg/gotd/tgtest"
	"go.mau.fi/mautrix-telegram/pkg/gotd/tgtest/services/config"
	"go.mau.fi/mautrix-telegram/pkg/gotd/transport"
	"maunium.net/go/mautrix/bridgev2"

	"github.com/hachi-hq/hachi-inbox/bridged/internal/app"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/bridges"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/logcode/logtest"
)

const token = "test-token-0123456789"

// server is a Telegram on this machine (gotd's test server), reached through a SOCKS proxy that brings every address to it.
type server struct {
	proxy string
	key   exchange.PublicKey

	mu       sync.Mutex
	asked    []string
	accepted bool            // the phone took the QR code
	password bool            // the account has two-step verification
	revoked  string          // the session is ended once the account is added: Telegram's word for it
	hold     func()          // waited for before the first request for updates is answered
	waiting  *tgtest.Session // who shows it
	srv      *tgtest.Server
}

func (s *server) note(what string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.asked = append(s.asked, what)
}

// scan is the phone taking the QR code.
func (s *server) scan(t *testing.T) {
	s.mu.Lock()
	s.accepted = true
	who := *s.waiting
	s.mu.Unlock()
	if err := s.srv.SendUpdates(context.Background(), who, &tg.UpdateLoginToken{}); err != nil {
		t.Fatal(err)
	}
}

func telegramHere(t *testing.T) *server {
	t.Helper()
	private, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	s := &server{}
	self := &tg.User{ID: 4242, AccessHash: 1, FirstName: "Test", Username: "tester", Self: true}
	signedIn := &tg.AuthAuthorization{User: self}
	d := tgtest.NewDispatcher()
	d.HandleFunc(tg.AuthSendCodeRequestTypeID, func(srv *tgtest.Server, req *tgtest.Request) error {
		var r tg.AuthSendCodeRequest
		if err := r.Decode(req.Buf); err != nil {
			return err
		}
		s.note("send " + r.PhoneNumber)
		if r.PhoneNumber == "+15550100" {
			return tgerr.New(406, "PHONE_NUMBER_INVALID")
		}
		out := &tg.AuthSentCode{Type: &tg.AuthSentCodeTypeApp{Length: 5}, PhoneCodeHash: "h1"}
		out.SetNextType(&tg.AuthCodeTypeSMS{})
		return srv.SendResult(req, out)
	})
	d.HandleFunc(tg.AuthResendCodeRequestTypeID, func(srv *tgtest.Server, req *tgtest.Request) error {
		var r tg.AuthResendCodeRequest
		if err := r.Decode(req.Buf); err != nil {
			return err
		}
		s.note("resend " + r.PhoneNumber + " " + r.PhoneCodeHash)
		return srv.SendResult(req, &tg.AuthSentCode{Type: &tg.AuthSentCodeTypeSMS{Length: 5}, PhoneCodeHash: "h2"})
	})
	d.HandleFunc(tg.AuthSignInRequestTypeID, func(srv *tgtest.Server, req *tgtest.Request) error {
		var r tg.AuthSignInRequest
		if err := r.Decode(req.Buf); err != nil {
			return err
		}
		s.note("code " + r.PhoneCode + " " + r.PhoneCodeHash)
		if r.PhoneCode != "40718" {
			return tgerr.New(400, "PHONE_CODE_INVALID")
		}
		if s.password {
			return tgerr.New(401, "SESSION_PASSWORD_NEEDED")
		}
		return srv.SendResult(req, signedIn)
	})
	d.HandleFunc(tg.AuthExportLoginTokenRequestTypeID, func(srv *tgtest.Server, req *tgtest.Request) error {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.accepted {
			return srv.SendResult(req, &tg.AuthLoginTokenSuccess{Authorization: signedIn})
		}
		s.waiting = &req.Session
		return srv.SendResult(req, &tg.AuthLoginToken{Expires: int(time.Now().Add(time.Minute).Unix()), Token: []byte("token")})
	})
	d.HandleFunc(tg.AccountGetPasswordRequestTypeID, func(srv *tgtest.Server, req *tgtest.Request) error {
		p := &tg.AccountPassword{HasPassword: true, NewAlgo: &tg.PasswordKdfAlgoUnknown{}, NewSecureAlgo: &tg.SecurePasswordKdfAlgoUnknown{}, SecureRandom: make([]byte, 256)}
		p.SetSRPID(7)
		p.SetSRPB(append([]byte{1}, make([]byte, 255)...))
		p.SetCurrentAlgo(&tg.PasswordKdfAlgoSHA256SHA256PBKDF2HMACSHA512iter100000SHA256ModPow{
			Salt1: []byte("salt1"), Salt2: []byte("salt2"), G: 3, P: prime(t),
		})
		return srv.SendResult(req, p)
	})
	tries := 0
	d.HandleFunc(tg.AuthCheckPasswordRequestTypeID, func(srv *tgtest.Server, req *tgtest.Request) error {
		s.note("password")
		// Which one is right is not worked out here: the first is wrong, the next one right.
		if tries++; tries == 1 {
			return tgerr.New(400, "PASSWORD_HASH_INVALID")
		}
		return srv.SendResult(req, signedIn)
	})
	d.HandleFunc(tg.UpdatesGetStateRequestTypeID, func(srv *tgtest.Server, req *tgtest.Request) error {
		answer := func() error {
			if s.revoked != "" {
				return srv.SendErr(req, tgerr.New(401, s.revoked))
			}
			return srv.SendResult(req, &tg.UpdatesState{Pts: 1, Qts: 1, Date: 1, Seq: 1})
		}
		if s.hold == nil {
			return answer()
		}
		go func() { s.hold(); _ = answer() }() // the connection's other requests are answered meanwhile
		return nil
	})
	d.Vector(tg.UsersGetUsersRequestTypeID, self)
	config.NewService(&tg.Config{DCOptions: []tg.DCOption{{ID: 2, IPAddress: "127.0.0.1", Port: 443}}}, &tg.CDNConfig{}).Register(d)
	d.Fallback(tgtest.HandlerFunc(func(*tgtest.Server, *tgtest.Request) error { return tgerr.New(400, "NOT_IN_THIS_TEST") }))

	s.srv = tgtest.NewServer(tgtest.NewPrivateKey(private), tgtest.UnpackInvoke(d), tgtest.ServerOptions{DC: 2})
	s.key = s.srv.Key()
	proxy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(context.Background())
	var open sync.WaitGroup
	open.Go(func() {
		for {
			c, err := proxy.Accept()
			if err != nil {
				return
			}
			open.Go(func() {
				defer c.Close()
				if greet(c) == nil {
					// One Serve for each connection: the client tries a data center's addresses side by side and drops
					// the slower ones, and a dropped one ends a Serve.
					_ = s.srv.Serve(ctx, transport.Listen(&one{c: c}))
				}
			})
		}
	})
	t.Cleanup(func() { stop(); proxy.Close(); open.Wait() })
	s.proxy = proxy.Addr().String()
	return s
}

// prime is the one Telegram's password check goes by (the client refuses one that is not a safe prime).
func prime(t *testing.T) []byte {
	p, err := hex.DecodeString("C71CAEB9C6B1C9048E6C522F70F13F73980D40238E3E21C14934D037563D930F" +
		"48198A0AA7C14058229493D22530F4DBFA336F6E0AC925139543AED44CCE7C37" +
		"20FD51F69458705AC68CD4FE6B6B13ABDC9746512969328454F18FAF8C595F64" +
		"2477FE96BB2A941D5BCD1D4AC8CC49880708FA9B378E3C4F3A9060BEE67CF9A4" +
		"A4A695811051907E162753B56B0F6B410DBA74D8A84B2A14B3144E0EF1284754" +
		"FD17ED950D5965B4B9DD46582DB1178D169C6BC465B0D6FF9CA3928FEF5B9AE4" +
		"E418FC15E83EBEA0F87FA9FF5EED70050DED2849F47BF959D956850CE929851F" +
		"0D8115F635B105EE2E4E15D04B2454BF6F4FADF034B10403119CD8E3B92FCC5B")
	if err != nil {
		t.Error(err)
	}
	return p
}

// greet answers a SOCKS5 client: connected, wherever it asked to go.
func greet(c net.Conn) error {
	head := make([]byte, 2)
	if _, err := io.ReadFull(c, head); err != nil {
		return err
	}
	_, _ = io.CopyN(io.Discard, c, int64(head[1]))
	_, _ = c.Write([]byte{5, 0})
	ask := make([]byte, 4)
	if _, err := io.ReadFull(c, ask); err != nil {
		return err
	}
	_, _ = io.CopyN(io.Discard, c, map[byte]int64{1: 6, 4: 18}[ask[3]])
	_, err := c.Write([]byte{5, 0, 0, 1, 0, 0, 0, 0, 0, 0})
	return err
}

// one is a listener with one connection.
type one struct {
	c    net.Conn
	done bool
}

func (o *one) Accept() (net.Conn, error) {
	if o.done {
		return nil, net.ErrClosed
	}
	o.done = true
	return o.c, nil
}
func (o *one) Close() error   { return o.c.Close() }
func (o *one) Addr() net.Addr { return o.c.LocalAddr() }

type session struct {
	LoginSessionID, Status, AccountID string
	CurrentStep                       struct {
		Type, StepID string
		Display      struct{ Type, Data string }
		Fields       []struct {
			ID, Type             string
			MinLength, MaxLength int
		}
	}
	Error *struct{ Code, Message string }
}

// bridged is hachi-bridged with the Telegram network, signing in at s.
type bridged struct {
	t   *testing.T
	url string
	app *app.App
	id  string
}

func bridgedAt(t *testing.T, s *server) *bridged {
	t.Helper()
	t.Setenv("HACHI_TELEGRAM_API_HASH", "0123456789abcdef0123456789abcdef")
	n := Network()
	n.NewConnector = func() (bridgev2.NetworkConnector, error) {
		c, err := newConnector()
		if err != nil {
			return nil, err
		}
		tc := c.(*Connector)
		tc.keys = []exchange.PublicKey{s.key}
		tc.Config.ProxyConfig = connector.ProxyConfig{Type: "socks5", Address: s.proxy}
		return tc, nil
	}
	a, err := app.New(app.Options{DataDir: t.TempDir(), Listen: "127.0.0.1:0", Token: token, Networks: []bridges.Network{n},
		Log: logtest.New(t, nil, "15550177", "15550178", "15550100", "tester", "4242")}) // the number, name and ID: not in the inbox's log
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	if err = a.StartBridges(context.Background()); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(a.Handler())
	t.Cleanup(srv.Close)
	return &bridged{t: t, url: srv.URL, app: a}
}

func (b *bridged) call(method, path string, body, out any) int {
	b.t.Helper()
	raw, _ := json.Marshal(body)
	req, _ := http.NewRequest(method, b.url+path, strings.NewReader(string(raw)))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		b.t.Fatal(err)
	}
	defer res.Body.Close()
	_ = json.NewDecoder(res.Body).Decode(out)
	return res.StatusCode
}

const sessions = "/v1/bridges/local-telegram/login-sessions"

func (b *bridged) start(body map[string]string) (s session) {
	b.t.Helper()
	if st := b.call("POST", sessions, body, &s); st != http.StatusOK {
		b.t.Fatalf("start: %d %+v", st, s)
	}
	b.id = s.LoginSessionID
	return s
}

func (b *bridged) submit(step string, fields map[string]string) (s session, status int) {
	b.t.Helper()
	status = b.call("POST", sessions+"/"+b.id+"/steps/"+url.PathEscape(step), map[string]any{"type": "user_input", "fields": fields}, &s)
	return s, status
}

func (b *bridged) complete() {
	b.t.Helper()
	var s session
	for end := time.Now().Add(40 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		b.call("GET", sessions+"/"+b.id, nil, &s)
		if s.Status == "complete" {
			return
		} else if s.Status == "failed" {
			break
		}
	}
	b.t.Fatalf("not complete: %+v %+v", s, s.Error)
}

// The account is really added by the connector, from the session our own sign-in made.
func (b *bridged) hasAccount(method, phone string) {
	b.t.Helper()
	// As saved: the live one's session is the running connection's to write.
	login, err := b.app.Bridges[0].BR.DB.UserLogin.GetByID(b.t.Context(), "4242")
	if err != nil || login == nil {
		b.t.Fatal("no account", err)
	}
	meta := login.Metadata.(*connector.UserLoginMetadata)
	if meta.LoginMethod != method || meta.LoginPhone != phone || !meta.Session.HasAuthKey() || login.RemoteName != "tester" {
		b.t.Fatalf("method %q phone %q key %v name %q", meta.LoginMethod, meta.LoginPhone, meta.Session.HasAuthKey(), login.RemoteName)
	}
}

func TestPhoneSignInOnARealConnection(t *testing.T) {
	srv := telegramHere(t)
	b := bridgedAt(t, srv)
	s := b.start(map[string]string{"flowID": "phone"})
	number, code := connector.LoginStepIDPhoneNumber, connector.LoginStepIDCode

	s, _ = b.submit(number, map[string]string{number: "+15550100"})
	if s.CurrentStep.StepID != number || s.Error == nil || s.Error.Code != codeNumberInvalid {
		t.Fatalf("refused number: %+v %+v", s, s.Error)
	}
	s, _ = b.submit(number, map[string]string{number: "+15550177"})
	if s.CurrentStep.StepID != stepCodeApp || s.Error != nil || s.CurrentStep.Fields[0].MinLength != 5 || s.CurrentStep.Fields[0].MaxLength != 5 {
		t.Fatalf("code: %+v %+v", s, s.Error)
	}
	if _, status := b.submit(stepCodeApp, map[string]string{"hachi.action": "delete"}); status != http.StatusBadRequest {
		t.Fatalf("an unknown action: %d", status)
	}
	if _, status := b.submit(stepCodeApp, map[string]string{}); status != http.StatusBadRequest {
		t.Fatalf("nothing typed: %d", status)
	}
	s, _ = b.submit(stepCodeApp, map[string]string{"hachi.action": "resend"})
	if s.CurrentStep.StepID != stepCodeSMS || s.Error != nil {
		t.Fatalf("sent again: %+v %+v", s, s.Error)
	}
	s, _ = b.submit(stepCodeSMS, map[string]string{code: "11111"})
	if s.CurrentStep.StepID != stepCodeSMS || s.Error == nil || s.Error.Code != codeCodeInvalid {
		t.Fatalf("wrong code: %+v %+v", s, s.Error)
	}
	s, _ = b.submit(stepCodeSMS, map[string]string{"hachi.action": "change-number"})
	if s.CurrentStep.StepID != number || s.Error != nil {
		t.Fatalf("change number: %+v %+v", s, s.Error)
	}
	_, _ = b.submit(number, map[string]string{number: "+15550178"})
	s, _ = b.submit(stepCodeApp, map[string]string{code: "40718"})
	if s.Status != "complete" && s.CurrentStep.StepID != stepFinishing && s.CurrentStep.StepID != "" {
		t.Fatalf("after the code: %+v %+v", s, s.Error)
	}
	b.complete()
	b.hasAccount("phone", "+15550178")
	want := []string{"send +15550100", "send +15550177", "resend +15550177 h1", "code 11111 h2", "send +15550178", "code 40718 h1"}
	srv.mu.Lock()
	defer srv.mu.Unlock()
	if !slices.Equal(srv.asked, want) {
		t.Fatalf("asked %q", srv.asked)
	}
}

func TestQRSignInOnARealConnection(t *testing.T) {
	srv := telegramHere(t)
	b := bridgedAt(t, srv)
	s := b.start(map[string]string{"flowID": "qr"})
	if s.CurrentStep.StepID != connector.LoginStepIDShowQR || !strings.HasPrefix(s.CurrentStep.Display.Data, "tg://login?token=") {
		t.Fatalf("%+v", s)
	}
	srv.scan(t)
	b.complete()
	b.hasAccount("qr", "")
}

func TestTwoStepPasswordOnARealConnection(t *testing.T) {
	srv := telegramHere(t)
	srv.password = true
	b := bridgedAt(t, srv)
	b.start(map[string]string{"flowID": "phone"})
	number, password := connector.LoginStepIDPhoneNumber, connector.LoginStepIDPassword
	_, _ = b.submit(number, map[string]string{number: "+15550177"})
	s, _ := b.submit(stepCodeApp, map[string]string{connector.LoginStepIDCode: "40718"})
	if s.CurrentStep.StepID != password || s.Error != nil {
		t.Fatalf("after the code: %+v %+v", s, s.Error)
	}
	s, _ = b.submit(password, map[string]string{password: "not it"})
	if s.CurrentStep.StepID != password || s.Error == nil || s.Error.Code != connector.ErrInvalidPassword.ErrCode {
		t.Fatalf("wrong password: %+v %+v", s, s.Error)
	}
	_, _ = b.submit(password, map[string]string{password: "it"})
	b.complete()
	b.hasAccount("phone", "+15550177")
}

// over waits for the sign-in's end, whichever it is.
func (b *bridged) over() (s session) {
	b.t.Helper()
	for end := time.Now().Add(30 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if b.call("GET", sessions+"/"+b.id, nil, &s); s.Status == "failed" || s.Status == "complete" {
			return s
		}
	}
	b.t.Fatalf("not over: %+v", s)
	return s
}

// connected waits for the account to be shown connected ("backfilling" once its history is being fetched too).
func (b *bridged) connected() {
	for end := time.Now().Add(8 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		var accounts []struct{ AccountID, Status string }
		b.call("GET", "/v1/accounts", nil, &accounts)
		for _, a := range accounts {
			if a.AccountID == "local-telegram_4242" && (a.Status == "connected" || a.Status == "backfilling") {
				return
			}
		}
	}
	b.t.Error("never shown connected")
}

// Telegram takes the sign-in, then ends the session as the account first connects: that is not "connected", also when the
// refusal comes after the account was reported connected.
func TestSignedOutRightAwayOnARealConnection(t *testing.T) {
	for name, c := range map[string]struct {
		revoked   string
		connected bool // the refusal waits for the account to be reported connected
		zero      bool // its updates were saved before, at zero: Telegram is asked all the same
		want      string
	}{
		"at once":                       {"AUTH_KEY_UNREGISTERED", false, false, codeSignedOut},
		"once connected":                {"AUTH_KEY_UNREGISTERED", true, false, codeSignedOut},
		"deactivated, once connected":   {"USER_DEACTIVATED", true, false, codeDeactivated},
		"once connected, saved at zero": {"AUTH_KEY_UNREGISTERED", true, true, codeSignedOut},
	} {
		t.Run(name, func(t *testing.T) {
			srv := telegramHere(t)
			srv.revoked = c.revoked
			b := bridgedAt(t, srv)
			if c.zero {
				b.saved(updates.State{})
			}
			if c.connected {
				srv.hold = func() {
					b.connected()
					time.Sleep(200 * time.Millisecond) // time to be wrong in: "connected" is all there is to hear
				}
			}
			b.start(map[string]string{"flowID": "qr"})
			srv.scan(t)
			if s := b.over(); s.Status != "failed" || s.Error == nil || s.Error.Code != c.want {
				t.Fatalf("%+v %+v", s, s.Error)
			}
		})
	}
}

// saved puts where the account's updates stand, as an earlier sign-in left it.
func (b *bridged) saved(at updates.State) {
	b.t.Helper()
	store := b.app.Bridges[0].BR.Network.(*Connector).Store.GetScopedStore(4242)
	if err := store.SetState(b.t.Context(), 4242, at); err != nil {
		b.t.Fatal(err)
	}
}

// Signing in where the account's updates were saved before. From a real place the connector goes on without asking Telegram
// for one, so being connected is enough; at zero it asks, and that answer is waited for.
func TestSignInWithUpdatesSavedOnARealConnection(t *testing.T) {
	for name, c := range map[string]struct {
		at    updates.State
		asked int32
	}{
		"at zero":      {updates.State{}, 1},
		"a real place": {updates.State{Pts: 7, Qts: 1, Date: 1, Seq: 1}, 0},
	} {
		t.Run(name, func(t *testing.T) {
			srv := telegramHere(t)
			var asked atomic.Int32
			srv.hold = func() { asked.Add(1) }
			b := bridgedAt(t, srv)
			b.saved(c.at)
			b.start(map[string]string{"flowID": "qr"})
			srv.scan(t)
			began := time.Now()
			b.complete()
			if took := time.Since(began); took > stateLimit/2 || asked.Load() != c.asked {
				t.Fatalf("took %s, asked %d times", took, asked.Load())
			}
			b.hasAccount("qr", "")
		})
	}
}

// Signing in again.
func TestSignInAgainOnARealConnection(t *testing.T) {
	srv := telegramHere(t)
	b := bridgedAt(t, srv)
	for range 2 {
		b.start(map[string]string{"flowID": "qr"})
		srv.scan(t)
		began := time.Now()
		b.complete()
		if took := time.Since(began); took > stateLimit/2 {
			t.Fatalf("took %s", took)
		}
		b.hasAccount("qr", "")
		srv.mu.Lock()
		srv.accepted = false
		srv.mu.Unlock()
	}
}

// A reconnect whose saved number Telegram does not take: the form, with why, in the start's own answer.
func TestReconnectWithARefusedNumber(t *testing.T) {
	srv := telegramHere(t)
	b := bridgedAt(t, srv)
	b.start(map[string]string{"flowID": "qr"})
	srv.scan(t)
	b.complete()
	login := b.app.Bridges[0].Login("4242")
	login.Metadata.(*connector.UserLoginMetadata).LoginPhone = "+15550100"
	s := b.start(map[string]string{"flowID": "phone", "accountID": "local-telegram_4242"})
	if s.CurrentStep.StepID != connector.LoginStepIDPhoneNumber || s.Error == nil || s.Error.Code != codeNumberInvalid {
		t.Fatalf("%+v %+v", s, s.Error)
	}
	b.call("DELETE", sessions+"/"+b.id, nil, nil)
}

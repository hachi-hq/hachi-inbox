package messenger

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/rs/zerolog"
	"go.mau.fi/mautrix-meta/pkg/connector"
	"go.mau.fi/mautrix-meta/pkg/metaid"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"

	"github.com/hachi-hq/hachi-inbox/bridged/internal/bridges"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/networks/messenger/metalogin"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/store"
)

// answers is a synthetic Meta: every request gets the same status, or none gets through.
type answers struct {
	status int
	n      int
}

func (a *answers) SetFingerprint(string) {}
func (a *answers) RoundTrip(req *http.Request) (*http.Response, error) {
	a.n++
	if a.status == 0 {
		return nil, errors.New("error from client: synthetic")
	}
	return &http.Response{StatusCode: a.status, Status: http.StatusText(a.status), Proto: "HTTP/1.1", Header: http.Header{}, Body: io.NopCloser(strings.NewReader("synthetic")), Request: req}, nil
}

// begin starts the default sign-in on a real bridge, whose requests all go to a.
func begin(t *testing.T, a *answers) (*bridgev2.LoginStep, error) {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	b, err := bridges.Open(Network(), dir, st, zerolog.Nop(), bridges.Hooks{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(b.Stop)
	if err = b.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	user, err := b.User(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	p, err := b.Connector.CreateLogin(t.Context(), user, FlowOrder[0])
	if err != nil {
		t.Fatal(err)
	}
	l, ok := p.(*metalogin.Login)
	if !ok {
		t.Fatalf("%T", p)
	}
	return l.StartWithParams(t.Context(), bridgev2.LoginStartParams{HTTP: a})
}

func code(err error) (string, int) {
	var re bridgev2.RespError
	errors.As(err, &re)
	return re.ErrCode, re.StatusCode
}

type pinHistory struct {
	problem connector.PINProblem
	left    int
}

func (p *pinHistory) PINProblem() (connector.PINProblem, int) { return p.problem, p.left }

func TestPINSteps(t *testing.T) {
	const id = "fi.mau.meta.history_pin"
	h := &pinHistory{}
	pin := &pinSteps{history: h}
	given := &bridgev2.LoginStep{StepID: id, Instructions: "The connector's words.\n\nEnter your PIN"}
	for _, tc := range []struct {
		problem connector.PINProblem
		left    int
		code    string
	}{
		{"", 0, ""},
		{connector.PINWrong, 4, "HACHI.META.PIN_WRONG.4"},
		{connector.PINWrong, 1, "HACHI.META.PIN_LAST_TRY"},
		{connector.PINNotChecked, 0, "HACHI.META.PIN_NOT_CHECKED"},
		{connector.PINRestoreFailed, 0, "HACHI.META.PIN_RESTORE_FAILED"},
		{connector.PINUnconfirmed, 0, "HACHI.META.PIN_UNCONFIRMED"},
		{connector.PINNotSaved, 0, "HACHI.META.PIN_NOT_SAVED"},
	} {
		h.problem, h.left = tc.problem, tc.left
		step, err := pin.step(given)
		c, st := code(err)
		if step == nil || step.StepID != id || step.Instructions != given.Instructions || c != tc.code || (err != nil && (st != 400 || err.Error() == "")) {
			t.Errorf("%s: %+v, %v", tc.problem, step, err)
		}
	}
	// Not read at the start: a step of its own, whose id stays, so that a wrong PIN is the same step again.
	h.problem = connector.PINUnread
	if step, err := pin.step(given); err != nil || step.StepID != stepPINUnread || !strings.HasSuffix(step.StepID, "history_pin") {
		t.Fatal(step, err)
	}
	h.problem, h.left = connector.PINWrong, 2
	if step, err := pin.step(given); step.StepID != stepPINUnread || err == nil {
		t.Fatal(step, err)
	}
	if given.StepID != id {
		t.Fatal("the connector's step was changed")
	}
}

// The real connector under metalogin: the first page is asked of Facebook at the start, and what stops it there has a code.
func TestStartAgainstNoFacebook(t *testing.T) {
	for _, tc := range []struct {
		status int
		code   string
	}{
		{0, "HACHI.META.UNREACHABLE"},
		{http.StatusTooManyRequests, "FI.MAU.META_RATE_LIMITED"},
		{http.StatusBadRequest, "HACHI.META.STOPPED"},
	} {
		a := &answers{status: tc.status}
		step, err := begin(t, a)
		if c, st := code(err); step != nil || c != tc.code || st != 502 || a.n != 1 || strings.Contains(err.Error(), "synthetic") {
			t.Errorf("%d: %v, %v, %d requests", tc.status, step, err, a.n)
		}
	}
}

func TestReconnectName(t *testing.T) {
	login := func(meta any) *bridgev2.UserLogin {
		return &bridgev2.UserLogin{UserLogin: &database.UserLogin{ID: "1", Metadata: meta}}
	}
	if n := savedName(login(&metaid.UserLoginMetadata{LoginName: "someone"})); n != "someone" {
		t.Error(n)
	}
	if n := savedName(login(&metaid.UserLoginMetadata{})); n != "" {
		t.Error(n)
	}
	if n := savedName(login(nil)); n != "" {
		t.Error(n)
	}
}

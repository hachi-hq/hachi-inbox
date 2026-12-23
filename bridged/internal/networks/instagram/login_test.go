package instagram

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/rs/zerolog"
	"go.mau.fi/mautrix-meta/pkg/igconnector"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/status"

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
func begin(t *testing.T, a *answers, override *bridgev2.UserLogin) (*metalogin.Login, *bridgev2.LoginStep) {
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
	step, err := l.StartWithParams(t.Context(), bridgev2.LoginStartParams{HTTP: a, Override: override})
	if err != nil {
		t.Fatal(err)
	}
	return l, step
}

func code(err error) (string, int) {
	var re bridgev2.RespError
	errors.As(err, &re)
	return re.ErrCode, re.StatusCode
}

func details() map[string]string {
	return map[string]string{"username": "someone", "password": "synthetic"}
}

// The real connector under metalogin: what stays, what ends, and that the password can be sent again after it stayed.
func TestSignInAgainstNoInstagram(t *testing.T) {
	a := &answers{}
	l, step := begin(t, a, nil)
	if step.StepID != igconnector.LoginStepIDCredentials {
		t.Fatal(step.StepID)
	}
	for try := range 2 {
		before := a.n
		step, err := l.SubmitUserInput(t.Context(), details())
		if c, st := code(err); step != nil || c != "HACHI.META.UNREACHABLE" || st != 400 || a.n == before {
			t.Fatalf("try %d: %v, %v, %d requests", try, step, err, a.n-before)
		}
	}
	a.status = http.StatusTooManyRequests
	if _, err := l.SubmitUserInput(t.Context(), details()); err == nil {
		t.Fatal("no error")
	} else if c, st := code(err); c != "FI.MAU.META_RATE_LIMITED" || st != 502 {
		t.Fatal(err)
	}
}

func TestSignInWithAnAnswerNobodyKnows(t *testing.T) {
	a := &answers{status: http.StatusBadRequest}
	l, _ := begin(t, a, nil)
	_, err := l.SubmitUserInput(t.Context(), details())
	if c, st := code(err); c != "HACHI.META.STOPPED" || st != 502 || strings.Contains(err.Error(), "synthetic") {
		t.Fatal(err)
	}
}

func TestReconnectHasTheUsername(t *testing.T) {
	old := &bridgev2.UserLogin{UserLogin: &database.UserLogin{ID: "1", RemoteProfile: status.RemoteProfile{Username: "someone"}}}
	_, step := begin(t, &answers{}, old)
	if f := step.UserInputParams.Fields; f[0].ID != "username" || f[0].DefaultValue != "someone" || f[1].DefaultValue != "" {
		t.Fatalf("%+v", f)
	}
}

// Only the credentials step's no-reason CAA error is sent twice; a wrong password or another step is not.
func TestResubmit(t *testing.T) {
	caa := bridgev2.RespError{ErrCode: "FI.MAU.META_CAA_FAILED", Err: "Instagram couldn't complete this sign-in step. Try again.", StatusCode: 400}
	if Network().RetrySubmit != nil {
		t.Error("the bridge would send the password once more by itself")
	}
	for _, c := range []struct {
		step string
		err  error
		want bool
	}{
		{igconnector.LoginStepIDCredentials, caa, true},
		{igconnector.LoginStepIDCredentials, fmt.Errorf("wrapped: %w", caa), true},
		{igconnector.LoginStepIDCredentials, bridgev2.RespError{ErrCode: "FI.MAU.META_INVALID_CREDENTIALS", Err: "Invalid username or password", StatusCode: 400}, false},
		{igconnector.LoginStepIDCredentials, errors.New("plain"), false},
		{"fi.mau.meta.instagram.caa.email_password", caa, false},
	} {
		if got := resubmit(c.step, c.err); got != c.want {
			t.Errorf("resubmit(%s, %v) = %v, want %v", c.step, c.err, got, c.want)
		}
	}
}

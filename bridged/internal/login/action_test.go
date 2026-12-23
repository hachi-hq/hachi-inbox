package login

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"maunium.net/go/mautrix/bridgev2"

	"github.com/hachi-hq/hachi-inbox/bridged/internal/bridges"
)

func codeForm(id string) *bridgev2.LoginStep {
	return &bridgev2.LoginStep{Type: bridgev2.LoginStepTypeUserInput, StepID: id, UserInputParams: &bridgev2.LoginUserInputParams{
		Fields: []bridgev2.LoginInputDataField{{Type: bridgev2.LoginInputFieldType2FACode, ID: "code", Name: "Code"}},
	}}
}

// plainProcess takes answers only; actingProcess also takes one action.
type plainProcess struct{ got []string }

func (p *plainProcess) Start(context.Context) (*bridgev2.LoginStep, error) { return codeForm("a"), nil }
func (p *plainProcess) Cancel()                                            {}
func (p *plainProcess) SubmitUserInput(_ context.Context, in map[string]string) (*bridgev2.LoginStep, error) {
	p.got = append(p.got, "answer "+in["code"])
	return codeForm("b"), nil
}

type actingProcess struct{ plainProcess }

func (p *actingProcess) Actions() []string { return []string{"resend"} }
func (p *actingProcess) Act(_ context.Context, action string) (*bridgev2.LoginStep, error) {
	p.got = append(p.got, "action "+action)
	return codeForm("a"), nil
}

func session(p bridgev2.LoginProcess) *Session {
	ctx, cancel := context.WithCancel(context.Background())
	return &Session{
		ID: "s1", Bridge: &bridges.Bridge{Net: bridges.Network{BridgeID: "local-telegram"}}, m: &Manager{Log: zerolog.Nop(), Now: time.Now},
		process: p, ctx: ctx, cancel: cancel, status: WaitingInput, step: codeForm("a"), changed: make(chan struct{}),
	}
}

// Task #570: a form step's action goes to the process in place of an answer, and only one the step on show takes.
func TestActions(t *testing.T) {
	p := &actingProcess{}
	s := session(p)
	send := func(fields map[string]string) error { return s.Submit(t.Context(), "a", "user_input", fields) }
	if err := send(map[string]string{ActionField: "resend"}); err != nil || len(p.got) != 1 || p.got[0] != "action resend" {
		t.Fatal(err, p.got)
	}
	for _, fields := range []map[string]string{{ActionField: "other"}, {ActionField: ""}} {
		if err := send(fields); err == nil || len(p.got) != 1 {
			t.Fatalf("%v: %v %v", fields, err, p.got)
		}
	}
	// With an answer beside it, it is no action.
	_ = send(map[string]string{ActionField: "resend", "code": "1"})
	for _, g := range p.got[1:] {
		if g != "answer 1" {
			t.Fatal(p.got)
		}
	}
	// A process that takes none refuses it as a missing field, as a bridge from before actions does.
	plain := &plainProcess{}
	s = session(plain)
	if err := send(map[string]string{ActionField: "resend"}); err == nil || len(plain.got) != 0 || s.View()["status"] != WaitingInput {
		t.Fatal(err, plain.got, s.View())
	}
}

// waitingProcess shows a display step whose Wait ends when the action comes.
type waitingProcess struct {
	plainProcess
	told chan string
}

func (p *waitingProcess) Actions() []string { return []string{"use-code"} }
func (p *waitingProcess) Act(_ context.Context, action string) (*bridgev2.LoginStep, error) {
	p.told <- action
	return nil, nil
}
func (p *waitingProcess) Wait(ctx context.Context) (*bridgev2.LoginStep, error) {
	select {
	case <-p.told:
		return codeForm("b"), nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// Task #570 (LinkedIn's approval): a display step's action is told to the process while it waits, and the submit answers
// with the step the wait then gives.
func TestActionOnADisplayStep(t *testing.T) {
	p := &waitingProcess{told: make(chan string, 1)}
	s := session(p)
	s.finish(&bridgev2.LoginStep{Type: bridgev2.LoginStepTypeDisplayAndWait, StepID: "w", DisplayAndWaitParams: &bridgev2.LoginDisplayAndWaitParams{Type: bridgev2.LoginDisplayTypeNothing}}, nil)
	t.Cleanup(s.cancel)
	if err := s.Submit(t.Context(), "w", "display_and_wait", map[string]string{ActionField: "other"}); err == nil || s.View()["status"] != WaitingDisplay {
		t.Fatal(err, s.View())
	}
	if err := s.Submit(t.Context(), "w", "display_and_wait", map[string]string{ActionField: "use-code"}); err != nil {
		t.Fatal(err)
	}
	if v := s.View(); v["status"] != WaitingInput || v["currentStep"].(map[string]any)["stepID"] != "b" {
		t.Fatal(v)
	}
}

// A start that gives a form and why the person must fill it in shows both; any other error ends it.
func TestStartedWithAFormAndAnError(t *testing.T) {
	refused := bridgev2.RespError{ErrCode: "TEST.REFUSED", Err: "x", StatusCode: http.StatusBadRequest}
	s := session(&plainProcess{})
	s.step = nil
	s.started(codeForm("a"), refused)
	if v := s.View(); v["status"] != WaitingInput || v["currentStep"].(map[string]any)["stepID"] != "a" || s.err == nil || s.err.Code != "TEST.REFUSED" {
		t.Fatalf("%v %v", v, s.err)
	}
	for _, err := range []error{errors.New("x"), bridgev2.RespError{ErrCode: "TEST.OVER", StatusCode: http.StatusBadGateway}} {
		s = session(&plainProcess{})
		s.started(codeForm("a"), err)
		if active(s.status) {
			t.Fatalf("%v: %v", err, s.View())
		}
	}
}

// refusingProcess gives a form and an error a 4xx says the person can fix.
type refusingProcess struct {
	plainProcess
	next *bridgev2.LoginStep
}

func (p *refusingProcess) SubmitUserInput(context.Context, map[string]string) (*bridgev2.LoginStep, error) {
	return p.next, bridgev2.RespError{ErrCode: "TEST.WRONG", Err: "x", StatusCode: http.StatusBadRequest}
}

// Task #570: a refused submit that gives a form (a captcha's new picture, X's other passcode step) shows that one with the
// error; with none the form on show stays.
func TestRefusedSubmitWithAForm(t *testing.T) {
	for want, next := range map[string]*bridgev2.LoginStep{"a": nil, "b": codeForm("b")} {
		s := session(&refusingProcess{next: next})
		if err := s.Submit(t.Context(), "a", "user_input", map[string]string{"code": "1"}); err != nil {
			t.Fatal(err)
		}
		v := s.View()
		if v["status"] != WaitingInput || v["currentStep"].(map[string]any)["stepID"] != want || v["error"].(map[string]any)["code"] != "TEST.WRONG" {
			t.Fatal(want, v)
		}
	}
}

// slowProcess refuses every answer, once it is let go on.
type slowProcess struct {
	plainProcess
	on chan struct{}
}

func (p *slowProcess) SubmitUserInput(context.Context, map[string]string) (*bridgev2.LoginStep, error) {
	<-p.on
	return codeForm("a"), bridgev2.RespError{ErrCode: "TEST.WRONG", Err: "wrong", StatusCode: http.StatusBadRequest}
}

// Task #570: the same refusal twice, the second learnt from a poll: between them the form is there with no error.
func TestNoOldErrorWhileAnAnswerIsWithTheApp(t *testing.T) {
	p := &slowProcess{on: make(chan struct{})}
	s := session(p)
	for range 2 {
		done := make(chan struct{})
		go func() {
			defer close(done)
			_ = s.Submit(t.Context(), "a", "user_input", map[string]string{"code": "1"})
		}()
		for busy := false; !busy; {
			s.mu.Lock()
			busy = s.busy
			s.mu.Unlock()
		}
		if v := s.View(); v["error"] != nil || v["currentStep"].(map[string]any)["stepID"] != "a" {
			t.Fatal("while it runs:", v)
		}
		p.on <- struct{}{}
		<-done
		if v := s.View(); v["error"].(map[string]any)["code"] != "TEST.WRONG" {
			t.Fatal("refused:", v)
		}
	}
}

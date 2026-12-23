package connector

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"go.mau.fi/util/exsync"
	"maunium.net/go/mautrix/bridgev2"

	"go.mau.fi/mautrix-meta/pkg/messagix/loginerrors"
	"go.mau.fi/mautrix-meta/pkg/messagix/securehistory"
	"go.mau.fi/mautrix-meta/pkg/messagix/types"
	"go.mau.fi/mautrix-meta/pkg/metaid"
)

func hachiHistoryLogin() *MessengerHistoryLogin {
	client := &MetaClient{LoginMeta: &metaid.UserLoginMetadata{}, e2eeConnectWaiter: exsync.NewEvent()}
	login := &bridgev2.UserLogin{Log: zerolog.Nop(), Client: client}
	client.UserLogin = login
	return &MessengerHistoryLogin{historyComplete: &bridgev2.LoginStep{CompleteParams: &bridgev2.LoginCompleteParams{UserLogin: login}}}
}

// Task:571: encrypted chats never connected (Meta refused the device), so the PIN was never sent: the
// screen says that, not that the PIN or the restore failed.
func TestHachiPINStepSaysThePINWasNotChecked(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	input := map[string]string{"pin": "123456"}
	step, err := hachiHistoryLogin().SubmitUserInput(ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	if step.StepID != "fi.mau.meta.history_pin" || !strings.HasPrefix(step.Instructions, historyNotConnectedMessage+"\n\n") {
		t.Fatalf("%s: %q", step.StepID, step.Instructions)
	}
	if _, kept := input["pin"]; kept || strings.Contains(step.Instructions, "123456") {
		t.Fatal("the PIN was kept")
	}
}

// Both "not checked" messages carry the words Hachi's screen looks for, and a signed-out account is still seen through one.
func TestHachiPINUncheckedError(t *testing.T) {
	for _, m := range []string{historyNotConnectedMessage, historyBackupUnreadMessage} {
		if !strings.Contains(m, "PIN wasn't checked") {
			t.Errorf("%q", m)
		}
	}
	if err := error(&historyPINUncheckedError{historyBackupUnreadMessage, types.ErrPleaseLogIn}); !errors.Is(err, types.ErrPleaseLogIn) {
		t.Fatal("ErrPleaseLogIn is lost")
	}
}

// Task #570: why the PIN is asked again is said apart from the words, and a reset PIN is checked against its new backup.
func TestHachiPINProblem(t *testing.T) {
	left := func(n int) error {
		return fmt.Errorf("x: %w", &securehistory.RecoveryError{Code: "synthetic", AttemptsRemaining: &n})
	}
	for _, tc := range []struct {
		name     string
		err      error
		device   *securehistory.Device
		problem  PINProblem
		left     int
		locked   bool
		readAnew bool
	}{
		{"wrong", left(3), nil, PINWrong, 3, false, true},
		{"last", left(1), nil, PINWrong, 1, false, true},
		{"locked", left(0), nil, PINLocked, 0, true, true},
		{"not checked", &historyPINUncheckedError{historyBackupUnreadMessage, errors.New("synthetic")}, nil, PINNotChecked, 0, false, false},
		{"unconfirmed", errors.New("synthetic"), &securehistory.Device{}, PINUnconfirmed, 0, false, true},
		{"anything else", errors.New("synthetic"), nil, PINRestoreFailed, 0, false, true},
	} {
		m := hachiHistoryLogin()
		m.historyBackup = &securehistory.Backup{}
		client := m.historyComplete.CompleteParams.UserLogin.Client.(*MetaClient)
		client.LoginMeta.HistoryDevice = tc.device
		step, err := m.historyRestoreFailed(client, tc.err)
		if tc.locked != errors.Is(err, loginerrors.HistoryPINLimit) || tc.locked != (step == nil) {
			t.Errorf("%s: %v, %v", tc.name, step, err)
		}
		if problem, n := m.PINProblem(); problem != tc.problem || n != tc.left {
			t.Errorf("%s: %s, %d left", tc.name, problem, n)
		}
		if tc.readAnew != (m.historyBackup == nil) {
			t.Errorf("%s: the backup read anew: %v", tc.name, m.historyBackup == nil)
		}
	}
	// A PIN of the wrong shape says nothing about the last one.
	m := hachiHistoryLogin()
	m.pinProblem = PINWrong
	if _, err := m.SubmitUserInput(t.Context(), map[string]string{"pin": "12"}); err != nil {
		t.Fatal(err)
	}
	if problem, _ := m.PINProblem(); problem != "" {
		t.Error(problem)
	}
}

// The name typed stays with the account, also through a sign-in on the website, which does not know it.
func TestHachiLoginName(t *testing.T) {
	if n := loginNameOf(t.Context()); n != "" {
		t.Fatal(n)
	}
	if n := loginNameOf(WithLoginName(t.Context(), "someone")); n != "someone" {
		t.Fatal(n)
	}
	meta := &metaid.UserLoginMetadata{LoginName: "someone"}
	meta.CopyFrom(&metaid.UserLoginMetadata{})
	if meta.LoginName != "someone" {
		t.Fatal("lost")
	}
	meta.CopyFrom(&metaid.UserLoginMetadata{LoginName: "another"})
	if meta.LoginName != "another" {
		t.Fatal(meta.LoginName)
	}
}

package connector

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"go.mau.fi/util/exsync"
	"maunium.net/go/mautrix/bridgev2"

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

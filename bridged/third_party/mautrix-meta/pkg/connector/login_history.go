package connector

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"time"

	"maunium.net/go/mautrix/bridgev2"

	"go.mau.fi/mautrix-meta/pkg/messagix/httpclient"
	"go.mau.fi/mautrix-meta/pkg/messagix/loginerrors"
	"go.mau.fi/mautrix-meta/pkg/messagix/securehistory"
	"go.mau.fi/mautrix-meta/pkg/messagix/types"
	"go.mau.fi/mautrix-meta/pkg/metaid"
)

type MessengerHistoryLogin struct {
	historyComplete *bridgev2.LoginStep
	historyBackup   *securehistory.Backup
	historyRestored bool

	// hachi patch: login_hachi.go
	pinProblem   PINProblem
	pinTriesLeft int
}

var historyPINPattern = regexp.MustCompile(`^[0-9]{6}$`)

// hachi patch (task:571): a restore that stopped before the PIN went to Messenger says so. Before, every
// failure read "Couldn't restore encrypted history", so an owner whose PIN was never looked at tried it again and again.
// Hachi's sign-in screen (web/src/chats/connect.tsx) knows these by "PIN wasn't checked".
const (
	historyNotConnectedMessage  = "Messenger isn't ready for encrypted chats on Hachi yet, so your PIN wasn't checked. Try again in a few minutes, or leave the PIN empty to finish signing in."
	historyBackupUnreadMessage  = "Couldn't reach your saved Messenger history, so your PIN wasn't checked. Try again in a few minutes, or leave the PIN empty to finish signing in."
	historyRestoreFailedMessage = "Couldn't restore encrypted history. You can leave the PIN empty to finish signing in."
)

// historyPINUncheckedError is a restore's failure before its PIN was sent to Messenger; message is for the owner.
type historyPINUncheckedError struct {
	message string
	err     error
}

func (e *historyPINUncheckedError) Error() string { return "PIN not checked: " + e.err.Error() }
func (e *historyPINUncheckedError) Unwrap() error { return e.err }

func historyPINStep(message string) *bridgev2.LoginStep {
	instructions := "Enter your Messenger secure storage PIN to restore encrypted chat history. Leave it empty to continue without restoring history."
	if message != "" {
		instructions = message + "\n\n" + instructions
	}
	return &bridgev2.LoginStep{
		Type:         bridgev2.LoginStepTypeUserInput,
		StepID:       "fi.mau.meta.history_pin",
		Instructions: instructions,
		UserInputParams: &bridgev2.LoginUserInputParams{
			Fields: []bridgev2.LoginInputDataField{{
				Type:      bridgev2.LoginInputFieldTypePassword,
				ID:        "pin",
				Name:      "Secure storage PIN",
				Optional:  true,
				Pattern:   historyPINPattern.String(),
				MinLength: 6,
				MaxLength: 6,
			}},
		},
	}
}

func (m *MessengerHistoryLogin) startHistory(ctx context.Context, complete *bridgev2.LoginStep) (*bridgev2.LoginStep, error) {
	m.historyComplete = complete
	client := complete.CompleteParams.UserLogin.Client.(*MetaClient)
	if client.canBackfillEncrypted() || !client.Main.Config.E2EEBackfill {
		return complete, nil
	}
	var err error
	m.historyBackup, err = client.Client.GetSecureHistoryClient().GetBackup(ctx)
	if errors.Is(err, securehistory.ErrNoPINBackup) {
		return complete, nil
	} else if err != nil {
		client.UserLogin.Log.Warn().Err(err).Msg("Failed to check Messenger encrypted history")
		if errors.Is(err, types.ErrPleaseLogIn) || errors.Is(err, httpclient.ErrTokenInvalidated) {
			return nil, loginerrors.TokenInvalidated
		}
		return m.historyPINProblem(PINUnread, "Couldn't check your saved history. Enter your PIN to try again, or leave it empty to continue."), nil
	}
	return historyPINStep(""), nil
}

func (m *MessengerHistoryLogin) SubmitUserInput(ctx context.Context, input map[string]string) (*bridgev2.LoginStep, error) {
	m.pinProblem, m.pinTriesLeft = "", 0
	if m.historyComplete == nil {
		return nil, errors.New("sign in before restoring Messenger history")
	} else if input["pin"] == "" {
		return m.finishHistory(ctx)
	} else if !historyPINPattern.MatchString(input["pin"]) {
		delete(input, "pin")
		return historyPINStep("Enter your six-digit PIN, or leave it empty to continue without restoring history."), nil
	}
	pin := []byte(input["pin"])
	delete(input, "pin")
	client := m.historyComplete.CompleteParams.UserLogin.Client.(*MetaClient)
	if err := m.restoreHistory(ctx, client, pin); err != nil {
		client.UserLogin.Log.Warn().Err(err).Msg("Failed to restore Messenger encrypted history")
		if errors.Is(err, types.ErrPleaseLogIn) || errors.Is(err, httpclient.ErrTokenInvalidated) {
			return nil, loginerrors.TokenInvalidated
		}
		return m.historyRestoreFailed(client, err)
	}
	return m.finishHistory(ctx)
}

// historyRestoreFailed (hachi patch: out of SubmitUserInput) is the PIN step after a restore that failed with err.
func (m *MessengerHistoryLogin) historyRestoreFailed(client *MetaClient, err error) (*bridgev2.LoginStep, error) {
	message, problem := historyRestoreFailedMessage, PINRestoreFailed
	var unchecked *historyPINUncheckedError
	if errors.As(err, &unchecked) {
		return m.historyPINProblem(PINNotChecked, unchecked.message), nil
	}
	var recoveryErr *securehistory.RecoveryError
	if errors.As(err, &recoveryErr) && recoveryErr.AttemptsRemaining != nil {
		if *recoveryErr.AttemptsRemaining == 0 {
			// hachi patch: the PIN has to be reset in Messenger, which makes a new backup: read it anew at the next try.
			m.historyBackup, m.pinProblem = nil, PINLocked
			return nil, loginerrors.HistoryPINLimit
		}
		problem, m.pinTriesLeft = PINWrong, *recoveryErr.AttemptsRemaining
		message = fmt.Sprintf("Couldn't verify your PIN. Messenger reports %d attempts remaining.", *recoveryErr.AttemptsRemaining)
	} else if device := client.historyDevice(); device != nil && device.ID == "" {
		message, problem = "Messenger hasn't confirmed history setup. Leave the PIN empty to finish signing in.", PINUnconfirmed
	}
	// hachi patch: the person may reset the PIN in Messenger meanwhile, so the next try reads the backup anew.
	m.historyBackup = nil
	return m.historyPINProblem(problem, message), nil
}

func (m *MessengerHistoryLogin) finishHistory(ctx context.Context) (*bridgev2.LoginStep, error) {
	client := m.historyComplete.CompleteParams.UserLogin.Client.(*MetaClient)
	if client.canBackfillEncrypted() {
		client.backfillLock.Lock()
		err := client.UserLogin.Save(ctx)
		client.backfillLock.Unlock()
		if err != nil {
			client.UserLogin.Log.Warn().Err(err).Msg("Failed to save Messenger history enrollment")
			return m.historyPINProblem(PINNotSaved, "Couldn't save history setup. Leave the PIN empty to retry saving it."), nil
		}
		if m.historyRestored {
			if err := client.queueEncryptedBackfill(ctx); err != nil {
				client.UserLogin.Log.Warn().Err(err).Msg("Failed to queue Messenger encrypted history")
				return m.historyPINProblem(PINNotSaved, "Couldn't queue your saved history. Leave the PIN empty to try again."), nil
			}
			m.historyRestored = false
		}
	}
	return m.historyComplete, nil
}

func (m *MessengerHistoryLogin) restoreHistory(ctx context.Context, client *MetaClient, pin []byte) error {
	if device := client.historyDevice(); device != nil {
		if device.ID == "" {
			return errors.New("history enrollment is unconfirmed")
		}
		return nil
	}
	if err := client.e2eeConnectWaiter.WaitTimeoutCtx(ctx, ConnectWaitTimeout); err != nil {
		return &historyPINUncheckedError{historyNotConnectedMessage, fmt.Errorf("encrypted chats not connected: %w", err)}
	}
	history := client.Client.GetSecureHistoryClient()
	if m.historyBackup == nil {
		var err error
		m.historyBackup, err = history.GetBackup(ctx)
		if err != nil {
			return &historyPINUncheckedError{historyBackupUnreadMessage, fmt.Errorf("failed to get backup: %w", err)}
		}
	}
	recovery, err := history.RecoverPIN(ctx, m.historyBackup, pin)
	if err != nil {
		return err
	}
	virtual, err := history.GetVirtualDevice(ctx, m.historyBackup, metaid.ParseUserLoginID(client.UserLogin.ID), recovery.Code)
	if err != nil {
		return err
	}
	epochs, err := virtual.DeriveEpochs()
	if err != nil {
		return err
	}
	enrollment, err := virtual.PrepareDevice(m.historyBackup.ID, history.RegistrationID, client.WADevice.IdentityKey, epochs)
	if err != nil {
		return err
	}
	client.backfillLock.Lock()
	client.LoginMeta.HistoryDevice = enrollment.Device
	if err = client.UserLogin.Save(ctx); err != nil {
		client.LoginMeta.HistoryDevice = nil
		client.backfillLock.Unlock()
		return err
	}
	client.backfillLock.Unlock()
	device, err := history.AddDevice(ctx, enrollment)
	if err != nil {
		var rejected *securehistory.EnrollmentError
		if errors.As(err, &rejected) {
			client.backfillLock.Lock()
			client.LoginMeta.HistoryDevice = nil
			saveErr := client.UserLogin.Save(ctx)
			client.backfillLock.Unlock()
			return errors.Join(err, saveErr)
		}
		return err
	}
	client.backfillLock.Lock()
	client.LoginMeta.HistoryDevice = device
	m.historyRestored = true
	saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	err = client.UserLogin.Save(saveCtx)
	client.backfillLock.Unlock()
	return err
}

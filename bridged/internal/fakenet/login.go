package fakenet

import (
	"context"
	"net/http"
	"strings"

	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/bridgev2/status"

	"github.com/hachi-hq/hachi-inbox/bridged/internal/ids"
)

type scan struct{ loginID, name string }

// QRLogin shows a QR code until Scan (the phone approved) or Fail.
type QRLogin struct {
	c       *Connector
	user    *bridgev2.User
	qr      string
	scanned chan scan
	failed  chan string
}

var _ bridgev2.LoginProcessDisplayAndWait = (*QRLogin)(nil)

func (l *QRLogin) Start(ctx context.Context) (*bridgev2.LoginStep, error) {
	l.qr = "fakenet-qr:" + ids.Random("")
	return &bridgev2.LoginStep{
		Type: bridgev2.LoginStepTypeDisplayAndWait, StepID: "fi.mau.fakenet.qr", Instructions: "Scan the QR code with the FakeNet app",
		DisplayAndWaitParams: &bridgev2.LoginDisplayAndWaitParams{Type: bridgev2.LoginDisplayTypeQR, Data: l.qr},
	}, nil
}

// QR is the code shown.
func (l *QRLogin) QR() string { return l.qr }

// Scan is the phone approving the login. loginID and name are optional.
func (l *QRLogin) Scan(loginID, name string) {
	select {
	case l.scanned <- scan{loginID, name}:
	default:
	}
}

// Fail is the network refusing the login with an error code.
func (l *QRLogin) Fail(code string) {
	select {
	case l.failed <- code:
	default:
	}
}

func (l *QRLogin) Wait(ctx context.Context) (*bridgev2.LoginStep, error) {
	select {
	case s := <-l.scanned:
		if s.loginID == "" {
			s.loginID = "qruser"
		}
		if s.name == "" {
			s.name = "FakeNet QR User"
		}
		return l.c.complete(ctx, l.user, s.loginID, s.name)
	case code := <-l.failed:
		if code == "" {
			code = "FI.MAU.FAKENET.LOGIN_FAILED"
		}
		return nil, bridgev2.RespError{ErrCode: code, Err: "FakeNet refused the login", StatusCode: http.StatusBadRequest}
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (l *QRLogin) Cancel() {}

// PasswordLogin asks for a username and password.
type PasswordLogin struct {
	c    *Connector
	user *bridgev2.User
}

var _ bridgev2.LoginProcessUserInput = (*PasswordLogin)(nil)

func (l *PasswordLogin) Start(ctx context.Context) (*bridgev2.LoginStep, error) {
	return &bridgev2.LoginStep{
		Type: bridgev2.LoginStepTypeUserInput, StepID: "fi.mau.fakenet.password", Instructions: "Sign in to FakeNet",
		UserInputParams: &bridgev2.LoginUserInputParams{Fields: []bridgev2.LoginInputDataField{
			{Type: bridgev2.LoginInputFieldTypeUsername, ID: "username", Name: "Username"},
			{Type: bridgev2.LoginInputFieldTypePassword, ID: "password", Name: "Password"},
		}},
	}, nil
}

func (l *PasswordLogin) SubmitUserInput(ctx context.Context, input map[string]string) (*bridgev2.LoginStep, error) {
	if input["password"] != Password {
		return nil, bridgev2.RespError{ErrCode: "FI.MAU.LOGIN_INVALID", Err: "Wrong username or password", StatusCode: http.StatusForbidden}
	}
	user := strings.ToLower(strings.TrimSpace(input["username"]))
	return l.c.complete(ctx, l.user, user, input["username"])
}

func (l *PasswordLogin) Cancel() {}

// complete creates (or reuses) the login and returns the complete step.
func (c *Connector) complete(ctx context.Context, user *bridgev2.User, loginID, name string) (*bridgev2.LoginStep, error) {
	ul, err := user.NewLogin(ctx, &database.UserLogin{
		ID:            networkid.UserLoginID(loginID),
		RemoteName:    name,
		RemoteProfile: status.RemoteProfile{Name: name, Username: loginID},
	}, &bridgev2.NewLoginParams{DeleteOnConflict: true})
	if err != nil {
		return nil, err
	}
	go ul.Client.Connect(ul.Log.WithContext(c.Bridge.BackgroundCtx))
	return &bridgev2.LoginStep{
		Type: bridgev2.LoginStepTypeComplete, StepID: "fi.mau.fakenet.complete", Instructions: "Connected to FakeNet as " + name,
		CompleteParams: &bridgev2.LoginCompleteParams{UserLoginID: ul.ID, UserLogin: ul},
	}, nil
}

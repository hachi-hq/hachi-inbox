package messenger

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"go.mau.fi/mautrix-meta/pkg/connector"
	"go.mau.fi/mautrix-meta/pkg/metaid"
	"maunium.net/go/mautrix/bridgev2"

	"github.com/hachi-hq/hachi-inbox/bridged/internal/networks/messenger/metalogin"
)

const (
	formStep = "fi.mau.meta.messengerlite.email_password"
	// stepPINUnread: the PIN is asked for although the backup could not be read yet. It ends as the connector's PIN step
	// does (fi.mau.meta.history_pin), which is how a page knows a PIN step.
	stepPINUnread = "hachi.messenger.login.unread.history_pin"

	codePINWrong         = "HACHI.META.PIN_WRONG"
	codePINLastTry       = "HACHI.META.PIN_LAST_TRY"
	codePINNotChecked    = "HACHI.META.PIN_NOT_CHECKED"
	codePINRestoreFailed = "HACHI.META.PIN_RESTORE_FAILED"
	codePINUnconfirmed   = "HACHI.META.PIN_UNCONFIRMED"
	codePINNotSaved      = "HACHI.META.PIN_NOT_SAVED"
)

// native is the connector's sign-in as metalogin takes it. It gives the name typed along, to be kept with the account.
type native struct {
	*connector.MetaNativeLogin
	name string
}

func (n *native) Page() metalogin.Browser {
	if b := n.Browser(); b != nil {
		return b
	}
	return nil
}

func (n *native) Cause(err error) error { return err }

func (n *native) SubmitUserInput(ctx context.Context, input map[string]string) (*bridgev2.LoginStep, error) {
	if name := strings.TrimSpace(input["username"]); name != "" {
		n.name = name
	}
	return n.MetaNativeLogin.SubmitUserInput(connector.WithLoginName(ctx, n.name), input)
}

func (n *native) SubmitCookies(ctx context.Context, fields map[string]string) (*bridgev2.LoginStep, error) {
	return n.MetaNativeLogin.SubmitCookies(connector.WithLoginName(ctx, n.name), fields)
}

func (n *native) Wait(ctx context.Context) (*bridgev2.LoginStep, error) {
	return n.MetaNativeLogin.Wait(connector.WithLoginName(ctx, n.name))
}

func (n *native) Continue(ctx context.Context) (*bridgev2.LoginStep, error) {
	return n.MetaNativeLogin.Continue(connector.WithLoginName(ctx, n.name))
}

// CreateLogin is the connector's; the app's own sign-ins go through metalogin, and the website's only where they ask for
// the history PIN.
func (c *Connector) CreateLogin(ctx context.Context, user *bridgev2.User, flowID string) (bridgev2.LoginProcess, error) {
	p, err := c.MetaConnector.CreateLogin(ctx, user, flowID)
	if err != nil {
		return p, err
	}
	switch in := p.(type) {
	case *connector.MetaNativeLogin:
		return metalogin.New(&native{MetaNativeLogin: in}, options(&pinSteps{history: &in.MessengerHistoryLogin})), nil
	case *connector.MetaCookieLogin:
		return &website{in, &pinSteps{history: &in.MessengerHistoryLogin}}, nil
	}
	return p, nil
}

func options(pin *pinSteps) metalogin.Options {
	return metalogin.Options{
		Network: "messenger", App: "Facebook", Form: formStep, SavedName: savedName, PIN: pin.step,
	}
}

// savedName is the name typed at an account's last sign-in ("" when it was on the website, or on an older version).
func savedName(login *bridgev2.UserLogin) string {
	if meta, ok := login.Metadata.(*metaid.UserLoginMetadata); ok {
		return meta.LoginName
	}
	return ""
}

// website is the connector's sign-in by the website's cookies, whose PIN step has our codes too.
type website struct {
	*connector.MetaCookieLogin
	steps *pinSteps
}

func (w *website) SubmitCookies(ctx context.Context, fields map[string]string) (*bridgev2.LoginStep, error) {
	return w.pin(w.MetaCookieLogin.SubmitCookies(ctx, fields))
}

func (w *website) SubmitUserInput(ctx context.Context, input map[string]string) (*bridgev2.LoginStep, error) {
	return w.pin(w.MetaCookieLogin.SubmitUserInput(ctx, input))
}

func (w *website) pin(step *bridgev2.LoginStep, err error) (*bridgev2.LoginStep, error) {
	if err != nil || step == nil || step.Type != bridgev2.LoginStepTypeUserInput {
		return step, err
	}
	return w.steps.step(step)
}

// pinSteps gives the connector's PIN step the reason it is asked again. The step comes with it: its instructions carry the
// connector's own words, which a page older than the codes reads.
type pinSteps struct {
	history interface {
		PINProblem() (connector.PINProblem, int)
	}
	unread bool // the first one was stepPINUnread; its id stays, so that the next one is the same step again
}

func (p *pinSteps) step(step *bridgev2.LoginStep) (*bridgev2.LoginStep, error) {
	problem, left := p.history.PINProblem()
	if p.unread = p.unread || problem == connector.PINUnread; p.unread {
		out := *step
		out.StepID = stepPINUnread
		step = &out
	}
	code := map[connector.PINProblem]string{
		connector.PINNotChecked:    codePINNotChecked,
		connector.PINRestoreFailed: codePINRestoreFailed,
		connector.PINUnconfirmed:   codePINUnconfirmed,
		connector.PINNotSaved:      codePINNotSaved,
	}[problem]
	switch {
	case problem == connector.PINWrong && left == 1:
		code = codePINLastTry
	case problem == connector.PINWrong:
		code = fmt.Sprintf("%s.%d", codePINWrong, left)
	}
	if code == "" {
		return step, nil
	}
	words, _, _ := strings.Cut(step.Instructions, "\n\n") // the connector's sentence, put before the instructions
	return step, bridgev2.RespError{ErrCode: code, Err: words, StatusCode: http.StatusBadRequest}
}

package instagram

import (
	"context"
	"errors"

	"go.mau.fi/mautrix-meta/pkg/igconnector"
	"maunium.net/go/mautrix/bridgev2"

	"github.com/hachi-hq/hachi-inbox/bridged/internal/networks/messenger/metalogin"
)

// native is igconnector's sign-in as metalogin takes it.
type native struct {
	*igconnector.MetaNativeLogin
}

func (n native) Page() metalogin.Browser {
	if b := n.Browser(); b != nil {
		return b
	}
	return nil
}

func (n native) Cause(err error) error {
	if f := n.Failure(); f != nil {
		return f
	}
	return err
}

// CreateLogin is igconnector's; the app's own sign-in ("android", the default) goes through metalogin. The website's
// (cookies) and the web API's stay as they are.
func (c *Connector) CreateLogin(ctx context.Context, user *bridgev2.User, flowID string) (bridgev2.LoginProcess, error) {
	p, err := c.IGConnector.CreateLogin(ctx, user, flowID)
	if in, ok := p.(*igconnector.MetaNativeLogin); ok && err == nil && flowID == igconnector.FlowIDAndroidNative {
		return metalogin.New(native{in}, options()), nil
	}
	return p, err
}

func options() metalogin.Options {
	return metalogin.Options{Network: "instagram", App: "Instagram", Form: igconnector.LoginStepIDCredentials, Resubmit: resubmit}
}

// resubmit: Instagram answers the first username and password from a new device with a screen mautrix-meta does not know
// (com.bloks.www.caa.assistive_login_confirmation, reported as FI.MAU.META_CAA_FAILED) and the same submit again goes
// through, as seen on 2026-11-12 (03:14 then 03:15, 03:31 then 03:32). Only the credentials step, and only that error, is
// sent twice; metalogin leaves out an error that says the username or the password is wrong.
func resubmit(stepID string, err error) bool {
	var re bridgev2.RespError
	return stepID == igconnector.LoginStepIDCredentials && errors.As(err, &re) && re.ErrCode == "FI.MAU.META_CAA_FAILED"
}

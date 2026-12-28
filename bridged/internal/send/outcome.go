package send

import (
	"errors"
	"net"

	metaconnector "go.mau.fi/mautrix-meta/pkg/connector"
	"go.mau.fi/mautrix-meta/pkg/instameow"
	"go.mau.fi/mautrix-meta/pkg/messagix"
	"go.mau.fi/mautrix-meta/pkg/messagix/dgw"
	"go.mau.fi/mautrix-telegram/pkg/gotd/pool"
	"go.mau.fi/mautrix-telegram/pkg/gotd/rpc"
	"go.mau.fi/mautrix-twitter/pkg/twittermeow"
	"go.mau.fi/whatsmeow"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/event"

	"github.com/hachi-hq/hachi-inbox/bridged/internal/store"
)

// Reasons of our own; every other one is the network's.
const (
	reasonNotConnected = "NOT_CONNECTED"
	reasonAccount      = "ACCOUNT_UNAVAILABLE"
)

// outcome says what a connector's status means for a send: the outbox state it goes to ("": no answer yet), with a
// reason and the network's words.
func outcome(st *bridgev2.MessageStatus) (state, reason, message string) {
	message = st.Message
	if message == "" && st.InternalError != nil {
		message = st.InternalError.Error()
	}
	switch {
	case st.Status == event.MessageStatusSuccess:
		return store.OutboxSent, "", ""
	case st.Status == event.MessageStatusPending, st.Status == "":
		return "", "", ""
	case neverLeft(st):
		return store.OutboxWaiting, reasonNotConnected, message
	case st.InternalError == whatsmeow.ErrNotConnected: // certain, says the connector; see neverLeft
	case st.IsCertain, st.Status == event.MessageStatusFail, st.ErrorReason == event.MessageStatusUnsupported,
		errors.Is(st.InternalError, bridgev2.ErrNotLoggedIn):
		return store.OutboxRefused, string(st.ErrorReason), message
	}
	return store.OutboxUnknown, store.ReasonUnknownOutcome, message
}

// neverLeft: the line was down before anything of the message left this machine, so it may go again by itself. An error
// not known here is never one. Two look alike and are not:
//   - WhatsApp's ErrNotConnected, bare: from a second write, after a first that may have arrived (wrapped: the first).
//   - LinkedIn's dial error: the last of six tries.
func neverLeft(st *bridgev2.MessageStatus) bool {
	err := st.InternalError
	var network *net.OpError
	var gone *whatsmeow.DisconnectedError
	switch {
	case err == nil, err == whatsmeow.ErrNotConnected:
		return false
	case errors.Is(metaconnector.ErrNotConnected, err), // a status itself: err is what is in it
		errors.Is(err, pool.ErrConnDead), errors.Is(err, rpc.ErrEngineClosed):
		return true
	case errors.Is(err, twittermeow.ErrRequestFailed) && errors.As(err, &network):
		return (network.Op == "dial" || network.Op == "proxyconnect") && !errors.Is(err, twittermeow.ErrSendOutcomeUnknown)
	case !st.IsCertain:
		return false
	}
	return errors.Is(err, whatsmeow.ErrNotConnected) || errors.Is(err, whatsmeow.ErrIQTimedOut) || errors.As(err, &gone) ||
		errors.Is(err, messagix.ErrClientIsNil) || errors.Is(err, instameow.ErrClientIsNil) || errors.Is(err, dgw.ErrSocketNotOpen) ||
		errors.As(err, &network)
}

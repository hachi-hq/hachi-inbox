package app

import (
	"context"
	"time"

	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/status"

	"github.com/hachi-hq/hachi-inbox/bridged/internal/bridges"
)

// reconnectAfter are the looks at the logins after a move, each this long after the one before.
var reconnectAfter = []time.Duration{15 * time.Second, time.Minute, 2 * time.Minute, 4 * time.Minute}

// connectTime is how long a login may say CONNECTING before it counts as stuck: X imports its inbox meanwhile.
const connectTime = 2 * time.Minute

// liveChecker is a network client that says when its live connection is down, where its login's state does not: X's
// stays CONNECTED while its socket cannot connect.
type liveChecker interface{ HachiDown() bool }

// afterMoves brings logins back after the inbox's proxy moved to its other address, which closed all their connections.
// The clients connect again by themselves, but one that failed for a while first waits (minutes, for some), and one that
// gave up never tries again (UNKNOWN_ERROR). Those, and only those, are disconnected and connected.
func (a *App) afterMoves(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-a.Opts.Egress.Moves():
		}
		moved := a.Opts.Egress.Status().Since
		for _, wait := range reconnectAfter {
			select {
			case <-ctx.Done():
				return
			case <-time.After(wait):
			}
			for _, b := range a.Bridges {
				if !b.Net.MetaProxy {
					continue
				}
				for _, ul := range b.Logins(ctx) {
					if a.stuck(ctx, b, ul, moved) {
						go a.reconnect(ctx, b, ul) // Messenger's Connect returns only once connected
					}
				}
			}
		}
	}
}

// stuck: the login should be connected and is not, nor is it connecting since the move.
func (a *App) stuck(ctx context.Context, b *bridges.Bridge, ul *bridgev2.UserLogin, moved time.Time) bool {
	if ul.Client == nil || a.API.IsPaused(ctx, b.Net.BridgeID, string(ul.ID)) {
		return false
	}
	st := a.Store.GetAccountState(ctx, b.Net.BridgeID, string(ul.ID))
	switch since := time.UnixMilli(st.UpdatedMS); status.BridgeStateEvent(st.State) {
	case status.StateBadCredentials, status.StateLoggedOut:
		return false // for the owner to sign in again
	case status.StateConnected, status.StateBackfilling:
		live, ok := ul.Client.(liveChecker)
		return ok && live.HachiDown()
	case status.StateConnecting:
		return since.Before(moved) || time.Since(since) > connectTime
	}
	return true
}

// reconnect is what a pause and a resume do (api/paused.go), for a login that is not paused meanwhile.
func (a *App) reconnect(ctx context.Context, b *bridges.Bridge, ul *bridgev2.UserLogin) {
	ul.Log.Info().Msg("Not connected after the proxy address changed: connecting again")
	ul.Client.Disconnect()
	if !a.API.IsPaused(ctx, b.Net.BridgeID, string(ul.ID)) {
		ul.Client.Connect(ul.Log.WithContext(b.BR.BackgroundCtx))
	}
}

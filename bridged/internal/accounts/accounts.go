// Package accounts turns bridgev2 bridge states into Beeper account statuses and decides when
// hachi-bridged is ready (every login finished its first sync).
package accounts

import (
	"context"
	"time"

	"maunium.net/go/mautrix/bridgev2/status"

	"github.com/hachi-hq/hachi-inbox/bridged/internal/bridges"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/store"
)

// Status maps a login's last bridge state to Beeper's Account.status and statusText.
func Status(st store.AccountState) (string, string) {
	text := st.Message
	switch status.BridgeStateEvent(st.State) {
	case status.StateConnected:
		return "connected", ""
	case "", status.StateStarting, status.StateConnecting:
		return "connecting", text
	case status.StateBackfilling:
		return "backfilling", text
	case status.StateTransientDisconnect:
		// The network library is reconnecting on its own.
		return "connecting", orText(text, "Reconnecting")
	case status.StateBadCredentials, status.StateLoggedOut:
		return "reconnect_required", orText(text, "Sign in again to reconnect this account")
	case status.StateUnknownError:
		return "disconnected", orText(text, "Disconnected")
	default:
		return "disconnected", text
	}
}

// StatusOn is Status for a login on network n: connected but its first history sync still coming in (WhatsApp never
// says backfilling) is backfilling, so the page can say it syncs. Networks with no first-sync wait (fakenet) never are.
func StatusOn(st store.AccountState, n bridges.Network) (string, string) {
	s, text := Status(st)
	if s == "connected" && !st.FirstSyncDone && n.FirstSyncMax > 0 {
		return "backfilling", "Syncing chat history"
	}
	return s, text
}

// BridgeLoginStatus maps a login's bridge state to BridgeLogin.status (GET .../logins/{l}).
func BridgeLoginStatus(st store.AccountState) string {
	switch status.BridgeStateEvent(st.State) {
	case status.StateConnected, status.StateBackfilling:
		return "connected"
	case "", status.StateStarting, status.StateConnecting, status.StateTransientDisconnect:
		return "connecting"
	case status.StateBadCredentials:
		return "needs_login"
	case status.StateLoggedOut:
		return "logged_out"
	default:
		return "unknown"
	}
}

func orText(s, def string) string {
	if s != "" {
		return s
	}
	return def
}

// Record saves a bridge state report. Bridge-wide states (no login) are ignored.
func Record(ctx context.Context, st *store.Store, bridgeID string, state *status.BridgeState) error {
	if state.RemoteID == "" {
		return nil
	}
	return st.SetAccountState(ctx, store.AccountState{
		BridgeID: bridgeID,
		LoginID:  string(state.RemoteID),
		State:    string(state.StateEvent),
		Error:    string(state.Error),
		Message:  state.Message,
	})
}

// Ready says whether every login on every bridge has finished its first sync (true with no
// logins). Logins found synced are marked in the store, so they stay ready after a restart.
func Ready(ctx context.Context, st *store.Store, bs []*bridges.Bridge, now time.Time) bool {
	ready := true
	for _, b := range bs {
		for _, login := range b.Logins(ctx) {
			ok, done := LoginReady(st.GetAccountState(ctx, b.Net.BridgeID, string(login.ID)), b.Net, b.LastActivity(string(login.ID)), now)
			if done {
				_ = st.SetFirstSyncDone(ctx, b.Net.BridgeID, string(login.ID))
			}
			ready = ready && ok
		}
	}
	return ready
}

// LoginReady decides for one login whether it still holds readiness back (ok false), and whether
// its first sync is over for good (done: record it).
//
// A login only holds it back while it is on its way to syncing (starting, connecting, reconnecting,
// backfilling, connected and still receiving history), and never for longer than FirstSyncMax since
// it was first seen: a login stuck in an error, or connecting forever, must not keep the connector
// from building the inbox of every other account.
func LoginReady(a store.AccountState, n bridges.Network, lastActivity, now time.Time) (ok, done bool) {
	if a.FirstSyncDone {
		return true, false
	}
	switch status.BridgeStateEvent(a.State) {
	case "", status.StateStarting, status.StateConnecting, status.StateTransientDisconnect, status.StateBackfilling:
	case status.StateConnected:
		connected := time.UnixMilli(a.ConnectedMS)
		quietSince := connected
		if lastActivity.After(quietSince) {
			quietSince = lastActivity
		}
		if now.Sub(quietSince) >= n.FirstSyncQuiet || (n.FirstSyncMax > 0 && now.Sub(connected) >= n.FirstSyncMax) {
			return true, true
		}
	default:
		// BAD_CREDENTIALS, LOGGED_OUT, UNKNOWN_ERROR, ...: not syncing. It does not count as synced
		// either, so a reconnect that starts the first sync over holds readiness back again.
		return true, false
	}
	if n.FirstSyncMax > 0 && a.FirstSeenMS > 0 && now.Sub(time.UnixMilli(a.FirstSeenMS)) >= n.FirstSyncMax {
		return true, false
	}
	return false, false
}

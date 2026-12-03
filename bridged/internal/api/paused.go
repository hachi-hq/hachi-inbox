package api

// Paused logins (task #121, HAC-72, 2026-11-23): an account over its plan's limit (a lowered plan: the owner kept
// others, or the 7 days to pick ran out) is paused, not deleted. Its login stays saved; the network client is
// disconnected, so nothing new comes in and nothing goes out; its chats stay, read-only. Resuming connects it again,
// and the network's own catch-up brings what came meanwhile. The mark is kept in the store's meta table, so a restart
// keeps it (bridgev2 connects every saved login at start: StartBridges disconnects the paused ones right after).
import (
	"context"
	"net/http"

	"maunium.net/go/mautrix/bridgev2"

	"github.com/hachi-hq/hachi-inbox/bridged/internal/bridges"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/store"
)

// PausedStatusText is what a paused account's status says.
const PausedStatusText = "Paused: over your plan's limit"

func pausedKey(bridgeID, loginID string) string { return "paused:" + bridgeID + "/" + loginID }

// IsPaused says whether the owner's plan paused this login.
func (a *API) IsPaused(ctx context.Context, bridgeID, loginID string) bool {
	return a.Store.Meta(ctx, pausedKey(bridgeID, loginID)) == "1"
}

func (a *API) setPaused(ctx context.Context, bridgeID, loginID string, on bool) error {
	v := "0"
	if on {
		v = "1"
	}
	return a.Store.SetMeta(ctx, pausedKey(bridgeID, loginID), v)
}

func pausedErr() *HTTPError {
	return &HTTPError{http.StatusConflict, "PAUSED", "This chat app is paused: your plan's limit. Keep it, or upgrade, to use it again."}
}

// roomPaused refuses a write to a chat of a paused login.
func (a *API) roomPaused(ctx context.Context, room *store.Room) error {
	if room != nil && a.IsPaused(ctx, room.BridgeID, room.Receiver) {
		return pausedErr()
	}
	return nil
}

func disconnect(ul *bridgev2.UserLogin) {
	if ul != nil && ul.Client != nil {
		ul.Client.Disconnect()
	}
}

// DisconnectPaused disconnects every paused login (after the bridges started: they connect every saved login).
func (a *API) DisconnectPaused(ctx context.Context) {
	for _, b := range a.Bridges {
		for _, ul := range b.Logins(ctx) {
			if a.IsPaused(ctx, b.Net.BridgeID, string(ul.ID)) {
				disconnect(ul)
			}
		}
	}
}

func (a *API) pathLogin(r *http.Request) (*bridges.Bridge, *bridgev2.UserLogin, error) {
	b, err := a.pathBridge(r)
	if err != nil {
		return nil, nil, err
	}
	ul := b.Login(r.PathValue("loginID"))
	if ul == nil {
		return nil, nil, notFound("Bridge login")
	}
	return b, ul, nil
}

// POST /v1/bridges/{bridgeID}/logins/{loginID}/pause: the account as it is now (status "paused").
func (a *API) pauseLogin(w http.ResponseWriter, r *http.Request) error {
	b, ul, err := a.pathLogin(r)
	if err != nil {
		return err
	}
	if err = a.setPaused(r.Context(), b.Net.BridgeID, string(ul.ID), true); err != nil {
		return err
	}
	disconnect(ul)
	writeJSON(w, http.StatusOK, a.account(b, ul))
	return nil
}

// POST /v1/bridges/{bridgeID}/logins/{loginID}/resume: connects it again (in the background); the account as it is now.
func (a *API) resumeLogin(w http.ResponseWriter, r *http.Request) error {
	b, ul, err := a.pathLogin(r)
	if err != nil {
		return err
	}
	was := a.IsPaused(r.Context(), b.Net.BridgeID, string(ul.ID))
	if err = a.setPaused(r.Context(), b.Net.BridgeID, string(ul.ID), false); err != nil {
		return err
	}
	if was && ul.Client != nil {
		go ul.Client.Connect(context.Background())
	}
	writeJSON(w, http.StatusOK, a.account(b, ul))
	return nil
}

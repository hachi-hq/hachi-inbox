package accounts

import (
	"testing"
	"time"

	"github.com/hachi-hq/hachi-inbox/bridged/internal/bridges"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/store"
)

func TestStatus(t *testing.T) {
	cases := []struct{ state, want, login string }{
		{"CONNECTED", "connected", "connected"},
		{"", "connecting", "connecting"},
		{"CONNECTING", "connecting", "connecting"},
		{"BACKFILLING", "backfilling", "connected"},
		{"TRANSIENT_DISCONNECT", "connecting", "connecting"},
		{"BAD_CREDENTIALS", "reconnect_required", "needs_login"},
		{"LOGGED_OUT", "reconnect_required", "logged_out"},
		{"UNKNOWN_ERROR", "disconnected", "unknown"},
	}
	for _, c := range cases {
		got, text := Status(store.AccountState{State: c.state})
		if got != c.want {
			t.Errorf("Status(%q) = %q, want %q", c.state, got, c.want)
		}
		if c.want == "reconnect_required" && text == "" {
			t.Errorf("Status(%q) has no statusText", c.state)
		}
		if l := BridgeLoginStatus(store.AccountState{State: c.state}); l != c.login {
			t.Errorf("BridgeLoginStatus(%q) = %q, want %q", c.state, l, c.login)
		}
	}
}

func TestLoginReady(t *testing.T) {
	now := time.UnixMilli(10_000_000)
	ago := func(d time.Duration) int64 { return now.Add(-d).UnixMilli() }
	wa := bridges.Network{FirstSyncQuiet: 45 * time.Second, FirstSyncMax: 10 * time.Minute}
	noCap := bridges.Network{FirstSyncQuiet: 45 * time.Second}
	cases := []struct {
		name     string
		a        store.AccountState
		n        bridges.Network
		activity time.Duration // since the last write into its rooms (0: none)
		ok, done bool
	}{
		{"synced before", store.AccountState{State: "CONNECTING", FirstSyncDone: true}, wa, 0, true, false},
		{"connected, history still arriving", store.AccountState{State: "CONNECTED", ConnectedMS: ago(time.Minute), FirstSeenMS: ago(time.Minute)}, wa, time.Second, false, false},
		{"connected, quiet", store.AccountState{State: "CONNECTED", ConnectedMS: ago(time.Minute), FirstSeenMS: ago(time.Minute)}, wa, time.Minute, true, true},
		{"connected, busy past the cap", store.AccountState{State: "CONNECTED", ConnectedMS: ago(11 * time.Minute), FirstSeenMS: ago(11 * time.Minute)}, wa, time.Second, true, true},
		{"connecting", store.AccountState{State: "CONNECTING", FirstSeenMS: ago(time.Minute)}, wa, 0, false, false},
		{"never reported", store.AccountState{}, wa, 0, false, false},
		{"bad credentials", store.AccountState{State: "BAD_CREDENTIALS", FirstSeenMS: ago(time.Second)}, wa, 0, true, false},
		{"logged out", store.AccountState{State: "LOGGED_OUT", FirstSeenMS: ago(time.Second)}, wa, 0, true, false},
		// mautrix-whatsapp: client outdated, stream replaced, connect failure. Not retried for good.
		{"unknown error before the first sync", store.AccountState{State: "UNKNOWN_ERROR", FirstSeenMS: ago(time.Second)}, wa, 0, true, false},
		{"unknown error, no cap", store.AccountState{State: "UNKNOWN_ERROR", FirstSeenMS: ago(time.Second)}, noCap, 0, true, false},
		{"reconnecting, within the cap", store.AccountState{State: "TRANSIENT_DISCONNECT", FirstSeenMS: ago(5 * time.Minute)}, wa, 0, false, false},
		{"reconnecting past the cap since first seen", store.AccountState{State: "TRANSIENT_DISCONNECT", FirstSeenMS: ago(11 * time.Minute)}, wa, 0, true, false},
		{"connecting past the cap since first seen", store.AccountState{State: "CONNECTING", FirstSeenMS: ago(11 * time.Minute)}, wa, 0, true, false},
		{"connecting, no cap", store.AccountState{State: "CONNECTING", FirstSeenMS: ago(time.Hour)}, noCap, 0, false, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var last time.Time
			if c.activity > 0 {
				last = now.Add(-c.activity)
			}
			ok, done := LoginReady(c.a, c.n, last, now)
			if ok != c.ok || done != c.done {
				t.Fatalf("LoginReady = %v, %v; want %v, %v", ok, done, c.ok, c.done)
			}
		})
	}
}

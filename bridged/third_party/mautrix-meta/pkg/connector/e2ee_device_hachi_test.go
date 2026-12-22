package connector

import (
	"context"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rs/zerolog"
	"go.mau.fi/util/dbutil"
	_ "go.mau.fi/util/dbutil/litestream"
	"go.mau.fi/util/exsync"
	"go.mau.fi/whatsmeow/store/sqlstore"
	waTypes "go.mau.fi/whatsmeow/types"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/bridgeconfig"
	"maunium.net/go/mautrix/bridgev2/database"

	"go.mau.fi/mautrix-meta/pkg/messagix"
	"go.mau.fi/mautrix-meta/pkg/messagix/cookies"
	"go.mau.fi/mautrix-meta/pkg/messagix/types"
	"go.mau.fi/mautrix-meta/pkg/metaid"
)

// sameDevice is a synthetic Meta that gives every registration the same device ID, as it does for a phone it knows.
type sameDevice struct{}

func (sameDevice) RoundTrip(r *http.Request) (*http.Response, error) {
	code, answer := http.StatusNotFound, "404 Not Found"
	if r.URL.Path == "/v2/fb_register_v2" {
		code, answer = http.StatusOK, `{"product":"msgr","status":200,"type":"new","wa_device_id":7}`
	}
	return &http.Response{StatusCode: code, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(answer)), Request: r}, nil
}

// signIns is an account of synthetic Meta's with a real database: each signIn is a new sign-in to it.
type signIns struct {
	db      *database.Database
	devices *sqlstore.Container
	main    *MetaConnector
}

var reissuedJID = waTypes.JID{User: "1234", Device: 7, Server: waTypes.MessengerServer}

func newSignIns(t *testing.T) *signIns {
	t.Helper()
	ctx := context.Background()
	raw, err := dbutil.NewWithDialect("file:"+filepath.Join(t.TempDir(), "messenger.db")+"?_txlock=immediate", "sqlite3-fk-wal")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = raw.Close() })
	db := database.New("local-messenger", database.MetaTypes{}, raw)
	if err = db.Upgrade(ctx); err != nil {
		t.Fatal(err)
	}
	// As Init makes it: around the same database, with transactions of its own.
	devices := sqlstore.NewWithDB(raw.RawDB, "sqlite3", nil)
	if err = devices.Upgrade(ctx); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO "user" (bridge_id, mxid) VALUES ('local-messenger', '@owner:hachi.local')`,
		`INSERT INTO user_login (bridge_id, user_mxid, id, remote_name, metadata) VALUES ('local-messenger', '@owner:hachi.local', '1234', '', '{}')`,
	} {
		if _, err = raw.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	// The encrypted chats' socket goes to a closed port here: what is stored before it connects is what matters.
	main := &MetaConnector{Bridge: &bridgev2.Bridge{DB: db, Config: &bridgeconfig.BridgeConfig{}, BackgroundCtx: ctx}, DeviceStore: devices}
	main.Config.ProxyE2EE, main.Config.Proxy = true, "http://127.0.0.1:1"
	return &signIns{db: db, devices: devices, main: main}
}

func (s *signIns) signIn() *MetaClient {
	cli := messagix.NewClient(&cookies.Cookies{Platform: types.Facebook}, zerolog.Nop(), &messagix.Config{})
	cli.GetHTTP().HTTP = &http.Client{Transport: sameDevice{}}
	m := &MetaClient{Main: s.main, Client: cli, LoginMeta: &metaid.UserLoginMetadata{Platform: types.Facebook}, e2eeConnectWaiter: exsync.NewEvent()}
	m.UserLogin = &bridgev2.UserLogin{UserLogin: &database.UserLogin{BridgeID: "local-messenger", ID: "1234", UserMXID: "@owner:hachi.local", Metadata: m.LoginMeta}, Bridge: s.main.Bridge, Log: zerolog.Nop(), Client: m}
	return m
}

func (s *signIns) exec(t *testing.T, query string) {
	t.Helper()
	if _, err := s.db.Exec(context.Background(), query); err != nil {
		t.Fatal(err)
	}
}

// stored is what a restart would find: the device's public key, how many sessions depend on it, and the login's device ID.
func (s *signIns) stored(t *testing.T) (identity [32]byte, sessions int, loginDevice uint16) {
	t.Helper()
	ctx := context.Background()
	kept, err := s.devices.GetDevice(ctx, reissuedJID)
	if err != nil || kept == nil {
		t.Fatalf("stored device %v, %v", kept, err)
	}
	if err = s.db.QueryRow(ctx, `SELECT COUNT(*) FROM whatsmeow_sessions WHERE our_jid=$1`, reissuedJID).Scan(&sessions); err != nil {
		t.Fatal(err)
	}
	if err = s.db.QueryRow(ctx, `SELECT COALESCE(metadata->>'wa_device_id', 0) FROM user_login WHERE id='1234'`).Scan(&loginDevice); err != nil {
		t.Fatal(err)
	}
	return *kept.IdentityKey.Pub, sessions, loginDevice
}

func checkRegistered(t *testing.T, m *MetaClient, err error) {
	t.Helper()
	if m.WADevice == nil || m.WADevice.ID == nil || *m.WADevice.ID != reissuedJID || m.LoginMeta.WADeviceID != 7 {
		t.Fatalf("not registered: %v", err)
	}
}

// Task:571: signed in again, the account registers a new device, and Meta gives it the old one's ID. The
// store then has the new device's keys: with the old ones left there, encrypted chats broke at the bridge's next start.
func TestHachiReissuedDeviceIDTakesTheNewKeys(t *testing.T) {
	s := newSignIns(t)
	var first [32]byte
	for i, at := range []string{"first sign-in", "signed in again"} {
		m := s.signIn()
		checkRegistered(t, m, m.connectE2EE())
		identity, _, loginDevice := s.stored(t)
		if identity != *m.WADevice.IdentityKey.Pub || loginDevice != 7 {
			t.Fatalf("%s: the store has another device's keys (login's device %d)", at, loginDevice)
		} else if i == 0 {
			first = identity
		} else if identity == first {
			t.Fatalf("%s: the old device's keys are used", at)
		}
	}
}

// A replacement that fails at any of its steps changes nothing that is stored, and the next try registers again: never the
// old device's keys under the ID just given, never a device gone with its sessions and no new one.
func TestHachiReissuedDeviceIDFailureKeepsTheOldDevice(t *testing.T) {
	for _, step := range []struct{ name, before string }{
		{"the old device's deletion", "DELETE ON whatsmeow_device"},
		{"the new device's save", "INSERT ON whatsmeow_device"},
		{"the login's save", "UPDATE ON user_login"},
	} {
		t.Run(step.name, func(t *testing.T) {
			s := newSignIns(t)
			old := s.signIn()
			checkRegistered(t, old, old.connectE2EE())
			s.exec(t, `INSERT INTO whatsmeow_sessions (our_jid, their_id, session) VALUES ('1234:7@msgr', '5678:1', x'00')`)
			// Signed in again, the login points to no device until the new one is stored.
			s.exec(t, `UPDATE user_login SET metadata='{}'`)
			before, _, _ := s.stored(t)

			m := s.signIn()
			s.exec(t, `CREATE TRIGGER broken BEFORE `+step.before+` BEGIN SELECT RAISE(ABORT, 'synthetic failure'); END`)
			for range 2 {
				err := m.connectE2EE()
				if err == nil || !strings.Contains(err.Error(), "synthetic failure") {
					t.Fatalf("want the synthetic failure, got %v", err)
				} else if m.WADevice != nil || m.LoginMeta.WADeviceID != 0 || m.E2EEClient != nil {
					t.Fatalf("the failed device is still in use: %v, login's device %d", m.WADevice, m.LoginMeta.WADeviceID)
				}
				if identity, sessions, loginDevice := s.stored(t); identity != before || sessions != 1 || loginDevice != 0 {
					t.Fatalf("stored state changed: same keys %v, %d sessions, login's device %d", identity == before, sessions, loginDevice)
				}
			}

			s.exec(t, `DROP TRIGGER broken`)
			checkRegistered(t, m, m.connectE2EE())
			identity, sessions, loginDevice := s.stored(t)
			if identity == before || identity != *m.WADevice.IdentityKey.Pub {
				t.Fatal("the retry uses the old device's keys")
			} else if sessions != 0 || loginDevice != 7 {
				t.Fatalf("after the retry: %d old sessions, login's device %d", sessions, loginDevice)
			}
		})
	}
}

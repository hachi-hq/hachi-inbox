//go:debug x509usefallbackroots=1
package egress_test

import (
	"context"
	"crypto/x509"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/rs/zerolog"
	"go.mau.fi/mautrix-linkedin/pkg/linkedingo"
	"go.mau.fi/mautrix-meta/pkg/instameow"
	"go.mau.fi/mautrix-meta/pkg/instameow/slidetypes"
	"go.mau.fi/mautrix-meta/pkg/messagix"
	metacookies "go.mau.fi/mautrix-meta/pkg/messagix/cookies"
	metatypes "go.mau.fi/mautrix-meta/pkg/messagix/types"
	"go.mau.fi/mautrix-twitter/pkg/twittermeow"
	xcookies "go.mau.fi/mautrix-twitter/pkg/twittermeow/cookies"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/util/keys"

	"github.com/hachi-hq/hachi-inbox/bridged/internal/egress"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/egress/egresstest"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/testlog"
)

// liveServer plays the four networks' live endpoints just far enough for their clients to hold a connection: it
// answers the handshakes and then says nothing.
type liveServer struct {
	mu    sync.Mutex
	conns map[string]int // host+path -> live connections taken so far
}

func (l *liveServer) taken(key string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.conns[key]
}

func (l *liveServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	count := func() {
		l.mu.Lock()
		l.conns[r.Host+r.URL.Path]++
		l.mu.Unlock()
	}
	switch {
	case strings.HasSuffix(r.URL.Path, "/GenerateXChatTokenMutation"):
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"data":{"user_get_x_chat_auth_token":{"token":"t"}}}`)
	case r.URL.Path == "/realtime/connect":
		count()
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"com.linkedin.realtimefrontend.ClientConnection\":{\"id\":\"11111111-1111-4111-8111-111111111111\"}}\n\n")
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	case r.Header.Get("Upgrade") == "websocket":
		c, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
		if err != nil {
			return
		}
		count()
		defer c.CloseNow()
		for {
			if _, _, err = c.Read(context.Background()); err != nil {
				return
			}
		}
	default:
		w.WriteHeader(http.StatusOK)
	}
}

// Every network's real client connects again by itself, through the backup address, after a move closed its tunnel.
// The clients are the networks' own code with their own reconnect loops; the sites behind the proxies are liveServer.
// The dead address leaves the tunnels open and silent: only their closing by the forwarder can tell the clients so
// soon (their own limits for a silent connection are 30 s and more).
func TestRealClientsReconnectThroughTheBackup(t *testing.T) {
	live := &liveServer{conns: map[string]int{}}
	srv := egresstest.NewServer(t, live)
	x509.SetFallbackRoots(srv.Roots)
	primary := egresstest.NewProxy(t, "u", "p", srv.Everywhere)
	backup := egresstest.NewProxy(t, "u", "q", srv.Everywhere)
	f, err := egress.Start(egress.Options{Primary: primary.URL(), Backup: backup.URL(), DataDir: t.TempDir(), Log: zerolog.Nop(),
		Timings: egress.Timings{Idle: 60 * time.Millisecond, Busy: 15 * time.Millisecond, Probe: 200 * time.Millisecond, Dead: 300 * time.Millisecond}})
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	log := testlog.New(t, zerolog.WarnLevel)
	ctx, cancel := context.WithCancel(log.WithContext(context.Background()))
	defer cancel()
	connectX(t, ctx, f.URL(), log)
	connectLinkedIn(t, ctx, f.URL())
	connectInstagram(t, ctx, f.URL(), log)
	connectMessenger(t, ctx, f.URL(), log)

	// Each live connection, and the host:port its client asks the proxy for.
	conns := map[string]string{
		"chat-ws.x.com/ws":                          "chat-ws.x.com:443",
		"www.linkedin.com/realtime/connect":         "www.linkedin.com:443",
		"gateway.instagram.com/ws/lightspeed":       "gateway.instagram.com:443",
		"gateway.instagram.com/ws/streamcontroller": "gateway.instagram.com:443",
		"gateway.facebook.com/ws/lightspeed":        "gateway.facebook.com:443",
	}
	wait := func(what string, limit time.Duration, ok func(key, host string) bool) {
		t.Helper()
		deadline := time.Now().Add(limit)
		for {
			var missing []string
			for key, host := range conns {
				if !ok(key, host) {
					missing = append(missing, key)
				}
			}
			if len(missing) == 0 {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("%s: not yet %v; the primary opened %v, the backup %v", what, missing, primary.Opened(), backup.Opened())
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	wait("at the start", 10*time.Second, func(key, host string) bool { return live.taken(key) > 0 && slices.Contains(primary.Opened(), host) })
	if n := len(backup.Opened()); n != 0 {
		t.Fatalf("%d connections over the backup before the move", n)
	}

	before := map[string]int{}
	primary.Kill(egresstest.Hang)
	for key := range conns {
		before[key] = live.taken(key)
	}
	// Messenger's encrypted chats have a client of their own. The fake server cannot sign its handshake, so it has no
	// connection to lose here: it dials for the first time on the dead address, and must get through after the move.
	connectEncryptedChats(t, f.URL())
	conns["web-chat-e2ee.facebook.com/ws/chat"] = "web-chat-e2ee.facebook.com:443"
	select {
	case <-f.Moves():
	case <-time.After(5 * time.Second):
		t.Fatal("it did not move")
	}
	start := time.Now()
	wait("after the move", 15*time.Second, func(key, host string) bool {
		return live.taken(key) > before[key] && slices.Contains(backup.Opened(), host)
	})
	t.Logf("all four networks are back %v after the move", time.Since(start))
	taken := primary.Taken()
	time.Sleep(time.Second)
	if got := primary.Taken(); got != taken {
		t.Errorf("%d connections to the dead address after the move", got-taken)
	}
}

func connectX(t *testing.T, ctx context.Context, proxy string, log zerolog.Logger) {
	x := twittermeow.NewClient(xcookies.NewCookies(map[string]string{"ct0": "c", "auth_token": "a"}), nil, log)
	if err := x.SetProxy(proxy); err != nil {
		t.Fatal(err)
	}
	go func() { _ = x.StartXChatWebsocket(ctx) }()
}

func connectLinkedIn(t *testing.T, ctx context.Context, proxy string) {
	if err := linkedingo.SetProxy(proxy); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = linkedingo.SetProxy("") })
	jar, err := linkedingo.NewJarFromCookieHeader(`JSESSIONID="ajax:0123456789"; li_at=not-a-session`)
	if err != nil {
		t.Fatal(err)
	}
	li := linkedingo.NewClient(ctx, linkedingo.NewURN(""), jar, "", "", "", linkedingo.Handlers{})
	if err = li.RealtimeConnect(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(li.RealtimeDisconnect)
}

func metaCookies(p metatypes.Platform, values map[metacookies.MetaCookieName]string) *metacookies.Cookies {
	c := &metacookies.Cookies{Platform: p}
	c.UpdateValues(values)
	return c
}

func connectInstagram(t *testing.T, ctx context.Context, proxy string, log zerolog.Logger) {
	ig := instameow.NewClient(instameow.ClientParams{Log: log, SeqID: 1, SeqIDTS: time.Now(),
		Cookies:      metaCookies(metatypes.Instagram, map[metacookies.MetaCookieName]string{"sessionid": "s", "csrftoken": "c", "ds_user_id": "1"}),
		EventHandler: func(context.Context, slidetypes.ClientEvent) error { return nil }})
	if err := ig.GetHTTP().SetProxy(proxy); err != nil {
		t.Fatal(err)
	}
	if err := ig.LoadState([]byte(`{"Configs":{"BrowserConfigTable":{"PolarisViewer":{"id":"1","data":{"fbid":"1"}}}}}`)); err != nil {
		t.Fatal(err)
	}
	go ig.Connect(ctx)
}

func connectMessenger(t *testing.T, ctx context.Context, proxy string, log zerolog.Logger) {
	fb := messagix.NewClient(metaCookies(metatypes.Facebook, map[metacookies.MetaCookieName]string{"xs": "x", "c_user": "1", "datr": "d"}), log, &messagix.Config{})
	if err := fb.GetHTTP().SetProxy(proxy); err != nil {
		t.Fatal(err)
	}
	fb.SetEventHandler(func(context.Context, any) {})
	if err := fb.LoadState([]byte(`{"Configs":{"BrowserConfigTable":{"CurrentUserInitialData":{"ACCOUNT_ID":"1","USER_ID":"1"}}}}`)); err != nil {
		t.Fatal(err)
	}
	if err := fb.Connect(ctx); err != nil {
		t.Fatal(err)
	}
}

// connectEncryptedChats makes the client as messagix's PrepareE2EEClient does.
func connectEncryptedChats(t *testing.T, proxy string) {
	wa := whatsmeow.NewClient(&store.Device{ID: &types.JID{User: "1", Device: 1, Server: types.MessengerServer}, NoiseKey: keys.NewKeyPair()}, nil)
	wa.MessengerConfig = &whatsmeow.MessengerConfig{BaseURL: "https://www.facebook.com", WebsocketURL: "wss://web-chat-e2ee.facebook.com/ws/chat"}
	wa.InitialAutoReconnect = true
	if err := wa.SetProxyAddress(proxy); err != nil {
		t.Fatal(err)
	}
	if err := wa.Connect(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { go wa.Disconnect() }) // it waits for the handshake to time out
}

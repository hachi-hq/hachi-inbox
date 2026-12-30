package demo

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/rs/zerolog"

	"github.com/hachi-hq/hachi-inbox/bridged/internal/app"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/bridges"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/testlog"
)

const token = "test-token-0123456789"

type obj = map[string]any

func TestEnabledOnlyByAMarkerFileInTheDataDirectory(t *testing.T) {
	dir := t.TempDir()
	if Enabled(dir) {
		t.Fatal("on without the marker file")
	}
	if err := os.Mkdir(filepath.Join(dir, MarkerFile), 0o700); err != nil {
		t.Fatal(err)
	}
	if Enabled(dir) {
		t.Fatal("on with a directory of that name")
	}
	other := t.TempDir()
	if err := os.WriteFile(filepath.Join(other, MarkerFile), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if !Enabled(other) || Enabled(dir) || Enabled(t.TempDir()) {
		t.Fatal("the marker file turns on only its own data directory")
	}
}

type harness struct {
	t   *testing.T
	a   *app.App
	srv *httptest.Server
}

func start(t *testing.T, dir string) *harness {
	t.Helper()
	log := testlog.New(t, zerolog.WarnLevel)
	a, err := app.New(app.Options{DataDir: dir, Listen: "127.0.0.1:0", Token: token, Version: "test", Networks: []bridges.Network{Network(log)}, Log: log})
	if err != nil {
		t.Fatal(err)
	}
	if err = a.StartBridges(context.Background()); err != nil {
		t.Fatal(err)
	}
	return &harness{t: t, a: a, srv: httptest.NewServer(a.Handler())}
}

func (h *harness) stop() { h.srv.Close(); h.a.Close() }

func (h *harness) do(method, path string, body, out any) {
	h.t.Helper()
	var rd io.Reader
	if body != nil {
		raw, _ := json.Marshal(body)
		rd = bytes.NewReader(raw)
	}
	req, _ := http.NewRequest(method, h.srv.URL+path, rd)
	req.Header.Set("Authorization", "Bearer "+token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	if res.StatusCode >= 300 {
		h.t.Fatalf("%s %s: %d %s", method, path, res.StatusCode, raw)
	}
	if out != nil {
		_ = json.Unmarshal(raw, out)
	}
}

func eventually(t *testing.T, what string, f func() bool) {
	t.Helper()
	for end := time.Now().Add(15 * time.Second); !f(); time.Sleep(50 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}

func (h *harness) chats() map[string]obj {
	var list struct{ Items []obj }
	h.do("GET", "/v1/chats?limit=50", nil, &list)
	out := map[string]obj{}
	for _, c := range list.Items {
		out[c["title"].(string)] = c
	}
	return out
}

func (h *harness) messages(chatID string) []obj {
	var msgs struct{ Items []obj }
	h.do("GET", "/v1/chats/"+url.PathEscape(chatID)+"/messages", nil, &msgs)
	return msgs.Items
}

func TestSignsInWritesItsChatsAndAnswers(t *testing.T) {
	replyAfter = 100 * time.Millisecond
	dir := t.TempDir()
	h := start(t, dir)
	eventually(t, "the Demo account connected", func() bool {
		var accs []obj
		h.do("GET", "/v1/accounts", nil, &accs)
		return len(accs) == 1 && accs[0]["status"] == "connected" && accs[0]["network"] == DisplayName
	})
	eventually(t, "the demo chats", func() bool { return len(h.chats()) == len(chats) })
	got := h.chats()
	for _, s := range chats {
		c, ok := got[s.title]
		if !ok {
			t.Fatalf("no chat %q: %v", s.title, got)
		}
		var msgs []obj
		eventually(t, s.title+"'s messages", func() bool { msgs = h.messages(c["id"].(string)); return len(msgs) == len(s.lines) })
	}
	maya := got["maya"]["id"].(string)
	pictures := 0
	for _, m := range h.messages(maya) {
		if m["type"] == "IMAGE" {
			pictures++
		}
	}
	if pictures != 1 {
		t.Fatalf("Maya's picture: %v", h.messages(maya))
	}

	before := len(h.messages(maya))
	h.do("POST", "/v1/chats/"+url.PathEscape(maya)+"/messages", obj{"text": "yes please!"}, nil)
	eventually(t, "Maya's answer", func() bool {
		ms := h.messages(maya)
		for _, m := range ms {
			if m["text"] == "sounds good, see you friday!" && m["isSender"] == false {
				return len(ms) == before+2
			}
		}
		return false
	})
	h.stop()

	// A restart keeps the chats as they are: nothing written twice.
	h = start(t, dir)
	defer h.stop()
	time.Sleep(time.Second)
	if n := len(h.chats()); n != len(chats) {
		t.Fatalf("after a restart: %d chats", n)
	}
	if n := len(h.messages(maya)); n != before+2 {
		t.Fatalf("after a restart: %d messages in Maya's chat, want %d", n, before+2)
	}
}

func TestOnlyTheDemoNameAndBridge(t *testing.T) {
	n := Network(zerolog.Nop())
	if n.Name != "demo" || n.BridgeID != "local-demo" || n.ChatNetwork != "Demo" {
		t.Fatalf("network: %+v", n)
	}
}

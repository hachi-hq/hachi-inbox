package app_test

import (
	"net/http"
	"testing"
)

// Task #121 (HAC-72): a login over the owner's plan is paused, not deleted: its status says so, nothing goes out to
// the network, the chats stay; a restart keeps it paused; resuming lets it send again.
func TestPausedLogin(t *testing.T) {
	dir := t.TempDir()
	h := start(t, dir)
	h.connected()
	chatID := h.chat("Paused Pal")
	h.incoming(chatID, "paused pal", "hello", 0)
	account := func() obj {
		var acc obj
		h.must("GET", "/v1/accounts/local-fakenet_qruser", nil, &acc)
		return acc
	}
	var acc obj
	h.must("POST", "/v1/bridges/local-fakenet/logins/qruser/pause", nil, &acc)
	if acc["status"] != "paused" || account()["status"] != "paused" {
		t.Fatalf("after pause: %v / %v", acc, account())
	}
	var e obj
	if s := h.do("POST", "/v1/chats/"+esc(chatID)+"/messages", obj{"text": "out"}, &e); s != http.StatusConflict || e["code"] != "PAUSED" {
		t.Fatalf("send while paused: %d %v", s, e)
	}
	// The chat and its message stay, to read.
	var c obj
	h.must("GET", "/v1/chats/"+esc(chatID), nil, &c)
	// Unknown logins are refused.
	if s := h.do("POST", "/v1/bridges/local-fakenet/logins/nobody/pause", nil, nil); s != http.StatusNotFound {
		t.Fatalf("pause unknown: %d", s)
	}
	// A restart keeps it paused.
	h.stop()
	h = start(t, dir)
	defer h.stop()
	if account()["status"] != "paused" {
		t.Fatalf("after restart: %v", account())
	}
	h.must("POST", "/v1/bridges/local-fakenet/logins/qruser/resume", nil, &acc)
	if acc["status"] == "paused" {
		t.Fatalf("after resume: %v", acc)
	}
	h.must("POST", "/v1/chats/"+esc(chatID)+"/messages", obj{"text": "out again"}, nil)
}

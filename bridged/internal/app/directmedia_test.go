package app_test

import (
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/rs/zerolog"

	"github.com/hachi-hq/hachi-inbox/bridged/internal/app"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/bridges"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/fakenet"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/localmatrix"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/testcontrol"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/testlog"
)

// startDirect is start with direct media on: the media cache in its own directory, a budget of `budget` bytes.
func startDirect(t *testing.T, budget int64) *harness {
	t.Helper()
	return startMedia(t, fakenet.New(), t.TempDir(), t.TempDir(), budget, true)
}

// startMedia starts on given directories and network, direct media on or off (a restart, a rollback).
func startMedia(t *testing.T, fn *fakenet.Connector, dir, cacheDir string, budget int64, direct bool) *harness {
	t.Helper()
	log := testlog.New(t, zerolog.WarnLevel)
	a, err := app.New(app.Options{DataDir: dir, Listen: "127.0.0.1:0", Token: token, Version: "test",
		Networks: []bridges.Network{fakenet.Network(fn)}, Log: log, Extra: testcontrol.Mount(fn),
		DirectMedia: direct, CacheDir: cacheDir, MediaCacheBytes: budget})
	if err != nil {
		t.Fatal(err)
	}
	if err = a.StartBridges(context.Background()); err != nil {
		t.Fatal(err)
	}
	return &harness{t: t, dir: dir, fn: fn, app: a, srv: httptest.NewServer(a.Handler())}
}

// asset fetches a media by its URL: the status, the bytes and their type.
func (h *harness) asset(uri string) (int, string, string) {
	h.t.Helper()
	req, _ := http.NewRequest("GET", h.srv.URL+"/v1/assets/serve?url="+url.QueryEscape(uri), nil)
	req.Header.Set("Authorization", "Bearer "+token)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(b), res.Header.Get("Content-Type")
}

// TestDirectMedia: a network's media is given by reference and fetched when first shown, once; a live
// picture is fetched as it comes, a video only when shown; the least recently shown go when over the
// budget, and one the network no longer has is MEDIA_UNAVAILABLE.
func TestDirectMedia(t *testing.T) {
	h := startDirect(t, 2500)
	defer h.stop()
	h.loginQR()
	var chat obj
	h.must("POST", "/_test/chats", obj{"title": "Alice", "type": "single", "participants": []obj{{"id": "alice", "name": "Alice A"}}}, &chat)
	dm := chat["chatID"].(string)
	media := func(mime, name, body string) string {
		var in obj
		h.must("POST", "/_test/messages", obj{"chatID": dm, "senderID": "alice", "text": "",
			"attachment": obj{"mime": mime, "name": name, "base64": base64.StdEncoding.EncodeToString([]byte(body))}}, &in)
		var m obj
		h.must("GET", "/v1/chats/"+esc(dm)+"/messages/"+esc(in["messageID"].(string)), nil, &m)
		uri := m["attachments"].([]any)[0].(obj)["srcURL"].(string)
		if !localmatrix.IsDirect(uri) {
			t.Fatalf("%s is not by reference: %s", name, uri)
		}
		return uri
	}
	pic := strings.Repeat("p", 1000)
	first := media("image/png", "a.png", pic)
	// A live picture is fetched as it comes; shown, it is the cache's (no second fetch).
	eventually(t, "the picture prefetched", func() bool { return h.fn.Downloads() == 1 })
	if st, body, ct := h.asset(first); st != 200 || body != pic || ct != "image/png" {
		t.Fatalf("picture: %d %q %s", st, body[:min(len(body), 20)], ct)
	}
	if n := h.fn.Downloads(); n != 1 {
		t.Fatalf("shown after its prefetch, fetched %d times", n)
	}
	// A video waits to be shown.
	vid := media("video/mp4", "v.mp4", strings.Repeat("v", 1000))
	time.Sleep(200 * time.Millisecond)
	if n := h.fn.Downloads(); n != 1 {
		t.Fatalf("a video fetched before it was shown (%d)", n)
	}
	if st, _, ct := h.asset(vid); st != 200 || ct != "video/mp4" || h.fn.Downloads() != 2 {
		t.Fatalf("video: %d %s, %d fetches", st, ct, h.fn.Downloads())
	}
	// A third file passes the 2,500-byte budget: the least recently shown (the picture) goes; shown again,
	// it is fetched again.
	second := media("image/png", "b.png", strings.Repeat("q", 1000))
	eventually(t, "the second picture prefetched", func() bool { return h.fn.Downloads() == 3 })
	if st, _, _ := h.asset(second); st != 200 || h.fn.Downloads() != 3 {
		t.Fatalf("the second picture: %d, %d fetches", st, h.fn.Downloads())
	}
	// It can be shown a moment before the budget is trimmed. An evicted file's entry goes last, so once the
	// entries are these two the picture is gone; none of them is asked for to find that out.
	eventually(t, "the first picture evicted", func() bool {
		cached, err := h.app.Store.CachedFiles(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		kept := map[string]bool{}
		for _, c := range cached {
			kept[c.MXC] = true
		}
		return len(kept) == 2 && kept[vid] && kept[second]
	})
	if st, _, _ := h.asset(vid); st != 200 || h.fn.Downloads() != 3 {
		t.Fatalf("the video was evicted: %d fetches", h.fn.Downloads())
	}
	if st, body, _ := h.asset(first); st != 200 || body != pic || h.fn.Downloads() != 4 {
		t.Fatalf("the evicted picture: %d, %d fetches", st, h.fn.Downloads())
	}
	// The network no longer has its media: what is cached still shows; what is not is MEDIA_UNAVAILABLE.
	late := media("video/mp4", "w.mp4", "late")
	h.fn.ForgetMedia()
	if st, _, _ := h.asset(first); st != 200 {
		t.Fatalf("a cached picture after the network forgot it: %d", st)
	}
	var e obj
	if st := h.do("GET", "/v1/assets/serve?url="+url.QueryEscape(late), nil, &e); st != 404 || e["code"] != "MEDIA_UNAVAILABLE" {
		t.Fatalf("gone: %d %v", st, e)
	}
}

// Turning direct media off (a rollback) only stops new references: a picture already shown by reference is
// still served, fetched again from the network once its cache file is gone; a reference the bridge did not
// sign (one naming any media ID, which its connector would fetch with the owner's session) is refused.
func TestDirectMediaRollbackAndForgery(t *testing.T) {
	fn := fakenet.New()
	dir, cacheDir := t.TempDir(), t.TempDir()
	h := startMedia(t, fn, dir, cacheDir, 1<<20, true)
	h.loginQR()
	var chat obj
	h.must("POST", "/_test/chats", obj{"title": "Alice", "type": "single", "participants": []obj{{"id": "alice", "name": "Alice A"}}}, &chat)
	dm := chat["chatID"].(string)
	var in obj
	h.must("POST", "/_test/messages", obj{"chatID": dm, "senderID": "alice", "text": "",
		"attachment": obj{"mime": "video/mp4", "name": "v.mp4", "base64": base64.StdEncoding.EncodeToString([]byte("video bytes"))}}, &in)
	var m obj
	h.must("GET", "/v1/chats/"+esc(dm)+"/messages/"+esc(in["messageID"].(string)), nil, &m)
	uri := m["attachments"].([]any)[0].(obj)["srcURL"].(string)
	if st, body, _ := h.asset(uri); st != 200 || body != "video bytes" {
		t.Fatalf("served: %d %q", st, body)
	}
	// Forged: the same network, a media ID of the caller's, no MAC or a wrong one.
	for _, forged := range []string{localmatrix.DirectPrefix + "fakenet.bWVkaWEtMQ", localmatrix.DirectPrefix + "fakenet.bWVkaWEtMQ.AAAAAAAAAAAAAAAAAAAAAA"} {
		if st, _, _ := h.asset(forged); st != 404 {
			t.Fatalf("forged %s served: %d", forged, st)
		}
	}
	h.stop()
	_ = os.RemoveAll(cacheDir)
	h = startMedia(t, fn, dir, cacheDir, 1<<20, false)
	defer h.stop()
	before := fn.Downloads()
	if st, body, _ := h.asset(uri); st != 200 || body != "video bytes" || fn.Downloads() != before+1 {
		t.Fatalf("after turning direct media off: %d %q, %d fetches", st, body, fn.Downloads()-before)
	}
}

// Removing an account removes its cached media: the cache stops serving it at once and after a restart (a
// cache hit would skip the network's own check that the account is signed in), and no file is left.
func TestDirectMediaAccountRemoved(t *testing.T) {
	dir, cacheDir := t.TempDir(), t.TempDir()
	fn := fakenet.New()
	h := startMedia(t, fn, dir, cacheDir, 1<<20, true)
	h.loginQR()
	var chat obj
	h.must("POST", "/_test/chats", obj{"title": "Alice", "type": "single", "participants": []obj{{"id": "alice", "name": "Alice A"}}}, &chat)
	dm := chat["chatID"].(string)
	var in obj
	pic := strings.Repeat("p", 1000)
	h.must("POST", "/_test/messages", obj{"chatID": dm, "senderID": "alice", "text": "",
		"attachment": obj{"mime": "image/png", "name": "a.png", "base64": base64.StdEncoding.EncodeToString([]byte(pic))}}, &in)
	var m obj
	h.must("GET", "/v1/chats/"+esc(dm)+"/messages/"+esc(in["messageID"].(string)), nil, &m)
	uri := m["attachments"].([]any)[0].(obj)["srcURL"].(string)
	eventually(t, "the picture prefetched", func() bool { return h.fn.Downloads() == 1 })
	if st, body, _ := h.asset(uri); st != 200 || body != pic {
		t.Fatalf("before removal: %d", st)
	}
	h.must("POST", "/v1/bridges/local-fakenet/logins/qruser/remove", obj{"scope": "current-device"}, nil)
	if st, _, _ := h.asset(uri); st == 200 {
		t.Fatal("the removed account's picture is still served")
	}
	if entries, _ := os.ReadDir(cacheDir); len(entries) != 0 {
		t.Fatalf("cache files left: %d", len(entries))
	}
	h.stop()
	h = startMedia(t, fn, dir, cacheDir, 1<<20, true)
	defer h.stop()
	if st, _, _ := h.asset(uri); st == 200 {
		t.Fatal("the removed account's picture is served after a restart")
	}
}

// A HEIC picture is served as a JPEG at its second address, saved here or given by reference; the plain address stays the file.
func TestHEICIsServedAsJPEG(t *testing.T) {
	bin := t.TempDir()
	if err := os.WriteFile(bin+"/heif-convert", []byte("#!/bin/sh\nprintf jpeg > \"$4\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	for _, direct := range []bool{true, false} {
		h := startMedia(t, fakenet.New(), t.TempDir(), t.TempDir(), 1<<20, direct)
		h.loginQR()
		var chat, in, m obj
		h.must("POST", "/_test/chats", obj{"title": "Alice", "type": "single", "participants": []obj{{"id": "alice", "name": "Alice A"}}}, &chat)
		dm := chat["chatID"].(string)
		h.must("POST", "/_test/messages", obj{"chatID": dm, "senderID": "alice", "text": "",
			"attachment": obj{"mime": "image/heic", "name": "IMG.HEIC", "base64": base64.StdEncoding.EncodeToString([]byte("heic"))}}, &in)
		h.must("GET", "/v1/chats/"+esc(dm)+"/messages/"+esc(in["messageID"].(string)), nil, &m)
		shown := m["attachments"].([]any)[0].(obj)["srcURL"].(string)
		sent := m["content"].(obj)["original"].(obj)["url"].(string)
		if localmatrix.IsDirect(sent) != direct || shown != sent+"?jpeg" {
			t.Fatalf("%s %s", shown, sent)
		}
		for uri, want := range map[string]string{shown: "200 jpeg image/jpeg", sent: "200 heic image/heic", sent + "x?jpeg": "404"} {
			if st, body, ct := h.asset(uri); !strings.HasPrefix(fmt.Sprint(st, " ", body, " ", ct), want) {
				t.Errorf("%s: %d %s %s", uri, st, body, ct)
			}
		}
		h.stop()
	}
}

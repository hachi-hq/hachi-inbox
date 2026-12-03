package app_test

import (
	"strings"
	"testing"
)

// TestResolveMedia: a reel kept as its preview (as Instagram's history comes) is fetched whole when
// asked: a video with the preview as its poster, the link still its text, not shown as edited; asked
// again, it is not fetched again; one the network no longer gives is a 502, not asked for again soon.
func TestResolveMedia(t *testing.T) {
	h := start(t, t.TempDir())
	defer h.stop()
	h.loginQR()
	var chat obj
	h.must("POST", "/_test/chats", obj{"title": "Alice", "type": "single", "participants": []obj{{"id": "alice", "name": "Alice A"}}}, &chat)
	dm := chat["chatID"].(string)
	share := func(link string) string {
		var in obj
		h.must("POST", "/_test/messages", obj{"chatID": dm, "senderID": "alice", "text": link, "share": true,
			"attachment": obj{"mime": "image/jpeg", "name": "preview.jpg", "base64": "aGVsbG8="}}, &in)
		return in["messageID"].(string)
	}
	const link = "https://www.instagram.com/reel/DAbCdEfGhIj/"
	reel := share(link)
	var m obj
	h.must("GET", "/v1/chats/"+esc(dm)+"/messages/"+esc(reel), nil, &m)
	atts, _ := m["attachments"].([]any)
	if m["type"] != "IMAGE" || m["text"] != link || len(atts) != 1 {
		t.Fatalf("the preview: %v", m)
	}
	preview := atts[0].(obj)["srcURL"]

	w := h.ws(nil)
	defer w.close()
	h.must("POST", "/v1/chats/"+esc(dm)+"/messages/"+esc(reel)+"/resolve-media", nil, &m)
	atts, _ = m["attachments"].([]any)
	if m["type"] != "VIDEO" || m["text"] != link || len(atts) != 1 || m["editedTimestamp"] != nil {
		t.Fatalf("fetched: %v", m)
	}
	if a := atts[0].(obj); a["type"] != "video" || a["posterImg"] != preview || a["srcURL"] == preview {
		t.Fatalf("the video: %v", a)
	}
	w.next(func(e obj) bool { return e["type"] == "message.upserted" && e["chatID"] == dm && hasID(e, reel) })
	h.must("POST", "/v1/chats/"+esc(dm)+"/messages/"+esc(reel)+"/resolve-media", nil, &m)
	if h.fn.Resolves() != 1 || m["type"] != "VIDEO" {
		t.Fatalf("asked again: %d resolves, %v", h.fn.Resolves(), m["type"])
	}

	gone := share("https://www.instagram.com/gone/reel/DXyZ/")
	for i := 0; i < 2; i++ {
		var e obj
		if st := h.do("POST", "/v1/chats/"+esc(dm)+"/messages/"+esc(gone)+"/resolve-media", nil, &e); st != 502 || e["code"] != "MEDIA_UNAVAILABLE" {
			t.Fatalf("gone (%d): %d %v", i, st, e)
		}
	}
	if h.fn.Resolves() != 2 {
		t.Fatalf("a refused share asked again at once: %d resolves", h.fn.Resolves())
	}

	// A message with nothing to fetch is answered as it is.
	var in obj
	h.must("POST", "/_test/messages", obj{"chatID": dm, "senderID": "alice", "text": "hi"}, &in)
	h.must("POST", "/v1/chats/"+esc(dm)+"/messages/"+esc(in["messageID"].(string))+"/resolve-media", nil, &m)
	if m["text"] != "hi" || h.fn.Resolves() != 2 {
		t.Fatalf("plain: %v, %d resolves", m, h.fn.Resolves())
	}
}

// TestReelStream: a shared reel's link on Instagram's CDN, looked up once and kept while it works; a post that
// is no reel, or a plain message, is NOT_A_REEL; one the network refuses is a 502, not asked again soon.
func TestReelStream(t *testing.T) {
	h := start(t, t.TempDir())
	defer h.stop()
	h.loginQR()
	var chat obj
	h.must("POST", "/_test/chats", obj{"title": "Alice", "type": "single", "participants": []obj{{"id": "alice", "name": "Alice A"}}}, &chat)
	dm := chat["chatID"].(string)
	share := func(link string) string {
		var in obj
		h.must("POST", "/_test/messages", obj{"chatID": dm, "senderID": "alice", "text": link, "share": true,
			"attachment": obj{"mime": "image/jpeg", "name": "preview.jpg", "base64": "aGVsbG8="}}, &in)
		return in["messageID"].(string)
	}
	path := func(id string) string { return "/v1/chats/" + esc(dm) + "/messages/" + esc(id) + "/reel-stream" }
	reel := share("https://www.instagram.com/reel/DAbCdEfGhIj/")
	var s obj
	h.must("POST", path(reel), nil, &s)
	link, _ := s["url"].(string)
	if !strings.HasPrefix(link, "https://scontent-sea1-1.cdninstagram.com/") || s["mimeType"] != "video/mp4" || s["width"] != 720.0 || s["height"] != 1280.0 || s["expiresAt"] == nil {
		t.Fatalf("the link: %v", s)
	}
	h.must("POST", path(reel), nil, &s)
	if h.fn.ReelLookups() != 1 || s["url"] != link {
		t.Fatalf("asked again: %d lookups, %v", h.fn.ReelLookups(), s["url"])
	}
	var e obj
	post := share("https://www.instagram.com/p/DPostCodeXY/")
	if st := h.do("POST", path(post), nil, &e); st != 404 || e["code"] != "NOT_A_REEL" {
		t.Fatalf("a post: %d %v", st, e)
	}
	var in obj
	h.must("POST", "/_test/messages", obj{"chatID": dm, "senderID": "alice", "text": "hi"}, &in)
	if st := h.do("POST", path(in["messageID"].(string)), nil, &e); st != 404 || e["code"] != "NOT_A_REEL" {
		t.Fatalf("a plain message: %d %v", st, e)
	}
	gone := share("https://www.instagram.com/gone/reel/DXyZ/")
	before := h.fn.ReelLookups()
	for i := 0; i < 2; i++ {
		if st := h.do("POST", path(gone), nil, &e); st != 502 || e["code"] != "MEDIA_UNAVAILABLE" {
			t.Fatalf("gone (%d): %d %v", i, st, e)
		}
	}
	if h.fn.ReelLookups() != before+1 {
		t.Fatalf("a refused reel asked again at once: %d lookups", h.fn.ReelLookups()-before)
	}
}

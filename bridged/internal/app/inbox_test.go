package app_test

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/hachi-hq/hachi-inbox/bridged/internal/views"
)

func (h *harness) chat(title string) string {
	var c obj
	h.must("POST", "/_test/chats", obj{"title": title, "type": "single", "participants": []obj{{"id": strings.ToLower(title), "name": title}}}, &c)
	return c["chatID"].(string)
}

func (h *harness) incoming(chatID, sender, text string, ts int64) string {
	body := obj{"chatID": chatID, "senderID": sender, "text": text}
	if ts > 0 {
		body["ts"] = ts
	}
	var in obj
	h.must("POST", "/_test/messages", body, &in)
	return in["messageID"].(string)
}

func (h *harness) connected() {
	h.loginQR()
	eventually(h.t, "account connected", func() bool {
		var accs []obj
		h.must("GET", "/v1/accounts", nil, &accs)
		return len(accs) == 1 && accs[0]["status"] == "connected"
	})
}

// The list is ordered by each chat's newest message, not by when its room was made (a first sync
// makes every room before it backfills them), and a chat with no message has no lastActivity.
func TestChatOrderIsNewestMessage(t *testing.T) {
	h := start(t, t.TempDir())
	defer h.stop()
	h.connected()
	now := time.Now()
	yesterday, twoYears := now.Add(-24*time.Hour).UnixMilli(), now.Add(-2*365*24*time.Hour).UnixMilli()
	recent := h.chat("Recent")
	h.incoming(recent, "recent", "from yesterday", yesterday)
	old := h.chat("Old")
	h.incoming(old, "old", "from two years ago", twoYears)
	empty := h.chat("Empty")

	var list struct{ Items []obj }
	h.must("GET", "/v1/chats", nil, &list)
	want := []struct {
		id, activity string
	}{{recent, views.ISO(yesterday)}, {old, views.ISO(twoYears)}, {empty, ""}}
	if len(list.Items) != len(want) {
		t.Fatalf("chats: %v", list.Items)
	}
	for i, w := range want {
		got, _ := list.Items[i]["lastActivity"].(string)
		if list.Items[i]["id"] != w.id || got != w.activity {
			t.Fatalf("chat %d: %v %q, want %s %q", i, list.Items[i]["title"], got, w.id, w.activity)
		}
	}
	// lastActivityAfter sees the chat by its message's time.
	var found struct{ Items []obj }
	h.must("GET", "/v1/chats/search?lastActivityAfter="+url.QueryEscape(views.ISO(now.Add(-48*time.Hour).UnixMilli())), nil, &found)
	if len(found.Items) != 1 || found.Items[0]["id"] != recent {
		t.Fatalf("lastActivityAfter: %v", found.Items)
	}
}

// A reply the network stamps in the same second as our send (WhatsApp has whole seconds) comes
// after it: it is the preview and it is unread.
func TestSameSecondReplyIsUnread(t *testing.T) {
	h := start(t, t.TempDir())
	defer h.stop()
	h.connected()
	chatID := h.chat("Ann")
	h.incoming(chatID, "ann", "hello", time.Now().Add(-time.Minute).UnixMilli())
	var sent, m obj
	h.must("POST", "/v1/chats/"+esc(chatID)+"/messages", obj{"text": "hi"}, &sent)
	mine := sent["pendingMessageID"].(string)
	eventually(t, "send success", func() bool {
		h.must("GET", "/v1/chats/"+esc(chatID)+"/messages/"+esc(mine), nil, &m)
		ss, _ := m["sendStatus"].(obj)
		return ss != nil && ss["status"] == "SUCCESS"
	})
	at, _ := time.Parse(time.RFC3339Nano, m["timestamp"].(string))
	// Stamped at the start of our send's second, so before it by the clock.
	reply := h.incoming(chatID, "ann", "auto-reply", at.Truncate(time.Second).Add(-time.Millisecond).UnixMilli())
	var c obj
	h.must("GET", "/v1/chats/"+esc(chatID), nil, &c)
	if c["unreadCount"] != float64(1) {
		t.Fatalf("unreadCount %v, want 1", c["unreadCount"])
	}
	var msgs struct{ Items []obj }
	h.must("GET", "/v1/chats/"+esc(chatID)+"/messages", nil, &msgs)
	// Newest first.
	if last := msgs.Items[0]; last["id"] != reply || last["isUnread"] != true || msgs.Items[1]["id"] != mine {
		t.Fatalf("newest messages %v, want the unread reply, then ours", msgs.Items)
	}
	var list struct{ Items []obj }
	h.must("GET", "/v1/chats", nil, &list)
	if p := list.Items[0]["preview"].(obj); p["id"] != reply {
		t.Fatalf("preview %v, want the reply", p)
	}
}

// Removing an account leaves none of its media to serve and none of its messages to replay.
func TestRemovedAccountLeavesNoMediaOrLog(t *testing.T) {
	h := start(t, t.TempDir())
	defer h.stop()
	h.connected()
	chatID := h.chat("Sec")
	var in, m obj
	h.must("POST", "/_test/messages", obj{"chatID": chatID, "senderID": "sec", "text": "the secret plan", "attachment": obj{"mime": "image/png", "name": "secret.png", "base64": "aGVsbG8gc2VjcmV0"}}, &in)
	h.must("GET", "/v1/chats/"+esc(chatID)+"/messages/"+esc(in["messageID"].(string)), nil, &m)
	src := m["attachments"].([]any)[0].(obj)["srcURL"].(string)
	serve := "/v1/assets/serve?url=" + url.QueryEscape(src)
	if st := h.do("GET", serve, nil, nil); st != 200 {
		t.Fatalf("serve before remove: %d", st)
	}
	// An upload sent in the chat goes with it too.
	up := h.upload("plan.txt", "text/plain", []byte("step one"))
	var sent obj
	h.must("POST", "/v1/chats/"+esc(chatID)+"/messages", obj{"attachment": obj{"uploadID": up["uploadID"], "fileName": "plan.txt", "mimeType": "text/plain"}}, &sent)
	eventually(t, "attachment sent", func() bool {
		h.must("GET", "/v1/chats/"+esc(chatID)+"/messages/"+esc(sent["pendingMessageID"].(string)), nil, &m)
		ss, _ := m["sendStatus"].(obj)
		return ss != nil && ss["status"] == "SUCCESS"
	})
	h.app.Hub.Flush()

	h.must("POST", "/v1/bridges/local-fakenet/logins/qruser/remove", obj{"scope": "current-device"}, nil)
	eventually(t, "chat removed", func() bool {
		var list struct{ Items []obj }
		h.must("GET", "/v1/chats", nil, &list)
		return len(list.Items) == 0
	})
	for _, u := range []string{serve, "/v1/assets/serve?url=" + url.QueryEscape(up["srcURL"].(string))} {
		if st := h.do("GET", u, nil, nil); st != 404 {
			t.Fatalf("%s after remove: %d, want 404", u, st)
		}
	}
	files, _ := os.ReadDir(h.app.Store.MediaDir())
	if len(files) != 0 {
		t.Fatalf("media left on disk: %d files", len(files))
	}
	h.app.Hub.Flush()
	log, err := h.app.Store.LogSince(context.Background(), 0, 10_000)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range log {
		if e.ChatID == chatID && e.Type != "chat.deleted" {
			t.Fatalf("replayable after remove: %s %s", e.Type, e.Payload)
		}
		if strings.Contains(e.Payload, "secret plan") || strings.Contains(e.Payload, "secret.png") {
			t.Fatalf("log still has the message: %s", e.Payload)
		}
	}
}

// GET /v1/chats takes inbox and unreadOnly as search does (ours: Beeper's /v1/chats has neither; task #508), so the
// connector's unread summary gets the main inbox's unread chats alone (inbox=primary&unreadOnly=true), each with its
// preview, newest first and paged by the cursor however many read chats lie between them. They are the chats the
// connector keeps of the whole list: unreadCount > 0 or isMarkedUnread, and neither isArchived nor isLowPriority.
func TestListChatsUnreadOnly(t *testing.T) {
	h := start(t, t.TempDir())
	defer h.stop()
	h.connected()
	// Newest first, each chat's one message a minute older than the one before; read chats in between the unread ones.
	chats := []struct{ title, state string }{
		{"Uma", "unread"}, {"Rae", "read"}, {"Mia", "marked"}, {"Ava", "archived"}, {"Rob", "read"}, {"Leo", "low"},
		{"Una", "unread"}, {"Ron", "read"}, {"Rex", "read"}, {"Max", "marked"}, {"Ula", "unread"},
	}
	ids, last := map[string]string{}, map[string]string{}
	base := time.Now().Add(-time.Hour).UnixMilli()
	for i, c := range chats {
		id := h.chat(c.title)
		ids[id] = c.title
		last[id] = h.incoming(id, strings.ToLower(c.title), "hi from "+c.title, base-int64(i)*60_000)
		switch c.state {
		case "read":
			h.must("POST", "/v1/chats/"+esc(id)+"/read", obj{}, nil)
		case "marked":
			// Read, then marked unread by the owner: no unread message, and unread all the same.
			h.must("POST", "/v1/chats/"+esc(id)+"/read", obj{}, nil)
			h.must("POST", "/v1/chats/"+esc(id)+"/unread", obj{}, nil)
		case "archived":
			h.must("POST", "/v1/chats/"+esc(id)+"/archive", obj{"archived": true}, nil)
		case "low":
			// No route sets it (a network's tag would): the store does.
			if err := h.app.Store.SetInbox(context.Background(), id, "low_priority", true, false); err != nil {
				t.Fatal(err)
			}
		}
	}
	// A chat with no message yet: nothing unread, last in the list.
	ids[h.chat("Eve")] = "Eve"

	type page struct {
		Items        []obj
		HasMore      bool
		OldestCursor *string
		NewestCursor *string
	}
	titles := func(items []obj) []string {
		out := []string{}
		for _, c := range items {
			out = append(out, ids[c["id"].(string)])
		}
		return out
	}
	// The connector's own rule, over the whole list as it was read before.
	var all page
	h.must("GET", "/v1/chats?limit=200", nil, &all)
	if len(all.Items) != len(chats)+1 || all.HasMore {
		t.Fatalf("whole list: %d chats, hasMore %v", len(all.Items), all.HasMore)
	}
	var kept []obj
	for _, c := range all.Items {
		if (c["unreadCount"].(float64) > 0 || c["isMarkedUnread"] == true) && c["isArchived"] != true && c["isLowPriority"] != true {
			kept = append(kept, c)
		}
	}
	want := []string{"Uma", "Mia", "Una", "Max", "Ula"}
	if fmt.Sprint(titles(kept)) != fmt.Sprint(want) {
		t.Fatalf("the connector's rule keeps %v, want %v", titles(kept), want)
	}

	// Paged two at a time: the same chats in the same order, each with its preview.
	const unread = "/v1/chats?inbox=primary&unreadOnly=true&limit=2"
	var got []obj
	var p page
	for path, n := unread, 0; ; n++ {
		p = page{}
		h.must("GET", path, nil, &p)
		got = append(got, p.Items...)
		if !p.HasMore {
			break
		}
		if n > 5 || p.OldestCursor == nil {
			t.Fatalf("paging did not end: %v", titles(got))
		}
		path = unread + "&direction=before&cursor=" + url.QueryEscape(*p.OldestCursor)
	}
	if fmt.Sprint(titles(got)) != fmt.Sprint(want) {
		t.Fatalf("inbox=primary&unreadOnly=true: %v, want %v", titles(got), want)
	}
	for i, c := range got {
		if fmt.Sprint(c) != fmt.Sprint(kept[i]) {
			t.Fatalf("%s differs from the whole list's:\n%v\n%v", ids[c["id"].(string)], c, kept[i])
		}
		if p, _ := c["preview"].(obj); p == nil || p["id"] != last[c["id"].(string)] {
			t.Fatalf("%s preview %v, want its message", ids[c["id"].(string)], c["preview"])
		}
	}

	// Back up from the last page (direction=after): the two unread chats just newer than it, still newest first.
	if p.NewestCursor == nil {
		t.Fatal("last page without a cursor")
	}
	var newer page
	h.must("GET", unread+"&direction=after&cursor="+url.QueryEscape(*p.NewestCursor), nil, &newer)
	if fmt.Sprint(titles(newer.Items)) != fmt.Sprint([]string{"Una", "Max"}) {
		t.Fatalf("direction=after: %v", titles(newer.Items))
	}

	// Each alone, as on search: unreadOnly keeps the archived and low-priority unread chats; inbox=primary keeps read ones.
	for path, want := range map[string][]string{
		"/v1/chats?unreadOnly=true":                []string{"Uma", "Mia", "Ava", "Leo", "Una", "Max", "Ula"},
		"/v1/chats?unreadOnly=false&inbox=primary": []string{"Uma", "Rae", "Mia", "Rob", "Una", "Ron", "Rex", "Max", "Ula", "Eve"},
		"/v1/chats?inbox=archive&unreadOnly=true":  []string{"Ava"},
		"/v1/chats?inbox=low-priority":             []string{"Leo"},
	} {
		var l page
		h.must("GET", path, nil, &l)
		if fmt.Sprint(titles(l.Items)) != fmt.Sprint(want) {
			t.Fatalf("%s: %v, want %v", path, titles(l.Items), want)
		}
	}
	for _, path := range []string{"/v1/chats?unreadOnly=yes", "/v1/chats?inbox=everything"} {
		if st := h.do("GET", path, nil, nil); st != 400 {
			t.Fatalf("%s: %d, want 400", path, st)
		}
	}
}

// GET /v1/chats/{id}/messages takes limit (1 to 100; ours: Beeper's has none and answers 20). The connector's
// read_chat asks hachi-bridged for the messages it wants in one call (task #508, audit inbox-5): that call's answer is
// the answers of the calls of 20 it made before, joined, and its cursor goes on from where they would have.
func TestMessagesLimitIsThePagesOfTwentyJoined(t *testing.T) {
	h := start(t, t.TempDir())
	defer h.stop()
	h.connected()
	chatID := h.chat("Lim")
	base := time.Now().Add(-time.Hour).UnixMilli()
	for i := 0; i < 45; i++ {
		h.incoming(chatID, "lim", fmt.Sprintf("message %d", i), base+int64(i)*1000)
	}
	type page struct {
		Items        []obj
		HasMore      bool
		OldestCursor *string
	}
	messages := "/v1/chats/" + esc(chatID) + "/messages"
	get := func(query string) page {
		t.Helper()
		var p page
		h.must("GET", messages+query, nil, &p)
		return p
	}
	// As before: 20 a call, three calls for the chat's 45.
	var twenties []obj
	for query, n := "", 0; ; n++ {
		p := get(query)
		twenties = append(twenties, p.Items...)
		if !p.HasMore {
			break
		}
		if len(p.Items) != 20 || p.OldestCursor == nil || n > 3 {
			t.Fatalf("a page of %d with no limit (call %d)", len(p.Items), n)
		}
		query = "?direction=before&cursor=" + url.QueryEscape(*p.OldestCursor)
	}
	if len(twenties) != 45 || twenties[0]["text"] != "message 44" || twenties[44]["text"] != "message 0" {
		t.Fatalf("pages of 20: %d messages", len(twenties))
	}
	same := func(what string, got, want []obj) {
		t.Helper()
		if len(got) != len(want) {
			t.Fatalf("%s: %d messages, want %d", what, len(got), len(want))
		}
		for i := range got {
			if fmt.Sprint(got[i]) != fmt.Sprint(want[i]) {
				t.Fatalf("%s: message %d differs:\n%v\n%v", what, i, got[i], want[i])
			}
		}
	}
	first := get("?limit=30")
	same("limit=30", first.Items, twenties[:30])
	if !first.HasMore || first.OldestCursor == nil {
		t.Fatal("limit=30: no more, with 15 left")
	}
	rest := get("?limit=30&direction=before&cursor=" + url.QueryEscape(*first.OldestCursor))
	same("the page after limit=30", rest.Items, twenties[30:])
	if rest.HasMore {
		t.Fatal("the last page says more")
	}
	// A cursor from a page of one size is good for a page of another: it only says where to go on from.
	same("the default page after limit=30", get("?direction=before&cursor="+url.QueryEscape(*first.OldestCursor)).Items, twenties[30:])
	whole := get("?limit=100")
	same("limit=100", whole.Items, twenties)
	if whole.HasMore {
		t.Fatal("limit=100: more, with all 45 given")
	}
	same("limit=1", get("?limit=1").Items, twenties[:1])
	for _, q := range []string{"?limit=101", "?limit=0", "?limit=many"} {
		if st := h.do("GET", messages+q, nil, nil); st != 400 {
			t.Fatalf("%s: %d, want 400", q, st)
		}
	}
}

// Task #508: an unread index that cannot be built (a full disk while it is written) does not keep Hachi Bridge from
// starting. It starts, says so in its log, and lists the unread chats as it did. Here a table of the index's name is
// in its way.
func TestStartsWhenAnUnreadIndexCannotBeBuilt(t *testing.T) {
	dir := t.TempDir()
	h := start(t, dir)
	h.connected()
	base := time.Now().Add(-time.Hour).UnixMilli()
	for i, title := range []string{"Uma", "Rae", "Una", "Ron"} {
		id := h.chat(title)
		h.incoming(id, strings.ToLower(title), "hi from "+title, base-int64(i)*60_000)
		h.incoming(id, strings.ToLower(title), "and again", base-int64(i)*60_000+1000)
		if strings.HasPrefix(title, "R") {
			h.must("POST", "/v1/chats/"+esc(id)+"/read", obj{}, nil)
		}
	}
	const unread = "/v1/chats?inbox=primary&unreadOnly=true&limit=50"
	list := func() string {
		var p struct{ Items []obj }
		h.must("GET", unread, nil, &p)
		var out []string
		for _, c := range p.Items {
			out = append(out, fmt.Sprintf("%v %v", c["id"], c["unreadCount"]))
		}
		return strings.Join(out, ", ")
	}
	want := list()
	if strings.Count(want, " 2") != 2 || strings.Count(want, ",") != 1 {
		t.Fatalf("unread chats: %s", want)
	}
	if errs := h.app.Store.IndexErrors(); len(errs) != 0 {
		t.Fatalf("index errors of a plain start: %v", errs)
	}
	for _, q := range []string{`DROP INDEX events_unread`, `DROP INDEX events_unread_mentions`, `CREATE TABLE events_unread (x)`, `CREATE TABLE events_unread_mentions (x)`} {
		if _, err := h.app.Store.DB().Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	h.stop()

	h = start(t, dir)
	defer h.stop()
	if errs := h.app.Store.IndexErrors(); len(errs) != 2 {
		t.Fatalf("index errors: %v", errs)
	}
	if got := list(); got != want {
		t.Fatalf("unread chats without the indexes: %s, want %s", got, want)
	}
}

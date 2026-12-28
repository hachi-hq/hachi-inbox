package localmatrix

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"

	"github.com/hachi-hq/hachi-inbox/bridged/internal/store"
)

// Each stored event, as a connector writes it (or wrote it), and what a message says of it: the text, the content and
// the links as JSON.
func TestRead(t *testing.T) {
	html := func(body, formatted string) string {
		raw, _ := json.Marshal(map[string]any{"msgtype": "m.text", "body": body, "format": "org.matrix.custom.html", "formatted_body": formatted})
		return string(raw)
	}
	cases := []struct{ name, raw, typ, text, content, links string }{
		{"plain", `{"msgtype":"m.text","body":"a\u0000b\tc\nd"}`, "TEXT", "ab\tc\nd", `{}`, ``},
		{"nothing stored", `{}`, "", "", `{}`, ``},
		{"a list in a list", html("x", `<ol><li>a<ol start="8"><li>b</li><li>c</li></ol></li><li>d<ul><li>e</li></ul></li><li>f</li></ol>`), "TEXT",
			"1. a\n8. b\n9. c\n2. d\n• e\n3. f", `{}`, ``},
		{"a link whose words are another address", html("x", `<a href="https://evil.example/"><strong>https://mybank.com</strong></a>, <a href="https://x.com/a">https://X.com</a>`), "TEXT",
			"https://mybank.com (https://evil.example/), https://X.com",
			`{"marks":[{"at":0,"len":18,"kind":"link","href":"https://evil.example/"},{"at":0,"len":18,"kind":"bold"},{"at":44,"len":13,"kind":"link","href":"https://x.com/a"}]}`, ``},
		{"marks count UTF-16 units", html("x", `😀 <strong>bo<em>ld</em></strong> <del>s</del><u>u</u><code>c</code>`), "TEXT", "😀 bold suc",
			`{"marks":[{"at":3,"len":4,"kind":"bold"},{"at":5,"len":2,"kind":"italic"},{"at":8,"len":1,"kind":"strike"},{"at":9,"len":1,"kind":"underline"},{"at":10,"len":1,"kind":"code"}]}`, ``},
		{"lines and blocks", html("x", "one<br>two<p>three</p>\n<p>four</p><blockquote>said</blockquote>after<pre><code>a\n\n  b</code></pre>"), "TEXT",
			"one\ntwo\n\nthree\n\nfour\n\nsaid\nafter\na\n\n  b", `{"marks":[{"at":22,"len":4,"kind":"quote"},{"at":33,"len":6,"kind":"pre"}]}`, ``},
		{"lists", html("x", `<h2>Do</h2><ol start="3"><li>a</li><li>b</li></ol><ul><li><input type="checkbox" checked>c</li></ul><table><tr><td>1</td><td>2</td></tr></table>`), "TEXT",
			"Do\n\n3. a\n4. b\n• [x] c\n1 | 2", `{"marks":[{"at":0,"len":2,"kind":"bold"}]}`, ``},
		{"links and people", html("x", `<a href="https://x.com/é?a=1">here</a> <a href="https://x.com">https://x.com</a> <a href="https://matrix.to/#/@w_1:hachi.local">Ann</a> <a href="javascript:x">no</a> <a href="mailto:a@b.c">a@b.c</a>`), "TEXT",
			"here https://x.com Ann no a@b.c", `{"marks":[{"at":0,"len":4,"kind":"link","href":"https://x.com/%C3%A9?a=1"},{"at":19,"len":3,"kind":"mention"}]}`, ``},
		{"hidden words, a mark without words", html("x", `<strong></strong>a <span data-mx-spoiler>b</span><em><br></em>`), "TEXT", "a b", `{"marks":[{"at":2,"len":1,"kind":"hidden"}]}`, ``},
		{"the converter's marks without HTML", `{"msgtype":"m.text","body":"hi you","im.hachi.content":{"marks":[{"at":0,"len":2,"kind":"bold"}]}}`, "TEXT", "hi you", `{"marks":[{"at":0,"len":2,"kind":"bold"}]}`, ``},

		{"WhatsApp and X forward", html("↷ Forwarded\n\nhi", `<p data-mx-forwarded-notice><em>↷ Forwarded</em></p>hi`), "TEXT", "hi", `{"about":{"of":"forward"}}`, ``},
		{"Telegram forward", html("Forwarded message from Dan\n> hi all", `Forwarded message from <strong>Dan</strong><br><blockquote data-telegram-forward>hi <em>all</em></blockquote>`), "TEXT", "hi all",
			`{"about":{"of":"forward","name":"Dan"},"marks":[{"at":3,"len":3,"kind":"italic"}]}`, ``},
		{"Telegram forward from nobody known", html("x", `Forwarded message from unknown user<br><blockquote data-telegram-forward>hi</blockquote>`), "TEXT", "hi", `{"about":{"of":"forward"}}`, ``},
		{"Telegram forward of a bare picture", `{"msgtype":"m.image","body":"Forwarded message from Dan\n\n> ","filename":"a.jpg","formatted_body":"Forwarded message from <strong>Dan</strong>","url":"mxc://x/y"}`, "IMAGE", "",
			`{"about":{"of":"forward","name":"Dan"}}`, ``},
		{"a caption that says it is a forward", `{"msgtype":"m.image","body":"Forwarded message from My Bank","filename":"a.jpg","formatted_body":"Forwarded message from <strong>My Bank</strong>","url":"mxc://x/y"}`, "IMAGE",
			"Forwarded message from My Bank", `{"marks":[{"at":23,"len":7,"kind":"bold"}]}`, ``},
		{"a caption that ends as one", `{"msgtype":"m.image","body":"Forwarded message from My Bank\n\n> ","filename":"a.jpg","formatted_body":"Forwarded message from My Bank<br><br><blockquote></blockquote>","url":"mxc://x/y"}`, "IMAGE",
			"Forwarded message from My Bank", `{}`, ``},

		{"a video's still", `{"msgtype":"m.video","body":"a.mp4","filename":"a.mp4","url":"mxc://x/y","info":{"thumbnail_url":"mxc://x/z","thumbnail_info":{"w":9,"h":16}}}`, "VIDEO", "",
			`{"poster":{"url":"mxc://x/z","width":9,"height":16}}`, ``},
		{"a covered video's still", `{"msgtype":"m.video","body":"a.mp4","filename":"a.mp4","url":"mxc://x/y","info":{"thumbnail_url":"mxc://x/z"},"im.hachi.content":{"hidden":true}}`, "VIDEO", "", `{"hidden":true}`, ``},
		{"a file's thumbnail", `{"msgtype":"m.file","body":"a.pdf","filename":"a.pdf","url":"mxc://x/y","info":{"thumbnail_url":"mxc://x/z"}}`, "FILE", "", `{}`, ``},

		{"chips", html("x", `<span data-hachi="button" data-href="https://x.com/é">Open</span> <span data-hachi="button">Copy <code>42</code></span> <span data-hachi="reply" data-href="https://x.com/">Yes</span> <span data-hachi="command">/start</span> <span data-hachi="later">z</span>`), "TEXT",
			"Open Copy 42 Yes /start z", `{"marks":[{"at":0,"len":4,"kind":"button","href":"https://x.com/%C3%A9"},{"at":5,"len":7,"kind":"button"},{"at":10,"len":2,"kind":"code"},{"at":13,"len":3,"kind":"reply"},{"at":17,"len":6,"kind":"command"}]}`, ``},
		{"a button whose words are another address", html("x", `<span data-hachi="button" data-href="https://evil.example/">https://mybank.com</span> <span data-hachi="button" data-href="https://a.b/">https://a.b/</span>`), "TEXT",
			"https://mybank.com (https://evil.example/) https://a.b/", `{"marks":[{"at":0,"len":18,"kind":"button","href":"https://evil.example/"},{"at":43,"len":12,"kind":"button","href":"https://a.b/"}]}`, ``},
		{"emoji of its own", html("x", `a <strong><img data-mx-emoticon src="mxc://x/y" alt="👍" height="32"></strong><img data-mx-emoticon src="mxc://x/y"><img data-mx-emoticon src="https://x.y/z" alt="😀">`), "TEXT",
			"a 👍😀", `{"marks":[{"at":2,"len":2,"kind":"bold"},{"at":2,"len":2,"kind":"emoji","src":"mxc://x/y"}]}`, ``},
		{"disappears after a time", `{"msgtype":"m.text","body":"hi","com.beeper.disappearing_timer":{"type":"after_send","timer":86400000}}`, "TEXT", "hi", `{"timed":true}`, ``},
		{"stays", `{"msgtype":"m.text","body":"hi","com.beeper.disappearing_timer":{}}`, "TEXT", "hi", `{}`, ``},
		{"covered picture", `{"msgtype":"m.image","body":"a.jpg","url":"mxc://x/y","page.codeberg.everypizza.msc4193.spoiler":true}`, "IMAGE", "", `{"hidden":true}`, ``},
		{"a kind that is somebody's words", `{"msgtype":"m.notice","body":"","im.hachi.content":{"kind":"unknown"}}`, "TEXT", "", `{"kind":"unknown"}`, ``},
		{"quiz", `{"msgtype":"m.text","body":"2+2?\n\n1. 4\n\n(This message is a poll.)","im.hachi.content":{"kind":"quiz"},"org.matrix.msc3381.poll.start":{"question":{"org.matrix.msc1767.text":"2+2?"},"answers":[{"id":"a","org.matrix.msc1767.text":"4"}]}}`, "TEXT", "2+2?\n- 4", `{"kind":"quiz"}`, ``},
		{"the network's own ad", `{"msgtype":"m.notice","body":"Ship faster","im.hachi.content":{"kind":"ad"}}`, "NOTICE", "Ship faster", `{"kind":"ad"}`, ``},
		{"the network's line about an event", `{"msgtype":"m.notice","body":"Ana created Climbing.","im.hachi.content":{"kind":"event"}}`, "NOTICE", "Ana created Climbing.", `{"kind":"event"}`, ``},
		{"a person's event", `{"msgtype":"m.text","body":"Climbing","im.hachi.content":{"kind":"event"}}`, "TEXT", "Climbing", `{"kind":"event"}`, ``},
		{"a line of the chat", `{"msgtype":"m.text","body":"","im.hachi.content":{"kind":"call_missed"}}`, "NOTICE", "", `{"kind":"call_missed"}`, ``},
		{"timer", `{"msgtype":"m.notice","body":"Set the disappearing message timer to 7 days","com.beeper.action_message":{"type":"disappearing_timer","timer":604800000}}`, "NOTICE", "7 d", `{"kind":"timer_on"}`, ``},
		{"timer of a day", `{"msgtype":"m.notice","body":"x","com.beeper.action_message":{"type":"disappearing_timer","timer":86400000}}`, "NOTICE", "24 h", `{"kind":"timer_on"}`, ``},
		{"timer off", `{"msgtype":"m.notice","body":"Turned off disappearing messages","com.beeper.action_message":{"type":"disappearing_timer","timer":0}}`, "NOTICE", "", `{"kind":"timer_off"}`, ``},
		{"video call", `{"msgtype":"m.notice","body":"Video call","com.beeper.action_message":{"type":"call","call_type":"video"}}`, "NOTICE", "", `{"kind":"video_call"}`, ``},
		{"could not be read", `{"msgtype":"m.notice","body":"Decrypting message failed","fi.mau.bridge.internal_error":"x"}`, "TEXT", "", `{"kind":"unreadable"}`, ``},
		{"old WhatsApp message without a name", `{"msgtype":"m.notice","body":"Unknown message type, please view it on the WhatsApp app"}`, "TEXT", "", `{"kind":"unknown"}`, ``},
		{"poll", `{"msgtype":"m.text","body":"long English","org.matrix.msc3381.poll.start":{"question":{"org.matrix.msc1767.text":"Lunch?"},"answers":[{"id":"1","org.matrix.msc1767.text":"Yes"},{"id":"2","org.matrix.msc1767.text":"No"}]}}`, "TEXT", "Lunch?\n- Yes\n- No", `{"kind":"poll"}`, ``},

		{"WhatsApp place", `{"msgtype":"m.location","geo_uri":"geo:49.28270,-123.12070","body":"Location: Cafe\n1 Main St\nhttps://maps.google.com/?q=49.28270,-123.12070","formatted_body":"Location: <a href=\"https://maps.google.com/?q=49.28270,-123.12070\">Cafe</a><br>1 Main St","info":{"thumbnail_url":"mxc://x/map","thumbnail_info":{"w":100,"h":50}}}`,
			"LOCATION", "", `{}`, `https://maps.google.com/?q=49.28270,-123.12070|Cafe|1 Main St|mxc://x/map|100`},
		{"WhatsApp moving place", `{"msgtype":"m.location","geo_uri":"geo:49.28270,-123.12070","body":"Live location: 49.2827° N 123.1207° W\nhttps://maps.google.com/?q=49.28270,-123.12070\n\nLive updates are only visible in the WhatsApp app."}`,
			"LOCATION", "", `{"kind":"live_location"}`, `https://maps.google.com/?q=49.28270,-123.12070||||0`},
		{"Telegram venue", `{"msgtype":"m.location","geo_uri":"geo:1.5,2.5","body":"Cafe: 1 Main St (1.5000° N, 2.5000° E)\nhttps://maps.google.com/?q=1.5,2.5","formatted_body":"Cafe: <a href=\"https://maps.google.com/?q=1.5,2.5\">1 Main St (1.5000° N, 2.5000° E)</a>","org.matrix.msc3488.location":{"description":"Cafe"}}`,
			"LOCATION", "", `{}`, `https://maps.google.com/?q=1.5,2.5|Cafe|1 Main St||0`},
		{"Telegram point", `{"msgtype":"m.location","geo_uri":"geo:1.5,2.5","body":"Location: 1.5000° N, 2.5000° E\nhttps://maps.google.com/?q=1.5,2.5","org.matrix.msc3488.location":{"description":"Location"}}`,
			"LOCATION", "", `{}`, `https://maps.google.com/?q=1.5,2.5||||0`},
		{"a place without a point keeps its words", `{"msgtype":"m.location","geo_uri":"geo:Main St","body":"Main St"}`, "LOCATION", "Main St", `{}`, ``},

		{"old Meta share", `{"msgtype":"m.image","filename":"p.jpg","url":"mxc://x/y","body":"A long ti…\nann\nhttps://www.instagram.com/p/A/?x=1","external_url":"https://www.instagram.com/p/A/?x=1","com.beeper.meta.full_post_title":"A long title"}`,
			"IMAGE", "https://www.instagram.com/p/A/?x=1", `{}`, `https://www.instagram.com/p/A/?x=1|A long title|A long ti…` + "\n" + `ann||0`},
		{"new Meta share", `{"msgtype":"m.text","body":"https://x.y/p","external_url":"https://x.y/p","com.beeper.meta.full_post_title":"T","com.beeper.linkpreviews":[{"matched_url":"https://x.y/p","og:title":"T"}]}`,
			"TEXT", "https://x.y/p", `{}`, `https://x.y/p|T|||0`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := Read(event.EventMessage, []byte(c.raw))
			var links []string
			for _, p := range s.Matrix.BeeperLinkPreviews {
				url := p.CanonicalURL
				if url == "" {
					url = p.MatchedURL
				}
				links = append(links, fmt.Sprintf("%s|%s|%s|%s|%d", url, p.Title, p.Description, p.ImageURL, p.ImageWidth))
			}
			var want, got any
			raw, _ := json.Marshal(s.Content)
			_ = json.Unmarshal(raw, &got)
			_ = json.Unmarshal([]byte(c.content), &want)
			if s.Type != c.typ || s.Text != c.text || fmt.Sprint(got) != fmt.Sprint(want) || strings.Join(links, " ") != c.links {
				t.Errorf("got %s %q %s %q", s.Type, s.Text, raw, links)
			}
		})
	}
}

// A long list is read once, not once for each item (16,000 took 3 s).
func TestReadLongList(t *testing.T) {
	raw, _ := json.Marshal(map[string]any{"msgtype": "m.text", "body": "x", "formatted_body": "<ol>" + strings.Repeat("<li>a</li>", 16_000) + "</ol>"})
	began := time.Now()
	if s := Read(event.EventMessage, raw); !strings.HasSuffix(s.Text, "\n16000. a") || time.Since(began) > time.Second {
		t.Errorf("%s, ends %q", time.Since(began), s.Text[len(s.Text)-20:])
	}
}

// What the owner typed on a network whose app reads the signs shows as it does there.
func TestReadTyped(t *testing.T) {
	s := Read(event.EventMessage, []byte(`{"msgtype":"m.text","body":"a *b* _c_\nd < e"}`))
	s.ReadTyped("local-whatsapp")
	raw, _ := json.Marshal(s.Content)
	if s.Text != "a b c\nd < e" || string(raw) != `{"marks":[{"at":2,"len":1,"kind":"bold"},{"at":4,"len":1,"kind":"italic"}]}` {
		t.Errorf("%q %s", s.Text, raw)
	}
	s = Read(event.EventMessage, []byte(`{"msgtype":"m.text","body":"2 * 3 * 4"}`))
	if s.ReadTyped("local-whatsapp"); s.Text != "2 * 3 * 4" || s.Content.Marks != nil {
		t.Errorf("%q %v", s.Text, s.Content.Marks)
	}
}

// A picture is fetched by itself, one that is as big as a film is not.
func TestPrefetch(t *testing.T) {
	m := newMatrix(t)
	var got []string
	m.Hooks.Prefetch = func(uri string) { got = append(got, uri) }
	for uri, size := range map[string]int{"mxc://hachi.local/d_small.AQ": 1 << 20, "mxc://hachi.local/d_big.AQ": 26 << 20} {
		c := &event.MessageEventContent{MsgType: event.MsgImage, Body: "a.jpg", URL: id.ContentURIString(uri), Info: &event.FileInfo{Size: size}}
		if _, err := m.BotIntent().SendMessage(context.Background(), "!r", event.EventMessage, &event.Content{Parsed: c}, nil); err != nil {
			t.Fatal(err)
		}
	}
	if len(got) != 1 || got[0] != "mxc://hachi.local/d_small.AQ" {
		t.Errorf("fetched %q", got)
	}
}

// An edit keeps the extras of its new content, as a message does.
func TestEditKeepsContent(t *testing.T) {
	m := newMatrix(t)
	ctx, in := context.Background(), m.BotIntent()
	sent, err := in.SendMessage(ctx, "!r", event.EventMessage, &event.Content{Parsed: &event.MessageEventContent{MsgType: event.MsgText, Body: "one"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	edit := &event.MessageEventContent{MsgType: event.MsgText, Body: "two"}
	edit.SetEdit(sent.EventID)
	extra := map[string]any{"m.new_content": map[string]any{"im.hachi.content": map[string]any{"kind": "poll"}}}
	if _, err = in.SendMessage(ctx, "!r", event.EventMessage, &event.Content{Parsed: edit, Raw: extra}, nil); err != nil {
		t.Fatal(err)
	}
	e, err := m.Store.GetEvent(ctx, string(sent.EventID))
	if err != nil {
		t.Fatal(err)
	}
	if s := Read(event.EventMessage, []byte(e.Content)); e.Text != "two" || s.Text != "two" || s.Content.Kind != "poll" {
		t.Errorf("%q, %q %+v", e.Text, s.Text, s.Content)
	}
}

// What disappeared after its time is gone, as in its own app; what somebody took back, or opened once, stays as deleted.
func TestRanOut(t *testing.T) {
	m := newMatrix(t)
	ctx, in := context.Background(), m.BotIntent()
	// The library's own sentence: when an update changes it, a message that ran out would read "deleted" again.
	lib, err := exec.Command("go", "list", "-m", "-f", "{{.Dir}}", "maunium.net/go/mautrix").Output()
	if err != nil {
		t.Fatal(err)
	}
	if src, _ := os.ReadFile(filepath.Join(strings.TrimSpace(string(lib)), "bridgev2/viewlimited.go")); !strings.Contains(string(src), `Reason: "Message disappeared"`) || !strings.Contains(string(src), `"com.beeper.view_limited": true`) {
		t.Fatal("bridgev2 says it in other words now")
	}
	for _, c := range []struct {
		reason string
		raw    map[string]any
		hidden bool
	}{
		{"Message disappeared", nil, true},
		{"Message disappeared", map[string]any{"com.beeper.view_limited": true}, false},
		{"", nil, false},
	} {
		sent, err := in.SendMessage(ctx, "!r", event.EventMessage, &event.Content{Parsed: &event.MessageEventContent{MsgType: event.MsgText, Body: "secret"}}, nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = in.SendMessage(ctx, "!r", event.EventRedaction, &event.Content{Parsed: &event.RedactionEventContent{Redacts: sent.EventID, Reason: c.reason}, Raw: c.raw}, nil); err != nil {
			t.Fatal(err)
		}
		e, err := m.Store.GetEvent(ctx, string(sent.EventID))
		if err != nil || !e.Deleted || e.Hidden != c.hidden || e.Text != "" || strings.Contains(e.Content, "secret") {
			t.Errorf("%q %v: %+v %v", c.reason, c.raw, e, err)
		}
	}
}

func newMatrix(t *testing.T) *Matrix {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if _, err = st.CreateRoom(context.Background(), store.Room{ID: "!r", BridgeID: "local-fakenet"}); err != nil {
		t.Fatal(err)
	}
	return New("local-fakenet", "fakenet", st, t.TempDir(), Hooks{})
}

func TestNoEventSizeLimit(t *testing.T) {
	if n := newMatrix(t).GetEventSizeLimit(context.Background(), "!r"); n != math.MaxInt {
		t.Errorf("limit %d", n)
	}
}

// A page of long formatted messages: 100 of 20,000 characters each, with a mark every 40.
func BenchmarkReadPage(b *testing.B) {
	part := `<strong>Lorem ipsum</strong> dolor sit <a href="https://example.com/a">amet</a>, conse 😀<br>`
	raw, _ := json.Marshal(map[string]any{"msgtype": "m.text", "body": strings.Repeat("Lorem ipsum dolor sit amet, conse 😀\n", 560), "format": "org.matrix.custom.html", "formatted_body": strings.Repeat(part, 560)})
	b.ResetTimer()
	for range b.N {
		for range 100 {
			Read(event.EventMessage, raw)
		}
	}
}

// The network's word on pin, archive and mute counts when it changes; one tag takes the other away.
func TestTagsAndMuteFromTheNetwork(t *testing.T) {
	m, ctx := newMatrix(t), context.Background()
	me := &Intent{m: m, user: Me, double: true}
	is := func(step string, pinned, archived, muted bool) {
		t.Helper()
		r, err := m.Store.GetRoom(ctx, "!r")
		if err != nil || r.Pinned != pinned || r.Archived != archived || r.IsMuted(time.Now().UnixMilli()) != muted {
			t.Fatalf("%s: pinned %v archived %v muted until %d, %v", step, r.Pinned, r.Archived, r.MutedUntilMS, err)
		}
	}
	tag := func(tag event.RoomTag) {
		if err := me.TagRoom(ctx, "!r", tag, tag != ""); err != nil {
			t.Fatal(err)
		}
	}
	tag(event.RoomTagFavourite)
	is("pinned there", true, false, false)
	tag(event.RoomTagLowPriority)
	is("archived there", false, true, false)
	if err := m.Store.SetInbox(ctx, "!r", "archived", false, true); err != nil {
		t.Fatal(err)
	}
	tag(event.RoomTagLowPriority)
	is("the same word again leaves the owner's choice", false, false, false)
	tag("")
	is("untagged", false, false, false)
	for _, c := range []struct {
		until time.Time
		muted bool
	}{{event.MutedForever, true}, {time.Time{}, false}} {
		if err := me.MuteRoom(ctx, "!r", c.until); err != nil {
			t.Fatal(err)
		}
		is("mute", false, false, c.muted)
	}
}

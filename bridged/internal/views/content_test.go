package views

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"maunium.net/go/mautrix/event"

	"github.com/hachi-hq/hachi-inbox/bridged/internal/localmatrix"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/store"
)

func TestMessageContent(t *testing.T) {
	v, st, r := setup(t, true)
	ctx := context.Background()
	put := func(bridge, typ, raw, status string) string {
		t.Helper()
		e := &store.Event{ID: "$" + raw + bridge, RoomID: "!r", Sender: "@fakenet_a:hachi.local", TSMS: 1000, Type: typ, Text: "stored", Content: raw, SendStatus: status}
		if _, err := st.InsertEvent(ctx, e); err != nil {
			t.Fatal(err)
		}
		room := *r
		room.BridgeID = bridge
		msgs, err := v.Messages(ctx, &room, []*store.Event{e})
		if err != nil {
			t.Fatal(err)
		}
		m := msgs[0]
		out, _ := json.Marshal([]any{m.Type, m.Text, m.Content, m.Links, len(m.Attachments), m.IsUnread})
		return string(out)
	}
	for _, c := range []struct{ name, bridge, typ, raw, status, want string }{
		{"marks", "local-x", "TEXT", `{"msgtype":"m.text","body":"*a*","formatted_body":"<b>a</b>"}`, "", `["TEXT","a",{"marks":[{"at":0,"len":1,"kind":"bold"}]},null,0,true]`},
		{"nothing to say", "local-x", "TEXT", `{"msgtype":"m.text","body":"a"}`, "", `["TEXT","a",null,null,0,true]`},
		{"stored without content", "local-x", "TEXT", `{}`, "", `["TEXT","stored",null,null,0,true]`},
		{"a line of the chat", "local-x", "NOTICE", `{"msgtype":"m.notice","body":"","im.hachi.content":{"kind":"call"}}`, "", `["NOTICE","",{"kind":"call"},null,0,false]`},
		{"covered picture", "local-x", "IMAGE", `{"msgtype":"m.image","body":"a.jpg","url":"mxc://x/y","page.codeberg.everypizza.msc4193.spoiler":true}`, "", `["IMAGE","",{"hidden":true},null,1,true]`},
		{"place", "local-x", "LOCATION", `{"msgtype":"m.location","body":"Location: Cafe","geo_uri":"geo:1.5,2.5"}`, "", `["LOCATION","",null,[{"url":"https://maps.google.com/?q=1.5,2.5","title":"Cafe"}],0,true]`},
		{"typed on WhatsApp", "local-whatsapp", "TEXT", `{"msgtype":"m.text","body":"*a* b"}`, "SUCCESS", `["TEXT","a b",{"marks":[{"at":0,"len":1,"kind":"bold"}]},null,0,true]`},
		{"typed on Instagram", "local-instagram", "TEXT", `{"msgtype":"m.text","body":"*a* **b**"}`, "SUCCESS", `["TEXT","*a* b",{"marks":[{"at":4,"len":1,"kind":"bold"}]},null,0,true]`},
		{"a post's counts alone", "local-x", "TEXT", `{"msgtype":"m.text","body":"a","im.hachi.content":{"post":{"views":0}}}`, "", `["TEXT","a",{"post":{"views":0}},null,0,true]`},
		{"typed on X", "local-twitter", "TEXT", `{"msgtype":"m.text","body":"*a* b"}`, "SUCCESS", `["TEXT","*a* b",null,null,0,true]`},
	} {
		if got := put(c.bridge, c.typ, c.raw, c.status); got != c.want {
			t.Errorf("%s:\ngot  %s\nwant %s", c.name, got, c.want)
		}
	}
}

// What a chat is, how many people it has and its title.
func TestChatKind(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct {
		name     string
		dm       bool
		people   int // beside the owner
		kind     string
		count    int
		title    string
		wantKind string
		total    int
	}{
		{"a group known in part", false, 2, "", 500, "G", "", 500},
		{"a group whose count is older than its members", false, 2, "", 2, "G", "", 3},
		{"a channel", false, 1, "channel", 9000, "C", "channel", 9000},
		{"a channel without a count", false, 1, "channel", 0, "C", "channel", 0},
		{"the owner's notes", true, 0, "", 0, "Me", "self", 1},
		{"one person", true, 1, "", 0, "Ann", "", 2},
		{"a blank name", false, 0, "", 0, "  ", "", 1},
	} {
		v, st, r := setup(t, c.dm)
		for _, user := range append([]string{string(localmatrix.Me)}, []string{"@fakenet_a:hachi.local", "@fakenet_b:hachi.local"}[:c.people]...) {
			if err := st.SetMember(ctx, r.ID, user, "join", "", ""); err != nil {
				t.Fatal(err)
			}
		}
		r.Kind, r.MemberCount, r.Name = c.kind, c.count, c.title
		got, err := v.Chat(ctx, r, 20, false)
		if err != nil {
			t.Fatal(err)
		}
		if c.title == "  " {
			c.title = ""
		}
		if have, want := fmt.Sprint(got.Kind, got.Participants.Total, got.Title), fmt.Sprint(c.wantKind, c.total, c.title); have != want {
			t.Errorf("%s: %s, want %s", c.name, have, want)
		}
	}
}

// WhatsApp's chat with oneself holds the owner under a second ID, with the same number.
func TestSelfByNumber(t *testing.T) {
	v, st, r := setup(t, true)
	ctx := context.Background()
	phone := "+15550100"
	if err := st.UpdatePerson(ctx, "@fakenet_lid:hachi.local", store.PersonUpdate{Phone: &phone}); err != nil {
		t.Fatal(err)
	}
	for _, user := range []string{string(localmatrix.Me), "@fakenet_lid:hachi.local"} {
		if err := st.SetMember(ctx, r.ID, user, "join", "", ""); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := v.Chat(ctx, r, 20, false); err != nil || got.Kind != "self" || got.Participants.Total != 1 {
		t.Fatalf("%+v %v", got, err)
	}
}

// Telegram's moving sticker is a video, and still a sticker.
func TestMovingSticker(t *testing.T) {
	var c event.MessageEventContent
	raw := `{"msgtype":"m.video","body":"😀.webm","url":"mxc://x/y","info":{"mimetype":"video/webm","fi.mau.gif":true,"fi.mau.telegram.animated_sticker":true}}`
	if err := json.Unmarshal([]byte(raw), &c); err != nil {
		t.Fatal(err)
	}
	if a := attachment("VIDEO", &c); !a.IsSticker || a.IsGif || a.Type != "img" {
		t.Fatalf("%+v", a)
	}
}

// A HEIC picture is shown as a JPEG, and the file as it was sent is beside it; without a tool it stays a file.
func TestHEIC(t *testing.T) {
	v, _, r := setup(t, true)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "heif-convert"), nil, 0o700); err != nil {
		t.Fatal(err)
	}
	raw := `{"msgtype":"m.file","body":"IMG_1.HEIC","filename":"IMG_1.HEIC","url":"mxc://x/y","info":{"mimetype":"application/octet-stream","size":9}}`
	e := &store.Event{ID: "$1", RoomID: "!r", Sender: "@fakenet_a:hachi.local", TSMS: 1000, Type: "FILE", Content: raw}
	for path, want := range map[string]string{
		dir:         `[{"original":{"url":"mxc://x/y","name":"IMG_1.HEIC","mimeType":"application/octet-stream","size":9}},[{"id":"mxc://x/y","type":"img","srcURL":"mxc://x/y?jpeg","mimeType":"image/jpeg","fileName":"IMG_1.jpg"}]]`,
		t.TempDir(): `[null,[{"id":"mxc://x/y","type":"unknown","srcURL":"mxc://x/y","mimeType":"application/octet-stream","fileName":"IMG_1.HEIC","fileSize":9}]]`,
	} {
		t.Setenv("PATH", path)
		msgs, err := v.Messages(context.Background(), r, []*store.Event{e})
		if err != nil {
			t.Fatal(err)
		}
		if got, _ := json.Marshal([]any{msgs[0].Content, msgs[0].Attachments}); string(got) != want {
			t.Errorf("got  %s\nwant %s", got, want)
		}
	}
}

// The parts of one network message share a mark that is not its ID; a message that waits for its app says so.
func TestGroupAndWaiting(t *testing.T) {
	v, st, r := setup(t, true)
	ctx := context.Background()
	var evts []*store.Event
	for _, id := range []string{"$a", "$b", "$c"} {
		e := &store.Event{ID: id, RoomID: "!r", Sender: "@fakenet_a:hachi.local", TSMS: 1000, Type: "TEXT", Text: id, NetMsgID: map[string]string{"$c": "other"}[id]}
		if e.NetMsgID == "" {
			e.NetMsgID = "secret"
		}
		if _, err := st.InsertEvent(ctx, e); err != nil {
			t.Fatal(err)
		}
		evts = append(evts, e)
	}
	own := &store.Event{ID: "$own", RoomID: "!r", Sender: string(localmatrix.Me), TSMS: 2000, Type: "TEXT", Text: "x", IsSender: true}
	if err := st.AddOutbox(ctx, store.OutboxEntry{EventID: "$own", RoomID: "!r", Event: own}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.MoveOutbox(ctx, store.OutboxEntry{EventID: "$own", State: store.OutboxWaiting, Reason: "NOT_CONNECTED"}, store.OutboxWaiting); err != nil {
		t.Fatal(err)
	}
	msgs, err := v.Messages(ctx, r, append(evts, own))
	if err != nil {
		t.Fatal(err)
	}
	a, b := msgs[0].Content, msgs[1].Content
	if a == nil || b == nil || len(a.Group) != 16 || a.Group != b.Group || msgs[2].Content != nil || msgs[3].Content == nil || !msgs[3].Content.Waiting {
		t.Fatalf("%+v %+v %+v %+v", a, b, msgs[2].Content, msgs[3].Content)
	}
}

func TestChatFacts(t *testing.T) {
	ctx := context.Background()
	level := func(n int) string { return fmt.Sprintf(`{"events_default":%d}`, n) }
	for _, c := range []struct {
		name, bridge, portal, parent string
		dm, readOnly                 bool
		levels, want                 string
	}{
		{"X, two people", "local-twitter", "12-34", "", true, false, "", `{"appURL":"https://x.com/i/chat/12-34"}`},
		{"X, a group", "local-twitter", "g123", "", false, false, "", `{"appURL":"https://x.com/i/chat/g123"}`},
		{"X, another ID", "local-twitter", "12-34/../x", "", true, false, "", `null`},
		{"another app", "local-whatsapp", "12-34", "", true, false, "", `null`},
		{"only admins write", "local-whatsapp", "g", "space", false, true, level(50), `{"readOnlyWhy":"admins","community":{"id":"!space","name":"Village"}}`},
		{"nobody writes", "local-telegram", "t", "space", false, true, level(99), `null`},
		{"the person's account is gone", "local-telegram", "u", "", true, true, level(75), `{"readOnlyWhy":"deleted"}`},
		{"a community that is not here", "local-whatsapp", "g", "gone", false, false, "", `null`},
	} {
		v, st, r := setup(t, c.dm)
		if _, err := st.CreateRoom(ctx, store.Room{ID: "!space", BridgeID: "local-whatsapp", Receiver: "u", PortalID: "space", Name: "Village"}); err != nil {
			t.Fatal(err)
		}
		if err := st.SetRoomField(ctx, "!space", "is_space", true); err != nil {
			t.Fatal(err)
		}
		r.BridgeID, r.PortalID, r.ParentID, r.ReadOnly, r.PowerLevels = c.bridge, c.portal, c.parent, c.readOnly, c.levels
		got, err := v.Chat(ctx, r, 20, false)
		if err != nil {
			t.Fatal(err)
		}
		if raw, _ := json.Marshal(got.Facts); string(raw) != c.want {
			t.Errorf("%s: %s, want %s", c.name, raw, c.want)
		}
	}
}

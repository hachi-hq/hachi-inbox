package localmatrix

import (
	"context"
	"testing"

	"maunium.net/go/mautrix"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/event"

	"github.com/hachi-hq/hachi-inbox/bridged/internal/store"
)

// An Instagram reel in history comes as its preview picture with the link as body, and mautrix-meta's
// resolve media later replaces it with the video, the link still in body but no filename: the text
// stays the link (the connector makes the share card of it), and the replacement is no edit to show.
func TestShareFetchedWhole(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	m := New("local-fakenet", "fakenet", st, t.TempDir(), Hooks{})
	roomID := m.GenerateDeterministicRoomID(networkid.PortalKey{ID: "dm", Receiver: "l1"})
	bot := m.BotIntent()
	if _, err = bot.CreateRoom(ctx, &mautrix.ReqCreateRoom{BeeperLocalRoomID: roomID, Name: "D"}); err != nil {
		t.Fatal(err)
	}
	const link = "https://www.instagram.com/reel/DAbCdEfGhIj/"
	preview := &event.MessageEventContent{MsgType: event.MsgImage, Body: link, FileName: "preview.jpg", URL: "mxc://hachi.local/preview"}
	sent, err := bot.SendMessage(ctx, roomID, event.EventMessage, &event.Content{Parsed: preview, Raw: map[string]any{"external_url": link}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	video := &event.MessageEventContent{MsgType: event.MsgVideo, Body: link, URL: "mxc://hachi.local/video",
		Info: &event.FileInfo{MimeType: "video/mp4", ThumbnailURL: "mxc://hachi.local/preview"}}
	video.SetEdit(sent.EventID)
	edit := &event.Content{Parsed: video, Raw: map[string]any{"com.beeper.dont_render_edited": true, "m.new_content": map[string]any{"external_url": link}}}
	if _, err = bot.SendMessage(ctx, roomID, event.EventMessage, edit, nil); err != nil {
		t.Fatal(err)
	}
	e, err := st.GetEvent(ctx, string(sent.EventID))
	if err != nil {
		t.Fatal(err)
	}
	if e.Type != "VIDEO" || e.Text != link || e.EditedMS != 0 {
		t.Fatalf("got %s %q edited %d, want VIDEO, the link, not edited", e.Type, e.Text, e.EditedMS)
	}

	// A live reel the bridge fetched at once: the video with external_url beside it.
	live := &event.MessageEventContent{MsgType: event.MsgVideo, Body: link, URL: "mxc://hachi.local/video2"}
	sent, err = bot.SendMessage(ctx, roomID, event.EventMessage, &event.Content{Parsed: live, Raw: map[string]any{"external_url": link}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if e, err = st.GetEvent(ctx, string(sent.EventID)); err != nil || e.Text != link {
		t.Fatalf("live share: %q %v, want the link", e.Text, err)
	}

	// An ordinary edit still shows as one.
	text := &event.MessageEventContent{MsgType: event.MsgText, Body: "hi"}
	sent, err = bot.SendMessage(ctx, roomID, event.EventMessage, &event.Content{Parsed: text}, nil)
	if err != nil {
		t.Fatal(err)
	}
	fix := &event.MessageEventContent{MsgType: event.MsgText, Body: "hello"}
	fix.SetEdit(sent.EventID)
	if _, err = bot.SendMessage(ctx, roomID, event.EventMessage, &event.Content{Parsed: fix}, nil); err != nil {
		t.Fatal(err)
	}
	if e, err = st.GetEvent(ctx, string(sent.EventID)); err != nil || e.Text != "hello" || e.EditedMS == 0 {
		t.Fatalf("plain edit: %q edited %d %v", e.Text, e.EditedMS, err)
	}
}

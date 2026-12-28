package connector

// Hachi tests (bridged/third_party/README.md): what is asked of Telegram for a message, with Telegram and Matrix faked, on
// bridgev2's own tables.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"go.mau.fi/util/dbutil"
	_ "go.mau.fi/util/dbutil/litestream"
	"go.mau.fi/util/exsync"
	"maunium.net/go/mautrix"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/commands"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/bridgev2/simplevent"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"

	"go.mau.fi/mautrix-telegram/pkg/gotd/bin"
	"go.mau.fi/mautrix-telegram/pkg/gotd/telegram"
	"go.mau.fi/mautrix-telegram/pkg/gotd/tg"
	"go.mau.fi/mautrix-telegram/pkg/gotd/tgerr"

	"github.com/hachi-hq/hachi-inbox/bridged/msgpart"
	"github.com/hachi-hq/hachi-inbox/bridged/third_party/mautrix-telegram/pkg/connector/ids"
	"github.com/hachi-hq/hachi-inbox/bridged/third_party/mautrix-telegram/pkg/connector/telegramfmt"
)

type fakeMatrix struct {
	bridgev2.MatrixConnector // only the methods below are called
	intent                   *fakeIntent
}

func (m *fakeMatrix) Init(*bridgev2.Bridge)                           {}
func (m *fakeMatrix) BotIntent() bridgev2.MatrixAPI                   { return m.intent }
func (m *fakeMatrix) GhostIntent(networkid.UserID) bridgev2.MatrixAPI { return m.intent }
func (m *fakeMatrix) GetCapabilities() *bridgev2.MatrixCapabilities {
	return &bridgev2.MatrixCapabilities{}
}
func (m *fakeMatrix) NewUserIntent(context.Context, id.UserID, string) (bridgev2.MatrixAPI, string, error) {
	return m.intent, "", nil
}
func (m *fakeMatrix) GetPowerLevels(context.Context, id.RoomID) (*event.PowerLevelsEventContent, error) {
	return &event.PowerLevelsEventContent{Users: map[id.UserID]int{"@bot:x": 9001}}, nil
}
func (m *fakeMatrix) GetMembers(context.Context, id.RoomID) (map[id.UserID]*event.MemberEventContent, error) {
	return nil, nil
}
func (m *fakeMatrix) GenerateContentURI(_ context.Context, mediaID networkid.MediaID) (id.ContentURIString, error) {
	return id.ContentURIString(fmt.Sprintf("mxc://direct/%x", mediaID)), nil
}

type fakeIntent struct {
	bridgev2.MatrixAPI
	kept [][]byte
	evt  string // the content of every event
	sent []*event.MessageEventContent
	loud int // edits that will say "edited"

	rules chan int // what the power levels of a chat ask for a message
}

func (in *fakeIntent) GetMXID() id.UserID                           { return "@bot:x" }
func (in *fakeIntent) IsDoublePuppet() bool                         { return false }
func (in *fakeIntent) SetDisplayName(context.Context, string) error { return nil }
func (in *fakeIntent) EnsureJoined(context.Context, id.RoomID, ...bridgev2.EnsureJoinedParams) error {
	return nil
}
func (in *fakeIntent) SendMessage(_ context.Context, _ id.RoomID, _ event.Type, content *event.Content, _ *bridgev2.MatrixSendExtra) (*mautrix.RespSendEvent, error) {
	if said, ok := content.Parsed.(*event.MessageEventContent); ok {
		in.sent = append(in.sent, said)
		if quiet, _ := content.Raw["com.beeper.dont_render_edited"].(bool); said.NewContent != nil && !quiet {
			in.loud++
		}
	}
	return &mautrix.RespSendEvent{EventID: id.EventID(fmt.Sprint("$", len(in.sent)))}, nil
}
func (in *fakeIntent) SendState(_ context.Context, _ id.RoomID, _ event.Type, _ string, content *event.Content, _ time.Time) (*mautrix.RespSendEvent, error) {
	if levels, ok := content.Parsed.(*event.PowerLevelsEventContent); ok {
		in.rules <- levels.EventsDefault
	}
	return &mautrix.RespSendEvent{}, nil
}

func (in *fakeIntent) UploadMedia(_ context.Context, _ id.RoomID, data []byte, _, _ string) (id.ContentURIString, *event.EncryptedFileInfo, error) {
	in.kept = append(in.kept, data)
	return "mxc://kept/" + id.ContentURIString(fmt.Sprint(len(in.kept))), nil, nil
}
func (in *fakeIntent) GetEvent(context.Context, id.RoomID, id.EventID) (*event.Event, error) {
	evt := &event.Event{Type: event.EventMessage, Content: event.Content{VeryRaw: json.RawMessage(in.evt)}}
	return evt, evt.Content.ParseRaw(evt.Type)
}

// phone is an account (user 1) whose questions answer gets.
func phone(t *testing.T, answer func(question bin.Encoder) (bin.Encoder, error)) (*TelegramClient, *bridgev2.Portal, *fakeIntent) {
	t.Helper()
	ctx := context.Background()
	db, err := dbutil.NewWithDialect("file:"+filepath.Join(t.TempDir(), "telegram.db")+"?_txlock=immediate", "sqlite3-fk-wal")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	intent := &fakeIntent{rules: make(chan int, 9)}
	main := &TelegramConnector{useDirectMedia: true}
	br := bridgev2.NewBridge("telegram", db, zerolog.Nop(), nil, &fakeMatrix{intent: intent}, main, commands.NewProcessor)
	br.BackgroundCtx = ctx
	main.Config.DisplaynameTemplate = "{{.FullName}}"
	if err = main.Config.PostProcess(); err != nil {
		t.Fatal(err)
	}
	if err = br.DB.Upgrade(ctx); err == nil {
		err = main.Store.Upgrade(ctx)
	}
	if err != nil {
		t.Fatal(err)
	}
	client := telegram.NewClient(1, "x", telegram.Options{Middlewares: []telegram.Middleware{telegram.MiddlewareFunc(func(tg.Invoker) telegram.InvokeFunc {
		return func(_ context.Context, in bin.Encoder, out bin.Decoder) error {
			got, err := answer(in)
			if err != nil {
				return err
			}
			var b bin.Buffer
			if err = got.Encode(&b); err != nil {
				return err
			}
			return out.Decode(&b)
		}
	})}})
	tc := &TelegramClient{main: main, client: client, metadata: &UserLoginMetadata{}, telegramUserID: 1, userID: "1", loginID: "1",
		clientInitialized: exsync.NewEvent(), ScopedStore: main.Store.GetScopedStore(1), telegramFmtParams: &telegramfmt.FormatParams{},
		userLogin: &bridgev2.UserLogin{UserLogin: &database.UserLogin{ID: "1"}, Bridge: br, Log: br.Log,
			User: &bridgev2.User{User: &database.User{MXID: "@me:x"}, Bridge: br, Log: br.Log}}}
	if err = tc.ScopedStore.SetAccessHash(ctx, ids.PeerTypeUser, 5, 55); err != nil {
		t.Fatal(err)
	}
	tc.userLogin.Client = tc
	for ghost, name := range map[networkid.UserID]string{"1": "Me", "5": "Ada"} {
		if err = br.DB.Ghost.Insert(ctx, &database.Ghost{ID: ghost, Name: name, Metadata: &GhostMetadata{}}); err != nil {
			t.Fatal(err)
		}
	}
	return tc, &bridgev2.Portal{Bridge: br, Portal: &database.Portal{PortalKey: networkid.PortalKey{ID: "user:5", Receiver: "1"}, MXID: "!chat", Metadata: &PortalMetadata{}}}, intent
}

func drawn(t *testing.T, w, h int) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewGray(image.Rect(0, 0, w, h))); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// What a message points at is shown with it; without an answer its words are still there, and it is the same message.
func TestFetched(t *testing.T) {
	photo := &tg.MessageMediaPhoto{Photo: &tg.Photo{ID: 9, Sizes: []tg.PhotoSizeClass{
		&tg.PhotoStrippedSize{Type: "i", Bytes: []byte{1, 2, 3}}, &tg.PhotoSize{Type: "m", W: 240, H: 320, Size: 5}, &tg.PhotoSize{Type: "y", W: 960, H: 1280, Size: 50}}}}
	ada := &tg.PeerUser{UserID: 5}
	place := &tg.GeoPoint{Lat: 1, Long: 2, AccessHash: 3}
	thumb := []byte{1, 8, 8}
	{
		var b bytes.Buffer
		_ = jpeg.Encode(&b, image.NewRGBA(image.Rect(0, 0, 8, 8)), &jpeg.Options{Quality: 20})
		whole := b.Bytes()
		thumb = append(thumb, whole[bytes.LastIndex(whole, []byte("\x3f\x00"))+2:len(whole)-2]...)
	}
	for _, row := range []struct {
		name  string
		msg   tg.Message
		asked string
		check func(c *event.MessageEventContent, said msgpart.Content, kept int) bool
		words string // of the body when Telegram does not answer
	}{
		{"shared story", tg.Message{Media: &tg.MessageMediaStory{Peer: ada, ID: 7}}, "StoriesGetStoriesByIDRequest",
			func(c *event.MessageEventContent, said msgpart.Content, _ int) bool {
				return c.MsgType == event.MsgImage && strings.HasPrefix(string(c.URL), "mxc://direct/") && c.GetCaption() == "Ada\nsunset" && said.Kind == msgpart.Story && said.About == nil
			}, "Ada"},
		{"story mention", tg.Message{Media: &tg.MessageMediaStory{Peer: ada, ID: 7, ViaMention: true}}, "StoriesGetStoriesByIDRequest",
			func(c *event.MessageEventContent, said msgpart.Content, _ int) bool {
				return c.MsgType == event.MsgImage && c.GetCaption() == "sunset" && said.Kind == msgpart.StoryMention
			}, ""},
		{"reply to one's own story", tg.Message{Message: "wow", ReplyTo: &tg.MessageReplyStoryHeader{Peer: &tg.PeerUser{UserID: 1}, StoryID: 7}}, "StoriesGetStoriesByIDRequest UploadGetFileRequest",
			func(c *event.MessageEventContent, said msgpart.Content, kept int) bool {
				a := said.About
				return c.Body == "wow" && c.MsgType == event.MsgText && a.Of == msgpart.OfStory && a.How == msgpart.HowMine && a.Text == "sunset" && kept == 1 && *a.Picture == msgpart.Picture{URL: "mxc://kept/1", Width: 240, Height: 320}
			}, "wow"},
		{"reply to another's story", tg.Message{Message: "wow", ReplyTo: &tg.MessageReplyStoryHeader{Peer: ada, StoryID: 7}}, "StoriesGetStoriesByIDRequest UploadGetFileRequest",
			func(_ *event.MessageEventContent, said msgpart.Content, _ int) bool {
				return said.About.Of == msgpart.OfStory && said.About.How == ""
			}, "wow"},
		{"bill", tg.Message{Media: &tg.MessageMediaInvoice{Title: "Shoes", Description: "Size 42", Photo: &tg.WebDocument{URL: "https://shop.example/a.png", MimeType: "image/png"}}}, "UploadGetWebFileRequest",
			func(c *event.MessageEventContent, said msgpart.Content, _ int) bool {
				return c.URL == "mxc://kept/1" && c.GetFileName() == "image.png" && c.GetCaption() == "Shoes\nSize 42" && c.Info.Width == 240 && said.Kind == msgpart.Invoice
			}, "Shoes\nSize 42"},
		{"paid media", tg.Message{Media: &tg.MessageMediaPaidMedia{StarsAmount: 5, ExtendedMedia: []tg.MessageExtendedMediaClass{&tg.MessageExtendedMediaPreview{Thumb: &tg.PhotoStrippedSize{Type: "i", Bytes: thumb}}}}}, "",
			func(c *event.MessageEventContent, said msgpart.Content, _ int) bool {
				return c.URL == "mxc://kept/1" && c.Info.MimeType == "image/jpeg" && c.Info.Width == 8 && c.GetCaption() == "⭐ 5" && said.Kind == msgpart.PaidMedia
			}, "⭐ 5"},
		{"place", tg.Message{Media: &tg.MessageMediaGeo{Geo: place}}, "UploadGetWebFileRequest",
			func(c *event.MessageEventContent, _ msgpart.Content, _ int) bool {
				return c.MsgType == event.MsgLocation && c.Info.ThumbnailURL == "mxc://kept/1" && c.Info.ThumbnailInfo.Width == 240
			}, "Location: "},
		{"venue", tg.Message{Media: &tg.MessageMediaVenue{Geo: place, Title: "Cafe"}}, "UploadGetWebFileRequest",
			func(c *event.MessageEventContent, _ msgpart.Content, _ int) bool {
				return c.Info.ThumbnailURL == "mxc://kept/1"
			}, "Cafe: "},
		{"live place", tg.Message{Media: &tg.MessageMediaGeoLive{Geo: place}}, "UploadGetWebFileRequest",
			func(c *event.MessageEventContent, said msgpart.Content, _ int) bool {
				return c.Info.ThumbnailURL == "mxc://kept/1" && said.Kind == msgpart.LiveLocation
			}, "Live Location"},
		{"live place that moved", tg.Message{EditDate: 9, Media: &tg.MessageMediaGeoLive{Geo: place}}, "",
			func(c *event.MessageEventContent, _ msgpart.Content, _ int) bool { return c.Info == nil }, "Live Location"},
		{"winners", tg.Message{Media: &tg.MessageMediaGiveawayResults{WinnersCount: 2, Stars: 500, Winners: []int64{5, 6}}}, "",
			func(c *event.MessageEventContent, said msgpart.Content, _ int) bool {
				return c.Body == "⭐ 500\n🏆 2\nAda" && said.Kind == msgpart.GiveawayResult
			}, "⭐ 500\n🏆 2\nAda"},
		{"post", tg.Message{Message: "news", Post: true, FromID: ada, Reactions: tg.MessageReactions{Results: []tg.ReactionCount{{Reaction: &tg.ReactionPaid{}, Count: 3}}}}, "",
			func(_ *event.MessageEventContent, said msgpart.Content, _ int) bool {
				p := said.Post
				return p != nil && p.By == "Ada" && p.Views == nil && len(p.Reactions) == 1 && p.Reactions[0] == msgpart.Count{Key: "⭐", Count: 3}
			}, "news"},
		{"signed post", tg.Message{Message: "news", Post: true, PostAuthor: "Bo", FromID: ada}, "",
			func(_ *event.MessageEventContent, said msgpart.Content, _ int) bool { return said.Post.By == "Bo" }, "news"},
	} {
		t.Run(row.name, func(t *testing.T) {
			var asked []string
			answers := true
			tc, portal, intent := phone(t, func(q bin.Encoder) (bin.Encoder, error) {
				asked = append(asked, strings.TrimPrefix(fmt.Sprintf("%T", q), "*tg."))
				if !answers {
					return nil, tgerr.New(420, "FLOOD_WAIT_30")
				}
				switch q := q.(type) {
				case *tg.StoriesGetStoriesByIDRequest:
					return &tg.StoriesStories{Stories: []tg.StoryItemClass{&tg.StoryItem{ID: q.ID[0], Caption: "sunset", Media: photo}}}, nil
				case *tg.UploadGetWebFileRequest:
					data := drawn(t, 240, 320)
					return &tg.UploadWebFile{Size: len(data), Bytes: data, FileType: &tg.StorageFilePng{}}, nil
				case *tg.UploadGetFileRequest:
					if at := q.Location.(*tg.InputPhotoFileLocation); at.ThumbSize != "m" {
						t.Errorf("asked for size %q", at.ThumbSize)
					}
					return &tg.UploadFile{Bytes: drawn(t, 240, 320), Type: &tg.StorageFilePng{}}, nil
				}
				return nil, fmt.Errorf("%T", q)
			})
			convert := func() (*event.MessageEventContent, msgpart.Content, string) {
				msg := row.msg
				if msg.Media != nil {
					msg.SetMedia(msg.Media)
				}
				cm, err := tc.convertToMatrix(context.Background(), portal, intent, &msg)
				if err != nil || len(cm.Parts) != 1 {
					t.Fatal(cm, err)
				}
				part := cm.Parts[0]
				return part.Content, msgpart.From(part.Extra), string(part.DBMetadata.(*MessageMetadata).ContentHash)
			}
			c, said, hash := convert()
			if got := strings.Join(asked, " "); got != row.asked || !row.check(c, said, len(intent.kept)) {
				t.Fatalf("asked %q: %+v %+v", got, c, said)
			}
			answers, asked = false, nil
			c, _, second := convert()
			if !strings.HasPrefix(c.Body+c.FileName, row.words) || second != hash {
				t.Fatalf("without an answer: %q, the same: %v", c.Body, second == hash)
			}
			if convert(); len(asked) > 1 {
				t.Fatalf("asked again at once: %v", asked)
			}
		})
	}
}

// Counts that change are written at once for a minute, on the message as we have it; no count is lost or made up.
func TestPostCounts(t *testing.T) {
	tc, portal, intent := phone(t, nil)
	portal.PortalKey, portal.Metadata = networkid.PortalKey{ID: "channel:7"}, &PortalMetadata{}
	channel := &tg.PeerChannel{ChannelID: 7}
	for _, update := range []tg.UpdateClass{&tg.UpdateChannelMessageViews{ChannelID: 7, ID: 4, Views: 8},
		&tg.UpdateChannelMessageForwards{ChannelID: 7, ID: 4, Forwards: 2}, &tg.UpdateChannelMessageViews{ChannelID: 7, ID: 4, Views: 9}} {
		if err := tc.onUpdate(context.Background(), tg.Entities{}, update); err != nil {
			t.Fatal(err)
		}
	}
	tc.recount(channel, 4, msgpart.Post{Reactions: tc.reactionCounts(context.Background(), tg.MessageReactions{})}) // all taken back
	if len(tc.extras.posts) != 1 {
		t.Fatalf("%+v", tc.extras.posts)
	}
	intent.evt = `{"msgtype":"m.image","body":"news","filename":"a.jpg","url":"mxc://a/b","spoiler":true,"im.hachi.content":{"hidden":true,"post":{"by":"Bo","views":1,"reactions":[{"key":"⭐","count":3}]}}}`
	edit := func() (*bridgev2.ConvertedEdit, error) {
		messageID := ids.MakeMessageID(channel, 4)
		return tc.postEdit(channel, messageID, tc.extras.posts[messageID]).ConvertEdit(context.Background(), portal, intent, []*database.Message{{MXID: "$post"}})
	}
	got, err := edit()
	if err != nil {
		t.Fatal(err)
	}
	part := got.ModifiedParts[0]
	said := msgpart.From(part.Extra)
	if p := said.Post; !said.Hidden || p.By != "Bo" || *p.Views != 9 || *p.Forwards != 2 || len(p.Reactions) != 0 {
		t.Fatalf("%+v %+v", said, said.Post)
	}
	if part.Content.URL != "mxc://a/b" || part.Extra["spoiler"] != true || part.TopLevelExtra["com.beeper.dont_render_edited"] != true {
		t.Fatalf("%+v", part)
	}
	portal.Metadata = &PortalMetadata{IsSuperGroup: true}
	if _, err = edit(); err == nil {
		t.Fatal("a message of a group became a post")
	}
}

// Telegram's stripped picture is a JPEG again.
func TestUnstrip(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 40, 24))
	for i := range src.Pix {
		src.Pix[i] = byte(i * 7)
	}
	var whole bytes.Buffer
	_ = jpeg.Encode(&whole, src, &jpeg.Options{Quality: 20})
	scan := bytes.Index(whole.Bytes(), []byte("\xff\xda\x00\x0c")) + 14
	if got := unstrip(append([]byte{1, 24, 40}, whole.Bytes()[scan:whole.Len()-2]...)); !bytes.Equal(got, whole.Bytes()) {
		t.Fatal("another picture")
	}
	if unstrip(nil) != nil || unstrip([]byte{2, 1, 1, 1}) != nil {
		t.Fatal("made up a picture")
	}
}

// A command is one that can be pressed, also when it is bold.
func TestBotCommand(t *testing.T) {
	got := (&TelegramClient{telegramFmtParams: &telegramfmt.FormatParams{}}).parseBodyAndHTML(context.Background(), "Send /start now", []tg.MessageEntityClass{
		&tg.MessageEntityBotCommand{Offset: 5, Length: 6}, &tg.MessageEntityBold{Offset: 5, Length: 6}})
	if !strings.Contains(got.FormattedBody, `<span data-hachi="command">`) || strings.Contains(got.FormattedBody, "&lt;") {
		t.Fatalf("%q", got.FormattedBody)
	}
}

// A custom emoji in a text is a picture with the plain one beside it.
func TestCustomEmoji(t *testing.T) {
	tc, _, _ := phone(t, nil)
	got := tc.parseBodyAndHTML(context.Background(), "hi 🔥", []tg.MessageEntityClass{&tg.MessageEntityCustomEmoji{Offset: 3, Length: 2, DocumentID: 77}})
	if !strings.Contains(got.FormattedBody, `<img data-mx-emoticon src="mxc://direct/`) || !strings.Contains(got.FormattedBody, `alt="🔥"`) || got.Body != "hi 🔥" {
		t.Fatalf("%q %q", got.Body, got.FormattedBody)
	}
}

// A story is found again for a download, and one that is gone says so.
func TestStoryDownload(t *testing.T) {
	stories := []tg.StoryItemClass{&tg.StoryItem{ID: 7, Media: &tg.MessageMediaPhoto{}}}
	tc, _, _ := phone(t, func(bin.Encoder) (bin.Encoder, error) { return &tg.StoriesStories{Stories: stories}, nil })
	story := &tg.MessageMediaStory{Peer: &tg.PeerUser{UserID: 5}, ID: 7}
	if m, err := tc.storyMedia(context.Background(), story); err != nil || m.TypeID() != tg.MessageMediaPhotoTypeID {
		t.Fatal(m, err)
	}
	stories = nil
	if _, err := tc.storyMedia(context.Background(), story); err == nil {
		t.Fatal("no error")
	}
}

// An account that was deleted leaves its chat read-only at once, and it stays so.
func TestDeletedAccountClosesChat(t *testing.T) {
	tc, portal, intent := phone(t, func(bin.Encoder) (bin.Encoder, error) { return nil, tgerr.New(400, "NOTHING") })
	ctx := context.Background()
	if err := tc.main.Bridge.DB.Portal.Insert(ctx, portal.Portal); err != nil {
		t.Fatal(err)
	}
	closed := func() bool {
		info, err := tc.getChatInfo(ctx, portal)
		return err == nil && *info.Members.PowerLevels.EventsDefault > 0
	}
	if closed() {
		t.Fatal("closed too early")
	}
	if _, err := tc.updateGhost(ctx, 5, &tg.User{ID: 5, Deleted: true}); err != nil || !closed() {
		t.Fatal(err, "still open")
	}
	if <-intent.rules <= 0 {
		t.Fatal("the chat was not told")
	}
}

// Telegram may say it in the answer to a question that the chat itself asked (its history): one chat does one thing at a time.
func TestDeletedAccountSeenByItsChat(t *testing.T) {
	tc, portal, intent := phone(t, func(bin.Encoder) (bin.Encoder, error) { return nil, tgerr.New(400, "NOTHING") })
	ctx := context.Background()
	if err := tc.main.Bridge.DB.Portal.Insert(ctx, portal.Portal); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		tc.main.Bridge.QueueRemoteEvent(tc.userLogin, &simplevent.ChatResync{
			EventMeta: simplevent.EventMeta{Type: bridgev2.RemoteEventChatResync, PortalKey: portal.PortalKey},
			GetChatInfoFunc: func(ctx context.Context, _ *bridgev2.Portal) (*bridgev2.ChatInfo, error) {
				_, err := tc.updateGhost(ctx, 5, &tg.User{ID: 5, Deleted: true})
				return nil, err
			},
		})
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the chat waits for itself")
	}
	select {
	case level := <-intent.rules:
		if level <= 0 {
			t.Fatal("still open")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the chat was not told")
	}
}

// Telegram says how long to wait: nothing is asked before.
func TestFloodWait(t *testing.T) {
	for wait, rest := range map[int]time.Duration{3: restTime, 3600: time.Hour} {
		tc, _, _ := phone(t, nil)
		ask(context.Background(), tc, func(context.Context) (int, error) { return 0, tgerr.New(420, fmt.Sprintf("FLOOD_WAIT_%d", wait)) })
		if got := time.Until(time.Unix(0, tc.extras.restUntil.Load())); got > rest || got < rest-10*time.Second {
			t.Errorf("told to wait %d s: rests %v", wait, got)
		}
	}
}

// A reaction in a direct chat comes as an edit: nothing is asked for it, and no picture is kept once more.
func TestSameMessageAsksNothing(t *testing.T) {
	asked := 0
	tc, portal, intent := phone(t, func(q bin.Encoder) (bin.Encoder, error) {
		if _, ok := q.(*tg.UploadGetWebFileRequest); !ok {
			return nil, tgerr.New(400, "NOTHING")
		}
		asked++
		data := drawn(t, 240, 320)
		return &tg.UploadWebFile{Size: len(data), Bytes: data, FileType: &tg.StorageFilePng{}}, nil
	})
	ctx, db := context.Background(), tc.main.Bridge.DB
	msg := &tg.Message{ID: 4, PeerID: &tg.PeerUser{UserID: 5}, FromID: &tg.PeerUser{UserID: 5}}
	bill := func(title string) *tg.MessageMediaInvoice {
		m := &tg.MessageMediaInvoice{Title: title}
		m.SetPhoto(&tg.WebDocument{URL: "https://shop.example/a.png", MimeType: "image/png"})
		return m
	}
	msg.SetMedia(bill("Shoes"))
	cm, err := tc.convertToMatrix(ctx, portal, intent, msg)
	if err != nil || asked != 1 || len(intent.kept) != 1 {
		t.Fatal(err, asked, len(intent.kept))
	}
	if err = db.Portal.Insert(ctx, portal.Portal); err != nil {
		t.Fatal(err)
	}
	if err = db.Message.Insert(ctx, &database.Message{ID: ids.GetMessageIDFromMessage(msg), MXID: "$bill", Room: portal.PortalKey, SenderID: "5", SenderMXID: "@bot:x",
		Timestamp: time.Unix(1, 0), Metadata: cm.Parts[0].DBMetadata}); err != nil {
		t.Fatal(err)
	}
	for want, title := range []string{"Shoes", "Hats"} {
		asked, intent.kept = 0, nil
		msg.SetMedia(bill(title))
		if err = tc.onMessageEdit(ctx, &tg.UpdateEditMessage{Message: msg}); err != nil || asked != want || len(intent.kept) != want {
			t.Errorf("%s: %v, asked %d times, kept %d pictures", title, err, asked, len(intent.kept))
		}
	}
}

// The picture of a web file is asked of the data centre that has it, with another login only when that is not the account's own.
func TestWebFileDataCentre(t *testing.T) {
	at := func(own, files int) any {
		return atWebFiles(context.Background(), tg.Config{ThisDC: own, WebfileDCID: files}).Value(telegram.InvokeContextKeyDC)
	}
	if dc, ok := at(2, 4).(*int); !ok || *dc != 4 {
		t.Fatal("not sent there")
	}
	if at(4, 4) != nil {
		t.Fatal("a login of its own for the account's own data centre")
	}
}

// A post is signed once, under it; its words are its own.
func TestSignedOnce(t *testing.T) {
	tc, portal, intent := phone(t, nil)
	portal.PortalKey, portal.Metadata = networkid.PortalKey{ID: "channel:7"}, &PortalMetadata{}
	msg := &tg.Message{ID: 4, Message: "news", Post: true, PeerID: &tg.PeerChannel{ChannelID: 7}}
	msg.SetFromID(&tg.PeerUser{UserID: 5})
	cm, err := tc.convertToMatrix(context.Background(), portal, intent, msg)
	if err != nil {
		t.Fatal(err)
	}
	if part := cm.Parts[0]; part.Content.Body != "news" || part.Content.BeeperPerMessageProfile != nil || msgpart.From(part.Extra).Post.By != "Ada" {
		t.Fatalf("%+v", part.Content)
	}
}

// Paid media is a preview; when it is paid for, all of it takes the place of that, once, and can be downloaded.
func TestPaidMediaIsBought(t *testing.T) {
	photo := func(mediaID int64) *tg.MessageMediaPhoto {
		p := &tg.Photo{ID: mediaID, Sizes: []tg.PhotoSizeClass{&tg.PhotoSize{Type: "y", W: 960, H: 1280, Size: 50}}}
		m := &tg.MessageMediaPhoto{}
		m.SetPhoto(p)
		return m
	}
	video := &tg.MessageMediaDocument{Video: true}
	video.SetDocument(&tg.Document{ID: 13, MimeType: "video/mp4", Attributes: []tg.DocumentAttributeClass{&tg.DocumentAttributeVideo{W: 9, H: 9}}})
	media := &tg.MessageMediaPaidMedia{StarsAmount: 50, ExtendedMedia: []tg.MessageExtendedMediaClass{&tg.MessageExtendedMediaPreview{}, &tg.MessageExtendedMediaPreview{}, &tg.MessageExtendedMediaPreview{}}}
	msg := &tg.Message{ID: 4, Date: 100, Message: "more inside", PeerID: &tg.PeerUser{UserID: 5}, FromID: &tg.PeerUser{UserID: 5}}
	msg.SetMedia(media)
	asked := 0
	tc, portal, intent := phone(t, func(q bin.Encoder) (bin.Encoder, error) {
		if _, ok := q.(*tg.MessagesGetMessagesRequest); !ok {
			return nil, tgerr.New(400, "NOTHING")
		}
		asked++
		return &tg.MessagesMessages{Messages: []tg.MessageClass{msg}}, nil
	})
	ctx, db := context.Background(), tc.main.Bridge.DB
	cm, err := tc.convertToMatrix(ctx, portal, intent, msg)
	if err != nil || len(cm.Parts) != 1 || cm.Parts[0].Content.Body != "more inside\n⭐ 50\n× 3" {
		t.Fatal(cm, err)
	}
	if err = db.Portal.Insert(ctx, portal.Portal); err != nil {
		t.Fatal(err)
	}
	messageID := ids.GetMessageIDFromMessage(msg)
	if err = db.Message.Insert(ctx, &database.Message{ID: messageID, MXID: "$paid", Room: portal.PortalKey, SenderID: "5", SenderMXID: "@bot:x",
		Timestamp: time.Unix(100, 0), Metadata: cm.Parts[0].DBMetadata}); err != nil {
		t.Fatal(err)
	}
	update := &tg.UpdateMessageExtendedMedia{Peer: msg.PeerID, MsgID: 4, ExtendedMedia: media.ExtendedMedia}
	if err = tc.onUpdate(ctx, tg.Entities{}, update); err != nil || asked != 0 {
		t.Fatal("a preview is news", err)
	}
	media.ExtendedMedia = []tg.MessageExtendedMediaClass{&tg.MessageExtendedMedia{Media: photo(11)}, &tg.MessageExtendedMedia{Media: photo(12)}, &tg.MessageExtendedMedia{Media: video}}
	update.ExtendedMedia = media.ExtendedMedia
	for range 2 { // Telegram may say it again
		intent.sent = nil
		if err = tc.onUpdate(ctx, tg.Entities{}, update); err != nil || intent.loud != 0 {
			t.Fatal(err, intent.loud)
		}
		parts, err := db.Message.GetAllPartsByID(ctx, "1", messageID)
		if err != nil || len(parts) != 3 || parts[0].PartID != "" || parts[1].PartID != "1" || parts[2].PartID != "2" || !parts[2].Timestamp.Equal(time.Unix(100, 0)) {
			t.Fatal(parts, err)
		}
		if asked == 1 {
			if len(intent.sent) != 3 {
				t.Fatalf("sent %d", len(intent.sent))
			}
			first := intent.sent[0].NewContent
			if first.MsgType != event.MsgImage || first.GetCaption() != "more inside" || intent.sent[1].MsgType != event.MsgImage || intent.sent[2].MsgType != event.MsgVideo || intent.sent[1].URL == first.URL {
				t.Fatalf("%+v", intent.sent)
			}
		} else if len(intent.sent) != 0 {
			t.Fatalf("sent again: %+v", intent.sent)
		}
	}
	if cm, err = tc.convertToMatrix(ctx, portal, intent, msg); err != nil || len(cm.Parts) != 3 || msgpart.From(cm.Parts[0].Extra).Kind != "" {
		t.Fatal(cm, err)
	}
	for mediaID, want := range map[int64]tg.MessageMediaClass{12: media.ExtendedMedia[1].(*tg.MessageExtendedMedia).Media, 13: video} {
		if got, err := boughtItem(media, mediaID); err != nil || got != want {
			t.Fatal(mediaID, got, err)
		}
	}
	if _, err = boughtItem(media, 99); err == nil {
		t.Fatal("another file")
	}
}

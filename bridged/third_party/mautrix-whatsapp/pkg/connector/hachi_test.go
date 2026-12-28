package connector

// Hachi tests (bridged/third_party/README.md): a call says its result only when it is certain, and a like on an own status
// is shown in the chat with the one who liked it.

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"github.com/tidwall/gjson"
	"go.mau.fi/util/dbutil"
	_ "go.mau.fi/util/dbutil/litestream"
	"go.mau.fi/util/exsync"
	"go.mau.fi/whatsmeow"
	waBinary "go.mau.fi/whatsmeow/binary"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waWeb"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
	"maunium.net/go/mautrix"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/bridgeconfig"
	"maunium.net/go/mautrix/bridgev2/commands"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/bridgev2/simplevent"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"

	"go.mau.fi/mautrix-whatsapp/pkg/waid"

	"github.com/hachi-hq/hachi-inbox/bridged/msgpart"
)

func TestCallResult(t *testing.T) {
	start := time.Unix(1_000_000, 0)
	for _, tc := range []struct {
		name         string
		video, group bool
		fromMe       bool
		reason       string
		seconds      int
		length       string
		first, last  msgpart.Kind // last "": the line is not touched
	}{
		{name: "missed", reason: "timeout", first: msgpart.Call, last: msgpart.CallMissed},
		{name: "missed video", video: true, reason: "timeout", first: msgpart.VideoCall, last: msgpart.VideoCallMissed},
		{name: "taken on the phone", reason: "accepted_elsewhere", first: msgpart.Call},
		{name: "gave up", first: msgpart.Call},
		{name: "ended", seconds: 185, length: "3:05", first: msgpart.Call, last: msgpart.Call},
		{name: "own call ended", fromMe: true, video: true, seconds: 185, length: "3:05", first: msgpart.VideoCall, last: msgpart.VideoCall},
		{name: "group call ended", group: true, seconds: 185, length: "3:05", first: msgpart.GroupCall, last: msgpart.GroupCall},
		{name: "own call", fromMe: true, reason: "timeout", first: msgpart.Call},
		{name: "group", group: true, reason: "timeout", first: msgpart.GroupCall},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var l callLog
			l.offer("c", tc.video, tc.group, start)
			line := l.show("c", &simplevent.Message[string]{ID: "m", EventMeta: simplevent.EventMeta{Sender: bridgev2.EventSender{IsFromMe: tc.fromMe}}})
			cm, _ := line.ConvertMessageFunc(context.Background(), nil, nil, "")
			if c := msgpart.From(cm.Parts[0].Extra); c.Kind != tc.first || cm.Parts[0].Content.MsgType != event.MsgNotice {
				t.Fatalf("first line %q", c.Kind)
			}
			edit := l.end("c", tc.reason, tc.seconds, start.Add(time.Minute))
			if tc.last == "" {
				if edit != nil {
					t.Fatal("a result that is not certain was shown")
				}
				return
			}
			if edit == nil || edit.TargetMessage != "m" || edit.CreatePortal {
				t.Fatalf("edit %+v", edit)
			}
			ce, _ := edit.ConvertEditFunc(context.Background(), nil, nil, []*database.Message{{}}, "")
			part := ce.ModifiedParts[0]
			if c := msgpart.From(part.Extra); c.Kind != tc.last || part.Content.Body != tc.length {
				t.Fatalf("last line %q %q", c.Kind, part.Content.Body)
			}
			if l.end("c", tc.reason, tc.seconds, start) != nil {
				t.Fatal("ended twice")
			}
		})
	}
	if new(callLog).end("unknown", "timeout", 0, start) != nil {
		t.Fatal("a call from before the start got a result")
	}
}

func TestStatusLike(t *testing.T) {
	wa := &WhatsAppClient{
		Main: &WhatsAppConnector{Bridge: &bridgev2.Bridge{Config: &bridgeconfig.BridgeConfig{SplitPortals: true}}}, UserLogin: &bridgev2.UserLogin{UserLogin: &database.UserLogin{ID: "100"}},
		JID: types.NewJID("100", types.DefaultUserServer), LID: types.NewJID("900", types.HiddenUserServer), previousOwnLIDs: exsync.NewSet[types.JID](),
	}
	like := func(chat types.JID, owner, text string) *events.Message {
		return &events.Message{
			Info:    types.MessageInfo{ID: "L", MessageSource: types.MessageSource{Chat: chat, Sender: types.NewJID("200", types.HiddenUserServer)}},
			Message: &waE2E.Message{ReactionMessage: &waE2E.ReactionMessage{Text: &text, Key: &waCommon.MessageKey{ID: proto.String("S"), Participant: &owner}}},
		}
	}
	got := wa.statusLike(context.Background(), like(types.StatusBroadcastJID, "900@lid", "❤️"))
	if got == nil || got.PortalKey.ID != networkid.PortalID("200@lid") {
		t.Fatalf("a like: %+v", got)
	}
	if part := got.Data.Parts[0]; msgpart.From(part.Extra).Kind != msgpart.StoryReaction || part.Content.Body != "❤️" {
		t.Fatalf("a like: %+v", part)
	}
	if wa.statusLike(context.Background(), like(types.StatusBroadcastJID, "", "❤️")) == nil {
		t.Fatal("a like without an owner was dropped")
	}
	for name, evt := range map[string]*events.Message{
		"on another's status": like(types.StatusBroadcastJID, "300@lid", "❤️"),
		"taken back":          like(types.StatusBroadcastJID, "900@lid", ""),
		"in a chat":           like(types.NewJID("200", types.HiddenUserServer), "900@lid", "❤️"),
	} {
		if wa.statusLike(context.Background(), evt) != nil {
			t.Error(name)
		}
	}
}

// What cannot be read says so.
func TestUnreadable(t *testing.T) {
	for why, want := range map[events.UnavailableType]msgpart.Kind{"": msgpart.Unreadable, events.UnavailableTypeViewOnce: msgpart.ViewOnce} {
		cm, err := (&WAUndecryptableMessage{MessageInfoWrapper: &MessageInfoWrapper{}, Type: why}).ConvertMessage(context.Background(), &bridgev2.Portal{Portal: &database.Portal{}}, nil)
		if err != nil {
			t.Fatal(err)
		}
		if part := cm.Parts[0]; msgpart.From(part.Extra).Kind != want || part.Content.Body != "" || part.Extra["fi.mau.whatsapp.undecryptable"] != true {
			t.Fatalf("%q: %+v", why, part)
		}
	}
}

// A video call is known by its offer.
func TestVideoOffer(t *testing.T) {
	wa := &WhatsAppClient{}
	wa.followFacts(context.Background(), &events.CallOffer{BasicCallMeta: types.BasicCallMeta{CallID: "c"}, Data: &waBinary.Node{Content: []waBinary.Node{{Tag: "audio"}, {Tag: "video"}}}})
	if !wa.calls.open["c"].video {
		t.Fatal("a video call was taken for a plain one")
	}
}

// A sticker that is no zip costs neither its size in memory again nor an error text of all its bytes.
func TestUnzipStickerRefusesALargeFile(t *testing.T) {
	f, err := os.Create(filepath.Join(t.TempDir(), "sticker"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err = f.Truncate(100 << 20); err != nil {
		t.Fatal(err)
	}
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	err = unzipSticker(f)
	runtime.ReadMemStats(&after)
	if err == nil || len(err.Error()) > 200 || after.TotalAlloc-before.TotalAlloc > 40<<20 {
		t.Errorf("%d bytes used, error of %d bytes", after.TotalAlloc-before.TotalAlloc, len(err.Error()))
	}
}

// A small file whose metadata unpacks to 400 MiB.
func TestUnzipStickerDoesNotUnpackLargeMetadata(t *testing.T) {
	f, err := os.Create(filepath.Join(t.TempDir(), "sticker"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	z := zip.NewWriter(f)
	picture, _ := z.Create("animation/animation.json")
	_, _ = picture.Write([]byte(`{"v":"5"}`))
	meta, _ := z.Create("animation/animation.json.overridden_metadata")
	_, _ = meta.Write([]byte(`{"sticker-pack-id":"`))
	spaces := bytes.Repeat([]byte(" "), 1<<20)
	for range 400 {
		_, _ = meta.Write(spaces)
	}
	if err = z.Close(); err != nil {
		t.Fatal(err)
	}
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	err = unzipSticker(f)
	runtime.ReadMemStats(&after)
	if got, _ := os.ReadFile(f.Name()); err != nil || string(got) != `{"v":"5"}` {
		t.Errorf("%v, %d bytes left", err, len(got))
	}
	if used := after.TotalAlloc - before.TotalAlloc; used > 60<<20 {
		t.Errorf("%d bytes used", used)
	}
}

// Only an admin of the community may write in its announcement group.
func TestAnnouncementGroupIsReadOnly(t *testing.T) {
	wa := &WhatsAppClient{Main: &WhatsAppConnector{}}
	info := wa.wrapGroupInfo(context.Background(), &types.GroupInfo{GroupAnnounce: types.GroupAnnounce{IsAnnounce: true}, GroupIsDefaultSub: types.GroupIsDefaultSub{IsDefaultSubGroup: true}})
	if got := *info.Members.PowerLevels.EventsDefault; got != adminPL {
		t.Fatalf("everybody with level %d may write", got)
	}
}

// rooms is Matrix: each message as it was last written.
type rooms struct {
	bridgev2.MatrixAPI
	bridgev2.MatrixConnector
	now map[id.EventID]string
}

func (r *rooms) Init(*bridgev2.Bridge)                           {}
func (r *rooms) BotIntent() bridgev2.MatrixAPI                   { return r }
func (r *rooms) GhostIntent(networkid.UserID) bridgev2.MatrixAPI { return r }
func (r *rooms) GetMXID() id.UserID                              { return "@bot:x" }
func (r *rooms) GetCapabilities() *bridgev2.MatrixCapabilities   { return &bridgev2.MatrixCapabilities{} }
func (r *rooms) GenerateContentURI(_ context.Context, media networkid.MediaID) (id.ContentURIString, error) {
	return id.ContentURIString(fmt.Sprintf("mxc://direct/%x", media)), nil
}
func (r *rooms) SendMessage(_ context.Context, _ id.RoomID, _ event.Type, content *event.Content, _ *bridgev2.MatrixSendExtra) (*mautrix.RespSendEvent, error) {
	raw, err := json.Marshal(content)
	r.now["$event"] = gjson.GetBytes(raw, `m\.new_content`).Raw
	return &mautrix.RespSendEvent{EventID: "$edit"}, err
}
func (r *rooms) GetEvent(_ context.Context, _ id.RoomID, eventID id.EventID) (*event.Event, error) {
	evt := &event.Event{Type: event.EventMessage, Content: event.Content{VeryRaw: json.RawMessage(r.now[eventID])}}
	return evt, evt.Content.ParseRaw(evt.Type)
}

// The picture of an event is on the event, live and in a chat's history, and stays there when the event changes. Without its
// event it is a message.
func TestEventCover(t *testing.T) {
	ctx := context.Background()
	db, err := dbutil.NewWithDialect("file:"+filepath.Join(t.TempDir(), "wa.db")+"?_txlock=immediate", "sqlite3-fk-wal")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	matrix, main := &rooms{now: map[id.EventID]string{}}, &WhatsAppConnector{}
	br := bridgev2.NewBridge("wa", db, zerolog.Nop(), nil, matrix, main, commands.NewProcessor)
	main.MsgConv.DirectMedia = true
	br.BackgroundCtx = ctx
	if err = br.DB.Upgrade(ctx); err != nil {
		t.Fatal(err)
	}
	ann := types.NewJID("200", types.HiddenUserServer)
	wa := &WhatsAppClient{Main: main, JID: types.NewJID("100", types.DefaultUserServer), LID: types.NewJID("900", types.HiddenUserServer), previousOwnLIDs: exsync.NewSet[types.JID](),
		Client:    whatsmeow.NewClient(store.NoopDevice, nil),
		UserLogin: &bridgev2.UserLogin{UserLogin: &database.UserLogin{ID: "100"}, Bridge: br, Log: br.Log, User: &bridgev2.User{User: &database.User{MXID: "@me:x"}, Bridge: br}}}
	wa.UserLogin.Client = wa
	portal := &bridgev2.Portal{Bridge: br, Log: br.Log, Portal: &database.Portal{PortalKey: networkid.PortalKey{ID: waid.MakePortalID(ann)}, MXID: "!chat", Metadata: &waid.PortalMetadata{}}}
	eventID := waid.MakeMessageID(ann, ann, "E")
	for _, err := range []error{br.DB.Ghost.Insert(ctx, &database.Ghost{ID: waid.MakeUserID(ann), Metadata: &waid.GhostMetadata{}}), br.DB.Portal.Insert(ctx, portal.Portal),
		br.DB.Message.Insert(ctx, &database.Message{ID: eventID, MXID: "$event", Room: portal.PortalKey, SenderID: waid.MakeUserID(ann), SenderMXID: "@bot:x", Timestamp: time.Unix(1, 0), Metadata: &waid.MessageMetadata{}})} {
		if err != nil {
			t.Fatal(err)
		}
	}
	info := types.MessageInfo{ID: "C", Timestamp: time.Unix(2, 0), MessageSource: types.MessageSource{Chat: ann, Sender: ann}}
	cover := func(of string) *waE2E.Message {
		return &waE2E.Message{
			MessageContextInfo: &waE2E.MessageContextInfo{MessageAssociation: &waE2E.MessageAssociation{AssociationType: waE2E.MessageAssociation_EVENT_COVER_IMAGE.Enum(),
				ParentMessageKey: &waCommon.MessageKey{ID: &of, FromMe: proto.Bool(true), RemoteJID: proto.String(ann.String())}}},
			AssociatedChildMessage: &waE2E.FutureProofMessage{Message: &waE2E.Message{ImageMessage: &waE2E.ImageMessage{DirectPath: proto.String("/v/x"), Mimetype: proto.String("image/jpeg"),
				FileSHA256: []byte("a"), FileEncSHA256: []byte("b"), MediaKey: []byte("c")}}},
		}
	}
	live := func(msg *waE2E.Message) *WAMessageEvent {
		return &WAMessageEvent{MessageInfoWrapper: &MessageInfoWrapper{Info: info, wa: wa}, Message: msg, MsgEvent: &events.Message{Info: info, Message: msg, RawMessage: msg}}
	}
	plan := &waE2E.Message{EventMessage: &waE2E.EventMessage{Name: proto.String("Launch"), StartTime: proto.Int64(1798135200)}}
	first, _ := json.Marshal(map[string]any{"msgtype": "m.text", "body": "Launch", msgpart.Key: msgpart.Content{Kind: msgpart.Event, At: time.Unix(1798135200, 0)}})
	matrix.now["$event"] = string(first)

	isCovered := func(words string) {
		t.Helper()
		now := matrix.now["$event"]
		if gjson.Get(now, "msgtype").Str != "m.image" || gjson.Get(now, "body").Str != words || !strings.HasPrefix(gjson.Get(now, "url").Str, "mxc://direct/") || gjson.Get(now, `im\.hachi\.content.kind`).Str != "event" {
			t.Fatalf("the event is %s", now)
		}
	}
	if cm, err := live(cover("E")).ConvertMessage(ctx, portal, matrix); !errors.Is(err, bridgev2.ErrIgnoringRemoteEvent) {
		t.Fatalf("a message of its own: %+v %v", cm, err)
	}
	isCovered("Launch")
	media, _ := hex.DecodeString(strings.TrimPrefix(gjson.Get(matrix.now["$event"], "url").Str, "mxc://direct/"))
	parsed, err := waid.ParseMediaID(media)
	saved, _ := br.DB.Message.GetFirstPartByID(ctx, "", eventID)
	if err != nil || parsed.Message.String() != eventID || !strings.Contains(string(saved.Metadata.(*waid.MessageMetadata).DirectMediaMeta), "/v/x") {
		t.Fatalf("the picture cannot be fetched: %v %+v", err, saved)
	}

	plan.EventMessage.Name = proto.String("Launch party")
	change := live(&waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{Type: waE2E.ProtocolMessage_MESSAGE_EDIT.Enum(), EditedMessage: plan, Key: &waCommon.MessageKey{ID: proto.String("E"), FromMe: proto.Bool(true)}}})
	change.parsedMessageType = "edit"
	if res := portal.Internal().HandleRemoteEdit(ctx, wa.UserLogin, change); !res.Success || res.Ignored {
		t.Fatalf("%+v", res)
	}
	isCovered("Launch party")

	matrix.now["$event"] = `{}` // deleted
	for _, of := range []string{"E", "unknown"} {
		if cm, err := live(cover(of)).ConvertMessage(ctx, portal, matrix); err != nil || cm.Parts[0].Content.MsgType != event.MsgImage {
			t.Fatalf("the picture is lost: %+v %v", cm, err)
		}
	}

	history := func(msgs map[string]*waE2E.Message, order ...string) []*bridgev2.BackfillMessage {
		var list []*waWeb.WebMessageInfo
		for i, name := range order {
			list = append(list, &waWeb.WebMessageInfo{Key: &waCommon.MessageKey{ID: &name, FromMe: proto.Bool(false), RemoteJID: proto.String(ann.String())}, Message: msgs[name], MessageTimestamp: proto.Uint64(uint64(100 - i))})
		}
		resp, err := wa.convertHistorySyncMessages(ctx, portal, ann, list, true, false)
		if err != nil {
			t.Fatal(err)
		}
		return resp.Messages
	}
	hi := &waE2E.Message{Conversation: proto.String("hi")}
	got := history(map[string]*waE2E.Message{"hi": hi, "C": cover("E"), "E": plan}, "hi", "C", "E")
	if len(got) != 2 || got[0].Parts[0].Content.GetCaption() != "Launch party" || got[0].Parts[0].Content.URL == "" || len(got[0].Parts[0].DBMetadata.(*waid.MessageMetadata).DirectMediaMeta) == 0 || got[1].Parts[0].Content.Body != "hi" {
		t.Fatalf("history: %d messages, %+v", len(got), got[0].Parts[0].Content)
	}
	if got = history(map[string]*waE2E.Message{"hi": hi, "C": cover("E")}, "hi", "C"); len(got) != 2 || got[0].Parts[0].Content.URL == "" || got[0].ReplyTo == nil || got[0].ReplyTo.MessageID != eventID {
		t.Fatalf("history without the event: %d messages", len(got))
	}
}

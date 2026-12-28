package msgconv

// Hachi tests (bridged/third_party/README.md): what a WhatsApp message is told to the page as.

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"image"
	"image/png"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"go.mau.fi/util/dbutil"
	_ "go.mau.fi/util/dbutil/litestream"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/encoding/prototext"
	"google.golang.org/protobuf/proto"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/bridgeconfig"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"

	"go.mau.fi/mautrix-whatsapp/pkg/waid"

	"github.com/hachi-hq/hachi-inbox/bridged/msgpart"
)

// uploads is Matrix: it keeps what it is given and names media by reference.
type uploads struct {
	bridgev2.MatrixAPI
	bridgev2.MatrixConnector
}

func (uploads) Init(*bridgev2.Bridge)         {}
func (uploads) BotIntent() bridgev2.MatrixAPI { return uploads{} }
func (uploads) GenerateContentURI(context.Context, networkid.MediaID) (id.ContentURIString, error) {
	return "mxc://test/direct", nil
}

func (uploads) UploadMedia(context.Context, id.RoomID, []byte, string, string) (id.ContentURIString, *event.EncryptedFileInfo, error) {
	return "mxc://test/file", nil, nil
}

func convert(t *testing.T, text string) *bridgev2.ConvertedMessagePart {
	t.Helper()
	return convertWith(t, New(&bridgev2.Bridge{Config: &bridgeconfig.BridgeConfig{}}), text).Parts[0]
}

func convertWith(t *testing.T, mc *MessageConverter, text string) *bridgev2.ConvertedMessage {
	t.Helper()
	return convertIn(t, mc, types.NewJID("1", types.HiddenUserServer), text)
}

func convertIn(t *testing.T, mc *MessageConverter, chat types.JID, text string) *bridgev2.ConvertedMessage {
	t.Helper()
	msg := &waE2E.Message{}
	if err := prototext.Unmarshal([]byte(text), msg); err != nil {
		t.Fatal(err)
	}
	return convertMessage(mc, nil, chat, msg)
}

func convertMessage(mc *MessageConverter, client *whatsmeow.Client, chat types.JID, msg *waE2E.Message) *bridgev2.ConvertedMessage {
	mc.DisableViewOnce = true
	portal := &bridgev2.Portal{Bridge: mc.Bridge, Portal: &database.Portal{PortalKey: networkid.PortalKey{ID: "1@lid"}, Metadata: &waid.PortalMetadata{}}}
	return mc.ToMatrix(context.Background(), portal, client, uploads{}, msg, msg, &types.MessageInfo{MessageSource: types.MessageSource{Chat: chat, Sender: types.NewJID("1", types.HiddenUserServer)}}, false, false, nil)
}

func TestFacts(t *testing.T) {
	for _, tc := range []struct {
		name, msg string
		kind      msgpart.Kind
		body      string
	}{
		{"text", `conversation: "hello"`, "", "hello"},
		{"poll result", `pollResultSnapshotMessage { name: "Lunch?" pollVotes { optionName: "Pizza" optionVoteCount: 3 } }`, msgpart.PollResult, "Lunch?\n- Pizza: 3"},
		{"event", `eventMessage { name: "Launch" location { name: "Main St 1" } startTime: 1798135200 }`, msgpart.Event, "Launch\nMain St 1"},
		{"event called off", `eventMessage { name: "Launch" isCanceled: true startTime: 1798135200 }`, msgpart.Event, "~Launch~"},
		{"call to come", `scheduledCallCreationMessage { title: "Weekly" scheduledTimestampMS: 1798135200000 }`, msgpart.CallScheduled, "Weekly"},
		{"product", `productMessage { product { title: "Mug" currencyCode: "USD" priceAmount1000: 12500 description: "Blue" } }`, msgpart.Product, "Mug\n12.50 USD\nBlue"},
		{"order", `orderMessage { orderTitle: "Order 7" itemCount: 2 totalAmount1000: 25000 totalCurrencyCode: "USD" message: "please" }`, msgpart.Order, "Order 7\n× 2\n25 USD\nplease"},
		{"payment", `sendPaymentMessage { noteMessage { extendedTextMessage { text: "rent" } } }`, msgpart.Payment, "rent"},
		{"payment with its amount", `paymentDetailsMessage { amount { value: 12500 offset: 1000 currencyCode: "EUR" } }`, msgpart.Payment, "12.50 EUR"},
		{"payment invite", `paymentInviteMessage {}`, msgpart.PaymentInvite, ""},
		{"payment refused", `declinePaymentRequestMessage {}`, msgpart.PaymentDeclined, ""},
		{"payment request taken back", `cancelPaymentRequestMessage {}`, msgpart.PaymentCancelled, ""},
		{"group story mention", `groupStatusMentionMessage {}`, msgpart.GroupStoryMention, ""},
		{"sticker pack", `stickerPackMessage { name: "Cats" publisher: "Ann" }`, msgpart.StickerPack, "Cats\nAnn"},
		{"group invite", `groupInviteMessage { groupName: "Family" caption: "join us" groupJID: "5@g.us" }`, msgpart.GroupInvite, "Family\njoin us"},
		{"phone asked", `requestPhoneNumberMessage {}`, msgpart.PhoneRequest, ""},
		{"place asked", `requestLocationMessage {}`, msgpart.LocationRequest, ""},
		{"story mention", `statusMentionMessage {}`, msgpart.StoryMention, ""},
		{"missed video call", `callLogMesssage { isVideo: true callOutcome: MISSED }`, msgpart.VideoCallMissed, ""},
		{"call with length", `callLogMesssage { callOutcome: CONNECTED durationSecs: 303 }`, msgpart.Call, "5:03"},
		{"live place unknown", `liveLocationMessage { caption: "on my way" }`, msgpart.LiveLocation, "on my way"},
		{"view once", `imageMessage { viewOnce: true caption: "secret" }`, msgpart.ViewOnce, ""},
		{"view once voice", `audioMessage { viewOnce: true PTT: true }`, msgpart.ViewOnceVoice, ""},
		{"song", `musicMessage { songUri: "https://song.example/1" embeddedMusic { title: "Hey" author: "Bo" } }`, msgpart.Song, "Hey\nBo\nhttps://song.example/1"},
		{"song in the app", `musicMessage { songUri: "spotify:1" embeddedMusic { title: "Hey" } }`, msgpart.Song, "Hey"},
		{"bill", `invoiceMessage { note: "Order 7" attachmentType: PDF }`, msgpart.Invoice, "Order 7\nPDF"},
		{"code on the phone", `placeholderMessage { type: MASK_LINKED_DEVICES }`, msgpart.LoginCode, ""},
		{"words of an unnamed kind", `statusQuestionAnswerMessage { text: "yes" }`, msgpart.Unknown, "yes"},
		{"nothing known", `botInvokeMessage {}`, msgpart.Unknown, ""},
		{"question", `questionMessage { message { conversation: "why?" } }`, "", "why?"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			part := convert(t, tc.msg)
			c := msgpart.From(part.Extra)
			body := part.Content.Body
			if c.Kind != tc.kind || body != tc.body || (part.Content.MsgType == event.MsgNotice) != tc.kind.System() {
				t.Fatalf("%s %q %q", part.Content.MsgType, c.Kind, part.Content.Body)
			}
			if at := tc.kind == msgpart.Event || tc.kind == msgpart.CallScheduled; at != (c.At.Unix() == 1798135200) {
				t.Fatalf("at %v", c.At)
			}
			// A row stored before says the same through Named.
			if c.Kind != "" {
				raw := &waE2E.Message{}
				_ = prototext.Unmarshal([]byte(tc.msg), raw)
				data, _ := proto.Marshal(raw)
				words, named, ok := Named(unnamed, base64.StdEncoding.EncodeToString(data))
				if tc.kind == msgpart.ViewOnce || tc.kind == msgpart.ViewOnceVoice || tc.kind == msgpart.LiveLocation { // these had a converter
					return
				}
				if !ok || named.Kind != tc.kind || words != tc.body {
					t.Fatalf("stored: %v %q %q", ok, named.Kind, words)
				}
			}
		})
	}
}

// What a message came from: an ad (its card beside the customer's own words), a status it answers; and what is covered.
func TestSource(t *testing.T) {
	ad := convert(t, `extendedTextMessage { text: "is it free?" contextInfo { externalAdReply { title: "Mugs" body: "Sale" sourceURL: "https://fb.me/x" } } }`)
	if p := ad.Content.BeeperLinkPreviews; ad.Content.Body != "is it free?" || len(p) != 1 || p[0].Title != "Mugs" || p[0].Description != "Sale" || p[0].MatchedURL != "https://fb.me/x" {
		t.Fatalf("ad: %q %+v", ad.Content.Body, p)
	}
	if c := msgpart.From(ad.Extra); c.Kind != "" {
		t.Fatalf("the customer's words became %q", c.Kind)
	}
	marked := convert(t, `extendedTextMessage { text: "is it free?" contextInfo { externalAdReply { title: "Mugs" sourceURL: "https://fb.me/x" showAdAttribution: true } } }`)
	if c := msgpart.From(marked.Extra); c.Kind != msgpart.Ad || marked.Content.Body != "is it free?" || len(marked.Content.BeeperLinkPreviews) != 1 {
		t.Fatalf("marked ad: %q %q", c.Kind, marked.Content.Body)
	}
	news := convert(t, `extendedTextMessage { text: "rain" contextInfo { isForwarded: true forwardedNewsletterMessageInfo { newsletterName: "Daily news" profileName: "Bo" } } }`)
	if c := msgpart.From(news.Extra); c.About == nil || *c.About != (msgpart.Quote{Of: msgpart.OfForward, Name: "Daily news"}) {
		t.Fatalf("forward from a channel: %+v", c.About)
	} else if c.Post == nil || c.Post.By != "Bo" {
		t.Fatalf("who signed it: %+v", c.Post)
	}
	for _, tc := range []struct {
		name, chat, info, by, how string
		forward                   bool
	}{
		{"a channel's own post", "7@newsletter", `forwardedNewsletterMessageInfo { newsletterJID: "7@newsletter" newsletterName: "Radio" profileName: "Bo" }`, "Bo", "", false},
		{"with the mark of a forward", "7@newsletter", `isForwarded: true forwardedNewsletterMessageInfo { newsletterJID: "7@newsletter" newsletterName: "Radio" profileName: "Bo" }`, "Bo", "", false},
		{"of another channel", "8@newsletter", `isForwarded: true forwardingScore: 9 forwardedNewsletterMessageInfo { newsletterJID: "7@newsletter" newsletterName: "Radio" }`, "", "", true},
		{"passed on four times", "1@lid", `isForwarded: true forwardingScore: 4`, "", "", true},
		{"passed on five times", "1@lid", `isForwarded: true forwardingScore: 5`, "", msgpart.HowMany, true},
		{"a score alone", "1@lid", `forwardingScore: 5`, "", "", false},
	} {
		chat, _ := types.ParseJID(tc.chat)
		part := convertIn(t, New(&bridgev2.Bridge{Config: &bridgeconfig.BridgeConfig{}}), chat, `extendedTextMessage { text: "rain" contextInfo { `+tc.info+` } }`).Parts[0]
		c := msgpart.From(part.Extra)
		if (c.About != nil) != tc.forward || tc.forward && c.About.How != tc.how || (c.Post != nil) != (tc.by != "") || tc.by != "" && c.Post.By != tc.by || strings.Contains(part.Content.Body, "Forwarded") != tc.forward {
			t.Errorf("%s: %+v %+v %q", tc.name, c.About, c.Post, part.Content.Body)
		}
	}
	status := convert(t, `extendedTextMessage { text: "rain" contextInfo { isForwarded: true forwardOrigin: STATUS } }`)
	if c := msgpart.From(status.Extra); c.About == nil || *c.About != (msgpart.Quote{Of: msgpart.OfForward, How: msgpart.HowStory}) {
		t.Fatalf("a status passed on: %+v", c.About)
	}
	if c := msgpart.From(convert(t, `pollCreationMessageV5 { name: "2+2?" options { optionName: "4" } pollType: QUIZ }`).Extra); c.Kind != msgpart.Quiz {
		t.Fatalf("quiz: %q", c.Kind)
	}
	reply := convert(t, `extendedTextMessage { text: "nice" contextInfo { stanzaID: "A" remoteJID: "status@broadcast" quotedMessage { imageMessage { caption: "my trip" } } } }`)
	if c := msgpart.From(reply.Extra); c.About == nil || *c.About != (msgpart.Quote{Of: msgpart.OfStory, Text: "my trip"}) || reply.Content.Body != "nice" {
		t.Fatalf("status reply: %+v %q", c.About, reply.Content.Body)
	}
	spoiler := convert(t, `spoilerMessage { message { conversation: "he dies" } }`)
	if spoiler.Content.FormattedBody != "<span data-mx-spoiler>he dies</span>" {
		t.Fatalf("spoiler: %q", spoiler.Content.FormattedBody)
	}
	story := convert(t, `groupStatusMessageV2 { message { conversation: "hi all" } }`)
	if c := msgpart.From(story.Extra); c.Kind != msgpart.Story || story.Content.Body != "hi all" {
		t.Fatalf("group status: %q %q", c.Kind, story.Content.Body)
	}
}

// A stored row with real words, or without the raw data, is never made worse.
func TestNamedLeavesWordsAlone(t *testing.T) {
	if _, _, ok := Named("You sent 5 EUR", "AAAA"); ok {
		t.Fatal("replaced real words")
	}
	for _, data := range []string{"", "%%", "AAAA"} {
		if words, c, ok := Named(unnamed, data); !ok || words != "" || c.Kind != msgpart.Unknown {
			t.Fatalf("%q: %v %q %q", data, ok, c.Kind, words)
		}
	}
}

// thumb is a small PNG as prototext, 2 wide and 3 high.
func thumb(t *testing.T) string {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewGray(image.Rect(0, 0, 2, 3))); err != nil {
		t.Fatal(err)
	}
	var text strings.Builder
	for _, c := range b.Bytes() {
		fmt.Fprintf(&text, "\\%03o", c)
	}
	return `"` + text.String() + `"`
}

// A card has its picture, with its words as the caption; a picture that cannot be had leaves the words.
func TestCardPictures(t *testing.T) {
	small := thumb(t)
	for _, tc := range []struct{ name, msg, url, words string }{
		{"product", `productMessage { product { title: "Mug" productImage { directPath: "/v/x" mimetype: "image/jpeg" fileSHA256: "a" fileEncSHA256: "b" mediaKey: "c" } } }`, "mxc://test/direct", "Mug"},
		{"product without its file", `productMessage { product { title: "Mug" productImage { mimetype: "image/jpeg" } } }`, "", "Mug"},
		{"event", `eventInviteMessage { eventTitle: "Launch" JPEGThumbnail: ` + small + ` }`, "mxc://test/file", "Launch"},
		{"bill", `invoiceMessage { note: "Order 7" attachmentJPEGThumbnail: ` + small + ` }`, "mxc://test/file", "Order 7"},
		{"channel admin", `newsletterAdminInviteMessage { newsletterName: "News" inviteExpiration: 1798135200 JPEGThumbnail: ` + small + ` }`, "mxc://test/file", "News"},
		{"not a picture", `eventInviteMessage { eventTitle: "Launch" JPEGThumbnail: "<html>" }`, "", "Launch"},
	} {
		mc := New(testBridge(t))
		mc.DirectMedia = true
		part := convertWith(t, mc, tc.msg).Parts[0]
		words := part.Content.Body
		if tc.url != "" {
			words = part.Content.GetCaption()
		}
		if string(part.Content.URL) != tc.url || (part.Content.MsgType == event.MsgImage) != (tc.url != "") || words != tc.words {
			t.Errorf("%s: %+v", tc.name, part.Content)
		}
		if tc.name == "product" && len(part.DBMetadata.(*waid.MessageMetadata).DirectMediaMeta) == 0 {
			t.Error("the product's picture cannot be fetched")
		}
		if tc.name == "channel admin" && msgpart.From(part.Extra).At.Unix() != 1798135200 {
			t.Error("the invitation has no end")
		}
	}
}

// The small picture of a status that a message answers, never of one to be seen once.
func TestStatusPicture(t *testing.T) {
	for once, want := range map[string]bool{"": true, "viewOnce: true": false} {
		part := convert(t, `extendedTextMessage { text: "nice" contextInfo { stanzaID: "A" remoteJID: "status@broadcast" quotedMessage { imageMessage { `+once+` JPEGThumbnail: `+thumb(t)+` } } } }`)
		about := msgpart.From(part.Extra).About
		if (about.Picture != nil) != want || want && *about.Picture != (msgpart.Picture{URL: "mxc://test/file", Width: 2, Height: 3}) {
			t.Errorf("%q: %+v", once, about.Picture)
		}
	}
}

func TestPackFile(t *testing.T) {
	var b bytes.Buffer
	pack := zip.NewWriter(&b)
	for name, size := range map[string]int{"icon.png": maxPicture + 1, "1.webp": 3, "2.webp": 3, "3.webp": 3, "4.webp": 3, "5.webp": 3, "6.webp": 3, "7.webp": 3, "8.webp": 3, "9.webp": 3} {
		f, _ := pack.Create(name)
		_, _ = f.Write(make([]byte, size))
	}
	_ = pack.Close()
	stickers := make([]string, 9)
	for i := range stickers {
		stickers[i] = fmt.Sprintf("%d.webp", i+1)
	}
	for _, tc := range []struct {
		names      []string
		most, want int
	}{{[]string{"", "icon.png", "../1.webp", "1.webp"}, 1, 1}, {stickers, maxStickers, maxStickers}, {[]string{"icon.png", "x"}, 1, 0}} {
		if got := filesOf(bytes.NewReader(b.Bytes()), int64(b.Len()), tc.names, tc.most); len(got) != tc.want || tc.want > 0 && len(got[0]) != 3 {
			t.Fatalf("%v: %d files", tc.names, len(got))
		}
	}
	if filesOf(strings.NewReader("no zip"), 6, []string{"1.webp"}, 1) != nil {
		t.Fatal("made up a sticker")
	}
	file, err := os.Create(filepath.Join(t.TempDir(), "pack"))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if _, err = io.Copy(&smallFile{File: file, left: 100_000}, io.LimitReader(rand.Reader, 1<<30)); err == nil {
		t.Fatal("took a file of any size")
	}
	if info, _ := file.Stat(); info.Size() > 100_000 {
		t.Fatalf("kept %d bytes", info.Size())
	}
}

// A picture of a poll's option or of an event answers its poll or event; which option it is of is not guessed.
func TestAssociatedPictures(t *testing.T) {
	br := testBridge(t)
	ctx := context.Background()
	key := networkid.PortalKey{ID: "1@lid"}
	parent := waid.MakeMessageID(types.NewJID("1", types.HiddenUserServer), types.NewJID("1", types.HiddenUserServer), "P")
	for _, err := range []error{br.DB.Upgrade(ctx), br.DB.Ghost.Insert(ctx, &database.Ghost{ID: "1"}),
		br.DB.Portal.Insert(ctx, &database.Portal{PortalKey: key, MXID: "!chat", Metadata: &waid.PortalMetadata{}}),
		br.DB.Message.Insert(ctx, &database.Message{ID: parent, MXID: "$poll", Room: key, SenderID: "1", Metadata: &waid.MessageMetadata{}})} {
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, association := range []string{"MEDIA_POLL messageIndex: 1", "EVENT_COVER_IMAGE"} {
		mc := New(br)
		mc.DirectMedia = true
		cm := convertWith(t, mc, `messageContextInfo { messageAssociation { parentMessageKey { ID: "P" fromMe: true remoteJID: "1@lid" } associationType: `+association+` } }
			associatedChildMessage { message { imageMessage { directPath: "/v/x" mimetype: "image/jpeg" fileSHA256: "a" fileEncSHA256: "b" } } }`)
		if cm.ReplyTo == nil || cm.ReplyTo.MessageID != parent || cm.Parts[0].Content.GetCaption() != "" || cm.Parts[0].Content.URL == "" {
			t.Errorf("%s: %+v %+v", association, cm.ReplyTo, cm.Parts[0].Content)
		}
	}
}

type fakeNetwork struct{ bridgev2.NetworkConnector }

func (fakeNetwork) Init(*bridgev2.Bridge) {}
func (fakeNetwork) GetDBMetaTypes() database.MetaTypes {
	return database.MetaTypes{Message: func() any { return &waid.MessageMetadata{} }, Portal: func() any { return &waid.PortalMetadata{} }}
}

func testBridge(t *testing.T) *bridgev2.Bridge {
	t.Helper()
	db, err := dbutil.NewWithDialect("file:"+filepath.Join(t.TempDir(), "wa.db")+"?_txlock=immediate", "sqlite3-fk-wal")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return bridgev2.NewBridge("wa", db, zerolog.Nop(), nil, uploads{}, fakeNetwork{}, func(*bridgev2.Bridge) bridgev2.CommandProcessor { return nil })
}

// When an event ends and how a call will be is said when the message says it, also of a stored one.
func TestEndAndCall(t *testing.T) {
	for text, want := range map[string]msgpart.Content{
		`eventMessage { name: "Launch" startTime: 1798135200 endTime: 1798142400 }`:                              {Kind: msgpart.Event, End: time.Unix(1798142400, 0)},
		`eventMessage { name: "Launch" startTime: 1798135200 }`:                                                  {Kind: msgpart.Event},
		`eventInviteMessage { eventTitle: "Launch" startTime: 1798135200 endTime: 1798142400 }`:                  {Kind: msgpart.Event, End: time.Unix(1798142400, 0)},
		`eventMessage { name: "Weekly" isScheduleCall: true startTime: 1798135200 endTime: 1798142400 }`:         {Kind: msgpart.CallScheduled, End: time.Unix(1798142400, 0)},
		`scheduledCallCreationMessage { title: "Weekly" scheduledTimestampMS: 1798135200000 callType: VIDEO }`:   {Kind: msgpart.CallScheduled, Call: msgpart.CallVideo},
		`scheduledCallCreationMessage { title: "Weekly" scheduledTimestampMS: 1798135200000 callType: VOICE }`:   {Kind: msgpart.CallScheduled, Call: msgpart.CallVoice},
		`scheduledCallCreationMessage { title: "Weekly" scheduledTimestampMS: 1798135200000 callType: UNKNOWN }`: {Kind: msgpart.CallScheduled},
	} {
		raw := &waE2E.Message{}
		_ = prototext.Unmarshal([]byte(text), raw)
		data, _ := proto.Marshal(raw)
		_, stored, _ := Named(unnamed, base64.StdEncoding.EncodeToString(data))
		for from, c := range map[string]msgpart.Content{"new": msgpart.From(convert(t, text).Extra), "stored": stored} {
			if c.Kind != want.Kind || !c.End.Equal(want.End) || c.Call != want.Call {
				t.Errorf("%s, %s: %+v", text, from, c)
			}
		}
	}
}

// The still that came with a video, but not of one that is covered or seen once.
func TestPoster(t *testing.T) {
	for more, want := range map[string]bool{"": true, "viewOnce: true": false, "contextInfo { isSpoiler: true }": false} {
		mc := New(testBridge(t))
		mc.DirectMedia = true
		part := convertWith(t, mc, `videoMessage { directPath: "/v/x" mimetype: "video/mp4" fileSHA256: "a" fileEncSHA256: "b" `+more+` JPEGThumbnail: `+thumb(t)+` }`).Parts[0]
		p := msgpart.From(part.Extra).Poster
		if (p != nil) != want || want && *p != (msgpart.Picture{URL: "mxc://test/file", Width: 2, Height: 3}) {
			t.Errorf("%q: %+v", more, p)
		}
	}
}

// media is WhatsApp's file server and one file on it, locked with the key of kind.
func media(t *testing.T, kind whatsmeow.MediaType, data []byte) (client *whatsmeow.Client, key, sum, encSum []byte, asked *string) {
	t.Helper()
	key, asked = bytes.Repeat([]byte{7}, 32), new(string)
	keys, _ := hkdf.Key(sha256.New, key, nil, string(kind), 112)
	block, _ := aes.NewCipher(keys[16:48])
	pad := 16 - len(data)%16
	locked := append(bytes.Clone(data), bytes.Repeat([]byte{byte(pad)}, pad)...)
	cipher.NewCBCEncrypter(block, keys[:16]).CryptBlocks(locked, locked)
	mac := hmac.New(sha256.New, keys[48:80])
	mac.Write(keys[:16])
	mac.Write(locked)
	locked = mac.Sum(locked)[:len(locked)+10]
	client = whatsmeow.NewClient(&store.Device{}, nil)
	client.SetMediaHTTPClient(&http.Client{Transport: roundTrip(func(r *http.Request) *http.Response {
		*asked = r.URL.Path + " " + r.URL.Query().Get("mms-type")
		return &http.Response{StatusCode: 200, Header: http.Header{}, ContentLength: int64(len(locked)), Body: io.NopCloser(bytes.NewReader(locked))}
	})})
	// Which servers there are, only WhatsApp says, and the library has no way to say it for it.
	servers := reflect.ValueOf(client).Elem().FieldByName("mediaConnCache")
	reflect.NewAt(servers.Type(), servers.Addr().UnsafePointer()).Elem().Set(reflect.ValueOf(&whatsmeow.MediaConn{FetchedAt: time.Now(), TTL: 3600, Hosts: []whatsmeow.MediaConnHost{{Hostname: "files.example"}}}))
	a, b := sha256.Sum256(data), sha256.Sum256(locked)
	return client, key, a[:], b[:], asked
}

type roundTrip func(*http.Request) *http.Response

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r), nil }

// A song without a page has its cover, a pack some of its stickers. A file that is not what the message says gives none.
func TestFetchedPictures(t *testing.T) {
	var picture, zipped bytes.Buffer
	_ = png.Encode(&picture, image.NewGray(image.Rect(0, 0, 2, 3)))
	pack := zip.NewWriter(&zipped)
	var stickers []*waE2E.StickerPackMessage_Sticker
	for i := range 8 {
		name := fmt.Sprintf("%d.png", i)
		f, _ := pack.Create(name)
		_, _ = f.Write(picture.Bytes())
		stickers = append(stickers, &waE2E.StickerPackMessage_Sticker{FileName: &name, IsLottie: proto.Bool(i == 0)})
	}
	_ = pack.Close()
	for _, tc := range []struct {
		name  string
		kind  whatsmeow.MediaType
		data  []byte
		page  string
		wrong bool
		asked string
		want  int
	}{
		{"song", artwork, picture.Bytes(), "", false, "/v/x music-artwork", 1},
		{"song with a page", artwork, picture.Bytes(), "https://song.example/1", false, "", 0},
		{"song with another key", whatsmeow.MediaImage, picture.Bytes(), "", false, "/v/x music-artwork", 0},
		{"song with another file", artwork, picture.Bytes(), "", true, "/v/x music-artwork", 0},
		{"pack", whatsmeow.MediaStickerPack, zipped.Bytes(), "", false, "/v/x sticker-pack", maxStickers},
	} {
		client, key, sum, encSum, asked := media(t, tc.kind, tc.data)
		if tc.wrong {
			sum = make([]byte, 32)
		}
		path := proto.String("/v/x?a=1")
		msg := &waE2E.Message{MusicMessage: &waE2E.MusicMessage{SongUri: &tc.page, EmbeddedMusic: &waE2E.EmbeddedMusic{Title: proto.String("Cats"), ArtworkDirectPath: path, ArtworkMediaKey: key, ArtworkSHA256: sum, ArtworkEncSHA256: encSum}}}
		if tc.name == "pack" {
			msg = &waE2E.Message{StickerPackMessage: &waE2E.StickerPackMessage{Name: proto.String("Cats"), Stickers: stickers, DirectPath: path, MediaKey: key, FileSHA256: sum, FileEncSHA256: encSum, FileLength: proto.Uint64(uint64(len(tc.data)))}}
		}
		part := convertMessage(New(&bridgev2.Bridge{Config: &bridgeconfig.BridgeConfig{}}), client, types.NewJID("1", types.HiddenUserServer), msg).Parts[0]
		pictures := msgpart.From(part.Extra).Pictures
		if len(pictures) != tc.want || *asked != tc.asked || !strings.HasPrefix(part.Content.Body, "Cats") || part.Content.MsgType != event.MsgText {
			t.Errorf("%s: %d pictures, asked %q: %+v", tc.name, len(pictures), *asked, part.Content)
		} else if tc.want > 0 && pictures[0] != (msgpart.Picture{URL: "mxc://test/file", Width: 2, Height: 3}) {
			t.Errorf("%s: %+v", tc.name, pictures[0])
		}
	}
}

package connector

// Hachi tests (bridged/third_party/README.md): what a Telegram message is told to the page as.

import (
	"context"
	"crypto/sha256"
	"errors"
	"slices"
	"testing"

	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/bridgeconfig"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/bridgev2/simplevent"
	"maunium.net/go/mautrix/event"

	"go.mau.fi/mautrix-telegram/pkg/gotd/bin"
	"go.mau.fi/mautrix-telegram/pkg/gotd/telegram"
	"go.mau.fi/mautrix-telegram/pkg/gotd/tg"

	"github.com/hachi-hq/hachi-inbox/bridged/msgpart"
	"github.com/hachi-hq/hachi-inbox/bridged/third_party/mautrix-telegram/pkg/connector/emojis"
	"github.com/hachi-hq/hachi-inbox/bridged/third_party/mautrix-telegram/pkg/connector/ids"
	"github.com/hachi-hq/hachi-inbox/bridged/third_party/mautrix-telegram/pkg/connector/telegramfmt"
)

// facts runs addFacts on a message whose converter gave content (nil: the line for a kind it does not know).
func facts(msg *tg.Message, content *event.MessageEventContent) (*bridgev2.ConvertedMessagePart, string) {
	if content == nil {
		content = &event.MessageEventContent{MsgType: event.MsgNotice, Body: "X are not yet supported. Open Telegram to view."}
	}
	tc := &TelegramClient{telegramFmtParams: &telegramfmt.FormatParams{}}
	cm := &bridgev2.ConvertedMessage{Parts: []*bridgev2.ConvertedMessagePart{{Type: event.EventMessage, Content: content}}}
	hasher := sha256.New()
	tc.addFacts(context.Background(), nil, nil, cm, msg, hasher)
	return cm.Parts[0], string(hasher.Sum(nil))
}

func words(s string) tg.TextWithEntities { return tg.TextWithEntities{Text: s} }

func TestFacts(t *testing.T) {
	once := &tg.MessageMediaPhoto{}
	once.SetTTLSeconds(telegramViewOnceTTL)
	onceVoice := &tg.MessageMediaDocument{Voice: true}
	onceVoice.SetTTLSeconds(telegramViewOnceTTL)
	months := &tg.MessageMediaGiveaway{Quantity: 5, UntilDate: 1798135200}
	months.SetMonths(3)
	for _, tc := range []struct {
		name  string
		msg   tg.Message
		given *event.MessageEventContent
		kind  msgpart.Kind
		body  string
	}{
		{"text", tg.Message{Message: "hello"}, &event.MessageEventContent{MsgType: event.MsgText, Body: "hello"}, "", "hello"},
		{"checklist", tg.Message{Media: &tg.MessageMediaToDo{Todo: tg.TodoList{Title: words("Trip"), List: []tg.TodoItem{{ID: 1, Title: words("Tickets")}, {ID: 2, Title: words("Hotel")}}}, Completions: []tg.TodoCompletion{{ID: 1}}}}, nil, msgpart.Checklist, "Trip\n[x] Tickets\n[ ] Hotel"},
		{"poll", tg.Message{Media: &tg.MessageMediaPoll{Poll: tg.Poll{Question: words("Lunch?"), Answers: []tg.PollAnswerClass{&tg.PollAnswer{Text: words("Pizza")}}}}}, &event.MessageEventContent{MsgType: event.MsgText, Body: "Poll: Lunch?"}, msgpart.Poll, "Lunch?\n- Pizza"},
		{"bill", tg.Message{Media: &tg.MessageMediaInvoice{Title: "Shoes", Description: "Size 42", TotalAmount: 12950, Currency: "EUR"}}, nil, msgpart.Invoice, "Shoes\nSize 42\n129.50 EUR"},
		{"bill in yen", tg.Message{Media: &tg.MessageMediaInvoice{Title: "Shoes", TotalAmount: 900, Currency: "JPY"}}, nil, msgpart.Invoice, "Shoes\n900 JPY"},
		{"giveaway", tg.Message{Media: months}, nil, msgpart.Giveaway, "Telegram Premium\n× 5"},
		{"giveaway over", tg.Message{Media: &tg.MessageMediaGiveawayResults{WinnersCount: 4, Stars: 500, UntilDate: 1798135200}}, nil, msgpart.GiveawayResult, "⭐ 500\n🏆 4"},
		{"paid media", tg.Message{Message: "more inside", Media: &tg.MessageMediaPaidMedia{StarsAmount: 50}}, nil, msgpart.PaidMedia, "more inside\n⭐ 50"},
		{"paid media, three of them", tg.Message{Media: &tg.MessageMediaPaidMedia{StarsAmount: 50, ExtendedMedia: []tg.MessageExtendedMediaClass{&tg.MessageExtendedMediaPreview{}, &tg.MessageExtendedMediaPreview{}, &tg.MessageExtendedMediaPreview{}}}}, nil, msgpart.PaidMedia, "⭐ 50\n× 3"},
		{"story gone", tg.Message{Media: &tg.MessageMediaStory{Story: &tg.StoryItemDeleted{}}}, nil, msgpart.StoryExpired, ""},
		{"live", tg.Message{Media: &tg.MessageMediaVideoStream{}}, nil, msgpart.Live, ""},
		{"contact", tg.Message{Media: &tg.MessageMediaContact{FirstName: "Ada", PhoneNumber: "15550100"}}, &event.MessageEventContent{MsgType: event.MsgText, Body: "Shared contact info for Ada: +15550100"}, msgpart.Contact, "Ada\n+15550100"},
		{"view once", tg.Message{Message: "look", Media: once}, nil, msgpart.ViewOnce, "look"},
		{"view once of one's own", tg.Message{Out: true, Media: once}, &event.MessageEventContent{MsgType: event.MsgImage, URL: "mxc://x/y"}, msgpart.ViewOnce, ""},
		{"view once voice", tg.Message{Media: onceVoice}, nil, msgpart.ViewOnceVoice, ""},
		{"failed picture", tg.Message{Message: "my cat", Media: &tg.MessageMediaPhoto{}}, nil, msgpart.MediaFailed, "my cat"},
		{"live place without a point", tg.Message{Media: &tg.MessageMediaGeoLive{}}, nil, msgpart.LiveLocation, ""},
		{"new kind", tg.Message{Media: &tg.MessageMediaUnsupported{}}, nil, msgpart.Unknown, ""},
		{"login code", tg.Message{PeerID: &tg.PeerUser{UserID: 777000}, Message: "Login code: 12345. Do not give it."}, &event.MessageEventContent{MsgType: event.MsgText, Body: "Login code: 12345. Do not give it."}, msgpart.LoginCode, "Login code: •••••. Do not give it."},
		{"a number from a person", tg.Message{PeerID: &tg.PeerUser{UserID: 5}, Message: "it is 12345"}, &event.MessageEventContent{MsgType: event.MsgText, Body: "it is 12345"}, "", "it is 12345"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			part, _ := facts(&tc.msg, tc.given)
			if c := msgpart.From(part.Extra); c.Kind != tc.kind || part.Content.Body != tc.body || part.Content.MsgType == event.MsgNotice || part.Content.URL != "" {
				t.Fatalf("%s %q %q", part.Content.MsgType, c.Kind, part.Content.Body)
			} else if (c.Kind == msgpart.Giveaway || c.Kind == msgpart.GiveawayResult) != (c.At.Unix() == 1798135200) {
				t.Fatalf("until %v", c.At)
			} else if (c.Kind == msgpart.Giveaway) != (c.Months == 3) {
				t.Fatalf("%d months", c.Months)
			}
		})
	}
}

func inline(b ...tg.KeyboardInlineButton) tg.ReplyMarkupClass {
	return &tg.ReplyInlineMarkup{Rows: []tg.KeyboardInlineButtonRow{{Buttons: b}}}
}

// Buttons are lines under the words, a link stays a link, and a changed button is a change of the message.
func TestButtons(t *testing.T) {
	text := func() *event.MessageEventContent {
		return &event.MessageEventContent{MsgType: event.MsgText, Body: "Pick"}
	}
	msg := &tg.Message{Message: "Pick", ReplyMarkup: inline(
		tg.KeyboardInlineButton{Text: "Shop <1>", Type: &tg.InlineButtonTypeURL{URL: "https://shop.example/?a=1&b=2"}},
		tg.KeyboardInlineButton{Text: "Bad", Type: &tg.InlineButtonTypeURL{URL: "javascript:x"}},
		tg.KeyboardInlineButton{Text: "Code", Type: &tg.InlineButtonTypeCopy{CopyText: "SAVE10"}},
	)}
	part, first := facts(msg, text())
	if want := "Pick\nShop <1>\nBad\nCode SAVE10"; part.Content.Body != want {
		t.Fatalf("%q", part.Content.Body)
	}
	if want := `Pick<br><span data-hachi="button" data-href="https://shop.example/?a=1&amp;b=2">Shop &lt;1&gt;</span><br><span data-hachi="button">Bad</span><br><span data-hachi="button">Code <code>SAVE10</code></span>`; part.Content.FormattedBody != want {
		t.Fatalf("%q", part.Content.FormattedBody)
	}
	msg.ReplyMarkup = inline(tg.KeyboardInlineButton{Text: "Closed", Type: &tg.InlineButtonTypeCallback{}})
	if _, second := facts(msg, text()); second == first {
		t.Fatal("an edit of the buttons alone would be dropped")
	}
	photo, _ := facts(msg, &event.MessageEventContent{MsgType: event.MsgImage, Body: "image.jpg"})
	if photo.Content.FileName != "image.jpg" || photo.Content.GetCaption() != "Closed" {
		t.Fatalf("under a picture: %q %q", photo.Content.FileName, photo.Content.Body)
	}
	msg.ReplyMarkup = &tg.ReplyKeyboardMarkup{Rows: []tg.KeyboardButtonRow{{Buttons: []tg.KeyboardButton{{Text: "Send my number", Type: &tg.ButtonTypeRequestPhone{}}, {Text: "Later", Type: &tg.ButtonTypeDefault{}}}}}}
	if asked, _ := facts(msg, text()); msgpart.From(asked.Extra).Kind != msgpart.PhoneRequest || asked.Content.FormattedBody != `Pick<br><span data-hachi="button">Send my number</span><br><span data-hachi="reply">Later</span>` {
		t.Fatalf("a keyboard: %+v", asked)
	}
}

func TestSongName(t *testing.T) {
	song := &tg.MessageMediaDocument{Document: &tg.Document{Attributes: []tg.DocumentAttributeClass{&tg.DocumentAttributeAudio{Performer: "Queen", Title: "Bohemian Rhapsody"}}}}
	for caption, given := range map[string]*event.MessageEventContent{
		"":          {MsgType: event.MsgAudio, Body: "track01.mp3"},
		"listen to": {MsgType: event.MsgAudio, Body: "listen to", FileName: "track01.mp3"},
	} {
		part, _ := facts(&tg.Message{Media: song}, given)
		if part.Content.GetFileName() != "Queen - Bohemian Rhapsody.mp3" || part.Content.GetCaption() != caption {
			t.Fatalf("%q %q", part.Content.FileName, part.Content.Body)
		}
	}
}

func TestServiceFacts(t *testing.T) {
	missed := &tg.PhoneCallDiscardReasonMissed{}
	for _, tc := range []struct {
		name   string
		out    bool
		action tg.MessageActionClass
		kind   msgpart.Kind
		body   string
	}{
		{"call", false, &tg.MessageActionPhoneCall{Duration: 303}, msgpart.Call, "5:03"},
		{"long video call", false, &tg.MessageActionPhoneCall{Video: true, Duration: 3723}, msgpart.VideoCall, "1:02:03"},
		{"missed", false, &tg.MessageActionPhoneCall{Reason: missed}, msgpart.CallMissed, ""},
		{"missed video", false, &tg.MessageActionPhoneCall{Video: true, Reason: missed}, msgpart.VideoCallMissed, ""},
		{"nobody took one's own call", true, &tg.MessageActionPhoneCall{Reason: missed}, msgpart.Call, ""},
		{"busy", false, &tg.MessageActionPhoneCall{Reason: &tg.PhoneCallDiscardReasonBusy{}}, msgpart.Call, ""},
		{"group call", false, &tg.MessageActionGroupCall{Duration: 60}, msgpart.GroupCall, "1:00"},
		{"payment", false, &tg.MessageActionPaymentSent{}, msgpart.Payment, ""},
		{"screenshot", false, &tg.MessageActionScreenshotTaken{}, msgpart.Screenshot, ""},
		{"joined", false, &tg.MessageActionContactSignUp{}, msgpart.JoinedApp, ""},
		{"gift", false, &tg.MessageActionGiftPremium{Message: words("For you")}, msgpart.Gift, "For you"},
	} {
		part := serviceFacts(&tg.MessageService{Out: tc.out, Action: tc.action})
		c := msgpart.From(part.Extra)
		if c.Kind != tc.kind || part.Content.Body != tc.body || (part.Content.MsgType == event.MsgNotice) != tc.kind.System() {
			t.Errorf("%s: %s %+v %q", tc.name, part.Content.MsgType, c, part.Content.Body)
		}
	}
	if serviceFacts(&tg.MessageService{Action: &tg.MessageActionChatEditTitle{}}) != nil {
		t.Error("a new title was taken")
	}
	for _, look := range []tg.MessageActionClass{&tg.MessageActionSetChatTheme{}, &tg.MessageActionSetChatWallPaper{}} {
		if done, err := new(TelegramClient).queueServiceFacts(&tg.MessageService{Action: look}, simplevent.EventMeta{}); !done || err != nil {
			t.Errorf("%T: %v %v", look, done, err)
		}
	}
}

type fakeAPI func(asked []int64) ([]tg.DocumentClass, error)

func (f fakeAPI) Invoke(_ context.Context, in bin.Encoder, out bin.Decoder) error {
	docs, err := f(in.(*tg.MessagesGetCustomEmojiDocumentsRequest).DocumentID)
	out.(*tg.DocumentClassVector).Elems = docs
	return err
}

// A custom emoji is a plain one, asked for once; when Telegram does not say which, the reaction is still there.
func TestPlainEmojis(t *testing.T) {
	var asked [][]int64
	fail := true
	api := tg.NewClient(fakeAPI(func(ids []int64) ([]tg.DocumentClass, error) {
		asked = append(asked, slices.Clone(ids))
		if fail {
			return nil, errors.New("flood")
		}
		return []tg.DocumentClass{&tg.Document{ID: 7, Attributes: []tg.DocumentAttributeClass{&tg.DocumentAttributeCustomEmoji{Alt: "🔥"}}}}, nil
	}))
	emoji := func(m map[string]emojis.EmojiInfo, id int64) string {
		return m[string(ids.MakeEmojiIDFromDocumentID(id))].Emoji
	}
	run := func(want ...string) {
		t.Helper()
		got := map[string]emojis.EmojiInfo{}
		for k, v := range plainEmojis(context.Background(), api, []int64{7, 8}) {
			got[string(k)] = v
		}
		if emoji(got, 7) != want[0] || emoji(got, 8) != want[1] {
			t.Fatalf("%+v", got)
		}
	}
	run(noEmoji, noEmoji)
	fail = false
	run("🔥", noEmoji)
	run("🔥", noEmoji)
	if last := asked[len(asked)-1]; len(last) != 1 || last[0] != 8 {
		t.Fatalf("asked again for a known one: %v", asked)
	}
}

// The converter itself gives the facts, in place of its English line.
func TestConvertToMatrixSaysFacts(t *testing.T) {
	tc := &TelegramClient{client: &telegram.Client{}, main: &TelegramConnector{}, telegramFmtParams: &telegramfmt.FormatParams{}}
	portal := &bridgev2.Portal{Portal: &database.Portal{PortalKey: networkid.PortalKey{ID: "user:5"}, Metadata: &PortalMetadata{}}}
	cm, err := tc.convertToMatrix(context.Background(), portal, nil, &tg.Message{Media: &tg.MessageMediaPaidMedia{}})
	if err != nil {
		t.Fatal(err)
	}
	if part := cm.Parts[0]; msgpart.From(part.Extra).Kind != msgpart.PaidMedia || part.Content.Body != "" || part.DBMetadata == nil {
		t.Fatalf("%+v", part)
	}
}

// A live place says until when it is shared, unless that is for good. A stop is a change of the message.
func TestLivePlaceEnds(t *testing.T) {
	seen := map[string]bool{}
	for period, end := range map[int]int64{900: 1900, 60: 1060, foreverPeriod: 0} {
		part, hash := facts(&tg.Message{Date: 1000, Media: &tg.MessageMediaGeoLive{Period: period}}, &event.MessageEventContent{MsgType: event.MsgText, Body: "Live Location"})
		if c := msgpart.From(part.Extra); c.Kind != msgpart.LiveLocation || c.At.IsZero() != (end == 0) || end != 0 && c.At.Unix() != end || seen[hash] {
			t.Errorf("%d s: %+v", period, c)
		}
		seen[hash] = true
	}
}

// A live place that moved is a change of the message.
func TestMovedPlace(t *testing.T) {
	tc := &TelegramClient{}
	at := func(lat float64) string {
		msg := &tg.Message{}
		msg.SetMedia(&tg.MessageMediaGeoLive{Geo: &tg.GeoPoint{Lat: lat, Long: 2}})
		_, _, hash := tc.mediaToMatrix(context.Background(), nil, nil, msg)
		return string(hash)
	}
	if at(1) == at(1.5) || at(1) != at(1) {
		t.Fatalf("%q %q", at(1), at(1.5))
	}
}

func TestPaidReaction(t *testing.T) {
	if id, emoji, err := computeEmojiAndID(&tg.ReactionPaid{}, nil); err != nil || emoji != "⭐" || id == "" {
		t.Fatalf("%q %q %v", id, emoji, err)
	}
}

// The first topic of a group has the group's name, without an English word before it.
func TestGeneralTopicName(t *testing.T) {
	info, _, err := hachiClient().wrapChatInfo("channel:7", &tg.Channel{ID: 7, Title: "Hikers", Forum: true, Broadcast: true, Photo: &tg.ChatPhotoEmpty{}})
	if err != nil || *info.Name != "Hikers" {
		t.Fatalf("%v %v", info, err)
	}
}

func TestAdWords(t *testing.T) {
	content := &event.MessageEventContent{Body: "Now <b>", Format: event.FormatHTML, FormattedBody: "Now &lt;b&gt;"}
	adWords(content, tg.SponsoredMessage{Title: "Ship", ButtonText: "More", URL: "https://ad.example/x"})
	if content.Body != "Ship\nNow <b>\nMore" || content.FormattedBody != `<strong>Ship</strong><br>Now &lt;b&gt;<br><a href="https://ad.example/x">More</a>` {
		t.Fatalf("%q %q", content.Body, content.FormattedBody)
	}
}

func hachiClient() *TelegramClient {
	main := &TelegramConnector{Bridge: &bridgev2.Bridge{Config: &bridgeconfig.BridgeConfig{}}}
	return &TelegramClient{main: main, metadata: &UserLoginMetadata{}, telegramUserID: 1, userLogin: &bridgev2.UserLogin{UserLogin: &database.UserLogin{ID: "1"}}}
}

func TestArchiveIsFollowed(t *testing.T) {
	for folder, want := range map[int]event.RoomTag{1: event.RoomTagLowPriority, 0: ""} {
		change := hachiClient().folderChange(tg.FolderPeer{Peer: &tg.PeerUser{UserID: 5}, FolderID: folder})
		if got := *change.ChatInfoChange.ChatInfo.UserLocal.Tag; got != want || change.PortalKey.ID != "user:5" {
			t.Errorf("folder %d: %q in %s", folder, got, change.PortalKey.ID)
		}
	}
}

func TestDeletedAccountIsReadOnly(t *testing.T) {
	for _, deleted := range []bool{false, true} {
		info, err := hachiClient().getDMChatInfo(5, deleted)
		if err != nil || (*info.Members.PowerLevels.EventsDefault > 0) != deleted {
			t.Fatalf("%v: %+v %v", deleted, info, err)
		}
	}
}

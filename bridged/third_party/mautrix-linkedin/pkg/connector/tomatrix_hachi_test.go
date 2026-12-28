package connector

// Hachi tests (bridged/third_party/README.md, task #602): what LinkedIn sent is what the page is told, and one bad part
// costs only itself.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"go.mau.fi/util/dbutil"
	_ "go.mau.fi/util/dbutil/litestream"
	"go.mau.fi/util/jsontime"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"

	"github.com/hachi-hq/hachi-inbox/bridged/msgpart"
	"go.mau.fi/mautrix-linkedin/pkg/linkedingo"
)

// uploads is an intent that takes any file.
type uploads struct{ bridgev2.MatrixAPI }

func (uploads) UploadMediaStream(_ context.Context, _ id.RoomID, _ int64, _ bool, cb bridgev2.FileStreamCallback) (id.ContentURIString, *event.EncryptedFileInfo, error) {
	_, err := cb(io.Discard)
	return "mxc://test/file", nil, err
}

func hachiClient() *LinkedInClient {
	return &LinkedInClient{
		main:                  &LinkedInConnector{},
		client:                linkedingo.NewClient(context.Background(), linkedingo.NewURN("me"), linkedingo.NewEmptyStringCookieJar(), "", "", "", linkedingo.Handlers{}),
		conversationReadState: map[linkedingo.URN]ConversationReadState{},
	}
}

func hachiMessage(t *testing.T, raw string) (msg linkedingo.Message) {
	t.Helper()
	if err := json.Unmarshal([]byte(raw), &msg); err != nil {
		t.Fatal(err)
	}
	return msg
}

var chipRegex = regexp.MustCompile(`<span data-hachi="button"(?: data-href="([^"]*)")?>([^<]*)</span>`)

// said is one line per part: type, kind, time, about, text, buttons.
func said(cm *bridgev2.ConvertedMessage) string {
	var out []string
	for _, part := range cm.Parts {
		c := msgpart.From(part.Extra)
		line := strings.TrimPrefix(string(part.Content.MsgType), "m.") + "/" + string(c.Kind)
		if !c.At.IsZero() {
			line += "@" + c.At.Format("2006-01-02")
		}
		if c.About != nil {
			line += fmt.Sprintf(" [%s %s: %s]", c.About.Of, c.About.Name, c.About.Text)
		}
		line += " " + part.Content.Body
		for _, chip := range chipRegex.FindAllStringSubmatch(part.Content.FormattedBody, -1) {
			line += fmt.Sprintf(" (%s %s)", chip[2], chip[1])
		}
		out = append(out, line)
	}
	return strings.Join(out, " | ")
}

func TestHachiEveryLinkedInMessageIsShown(t *testing.T) {
	files := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "gone") {
			w.WriteHeader(http.StatusForbidden)
		}
		w.Header().Set("Content-Type", "image/jpeg")
	}))
	defer files.Close()
	pic := func(name string) string {
		return `{"vectorImage":{"rootUrl":"` + files.URL + `/","artifacts":[{"height":1,"fileIdentifyingUrlPathSegment":"` + name + `"}]}}`
	}
	host := func(urn string) string { return `{"hostUrnData":{"type":"X","hostUrn":"` + urn + `"}}` }
	for _, c := range []struct{ name, body, render, format, want string }{
		{"words", "hi", "", "", "text/ hi"},
		{"picture with words", "look", pic("a"), "", "image/ look"},
		{"picture gone", "look", pic("gone"), "", "text/ look | text/media_failed "},
		{"one of three gone", "look", pic("a") + "," + pic("gone") + "," + pic("b"), "", "text/ look | image/ image | text/media_failed  | image/ image"},
		{"job", "", host("urn:li:fsd_jobPosting:41"), "", "text/job https://www.linkedin.com/jobs/view/41"},
		{"job with words", "for you", host("urn:li:fsd_jobPosting:41"), "", "text/job for you\nhttps://www.linkedin.com/jobs/view/41"},
		{"event", "", host("urn:li:fsd_professionalEvent:7"), "", "text/event https://www.linkedin.com/events/7"},
		{"unknown thing", "", host("urn:li:fsd_x:7"), "", "text/unknown "},
		{"unknown card", "", `{"_type":"t","file":null,"newThing":{"title":{"text":"A new thing"}}}`, "", "text/unknown "},
		{"a card that cannot be read", "hi", `{"file":{"byteSize":"many"}}`, "", "text/unknown hi"},
		{"away message", "On holiday", `{"awayMessage":{"text":"On holiday"}}`, "", "text/auto_reply On holiday"},
		{"away message, words in the card", "", `{"awayMessage":{"_type":"t","trackingId":"x","message":{"text":"On holiday"}}}`, "", "text/auto_reply On holiday"},
		{"company", "", host("urn:li:fsd_company:7"), "", "text/company https://www.linkedin.com/company/7"},
		{"ad with a banner", "Try it", `{"messageAdRenderContent":{"creativeUrn":"u","banner":` + pic("a") + `,"callToAction":{"text":"Learn more","landingUrl":"https://x.example/l"}}}`, "", "image/ad Try it\nLearn more (Learn more https://x.example/l)"},
		{"ad whose banner is gone", "Try it", `{"messageAdRenderContent":{"banner":` + pic("gone") + `}}`, "", "text/ad Try it"},
		{"ad with buttons", "Which one?", `{"conversationAdsMessageContent":{"options":[{"text":"Prices","url":"https://x.example/p"},{"text":"Demo"}]}}`, "", "text/ad Which one?\nPrices\nDemo (Prices https://x.example/p) (Demo )"},
		{"meeting", "", `{"videoMeeting":{"title":"Weekly","joinUrl":"https://x.example/j","startsAt":4102444800000}}`, "", "text/call_scheduled@2100-01-01 Weekly"},
		{"meeting that runs", "", `{"videoMeeting":{"joinUrl":"https://x.example/j","state":"IN_PROGRESS","startedAt":1766577600000}}`, "", "text/video_call_started https://x.example/j"},
		{"meeting with a written time", "", `{"videoMeeting":{"joinUrl":"https://x.example/j","startsAt":"2100-01-01T09:00:00Z"}}`, "", "text/call_scheduled@2100-01-01 https://x.example/j"},
		{"meeting that says nothing of when", "", `{"videoMeeting":{"joinUrl":"https://x.example/j"}}`, "", "text/call_scheduled https://x.example/j"},
		{"meeting without a time that can be read", "", `{"videoMeeting":{"state":"SCHEDULED"}}`, "", "text/call_scheduled "},
		{"nothing", "", "", "", "text/unknown "},
		{"system line", "Ana added Bo", "", "SYSTEM", "notice/ Ana added Bo"},
		{"reply", "yes", `{"repliedMessageContent":{"originalMessage":{"entityUrn":"urn:li:msg_message:1","body":{"text":"Lunch?"},"sender":{"participantType":{"member":{"firstName":{"text":"Ana"},"lastName":{"text":"Souza"}}}}}}}`, "", "text/ [message Ana Souza: Lunch?] yes"},
		{"forward", "", `{"forwardedMessageContent":{"forwardedBody":{"text":"News"},"originalSender":{"participantType":{"organization":{"name":{"text":"Acme"}}}}}}`, "", "text/ [forward Acme: ] News"},
		{"forward with words", "see", `{"forwardedMessageContent":{"forwardedBody":{"text":"News"}}}`, "", "text/ see | text/ [forward : ] News"},
	} {
		t.Run(c.name, func(t *testing.T) {
			msg := hachiMessage(t, `{"entityUrn":"urn:li:msg_message:9","body":{"text":`+string(must(json.Marshal(c.body)))+`},"messageBodyRenderFormat":"`+c.format+`","renderContent":[`+c.render+`]}`)
			cm, err := hachiClient().convertToMatrix(context.Background(), &bridgev2.Portal{Portal: &database.Portal{}}, uploads{}, msg)
			if err != nil {
				t.Fatal(err)
			}
			if got := said(cm); got != c.want {
				t.Errorf("got  %q\nwant %q", got, c.want)
			}
		})
	}
	_, err := hachiClient().convertToMatrix(context.Background(), &bridgev2.Portal{Portal: &database.Portal{}}, uploads{}, linkedingo.Message{MessageBodyRenderFormat: linkedingo.MessageBodyRenderFormatSystem})
	if !errors.Is(err, bridgev2.ErrIgnoringRemoteEvent) {
		t.Errorf("a system message without words: %v", err)
	}
}

// The banner's address runs out as any other, and the log has the names of a card's fields, not what they say.
func TestHachiACardIsReadAgain(t *testing.T) {
	msg := hachiMessage(t, `{"renderContent":[{"messageAdRenderContent":{"banner":{"rootUrl":"https://x.example/","artifacts":[{"height":1,"fileIdentifyingUrlPathSegment":"a"}]},"text":"secret"}}]}`)
	if meta, err := directMediaFromMessage(msg, "part_0"); err != nil || meta.URL != "https://x.example/a" {
		t.Errorf("%+v, %v", meta, err)
	}
	var card any
	if err := json.Unmarshal([]byte(msg.RenderContent[0].OtherRaw), &card); err != nil {
		t.Fatal(err)
	}
	if got, want := shapeOf(card), "{banner:{artifacts:[{fileIdentifyingUrlPathSegment:string height:float64}] rootUrl:string} text:string}"; got != want {
		t.Error(got)
	}
}

// Nobody can accept or decline an InMail here; the chat's own answers to it, and an empty list, ask nothing.
func TestHachiAnInMailIsAnsweredInLinkedIn(t *testing.T) {
	const actions = `"hostConversationActions":[{"type":"ACCEPT"}]`
	for _, c := range []struct {
		name, fields string
		want         msgpart.Kind
	}{
		{"on the message", `"sender":{"entityUrn":"urn:li:x:ana"},` + actions, msgpart.AnswerInApp},
		{"on the chat", `"sender":{"entityUrn":"urn:li:x:ana"},"subject":"A job","conversation":{` + actions + `}`, msgpart.AnswerInApp},
		{"later in the chat", `"sender":{"entityUrn":"urn:li:x:ana"},"conversation":{` + actions + `}`, ""},
		{"our own", `"sender":{"entityUrn":"urn:li:x:me"},` + actions, ""},
		{"nothing to answer", `"sender":{"entityUrn":"urn:li:x:ana"},"hostConversationActions":[]`, ""},
	} {
		l := hachiClient()
		l.userID = "me"
		cm, err := l.convertToMatrix(context.Background(), &bridgev2.Portal{Portal: &database.Portal{}}, uploads{}, hachiMessage(t, `{"body":{"text":"Hello"},`+c.fields+`}`))
		if err != nil {
			t.Fatal(err)
		}
		if got := msgpart.From(cm.Parts[0].Extra).Kind; got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// A shared profile shows the person if we know them, and never makes a new one.
func TestHachiAKnownPersonHasANameAndAPicture(t *testing.T) {
	ctx := context.Background()
	raw, err := dbutil.NewWithDialect("file:"+filepath.Join(t.TempDir(), "linkedin.db")+"?_txlock=immediate", "sqlite3-fk-wal")
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	l := hachiClient()
	br := bridgev2.NewBridge("li", raw, zerolog.Nop(), nil, ghosts{}, l.main, func(*bridgev2.Bridge) bridgev2.CommandProcessor { return nil })
	l.main.Bridge = br
	if err = br.DB.Upgrade(ctx); err != nil {
		t.Fatal(err)
	}
	if err = br.DB.Ghost.Insert(ctx, &database.Ghost{BridgeID: "li", ID: "AC", Name: "Ana", AvatarMXC: "mxc://test/ana"}); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]string{"AC": "Ana mxc://test/ana", "new": ""} {
		cm, err := l.convertToMatrix(ctx, &bridgev2.Portal{Portal: &database.Portal{}}, uploads{}, hachiMessage(t, `{"renderContent":[{"hostUrnData":{"type":"X","hostUrn":"urn:li:fsd_profile:`+id+`"}}]}`))
		if err != nil {
			t.Fatal(err)
		}
		if line := said(cm); line != "text/profile https://www.linkedin.com/in/"+id {
			t.Error(line)
		}
		got := ""
		for _, p := range cm.Parts[0].Content.BeeperLinkPreviews {
			got = p.Title + " " + string(p.ImageURL)
		}
		ghost, err := br.DB.Ghost.GetByID(ctx, networkid.UserID(id))
		if got != want || err != nil || (ghost != nil) != (want != "") {
			t.Errorf("%s: %q, want %q (%v, %v)", id, got, want, ghost, err)
		}
	}
}

// ghosts is a Matrix side that has a place for anybody.
type ghosts struct{ bridgev2.MatrixConnector }

func (ghosts) Init(*bridgev2.Bridge) {}

func (ghosts) BotIntent() bridgev2.MatrixAPI { return uploads{} }

func (ghosts) GhostIntent(networkid.UserID) bridgev2.MatrixAPI { return uploads{} }

func must[T any](v T, _ error) T { return v }

func TestHachiAnEditChangesOnlyTheWords(t *testing.T) {
	files := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.Header().Set("Content-Type", "image/jpeg") }))
	defer files.Close()
	pic := `{"vectorImage":{"rootUrl":"` + files.URL + `/","artifacts":[{"height":1,"fileIdentifyingUrlPathSegment":"a"}]}}`
	part := func(id networkid.PartID) *database.Message {
		return &database.Message{PartID: id, Metadata: &MessageMetadata{}}
	}
	for _, c := range []struct {
		name, body, render      string
		existing                []*database.Message
		modified, added, erased string
	}{
		{"two pictures", "new", pic + "," + pic, []*database.Message{part("part_0"), part(""), part("part_1")}, "new", "", ""},
		{"one picture, merged", "new", pic, []*database.Message{part("")}, "new", "", ""},
		{"words added to two pictures", "new", pic + "," + pic, []*database.Message{part("part_0"), part("part_1")}, "", "new", ""},
		{"words taken off two pictures", "", pic + "," + pic, []*database.Message{part(""), part("part_0"), part("part_1")}, "", "", "gone"},
	} {
		t.Run(c.name, func(t *testing.T) {
			msg := hachiMessage(t, `{"body":{"text":"`+c.body+`"},"renderContent":[`+c.render+`]}`)
			edit, err := hachiClient().convertEditToMatrix(context.Background(), &bridgev2.Portal{Portal: &database.Portal{}}, uploads{}, c.existing, msg)
			if err != nil {
				t.Fatal(err)
			}
			var modified, added, erased string
			for _, p := range edit.ModifiedParts {
				modified += p.Content.Body
				if p.Part.PartID != "" {
					t.Error("changed a picture")
				}
			}
			if edit.AddedParts != nil {
				added = edit.AddedParts.Parts[0].Content.Body
			}
			if len(edit.DeletedParts) == 1 && edit.DeletedParts[0].PartID == "" {
				erased = "gone"
			}
			if modified != c.modified || added != c.added || erased != c.erased {
				t.Errorf("modified %q added %q erased %q", modified, added, erased)
			}
		})
	}
}

// 620 messages missed, LinkedIn gives 100 at a time: all of them come, oldest first (P36).
func TestHachiCatchUpReachesTheLastKnownMessage(t *testing.T) {
	at := func(n int) jsontime.UnixMilli { return jsontime.UM(time.UnixMilli(int64(1_000_000 + n))) }
	page := func(end int) *messagePage { // the 100 messages before number end
		var p messagePage
		for n := max(end-100, 0); n < end; n++ {
			p.Elements = append(p.Elements, linkedingo.Message{DeliveredAt: at(n)})
		}
		if end > 100 {
			p.Metadata.PrevCursor = fmt.Sprint(end - 100)
		}
		return &p
	}
	requests := 0
	before := func(cursor string) (*messagePage, error) {
		requests++
		var end int
		_, _ = fmt.Sscan(cursor, &end)
		return page(end), nil
	}
	anchor := &database.Message{Timestamp: at(379).Time}
	first := page(1000)
	got, err := untilAnchor(context.Background(), first.Elements, bridgev2.FetchMessagesParams{Forward: true, AnchorMessage: anchor}, first.Metadata.PrevCursor, before)
	if err != nil || requests != 6 || !got[0].DeliveredAt.Equal(at(300).Time) || len(got) != 700 {
		t.Fatalf("%d requests, %d messages from %v, %v", requests, len(got), got[0].DeliveredAt, err)
	}
	requests = 0
	if got, _ = untilAnchor(context.Background(), first.Elements, bridgev2.FetchMessagesParams{Count: 100}, first.Metadata.PrevCursor, before); requests != 0 || len(got) != 100 {
		t.Fatalf("a first load asked %d more pages", requests)
	}
	if _, err = untilAnchor(context.Background(), first.Elements, bridgev2.FetchMessagesParams{Forward: true, AnchorMessage: anchor}, "x", func(string) (*messagePage, error) { return nil, io.EOF }); err == nil {
		t.Fatal("a failed page must not leave a hole in silence")
	}
}

func TestHachiUnreadHistoryIsLinkedInsCount(t *testing.T) {
	l := hachiClient()
	conv := func(raw string) {
		var c linkedingo.Conversation
		if err := json.Unmarshal([]byte(raw), &c); err != nil {
			t.Fatal(err)
		}
		l.conversationReadState[c.EntityURN] = ConversationReadState{Read: c.Read, UnreadCount: c.UnreadCount}
	}
	conv(`{"entityUrn":"urn:li:msg_conversation:(a,1)","read":false,"unreadCount":3}`)
	conv(`{"entityUrn":"urn:li:msg_conversation:(a,2)","read":true,"unreadCount":0}`)
	conv(`{"entityUrn":"urn:li:msg_conversation:(a,3)","read":false,"unreadCount":0}`)
	conv(`{"entityUrn":"urn:li:msg_conversation:(a,4)","read":false}`)
	for i, want := range []string{"3 false true", "0 false true", "0 true true", "0 false false", "0 false false"} {
		n, marked, ok := l.UnreadHistory(networkid.PortalID(fmt.Sprintf("urn:li:msg_conversation:(a,%d)", i+1)))
		if got := fmt.Sprint(n, marked, ok); got != want {
			t.Errorf("chat %d: %s, want %s", i+1, got, want)
		}
	}
}

func TestHachiAMessageThatMayHaveArrivedIsNotRefused(t *testing.T) {
	refused := &linkedingo.ResponseError{StatusCode: http.StatusTooManyRequests}
	for _, err := range []error{refused, fmt.Errorf("%w: %w", linkedingo.ErrMaybeSent, refused)} {
		st := wrapLinkedInError(err).(bridgev2.MessageStatus)
		if maybe := errors.Is(err, linkedingo.ErrMaybeSent); st.IsCertain == maybe || st.Status == event.MessageStatusFail {
			t.Errorf("%v: %+v", err, st)
		}
	}
}

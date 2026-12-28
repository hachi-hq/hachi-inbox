package connector

// Hachi tests (task #602): every X Chat event that stands in the chat is shown, live and out of the history alike,
// without a word of ours; a message no key opens says so, once X was asked for the key.

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"

	"github.com/hachi-hq/hachi-inbox/bridged/msgpart"
	"go.mau.fi/mautrix-twitter/pkg/twittermeow"
	"go.mau.fi/mautrix-twitter/pkg/twittermeow/cookies"
	"go.mau.fi/mautrix-twitter/pkg/twittermeow/crypto"
	"go.mau.fi/mautrix-twitter/pkg/twittermeow/data/payload"
	"go.mau.fi/mautrix-twitter/pkg/twittermeow/data/types"
)

type hachiMedia struct{ bridgev2.MatrixConnector }

func (hachiMedia) GenerateContentURI(context.Context, networkid.MediaID) (id.ContentURIString, error) {
	return "mxc://file", nil
}

// hachiKeys has the chat's key of version 1 only.
type hachiKeys struct{ *crypto.NoOpKeyStore }

func (hachiKeys) GetConversationKey(_ context.Context, _, version string) (*crypto.ConversationKey, error) {
	if version != "1" {
		return nil, crypto.ErrKeyNotFound
	}
	return &crypto.ConversationKey{KeyVersion: "1", Key: bytes.Repeat([]byte{7}, 32)}, nil
}

// hachiHistory is X with one page of history. keysKnown: it answers when asked for the chat's keys (it has none).
func hachiHistory(events []string, keysKnown bool) *twittermeow.Client {
	items := ""
	if keysKnown {
		items = fmt.Sprintf(`{"conversation_detail":{"conversation_id":%q}}`, hachiChat.ID)
	}
	raw, _ := json.Marshal(events)
	client := twittermeow.NewClient(cookies.NewCookies(map[string]string{}), hachiKeys{&crypto.NoOpKeyStore{}}, zerolog.Nop())
	client.HTTP = &http.Client{Transport: hachiPage{fmt.Sprintf(
		`{"data":{"get_conversation_page":{"encoded_message_events":%s,"has_more":false},"get_inbox_page_conversation_data":{"items":[%s]}}}`, raw, items)}}
	return client
}

// hachiEvent is an event as X sends it. raw: its detail; contents: the plain contents of its message.
func hachiEvent(t *testing.T, seqID, raw, contents string) *payload.MessageEvent {
	t.Helper()
	conv, sender, now := string(hachiChat.ID), hachiOther, fmt.Sprint(time.Now().UnixMilli())
	evt := &payload.MessageEvent{SequenceId: &seqID, MessageId: new("m-" + seqID), SenderId: &sender, ConversationId: &conv, CreatedAtMsec: &now, Detail: &payload.MessageEventDetail{}}
	if raw != "" {
		if err := json.Unmarshal([]byte(raw), evt.Detail); err != nil {
			t.Fatal(err)
		}
	}
	if contents != "" {
		holder := payload.MessageEntryHolder{Contents: &payload.MessageEntryContents{}}
		if err := json.Unmarshal([]byte(contents), holder.Contents); err != nil {
			t.Fatal(err)
		}
		if evt.Detail.MessageCreateEvent == nil {
			evt.Detail.MessageCreateEvent = &payload.MessageCreateEvent{}
		}
		var err error
		if evt.Detail.MessageCreateEvent.Contents, err = payload.Encode(&holder); err != nil {
			t.Fatal(err)
		}
	}
	return evt
}

func hachiEncoded(t *testing.T, evt *payload.MessageEvent) string {
	t.Helper()
	raw, err := payload.Encode(evt)
	if err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(raw)
}

var hachiChips = regexp.MustCompile(`<span data-hachi="(\w+)"(?: data-href="([^"]*)")?>([^<]*)</span>`)

// hachiSaid is one line per part: type, kind, about, text, file, card, chips; then what it answers and how long it stays.
func hachiSaid(cm *bridgev2.ConvertedMessage) string {
	if cm == nil {
		return ""
	}
	var out []string
	for _, part := range cm.Parts {
		c := msgpart.From(part.Extra)
		line := strings.TrimPrefix(string(part.Content.MsgType), "m.") + "/" + string(c.Kind)
		if c.About != nil {
			line += fmt.Sprintf(" [%s %s: %s]", c.About.Of, c.About.Name, c.About.Text)
		}
		line += " " + part.Content.Body
		if part.Content.URL != "" {
			line += " <" + string(part.Content.URL) + ">"
		}
		for _, p := range part.Content.BeeperLinkPreviews {
			line += fmt.Sprintf(" {%s; %s}", p.CanonicalURL, p.Title)
		}
		if n := strings.Count(part.Content.FormattedBody, "<a href="); n > 0 {
			line += fmt.Sprintf(" links:%d", n)
		}
		for _, chip := range hachiChips.FindAllStringSubmatch(part.Content.FormattedBody, -1) {
			line += fmt.Sprintf(" (%s %s %s)", chip[1], chip[3], chip[2])
		}
		if said, _, ok := strings.Cut(part.Content.FormattedBody, "</blockquote>"); ok {
			line += " quoted:" + said[strings.Index(said, "<blockquote>")+len("<blockquote>"):]
		}
		if action, ok := part.Extra["com.beeper.action_message"].(map[string]any); ok {
			line = fmt.Sprintf("timer:%v", action["timer"])
		}
		out = append(out, strings.ReplaceAll(line, "\n", "/"))
	}
	if cm.ReplyTo != nil {
		out = append(out, "to "+string(cm.ReplyTo.MessageID))
	}
	if cm.Disappear.Timer != 0 {
		out = append(out, "gone after "+cm.Disappear.Timer.String())
	}
	return strings.Join(out, " | ")
}

func TestHachiEveryXEventIsShown(t *testing.T) {
	hb := newHachiBridge(t, false, true)
	hb.conn.br, hb.conn.directMedia = hb.br, true
	hb.br.Matrix = hachiMedia{}
	message := func(fields string) string { return `{"message":{` + fields + `}}` }
	photo := func(url string) string {
		return `{"media":{"type":1,"filename":"a.jpg","attachment_id":"p","legacy_media_url_https":"` + url + `"}}`
	}
	for _, c := range []struct{ name, detail, contents, want string }{
		{"words", "", message(`"message_text":"hi"`), "text/ hi"},
		{"words that go", `{"messageCreateEvent":{"ttl_msec":300000}}`, message(`"message_text":"hi"`), "text/ hi | gone after 5m0s"},
		{"timer on", `{"conversationMetadataChangeEvent":{"conversation_metadata_change":{"message_duration_change":{"ttl_msec":86400000}}}}`, "", "timer:86400000"},
		{"timer off", `{"conversationMetadataChangeEvent":{"conversation_metadata_change":{"message_duration_remove":{}}}}`, "", "timer:0"},
		{"mute", `{"conversationMetadataChangeEvent":{"conversation_metadata_change":{"mute_conversation":{}}}}`, "", ""},
		{"call coming in", "", `{"av_call_started":{"is_audio_only":true}}`, "notice/call_started "},
		{"video call coming in", "", `{"av_call_started":{"is_audio_only":false}}`, "notice/video_call_started "},
		{"call over", "", `{"av_call_ended":{"duration_seconds":3725,"is_audio_only":false}}`, "notice/video_call 1:02:05"},
		{"missed call", "", `{"av_call_missed":{"is_audio_only":true}}`, "notice/call_missed "},
		{"missed video call", "", `{"av_call_missed":{"is_audio_only":false}}`, "notice/video_call_missed "},
		{"screenshot", "", `{"screen_capture_detected":{"type":1}}`, "notice/screenshot "},
		{"newer encryption", `{"messageCreateEvent":{"contents_encryption_version":9}}`, message(`"message_text":"hi"`), "text/unreadable "},
		{"bytes the key does not open", `{"messageCreateEvent":{"conversation_key_version":"1"}}`, message(`"message_text":"hi"`), "text/unreadable "},
		{"own settings", `{"messageCreateEvent":{"conversation_key_version":"2","side_effects":[{"set_nicknames":{}}]}}`, message(`"message_text":"x"`), ""},
		{"payment", "", message(`"attachments":[{"payment_receipt":{"receipt_token":"t"}}]`), "text/payment "},
		{"payment with words", "", message(`"message_text":"lunch","attachments":[{"payment_receipt":{"receipt_token":"t"}}]`), "text/payment lunch"},
		{"money", "", message(`"message_text":"lunch","attachments":[{"money":{"fallbackText":"Ana asks for $25.00"}}]`), "text/money lunch/Ana asks for $25.00"},
		{"answer of the AI", `{"grokResponseEvent":{"replying_to_message_sequence_id":"1600"}}`, "", "text/ai_reply  | to 1600"},
		{"search of the AI", `{"grokSearchResponseEvent":{"search_response_id":"s"}}`, "", "text/ai_reply "},
		{"answer of a bot", "", message(`"message_text":"Three walks","attachments":[{"bot_message":{"entry_id":"e","type":1}}]`), "text/ai_reply Three walks"},
		{"something X shows itself", "", message(`"attachments":[{"jetfuel":{"url":"https://x.com/i/jetfuel/1"}}]`), "text/unknown https://x.com/i/jetfuel/1 {https://x.com/i/jetfuel/1; }"},
		{"something new", "", message(`"attachments":[{}]`), "text/unknown "},
		{"something new with words", "", message(`"message_text":"look","attachments":[{}]`), "text/ look | text/unknown "},
		{"one of two files gone", "", message(`"message_text":"look","attachments":[` + photo("") + `,` + photo("https://pbs.twimg.com/b.jpg") + `]`), "text/media_failed  | image/ look <mxc://file>"},
		{"buttons", "", message(`"message_text":"Which?","ctas":[{"label":"Route","url":"https://x.example/a"},{"label":"Shop","url":"javascript:x"}]`), "text/ Which?/Route/Shop (button Route https://x.example/a) (button Shop )"},
		{"choices", "", message(`"message_text":"Which?","quick_reply":{"request":{"options":{"id":"q","options":[{"id":"1","label":"Move it","description":"to another day"},{"id":"2","label":"Cancel"}]}}}`), "text/ Which?/Move it/to another day/Cancel (reply Move it ) (reply Cancel )"},
		{"buttons only", "", message(`"ctas":[{"label":"Route","url":"https://x.example/a"}]`), "text/ Route (button Route https://x.example/a)"},
		{"reply", "", message(`"message_text":"yes","replying_to_preview":{"message_text":"Lunch?","sender_display_name":"Ana","replying_to_message_sequence_id":"1600"}`), "text/ [message Ana: Lunch?] yes | to 1600"},
		{"forward", "", message(`"forwarded_message":{"message_text":"News"}`), "text/ ↷ Forwarded//News"},
		{"forward with words", "", message(`"message_text":"see <this>","forwarded_message":{"message_text":"News & more"}`), "text/ ↷ Forwarded//News & more//see <this> quoted:News &amp; more"},
		{"forward of a post", "", message(`"forwarded_message":{"message_text":"News"},"attachments":[{"post":{"post_url":"https://x.com/a/status/1"}}]`), "text/ ↷ Forwarded//News/https://x.com/a/status/1 {https://x.com/a/status/1; }"},
		{"post", "", message(`"message_text":"wow","attachments":[{"post":{"post_url":"https://x.com/a/status/1"}}]`), "text/ wow/https://x.com/a/status/1 {https://x.com/a/status/1; }"},
	} {
		t.Run(c.name, func(t *testing.T) {
			evt := hachiEvent(t, "1870000000000000000", c.detail, c.contents)
			hb.tc.client = hachiHistory([]string{hachiEncoded(t, evt)}, true)
			page, err := hb.tc.fetchXChatPage(hb.ctx, hb.portal(hachiChat), string(hachiChat.ID), "0", 10, nil, false)
			if err != nil || len(page.unconvertedMessages) > 0 || page.decodeFailedCount > 0 {
				t.Fatalf("history: %+v, %v", page, err)
			}
			got := ""
			for _, msg := range page.messages {
				got += hachiSaid(msg.ConvertedMessage)
			}
			if got != c.want {
				t.Errorf("history: got  %s\nwant %s", got, c.want)
			}
			got = ""
			hb.tc.client.SetXChatEventHandler(func(ctx context.Context, evt types.TwitterEvent) bool {
				if msg, ok := evt.(*types.Message); ok {
					got += hachiSaid(hb.tc.convertToMatrix(ctx, hb.portal(hachiChat), nil, &msg.MessageData))
				}
				return true
			})
			if err = hb.tc.client.GetXChatProcessor().ProcessMessage(hb.ctx, &payload.Message{MessageEvent: evt}); err != nil {
				t.Fatal(err)
			}
			if got != c.want {
				t.Errorf("live: got  %s\nwant %s", got, c.want)
			}
		})
	}

	t.Run("a key X does not have", func(t *testing.T) {
		evt := hachiEvent(t, "1870000000000000000", `{"messageCreateEvent":{"conversation_key_version":"2"}}`, message(`"message_text":"hi"`))
		words := hachiEvent(t, "1870000000000000001", "", message(`"message_text":"hi"`))
		for _, known := range []bool{true, false} {
			hb.tc.client = hachiHistory([]string{hachiEncoded(t, evt), hachiEncoded(t, words)}, known)
			page, err := hb.tc.fetchXChatPage(hb.ctx, hb.portal(hachiChat), string(hachiChat.ID), "0", 10, nil, false)
			if err != nil {
				t.Fatal(err)
			}
			got := make([]string, len(page.messages))
			for i, msg := range page.messages {
				got[i] = hachiSaid(msg.ConvertedMessage)
			}
			want := []string{"text/unreadable ", "text/ hi"}
			if !known { // X did not answer: nothing is final
				want = want[1:]
			}
			if !slices.Equal(got, want) || len(page.unconvertedMessages) != 2-len(want) {
				t.Errorf("X answers %v: got %q, %d unconverted; want %q", known, got, len(page.unconvertedMessages), want)
			}
			// Live, the event waits for the catch-up, which reads the page above.
			hb.tc.client.SetXChatEventHandler(func(context.Context, types.TwitterEvent) bool { return true })
			if err = hb.tc.client.GetXChatProcessor().ProcessMessage(hb.ctx, &payload.Message{MessageEvent: evt}); err == nil {
				t.Error("live: want the event kept for the catch-up")
			}
		}
	})
}

// An answer names the choice it is only when its words are one choice's.
func TestHachiAnAnswerNamesItsChoice(t *testing.T) {
	var offered payload.QuickReplyOptionsRequest
	if err := json.Unmarshal([]byte(`{"id":"q","options":[{"id":"1","label":"Move it","metadata":"m"},{"id":"2","label":"Cancel"},{"id":"3","label":"Cancel"}]}`), &offered); err != nil {
		t.Fatal(err)
	}
	for words, want := range map[string]string{
		" Move it ": `{"response":{"options":{"request_id":"q","metadata":"m","selected_option_id":"1"}}}`, "Cancel": "null", "Move it please": "null",
	} {
		if got, _ := json.Marshal(answerTo(&offered, words)); string(got) != want {
			t.Errorf("%q: %s, want %s", words, got, want)
		}
	}
	if answerTo(nil, "") != nil {
		t.Error("a message without choices")
	}
	kept := &MessageMetadata{}
	kept.CopyFrom(&MessageMetadata{Choices: &offered})
	if kept.Choices == nil {
		t.Error("the choices are lost")
	}
}

func TestHachiAFileSaysItsSize(t *testing.T) {
	hb := newHachiBridge(t, false, true)
	hb.conn.br, hb.conn.directMedia = hb.br, true
	hb.br.Matrix = hachiMedia{}
	hb.tc.client = hachiHistory(nil, true)
	cm := hb.tc.convertToMatrix(hb.ctx, hb.portal(hachiChat), nil, &types.MessageData{Attachments: []*types.Attachment{
		{Photo: &types.AttachmentInfo{MediaURLHTTPS: "https://pbs.twimg.com/b.jpg", FilesizeBytes: 500 << 20}}}})
	if info := cm.Parts[0].Content.Info; info == nil || info.Size != 500<<20 {
		t.Errorf("%+v", info)
	}
}

func TestHachiATimerChangeIsTheChatsSetting(t *testing.T) {
	hb := newHachiBridge(t, false, true)
	portal := hb.portal(hachiChat)
	portal.MXID = "" // the room is not told here
	for _, c := range []struct {
		msg  types.MessageData
		want time.Duration
	}{
		{types.MessageData{Kind: msgpart.TimerOn, TTL: time.Hour}, time.Hour},
		{types.MessageData{Text: "hi", TTL: time.Minute}, time.Hour}, // one message's own lifetime
		{types.MessageData{Kind: msgpart.TimerOff}, 0},
	} {
		if applyTimer(hb.ctx, portal, nil, &c.msg); portal.Disappear.Timer != c.want {
			t.Errorf("%+v: the chat's timer is %s, want %s", c.msg, portal.Disappear.Timer, c.want)
		}
	}
}

// An edit changes the words of a message, not what it answers or what it is.
func TestHachiAnEditKeepsWhatTheMessageIs(t *testing.T) {
	hb := newHachiBridge(t, false, true)
	hb.conn.br, hb.tc.client = hb.br, hachiHistory(nil, true)
	hb.br.Bot = hachiEvents{}
	hb.row(hachiChat, "1870000000000000000", "", "$old")
	parts, err := hb.br.DB.Message.GetAllPartsByID(hb.ctx, hachiSelf, MakeMessageID("1870000000000000000"))
	if err != nil {
		t.Fatal(err)
	}
	edit, err := hb.tc.convertEditToMatrix(hb.ctx, hb.portal(hachiChat), nil, []*database.Message{parts[0]}, &types.MessageData{ID: "1870000000000000000", Text: "yes, at one"})
	if err != nil {
		t.Fatal(err)
	}
	got := edit.ModifiedParts[0]
	if said, _ := json.Marshal(got.Extra[msgpart.Key]); got.Content.Body != "yes, at one" || string(said) != `{"about":{"of":"message","text":"Lunch?"}}` {
		t.Errorf("got %q, %s", got.Content.Body, said)
	}
}

// hachiEvents has the message that is edited, as it is stored.
type hachiEvents struct{ bridgev2.MatrixAPI }

func (hachiEvents) GetEvent(context.Context, id.RoomID, id.EventID) (*event.Event, error) {
	part := msgpart.Of("", "yes")
	msgpart.Say(part, msgpart.Content{About: &msgpart.Quote{Of: msgpart.OfMessage, Text: "Lunch?"}})
	raw, _ := json.Marshal(part.Extra)
	extra := map[string]any{}
	_ = json.Unmarshal(raw, &extra)
	return &event.Event{Content: event.Content{Parsed: part.Content, Raw: extra}}, nil
}

// Without this capability bridgev2 never takes a timed message away.
func TestTimedMessagesGo(t *testing.T) {
	if !(&TwitterConnector{}).GetCapabilities().DisappearingMessages {
		t.Fatal("the loop does not start")
	}
}

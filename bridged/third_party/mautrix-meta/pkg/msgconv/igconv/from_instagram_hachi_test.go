package igconv

// Hachi tests (bridged/third_party/README.md, task #602): what Instagram sent is what the page is told, without a word of
// ours, and one bad part costs only itself.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/bridgev2/status"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"

	"github.com/hachi-hq/hachi-inbox/bridged/msgpart"
	"go.mau.fi/mautrix-meta/pkg/instameow"
	"go.mau.fi/mautrix-meta/pkg/instameow/slidetypes"
	"go.mau.fi/mautrix-meta/pkg/metaid"
	"go.mau.fi/mautrix-meta/pkg/msgconv/mediadl"
)

// media gives an address to any file: the message and the part it is kept under.
type media struct{ bridgev2.MatrixConnector }

func (media) GenerateContentURI(_ context.Context, mediaID networkid.MediaID) (id.ContentURIString, error) {
	info, err := metaid.ParseMediaID(mediaID)
	if err != nil {
		return "", err
	}
	if info.Type == metaid.DirectMediaTypeMetaPicture {
		return id.ContentURIString(fmt.Sprintf("mxc://%s/%s%d", info.MessageID, info.PartID, info.Picture)), nil
	}
	return id.ContentURIString(fmt.Sprintf("mxc:%s#%s", info.MessageID, info.PartID)), nil
}

var chipRegex = regexp.MustCompile(`<span data-hachi="(\w+)"(?: data-href="([^"]*)")?>([^<]*)</span>`)

// said is one line per part: type, kind, about, text, card, small pictures, buttons.
func said(cm *bridgev2.ConvertedMessage) string {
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
			line += fmt.Sprintf(" {%s; %s; %s; %s}", p.CanonicalURL, p.Title, p.Description, p.ImageURL)
		}
		for _, p := range c.Pictures {
			line += " +" + p.URL
		}
		for _, chip := range chipRegex.FindAllStringSubmatch(part.Content.FormattedBody, -1) {
			line += fmt.Sprintf(" (%s: %s %s)", chip[1], chip[3], chip[2])
		}
		if part.DontBridge {
			line += " HIDDEN"
		}
		out = append(out, strings.ReplaceAll(line, "\n", "/"))
	}
	return strings.Join(out, " | ")
}

func convert(t *testing.T, raw string) *bridgev2.ConvertedMessage {
	t.Helper()
	var msg slidetypes.Message
	if err := json.Unmarshal([]byte(raw), &msg); err != nil {
		t.Fatal(err)
	}
	mc := &MessageConverter{DirectMedia: true, DisableViewOnce: true}
	portal := &bridgev2.Portal{Portal: &database.Portal{RoomType: database.RoomTypeDM}, Bridge: &bridgev2.Bridge{Matrix: media{}}}
	return mc.ToMatrix(context.Background(), portal, nil, &bridgev2.UserLogin{UserLogin: &database.UserLogin{ID: "1"}}, nil, "fb:1", &msg, true)
}

func TestHachiAnAnswerToTheAccountsOwnStorySaysSo(t *testing.T) {
	for username, want := range map[string]msgpart.Quote{
		"Ana": {Of: msgpart.OfStory, How: msgpart.HowMine},
		"bob": {Of: msgpart.OfStory, Name: "ana"},
		"":    {Of: msgpart.OfStory, Name: "ana"},
	} {
		var msg slidetypes.Message
		if err := json.Unmarshal([]byte(`{"content":{"__typename":"SlideMessageXMAContent","xma_text_body":"nice","xma":{"target_url":"https://www.instagram.com/stories/ana/386"}}}`), &msg); err != nil {
			t.Fatal(err)
		}
		login := &bridgev2.UserLogin{UserLogin: &database.UserLogin{ID: "1", RemoteProfile: status.RemoteProfile{Username: username}}}
		portal := &bridgev2.Portal{Portal: &database.Portal{RoomType: database.RoomTypeDM}, Bridge: &bridgev2.Bridge{Matrix: media{}}}
		cm := (&MessageConverter{DirectMedia: true}).ToMatrix(context.Background(), portal, nil, login, nil, "fb:1", &msg, true)
		if about := msgpart.From(cm.Parts[0].Extra).About; about == nil || *about != want {
			t.Errorf("%q: %+v, want %+v", username, about, want)
		}
	}
}

func TestHachiEveryInstagramMessageIsShown(t *testing.T) {
	const files = "https://cdn.example"
	pic := `"preview_image":{"url":"` + files + `/a.jpg","width":1,"height":1}`
	xma := func(words, fields string) string {
		return `{"__typename":"SlideMessageXMAContent","xma_text_body":"` + words + `","xma":{` + fields + `}}`
	}
	image := func(names ...string) string {
		var atts []string
		for _, n := range names {
			atts = append(atts, `{"attachment_cdn_url":"`+n+`","preview_width":1,"preview_height":1}`)
		}
		return `{"__typename":"SlideMessageImageContent","attachments":[` + strings.Join(atts, ",") + `]}`
	}
	admin := func(words string) string {
		return `{"__typename":"SlideMessageAdminText","text_fragments":[{"plaintext":"` + words + `"},{"plaintext":" Customize chat","link_fragment":{"uri":"instagram://thread/1/d"}}]}`
	}
	const story = `"target_id":"ee.mid.x","target_url":"https://www.instagram.com/stories/ana/386"`
	const post = `"target_id":"353","target_url":"https://www.instagram.com/p/DD-Dj/","title_text":"A cluster of stars","header_title_text":"nasa"`
	for _, c := range []struct{ name, content, more, want string }{
		{"words", `{"__typename":"SlideMessageText","text_body":"hi"}`, "", "text/ hi"},
		{"forwarded", `{"__typename":"SlideMessageText","text_body":"hi"}`, `,"igd_is_forwarded":true`, "text/ [forward : ] hi"},
		{"reply", `{"__typename":"SlideMessageText","text_body":"yes"}`, `,"replied_to_message_id":"m","replied_to_message":{"text_body":"Lunch?","sender":{"name":"Ana"}}`, "text/ [message Ana: Lunch?] yes"},
		{"one of three pictures gone", image(files+"/a.jpg", "", files+"/b.jpg"), "", "image/ a.jpg <mxc:fb:1#> | text/media_failed  | image/ b.jpg <mxc:fb:1#image-2>"},
		{"no picture at all", image(), "", "text/unknown "},
		{"view once", `{"__typename":"SlideMessageRavenImageContent","view_mode":0,"attachment":{"attachment_cdn_url":"` + files + `/a.jpg"}}`, "", "text/view_once "},
		{"replay once", `{"__typename":"SlideMessageRavenVideoContent","view_mode":1}`, "", "text/view_once "},
		{"view once on a card", `{"__typename":"SlideMessageRavenCardContent","xma":{"target_url":"https://www.instagram.com/p/x/",` + pic + `}}`, "", "text/view_once "},
		{"kept in chat", `{"__typename":"SlideMessageRavenImageContent","view_mode":2,"attachment":{"attachment_cdn_url":"` + files + `/a.jpg","preview_width":1,"preview_height":1}}`, "", "image/ a.jpg <mxc:fb:1#>"},
		{"song", `{"__typename":"SlideMessageMusicStickerXMAContent","audio_track":{"title":"Blue","display_artist":"The Band","web_30s_preview_download_url":"` + files + `/s.mp4"}}`, "", "audio/song The Band <mxc:fb:1#>"},
		{"song without its sound", `{"__typename":"SlideMessageMusicStickerXMAContent","audio_track":{"title":"Blue","display_artist":"The Band"}}`, "", "text/song Blue/The Band"},
		{"shared sound", xma("", `"title_text":"Blue","subtitle_text":"The Band","target_url":"https://www.instagram.com/reels/audio/12/"`), "", "text/ https://www.instagram.com/reels/audio/12/ {https://www.instagram.com/reels/audio/12/; Blue; The Band; }"},
		{"poll", `{"__typename":"SlideMessagePollContent"}`, "", "text/poll "},
		{"payment", `{"__typename":"SlideMessagePaymentContent"}`, "", "text/payment "},
		{"gift", `{"__typename":"SlideMessageGiftContent"}`, "", "text/gift "},
		{"something new", `{"__typename":"SlideMessageSomethingNew"}`, "", "text/unknown "},
		{"an empty card", xma("", `"title_text":null,"cta_buttons":[]`), "", "text/unknown "},
		{"no card", `{"__typename":"SlideMessageXMAContent","xma":null}`, "", "text/unknown "},
		{"card with buttons only", xma("", `"title_text":"Saturday?","subtitle_text":"0 votes","cta_buttons":[{"title":"Vote"},{"title":"Site","action_url":"https://l.facebook.com/l.php?u=https%3A%2F%2Fx.example%2F"}]`), "", "text/ Saturday?/0 votes/Vote/Site (button: Vote ) (button: Site https://x.example/)"},
		{"poll card", xma("", `"title_text":"Saturday?"`), `,"content_type":"POLL_XMA"`, "text/poll Saturday?"},
		{"payment card", xma("", `"title_text":"$5"`), `,"content_type":"PAYMENT_XMA"`, "text/payment $5"},
		{"live place", xma("", `"title_text":"Ana's place"`), `,"content_type":"LIVE_LOCATION_XMA"`, "text/live_location Ana's place"},
		{"gift with a card", `{"__typename":"SlideMessageGiftContent","xma":{"title_text":"A rose"}}`, "", "text/gift A rose"},
		{"story without a word", xma("", ""), `,"content_type":"MONTAGE_SHARE_XMA"`, "text/story_expired "},
		{"story without a card", `{"__typename":"SlideMessageXMAContent","xma":null}`, `,"content_type":"MONTAGE_SHARE_XMA"`, "text/story_expired "},
		{"answer to a story without a card", `{"__typename":"SlideMessageXMAContent","xma_text_body":"nice","xma":null}`, `,"content_type":"MONTAGE_SHARE_XMA"`, "text/ [story : ] nice"},
		{"link", xma("see https://x.example/a", `"title_text":"A page","target_url":"https://l.facebook.com/l.php?u=https%3A%2F%2Fx.example%2Fa",`+pic), "", "text/ see https://x.example/a {https://x.example/a; A page; ; mxc:fb:1#}"},
		{"link of the app", xma("https://x.example/a", `"title_text":"A page","target_url":"fbrpc://facebook/x"`), "", "text/ https://x.example/a {https://x.example/a; A page; ; }"},
		{"link, no picture", xma("https://x.example/a", `"title_text":"A page","target_url":"https://x.example/a","preview_image":{"url":""}`), "", "text/ https://x.example/a {https://x.example/a; A page; ; }"},
		{"profile", xma("", `"header_title_text":"nasa","header_subtitle_text":"NASA","target_url":"https://www.instagram.com/nasa"`), "", "text/profile https://www.instagram.com/nasa {https://www.instagram.com/nasa; nasa; NASA; }"},
		{"profile with pictures", xma("", `"header_title_text":"nasa","header_icon":{"url":"`+files+`/n.jpg"},"target_url":"https://www.instagram.com/nasa","preview_extra_urls_info":[{"url":"`+files+`/1.jpg"},null,{"url":"`+files+`/2.jpg"}]`), "",
			"text/profile https://www.instagram.com/nasa {https://www.instagram.com/nasa; nasa; ; mxc:fb:1#} +mxc://fb:1/0 +mxc://fb:1/1"},
		{"live", xma("", `"title_text":"Live now","target_url":"https://www.instagram.com/ana/live/"`), "", "text/ https://www.instagram.com/ana/live/ {https://www.instagram.com/ana/live/; Live now; ; }"},
		{"post", xma("", post+","+pic), "", "image/ https://www.instagram.com/p/DD-Dj/ <mxc:fb:1#> {https://www.instagram.com/p/DD-Dj/; A cluster of stars; nasa; }"},
		{"post with words", xma("wow", post+","+pic), "", "image/ https://www.instagram.com/p/DD-Dj/ <mxc:fb:1#> {https://www.instagram.com/p/DD-Dj/; A cluster of stars; nasa; } | text/ wow"},
		{"story sent", xma("", `"eyebrow_text":"Sent ana's story","header_title_text":"ana",`+story+","+pic), "", "image/story  <mxc:fb:1#> {https://www.instagram.com/stories/ana/386; ana; ; }"},
		{"mention in a story", xma("", `"eyebrow_text":"Mentioned you in their story",`+story+","+pic), "", "image/story_mention  <mxc:fb:1#> {https://www.instagram.com/stories/ana/386; ana; ; }"},
		{"answer to a story", xma("nice", `"eyebrow_text":"Replied to your story",`+story+","+pic), "", "image/ [story ana: ] nice <mxc:fb:1#> {https://www.instagram.com/stories/ana/386; ana; ; }"},
		{"reaction to a story", xma("😍", `"eyebrow_text":"Reacted to your story",`+story+","+pic), "", "image/story_reaction 😍 <mxc:fb:1#> {https://www.instagram.com/stories/ana/386; ana; ; }"},
		{"reaction, account in Chinese", xma("😍", `"eyebrow_text":"回应了你的快拍",`+story), "", "text/story_reaction 😍 {https://www.instagram.com/stories/ana/386; ana; ; }"},
		{"story gone", xma("", `"eyebrow_text":"Sent ana's story","title_text":"Story unavailable"`), "", "text/story_expired "},
		{"answer to a story gone", xma("nice", `"eyebrow_text":"Replied to your story","title_text":"Story unavailable"`), "", "text/ [story : ] nice"},
		{"answer to a note", xma("me too", `"eyebrow_text":"To the sea"`), "", "text/ [note : To the sea] me too"},
		{"line of the chat", admin("Ana changed the theme."), "", "notice/ Ana changed the theme."},
		{"messages go away", admin("Ana turned on disappearing messages."), "", "notice/timer_on Ana"},
		{"messages stay", admin("You turned off disappearing messages."), "", "notice/timer_off "},
		{"another line about it", admin("Ana set messages to disappear after 24 hours."), "", "notice/ Ana set messages to disappear after 24 hours."},
		{"a reaction's line", `{"__typename":"SlideMessageAdminText","is_reaction_action_log":true,"text_fragments":[{"plaintext":"Ana liked a message"}]}`, "", "notice/ Ana liked a message HIDDEN"},
		{"call", admin(""), `,"content_type":"IG_VIDEO_CALL_XMAT","igd_snippet":"Ana started an audio call."`, "notice/ Ana started an audio call."},
		{"AI", `{"__typename":"SlideMessageGenAISearchPluginResponseXMAContent","messasge_text_body":"Cloudy.","search_sources":[{"source_title":"Weather","source_url":"https://x.example/w"}]}`, "", "text/ai_reply Cloudy./Weather"},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := said(convert(t, `{"content":`+c.content+c.more+`}`)); got != c.want {
				t.Errorf("got  %s\nwant %s", got, c.want)
			}
		})
	}
}

func TestHachiAnInstagramMessageThatEnds(t *testing.T) {
	cm := convert(t, `{"timestamp_ms":"1798118194000","expiration_timestamp_ms":"1798204594000","content":{"__typename":"SlideMessageText","text_body":"hi"}}`)
	if d := cm.Disappear; d.Type != event.DisappearingTypeAfterSend || d.Timer != 24*time.Hour || d.DisappearAt.UnixMilli() != 1798204594000 {
		t.Errorf("%+v", d)
	}
	if d := convert(t, `{"timestamp_ms":"1798118194000","content":{"__typename":"SlideMessageText","text_body":"hi"}}`).Disappear; d.Type != event.DisappearingTypeNone {
		t.Errorf("a message that stays: %+v", d)
	}
}

// The video of a shared reel is fetched when it is opened: its card and its kind must still be there then.
func TestHachiAFetchedStoryKeepsItsCard(t *testing.T) {
	cm := convert(t, `{"content":{"__typename":"SlideMessageXMAContent","xma":{"eyebrow_text":"Mentioned you in their story","target_url":"https://www.instagram.com/stories/ana/386","preview_image":{"url":"https://cdn.example/a.jpg","width":1,"height":1}}}}`)
	raw, err := json.Marshal(cm.Parts[0].Extra["com.beeper.unresolved_media"])
	if err != nil {
		t.Fatal(err)
	}
	var kept UnresolvedMediaContent
	if err = json.Unmarshal(raw, &kept); err != nil {
		t.Fatal(err)
	}
	if kept.Said.Kind != msgpart.StoryMention || len(kept.Base.BeeperLinkPreviews) != 1 {
		t.Errorf("kept: %s", raw)
	}
}

func TestHachiASongHasItsOwnName(t *testing.T) {
	cm := convert(t, `{"content":{"__typename":"SlideMessageMusicStickerXMAContent","audio_track":{"title":"Blue","display_artist":"The Band","web_30s_preview_download_url":"https://cdn.example/f1c5.mp4"}}}`)
	if c := cm.Parts[0].Content; c.FileName != "Blue" || c.Body != "The Band" {
		t.Errorf("%q, %q", c.FileName, c.Body)
	}
}

func TestHachiAStoryThatIsGone(t *testing.T) {
	for _, c := range []struct {
		status string
		said   msgpart.Kind
		want   msgpart.Kind
	}{
		{storyEmpty, msgpart.Story, msgpart.StoryExpired},
		{storyMissing, msgpart.StoryMention, msgpart.StoryExpired},
		{"fetch fail", msgpart.Story, msgpart.Story},
		{storyEmpty, msgpart.StoryReaction, msgpart.StoryReaction},
		{storyEmpty, "", ""},
	} {
		if got := storyGone(c.status, msgpart.Content{Kind: c.said}); got.Kind != c.want {
			t.Errorf("%s of a %q: %q, want %q", c.status, c.said, got.Kind, c.want)
		}
	}
}

// The small pictures and the cover are files of their own: each keeps its address, so each can be renewed.
func TestHachiSmallPicturesAreKept(t *testing.T) {
	cm := convert(t, `{"content":{"__typename":"SlideMessageMusicStickerXMAContent","preview_url":"https://cdn.example/cover.jpg","audio_track":{"title":"Blue","web_30s_preview_download_url":"https://cdn.example/s.mp4"}}}`)
	meta := cm.Parts[0].DBMetadata.(*metaid.MessageMetadata)
	if len(meta.Pictures) != 1 || !strings.Contains(string(meta.Pictures[0]), "cover.jpg") || !strings.Contains(string(meta.DirectMediaMeta), "s.mp4") {
		t.Errorf("sound %s, pictures %s", meta.DirectMediaMeta, meta.Pictures)
	}
	if got := msgpart.From(cm.Parts[0].Extra).Pictures; len(got) != 1 || got[0].URL != "mxc://fb:1/0" {
		t.Errorf("%+v", got)
	}
}

// What a card has that nobody reads is known by name and type only.
func TestHachiNewFieldsAreNamedOnly(t *testing.T) {
	var msg slidetypes.Message
	err := json.Unmarshal([]byte(`{"content":{"__typename":"SlideMessageXMAContent","secret_note":"tell nobody","xma":{"title_text":"A","votes":{"ana":1},"nothing":null}}}`), &msg)
	if got := strings.Join(msg.Content.NewFields, " "); err != nil || got != "secret_note:string xma.votes:object" {
		t.Errorf("%s, %v", got, err)
	}
}

// An address that names no story is no word of Instagram that the story is gone.
func TestHachiAStoryNobodyAskedForIsNotGone(t *testing.T) {
	ctx := context.WithValue(context.Background(), mediadl.ContextKeyIGClient, &instameow.Client{}) // a request panics
	address, _ := url.Parse("https://www.instagram.com/stories/ana/386")
	_, status, err := (&MessageConverter{}).fetchXMAStory(ctx, address, nil, nil)
	if gone := storyGone(status, msgpart.Content{Kind: msgpart.Story}); err == nil || gone.Kind != msgpart.Story {
		t.Fatalf("%v %q: %s", err, status, gone.Kind)
	}
}

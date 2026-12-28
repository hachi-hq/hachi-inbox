package msgpart

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/event"
)

type fixture struct {
	Kinds []struct {
		Kind    Kind
		System  bool
		Text    string
		Content json.RawMessage
	}
	Abouts   []json.RawMessage
	Contents []struct {
		Why, Text string
		Content   json.RawMessage
	}
	Limits map[string]int
}

// The protocol's own test reads the same file (protocol/test/message-content.test.ts).
func readFixture(t *testing.T) (f fixture) {
	raw, err := os.ReadFile("testdata/content.json")
	if err == nil {
		err = json.Unmarshal(raw, &f)
	}
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func same(t *testing.T, name string, got any, want json.RawMessage) {
	t.Helper()
	raw, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	var a, b any
	_ = json.Unmarshal(raw, &a)
	_ = json.Unmarshal(want, &b)
	if !reflect.DeepEqual(a, b) {
		t.Errorf("%s: got %s, want %s", name, raw, want)
	}
}

func TestFixture(t *testing.T) {
	f := readFixture(t)
	for _, k := range f.Kinds {
		var c Content
		if err := json.Unmarshal(k.Content, &c); err != nil {
			t.Fatal(k.Kind, err)
		}
		part := Of(k.Kind, k.Text)
		Say(part, c)
		same(t, string(k.Kind), part.Extra[Key], k.Content)
		if notice := part.Content.MsgType == event.MsgNotice; notice != k.System || part.Content.Body != k.Text {
			t.Errorf("%s: %s %q", k.Kind, part.Content.MsgType, part.Content.Body)
		}
	}
	for _, about := range f.Abouts {
		var q Quote
		_ = json.Unmarshal(about, &q)
		cm := &bridgev2.ConvertedMessage{Parts: []*bridgev2.ConvertedMessagePart{Of(Unknown, "")}}
		About(cm, q)
		same(t, "about", From(cm.Parts[0].Extra).About, about)
	}
	for _, x := range f.Contents {
		var c Content
		if err := json.Unmarshal(x.Content, &c); err != nil {
			t.Fatal(x.Why, err)
		}
		part := &bridgev2.ConvertedMessagePart{}
		Say(part, c)
		Say(part, Content{}) // and nothing said later takes it away
		same(t, x.Why, part.Extra[Key], x.Content)
	}
	limits := map[string]int{"text": maxText, "marks": maxMarks, "hrefs": maxHrefs, "href": maxHref, "name": maxName, "about": maxAbout,
		"pictures": maxPictures, "group": maxGroup, "reactions": maxReactions, "key": maxKey}
	if !reflect.DeepEqual(limits, f.Limits) {
		t.Errorf("limits: %v here, %v in the fixture", limits, f.Limits)
	}
}

func TestClean(t *testing.T) {
	link := func(at, n int) Mark {
		return Mark{At: at, Len: 1, Kind: Link, Href: "https://x/" + strings.Repeat("y", n)}
	}
	many := make([]Mark, 600)
	for i := range many {
		many[i] = link(i, 90)
	}
	c := Content{Marks: append([]Mark{{At: -1, Len: 1, Kind: Bold}, {Kind: Bold}, {Len: 1, Kind: Link, Href: "javascript:x"}, {Len: 1, Kind: Bold}}, many...)}
	c.Clean()
	if len(c.Marks) != 401 || c.Marks[0] != (Mark{Len: 1, Kind: Bold}) {
		t.Errorf("%d marks, the first %+v", len(c.Marks), c.Marks[0])
	}
	c = Content{About: &Quote{Of: OfNote, Name: " A\nna\x00 ", Text: strings.Repeat("😀", 200)}}
	c.Clean()
	if c.About.Name != "A na" || Units(c.About.Text) != maxAbout {
		t.Errorf("name %q, %d units of text", c.About.Name, Units(c.About.Text))
	}
}

func TestCleanFacts(t *testing.T) {
	good, no, zero := "mxc://local/a", int64(-1), int64(0)
	for _, x := range []struct {
		why      string
		in, want Content
	}{
		{"a button keeps its words without an address a browser can open", Content{Marks: []Mark{{Len: 1, Kind: Button, Href: "tg://x"}}}, Content{Marks: []Mark{{Len: 1, Kind: Button}}}},
		{"an emoji without a picture is its words", Content{Marks: []Mark{{Len: 2, Kind: Emoji, Src: "https://x/y"}, {Len: 2, Kind: Emoji}}}, Content{}},
		{"addresses the protocol refuses", Content{
			Original: &File{URL: "https://x/a.heic"}, About: &Quote{Of: OfStory, Picture: &Picture{URL: "mxc://local/../a"}},
			Pictures: []Picture{{URL: "mxc:///a"}, {URL: "mxc://local/%2e%2e/a"}, {URL: "mxc://local/%zz"}, {URL: good, Width: 5}},
		}, Content{About: &Quote{Of: OfStory}, Pictures: []Picture{{URL: good}}}},
		{"at most six pictures", Content{Pictures: slices.Repeat([]Picture{{URL: good}}, 9)}, Content{Pictures: slices.Repeat([]Picture{{URL: good}}, 6)}},
		{"a file's facts one by one", Content{Original: &File{URL: good, Name: " a\nb.heic", MimeType: "heic", Size: -1}}, Content{Original: &File{URL: good, Name: "a b.heic"}}},
		{"a group too long", Content{Group: strings.Repeat("g", 65)}, Content{}},
		{"a number nobody knows is not 0", Content{Post: &Post{Views: &no, Forwards: &zero, Reactions: []Count{{Key: "👍"}, {Count: 2}, {Key: "👍", Count: 2}}}}, Content{Post: &Post{Forwards: &zero, Reactions: []Count{{Key: "👍", Count: 2}}}}},
		{"an end before the start, a call and a time nobody knows", Content{At: time.Unix(200, 0), End: time.Unix(100, 0), Call: "hologram", Months: 121, Poster: &Picture{URL: "https://x/a"}}, Content{At: time.Unix(200, 0).UTC()}},
		{"an end alone", Content{End: time.Unix(100, 0)}, Content{End: time.Unix(100, 0).UTC()}},
		{"a post that says nothing", Content{Post: &Post{Views: &no}}, Content{}},
	} {
		x.in.Clean()
		want, _ := json.Marshal(x.want)
		same(t, x.why, x.in, want)
	}
}

func TestAddChip(t *testing.T) {
	c := &event.MessageEventContent{Body: "Pick <one>"}
	for _, chip := range []Chip{
		{Kind: Button, Text: "Open", Link: `https://x/?a=1&b="2"`}, {Kind: Button, Text: "Pay", Link: "tg://pay"},
		{Kind: Button, Text: "Copy", Code: "<AB>"}, {Kind: Button, Code: "CD"}, {Kind: Reply, Text: "Yes & no"}, {Kind: Reply},
	} {
		AddChip(c, chip)
	}
	if want := "Pick <one>\nOpen\nPay\nCopy <AB>\nCD\nYes & no"; c.Body != want {
		t.Errorf("words %q, want %q", c.Body, want)
	}
	if want := `Pick &lt;one&gt;<br><span data-hachi="button" data-href="https://x/?a=1&amp;b=&#34;2&#34;">Open</span><br><span data-hachi="button">Pay</span>` +
		`<br><span data-hachi="button">Copy <code>&lt;AB&gt;</code></span><br><span data-hachi="button"><code>CD</code></span><br><span data-hachi="reply">Yes &amp; no</span>`; c.FormattedBody != want {
		t.Errorf("HTML %q, want %q", c.FormattedBody, want)
	}
}

func TestTry(t *testing.T) {
	good := Of(Poll, "Lunch?")
	for name, c := range map[string]struct {
		make func(context.Context) (*bridgev2.ConvertedMessagePart, error)
		want Kind
	}{
		"good":    {func(context.Context) (*bridgev2.ConvertedMessagePart, error) { return good, nil }, Poll},
		"error":   {func(context.Context) (*bridgev2.ConvertedMessagePart, error) { return good, errors.New("no") }, MediaFailed},
		"nothing": {func(context.Context) (*bridgev2.ConvertedMessagePart, error) { return nil, nil }, MediaFailed},
		"panic":   {func(context.Context) (*bridgev2.ConvertedMessagePart, error) { panic("no") }, MediaFailed},
	} {
		part := Try(context.Background(), "2", MediaFailed, c.make)
		if part == nil || part.ID != "2" || From(part.Extra).Kind != c.want {
			t.Errorf("%s: %+v", name, part)
		}
	}
	if cm := Complete(&bridgev2.ConvertedMessage{}); len(cm.Parts) != 1 || From(cm.Parts[0].Extra).Kind != Unknown {
		t.Errorf("a message without parts: %+v", cm.Parts)
	}
	if cm := Complete(&bridgev2.ConvertedMessage{Parts: []*bridgev2.ConvertedMessagePart{good}}); len(cm.Parts) != 1 || cm.Parts[0] != good {
		t.Error("a message with a part was changed")
	}
}

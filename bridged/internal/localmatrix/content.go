package localmatrix

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"go.mau.fi/mautrix-meta/pkg/msgconv/textfmt"
	"go.mau.fi/mautrix-whatsapp/pkg/msgconv"
	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
	"maunium.net/go/mautrix/event"

	"github.com/hachi-hq/hachi-inbox/bridged/internal/store"
	"github.com/hachi-hq/hachi-inbox/bridged/msgpart"
)

// Said is what a stored Matrix event says: the one reading of it.
type Said struct {
	Type, Text string // the API's message type ("" when the event says nothing), and the words
	Content    msgpart.Content
	Matrix     *event.MessageEventContent
}

// stored is an event's content with the extras the connectors put beside it.
type stored struct {
	event.MessageEventContent
	Said msgpart.Content `json:"im.hachi.content"`
	// Unnamed is a WhatsApp message stored before its converter could name it.
	Unnamed string `json:"fi.mau.whatsapp.unsupported_message_data"`
	Failed  string `json:"fi.mau.bridge.internal_error"`
	Spoiler bool   `json:"page.codeberg.everypizza.msc4193.spoiler"`
	Action  struct {
		Type     string `json:"type"`
		CallType string `json:"call_type"`
		TimerMS  int64  `json:"timer"`
	} `json:"com.beeper.action_message"`
	Place struct {
		Name string `json:"description"`
	} `json:"org.matrix.msc3488.location"`
	Poll      *event.PollStart `json:"org.matrix.msc3381.poll.start"`
	SharedURL string           `json:"external_url"`
	Title     string           `json:"com.beeper.meta.full_post_title"`
}

// ByDate is the extra (true) a network puts beside a message whose date says where it belongs, also when it comes days late
// (store.Event.ByDate).
const ByDate = "im.hachi.by_date"

// Read reads an event's content as it is kept (store.Event.Content), so what was stored before reads as what comes now.
// A field of another shape than ours is left out alone.
func Read(evtType event.Type, raw []byte) Said {
	var c stored
	_ = json.Unmarshal(raw, &c)
	s := Said{Matrix: &c.MessageEventContent, Content: c.Said}
	if c.MsgType == "" && c.Body == "" && c.Poll == nil && evtType != event.EventSticker {
		return s
	}
	s.Type, s.Text = Describe(evtType, &c.MessageEventContent)
	s.Text = msgpart.Sanitize(s.Text)
	if s.Text != "" && c.FormattedBody != "" {
		s.readHTML(c.FormattedBody)
	}
	s.Content.Hidden = s.Content.Hidden || c.Spoiler
	if t := c.BeeperDisappearingTimer; t != nil && t.Timer.Duration > 0 {
		s.Content.Timed = true
	}
	words, named, unnamed := msgconv.Named(c.Body, c.Unnamed)
	said := func(k msgpart.Kind, text string) { s.Content.Kind, s.Text, s.Content.Marks = k, text, nil }
	switch {
	case s.Content.Kind != "" && s.Content.Kind != msgpart.Quiz:
	case unnamed:
		s.Content, s.Text = named, msgpart.Sanitize(words)
	case c.Failed != "":
		said(msgpart.Unreadable, "")
	case c.Action.Type == "call" && c.Action.CallType == "video":
		said(msgpart.VideoCall, "")
	case c.Action.Type == "call":
		said(msgpart.Call, "")
	case c.Action.Type == "disappearing_timer" && c.Action.TimerMS > 0:
		said(msgpart.TimerOn, duration(time.Duration(c.Action.TimerMS)*time.Millisecond))
	case c.Action.Type == "disappearing_timer":
		said(msgpart.TimerOff, "")
	case c.Poll != nil:
		text := []string{c.Poll.Question.Text}
		for _, a := range c.Poll.Answers {
			text = append(text, "- "+a.Text)
		}
		said(cmp.Or(s.Content.Kind, msgpart.Poll), msgpart.Sanitize(strings.Join(text, "\n")))
	}
	if s.Type == store.Notice || s.Type == "TEXT" {
		if s.Content.Kind.System() {
			s.Type = store.Notice
		} else if s.Content.Kind != "" && s.Content.Kind != msgpart.Ad && s.Content.Kind != msgpart.Event { // an ad or an event sent as a notice is the network's own line: it never makes a chat unread
			s.Type = "TEXT"
		}
	}
	switch {
	case s.Type == "LOCATION":
		s.readPlace(&c)
	case c.Title != "" && len(c.BeeperLinkPreviews) == 0 && isAddress(c.SharedURL):
		s.readShare(&c)
	}
	// A video's still, which most connectors give as its thumbnail. Not of one that is covered until a tap.
	if s.Type == "VIDEO" && s.Content.Poster == nil && !s.Content.Hidden && c.Info != nil && c.Info.ThumbnailURL != "" {
		s.Content.Poster = &msgpart.Picture{URL: string(c.Info.ThumbnailURL)}
		if size := c.Info.ThumbnailInfo; size != nil {
			s.Content.Poster.Width, s.Content.Poster.Height = size.Width, size.Height
		}
	}
	s.Content.Clean()
	return s
}

// Describe is the Beeper message type and the text a message shows. Media keep only a caption
// (Matrix puts the file name in body when there is none; an address there is Meta's share, whose media has no name).
func Describe(evtType event.Type, c *event.MessageEventContent) (typ, text string) {
	if evtType == event.EventSticker {
		return "STICKER", ""
	}
	isMedia := true
	switch c.MsgType {
	case event.MsgImage:
		typ = "IMAGE"
	case event.MsgVideo:
		typ = "VIDEO"
	case event.MsgAudio:
		typ = "AUDIO"
		if c.MSC3245Voice != nil {
			typ = "VOICE"
		}
	case event.MsgFile:
		typ = "FILE"
	case event.MsgNotice:
		typ, isMedia = store.Notice, false
	case event.MsgLocation:
		typ, isMedia = "LOCATION", false
	default:
		typ, isMedia = "TEXT", false
	}
	if isMedia && (c.FileName == c.Body || c.FileName == "" && !isAddress(c.Body)) {
		return typ, ""
	}
	return typ, c.Body
}

func isAddress(s string) bool {
	return strings.HasPrefix(s, "https://") || strings.HasPrefix(s, "http://")
}

func duration(d time.Duration) string {
	for _, u := range []struct {
		d    time.Duration
		name string
	}{{24 * time.Hour, "d"}, {time.Hour, "h"}, {time.Minute, "min"}} {
		if d >= 2*u.d && d%u.d == 0 || d == u.d && u.d < 24*time.Hour {
			return fmt.Sprintf("%d %s", d/u.d, u.name)
		}
	}
	return fmt.Sprintf("%d s", d/time.Second)
}

// ReadTyped reads the signs (*bold*) in what the owner wrote here, on a network whose own app does so. What came from the
// network was read by its connector.
func (s *Said) ReadTyped(bridgeID string) {
	read := textfmt.MetaToMatrixText
	switch bridgeID {
	case "local-whatsapp", "local-messenger":
	case "local-instagram":
		read = textfmt.IGToMatrixText
	default:
		return
	}
	if s.Matrix.FormattedBody == "" && s.Text != "" {
		if c := read(context.Background(), s.Text, nil, nil); c.FormattedBody != "" {
			s.readHTML(c.FormattedBody)
		}
	}
}

// add puts a card of the event's own before those the network sent.
func (s *Said) add(p event.LinkPreview) {
	s.Matrix.BeeperLinkPreviews = append([]*event.BeeperLinkPreview{{LinkPreview: p}}, s.Matrix.BeeperLinkPreviews...)
}

var (
	pointRE = regexp.MustCompile(`^geo:(-?\d+(?:\.\d+)?),(-?\d+(?:\.\d+)?)`)
	// What the connectors write around a place's own words.
	placeRE = regexp.MustCompile(`(?m)^(?:Location|(Live location)|(Live Location) \(see your Telegram client for live updates\)): |^(Live location sharing started)$|^You can see the location in the .*$` +
		`|^Live updates are only visible in the WhatsApp app\.$|\(?-?\d+\.\d+° [NS],? -?\d+\.\d+° [EW]\)?|^https?://\S+$`)
)

// readPlace makes a place a card: its name, its address, and the exact point on a map.
func (s *Said) readPlace(c *stored) {
	p := pointRE.FindStringSubmatch(c.GeoURI)
	if p == nil {
		return
	}
	for _, m := range placeRE.FindAllStringSubmatch(s.Text, -1) {
		if s.Content.Kind == "" && m[1]+m[2]+m[3] != "" {
			s.Content.Kind = msgpart.LiveLocation
		}
	}
	text := placeRE.ReplaceAllString(s.Text, "")
	if c.Place.Name != "" { // Telegram: "name: address (point)"
		text = strings.Replace(text, c.Place.Name+": ", c.Place.Name+"\n", 1)
	}
	var words []string
	for _, line := range strings.Split(text, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			words = append(words, line)
		}
	}
	card := event.LinkPreview{CanonicalURL: "https://maps.google.com/?q=" + p[1] + "," + p[2]}
	if len(words) > 0 {
		card.Title, card.Description = words[0], strings.Join(words[1:], "\n")
	}
	if c.Info != nil {
		card.ImageURL = c.Info.ThumbnailURL
		if t := c.Info.ThumbnailInfo; t != nil {
			card.ImageWidth, card.ImageHeight = event.IntOrString(t.Width), event.IntOrString(t.Height)
		}
	}
	s.add(card)
	s.Text, s.Content.Marks = "", nil
}

// readShare makes a card of a post that Meta's connectors once wrote as words: the title, the address, and what else it says.
func (s *Said) readShare(c *stored) {
	var words []string
	bare, _, _ := strings.Cut(c.SharedURL, "?")
	short := []rune(c.Title)
	short = short[:min(len(short), 100)]
	for _, line := range strings.Split(s.Text, "\n") {
		line = strings.TrimSpace(line)
		if line != "" && !strings.HasPrefix(line, bare) && line != strings.TrimSpace(c.Title) && line != string(short)+"…" {
			words = append(words, line)
		}
	}
	s.add(event.LinkPreview{CanonicalURL: c.SharedURL, Title: msgpart.Sanitize(c.Title), Description: strings.Join(words, "\n")})
	s.Text, s.Content.Marks = c.SharedURL, nil
}

// readHTML takes the words and their marks from a formatted body, in place of the plain one.
func (s *Said) readHTML(src string) {
	const forwarded = "Forwarded message from " // Telegram's, before the blockquote with the words
	nodes, err := html.ParseFragment(strings.NewReader(src), &html.Node{Type: html.ElementNode, Data: "body", DataAtom: atom.Body})
	if err != nil {
		return
	}
	r := &reader{}
	for _, n := range nodes {
		if attr(n, "data-telegram-forward") {
			from, _ := strings.CutPrefix(r.text.String(), forwarded)
			r = &reader{forward: &msgpart.Quote{Of: msgpart.OfForward, Name: from}}
			r.children(n)
			continue
		}
		r.node(n)
	}
	text := r.text.String()
	if from, ok := strings.CutPrefix(text, forwarded); ok && s.Matrix.Body == text+"\n\n> " && !strings.Contains(src, "<br") {
		// A picture without words: the line, and in the plain body an empty quote. A caption never ends so (Telegram trims it).
		r, text = &reader{forward: &msgpart.Quote{Of: msgpart.OfForward, Name: from}}, ""
	}
	s.Text, s.Content.Marks = text, r.marks
	if q := r.forward; q != nil && s.Content.About == nil {
		if strings.HasPrefix(q.Name, "unknown ") {
			q.Name = ""
		}
		s.Content.About = q
	}
}

// reader walks a formatted body. Line breaks wait (gap) until more words come, so none stands at either end; a mark
// begins where its first words do.
type reader struct {
	text    strings.Builder
	units   int
	gap     int
	marks   []msgpart.Mark
	waiting int // how many of the last marks have no words yet
	item    int // the number of a list's next item
	pre     bool
	forward *msgpart.Quote
}

func (r *reader) write(s string) {
	for i, line := range strings.Split(msgpart.Sanitize(s), "\n") {
		if i > 0 {
			r.gap++
		}
		if line == "" {
			continue
		}
		if r.units > 0 {
			r.text.WriteString(strings.Repeat("\n", r.gap))
			r.units += r.gap
		}
		r.gap = 0
		for i := len(r.marks) - r.waiting; i < len(r.marks); i++ {
			r.marks[i].At = r.units
		}
		r.waiting = 0
		r.text.WriteString(line)
		r.units += msgpart.Units(line)
	}
}

// line starts a new line, after an empty one with n 2.
func (r *reader) line(n int) { r.gap = max(r.gap, n) }

func (r *reader) mark(kind, href string, n *html.Node) {
	if kind == "" {
		r.children(n)
		return
	}
	i, from := len(r.marks), r.text.Len()
	r.marks = append(r.marks, msgpart.Mark{Kind: kind, Href: href})
	r.waiting++
	r.children(n)
	if r.waiting > 0 { // still without words, so it is the last one
		r.marks, r.waiting = r.marks[:i], r.waiting-1
		return
	}
	r.marks[i].Len = r.units - r.marks[i].At
	switch words := strings.TrimSpace(r.text.String()[from:]); {
	case href == "":
	case words == href && kind == msgpart.Link: // the page finds a bare address by itself
		r.marks = append(r.marks[:i], r.marks[i+1:]...)
	case isAddress(words) && host(words) != host(href): // words that name another place than the link goes to
		r.write(" (" + href + ")")
	}
}

func (r *reader) children(n *html.Node) {
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		r.node(c)
	}
}

func (r *reader) node(n *html.Node) {
	if n.Type == html.TextNode {
		if r.pre || strings.TrimSpace(n.Data) != "" || !strings.Contains(n.Data, "\n") {
			r.write(n.Data)
		}
		return
	}
	if n.Type != html.ElementNode {
		return
	}
	if attr(n, "data-mx-forwarded-notice") {
		r.forward = &msgpart.Quote{Of: msgpart.OfForward}
		return
	}
	switch n.DataAtom {
	case atom.Br:
		r.gap++
	case atom.Hr:
		r.line(2)
	case atom.Strong, atom.B:
		r.mark(msgpart.Bold, "", n)
	case atom.Em, atom.I:
		r.mark(msgpart.Italic, "", n)
	case atom.Del, atom.S, atom.Strike:
		r.mark(msgpart.Strike, "", n)
	case atom.U:
		r.mark(msgpart.Underline, "", n)
	case atom.Code:
		if r.pre {
			r.children(n)
		} else {
			r.mark(msgpart.Code, "", n)
		}
	case atom.Pre:
		r.line(1)
		r.pre = true
		r.mark(msgpart.Pre, "", n)
		r.pre = false
		r.line(1)
	case atom.Blockquote:
		r.line(1)
		r.mark(msgpart.Quoted, "", n)
		r.line(1)
	case atom.A:
		kind, href := address(value(n, "href"))
		r.mark(kind, href, n)
	case atom.Span:
		switch chip := value(n, "data-hachi"); {
		case chip == msgpart.Button:
			_, href := address(value(n, "data-href"))
			r.mark(chip, href, n)
		case chip == msgpart.Reply, chip == msgpart.Command:
			r.mark(chip, "", n)
		case attr(n, "data-mx-spoiler"):
			r.mark(msgpart.Hidden, "", n)
		default:
			r.children(n)
		}
	case atom.H1, atom.H2, atom.H3, atom.H4, atom.H5, atom.H6:
		r.line(2)
		r.mark(msgpart.Bold, "", n)
		r.line(2)
	case atom.P:
		r.line(2)
		r.children(n)
		r.line(2)
	case atom.Li:
		r.line(1)
		if n.Parent != nil && n.Parent.DataAtom == atom.Ol {
			r.write(strconv.Itoa(r.item) + ". ")
			r.item++
		} else {
			r.write("• ")
		}
		r.children(n)
		r.line(1)
	case atom.Ol:
		outer := r.item
		start, err := strconv.Atoi(value(n, "start"))
		if err != nil {
			start = 1
		}
		r.item = start
		r.line(1)
		r.children(n)
		r.line(1)
		r.item = outer
	case atom.Td, atom.Th:
		if n.PrevSibling != nil {
			r.write(" | ")
		}
		r.children(n)
	case atom.Div, atom.Ul, atom.Tr, atom.Table, atom.Details, atom.Summary, atom.Footer:
		r.line(1)
		r.children(n)
		r.line(1)
	case atom.Img:
		alt := strings.Join(strings.Fields(msgpart.Sanitize(value(n, "alt"))), " ")
		r.write(alt)
		if size := msgpart.Units(alt); size > 0 && attr(n, "data-mx-emoticon") {
			r.marks = append(r.marks, msgpart.Mark{At: r.units - size, Len: size, Kind: msgpart.Emoji, Src: value(n, "src")})
		}
	case atom.Input:
		if attr(n, "checked") {
			r.write("[x] ")
		} else {
			r.write("[ ] ")
		}
	case atom.Script, atom.Style:
	default:
		r.children(n)
	}
}

// address is what an <a> is: a person (matrix.to names our own user IDs), a link, or only its words.
func address(href string) (kind, to string) {
	if strings.HasPrefix(href, "https://matrix.to/#/") {
		if strings.HasPrefix(href, "https://matrix.to/#/@") || strings.HasPrefix(href, "https://matrix.to/#/%40") {
			return msgpart.Mention, ""
		}
		return "", ""
	}
	if u, err := url.Parse(href); err == nil && u.Host != "" && (u.Scheme == "http" || u.Scheme == "https") {
		return msgpart.Link, u.String()
	}
	return "", ""
}

func host(address string) string {
	u, err := url.Parse(address)
	if err != nil {
		return ""
	}
	return strings.ToLower(u.Host)
}

func attr(n *html.Node, key string) bool {
	for _, a := range n.Attr {
		if a.Key == key {
			return true
		}
	}
	return false
}

func value(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val
		}
	}
	return ""
}

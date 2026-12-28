package msgpart

import (
	"fmt"
	"html"
	"slices"
	"strings"

	"maunium.net/go/mautrix/event"
)

// Lines is lines without the empty ones.
func Lines(lines ...string) string {
	return strings.Join(slices.DeleteFunc(lines, func(s string) bool { return strings.TrimSpace(s) == "" }), "\n")
}

// AddLine puts a line under the words of content. link: where it leads, if a browser can go there.
func AddLine(content *event.MessageEventContent, text, link string) {
	if text == "" {
		return
	}
	line := event.TextToHTML(text)
	linked := canOpen(link)
	if linked {
		line = fmt.Sprintf(`<a href="%s">%s</a>`, html.EscapeString(link), line)
	}
	addLine(content, text, line, linked)
}

// canOpen says that a browser can go to link.
func canOpen(link string) bool {
	return strings.HasPrefix(link, "https://") || strings.HasPrefix(link, "http://")
}

// addLine puts text under the words of content, and line, the same in HTML, if content has HTML or needs it for the line.
func addLine(content *event.MessageEventContent, text, line string, needs bool) {
	if needs {
		content.EnsureHasHTML()
	}
	if content.Body != "" {
		text, line = "\n"+text, "<br>"+line
	}
	content.Body += text
	if needs || content.FormattedBody != "" {
		content.FormattedBody += line
	}
}

// Chip is something a person can press in a message. localmatrix reads its HTML as a Mark of its Kind.
type Chip struct {
	Kind string // Button, Reply or Command
	Text string
	Link string // a Button's: where it leads, if a browser can go there
	Code string // a Button's: what it copies, shown after Text
}

// HTML is the chip inside a text's HTML.
func (c Chip) HTML() string {
	link := ""
	if canOpen(c.Link) {
		link = fmt.Sprintf(` data-href="%s"`, html.EscapeString(c.Link))
	}
	words := event.TextToHTML(c.Text)
	if c.Code != "" {
		words = strings.TrimSpace(words + " <code>" + event.TextToHTML(c.Code) + "</code>")
	}
	return fmt.Sprintf(`<span data-hachi="%s"%s>%s</span>`, c.Kind, link, words)
}

// AddChip puts a chip on a line of its own under the words of content.
func AddChip(content *event.MessageEventContent, c Chip) {
	if text := strings.TrimSpace(c.Text + " " + c.Code); text != "" {
		addLine(content, text, c.HTML(), true)
	}
}

// CallKind is the kind of a call between two people.
func CallKind(video, missed bool) Kind {
	switch {
	case video && missed:
		return VideoCallMissed
	case missed:
		return CallMissed
	case video:
		return VideoCall
	}
	return Call
}

// Length is how long a call was, as the words beside it ("5:03"): "" when nobody took it or nobody knows.
func Length(seconds int) string {
	switch {
	case seconds <= 0:
		return ""
	case seconds < 3600:
		return fmt.Sprintf("%d:%02d", seconds/60, seconds%60)
	}
	return fmt.Sprintf("%d:%02d:%02d", seconds/3600, seconds/60%60, seconds%60)
}

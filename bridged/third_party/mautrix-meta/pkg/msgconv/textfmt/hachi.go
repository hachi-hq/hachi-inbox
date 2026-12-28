package textfmt

import (
	"net/url"
	"regexp"
	"slices"
	"strings"

	"go.mau.fi/util/emojirunes"
	"maunium.net/go/mautrix/event"

	"github.com/hachi-hq/hachi-inbox/bridged/msgpart"
)

// Hachi patches shared by the two converters: links, button lines and the words of a card.

// WebLink is raw without Meta's redirect, or "" when a browser cannot open it (fbrpc://, instagram://).
func WebLink(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	if u.Path == "/l.php" && (u.Host == "l.facebook.com" || u.Host == "l.messenger.com" || u.Host == "l.instagram.com") {
		if to, err := url.Parse(u.Query().Get("u")); err == nil && to.Host != "" {
			u = to
		}
	}
	if u.Host == "" || u.Scheme != "https" && u.Scheme != "http" {
		return ""
	}
	return u.String()
}

// AddButton puts a button of the message on a line of its own. One that leads where the card does is the card.
func AddButton(content *event.MessageEventContent, title, action, card string) {
	if link := WebLink(action); link == "" || link != card {
		msgpart.AddChip(content, msgpart.Chip{Kind: msgpart.Button, Text: title, Link: link})
	}
}

var timerRegex = regexp.MustCompile(`^(.+?) turned (on|off) disappearing messages\.?$`)

// TimerLine reads the chat's own line about its timer: what it says, and who did it ("" for the owner). Only in English, and
// only when the line says nothing more; kind "" for every other line.
func TimerLine(line string) (kind msgpart.Kind, who string) {
	m := timerRegex.FindStringSubmatch(strings.TrimSpace(line))
	if m == nil {
		return "", ""
	}
	if kind = msgpart.TimerOff; m[2] == "on" {
		kind = msgpart.TimerOn
	}
	if m[1] == "You" {
		return kind, ""
	}
	return kind, m[1]
}

// OneEmoji says that text is one emoji alone: to a story, that is a reaction in any language.
func OneEmoji(text string) bool {
	count, joined := 0, false
	for _, r := range text {
		if r == '\u200d' || r == '\ufe0f' || r >= 0x1f3fb && r <= 0x1f3ff { // joiner, variation, skin colour
			joined = r == '\u200d'
			continue
		}
		if !joined {
			count++
		}
		joined = false
	}
	return count == 1 && emojirunes.IsOnlyEmojis(text)
}

// CardWords are the words of a card: the title, then all else it says, each once.
func CardWords(all ...string) (title, rest string) {
	var lines []string
	for _, line := range all {
		if line = strings.TrimSpace(line); line != "" && !slices.Contains(lines, line) {
			lines = append(lines, line)
		}
	}
	if len(lines) == 0 {
		return "", ""
	}
	return lines[0], strings.Join(lines[1:], "\n")
}

// PreviewImage gives a link preview the picture that was uploaded for it.
func PreviewImage(preview *event.BeeperLinkPreview, pic *event.MessageEventContent) {
	info := pic.GetInfo()
	preview.ImageURL = pic.URL
	preview.ImageSize = event.IntOrString(info.Size)
	preview.ImageWidth = event.IntOrString(info.Width)
	preview.ImageHeight = event.IntOrString(info.Height)
	preview.ImageType = info.MimeType
	preview.ImageEncryption = pic.File
	preview.ImageBlurhash = info.Blurhash
}

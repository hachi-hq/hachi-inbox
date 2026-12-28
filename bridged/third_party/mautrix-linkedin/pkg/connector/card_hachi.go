package connector

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/rs/zerolog"
	"maunium.net/go/mautrix/event"

	"github.com/hachi-hq/hachi-inbox/bridged/msgpart"
	"go.mau.fi/mautrix-linkedin/pkg/linkedingo"
)

// Hachi patch: one reader for every card that linkedingo has no type for. No such card was ever seen, so it reads by shape:
// what does not look like words, an address, a picture or a time is not shown.

// card is what a card says. A choice without a link can only be made in LinkedIn.
type card struct {
	lines   []cardLine
	picture *linkedingo.VectorImage
	at      time.Time // when it starts
	state   string
}

type cardLine struct {
	text, link string
	choice     bool
}

// wordKeys hold what a card says, in the order it is read.
var wordKeys = []string{"title", "name", "headline", "subtitle", "description", "text"}

func readCard(raw string) (c card) {
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.UseNumber()
	var value any
	if decoder.Decode(&value) == nil {
		c.read("", value, false)
	}
	return c
}

// read takes what stands under key. choice: it is inside a button or an option.
func (c *card) read(key string, value any, choice bool) {
	switch value := value.(type) {
	case []any:
		for _, item := range value {
			c.read(key, item, choice)
		}
	case map[string]any:
		c.readObject(value, choice)
	case string:
		if at, err := time.Parse(time.RFC3339, value); err == nil {
			c.startsAt(key, at)
		} else if lower := strings.ToLower(key); lower == "state" || lower == "status" {
			c.state = value
		}
	case json.Number:
		if ms, err := value.Int64(); err == nil && len(value) == 13 {
			c.startsAt(key, time.UnixMilli(ms))
		}
	}
}

func (c *card) startsAt(key string, at time.Time) {
	if key = strings.ToLower(key); strings.Contains(key, "start") || strings.Contains(key, "schedule") {
		c.at = at
	}
}

func (c *card) readObject(object map[string]any, choice bool) {
	if object["rootUrl"] != nil && object["artifacts"] != nil {
		var picture linkedingo.VectorImage
		if raw, err := json.Marshal(object); c.picture == nil && err == nil && json.Unmarshal(raw, &picture) == nil && len(picture.Artifacts) > 0 {
			c.picture = &picture
		}
		return
	}
	var lines []cardLine
	for _, key := range wordKeys {
		if text := wordsOf(object[key]); text != "" {
			lines = append(lines, cardLine{text: text, choice: choice && len(lines) == 0})
		}
	}
	keys := slices.Sorted(maps.Keys(object))
	for _, key := range keys {
		if link, ok := object[key].(string); ok && strings.HasSuffix(strings.ToLower(key), "url") && !isAside(key) && strings.HasPrefix(link, "https://") {
			if len(lines) == 0 {
				lines = append(lines, cardLine{text: link, choice: choice})
			}
			if lines[0].link == "" {
				lines[0].link = link
			}
		}
	}
	c.lines = append(c.lines, lines...)
	for _, key := range keys {
		if !isAside(key) && !(slices.Contains(wordKeys, key) && wordsOf(object[key]) != "") {
			c.read(key, object[key], choice || isChoice(key))
		}
	}
}

// wordsOf is a text, plain or as LinkedIn wraps it ({"text": ...}).
func wordsOf(value any) string {
	if wrapped, ok := value.(map[string]any); ok {
		value = wrapped["text"]
	}
	text, _ := value.(string)
	return strings.TrimSpace(text)
}

// isAside says that nothing under key is meant for the reader.
func isAside(key string) bool {
	lower := strings.ToLower(key)
	return strings.HasPrefix(key, "_") || strings.HasPrefix(key, "$") || lower == "id" || strings.HasSuffix(key, "Id") || strings.HasSuffix(lower, "urn") ||
		slices.ContainsFunc([]string{"tracking", "imageurl", "logourl", "iconurl", "thumbnailurl"}, func(word string) bool { return strings.Contains(lower, word) })
}

func isChoice(key string) bool {
	lower := strings.ToLower(key)
	return slices.ContainsFunc([]string{"option", "button", "action", "cta"}, func(word string) bool { return strings.Contains(lower, word) })
}

// addTo puts what the message's words do not say yet under them.
func (c card) addTo(content *event.MessageEventContent) {
	for _, line := range c.lines {
		if line.choice {
			msgpart.AddChip(content, msgpart.Chip{Kind: msgpart.Button, Text: line.text, Link: line.link})
		} else if line.link != "" || !strings.Contains(content.Body, line.text) {
			msgpart.AddLine(content, line.text, line.link)
		}
	}
}

// meetsNow says that a meeting's card is of one that began: it has a time or a state, and neither says that it is to come.
func (c card) meetsNow(now time.Time) bool {
	return (!c.at.IsZero() || c.state != "") && !c.at.After(now) && !strings.Contains(strings.ToUpper(c.state), "SCHEDULED")
}

var loggedShapes sync.Map

// logShape says once for each kind of card what it is made of: names and types, never a value.
func logShape(ctx context.Context, rc linkedingo.RenderContent) {
	if _, seen := loggedShapes.LoadOrStore(rc.Other, true); seen {
		return
	}
	var value any
	_ = json.Unmarshal([]byte(rc.OtherRaw), &value)
	zerolog.Ctx(ctx).Info().Str("card", rc.Other).Str("shape", shapeOf(value)).Msg("LinkedIn card without a type")
}

func shapeOf(value any) string {
	switch value := value.(type) {
	case nil:
		return "null"
	case []any:
		if len(value) == 0 {
			return "[]"
		}
		return "[" + shapeOf(value[0]) + "]"
	case map[string]any:
		var fields []string
		for _, key := range slices.Sorted(maps.Keys(value)) {
			fields = append(fields, key+":"+shapeOf(value[key]))
		}
		return "{" + strings.Join(fields, " ") + "}"
	}
	return fmt.Sprintf("%T", value)
}

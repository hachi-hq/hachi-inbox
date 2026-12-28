package slidetypes

import (
	"cmp"
	"encoding/json"
	"fmt"
	"net/url"
	"reflect"
	"slices"
	"strings"
)

// Hachi patches: the pictures of a card, and what a card has that no struct here names.

// Picture is a card's picture, nil without one. A shared profile's is the face beside its name; on a post or a story that is
// only its author's.
func (xma *XMAContent) Picture() *XMAPreviewImage {
	if xma == nil {
		return nil
	}
	if img := cmp.Or(xma.PreviewImage, xma.XMAPreviewImage); img != nil && img.URL != "" {
		return img
	}
	if xma.IsProfile() && xma.HeaderIcon != nil && xma.HeaderIcon.URL != "" {
		return &XMAPreviewImage{URL: xma.HeaderIcon.URL}
	}
	return nil
}

// IsProfile says that the card leads to a person's page: one name after the host.
func (xma *XMAContent) IsProfile() bool {
	u, err := url.Parse(xma.TargetURL)
	if err != nil || strings.TrimPrefix(u.Host, "www.") != "instagram.com" {
		return false
	}
	name := strings.Trim(u.Path, "/")
	return name != "" && !strings.Contains(name, "/") && !slices.Contains([]string{"p", "reel", "reels", "stories", "explore", "direct", "accounts"}, name)
}

// ExtraPictures are the addresses of the small pictures under a card.
func (xma *XMAContent) ExtraPictures() (urls []string) {
	if xma == nil {
		return nil
	}
	for _, info := range xma.PreviewExtraURLsInfo {
		if fields, ok := info.(map[string]any); ok {
			if link, _ := fields["url"].(string); link != "" {
				urls = append(urls, link)
			}
		}
	}
	return urls
}

func newCardFields(data []byte) []string {
	var content, card map[string]json.RawMessage
	_ = json.Unmarshal(data, &content)
	_ = json.Unmarshal(content["xma"], &card)
	fields := append(newFields("", content, MessageContentXMA{}, "__typename", "__isSlideMessageContent"), newFields("xma.", card, XMAContent{})...)
	slices.Sort(fields)
	return fields
}

// newFields are the fields of a JSON object that a struct has no name for, as "name:type". Never a value.
func newFields(prefix string, object map[string]json.RawMessage, known any, more ...string) (out []string) {
	for i, t := 0, reflect.TypeOf(known); i < t.NumField(); i++ {
		name, _, _ := strings.Cut(t.Field(i).Tag.Get("json"), ",")
		more = append(more, name)
	}
	for name, raw := range object {
		if slices.Contains(more, name) || string(raw) == "null" {
			continue
		}
		kind := "number"
		switch raw[0] {
		case '{':
			kind = "object"
		case '[':
			kind = "array"
		case '"':
			kind = "string"
		case 't', 'f':
			kind = "bool"
		}
		out = append(out, fmt.Sprintf("%s%s:%s", prefix, name, kind))
	}
	return out
}

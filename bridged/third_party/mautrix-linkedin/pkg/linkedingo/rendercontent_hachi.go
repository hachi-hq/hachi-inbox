package linkedingo

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"
)

// MustAnswer says that LinkedIn asks to accept or decline this message (an InMail). On a chat it is said of the InMail that
// began it, the message with a subject.
func (m Message) MustAnswer() bool {
	return hasActions(m.HostConversationActions) || m.Subject != "" && hasActions(m.Conversation.HostConversationActions)
}

func hasActions(raw json.RawMessage) bool {
	switch string(raw) {
	case "", "null", "[]", "{}":
		return false
	}
	return true
}

// Hachi patch: a card this package has no type for keeps its key and its JSON (Other, OtherRaw), and a card it cannot read is one
// of those: neither costs the message, or the page of messages, it came with.

func (rc *RenderContent) UnmarshalJSON(data []byte) error {
	type plain RenderContent
	var cards map[string]json.RawMessage
	if err := json.Unmarshal(data, &cards); err != nil {
		rc.Other = "unreadable"
		return nil
	}
	if json.Unmarshal(data, (*plain)(rc)) == nil && *rc != (RenderContent{}) {
		return nil
	}
	*rc = RenderContent{}
	for _, key := range slices.Sorted(maps.Keys(cards)) {
		if string(cards[key]) != "null" && !strings.HasPrefix(key, "_") && !strings.HasPrefix(key, "$") {
			rc.Other, rc.OtherRaw = key, string(cards[key])
			return nil
		}
	}
	return nil
}

package connector

import (
	"testing"

	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/networkid"
)

// Hachi test (bridged/third_party/README.md, task #602): an edit changes the part with the words, not the first picture.
func TestHachiAnEditGoesToTheWords(t *testing.T) {
	for _, c := range []struct {
		parts []networkid.PartID
		want  networkid.PartID
	}{
		{[]networkid.PartID{""}, ""},
		{[]networkid.PartID{"blob_attachment_0"}, "blob_attachment_0"},
		{[]networkid.PartID{"blob_attachment_0", "blob_attachment_1", "2"}, "2"},
		{[]networkid.PartID{"", "xma_attachment_0"}, ""},
		{[]networkid.PartID{"", "1", "2"}, "2"},
	} {
		var parts []*database.Message
		for _, id := range c.parts {
			parts = append(parts, &database.Message{PartID: id})
		}
		if got := wordsPart(parts).PartID; got != c.want {
			t.Errorf("%q: got %q, want %q", c.parts, got, c.want)
		}
	}
}

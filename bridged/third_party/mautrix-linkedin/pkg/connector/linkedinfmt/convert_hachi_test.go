package linkedinfmt

import (
	"context"
	"testing"

	"go.mau.fi/mautrix-linkedin/pkg/linkedingo"
)

// Hachi test (bridged/third_party/README.md, task #602): a mark after an emoji stands on its own words.
func TestHachiMarksCountUTF16(t *testing.T) {
	content, err := Parse(context.Background(), "👋 see this\n📅 now", []linkedingo.Attribute{
		{Start: 7, Length: 4, AttributeKind: linkedingo.AttributeKind{Hyperlink: &linkedingo.Hyperlink{URL: "https://x.example"}}},
		{Start: 15, Length: 3, AttributeKind: linkedingo.AttributeKind{Bold: &linkedingo.Bold{}}},
	}, FormatParams{})
	if want := "👋 see <a href='https://x.example'>this</a><br/>📅 <strong>now</strong>"; err != nil || content.FormattedBody != want {
		t.Errorf("%v %s", err, content.FormattedBody)
	}
}

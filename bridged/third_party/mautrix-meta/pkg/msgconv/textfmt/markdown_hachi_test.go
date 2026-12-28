package textfmt

import (
	"context"
	"testing"

	"maunium.net/go/mautrix/event"
)

// The signs of Messenger and WhatsApp, and Instagram's: there a single star or tilde is only itself.
func TestHachiSigns(t *testing.T) {
	for _, c := range []struct{ text, meta, ig string }{
		{"a **b c** d", "a <strong>b c</strong> d", "a <strong>b c</strong> d"},
		{"~~b~~", "<del>b</del>", "<del>b</del>"},
		{"*b*", "<strong>b</strong>", "*b*"},
		{"~b~", "<del>b</del>", "~b~"},
		{"_b_", "<em>b</em>", "<em>b</em>"},
		{"__init__", "<em>_init_</em>", "<em>_init_</em>"},
		{"***", "<strong>*</strong>", "***"},
		{"2*3*4 2**3**4", "2*3*4 2**3**4", "2*3*4 2**3**4"},
		{"**周六**早上", "<strong>周六</strong>早上", "<strong>周六</strong>早上"},
		{"我们*周六*早上，~不去~。", "我们<strong>周六</strong>早上，<del>不去</del>。", "我们*周六*早上，~不去~。"},
		{"そのペン_です_か", "そのペン<em>です</em>か", "そのペン<em>です</em>か"},
	} {
		if got := metaFormatToHTML(c.text, metaFormatRules); got != c.meta {
			t.Errorf("Messenger, %s: %s, want %s", c.text, got, c.meta)
		}
		if got := metaFormatToHTML(c.text, igFormatRules); got != c.ig {
			t.Errorf("Instagram, %s: %s, want %s", c.text, got, c.ig)
		}
	}
}

func TestHachiSignsWritten(t *testing.T) {
	bold := &event.MessageEventContent{Format: event.FormatHTML, FormattedBody: "<strong>a</strong> <em>b</em> <del>c</del>"}
	for want, parser := range map[string]*MatrixHTMLParser{"*a* _b_ ~c~": NewMatrixParser(nil), "**a** _b_ ~~c~~": NewIGMatrixParser(nil)} {
		if got, _ := parser.Parse(context.Background(), bold, nil); got != want {
			t.Errorf("%s, want %s", got, want)
		}
	}
}

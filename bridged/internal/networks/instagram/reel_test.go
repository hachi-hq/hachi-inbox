package instagram

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"go.mau.fi/mautrix-meta/pkg/messagix/responses"
	"go.mau.fi/mautrix-meta/pkg/metaid"
	"maunium.net/go/mautrix/bridgev2/database"

	"github.com/hachi-hq/hachi-inbox/bridged/internal/bridges"
)

func TestReelHelpers(t *testing.T) {
	if id, _ := shortcodeID("BA"); id != "64" {
		t.Fatalf("shortcode BA: %s", id)
	}
	if _, err := shortcodeID("not!code"); err == nil {
		t.Fatal("a shortcode with ! decoded")
	}
	if got := LinkExpiry("https://scontent.cdninstagram.com/v/a.mp4?oe=6912AB34&x=1"); !got.Equal(time.Unix(0x6912AB34, 0)) {
		t.Fatalf("expiry: %v", got)
	}
	if !LinkExpiry("https://scontent.cdninstagram.com/v/a.mp4").IsZero() {
		t.Fatal("an expiry from no oe")
	}

	// Which media a message shares: the preview's target, the fetched media's refresh meta, else the link's shortcode.
	pending := &database.Message{Metadata: &metaid.MessageMetadata{XMAFetchMeta: &metaid.XMAFetchMeta{TargetID: 42, TargetURL: "https://www.instagram.com/reel/DAbC/?carousel_share_child_media_id=7_42"}}}
	if id, code, child := reelTarget(pending, nil); id != "42" || code != "DAbC" || child != "7_42" {
		t.Fatalf("pending: %s %s %s", id, code, child)
	}
	dmm, _ := json.Marshal(map[string]any{"xma_target_id": 43, "xma_shortcode": "DEf", "url": "https://x"})
	fetched := &database.Message{Metadata: &metaid.MessageMetadata{XMAFetched: true, DirectMediaMeta: dmm}}
	if id, code, _ := reelTarget(fetched, nil); id != "43" || code != "DEf" {
		t.Fatalf("fetched: %s %s", id, code)
	}
	bare := &database.Message{Metadata: &metaid.MessageMetadata{}}
	if id, code, _ := reelTarget(bare, json.RawMessage(`{"external_url":"https://www.instagram.com/reel/BA/"}`)); id != "64" || code != "BA" {
		t.Fatalf("by link: %s %s", id, code)
	}
	if id, _, _ := reelTarget(bare, json.RawMessage(`{"body":"hi"}`)); id != "" {
		t.Fatalf("a plain message: %s", id)
	}

	// The largest video version; a picture has none.
	s, err := bestVideo(&responses.Items{VideoVersions: []responses.VideoVersions{{Width: 480, Height: 854, URL: "https://a.cdninstagram.com/small.mp4"}, {Width: 720, Height: 1280, URL: "https://a.cdninstagram.com/big.mp4?oe=6912AB34"}}})
	if err != nil || s.URL != "https://a.cdninstagram.com/big.mp4?oe=6912AB34" || s.Width != 720 || s.ExpiresAt.IsZero() {
		t.Fatalf("best: %+v %v", s, err)
	}
	if _, err = bestVideo(&responses.Items{}); !errors.Is(err, bridges.ErrNotAReel) {
		t.Fatalf("a picture: %v", err)
	}
}

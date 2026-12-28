package twitterfmt

import (
	"context"
	"testing"

	"go.mau.fi/mautrix-twitter/pkg/twittermeow/data/types"
)

// Hachi test: Chinese words that follow an address without a space are no part of it.
func TestAddressEndsAtChinese(t *testing.T) {
	msg := &types.MessageData{Text: "见https://x.example/a?b=1，地图在这", Entities: &types.Entities{URLs: []types.URLs{{Indices: []int{1, 24}}}}}
	want := `见<a href="https://x.example/a?b=1">https://x.example/a?b=1</a>，地图在这`
	if got := Parse(context.Background(), nil, msg); got.FormattedBody != want || got.Body != msg.Text {
		t.Fatalf("%s | %s", got.FormattedBody, got.Body)
	}
}

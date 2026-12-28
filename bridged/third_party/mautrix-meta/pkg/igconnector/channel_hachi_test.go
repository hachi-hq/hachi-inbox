package igconnector

// Hachi tests (bridged/third_party/README.md, task #602).

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/rs/zerolog"
	"gopkg.in/yaml.v3"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"

	"go.mau.fi/mautrix-meta/pkg/instameow/slidetypes"
	"go.mau.fi/mautrix-meta/pkg/metaid"
)

// In a broadcast channel only its admins write. A list of chats does not say that a chat is one: it stays one.
func TestHachiABroadcastChannel(t *testing.T) {
	main := &IGConnector{}
	if err := yaml.Unmarshal([]byte(`displayname_template: "{{.DisplayName}}"`), &main.Config); err != nil {
		t.Fatal(err)
	}
	ic := &IGClient{Main: main, UserLogin: &bridgev2.UserLogin{UserLogin: &database.UserLogin{ID: "1"}, Log: zerolog.Nop()}}
	portal := &bridgev2.Portal{Portal: &database.Portal{Metadata: &metaid.PortalMetadata{IGID: "5"}}}
	for _, c := range []struct {
		thread                   string
		onlyAdminsWrite, channel bool
	}{
		{`{"id":"5","thread_key":"5","is_group":true,"viewer":{}}`, false, false},
		{`{"id":"5","thread_key":"5","is_group":true,"viewer":{},"creator_broadcast_thread_data":{}}`, true, true},
		{`{"id":"5","thread_key":"5","is_group":true,"viewer":{}}`, false, true},
	} {
		var thread slidetypes.ThreadInfo
		if err := json.Unmarshal([]byte(c.thread), &thread); err != nil {
			t.Fatal(err)
		}
		info := ic.wrapChatInfo(&thread)
		info.ExtraUpdates(context.Background(), portal)
		writes := info.Members.PowerLevels.EventsDefault
		if got := writes != nil && *writes == powerAdmin; got != c.onlyAdminsWrite || portal.Metadata.(*metaid.PortalMetadata).IsChannel != c.channel {
			t.Errorf("%s: only admins write %v, channel %v", c.thread, got, portal.Metadata.(*metaid.PortalMetadata).IsChannel)
		}
	}
}

// An address that ran out is renewed for the small pictures of a part too, each its own.
func TestHachiPicturesAreRenewed(t *testing.T) {
	meta := &metaid.MessageMetadata{DirectMediaMeta: json.RawMessage(`{"url":"old"}`),
		Pictures: []json.RawMessage{json.RawMessage(`{"url":"old","part_index":1000}`), json.RawMessage(`{"url":"old","part_index":1001}`)}}
	updated := renewMedia(meta, map[string]string{"0": "https://x/song", "1001": "https://x/second"})
	got := string(meta.DirectMediaMeta) + string(meta.Pictures[0]) + string(meta.Pictures[1])
	if len(updated) != 2 || strings.Count(got, `"old"`) != 1 || !strings.Contains(string(meta.DirectMediaMeta), "song") || !strings.Contains(string(meta.Pictures[1]), "second") {
		t.Errorf("%d: %s", len(updated), got)
	}
}

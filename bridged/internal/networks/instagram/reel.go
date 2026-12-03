package instagram

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"go.mau.fi/mautrix-meta/pkg/igconnector"
	"go.mau.fi/mautrix-meta/pkg/messagix/responses"
	"go.mau.fi/mautrix-meta/pkg/metaid"
	"go.mau.fi/mautrix-meta/pkg/msgconv/mediadl"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"

	"github.com/hachi-hq/hachi-inbox/bridged/internal/bridges"
)

// reelStream is the playable video link of a shared reel (or video post): Instagram's media info, asked with the
// owner's own session (one API call, nothing downloaded), and the largest of its video versions. Which media: the
// target mautrix-meta kept on the message (XMAFetchMeta while it is a preview; the refresh meta once fetched whole),
// else the shortcode of the link it shares.
func reelStream(ctx context.Context, login *bridgev2.UserLogin, msg *database.Message, content json.RawMessage) (*bridges.Stream, error) {
	ic, ok := login.Client.(*igconnector.IGClient)
	if !ok || ic.Client == nil {
		return nil, bridgev2.ErrNotLoggedIn
	}
	mediaID, shortcode, child := reelTarget(msg, content)
	if mediaID == "" {
		return nil, bridges.ErrNotAReel
	}
	resp, err := ic.Client.FetchMedia(ctx, mediaID, shortcode)
	if err != nil {
		return nil, err
	} else if len(resp.Items) == 0 {
		return nil, fmt.Errorf("instagram gave no item for media %s", mediaID)
	}
	item := resp.Items[0]
	if child != "" {
		for _, sub := range item.CarouselMedia {
			if strings.Contains(sub.ID, child) {
				item = sub
				break
			}
		}
	}
	return bestVideo(item)
}

// bestVideo is the largest of an item's video versions; a picture has none (ErrNotAReel).
func bestVideo(item *responses.Items) (*bridges.Stream, error) {
	var best *responses.VideoVersions
	for i := range item.VideoVersions {
		v := &item.VideoVersions[i]
		if v.URL != "" && (best == nil || v.Width*v.Height > best.Width*best.Height) {
			best = v
		}
	}
	if best == nil {
		return nil, bridges.ErrNotAReel
	}
	return &bridges.Stream{URL: best.URL, MimeType: "video/mp4", Width: best.Width, Height: best.Height, ExpiresAt: LinkExpiry(best.URL)}, nil
}

// LinkExpiry is when an Instagram (Meta) CDN link stops working: its `oe` parameter, a hex Unix time. Zero when
// it has none.
func LinkExpiry(link string) time.Time {
	u, err := url.Parse(link)
	if err != nil {
		return time.Time{}
	}
	n, err := strconv.ParseInt(u.Query().Get("oe"), 16, 64)
	if err != nil || n <= 0 {
		return time.Time{}
	}
	return time.Unix(n, 0)
}

var shortcodeRe = regexp.MustCompile(`/(?:reels?|p|tv)/([A-Za-z0-9_-]+)/?`)

// reelTarget is the media ID (and shortcode, carousel child) a message shares.
func reelTarget(msg *database.Message, content json.RawMessage) (mediaID, shortcode, child string) {
	if meta, ok := msg.Metadata.(*metaid.MessageMetadata); ok && meta != nil {
		if f := meta.XMAFetchMeta; f != nil && f.TargetID != 0 && !f.IsStory {
			u, _ := url.Parse(f.TargetURL)
			if u != nil {
				if m := shortcodeRe.FindStringSubmatch(u.Path); m != nil {
					shortcode = m[1]
				}
				child = u.Query().Get("carousel_share_child_media_id")
			}
			return strconv.FormatInt(f.TargetID, 10), shortcode, child
		}
		for _, raw := range []json.RawMessage{meta.XMADirectMediaMeta, meta.DirectMediaMeta} {
			var dm mediadl.DirectMediaMeta
			if len(raw) > 0 && json.Unmarshal(raw, &dm) == nil && dm.XMATargetID != 0 {
				return strconv.FormatInt(dm.XMATargetID, 10), dm.XMAShortcode, dm.CarouselMediaID
			}
		}
	}
	// Only the link: its shortcode is the media ID in Instagram's base-64 alphabet (an 11-character one; a longer
	// one, a private post's, says nothing more).
	var c struct {
		ExternalURL string `json:"external_url"`
	}
	_ = json.Unmarshal(content, &c)
	if m := shortcodeRe.FindStringSubmatch(c.ExternalURL); m != nil && len(m[1]) <= 11 {
		if id, err := shortcodeID(m[1]); err == nil {
			return id, m[1], ""
		}
	}
	return "", "", ""
}

const shortcodeAlphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_"

// shortcodeID is the media ID a shortcode spells (base 64 in Instagram's alphabet).
func shortcodeID(code string) (string, error) {
	var n uint64
	for _, r := range code {
		i := strings.IndexRune(shortcodeAlphabet, r)
		if i < 0 {
			return "", errors.New("not a shortcode")
		}
		if n > (1<<64-1)/64 {
			return "", errors.New("shortcode too long")
		}
		n = n*64 + uint64(i)
	}
	return strconv.FormatUint(n, 10), nil
}

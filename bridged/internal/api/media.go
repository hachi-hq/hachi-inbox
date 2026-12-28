package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"maunium.net/go/mautrix"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/provisionutil"
	"maunium.net/go/mautrix/id"

	"github.com/hachi-hq/hachi-inbox/bridged/internal/bridges"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/store"
)

// fetchRetryAfter: a message whose media the network refused is not asked for again before this (each
// ask is a request to Instagram on the owner's account).
const fetchRetryAfter = 10 * time.Minute

// resolveMedia fetches the whole media of a message the bridge kept only a preview of: an Instagram
// reel or post in a chat's history, which mautrix-meta keeps as Instagram's picture and the link
// (marked com.beeper.unresolved_media) and fetches through the owner's own Instagram session only when
// asked, as Beeper's clients ask when one is shown. Instagram's public embed will not play many reels
// (licensed music, private accounts, age checks); the owner's session gets the video itself. Not
// Beeper's API: hachi-bridged's own, for the connector's message_media_resolve. The answer is the
// message as it is then (a reel: a video, its preview as posterImg, its link as text); a message with
// nothing to fetch is answered as it is.
func (a *API) resolveMedia(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	room, err := a.room(ctx, r.PathValue("chatID"))
	if err != nil {
		return err
	}
	e, err := a.message(ctx, room, r.PathValue("messageID"))
	if err != nil {
		return err
	}
	var c struct {
		Unresolved json.RawMessage `json:"com.beeper.unresolved_media"`
	}
	_ = json.Unmarshal([]byte(e.Content), &c)
	if len(c.Unresolved) > 0 && string(c.Unresolved) != "null" && !e.Deleted {
		if err := a.fetchMedia(ctx, room, e, c.Unresolved); err != nil {
			return err
		}
		if e, err = a.message(ctx, room, e.ID); err != nil {
			return err
		}
	}
	if b, err := a.roomBridge(room); err == nil && !e.Deleted {
		// iMessage: a file Messages keeps in iCloud only. It is then where the message's own link looks for it.
		if _, err := a.act(ctx, b, room, e, func(ctx context.Context, n bridges.Actor, ul *bridgev2.UserLogin, m *database.Message) error {
			return n.FetchFile(ctx, ul, m)
		}); err != nil {
			return err
		}
	}
	msgs, err := a.Views.Messages(ctx, room, []*store.Event{e})
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, msgs[0])
	return nil
}

// fetchMedia has the bridge fetch a message's media and put it in the message (bridgev2's resolve
// media: the network's ResolveMedia, then an edit the store takes quietly, keeping the edited time).
func (a *API) fetchMedia(ctx context.Context, room *store.Room, e *store.Event, unresolved json.RawMessage) error {
	unavailable := &HTTPError{http.StatusBadGateway, "MEDIA_UNAVAILABLE", "The network did not give this message's media"}
	if at, ok := a.fetchFailed.Load(e.ID); ok && time.Since(at.(time.Time)) < fetchRetryAfter {
		return unavailable
	}
	b, err := a.roomBridge(room)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	log := a.Log.With().Str("action", "resolve media").Str("chat_id", room.ID).Str("message_id", e.ID).Logger()
	_, err = provisionutil.ResolveMedia(log.WithContext(ctx), b.Login(room.Receiver), id.EventID(e.ID), &provisionutil.ReqResolveMedia{UnresolvedMedia: unresolved})
	if err == nil {
		a.fetchFailed.Delete(e.ID)
		return nil
	}
	var re mautrix.RespError
	if errors.As(err, &re) && re.ErrCode == mautrix.MUnrecognized.ErrCode {
		return &HTTPError{http.StatusUnprocessableEntity, "UNSUPPORTED", "This network does not fetch a message's media"}
	}
	a.fetchFailed.Store(e.ID, time.Now())
	log.Warn().Err(err).Msg("Failed to fetch a message's media")
	return unavailable
}

// A reel's link is used until this long before it expires, then looked up again; one with no known expiry, this long.
const (
	reelLinkMargin  = 5 * time.Minute
	reelLinkDefault = 30 * time.Minute
)

// reelLink is the answer of reel-stream (Beeper has no such route: hachi-bridged's own).
type reelLink struct {
	URL       string `json:"url"`
	MimeType  string `json:"mimeType,omitempty"`
	Width     int    `json:"width,omitempty"`
	Height    int    `json:"height,omitempty"`
	ExpiresAt string `json:"expiresAt,omitempty"`
	until     time.Time
}

// cdnHost: the only places a reel's link may point (Instagram's and Facebook's CDN, over https).
func cdnHost(link string) bool {
	u, err := url.Parse(link)
	if err != nil || u.Scheme != "https" || u.User != nil {
		return false
	}
	h := strings.ToLower(u.Hostname())
	return strings.HasSuffix(h, ".cdninstagram.com") || strings.HasSuffix(h, ".fbcdn.net")
}

// reelStream answers a shared reel's playable video link on Instagram's CDN, looked up with the owner's own
// session (no download, nothing kept but the link in memory until it nearly expires), for the owner's phone or
// page to stream straight from there: a reel starts in about a second instead of after two whole downloads
// (resolve-media's). NOT_A_REEL for a message sharing no video; a refusal is not asked again for 10 minutes.
func (a *API) reelStream(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	room, err := a.room(ctx, r.PathValue("chatID"))
	if err != nil {
		return err
	}
	e, err := a.message(ctx, room, r.PathValue("messageID"))
	if err != nil {
		return err
	}
	notReel := &HTTPError{http.StatusNotFound, "NOT_A_REEL", "This message shares no reel to play"}
	if v, ok := a.reelLinks.Load(e.ID); ok && time.Now().Before(v.(*reelLink).until) {
		writeJSON(w, http.StatusOK, v)
		return nil
	}
	if at, ok := a.fetchFailed.Load("reel:" + e.ID); ok && time.Since(at.(time.Time)) < fetchRetryAfter {
		return &HTTPError{http.StatusBadGateway, "MEDIA_UNAVAILABLE", "Instagram did not give this reel"}
	}
	b := a.Bridge(room.BridgeID)
	if b == nil || b.Net.ReelStream == nil || e.Deleted {
		return notReel
	}
	if b, err = a.roomBridge(room); err != nil {
		return err
	}
	login := b.Login(room.Receiver)
	msg, err := login.Bridge.DB.Message.GetPartByMXID(ctx, id.EventID(e.ID))
	if err != nil {
		return err
	} else if msg == nil {
		return notReel
	}
	lctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	log := a.Log.With().Str("action", "reel stream").Str("chat_id", room.ID).Str("message_id", e.ID).Logger()
	s, err := b.Net.ReelStream(log.WithContext(lctx), login, msg, json.RawMessage(e.Content))
	switch {
	case errors.Is(err, bridges.ErrNotAReel):
		return notReel
	case errors.Is(err, bridgev2.ErrNotLoggedIn):
		return &HTTPError{http.StatusConflict, "ACCOUNT_UNAVAILABLE", "The account of this chat is not connected"}
	case err == nil && !cdnHost(s.URL):
		err = errors.New("the link is not on Instagram's CDN")
	}
	if err != nil {
		a.fetchFailed.Store("reel:"+e.ID, time.Now())
		log.Warn().Err(err).Msg("Failed to look up a reel's link")
		return &HTTPError{http.StatusBadGateway, "MEDIA_UNAVAILABLE", "Instagram did not give this reel"}
	}
	link := &reelLink{URL: s.URL, MimeType: s.MimeType, Width: s.Width, Height: s.Height, until: time.Now().Add(reelLinkDefault)}
	if !s.ExpiresAt.IsZero() {
		link.ExpiresAt = s.ExpiresAt.UTC().Format("2006-01-02T15:04:05.000Z")
		link.until = s.ExpiresAt.Add(-reelLinkMargin)
	}
	a.reelLinks.Store(e.ID, link)
	writeJSON(w, http.StatusOK, link)
	return nil
}

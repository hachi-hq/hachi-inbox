// Hachi: what a message only points at: a story, a map, the picture of a bill, a blurred preview, a name, a channel's counts.
// A message is complete without any of it.
package connector

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/jpeg"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/rs/zerolog"
	"go.mau.fi/util/exmime"
	"maunium.net/go/mautrix"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/bridgev2/simplevent"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"

	"go.mau.fi/mautrix-telegram/pkg/gotd/telegram"
	"go.mau.fi/mautrix-telegram/pkg/gotd/tg"
	"go.mau.fi/mautrix-telegram/pkg/gotd/tgerr"

	"github.com/hachi-hq/hachi-inbox/bridged/msgpart"
	"github.com/hachi-hq/hachi-inbox/bridged/third_party/mautrix-telegram/pkg/connector/ids"
	"github.com/hachi-hq/hachi-inbox/bridged/third_party/mautrix-telegram/pkg/connector/media"
)

const (
	askTime  = 8 * time.Second // for one answer of Telegram
	restTime = time.Minute     // without a question, after an answer that did not come (longer when Telegram says so)
	postWait = time.Minute     // between two writes of a post's counts
)

type extras struct {
	restUntil atomic.Int64

	postsLock sync.Mutex
	posts     map[networkid.MessageID]msgpart.Post // the counts that are not written yet
}

// ask is Telegram's answer to a question that a message can do without. When Telegram is slow or wants us to wait, nothing is
// asked for a while: the messages behind this one do not wait for it too.
func ask[T any](ctx context.Context, tc *TelegramClient, question func(context.Context) (T, error)) (answer T, ok bool) {
	if ctx.Value(askNothing{}) != nil || time.Now().UnixNano() < tc.extras.restUntil.Load() {
		return answer, false
	}
	ctx, cancel := context.WithTimeout(ctx, askTime)
	defer cancel()
	answer, err := question(ctx)
	if err == nil {
		return answer, true
	}
	if wait, flood := tgerr.AsFloodWait(err); flood || ctx.Err() != nil {
		tc.extras.restUntil.Store(time.Now().Add(max(wait, restTime)).UnixNano())
	}
	zerolog.Ctx(ctx).Warn().Err(err).Msg("Failed to get what a message points at")
	return answer, false
}

// askNothing in a context: only what the message itself says is wanted.
type askNothing struct{}

// isSame says that an edit changes nothing of the message (a reaction in a direct chat comes as one). It asks nothing and keeps
// no picture: an edit may come for every press of a button.
func (tc *TelegramClient) isSame(ctx context.Context, portal *bridgev2.Portal, intent bridgev2.MatrixAPI, existing []*database.Message, msg *tg.Message) bool {
	if len(existing) != 1 {
		return false
	}
	now, err := tc.convertToMatrix(context.WithValue(ctx, askNothing{}, true), portal, intent, msg)
	return err == nil && bytes.Equal(existing[0].Metadata.(*MessageMetadata).ContentHash, now.Parts[0].DBMetadata.(*MessageMetadata).ContentHash)
}

// fetchStory gets story number of peer, unless the message brought it. It does not mark the story as seen.
func (tc *TelegramClient) fetchStory(ctx context.Context, peer tg.PeerClass, number int, brought tg.StoryItemClass) (tg.StoryItemClass, error) {
	switch brought.(type) {
	case *tg.StoryItem, *tg.StoryItemDeleted:
		return brought, nil
	}
	var input tg.InputPeerClass = &tg.InputPeerSelf{}
	if !isUser(peer, tc.telegramUserID) {
		var err error
		if input, _, err = tc.inputPeerForPortalID(ctx, tc.makePortalKeyFromPeer(peer, 0).ID); err != nil {
			return nil, err
		}
	}
	found, err := tc.client.API().StoriesGetStoriesByID(ctx, &tg.StoriesGetStoriesByIDRequest{Peer: input, ID: []int{number}})
	if err != nil {
		return nil, err
	}
	for _, s := range found.Stories {
		if s, ok := s.(*tg.StoryItem); ok && s.ID == number {
			return s, nil
		}
	}
	return brought, nil
}

// withStory is m with its story in it, if we may see it.
func (tc *TelegramClient) withStory(ctx context.Context, m *tg.MessageMediaStory) *tg.MessageMediaStory {
	story, ok := ask(ctx, tc, func(ctx context.Context) (tg.StoryItemClass, error) { return tc.fetchStory(ctx, m.Peer, m.ID, m.Story) })
	if !ok {
		return m
	}
	with := *m
	with.Story = story
	return &with
}

// storyMedia is the picture or video of m's story, for a download of it.
func (tc *TelegramClient) storyMedia(ctx context.Context, m *tg.MessageMediaStory) (tg.MessageMediaClass, error) {
	story, err := tc.fetchStory(ctx, m.Peer, m.ID, m.Story)
	if err != nil {
		return nil, err
	}
	if s, ok := story.(*tg.StoryItem); ok {
		return s.Media, nil
	}
	return nil, mautrix.MNotFound.WithMessage("The story is no longer available on Telegram")
}

// storyReply is what a reply to a story is about.
func (tc *TelegramClient) storyReply(ctx context.Context, portal *bridgev2.Portal, intent bridgev2.MatrixAPI, to *tg.MessageReplyStoryHeader) *msgpart.Quote {
	about := &msgpart.Quote{Of: msgpart.OfStory}
	if isUser(to.Peer, tc.telegramUserID) {
		about.How = msgpart.HowMine
	}
	if story, _ := tc.withStory(ctx, &tg.MessageMediaStory{Peer: to.Peer, ID: to.StoryID}).Story.(*tg.StoryItem); story != nil {
		about.Text = story.Caption
		if file := smallFile(tc.client.API(), story.Media); file != nil {
			if data, ok := ask(ctx, tc, file.DownloadBytes); ok {
				if url, info := keepPicture(ctx, portal, intent, data); url != "" {
					about.Picture = &msgpart.Picture{URL: string(url), Width: info.Width, Height: info.Height}
				}
			}
		}
	}
	return about
}

// smallFile is the size of a picture, or of the still of a video, that is nearest to a small one. nil: it has none.
func smallFile(api *tg.Client, m tg.MessageMediaClass) *media.ReadyTransferer {
	small := func(sizes []tg.PhotoSizeClass) []tg.PhotoSizeClass {
		type sized interface{ GetW() int }
		sizes = slices.DeleteFunc(slices.Clone(sizes), func(s tg.PhotoSizeClass) bool { _, ok := s.(sized); return !ok })
		if len(sizes) == 0 {
			return nil
		}
		return []tg.PhotoSizeClass{slices.MinFunc(sizes, func(a, b tg.PhotoSizeClass) int {
			return cmp.Compare(max(a.(sized).GetW(), 240), max(b.(sized).GetW(), 240)) // "x" and up are for the whole screen
		})}
	}
	switch m := m.(type) {
	case *tg.MessageMediaPhoto:
		if photo, ok := m.Photo.(*tg.Photo); ok {
			one := *photo
			if one.Sizes = small(photo.Sizes); one.Sizes != nil {
				return media.NewTransferer(api).WithPhoto(&one)
			}
		}
	case *tg.MessageMediaDocument:
		if doc, ok := m.Document.(*tg.Document); ok {
			one := *doc
			if one.Thumbs = small(doc.Thumbs); one.Thumbs != nil {
				return media.NewTransferer(api).WithDocument(&one, true)
			}
		}
	}
	return nil
}

// picture is the picture or video of a message that is a card, nil for none.
func (tc *TelegramClient) picture(ctx context.Context, portal *bridgev2.Portal, intent bridgev2.MatrixAPI, msg *tg.Message, card tg.MessageMediaClass) *bridgev2.ConvertedMessagePart {
	var data []byte
	switch m := card.(type) {
	case *tg.MessageMediaStory:
		if story, ok := m.Story.(*tg.StoryItem); ok {
			if part, _ := tc.convertMediaRequiringUpload(ctx, portal, intent, msg, story.Media, false); part.Content.MsgType != event.MsgNotice {
				return part
			}
		}
	case *tg.MessageMediaInvoice:
		if photo, ok := m.Photo.(*tg.WebDocument); ok {
			data = tc.webFile(ctx, &tg.InputWebFileLocation{URL: photo.URL, AccessHash: photo.AccessHash})
		}
	case *tg.MessageMediaPaidMedia:
		if len(m.ExtendedMedia) > 0 {
			if preview, ok := m.ExtendedMedia[0].(*tg.MessageExtendedMediaPreview); ok {
				if thumb, ok := preview.Thumb.(*tg.PhotoStrippedSize); ok {
					data = unstrip(thumb.Bytes)
				}
			}
		}
	}
	url, info := keepPicture(ctx, portal, intent, data)
	if url == "" {
		return nil
	}
	name := "image" + exmime.ExtensionFromMimetype(info.MimeType)
	return &bridgev2.ConvertedMessagePart{Type: event.EventMessage, Content: &event.MessageEventContent{MsgType: event.MsgImage, Body: name, FileName: name, URL: url, Info: info}}
}

// mapPicture is Telegram's own map of a place: no other company is told where it is. A live place has one until it moves (each
// move is an edit).
func (tc *TelegramClient) mapPicture(ctx context.Context, portal *bridgev2.Portal, intent bridgev2.MatrixAPI, msg *tg.Message) *event.FileInfo {
	g, ok := msg.Media.(hasGeo)
	if _, live := msg.Media.(*tg.MessageMediaGeoLive); !ok || live && msg.EditDate != 0 {
		return nil
	}
	point, ok := g.GetGeo().(*tg.GeoPoint)
	if !ok {
		return nil
	}
	url, info := keepPicture(ctx, portal, intent, tc.webFile(ctx, &tg.InputWebFileGeoPointLocation{
		GeoPoint: &tg.InputGeoPoint{Lat: point.Lat, Long: point.Long}, AccessHash: point.AccessHash, W: 480, H: 240, Zoom: 15, Scale: 2,
	}))
	if url == "" {
		return nil
	}
	return &event.FileInfo{ThumbnailURL: url, ThumbnailInfo: info}
}

// webFile is a file that Telegram gets from the web for us, up to one part (1 MiB). nil: none, or a larger one.
func (tc *TelegramClient) webFile(ctx context.Context, at tg.InputWebFileLocationClass) []byte {
	file, ok := ask(ctx, tc, func(ctx context.Context) (*tg.UploadWebFile, error) {
		return tc.client.API().UploadGetWebFile(atWebFiles(ctx, tc.client.Config()), &tg.UploadGetWebFileRequest{Location: at, Limit: 1 << 20})
	})
	if !ok || file.Size > len(file.Bytes) {
		return nil
	}
	return file.Bytes
}

// atWebFiles sends a question to the data centre that has the files from the web. The account's own needs no other login.
func atWebFiles(ctx context.Context, cfg tg.Config) context.Context {
	if cfg.WebfileDCID == cfg.ThisDC {
		return ctx
	}
	return context.WithValue(ctx, telegram.InvokeContextKeyDC, &cfg.WebfileDCID)
}

// bought is the pictures and videos of paid media, once they are paid for. Before, Telegram sends only previews.
func bought(m tg.MessageMediaClass) (items []tg.MessageMediaClass) {
	paid, ok := m.(*tg.MessageMediaPaidMedia)
	if !ok {
		return nil
	}
	for _, item := range paid.ExtendedMedia {
		item, ok := item.(*tg.MessageExtendedMedia)
		if !ok {
			return nil
		}
		items = append(items, item.Media)
	}
	return items
}

// boughtItem is the item of paid media with this photo, video or document, for a download of it.
func boughtItem(m *tg.MessageMediaPaidMedia, mediaID int64) (tg.MessageMediaClass, error) {
	for _, item := range bought(m) {
		switch item := item.(type) {
		case *tg.MessageMediaPhoto:
			if item.Photo != nil && item.Photo.GetID() == mediaID || item.Video != nil && item.Video.GetID() == mediaID {
				return item, nil
			}
		case *tg.MessageMediaDocument:
			if item.Document != nil && item.Document.GetID() == mediaID {
				return item, nil
			}
		}
	}
	return nil, mautrix.MNotFound.WithMessage("Media is no longer available on Telegram")
}

// onPaidMedia shows what was paid for in place of its preview.
func (tc *TelegramClient) onPaidMedia(ctx context.Context, update *tg.UpdateMessageExtendedMedia) error {
	if len(bought(&tg.MessageMediaPaidMedia{ExtendedMedia: update.ExtendedMedia})) == 0 {
		return nil
	}
	peerType, peerID, _, err := ids.ParsePortalID(tc.makePortalKeyFromPeer(update.Peer, 0).ID)
	if err != nil {
		return err
	}
	msg, err := tc.refetchMessage(ctx, peerType, peerID, update.MsgID)
	if err != nil {
		return err
	}
	return tc.onMessageEdit(ctx, &tg.UpdateEditMessage{Message: msg})
}

// unstrip makes a JPEG of Telegram's stripped one: its height, its width and its data, without the header that all of them share,
// which is a usual one of quality 20.
func unstrip(stripped []byte) []byte {
	if len(stripped) < 4 || stripped[0] != 1 {
		return nil
	}
	var file bytes.Buffer
	blank := image.NewRGBA(image.Rect(0, 0, int(stripped[2]), int(stripped[1])))
	if err := jpeg.Encode(&file, blank, &jpeg.Options{Quality: 20}); err != nil {
		return nil
	}
	const scan = "\xff\xda\x00\x0c\x03\x01\x00\x02\x11\x03\x11\x00\x3f\x00"
	header, _, ok := bytes.Cut(file.Bytes(), []byte(scan))
	if !ok {
		return nil
	}
	return slices.Concat(header, []byte(scan), stripped[3:], []byte("\xff\xd9"))
}

// keepPicture stores data if it is a picture.
func keepPicture(ctx context.Context, portal *bridgev2.Portal, intent bridgev2.MatrixAPI, data []byte) (id.ContentURIString, *event.FileInfo) {
	info := &event.FileInfo{MimeType: http.DetectContentType(data), Size: len(data)}
	if !strings.HasPrefix(info.MimeType, "image/") || ctx.Value(askNothing{}) != nil {
		return "", nil
	}
	if size, _, err := image.DecodeConfig(bytes.NewReader(data)); err == nil {
		info.Width, info.Height = size.Width, size.Height
	}
	url, _, err := intent.UploadMedia(ctx, portal.MXID, data, "", info.MimeType)
	if err != nil {
		zerolog.Ctx(ctx).Err(err).Msg("Failed to keep a picture")
		return "", nil
	}
	return url, info
}

// peerName is the name of a person or a channel that a message gives the number of, "" when nobody knows it.
func (tc *TelegramClient) peerName(ctx context.Context, peer tg.PeerClass) string {
	switch peer.(type) {
	case *tg.PeerUser, *tg.PeerChannel:
	default:
		return ""
	}
	ghost, err := tc.main.Bridge.GetGhostByID(ctx, tc.getPeerSender(peer).Sender)
	if err != nil {
		zerolog.Ctx(ctx).Err(err).Msg("Failed to get the one a message names")
		return ""
	}
	if ghost.Name == "" {
		if info, ok := ask(ctx, tc, func(ctx context.Context) (*bridgev2.UserInfo, error) { return tc.GetUserInfo(ctx, ghost) }); ok && info != nil {
			ghost.UpdateInfo(ctx, info)
		}
	}
	return ghost.Name
}

// winners is the names of those we know.
func (tc *TelegramClient) winners(ctx context.Context, userIDs []int64) string {
	var names []string
	for _, userID := range userIDs {
		if ghost, err := tc.main.Bridge.GetExistingGhostByID(ctx, ids.MakeUserID(userID)); err == nil && ghost != nil && ghost.Name != "" {
			names = append(names, ghost.Name)
		}
	}
	return strings.Join(names, ", ")
}

// post is a channel's post with its counts and the one who signed it.
func (tc *TelegramClient) post(ctx context.Context, msg *tg.Message) *msgpart.Post {
	post := tc.postCounts(ctx, msg)
	if post.By = msg.PostAuthor; post.By == "" {
		post.By = tc.peerName(ctx, msg.FromID)
	}
	return &post
}

func (tc *TelegramClient) postCounts(ctx context.Context, msg *tg.Message) msgpart.Post {
	post := msgpart.Post{Reactions: tc.reactionCounts(ctx, msg.Reactions)}
	if n, ok := msg.GetViews(); ok {
		post.Views = count(n)
	}
	if n, ok := msg.GetForwards(); ok {
		post.Forwards = count(n)
	}
	return post
}

func count(n int) *int64 { c := int64(n); return &c }

// reactionCounts is how many people gave each reaction, where Telegram does not say who. The others are reactions of their own.
func (tc *TelegramClient) reactionCounts(ctx context.Context, reactions tg.MessageReactions) []msgpart.Count {
	counts := []msgpart.Count{}
	if reactions.CanSeeList || len(reactions.RecentReactions) > 0 {
		return counts
	}
	var customIDs []int64
	for _, r := range reactions.Results {
		if custom, ok := r.Reaction.(*tg.ReactionCustomEmoji); ok {
			customIDs = append(customIDs, custom.DocumentID)
		}
	}
	custom := plainEmojis(ctx, tc.client.API(), customIDs)
	for _, r := range reactions.Results {
		if _, emoji, err := computeEmojiAndID(r.Reaction, custom); err == nil {
			counts = append(counts, msgpart.Count{Key: emoji, Count: int64(r.Count)})
		}
	}
	return counts
}

// recount writes the counts of a post, together with the others that come in the next minute. nil in now: not said.
func (tc *TelegramClient) recount(peer tg.PeerClass, number int, now msgpart.Post) {
	channel, ok := peer.(*tg.PeerChannel)
	if !ok {
		return
	}
	messageID := ids.MakeMessageID(channel, number)
	x := &tc.extras
	x.postsLock.Lock()
	defer x.postsLock.Unlock()
	was, waits := x.posts[messageID]
	if x.posts == nil {
		x.posts = map[networkid.MessageID]msgpart.Post{}
	}
	x.posts[messageID] = newer(was, now)
	if !waits {
		time.AfterFunc(postWait, func() {
			x.postsLock.Lock()
			post := x.posts[messageID]
			delete(x.posts, messageID)
			x.postsLock.Unlock()
			tc.main.Bridge.QueueRemoteEvent(tc.userLogin, tc.postEdit(channel, messageID, post))
		})
	}
}

func newer(was, now msgpart.Post) msgpart.Post {
	was.Views, was.Forwards = cmp.Or(now.Views, was.Views), cmp.Or(now.Forwards, was.Forwards)
	if now.Reactions != nil {
		was.Reactions = now.Reactions
	}
	return was
}

// postEdit puts new counts on the post that we have, and changes nothing else of it.
func (tc *TelegramClient) postEdit(channel *tg.PeerChannel, messageID networkid.MessageID, now msgpart.Post) *simplevent.Message[msgpart.Post] {
	return &simplevent.Message[msgpart.Post]{
		EventMeta: simplevent.EventMeta{
			Type:      bridgev2.RemoteEventEdit,
			PortalKey: tc.makePortalKeyFromPeer(channel, 0),
			Sender:    tc.getPeerSender(channel),
		},
		ID: messageID, TargetMessage: messageID, Data: now,
		ConvertEditFunc: func(ctx context.Context, portal *bridgev2.Portal, _ bridgev2.MatrixAPI, existing []*database.Message, now msgpart.Post) (*bridgev2.ConvertedEdit, error) {
			if portal.Metadata.(*PortalMetadata).IsSuperGroup {
				return nil, fmt.Errorf("%w (not a post)", bridgev2.ErrIgnoringRemoteEvent)
			}
			evt, err := portal.Bridge.Bot.GetEvent(ctx, portal.MXID, existing[0].MXID)
			if err != nil {
				return nil, fmt.Errorf("%w (failed to get the post: %w)", bridgev2.ErrIgnoringRemoteEvent, err)
			}
			content, ok := evt.Content.Parsed.(*event.MessageEventContent)
			if !ok {
				return nil, fmt.Errorf("%w (the post is gone)", bridgev2.ErrIgnoringRemoteEvent)
			}
			var said struct {
				Content msgpart.Content `json:"im.hachi.content"`
			}
			part := &bridgev2.ConvertedMessagePart{}
			if err = cmp.Or(json.Unmarshal(evt.Content.VeryRaw, &part.Extra), json.Unmarshal(evt.Content.VeryRaw, &said)); err != nil {
				return nil, err
			}
			post := newer(*cmp.Or(said.Content.Post, &msgpart.Post{}), now)
			said.Content.Post = &post
			msgpart.Say(part, said.Content)
			return &bridgev2.ConvertedEdit{ModifiedParts: []*bridgev2.ConvertedEditPart{{
				Part: existing[0], Type: evt.Type, Content: content, Extra: part.Extra,
				TopLevelExtra: map[string]any{"com.beeper.dont_render_edited": true},
			}}}, nil
		},
	}
}

package send

import (
	"context"
	"encoding/json"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"

	"github.com/hachi-hq/hachi-inbox/bridged/internal/localmatrix"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/mediacache"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/store"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/views"
)

// fit makes a request's file one the chat's network takes, by the network's own table (the one bridgev2 checks later, whose
// refusal says no reason a person can read). An iPhone photo (HEIC) goes as a JPEG where the network takes no HEIC
// (Instagram), and a type that its kind lacks goes as a plain file (X's voice notes). Refused, before anything is kept: the
// network takes no such file.
func (s *Sender) fit(ctx context.Context, room *store.Room, req Request) (Request, error) {
	if req.Upload == nil {
		return req, nil
	}
	portal, caps := s.table(ctx, room)
	if portal == nil {
		return req, nil
	}
	files := caps.File
	if takes(files, Content(req)) {
		return req, nil
	}
	if req.AsFile = true; takes(files, Content(req)) {
		return req, nil
	}
	req.AsFile = false
	app := portal.Bridge.Network.GetName().DisplayName
	_, mime := req.file()
	picture := files[event.MsgImage]
	if mime != "image/heic" && mime != "image/heif" || picture == nil || picture.GetMimeSupport("image/jpeg").Reject() {
		return req, &Refused{Reason: string(event.MessageStatusUnsupported), Message: app + " does not take this kind of file"}
	}
	made, err := s.jpeg(ctx, room, req, picture.MaxSize)
	if err != nil {
		s.Log.Warn().Err(err).Msg("Failed to make a HEIC picture a JPEG")
		return req, &Refused{Reason: string(event.MessageStatusUnsupported), Message: app + " does not take HEIC photos, and this one could not be made a JPEG", Err: err}
	}
	return made, nil
}

// table is a chat's portal and what its network takes there; nil when that is not known now.
func (s *Sender) table(ctx context.Context, room *store.Room) (*bridgev2.Portal, *event.RoomFeatures) {
	b, login := s.login(room)
	if login == nil || login.Client == nil {
		return nil, nil
	}
	portal, err := b.BR.GetPortalByMXID(ctx, id.RoomID(room.ID))
	if err != nil || portal == nil {
		return nil, nil
	}
	return portal, login.Client.GetCapabilities(ctx, portal)
}

// factsIn is how long Facts waits: Telegram may ask its server for the reactions of the day.
const factsIn = 3 * time.Second

// maxReactions is the protocol's CHAT_REACTIONS_MAX.
const maxReactions = 300

// kinds are the names that the page has for a table's.
var kinds = map[string]event.CapabilityMsgType{"picture": event.MsgImage, "video": event.MsgVideo, "audio": event.MsgAudio, "file": event.MsgFile}

// Facts adds to f what a chat's network takes there, as fit sees it.
func (s *Sender) Facts(ctx context.Context, room *store.Room, f *views.Facts) {
	ctx, cancel := context.WithTimeout(ctx, factsIn)
	defer cancel()
	answer := make(chan *event.RoomFeatures, 1)
	go func() {
		_, caps := s.table(ctx, room)
		answer <- caps
	}()
	var caps *event.RoomFeatures
	select {
	case caps = <-answer:
	case <-ctx.Done():
	}
	if caps == nil {
		return
	}
	f.TextMax = caps.MaxTextLength
	if caps.Reaction.Reject() {
		f.Reactions = &[]string{}
	} else if n := len(caps.AllowedReactions); n > 0 {
		list := caps.AllowedReactions[:min(n, maxReactions)]
		f.Reactions = &list
	}
	f.Files = map[string]views.Files{}
	for name, kind := range kinds {
		table := caps.File[kind]
		if table == nil {
			continue
		}
		types := []string{}
		for mime, level := range table.MimeTypes {
			if !level.Reject() && !strings.Contains(mime, ";") {
				types = append(types, mime)
			}
		}
		if name == "picture" && !table.GetMimeSupport("image/jpeg").Reject() && mediacache.AsJPEG("image/heic", "") {
			for _, mime := range []string{"image/heic", "image/heif"} {
				if file := caps.File[event.MsgFile]; file == nil || file.GetMimeSupport(mime).Reject() {
					types = append(types, mime)
				}
			}
		}
		slices.Sort(types)
		f.Files[name] = views.Files{Types: slices.Compact(types), Max: table.MaxSize}
	}
}

// takes: the network's table has this kind of file, of this type.
func takes(files event.FileFeatureMap, c *event.MessageEventContent) bool {
	f, ok := files[c.GetCapMsgType()]
	return ok && (c.Info.MimeType == "" || !f.GetMimeSupport(c.Info.MimeType).Reject())
}

// jpeg is the request with its HEIC picture as a JPEG of at most max bytes (0: any size), a media file of its own.
func (s *Sender) jpeg(ctx context.Context, room *store.Room, req Request, max int64) (Request, error) {
	media, err := s.Store.GetMedia(ctx, req.Upload.MXC)
	if err != nil {
		return req, err
	}
	data, err := mediacache.HEICToJPEG(ctx, media.Path, max)
	if err != nil {
		return req, err
	}
	name, _ := req.file()
	name = strings.TrimSuffix(name, filepath.Ext(name)) + ".jpg"
	uri, err := localmatrix.SaveMedia(ctx, s.Store, id.RoomID(room.ID), data, name, "image/jpeg")
	if err != nil {
		return req, err
	}
	req.Upload = &store.Upload{ID: req.Upload.ID, MXC: string(uri), Name: name, Mime: "image/jpeg", Size: int64(len(data))}
	req.FileName, req.MimeType = name, "image/jpeg"
	return req, nil
}

// measure says how long an audio or a video is, and a video's size as it is shown. The apps on the other side show what the
// message says of itself. A file that cannot be read goes without.
func (s *Sender) measure(ctx context.Context, content *event.MessageEventContent) {
	if content.MsgType != event.MsgAudio && content.MsgType != event.MsgVideo {
		return
	}
	media, err := s.Store.GetMedia(ctx, string(content.URL))
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	raw, err := exec.CommandContext(ctx, "ffprobe", "-v", "error", "-print_format", "json",
		"-show_entries", "format=duration:stream=width,height:stream_side_data=rotation", media.Path).Output()
	var said struct {
		Format struct {
			Duration float64 `json:"duration,string"`
		} `json:"format"`
		Streams []struct {
			Width  int `json:"width"`
			Height int `json:"height"`
			Side   []struct {
				Rotation float64 `json:"rotation"`
			} `json:"side_data_list"`
		} `json:"streams"`
	}
	if err == nil {
		err = json.Unmarshal(raw, &said)
	}
	if err != nil {
		s.Log.Warn().Err(err).Msg("Failed to measure an audio or a video (it goes without its length)")
		return
	}
	content.Info.Duration = int(said.Format.Duration * 1000)
	for _, v := range said.Streams {
		if content.MsgType != event.MsgVideo || v.Width == 0 {
			continue
		}
		content.Info.Width, content.Info.Height = v.Width, v.Height
		for _, side := range v.Side {
			if int(side.Rotation)%180 != 0 { // a phone's video lies on its side in the file
				content.Info.Width, content.Info.Height = v.Height, v.Width
			}
		}
		return
	}
}

// still gives a video its first frame as its thumbnail: what a chat shows before the video plays, here and on the other
// side (WhatsApp, Messenger). A video without a size could not be read, and one whose frame cannot be made goes without.
func (s *Sender) still(ctx context.Context, room *store.Room, content *event.MessageEventContent) {
	if content.MsgType != event.MsgVideo || content.Info.Width == 0 {
		return
	}
	media, err := s.Store.GetMedia(ctx, string(content.URL))
	if err != nil {
		return
	}
	data, err := mediacache.VideoStill(ctx, media.Path, content.Info.Width, content.Info.Height)
	if err == nil {
		content.Info.ThumbnailURL, err = localmatrix.SaveMedia(ctx, s.Store, id.RoomID(room.ID), data, "still.jpg", "image/jpeg")
	}
	if err != nil {
		s.Log.Warn().Err(err).Msg("Failed to make a video's still (it goes without one)")
		return
	}
	content.Info.ThumbnailInfo = &event.FileInfo{MimeType: "image/jpeg", Size: len(data)}
}

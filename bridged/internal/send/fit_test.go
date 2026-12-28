package send

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image/jpeg"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"

	"github.com/hachi-hq/hachi-inbox/bridged/internal/localmatrix"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/store"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/views"
)

// pictures is Instagram's table, in short: pictures of these types and no other file.
func pictures(max int64) event.FileFeatureMap {
	full := event.CapLevelFullySupported
	return event.FileFeatureMap{event.MsgImage: {MimeTypes: map[string]event.CapabilitySupportLevel{"image/jpeg": full, "image/png": full}, Caption: full, MaxSize: max}}
}

func (w *world) upload(name, mime string) *store.Upload {
	w.t.Helper()
	uri, err := localmatrix.SaveMedia(context.Background(), w.st, "", []byte("bytes"), name, mime)
	if err != nil {
		w.t.Fatal(err)
	}
	return &store.Upload{ID: "u-" + name, MXC: string(uri), Name: name, Mime: mime, Size: 5}
}

// tool puts a heif-convert of this script first on PATH.
func tool(t *testing.T, script string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "heif-convert"), []byte("#!/bin/sh\n"+script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
}

func TestHEICGoesAsJPEGWhereTheNetworkTakesNone(t *testing.T) {
	w := newWorld(t)
	w.net.files = pictures(10)
	tool(t, `[ "$2" = 90 ] && printf 'far too large' > "$4" || printf "jpeg$2" > "$4"`)
	w.start()
	ctx := context.Background()
	req := Request{Upload: w.upload("IMG_1.HEIC", "image/heic"), IdemKey: "k"}
	eventID, err := w.sender().Send(ctx, w.room, req, yes)
	if err != nil {
		t.Fatal(err)
	}
	w.want("k", "sent SUCCESS", "IMG_1.jpg")
	e, err := w.st.GetEvent(ctx, eventID)
	if err != nil {
		t.Fatal(err)
	}
	evt := &event.Event{Type: event.EventMessage, Content: event.Content{VeryRaw: []byte(e.Content)}}
	if err = evt.Content.ParseRaw(evt.Type); err != nil {
		t.Fatal(err)
	}
	c := evt.Content.AsMessage()
	media, err := w.st.GetMedia(ctx, string(c.URL))
	if err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(media.Path)
	if c.MsgType != event.MsgImage || c.Info.MimeType != "image/jpeg" || c.Info.Size != 6 || string(data) != "jpeg75" || id.RoomID(media.RoomID) != id.RoomID(w.room.ID) {
		t.Fatalf("%+v %+v %q", c, media, data)
	}
	// The same request again is the same message.
	if again, err := w.sender().Send(ctx, w.room, req, yes); err != nil || again != eventID {
		t.Fatalf("again: %s %v", again, err)
	}
	w.want("k", "sent SUCCESS", "IMG_1.jpg")
}

// A type that its own kind lacks goes as a plain file where the network takes any, and the chat's facts say all of it before.
func TestAPlainFileAndTheChatsFacts(t *testing.T) {
	w := newWorld(t)
	tool(t, "exit 0")
	full := event.CapLevelFullySupported
	w.net.files = pictures(7)
	w.net.files[event.MsgAudio] = &event.FileFeatures{MimeTypes: map[string]event.CapabilitySupportLevel{"audio/mp4": full, "audio/ogg; codecs=opus": full, "audio/x": event.CapLevelRejected}}
	facts := func() string {
		var f views.Facts
		w.sender().Facts(context.Background(), w.room, &f)
		raw, _ := json.Marshal(f)
		return string(raw)
	}
	if got := facts(); got != "{}" {
		t.Fatalf("before the bridge runs: %s", got)
	}
	w.start()
	if got := facts(); got != `{"files":{"audio":{"types":["audio/mp4"]},"picture":{"types":["image/heic","image/heif","image/jpeg","image/png"],"max":7}}}` {
		t.Fatalf("facts %s", got)
	}
	w.net.files[event.MsgFile] = &event.FileFeatures{MimeTypes: map[string]event.CapabilitySupportLevel{"*/*": full}}
	if got := facts(); got != `{"files":{"audio":{"types":["audio/mp4"]},"file":{"types":["*/*"]},"picture":{"types":["image/jpeg","image/png"],"max":7}}}` {
		t.Fatalf("facts %s", got)
	}
	for _, c := range []struct{ name, mime, typ string }{{"a.m4a", "audio/mp4", "AUDIO"}, {"a.mp3", "audio/mpeg", "FILE"}, {"a.webp", "image/webp", "FILE"}} {
		id, err := w.sender().Send(context.Background(), w.room, Request{Upload: w.upload(c.name, c.mime), IdemKey: c.name}, yes)
		if err != nil {
			t.Fatal(err)
		}
		if e, err := w.st.GetEvent(context.Background(), id); err != nil || e.Type != c.typ {
			t.Errorf("%s went as %s, %v", c.name, e.Type, err)
		}
	}
	if got := w.net.messages(); len(got) != 3 {
		t.Fatalf("the network got %q", got)
	}
}

// An audio and a video say how long they are, and a phone's video the size it is seen in. What cannot be read goes as it is.
func TestMeasure(t *testing.T) {
	w := newWorld(t)
	dir := t.TempDir()
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	w.start()
	for i, c := range []struct{ mime, says, want string }{
		{"audio/mp4", `{"streams":[{},{"width":500,"height":500}],"format":{"duration":"3.250000"}}`, "3250 0x0"},
		{"video/mp4", `{"streams":[{"width":1920,"height":1080,"side_data_list":[{"rotation":-90}]}],"format":{"duration":"1.5"}}`, "1500 1080x1920"},
		{"video/mp4", `{"streams":[{"width":1920,"height":1080,"side_data_list":[{}]}],"format":{"duration":"1.5"}}`, "1500 1920x1080"},
		{"video/mp4", `not a video`, "0 0x0"},
	} {
		if err := os.WriteFile(filepath.Join(dir, "ffprobe"), []byte("#!/bin/sh\necho '"+c.says+"'\n"), 0o700); err != nil {
			t.Fatal(err)
		}
		id, err := w.sender().Send(context.Background(), w.room, Request{Upload: w.upload(fmt.Sprint(i), c.mime)}, yes)
		if err != nil {
			t.Fatal(err)
		}
		e, err := w.st.GetEvent(context.Background(), id)
		if err != nil {
			t.Fatal(err)
		}
		info := localmatrix.Read(event.EventMessage, []byte(e.Content)).Matrix.Info
		if got := fmt.Sprintf("%d %dx%d", info.Duration, info.Width, info.Height); got != c.want {
			t.Errorf("%s: %s, want %s", c.says, got, c.want)
		}
	}
}

// A video goes with its first frame, the way up it is seen; one that has none goes as it is.
func TestVideoStill(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("no ffmpeg here")
	}
	w := newWorld(t)
	w.start()
	ctx := context.Background()
	for _, c := range []struct {
		name string
		args []string
		want string
	}{
		{"wide", []string{"-f", "lavfi", "-i", "testsrc=size=1920x1080:duration=0.2"}, "960x540"},
		{"tall", []string{"-f", "lavfi", "-i", "testsrc=size=90x160:duration=0.2"}, "90x160"},
		{"sound", []string{"-f", "lavfi", "-i", "sine=duration=0.2"}, ""},
	} {
		file := filepath.Join(t.TempDir(), "a.mp4")
		if out, err := exec.Command("ffmpeg", append(append([]string{"-v", "error"}, c.args...), file)...).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		up := w.upload(c.name, "video/mp4")
		media, err := w.st.GetMedia(ctx, up.MXC)
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(media.Path, data, 0o600); err != nil {
			t.Fatal(err)
		}
		eventID, err := w.sender().Send(ctx, w.room, Request{Upload: up}, yes)
		if err != nil {
			t.Fatal(err)
		}
		e, err := w.st.GetEvent(ctx, eventID)
		if err != nil {
			t.Fatal(err)
		}
		info, got := localmatrix.Read(event.EventMessage, []byte(e.Content)).Matrix.Info, ""
		if info.ThumbnailURL != "" {
			still, err := w.st.GetMedia(ctx, string(info.ThumbnailURL))
			if err != nil {
				t.Fatal(err)
			}
			f, err := os.Open(still.Path)
			if err != nil {
				t.Fatal(err)
			}
			cfg, err := jpeg.DecodeConfig(f)
			_ = f.Close()
			if err != nil || still.RoomID != w.room.ID {
				t.Fatalf("%s: %v, of the chat %q", c.name, err, still.RoomID)
			}
			got = fmt.Sprintf("%dx%d", cfg.Width, cfg.Height)
		}
		if got != c.want {
			t.Errorf("%s: a still of %q, want %q", c.name, got, c.want)
		}
	}
}

// The owner's own message in a chat whose messages disappear says so, and goes to the network without that word.
func TestOwnMessageDisappears(t *testing.T) {
	w := newWorld(t)
	w.start()
	ctx := context.Background()
	portal, err := w.b.BR.GetPortalByMXID(ctx, id.RoomID(w.room.ID))
	if err != nil {
		t.Fatal(err)
	}
	for _, timer := range []time.Duration{0, time.Hour} {
		portal.Disappear = database.DisappearingSetting{Type: event.DisappearingTypeAfterSend, Timer: timer}
		eventID, err := w.send("hi", timer.String())
		if err != nil {
			t.Fatal(err)
		}
		e, err := w.st.GetEvent(ctx, eventID)
		if err != nil {
			t.Fatal(err)
		}
		if said := localmatrix.Read(event.EventMessage, []byte(e.Content)); said.Content.Timed != (timer > 0) || said.Text != "hi" {
			t.Errorf("%s: %+v", timer, said)
		}
	}
}

func TestAFileTheNetworkDoesNotTakeIsRefusedWithTheReason(t *testing.T) {
	w := newWorld(t)
	w.net.files = pictures(0)
	tool(t, "exit 1")
	w.start()
	app := w.b.BR.Network.GetName().DisplayName
	for _, c := range []struct{ name, mime, says string }{
		{"a.pdf", "application/pdf", app + " does not take this kind of file"},
		{"a.bmp", "image/bmp", app + " does not take this kind of file"},
		{"a.heic", "image/heic", app + " does not take HEIC photos, and this one could not be made a JPEG"},
	} {
		_, err := w.sender().Send(context.Background(), w.room, Request{Upload: w.upload(c.name, c.mime), IdemKey: c.name}, yes)
		var no *Refused
		if !errors.As(err, &no) || no.Message != c.says || no.Code() != "NOT_SENT" {
			t.Fatalf("%s: %v", c.name, err)
		}
		if _, err = w.st.OutboxByKey(context.Background(), w.room.ID, c.name); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("%s is kept: %v", c.name, err)
		}
	}
	if got := w.net.messages(); len(got) != 0 {
		t.Fatalf("the network got %q", got)
	}
}

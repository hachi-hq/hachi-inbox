package mediacache

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"maunium.net/go/mautrix/mediaproxy"

	"github.com/hachi-hq/hachi-inbox/bridged/internal/store"
)

// Without --trim-old-media the files of messages saved before direct media are kept and not counted; with
// it, the first start trims them, oldest first, and never an avatar; a trimmed one is still known, without a file.
func TestStartTrimsLegacyFiles(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	clock := int64(1_000)
	st.SetClock(func() time.Time { clock += 1000; return time.UnixMilli(clock) })
	put := func(mxc, room string, size int) string {
		p := filepath.Join(st.MediaDir(), strings.TrimPrefix(mxc, "mxc://hachi.local/"))
		if err := os.WriteFile(p, bytes.Repeat([]byte("x"), size), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := st.PutMedia(ctx, store.Media{MXC: mxc, Path: p, Size: int64(size), RoomID: room}); err != nil {
			t.Fatal(err)
		}
		return p
	}
	avatar := put("mxc://hachi.local/avatar", "", 5000)
	oldest := put("mxc://hachi.local/m1", "!r", 1000)
	middle := put("mxc://hachi.local/m2", "!r", 1000)
	newest := put("mxc://hachi.local/m3", "!r", 1000)
	cctx, cancel := context.WithCancel(ctx)
	defer cancel()
	keep, err := New(t.TempDir(), 2500, 1<<20, st, zerolog.Nop())
	if err != nil {
		t.Fatal(err)
	}
	if err = keep.Start(cctx); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{avatar, oldest, middle, newest} {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("%s removed without --trim-old-media", filepath.Base(p))
		}
	}
	c, err := New(t.TempDir(), 2500, 1<<20, st, zerolog.Nop())
	if err != nil {
		t.Fatal(err)
	}
	c.TrimLegacy = true
	if err = c.Start(cctx); err != nil {
		t.Fatal(err)
	}
	// 3,000 bytes over a 2,500 budget: down to 2,000 (80%), the oldest two would leave 1,000; one is enough.
	for _, p := range []string{avatar, middle, newest} {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("%s removed", filepath.Base(p))
		}
	}
	if _, err := os.Stat(oldest); !os.IsNotExist(err) {
		t.Fatal("the oldest message file is still there")
	}
	if m, err := st.GetMedia(ctx, "mxc://hachi.local/m1"); err != nil || m.Path != "" {
		t.Fatalf("the trimmed file's record: %+v %v", m, err)
	}
	// A fetched file counts too: it comes in, the next oldest legacy file goes before it.
	e, err := c.Get(ctx, "mxc://hachi.local/d_fakenet.AQ", func(context.Context) (mediaproxy.GetMediaResponse, error) {
		return &mediaproxy.GetMediaResponseData{Reader: io.NopCloser(strings.NewReader(strings.Repeat("y", 900))), ContentType: "image/jpeg"}, nil
	})
	if err != nil || e.Size != 900 || e.Mime != "image/jpeg" {
		t.Fatalf("fetched: %+v %v", e, err)
	}
	if _, err := os.Stat(middle); !os.IsNotExist(err) {
		t.Fatal("the next oldest message file is still there")
	}
	// Too large for one file: refused, nothing kept.
	c.FileMax = 10
	if _, err = c.Get(ctx, "mxc://hachi.local/d_fakenet.Ag", func(context.Context) (mediaproxy.GetMediaResponse, error) {
		return &mediaproxy.GetMediaResponseData{Reader: io.NopCloser(strings.NewReader(strings.Repeat("z", 100)))}, nil
	}); err != ErrTooLarge {
		t.Fatalf("too large: %v", err)
	}
	if entries, _ := os.ReadDir(c.Dir); len(entries) != 1 {
		t.Fatalf("files left in the cache: %d", len(entries))
	}
}

package mediacache

import (
	"context"
	"encoding/binary"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"maunium.net/go/mautrix/mediaproxy"
)

// An animated sticker is drawn once and kept as a WebP; one that cannot be drawn stays the file it is.
func TestAnimatedSticker(t *testing.T) {
	was := lottieTool
	defer func() { lottieTool = was }()
	tool := filepath.Join(t.TempDir(), "lottie2webp")
	// The tool as the cache sees it: a Lottie on stdin, a WebP on stdout, exit 1 when it cannot be drawn.
	script := "#!/bin/sh\nread -r in\necho x >> " + tool + ".runs\n[ \"$in\" = good ] || exit 1\nprintf RIFFwebp\n"
	if err := os.WriteFile(tool, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, tool, body, mime, want, shown string }{
		{"drawn", tool, "good\n", lottie, "image/webp", "RIFFwebp"},
		{"broken", tool, "bad\n", lottie, lottie, "bad\n"},
		{"no tool", "", "good\n", lottie, lottie, "good\n"},
		{"a picture", tool, "good\n", "image/png", "image/png", "good\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lottieTool = tc.tool
			_ = os.Remove(tool + ".runs")
			c, _ := newCache(t, 1<<20, 1<<20)
			ctx := context.Background()
			if err := c.Start(ctx); err != nil {
				t.Fatal(err)
			}
			for range 2 {
				e, err := c.Get(ctx, "mxc://hachi.local/d_x.AQ", func(context.Context) (mediaproxy.GetMediaResponse, error) {
					return &mediaproxy.GetMediaResponseData{Reader: io.NopCloser(strings.NewReader(tc.body)), ContentType: tc.mime}, nil
				})
				if err != nil {
					t.Fatal(err)
				}
				got, _ := os.ReadFile(e.Path)
				if e.Mime != tc.want || string(got) != tc.shown || e.Size != int64(len(got)) {
					t.Fatalf("%s %d %q", e.Mime, e.Size, got)
				}
			}
			if runs, _ := os.ReadFile(tool + ".runs"); len(runs) > 2 {
				t.Fatalf("drawn more than once: %q", runs)
			}
			// A start keeps also one that could not be drawn: the network may not have it any more.
			lottieTool = tool
			if err := c.reconcile(ctx); err != nil {
				t.Fatal(err)
			}
			if _, err := c.Store.GetCached(ctx, "mxc://hachi.local/d_x.AQ"); err != nil {
				t.Fatalf("after a restart: %v", err)
			}
		})
	}
}

// box is a box of a HEIC file.
func box(name, body string) string {
	return string(binary.BigEndian.AppendUint32(nil, uint32(8+len(body)))) + name + body
}

// heic is the head of an iPhone photo: tiles of 512 pixels, and the picture they make.
func heic(width, height uint32) string {
	ispe := func(w, h uint32) string {
		return box("ispe", string(binary.BigEndian.AppendUint32(binary.BigEndian.AppendUint32(make([]byte, 4), w), h)))
	}
	return box("ftyp", "heic\x00\x00\x00\x00") + box("meta", "\x00\x00\x00\x00"+box("hdlr", "")+box("iprp", box("ipco", box("hvcC", "x")+ispe(512, 512)+ispe(width, height)+ispe(320, 240)))) + box("mdat", "")
}

func TestHEICPixels(t *testing.T) {
	whole := heic(8064, 6048)
	long := "\x00\x00\x00\x01mdat\x00\x00\x00\x00\x00\x00\x00\x10" // a box with its size in 64 bits
	for name, tc := range map[string]struct {
		file string
		want uint64
	}{
		"a photo":                     {whole, 8064 * 6048},
		"its table after the picture": {long + whole, 8064 * 6048},
		"the largest there is":        {heic(1<<32-1, 1<<32-1), (1<<32 - 1) * (1<<32 - 1)},
		"cut short":                   {whole[:60], 0},
		"not a HEIC":                  {"good", 0},
		"empty boxes":                 {strings.Repeat(box("free", ""), 20_000) + whole, math.MaxUint64},
		"nothing":                     {"", 0},
	} {
		path := filepath.Join(t.TempDir(), "a.heic")
		if err := os.WriteFile(path, []byte(tc.file), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := heicPixels(path); got != tc.want {
			t.Errorf("%s: %d, want %d", name, got, tc.want)
		}
	}
}

// A HEIC picture is made a JPEG once and kept; one that cannot be made one is the original, and is tried again.
func TestHEICAsJPEG(t *testing.T) {
	ctx, dir := context.Background(), t.TempDir()
	t.Setenv("PATH", dir+":/bin:/usr/bin")
	if err := os.WriteFile(filepath.Join(dir, "heif-convert"), []byte("#!/bin/sh\necho x >> "+dir+"/runs\ngrep -q good \"$3\" && printf jpeg > \"$4\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	photo, tooLarge := heic(8064, 6048)+"good", heic(20_000, 20_000)+"good"
	for _, tc := range []struct {
		body, mime, want string
		runs             int
	}{{"good", "image/jpeg", "jpeg", 1}, {"bad", "image/heic", "bad", 2}, {photo, "image/jpeg", "jpeg", 1}, {tooLarge, "image/heic", tooLarge, 0}} {
		_ = os.Remove(filepath.Join(dir, "runs"))
		c, _ := newCache(t, 1<<20, 1<<20)
		if err := c.Start(ctx); err != nil {
			t.Fatal(err)
		}
		fetches := 0
		original := func(ctx context.Context) (*os.File, string, error) {
			f, e, err := c.Open(ctx, "mxc://hachi.local/d_x.AQ", func(context.Context) (mediaproxy.GetMediaResponse, error) {
				fetches++
				return &mediaproxy.GetMediaResponseData{Reader: io.NopCloser(strings.NewReader(tc.body)), ContentType: "image/heic"}, nil
			})
			if err != nil {
				return nil, "", err
			}
			return f, e.Mime, nil
		}
		for range 2 {
			f, mime, err := c.OpenJPEG(ctx, "mxc://hachi.local/d_x.AQ", original)
			if err != nil {
				t.Fatal(err)
			}
			got, _ := io.ReadAll(f)
			_ = f.Close()
			if mime != tc.mime || string(got) != tc.want {
				t.Fatalf("%s: %s %q", tc.body, mime, got)
			}
		}
		if runs, _ := os.ReadFile(filepath.Join(dir, "runs")); len(runs) != 2*tc.runs || fetches != 1 {
			t.Fatalf("%s: %d runs, %d fetches", tc.body, len(runs)/2, fetches)
		}
	}
	for _, tc := range []struct {
		mime, name string
		want       bool
	}{{"image/heic", "", true}, {"image/heif", "a", true}, {"application/octet-stream", "IMG.HEIC", true}, {"", "a.heif", true}, {"application/octet-stream", "a.bin", false}, {"image/jpeg", "a.heic", false}} {
		if got := AsJPEG(tc.mime, tc.name); got != tc.want {
			t.Errorf("%s %s: %v", tc.mime, tc.name, got)
		}
	}
	t.Setenv("PATH", t.TempDir())
	if AsJPEG("image/heic", "a.heic") {
		t.Error("no tool, and still a JPEG")
	}
}

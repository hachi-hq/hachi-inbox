package mediacache

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"maunium.net/go/mautrix/mediaproxy"
)

// Animated stickers (WhatsApp's and Telegram's) come as Lottie: drawings no browser shows. The image has a tool that draws
// them once as an animated WebP (cmd/lottie2webp, which holds the limits of memory and size).
const lottie = "video/lottie+json"

var (
	// lottieTool is "" where the tool is not installed: the sticker stays a file.
	lottieTool, _ = exec.LookPath("lottie2webp")
	drawing       sync.Mutex
)

// ShownType is the type a media of type mime is served as.
func ShownType(mime string) string {
	if mime == lottie && lottieTool != "" {
		return "image/webp"
	}
	return mime
}

// webForm makes the file at path a WebP when it is a Lottie, one at a time, and says its type. A sticker that cannot be drawn
// stays as it is.
func (c *Cache) webForm(ctx context.Context, path, mime string) string {
	if ShownType(mime) == mime {
		return mime
	}
	drawing.Lock()
	defer drawing.Unlock()
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	in, err := os.Open(path)
	if err != nil {
		return mime
	}
	defer in.Close()
	cmd := exec.CommandContext(ctx, lottieTool)
	cmd.Stdin, cmd.Env = in, []string{}
	webp, err := cmd.Output()
	if err == nil {
		err = os.WriteFile(path, webp, 0o600)
	}
	if err != nil {
		c.Log.Warn().Err(err).Msg("Failed to draw an animated sticker (it stays a file)")
		return mime
	}
	return ShownType(mime)
}

// JPEG after a media's address asks for the picture as a JPEG: an iPhone photo (HEIC), which few browsers draw.
const JPEG = "?jpeg"

// converting: one at a time, a photo of 48 megapixels takes about 100 MB for a moment (measured with the image's tool).
var converting sync.Mutex

// maxPixels is the largest HEIC picture that is converted: a hosted inbox has 512 MB for all it does. A larger one stays
// as it was sent.
const maxPixels = 100_000_000

// AsJPEG says that a file is a HEIC picture and can be had as a JPEG here.
func AsJPEG(mime, name string) bool {
	switch mime {
	case "image/heic", "image/heif":
	case "", "application/octet-stream": // how some senders' phones name what they do not know
		if ext := strings.ToLower(filepath.Ext(name)); ext != ".heic" && ext != ".heif" {
			return false
		}
	default:
		return false
	}
	return heicTool("", "", "") != nil
}

// heicTool is libheif's own tool (in the image), or macOS's. Not ffmpeg: of an iPhone photo, which is a grid of tiles,
// Debian's gives one tile.
func heicTool(quality, in, out string) []string {
	if tool, err := exec.LookPath("heif-convert"); err == nil {
		return []string{tool, "-q", quality, in, out}
	} else if tool, err = exec.LookPath("sips"); err == nil {
		return []string{tool, "-s", "format", "jpeg", "-s", "formatOptions", quality, in, "--out", out}
	}
	return nil
}

// heicPixels is the size of the largest picture in the HEIC file at path, by its own table (ISO/IEC 23008-12, "ispe"); 0:
// it says none, and the tool refuses it by itself. A file of too many boxes to look through counts as the largest there is.
func heicPixels(path string) (most uint64) {
	f, err := os.Open(path)
	if err != nil {
		return 0
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return 0
	}
	left := 10_000 // boxes looked at: a photo has a few hundred
	var walk func(at, end int64, names ...string)
	walk = func(at, end int64, names ...string) {
		for ; end-at >= 8 && left > 0; left-- {
			var b [16]byte
			_, _ = f.ReadAt(b[:], at)
			size, head := uint64(binary.BigEndian.Uint32(b[:])), int64(8)
			switch size {
			case 0: // up to the end
				size = uint64(end - at)
			case 1:
				size, head = binary.BigEndian.Uint64(b[8:]), 16
			}
			if size < uint64(head) || size > uint64(end-at) {
				return
			}
			body, next := at+head, at+int64(size)
			switch name := string(b[4:8]); {
			case name != names[0]:
			case name == "ispe":
				_, _ = f.ReadAt(b[:12], body) // version and flags, width, height
				most = max(most, uint64(binary.BigEndian.Uint32(b[4:]))*uint64(binary.BigEndian.Uint32(b[8:])))
			case name == "meta":
				walk(body+4, next, names[1:]...) // after version and flags
			default:
				walk(body, next, names[1:]...)
			}
			at = next
		}
	}
	walk(0, info.Size(), "meta", "iprp", "ipco", "ispe")
	if left == 0 {
		return math.MaxUint64
	}
	return most
}

// HEICToJPEG is the HEIC picture at path as a JPEG of at most max bytes (0: any size).
func HEICToJPEG(ctx context.Context, path string, max int64) ([]byte, error) {
	if heicPixels(path) > maxPixels {
		return nil, fmt.Errorf("over %d megapixels", maxPixels/1_000_000)
	}
	converting.Lock()
	defer converting.Unlock()
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	dir, err := os.MkdirTemp("", "heic")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	out := filepath.Join(dir, "out.jpg")
	var data []byte
	for _, quality := range []string{"90", "75", "55"} {
		tool := heicTool(quality, path, out)
		if tool == nil {
			return nil, errors.New("no tool to read HEIC is installed")
		}
		if said, err := exec.CommandContext(ctx, tool[0], tool[1:]...).CombinedOutput(); err != nil {
			return nil, fmt.Errorf("%w: %.200s", err, said)
		}
		data, err = os.ReadFile(out)
		if errors.Is(err, os.ErrNotExist) { // a file of several pictures: the first
			data, err = os.ReadFile(filepath.Join(dir, "out-1.jpg"))
		}
		if err != nil || max == 0 || int64(len(data)) <= max {
			return data, err
		}
	}
	return nil, fmt.Errorf("%d bytes as a JPEG, at most %d go", len(data), max)
}

// stillPixels is the largest video whose still is made: 4K, as a phone films. Its decoder holds several whole frames.
const stillPixels = 4096 * 2304

// VideoStill is the first frame of the video at path, a JPEG of at most 960 pixels a side, the way up it is seen.
func VideoStill(ctx context.Context, path string, width, height int) ([]byte, error) {
	if width*height > stillPixels {
		return nil, fmt.Errorf("%dx%d is larger than 4K", width, height)
	}
	converting.Lock()
	defer converting.Unlock()
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "ffmpeg", "-v", "error", "-threads", "1", "-i", path, "-frames:v", "1",
		"-vf", "scale='if(gt(iw,ih),min(960,iw),-2)':'if(gt(iw,ih),-2,min(960,ih))'", "-c:v", "mjpeg", "-q:v", "4", "-f", "image2pipe", "pipe:1").Output()
	if err == nil && len(out) == 0 {
		err = errors.New("no picture in it")
	}
	return out, err
}

// OpenJPEG opens the picture at mxc as a JPEG, made once and kept, and says its type. One that cannot be made one is the
// original, as it was sent.
func (c *Cache) OpenJPEG(ctx context.Context, mxc string, original func(context.Context) (*os.File, string, error)) (*os.File, string, error) {
	select {
	case <-c.ready:
	case <-ctx.Done():
		return nil, "", ctx.Err()
	}
	// Opened before the fetch of the JPEG, not inside it: the original may be a fetch too, and there are fetchSlots of them.
	var src *os.File
	var mime string
	var err error
	if c.lookup(ctx, mxc+JPEG) == nil {
		if src, mime, err = original(ctx); err != nil {
			return nil, "", err
		}
	}
	f, e, err := c.Open(ctx, mxc+JPEG, func(ctx context.Context) (mediaproxy.GetMediaResponse, error) {
		if src == nil {
			return nil, errors.New("removed for the cache's budget meanwhile")
		}
		data, err := HEICToJPEG(ctx, src.Name(), c.FileMax)
		if err != nil {
			return nil, err
		}
		return &mediaproxy.GetMediaResponseData{Reader: io.NopCloser(bytes.NewReader(data)), ContentType: "image/jpeg"}, nil
	})
	if err == nil {
		if src != nil {
			_ = src.Close()
		}
		return f, e.Mime, nil
	}
	c.Log.Warn().Err(err).Msg("Failed to make a HEIC picture a JPEG (it stays as it was sent)")
	if src == nil {
		return original(ctx)
	}
	return src, mime, nil
}

package media

// Hachi test (bridged/third_party/README.md, task #602).

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/klauspost/compress/gzip"
)

// A few kilobytes can unpack to gigabytes: the disk must not take them.
func TestHachiAStickerThatUnpacksTooLargeIsRefused(t *testing.T) {
	src, err := os.Create(filepath.Join(t.TempDir(), "sticker"))
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	w := gzip.NewWriter(src)
	_, _ = w.Write(make([]byte, 6<<20))
	_ = w.Close()
	_, _ = src.Seek(0, 0)
	if converted, err := extractGZip(src); err == nil {
		t.Errorf("took %d bytes", converted.Size)
	}
	if _, err = os.Stat(src.Name() + ".json"); err == nil {
		t.Error("the unpacked file stayed")
	}
}

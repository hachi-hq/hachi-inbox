package localmatrix

import (
	"context"
	"io"
	"os"
	"strings"
	"testing"

	"maunium.net/go/mautrix/bridgev2"

	"github.com/hachi-hq/hachi-inbox/bridged/internal/store"
)

// A bridge may read back the file it streamed (mautrix-meta does, to check what it wrote): the file
// UploadMediaStream hands it is open for reading too, and what it wrote is what the store keeps.
func TestUploadMediaStreamReadsBack(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	m := New("local-fakenet", "fakenet", st, t.TempDir(), Hooks{})
	in := m.BotIntent()
	uri, _, err := in.UploadMediaStream(ctx, "!room", 5, true, func(f io.Writer) (*bridgev2.FileStreamResult, error) {
		if _, err := f.Write([]byte("hello")); err != nil {
			return nil, err
		}
		file := f.(*os.File)
		if _, err := file.Seek(0, io.SeekStart); err != nil {
			return nil, err
		}
		got, err := io.ReadAll(file)
		if err != nil {
			return nil, err
		}
		if string(got) != "hello" {
			t.Errorf("read back %q", got)
		}
		return &bridgev2.FileStreamResult{FileName: "a.txt", MimeType: "text/plain"}, nil
	})
	if err != nil {
		t.Fatalf("UploadMediaStream: %v", err)
	}
	if !strings.HasPrefix(string(uri), "mxc://") {
		t.Fatalf("uri %q", uri)
	}
}

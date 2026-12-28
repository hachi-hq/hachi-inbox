package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"

	"github.com/rs/zerolog"
	"go.mau.fi/mautrix-meta/pkg/msgconv"
	"go.mau.fi/mautrix-meta/pkg/msgconv/igconv"
	"go.mau.fi/mautrix-meta/pkg/msgconv/mediadl"
	"go.mau.fi/util/exhttp"
	"maunium.net/go/mautrix/mediaproxy"

	"github.com/hachi-hq/hachi-inbox/bridged/internal/mediacache"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/store"
)

// The page offers the original app for a file that is too large, so this must not read as a failure to try again.
func TestTooLargeForMeta(t *testing.T) {
	var got *HTTPError
	if err := directError(fmt.Errorf("get: %w", fmt.Errorf("%w (60.00 MiB)", mediadl.ErrTooLargeFile))); !errors.As(err, &got) || got.Status != http.StatusRequestEntityTooLarge {
		t.Fatalf("%v", err)
	}
	if err := directError(errors.New("reset")); !errors.As(err, &got) || got.Status != http.StatusBadGateway {
		t.Fatalf("%v", err)
	}
}

// Instagram and Messenger give a file as large as the page says it takes, and it goes to the disk as it comes: a hosted
// inbox has 512 MB for all it does.
func TestMetaGivesWhatThePageTakes(t *testing.T) {
	for name, most := range map[string]int64{"Messenger": msgconv.New(nil, nil).MaxFileSize, "Instagram": igconv.New(nil, nil).MaxFileSize} {
		if most != MaxMedia {
			t.Errorf("%s: %d bytes, the page takes %d", name, most, MaxMedia)
		}
	}
	size := int64(MaxMedia)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", fmt.Sprint(size))
		for part := make([]byte, 1<<20); size > 0; size -= int64(len(part)) {
			if _, err := w.Write(part); err != nil {
				return
			}
		}
	}))
	defer srv.Close()
	mediadl.SetHTTP(exhttp.ClientSettings{})
	ctx := context.Background()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	cache, err := mediacache.New(t.TempDir(), 1<<30, MaxMedia, st, zerolog.Nop())
	if err != nil {
		t.Fatal(err)
	}
	if err = cache.Start(ctx); err != nil {
		t.Fatal(err)
	}
	get := func(mxc string) (*mediacache.Entry, error) {
		return cache.Get(ctx, mxc, func(ctx context.Context) (mediaproxy.GetMediaResponse, error) {
			n, body, err := mediadl.DownloadMedia(ctx, "video/mp4", srv.URL, msgconv.New(nil, nil).MaxFileSize)
			if err != nil {
				return nil, err
			}
			return &mediaproxy.GetMediaResponseData{Reader: body, ContentType: "video/mp4", ContentLength: n}, nil
		})
	}
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	e, err := get("mxc://hachi.local/d_a.AQ")
	runtime.ReadMemStats(&after)
	if err != nil || e.Size != MaxMedia {
		t.Fatalf("%+v %v", e, err)
	}
	if used := after.TotalAlloc - before.TotalAlloc; used > 10<<20 {
		t.Errorf("%d MB of memory for a file of %d MB", used>>20, MaxMedia>>20)
	}
	size = MaxMedia + 1
	if _, err = get("mxc://hachi.local/d_b.AQ"); !errors.Is(err, mediadl.ErrTooLargeFile) {
		t.Fatalf("one byte more: %v", err)
	}
	var no *HTTPError
	if !errors.As(directError(err), &no) || !strings.Contains(no.Message, "100 MiB") {
		t.Fatalf("%+v", no)
	}
}

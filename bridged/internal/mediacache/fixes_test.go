package mediacache

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"maunium.net/go/mautrix/mediaproxy"

	"github.com/hachi-hq/hachi-inbox/bridged/internal/store"
)

func newCache(t *testing.T, budget, fileMax int64) (*Cache, *store.Store) {
	t.Helper()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	c, err := New(t.TempDir(), budget, fileMax, st, zerolog.Nop())
	if err != nil {
		t.Fatal(err)
	}
	return c, st
}

func data(body string) Fetch {
	return func(context.Context) (mediaproxy.GetMediaResponse, error) {
		return &mediaproxy.GetMediaResponseData{Reader: io.NopCloser(strings.NewReader(body)), ContentType: "image/png"}, nil
	}
}

func files(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		out = append(out, e.Name())
	}
	return out
}

// A connector that writes the file itself (WhatsApp's) is cancelled once the file passes FileMax, and one
// that says its size up front is refused before anything is read; nothing is left behind.
func TestSizeLimitWhileWriting(t *testing.T) {
	c, _ := newCache(t, 1<<20, 1000)
	ctx := context.Background()
	if err := c.Start(ctx); err != nil {
		t.Fatal(err)
	}
	endless := func(ctx context.Context) (mediaproxy.GetMediaResponse, error) {
		return &mediaproxy.GetMediaResponseFile{Callback: func(f *os.File) (*mediaproxy.FileMeta, error) {
			for {
				if _, err := f.Write(make([]byte, 500)); err != nil {
					return nil, err
				}
				select {
				case <-ctx.Done():
					return nil, ctx.Err()
				case <-time.After(10 * time.Millisecond):
				}
			}
		}}, nil
	}
	start := time.Now()
	if _, err := c.Get(ctx, "mxc://hachi.local/d_x.big", endless); err != ErrTooLarge {
		t.Fatalf("an endless file: %v", err)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatalf("stopped only after %v", time.Since(start))
	}
	read := false
	stated := func(context.Context) (mediaproxy.GetMediaResponse, error) {
		return &mediaproxy.GetMediaResponseData{Reader: readerFunc(func([]byte) (int, error) { read = true; return 0, io.EOF }), ContentLength: 5000}, nil
	}
	if _, err := c.Get(ctx, "mxc://hachi.local/d_x.stated", stated); err != ErrTooLarge || read {
		t.Fatalf("a stated size over the limit: %v, read %v", err, read)
	}
	if left := files(t, c.Dir); len(left) != 0 {
		t.Fatalf("left behind: %v", left)
	}
}

type readerFunc func([]byte) (int, error)

func (f readerFunc) Read(p []byte) (int, error) { return f(p) }
func (f readerFunc) Close() error               { return nil }

// Start makes the directory and the index agree: a file nobody recorded (a crash between writing and
// recording) and partial files go, an entry whose file is gone is forgotten, and only what remains counts.
func TestStartReconciles(t *testing.T) {
	c, st := newCache(t, 1<<20, 1<<20)
	ctx := context.Background()
	_ = os.WriteFile(filepath.Join(c.Dir, "orphan"), []byte("xxxx"), 0o600)
	_ = os.WriteFile(filepath.Join(c.Dir, partPrefix+"1"), []byte("yy"), 0o600)
	_ = os.WriteFile(filepath.Join(c.Dir, "kept"), []byte("zzz"), 0o600)
	_ = st.PutCached(ctx, store.Cached{MXC: "mxc://hachi.local/d_x.kept", File: "kept", Size: 3, UsedMS: 1})
	_ = st.PutCached(ctx, store.Cached{MXC: "mxc://hachi.local/d_x.gone", File: "gone", Size: 9, UsedMS: 1})
	if err := c.Start(ctx); err != nil {
		t.Fatal(err)
	}
	if left := files(t, c.Dir); len(left) != 1 || left[0] != "kept" {
		t.Fatalf("files: %v", left)
	}
	if _, err := st.GetCached(ctx, "mxc://hachi.local/d_x.gone"); err != store.ErrNotFound {
		t.Fatalf("the entry with no file: %v", err)
	}
	if c.total != 3 {
		t.Fatalf("total %d, want 3", c.total)
	}
}

// Nothing is fetched before Start has cleaned and counted (a fetch then would race both).
func TestGetWaitsForStart(t *testing.T) {
	c, _ := newCache(t, 1<<20, 1<<20)
	var fetched atomic.Bool
	got := make(chan error, 1)
	go func() {
		_, err := c.Get(context.Background(), "mxc://hachi.local/d_x.early", func(ctx context.Context) (mediaproxy.GetMediaResponse, error) {
			fetched.Store(true)
			return data("early")(ctx)
		})
		got <- err
	}()
	time.Sleep(100 * time.Millisecond)
	if fetched.Load() {
		t.Fatal("fetched before Start")
	}
	if err := c.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := <-got; err != nil || !fetched.Load() {
		t.Fatalf("after Start: %v", err)
	}
}

// A file removed under the cache (the OS, an eviction between finding and opening it) is fetched again by
// Open; two lookups that find it gone at once count it out once.
func TestGoneFiles(t *testing.T) {
	c, _ := newCache(t, 1<<20, 1<<20)
	ctx := context.Background()
	if err := c.Start(ctx); err != nil {
		t.Fatal(err)
	}
	var fetches atomic.Int32
	fetch := func(ctx context.Context) (mediaproxy.GetMediaResponse, error) {
		fetches.Add(1)
		return data("abcd")(ctx)
	}
	e, err := c.Get(ctx, "mxc://hachi.local/d_x.a", fetch)
	if err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(e.Path)
	f, e, err := c.Open(ctx, "mxc://hachi.local/d_x.a", fetch)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(f)
	f.Close()
	if string(b) != "abcd" || fetches.Load() != 2 || c.total != 4 {
		t.Fatalf("reopened %q after %d fetches, total %d", b, fetches.Load(), c.total)
	}
	_ = os.Remove(e.Path)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c.lookup(ctx, "mxc://hachi.local/d_x.a")
		}()
	}
	wg.Wait()
	if c.total != 0 {
		t.Fatalf("total %d after concurrent lookups of a gone file, want 0", c.total)
	}
}

// Each fetch is a file of its own: an eviction that removed an older one, and then forgets it, never forgets
// the replacement a lookup fetched in between; a replacement removes the file it replaced.
func TestGenerationsAndConditionalForget(t *testing.T) {
	c, st := newCache(t, 1<<20, 1<<20)
	ctx := context.Background()
	if err := c.Start(ctx); err != nil {
		t.Fatal(err)
	}
	const mxc = "mxc://hachi.local/d_x.gen"
	first, err := c.Get(ctx, mxc, data("one"))
	if err != nil {
		t.Fatal(err)
	}
	// As an eviction does: the file first; then a lookup finds it gone, forgets it and a fetch replaces it.
	_ = os.Remove(first.Path)
	second, err := c.Get(ctx, mxc, data("two"))
	if err != nil {
		t.Fatal(err)
	}
	if second.Path == first.Path {
		t.Fatal("the replacement has the same file name")
	}
	// The eviction now forgets what it selected: the old file's entry, which is gone; the new one stays.
	if _, removed, err := st.DropCached(ctx, mxc, filepath.Base(first.Path)); err != nil || removed {
		t.Fatalf("forgot the replacement: %v %v", removed, err)
	}
	if row, err := st.GetCached(ctx, mxc); err != nil || row.File != filepath.Base(second.Path) || c.total != 3 {
		t.Fatalf("the replacement's entry: %+v %v, total %d", row, err, c.total)
	}
	// A fetch over a cached one (a reference fetched again) removes the file it replaced.
	third, err := c.fill(ctx, mxc, data("three!"), 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(second.Path); !os.IsNotExist(err) || c.total != 6 {
		t.Fatalf("the replaced file: %v, total %d", err, c.total)
	}
	_ = third
}

// A cache that could not start answers ErrUnavailable and fetches nothing; started again successfully, it
// serves.
func TestFailedStart(t *testing.T) {
	c, _ := newCache(t, 1<<20, 1<<20)
	ctx := context.Background()
	// The directory is a file: it cannot be listed.
	_ = os.RemoveAll(c.Dir)
	_ = os.WriteFile(c.Dir, []byte("not a directory"), 0o600)
	if err := c.Start(ctx); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("start: %v", err)
	}
	var fetched atomic.Bool
	if _, err := c.Get(ctx, "mxc://hachi.local/d_x.f", func(ctx context.Context) (mediaproxy.GetMediaResponse, error) {
		fetched.Store(true)
		return data("x")(ctx)
	}); !errors.Is(err, ErrUnavailable) || fetched.Load() {
		t.Fatalf("get after a failed start: %v, fetched %v", err, fetched.Load())
	}
	_ = os.Remove(c.Dir)
	_ = os.MkdirAll(c.Dir, 0o700)
	if err := c.Start(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Get(ctx, "mxc://hachi.local/d_x.f", data("x")); err != nil {
		t.Fatalf("get after a successful start: %v", err)
	}
}

// A file being opened is left by eviction until it is open.
func TestLeasedFilesStay(t *testing.T) {
	c, _ := newCache(t, 10, 1<<20)
	ctx := context.Background()
	if err := c.Start(ctx); err != nil {
		t.Fatal(err)
	}
	a, err := c.Get(ctx, "mxc://hachi.local/d_x.a", data("aaaaaa"))
	if err != nil {
		t.Fatal(err)
	}
	c.lease(filepath.Base(a.Path), 1)
	if _, err := c.Get(ctx, "mxc://hachi.local/d_x.b", data("bbbbbb")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(a.Path); err != nil {
		t.Fatalf("a leased file was evicted: %v", err)
	}
	c.lease(filepath.Base(a.Path), -1)
	if _, err := c.Get(ctx, "mxc://hachi.local/d_x.c", data("cccccc")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(a.Path); !os.IsNotExist(err) {
		t.Fatal("the released file was not evicted")
	}
}

// blocking is a fetch that writes `first` bytes, then waits for its context (or release) before ending; it
// counts how many run at once and how many were cancelled.
type blocking struct {
	mu                           sync.Mutex
	running, most, gone, started int
	release                      chan struct{}
}

func (b *blocking) fetch(first int) Fetch {
	return func(ctx context.Context) (mediaproxy.GetMediaResponse, error) {
		b.mu.Lock()
		b.running++
		b.started++
		b.most = max(b.most, b.running)
		b.mu.Unlock()
		return &mediaproxy.GetMediaResponseCallback{Callback: func(w io.Writer) (int64, error) {
			defer func() {
				b.mu.Lock()
				b.running--
				b.mu.Unlock()
			}()
			n, err := w.Write([]byte(strings.Repeat("x", first)))
			if err != nil {
				return int64(n), err
			}
			select {
			case <-ctx.Done():
				b.mu.Lock()
				b.gone++
				b.mu.Unlock()
				return int64(n), ctx.Err()
			case <-b.release:
				return int64(n), nil
			}
		}}, nil
	}
}

func (b *blocking) counts() (running, most, gone int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.running, b.most, b.gone
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("timed out waiting for %s", what)
}

// Askers that give up do not leave downloads behind: however many distinct media are asked for and given up
// on, at most fetchSlots run at once, each is cancelled when its last asker leaves, and no partial file or
// partial byte is left.
func TestCancelledAskersStopDownloads(t *testing.T) {
	c, _ := newCache(t, 1<<20, 1<<20)
	ctx := context.Background()
	if err := c.Start(ctx); err != nil {
		t.Fatal(err)
	}
	b := &blocking{release: make(chan struct{})}
	const asked = 3 * fetchSlots
	var wg sync.WaitGroup
	for round := 0; round < 3; round++ {
		cctx, cancel := context.WithCancel(ctx)
		for i := 0; i < asked; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				_, _ = c.Get(cctx, "mxc://hachi.local/d_fakenet."+strings.Repeat("A", round+1)+string(rune('a'+i)), b.fetch(100))
			}(i)
		}
		waitFor(t, "the slots full", func() bool { r, _, _ := b.counts(); return r == fetchSlots })
		if used := c.used(); used != fetchSlots*100 {
			t.Fatalf("partial bytes counted: %d, want %d", used, fetchSlots*100)
		}
		cancel()
		wg.Wait()
		waitFor(t, "the downloads cancelled", func() bool {
			r, _, _ := b.counts()
			c.mu.Lock()
			n := len(c.flights)
			c.mu.Unlock()
			return r == 0 && n == 0
		})
	}
	// Every download that started was cancelled, never more than fetchSlots at once. How many start is not
	// fixed: an asker's flight is cancelled just after the asker leaves, so a waiting flight can take a slot
	// freed by a cancelled one in between (then it is cancelled too). At most one per asker.
	b.mu.Lock()
	most, gone, started := b.most, b.gone, b.started
	b.mu.Unlock()
	if most > fetchSlots || gone != started || started < 3*fetchSlots || started > 3*asked {
		t.Fatalf("at most %d at once (want <= %d), %d started, %d cancelled", most, fetchSlots, started, gone)
	}
	waitFor(t, "the partial files removed", func() bool { return len(files(t, c.Dir)) == 0 && c.used() == 0 })
}

// One asker giving up does not cancel a fetch another still waits for.
func TestFetchLastsWhileAnyoneWaits(t *testing.T) {
	c, _ := newCache(t, 1<<20, 1<<20)
	ctx := context.Background()
	if err := c.Start(ctx); err != nil {
		t.Fatal(err)
	}
	b := &blocking{release: make(chan struct{})}
	mxc := "mxc://hachi.local/d_fakenet.AQ"
	gaveUp, cancel := context.WithCancel(ctx)
	first := make(chan error, 1)
	go func() { _, err := c.Get(gaveUp, mxc, b.fetch(10)); first <- err }()
	waitFor(t, "the fetch running", func() bool { r, _, _ := b.counts(); return r == 1 })
	second := make(chan *Entry, 1)
	go func() { e, _ := c.Get(ctx, mxc, b.fetch(10)); second <- e }()
	waitFor(t, "the second asker joined", func() bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		return c.flights[mxc] != nil && c.flights[mxc].waiters == 2
	})
	cancel()
	if err := <-first; !errors.Is(err, context.Canceled) {
		t.Fatalf("the asker that gave up: %v", err)
	}
	close(b.release)
	if e := <-second; e == nil || e.Size != 10 {
		t.Fatalf("the one still waiting: %+v", e)
	}
	if _, _, gone := b.counts(); gone != 0 {
		t.Fatal("the fetch was cancelled while someone waited")
	}
}

// Bytes being written count against the budget: cached files go to make room while a large one is written.
func TestPartialBytesEvict(t *testing.T) {
	c, st := newCache(t, 1000, 1<<20)
	ctx := context.Background()
	if err := c.Start(ctx); err != nil {
		t.Fatal(err)
	}
	old := "mxc://hachi.local/d_fakenet.AQ"
	if _, err := c.Get(ctx, old, data(strings.Repeat("o", 600))); err != nil {
		t.Fatal(err)
	}
	b := &blocking{release: make(chan struct{})}
	done := make(chan error, 1)
	go func() { _, err := c.Get(ctx, "mxc://hachi.local/d_fakenet.Ag", b.fetch(700)); done <- err }()
	waitFor(t, "the cached file evicted while the other is written", func() bool {
		_, err := st.GetCached(ctx, old)
		return errors.Is(err, store.ErrNotFound)
	})
	close(b.release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if used := c.used(); used != 700 {
		t.Fatalf("budget after: %d, want 700", used)
	}
}

// Forget removes one network's cached media (files, entries and their bytes), leaves another's, and a fetch of
// its media under way is stopped and not recorded.
func TestForget(t *testing.T) {
	c, st := newCache(t, 1<<20, 1<<20)
	ctx := context.Background()
	if err := c.Start(ctx); err != nil {
		t.Fatal(err)
	}
	gone, kept := "mxc://hachi.local/d_whatsapp.AQ", "mxc://hachi.local/d_telegram.AQ"
	for _, mxc := range []string{gone, kept} {
		if _, err := c.Get(ctx, mxc, data("12345")); err != nil {
			t.Fatal(err)
		}
	}
	b := &blocking{release: make(chan struct{})}
	late := make(chan error, 1)
	go func() { _, err := c.Get(ctx, "mxc://hachi.local/d_whatsapp.Ag", b.fetch(10)); late <- err }()
	waitFor(t, "the fetch running", func() bool { r, _, _ := b.counts(); return r == 1 })
	n, err := c.Forget(ctx, "mxc://hachi.local/d_whatsapp.")
	if err != nil || n != 1 {
		t.Fatalf("forgot %d: %v", n, err)
	}
	if err := <-late; err == nil {
		t.Fatal("a fetch under way when its account was removed was kept")
	}
	if _, err := st.GetCached(ctx, gone); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("the removed account's entry: %v", err)
	}
	if _, err := st.GetCached(ctx, "mxc://hachi.local/d_whatsapp.Ag"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("the late fetch's entry: %v", err)
	}
	if _, err := st.GetCached(ctx, kept); err != nil {
		t.Fatalf("the other network's entry: %v", err)
	}
	waitFor(t, "one file and its bytes left", func() bool { return len(files(t, c.Dir)) == 1 && c.used() == 5 })
}

// A fetch that ends just as its account is removed (its download done, not yet recorded) is not recorded.
func TestForgetBeforeRecord(t *testing.T) {
	c, st := newCache(t, 1<<20, 1<<20)
	ctx := context.Background()
	if err := c.Start(ctx); err != nil {
		t.Fatal(err)
	}
	mxc := "mxc://hachi.local/d_whatsapp.AQ"
	c.mu.Lock()
	seq := c.forgetSeq
	c.mu.Unlock()
	if _, err := c.Forget(ctx, "mxc://hachi.local/d_whatsapp."); err != nil {
		t.Fatal(err)
	}
	if _, err := c.fill(ctx, mxc, data("12345"), seq); !errors.Is(err, ErrForgotten) {
		t.Fatalf("recorded after its account was removed: %v", err)
	}
	if _, err := st.GetCached(ctx, mxc); !errors.Is(err, store.ErrNotFound) || len(files(t, c.Dir)) != 0 || c.used() != 0 {
		t.Fatalf("left: %v, %d files, %d bytes", err, len(files(t, c.Dir)), c.used())
	}
}

// An empty answer (whatsmeow's failed download under gVisor left them) is not kept, and an empty file already
// recorded is dropped at start, so the next ask fetches it again.
func TestEmptyMediaNotKept(t *testing.T) {
	c, st := newCache(t, 1<<20, 1<<20)
	ctx := context.Background()
	if err := c.Start(ctx); err != nil {
		t.Fatal(err)
	}
	empty := func(context.Context) (mediaproxy.GetMediaResponse, error) {
		return &mediaproxy.GetMediaResponseFile{Callback: func(*os.File) (*mediaproxy.FileMeta, error) {
			return &mediaproxy.FileMeta{ContentType: "image/jpeg"}, nil
		}}, nil
	}
	if _, err := c.Get(ctx, "mxc://hachi.local/d_x.empty", empty); !errors.Is(err, ErrEmpty) {
		t.Fatalf("an empty answer: %v", err)
	}
	if got := files(t, c.Dir); len(got) != 0 {
		t.Fatalf("files left: %v", got)
	}
	if e, err := st.GetCached(ctx, "mxc://hachi.local/d_x.empty"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("recorded: %+v %v", e, err)
	}

	// One recorded by an older run, next to a good one.
	if err := os.WriteFile(filepath.Join(c.Dir, "old-empty"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(c.Dir, "old-good"), []byte("png"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, e := range []store.Cached{
		{MXC: "mxc://hachi.local/d_x.old", File: "old-empty", Mime: "image/jpeg"},
		{MXC: "mxc://hachi.local/d_x.good", File: "old-good", Mime: "image/png", Size: 3},
	} {
		if err := st.PutCached(ctx, e); err != nil {
			t.Fatal(err)
		}
	}
	again, err := New(c.Dir, 1<<20, 1<<20, st, zerolog.Nop())
	if err != nil {
		t.Fatal(err)
	}
	if err = again.Start(ctx); err != nil {
		t.Fatal(err)
	}
	if got := files(t, c.Dir); len(got) != 1 || got[0] != "old-good" {
		t.Fatalf("files after start: %v", got)
	}
	if e, err := st.GetCached(ctx, "mxc://hachi.local/d_x.old"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("the empty entry is still recorded: %+v %v", e, err)
	}
	e, err := again.Get(ctx, "mxc://hachi.local/d_x.old", data("jpeg-bytes"))
	if err != nil || e.Size != 10 {
		t.Fatalf("fetched again: %+v %v", e, err)
	}
}

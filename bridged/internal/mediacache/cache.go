// Package mediacache keeps media the networks give on request (bridgev2's direct media: a message's picture
// or video fetched from WhatsApp, Instagram, ... the first time it is shown, not when the message came) on
// disk, within a budget of bytes; the least recently shown go first. It lives in the user cache directory
// (os.UserCacheDir: ~/Library/Caches on a Mac, $XDG_CACHE_HOME in production's container, which nightly
// backups leave out): everything in it can be fetched again. Files of messages saved before direct media
// (store.media, "legacy") are kept and left out of the budget, unless TrimLegacy (--trim-old-media): then they
// count and go first, oldest first: they cannot be fetched again, and say so (MEDIA_UNAVAILABLE) once gone.
package mediacache

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/rs/zerolog"
	"maunium.net/go/mautrix/mediaproxy"

	"github.com/hachi-hq/hachi-inbox/bridged/internal/store"
)

// ErrTooLarge: the media is larger than the cache takes in one file (FileMax).
var ErrTooLarge = errors.New("media too large")

// ErrForgotten: the media's account was removed while it was being fetched (Forget): not kept.
var ErrForgotten = errors.New("media forgotten: its account was removed")

// ErrUnavailable: the cache could not start (its directory or index unreadable): nothing is fetched until a
// later Start succeeds.
var ErrUnavailable = errors.New("media cache unavailable")

// ErrEmpty: the network's answer had no bytes. Never kept: an empty file served as a picture shows as a grey
// box until it is evicted (whatsmeow left them when its download failed under gVisor). A retry may work.
var ErrEmpty = errors.New("media empty: the network gave no bytes")

// Fetch asks the network for one media (its connector's Download).
type Fetch func(ctx context.Context) (mediaproxy.GetMediaResponse, error)

// Entry is a cached file, ready to serve.
type Entry struct {
	Path string
	Mime string
	Size int64
}

const (
	// fetchTimeout bounds one fetch from the network (a video over a slow link, a phone asked to resend).
	fetchTimeout = 3 * time.Minute
	// touchEvery: a file shown again is marked used at most this often (no write per request).
	touchEvery = time.Minute
	// partPrefix names a file being written; one left by a run that ended is removed at Start.
	partPrefix = "part-"
	// prefetchQueue and prefetchWorkers: pictures fetched as their messages come, two at a time; more
	// waiting than the queue holds are fetched when shown instead.
	prefetchQueue   = 256
	prefetchWorkers = 2
	// sizeEvery: how often a file a connector writes itself is looked at against FileMax.
	sizeEvery = 100 * time.Millisecond
	// fetchSlots: how many fetches from the networks run at once, however many are asked for (the rest
	// wait for a slot, or give up with their askers).
	fetchSlots = 4
)

// flight is one fetch from the network, shared by everyone asking for the media meanwhile. It is cancelled
// once nobody waits for it any more (every asker gone), so an asker that gives up does not leave a download
// running behind it.
type flight struct {
	done  chan struct{}
	entry *Entry
	err   error
	// waiters: askers waiting for it now; cancel stops it; seq: the Forget count when it started (one
	// forgetting its media since must not have it kept).
	waiters int
	cancel  context.CancelFunc
	seq     uint64
}

// forgotten is one Forget: media under prefix fetched before seq are not kept.
type forgotten struct {
	prefix string
	seq    uint64
}

type prefetch struct {
	mxc   string
	fetch Fetch
}

// Cache is one bridge process's media cache.
type Cache struct {
	Dir string
	// Max is the budget in bytes for the cache and the legacy message files together (0: each file goes
	// as soon as another comes: a later "stream only" mode). FileMax is the largest one file may be.
	Max     int64
	FileMax int64
	// TrimLegacy counts the message files saved before direct media in the budget and removes them first
	// when over it (they cannot be fetched again). Off by default: they are kept, and only the cache is held
	// to the budget.
	TrimLegacy bool
	Store      *store.Store
	Log        zerolog.Logger
	// HTTP fetches a network's media given as an address (mediaproxy.GetMediaResponseURL).
	HTTP *http.Client

	mu      sync.Mutex
	flights map[string]*flight
	// total is the budget's bytes as the store counted them at Start, kept as files come and go; partial is
	// the bytes of files being written (they count against the budget while written).
	total   int64
	partial int64
	slots   chan struct{}
	kick    chan struct{}
	// publish: a file is recorded (fill) or an account's media forgotten (Forget) one at a time, so a fetch
	// that ends as its account is removed cannot put its media back.
	publish   sync.Mutex
	forgetSeq uint64
	forgets   []forgotten
	evicting  sync.Mutex
	queue     chan prefetch
	now       func() time.Time
	// ready closes once Start has cleaned the directory and counted the budget, or failed to (initErr): no
	// fetch before (it would race the cleanup and the count), none after a failure.
	ready     chan struct{}
	readyOnce sync.Once
	initErr   error
	started   bool
	// leases are files being opened (by name): eviction leaves them for the moment.
	leases map[string]int
}

// New makes the cache directory and the cache (Start counts what is there and trims it).
func New(dir string, maxBytes, fileMax int64, st *store.Store, log zerolog.Logger) (*Cache, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	return &Cache{Dir: dir, Max: maxBytes, FileMax: fileMax, Store: st, Log: log, HTTP: &http.Client{Timeout: fetchTimeout},
		flights: map[string]*flight{}, queue: make(chan prefetch, prefetchQueue), now: time.Now, ready: make(chan struct{}),
		leases: map[string]int{}, slots: make(chan struct{}, fetchSlots), kick: make(chan struct{}, 1)}, nil
}

// Start makes the directory and its index agree (partial files a previous run left and files with no entry
// removed, entries with no file forgotten: a crash between writing a file and recording it, or the OS
// emptying the cache), counts the budget's bytes, lets fetches in, then trims to the budget (with
// TrimLegacy, the first start after direct media came in trims the legacy files) and runs the prefetch
// workers until ctx ends.
//
// A failure is recorded before fetches are let through, so they answer ErrUnavailable instead of racing an
// uncounted cache; Start may be called again (the app retries), and one that succeeds lets fetches in.
func (c *Cache) Start(ctx context.Context) error {
	err := c.init(ctx)
	c.mu.Lock()
	c.initErr = err
	first := err == nil && !c.started
	if first {
		c.started = true
	}
	c.mu.Unlock()
	c.readyOnce.Do(func() { close(c.ready) })
	if err != nil {
		return fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	if first {
		c.evict(ctx, "")
		for i := 0; i < prefetchWorkers; i++ {
			go c.prefetchLoop(ctx)
		}
		go c.evictLoop(ctx)
	}
	return nil
}

// init reconciles the directory with the index and counts the budget's bytes.
func (c *Cache) init(ctx context.Context) error {
	if err := c.reconcile(ctx); err != nil {
		return err
	}
	cached, legacy, err := c.Store.MediaBytes(ctx)
	if err != nil {
		return err
	}
	if !c.TrimLegacy {
		legacy = 0
	}
	c.mu.Lock()
	c.total = cached + legacy
	c.mu.Unlock()
	c.Log.Info().Int64("cached_bytes", cached).Int64("legacy_bytes", legacy).Int64("budget_bytes", c.Max).Msg("Media cache")
	return nil
}

// reconcile removes partial files and files the index does not know, and forgets entries whose file is gone
// or empty (an empty one is removed too: see ErrEmpty).
func (c *Cache) reconcile(ctx context.Context) error {
	rows, err := c.Store.CachedFiles(ctx)
	if err != nil {
		return err
	}
	known := make(map[string]bool, len(rows))
	for _, r := range rows {
		info, err := os.Stat(filepath.Join(c.Dir, r.File))
		if gone := errors.Is(err, os.ErrNotExist); gone || (err == nil && info.Size() == 0) {
			if _, _, err = c.Store.DropCached(ctx, r.MXC, r.File); err != nil {
				return err
			}
			continue
		}
		known[r.File] = true
	}
	entries, err := os.ReadDir(c.Dir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), partPrefix) || (!e.IsDir() && !known[e.Name()]) {
			_ = os.Remove(filepath.Join(c.Dir, e.Name()))
		}
	}
	return nil
}

// Get is the media's cached file, fetched from the network (once, however many ask at once) when it is not
// there. The fetch lasts while anyone waits for it (within fetchTimeout, once it has one of the fetchSlots):
// when the last asker gives up, it is cancelled and its partial file removed. Nothing is fetched before
// Start has counted the cache.
func (c *Cache) Get(ctx context.Context, mxc string, fetch Fetch) (*Entry, error) {
	select {
	case <-c.ready:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	c.mu.Lock()
	initErr := c.initErr
	c.mu.Unlock()
	if initErr != nil {
		return nil, fmt.Errorf("%w: %w", ErrUnavailable, initErr)
	}
	if e := c.lookup(ctx, mxc); e != nil {
		return e, nil
	}
	c.mu.Lock()
	f := c.flights[mxc]
	if f == nil {
		fctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
		f = &flight{done: make(chan struct{}), cancel: cancel, seq: c.forgetSeq}
		c.flights[mxc] = f
		go c.fly(fctx, mxc, fetch, f)
	}
	f.waiters++
	c.mu.Unlock()
	select {
	case <-f.done:
		c.leave(mxc, f, false)
		return f.entry, f.err
	case <-ctx.Done():
		c.leave(mxc, f, true)
		return nil, ctx.Err()
	}
}

// leave is an asker done waiting for a flight; the last one to give up (gaveUp) cancels it, and a later asker
// starts a fetch of its own.
func (c *Cache) leave(mxc string, f *flight, gaveUp bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if f.waiters--; f.waiters > 0 || !gaveUp {
		return
	}
	select {
	case <-f.done:
		return
	default:
	}
	f.cancel()
	if c.flights[mxc] == f {
		delete(c.flights, mxc)
	}
}

// Forget removes every cached media whose mxc:// URL starts with prefix (a network's, when an account of it is
// removed: a reference does not say which account it is of), stops their fetches under way and keeps any that
// ends after from being recorded: once an account is gone its media are fetched from the network again,
// which refuses them. Files being served at the moment are removed too (an open file still reads to its end).
func (c *Cache) Forget(ctx context.Context, prefix string) (int, error) {
	c.publish.Lock()
	defer c.publish.Unlock()
	c.mu.Lock()
	c.forgetSeq++
	c.forgets = append(c.forgets, forgotten{prefix, c.forgetSeq})
	for mxc, f := range c.flights {
		if strings.HasPrefix(mxc, prefix) {
			f.cancel()
			delete(c.flights, mxc)
		}
	}
	c.mu.Unlock()
	rows, err := c.Store.DropCachedPrefix(ctx, prefix)
	if err != nil {
		return 0, err
	}
	for _, r := range rows {
		if err := os.Remove(filepath.Join(c.Dir, r.File)); err != nil && !errors.Is(err, os.ErrNotExist) {
			c.Log.Warn().Err(err).Msg("Failed to remove a forgotten media file")
		}
		c.add(-r.Size)
	}
	if len(rows) > 0 {
		c.Log.Info().Int("files", len(rows)).Str("prefix", prefix).Msg("Removed the media of a removed account")
	}
	return len(rows), nil
}

// forgottenSince says a Forget since seq covers mxc (c.mu held).
func (c *Cache) forgottenSince(mxc string, seq uint64) bool {
	for _, f := range c.forgets {
		if f.seq > seq && strings.HasPrefix(mxc, f.prefix) {
			return true
		}
	}
	return false
}

// Open is Get with the file opened, so serving it does not race its eviction: the file is leased while it is
// opened (eviction leaves it), and one removed between finding and leasing it is fetched again, once, after
// any fetch of it under way has finished (joining that one could hand back the same removed file).
func (c *Cache) Open(ctx context.Context, mxc string, fetch Fetch) (*os.File, *Entry, error) {
	for try := 0; ; try++ {
		e, err := c.Get(ctx, mxc, fetch)
		if err != nil {
			return nil, nil, err
		}
		name := filepath.Base(e.Path)
		c.lease(name, 1)
		f, err := os.Open(e.Path)
		c.lease(name, -1)
		if err == nil {
			return f, e, nil
		}
		if !errors.Is(err, os.ErrNotExist) || try > 0 {
			return nil, nil, err
		}
		c.awaitFlight(ctx, mxc)
	}
}

// lease marks a file being opened (n 1) or opened (n -1).
func (c *Cache) lease(name string, n int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.leases[name] += n; c.leases[name] <= 0 {
		delete(c.leases, name)
	}
}

// removeUnleased removes a cache file unless it is being opened, the check and the removal under one lock (an Open
// takes its lease under the same lock before opening): never a file an Open has just been given.
func (c *Cache) removeUnleased(name string) (inUse bool, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.leases[name] > 0 {
		return true, nil
	}
	return false, os.Remove(filepath.Join(c.Dir, name))
}

// awaitFlight waits for a fetch of the media under way, if any, to finish.
func (c *Cache) awaitFlight(ctx context.Context, mxc string) {
	c.mu.Lock()
	f := c.flights[mxc]
	c.mu.Unlock()
	if f == nil {
		return
	}
	select {
	case <-f.done:
	case <-ctx.Done():
	}
}

// Prefetch asks for a media to be cached now (a live message's picture), without waiting; dropped when
// the queue is full (it is fetched when shown instead) or already cached.
func (c *Cache) Prefetch(mxc string, fetch Fetch) {
	select {
	case c.queue <- prefetch{mxc, fetch}:
	default:
	}
}

func (c *Cache) prefetchLoop(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case p := <-c.queue:
			if _, err := c.Get(ctx, p.mxc, p.fetch); err != nil && ctx.Err() == nil {
				c.Log.Debug().Err(err).Msg("Prefetching media failed (it is fetched when shown)")
			}
		}
	}
}

func (c *Cache) fly(ctx context.Context, mxc string, fetch Fetch, f *flight) {
	defer func() {
		c.mu.Lock()
		if c.flights[mxc] == f {
			delete(c.flights, mxc)
		}
		close(f.done)
		c.mu.Unlock()
		f.cancel()
	}()
	// Another flight may have put it there between this one's miss and its start.
	if e := c.lookup(ctx, mxc); e != nil {
		f.entry = e
		return
	}
	select {
	case c.slots <- struct{}{}:
		defer func() { <-c.slots }()
	case <-ctx.Done():
		f.err = ctx.Err()
		return
	}
	// Given up on while it waited for its slot, or one came meanwhile.
	if f.err = ctx.Err(); f.err != nil {
		return
	}
	if e := c.lookup(ctx, mxc); e != nil {
		f.entry = e
		return
	}
	ctx, cancel := context.WithTimeout(ctx, fetchTimeout)
	defer cancel()
	f.entry, f.err = c.fill(ctx, mxc, fetch, f.seq)
}

// lookup is the cached file, marked used; nil when not cached (or its file is gone: the OS may empty a
// cache directory).
func (c *Cache) lookup(ctx context.Context, mxc string) *Entry {
	row, err := c.Store.GetCached(ctx, mxc)
	if err != nil {
		return nil
	}
	path := filepath.Join(c.Dir, row.File)
	if _, err = os.Stat(path); err != nil {
		// Only the caller that removed the entry counts its bytes out (two may find the file gone at once), and
		// only this entry: a replacement published since under another file name stays.
		if size, removed, err := c.Store.DropCached(ctx, mxc, row.File); err == nil && removed {
			c.add(-size)
		}
		return nil
	}
	if now := c.now().UnixMilli(); now-row.UsedMS > touchEvery.Milliseconds() {
		_ = c.Store.TouchCached(ctx, mxc, now)
	}
	return &Entry{Path: path, Mime: row.Mime, Size: row.Size}
}

// fill fetches the media into a partial file, renames it into place, records it and trims the budget. The
// fetch's context is cancelled (with ErrTooLarge) as soon as its file passes FileMax. The partial file's bytes
// count against the budget while it is written. Not recorded when a Forget since seq covers it.
func (c *Cache) fill(ctx context.Context, mxc string, fetch Fetch, seq uint64) (*Entry, error) {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	var counted atomic.Int64
	grow := func(n int64) {
		counted.Add(n)
		c.grow(n)
	}
	defer func() { c.grow(-counted.Swap(0)) }()
	resp, err := fetch(ctx)
	if err != nil {
		return nil, err
	}
	tmp, err := os.CreateTemp(c.Dir, partPrefix+"*")
	if err != nil {
		closeResponse(resp)
		return nil, err
	}
	part := tmp.Name()
	published := false
	defer func() {
		if !published {
			_ = os.Remove(part)
		}
	}()
	mime, err := c.write(ctx, cancel, resp, tmp, &part, grow)
	if errors.Is(context.Cause(ctx), ErrTooLarge) {
		return nil, ErrTooLarge
	} else if err != nil {
		return nil, err
	}
	info, err := os.Stat(part)
	if err != nil {
		return nil, err
	}
	if info.Size() > c.FileMax {
		return nil, ErrTooLarge
	}
	if info.Size() == 0 {
		return nil, ErrEmpty
	}
	if mime == "" || mime == "application/octet-stream" {
		mime = sniff(part)
	}
	if shown := c.webForm(ctx, part, mime); shown != mime {
		mime = shown
		if info, err = os.Stat(part); err != nil {
			return nil, err
		}
	}
	name, err := fileName(mxc)
	if err != nil {
		return nil, err
	}
	path := filepath.Join(c.Dir, name)
	if err = c.record(ctx, mxc, seq, part, store.Cached{MXC: mxc, File: name, Mime: mime, Size: info.Size()}, &counted); err != nil {
		return nil, err
	}
	published = true
	c.evict(ctx, mxc)
	return &Entry{Path: path, Mime: mime, Size: info.Size()}, nil
}

// record moves a written file into place and records it, unless a Forget since seq covers it; its bytes move
// from partial (counted) to the budget's total at once.
func (c *Cache) record(ctx context.Context, mxc string, seq uint64, part string, e store.Cached, counted *atomic.Int64) error {
	c.publish.Lock()
	defer c.publish.Unlock()
	c.mu.Lock()
	gone := c.forgottenSince(mxc, seq)
	c.mu.Unlock()
	if gone {
		return ErrForgotten
	}
	path := filepath.Join(c.Dir, e.File)
	if err := os.Rename(part, path); err != nil {
		return err
	}
	old, _ := c.Store.GetCached(ctx, mxc)
	e.UsedMS = c.now().UnixMilli()
	if err := c.Store.PutCached(ctx, e); err != nil {
		// Not recorded: not kept (a file no entry knows would sit outside the budget).
		_ = os.Remove(path)
		return err
	}
	if old != nil {
		// The entry it replaced (its file under another name: each file is its own generation).
		if old.File != e.File {
			_ = os.Remove(filepath.Join(c.Dir, old.File))
		}
		c.add(-old.Size)
	}
	c.mu.Lock()
	c.total += e.Size
	c.partial -= counted.Swap(0)
	c.mu.Unlock()
	return nil
}

// write puts the network's answer into tmp (closed when done) and says its type, refusing it (ErrTooLarge)
// as soon as it is larger than FileMax: at once when the network says its size, while it is written
// otherwise (a connector that writes the file itself, WhatsApp's, is cancelled through `cancel` once the
// file passes it). A connector that writes a file of its own elsewhere (ReplacementFile) has it moved in
// as `part`.
func (c *Cache) write(ctx context.Context, cancel context.CancelCauseFunc, resp mediaproxy.GetMediaResponse, tmp *os.File, part *string, grow func(int64)) (string, error) {
	limited := &limitWriter{w: tmp, left: c.FileMax + 1, grow: grow}
	switch r := resp.(type) {
	case *mediaproxy.GetMediaResponseData:
		defer r.Reader.Close()
		if r.ContentLength > c.FileMax {
			return "", closeWith(tmp, ErrTooLarge)
		}
		_, err := io.Copy(limited, r.Reader)
		return r.ContentType, closeWith(tmp, err)
	case *mediaproxy.GetMediaResponseCallback:
		if r.ContentLength > c.FileMax {
			return "", closeWith(tmp, ErrTooLarge)
		}
		_, err := r.Callback(limited)
		return r.ContentType, closeWith(tmp, err)
	case *mediaproxy.GetMediaResponseFile:
		stop := c.watchSize(tmp.Name(), cancel, grow)
		meta, err := r.Callback(tmp)
		stop()
		if err = closeWith(tmp, err); err != nil {
			return "", err
		}
		if meta == nil {
			meta = &mediaproxy.FileMeta{}
		}
		if meta.ReplacementFile != "" {
			if info, err := os.Stat(meta.ReplacementFile); err == nil && info.Size() > c.FileMax {
				_ = os.Remove(meta.ReplacementFile)
				return "", ErrTooLarge
			}
			if err = moveFile(meta.ReplacementFile, *part); err != nil {
				return "", err
			}
		}
		return meta.ContentType, nil
	case *mediaproxy.GetMediaResponseURL:
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, r.URL, nil)
		if err != nil {
			return "", closeWith(tmp, err)
		}
		res, err := c.HTTP.Do(req)
		if err != nil {
			return "", closeWith(tmp, err)
		}
		defer res.Body.Close()
		if res.StatusCode != http.StatusOK {
			return "", closeWith(tmp, fmt.Errorf("media address answered %d", res.StatusCode))
		}
		if res.ContentLength > c.FileMax {
			return "", closeWith(tmp, ErrTooLarge)
		}
		_, err = io.Copy(limited, res.Body)
		return res.Header.Get("Content-Type"), closeWith(tmp, err)
	default:
		return "", closeWith(tmp, fmt.Errorf("unexpected media response %T", resp))
	}
}

// watchSize cancels the fetch (ErrTooLarge) once the file at `path` is larger than FileMax, looked at every
// sizeEvery while a connector writes it, and counts its growth (grow); the returned func stops looking, and
// returns once it has.
func (c *Cache) watchSize(path string, cancel context.CancelCauseFunc, grow func(int64)) func() {
	done, exited := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(exited)
		t := time.NewTicker(sizeEvery)
		defer t.Stop()
		var seen int64
		for {
			select {
			case <-done:
				return
			case <-t.C:
				info, err := os.Stat(path)
				if err != nil {
					continue
				}
				if info.Size() > seen {
					grow(info.Size() - seen)
					seen = info.Size()
				}
				if info.Size() > c.FileMax {
					cancel(ErrTooLarge)
					return
				}
			}
		}
	}()
	return func() { close(done); <-exited }
}

// closeResponse lets go of an answer that will not be read.
func closeResponse(resp mediaproxy.GetMediaResponse) {
	if r, ok := resp.(*mediaproxy.GetMediaResponseData); ok && r.Reader != nil {
		_ = r.Reader.Close()
	}
}

// add changes the budget's running total.
func (c *Cache) add(n int64) {
	c.mu.Lock()
	c.total += n
	c.mu.Unlock()
}

// grow changes the bytes of files being written; over the budget, the eviction loop is woken (files are removed
// to make room while another is written, not only once it is).
func (c *Cache) grow(n int64) {
	if n == 0 {
		return
	}
	c.mu.Lock()
	c.partial += n
	over := c.total+c.partial > c.Max
	c.mu.Unlock()
	if over && n > 0 {
		select {
		case c.kick <- struct{}{}:
		default:
		}
	}
}

// evictLoop trims the budget whenever files being written take it over.
func (c *Cache) evictLoop(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-c.kick:
			c.evict(ctx, "")
		}
	}
}

// used is the budget's bytes: recorded files and files being written.
func (c *Cache) used() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.total + c.partial
}

func (c *Cache) over() bool { return c.used() > c.Max }

// evict removes files, legacy message files first (oldest first) then the cache's least recently shown,
// until the budget is down to 80% of Max. `keep` (the file just written) stays.
func (c *Cache) evict(ctx context.Context, keep string) {
	if !c.over() {
		return
	}
	c.evicting.Lock()
	defer c.evicting.Unlock()
	target := c.Max * 8 / 10
	removed := 0
	for {
		if c.used() <= target {
			break
		}
		batch, err := c.Store.Evictables(ctx, 64, c.TrimLegacy)
		if err != nil {
			c.Log.Err(err).Msg("Failed to list media to remove")
			return
		}
		progress := false
		for _, e := range batch {
			if e.MXC == keep {
				continue
			}
			if c.used() <= target {
				break
			}
			// The file first: an entry is forgotten only once its file is gone (or was already), and its bytes
			// counted out only by the call that forgot it.
			if e.Legacy {
				err = os.Remove(e.Path)
			} else {
				var inUse bool
				if inUse, err = c.removeUnleased(e.Path); inUse {
					continue
				}
			}
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				c.Log.Warn().Err(err).Msg("Failed to remove a media file")
				continue
			}
			var forgot bool
			size := e.Size
			if e.Legacy {
				forgot, err = c.Store.ForgetLegacyFile(ctx, e.MXC)
			} else {
				// Only the entry with this file: one a lookup forgot and a fetch replaced since stays.
				size, forgot, err = c.Store.DropCached(ctx, e.MXC, e.Path)
			}
			if err != nil {
				c.Log.Err(err).Msg("Failed to forget removed media")
				return
			}
			if forgot {
				c.add(-size)
				removed++
			}
			progress = true
		}
		if !progress {
			break
		}
	}
	if removed > 0 {
		c.Log.Info().Int("files", removed).Msg("Removed media over the cache's budget")
	}
}

// fileName is a cached file's name: a hash of its mxc:// URL and a random part, so each time it is fetched is a
// file of its own (a removal of an older one never touches a newer).
func fileName(mxc string) (string, error) {
	h := sha256.Sum256([]byte(mxc))
	gen := make([]byte, 4)
	if _, err := rand.Read(gen); err != nil {
		return "", err
	}
	return hex.EncodeToString(h[:16]) + "-" + hex.EncodeToString(gen), nil
}

type limitWriter struct {
	w    io.Writer
	left int64
	grow func(int64)
}

func (l *limitWriter) Write(p []byte) (int, error) {
	if int64(len(p)) > l.left {
		return 0, ErrTooLarge
	}
	n, err := l.w.Write(p)
	l.left -= int64(n)
	if l.grow != nil {
		l.grow(int64(n))
	}
	return n, err
}

func closeWith(f *os.File, err error) error {
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

func moveFile(src, dst string) error {
	if err := os.Rename(src, dst); err == nil {
		return nil
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err = io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	_ = os.Remove(src)
	return out.Close()
}

func sniff(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return "application/octet-stream"
	}
	defer f.Close()
	buf := make([]byte, 512)
	n, _ := io.ReadFull(f, buf)
	return http.DetectContentType(buf[:n])
}

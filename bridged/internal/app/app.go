// Package app wires hachi-bridged together: store, bridges, login manager, sender, ws hub and
// the HTTP API. cmd/hachi-bridged and the end-to-end tests both build it.
package app

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/rs/zerolog"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/status"
	"maunium.net/go/mautrix/id"
	"maunium.net/go/mautrix/mediaproxy"

	"github.com/hachi-hq/hachi-inbox/bridged/internal/accounts"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/api"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/bridges"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/egress"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/login"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/mediacache"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/send"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/store"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/views"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/ws"
)

type Options struct {
	DataDir  string
	Listen   string
	Token    string
	Version  string
	Networks []bridges.Network
	Log      zerolog.Logger
	// Extra mounts more routes (test control) behind the API's auth.
	Extra func(a *App, mux *http.ServeMux)
	// DirectMedia: the networks give their media by reference, fetched when first shown (a live message's
	// picture as it comes) into the media cache, instead of downloading every file as it comes.
	DirectMedia bool
	// CacheDir is the media cache's directory (default <DataDir>/media-cache; the command's default is the
	// user cache directory) and MediaCacheBytes its budget, legacy message files included (default 500 MB).
	CacheDir        string
	MediaCacheBytes int64
	// TrimOldMedia counts the message files saved before direct media in the budget (removing them first when over
	// it); off, they are kept.
	TrimOldMedia bool
	// ClearLeftovers deletes, at the start, what removed accounts left on a network without an account. Off, it is only
	// counted and logged, unless an account was removed there since the last start (task #626: off everywhere unless
	// --clear-leftovers).
	ClearLeftovers bool
	// Egress (optional) moves the proxied networks to a backup address (the caller closes it, after the App).
	Egress *egress.Forwarder
}

// DefaultMediaCacheBytes is the media budget when Options gives none.
const DefaultMediaCacheBytes = 500 << 20

type App struct {
	Opts    Options
	Store   *store.Store
	Hub     *ws.Hub
	API     *api.API
	Bridges []*bridges.Bridge
	Logins  *login.Manager
	Sender  *send.Sender
	Media   *mediacache.Cache
	Log     zerolog.Logger

	server *http.Server
	cancel context.CancelFunc
	done   chan struct{}
	// Counted is closed once what removed accounts left has been counted, or the app closes (for tests).
	Counted chan struct{}
}

// New opens the store and prepares every bridge (nothing connects yet).
func New(opts Options) (*App, error) {
	st, err := store.Open(opts.DataDir)
	if err != nil {
		return nil, err
	}
	// An index that only makes lists faster and could not be built (a full disk): said, and the start goes on.
	for _, e := range st.IndexErrors() {
		opts.Log.Warn().Err(e).Msg("Could not build a store index; chats are listed without it (slower) and the next start tries again")
	}
	a := &App{Opts: opts, Store: st, Log: opts.Log, done: make(chan struct{}), Counted: make(chan struct{})}
	a.Sender = send.New(st, opts.Log.With().Str("component", "send").Logger())
	a.API = &api.API{Token: opts.Token, Version: opts.Version, BaseURL: "http://" + opts.Listen, Store: st, Sender: a.Sender,
		Egress: opts.Egress, Log: opts.Log.With().Str("component", "api").Logger()}
	a.API.Views = &views.Views{Store: st, Dir: a.API, Now: time.Now}
	a.Hub = ws.NewHub(st, a.API, opts.Log.With().Str("component", "ws").Logger())
	a.API.Hub = a.Hub
	st.SetNotifier(a.Hub.Notify)
	a.Logins = login.NewManager(opts.Log.With().Str("component", "login").Logger(), a.API.Account)
	a.Logins.Connecting = func(b *bridges.Bridge, ul *bridgev2.UserLogin) bool {
		stat, _ := accounts.Status(st.GetAccountState(context.Background(), b.Net.BridgeID, string(ul.ID)))
		return stat == "connecting"
	}
	a.API.Logins = a.Logins
	hooks := bridges.Hooks{
		BridgeState: func(b *bridges.Bridge, state *status.BridgeState) {
			if err := accounts.Record(context.Background(), st, b.Net.BridgeID, state); err != nil {
				b.Log.Err(err).Msg("Failed to save bridge state")
			}
			// An account removed (by the owner, replaced by another, or logged out by the network): its cached
			// media must not be served from the cache any more.
			if state.StateEvent == status.StateLoggedOut {
				a.API.ForgetMedia(context.Background(), b)
			}
		},
		MessageStatus: func(b *bridges.Bridge, s *bridgev2.MessageStatus, info *bridgev2.MessageStatusEventInfo) {
			a.Sender.OnStatus(context.Background(), b, s, info)
		},
	}
	for _, n := range opts.Networks {
		b, err := bridges.Open(n, opts.DataDir, st, opts.Log, hooks)
		if err != nil {
			a.closeBridges()
			_ = st.Close()
			return nil, fmt.Errorf("%s: %w", n.Name, err)
		}
		b.ClearLeftovers = opts.ClearLeftovers
		a.Bridges = append(a.Bridges, b)
	}
	a.API.Bridges = a.Bridges
	for _, b := range a.Bridges {
		b.Matrix.Hooks.Typing = a.Hub.Typing
	}
	a.Sender.Confirmed = a.sendConfirmed
	if err = a.openMedia(); err != nil {
		a.closeBridges()
		_ = st.Close()
		return nil, err
	}
	if opts.Extra != nil {
		a.API.Extra = func(mux *http.ServeMux) { opts.Extra(a, mux) }
	}
	return a, nil
}

// openMedia makes the media cache and, with DirectMedia, has every bridge give its media by reference into it.
func (a *App) openMedia() error {
	dir := a.Opts.CacheDir
	if dir == "" {
		dir = filepath.Join(a.Opts.DataDir, "media-cache")
	}
	budget := a.Opts.MediaCacheBytes
	if budget <= 0 {
		budget = DefaultMediaCacheBytes
	}
	cache, err := mediacache.New(dir, budget, api.MaxMedia, a.Store, a.Log.With().Str("component", "media").Logger())
	if err != nil {
		return fmt.Errorf("media cache: %w", err)
	}
	cache.TrimLegacy = a.Opts.TrimOldMedia
	a.Media, a.API.Media = cache, cache
	key, err := mediaKey(a.Opts.DataDir)
	if err != nil {
		return fmt.Errorf("media key: %w", err)
	}
	// The references made before they were signed, recorded once so they stay served.
	start := time.Now()
	if n, err := a.Store.CollectUnsignedRefs(context.Background()); err != nil {
		return fmt.Errorf("unsigned media references: %w", err)
	} else if n > 0 {
		a.Log.Info().Int("references", n).Dur("took", time.Since(start)).Msg("Recorded unsigned media references")
	}
	unsigned := func(ctx context.Context, uri string) bool { return a.Store.IsUnsignedRef(ctx, uri) }
	for _, b := range a.Bridges {
		m := b.Matrix
		fetch := func(uri string) mediacache.Fetch {
			return func(ctx context.Context) (mediaproxy.GetMediaResponse, error) { return m.Download(ctx, uri) }
		}
		// Reading references works whether or not new ones are made (direct media off is a rollback that
		// must not break media already shown).
		m.Key, m.Unsigned = key, unsigned
		m.Fetch = func(ctx context.Context, uri string) (string, error) {
			e, err := cache.Get(ctx, uri, fetch(uri))
			if err != nil {
				return "", err
			}
			return e.Path, nil
		}
		if a.Opts.DirectMedia {
			m.DirectMedia = true
			m.Hooks.Prefetch = func(uri string) { cache.Prefetch(uri, fetch(uri)) }
		}
	}
	return nil
}

// mediaKey is the key that signs direct-media references: 32 random bytes in <data>/media.key (0600), made
// the first time. Losing it only makes the references already shown unreadable (they are refused, not
// misread).
func mediaKey(dataDir string) ([]byte, error) {
	path := filepath.Join(dataDir, "media.key")
	if key, err := os.ReadFile(path); err == nil {
		if len(key) != 32 {
			return nil, fmt.Errorf("%s is not a key (%d bytes)", path, len(key))
		}
		return key, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	if _, err = f.Write(key); err != nil {
		f.Close()
		_ = os.Remove(path)
		return nil, err
	}
	return key, f.Close()
}

// Handler is the HTTP API.
func (a *App) Handler() http.Handler { return a.API.Handler() }

// sendConfirmer is a network connector that can tell, at start, whether its network confirmed a send (X's: task #544).
// HachiFinishMerges then finishes what it merged into sends (a copy of a send still shown) that a stop left unfinished.
type sendConfirmer interface {
	HachiSendConfirmed(ctx context.Context, eventID id.EventID) (bool, error)
	HachiFinishMerges(ctx context.Context) (int, error)
}

// sendConfirmed is Sender.Confirmed: whether a network that confirms sends late (X) has proof it took the send.
func (a *App) sendConfirmed(ctx context.Context, eventID string) bool {
	for _, b := range a.Bridges {
		c, ok := b.Connector.(sendConfirmer)
		if !b.Net.ConfirmsUnknownSends || !ok {
			continue
		}
		if yes, err := c.HachiSendConfirmed(ctx, id.EventID(eventID)); err != nil {
			b.Log.Warn().Err(err).Str("event_id", eventID).Msg("Failed to check whether the network confirmed a send")
		} else if yes {
			return true
		}
	}
	return false
}

// StartBridges makes sends a previous run left pending unknown, connects every bridge, then lets what waits to be sent go.
func (a *App) StartBridges(ctx context.Context) error {
	if n, err := a.Sender.Recover(ctx); err != nil {
		return err
	} else if n > 0 {
		a.Log.Warn().Int("count", n).Msg("Nobody knows whether sends the last run left pending arrived (UNKNOWN_OUTCOME)")
	}
	for _, b := range a.Bridges {
		if c, ok := b.Connector.(sendConfirmer); ok && b.Net.ConfirmsUnknownSends {
			if left, err := c.HachiFinishMerges(ctx); err != nil {
				b.Log.Warn().Err(err).Msg("Failed to finish merges of copies into sends")
			} else if left > 0 {
				b.Log.Warn().Int("count", left).Msg("Merges of copies into sends still unfinished")
			}
		}
	}
	for _, b := range a.Bridges {
		if err := b.Start(ctx); err != nil {
			return fmt.Errorf("start %s: %w", b.Net.Name, err)
		}
	}
	// Task #121: a login the owner's plan paused stays disconnected after a restart.
	a.API.DisconnectPaused(ctx)
	a.Sender.Start(a.API.Bridge)
	bg, cancel := context.WithCancel(context.Background())
	a.cancel = cancel
	go a.background(bg)
	// Task #626. Now that every account has started; one network after the other, since each count is a long read.
	go func() {
		defer close(a.Counted)
		for _, b := range a.Bridges {
			if bg.Err() == nil {
				b.CountLeftovers(bg)
			}
		}
	}()
	if a.Opts.Egress != nil {
		go a.afterMoves(bg)
	}
	// Counting the media and trimming it to the budget may remove many files the first time: not in the way.
	// A cache that cannot start answers media requests MEDIA_CACHE_UNAVAILABLE and is tried again.
	go func() {
		for {
			err := a.Media.Start(bg)
			if err == nil {
				return
			}
			a.Log.Error().Err(err).Msg("The media cache could not start: networks' media cannot be shown; trying again in 30 s")
			select {
			case <-bg.Done():
				return
			case <-time.After(30 * time.Second):
			}
		}
	}()
	return nil
}

// background keeps app.state.updated current, prunes the event log and deletes media nothing
// shows any more.
func (a *App) background(ctx context.Context) {
	defer close(a.done)
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	lastPrune := time.Time{}
	for {
		a.Hub.SetAppState(a.API.AppState(ctx))
		if time.Since(lastPrune) > time.Hour {
			if err := a.Hub.Prune(ctx); err != nil {
				a.Log.Err(err).Msg("Failed to prune the event log")
			}
			if n, err := a.Store.CollectMedia(ctx); err != nil {
				a.Log.Err(err).Msg("Failed to collect media")
			} else if n > 0 {
				a.Log.Info().Int("files", n).Msg("Deleted media nothing shows any more")
			}
			lastPrune = time.Now()
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// Serve listens on opts.Listen until ctx ends.
func (a *App) Serve(ctx context.Context) error {
	ln, err := net.Listen("tcp", a.Opts.Listen)
	if err != nil {
		return err
	}
	a.server = &http.Server{Handler: a.Handler(), ReadHeaderTimeout: 10 * time.Second}
	errc := make(chan error, 1)
	go func() { errc <- a.server.Serve(ln) }()
	a.Log.Info().Str("listen", a.Opts.Listen).Str("version", a.Opts.Version).Msg("hachi-bridged ready")
	select {
	case <-ctx.Done():
		return nil
	case err = <-errc:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	}
}

func (a *App) closeBridges() {
	for _, b := range a.Bridges {
		b.Stop()
	}
}

// Close shuts everything down in order: HTTP, logins, sends, bridges, sockets, store. The sockets
// close after the bridges: until a network connection is down, messages and send statuses still
// arrive (and are acknowledged to the network), and each must get its seq in the event log.
func (a *App) Close() {
	if a.server != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_ = a.server.Shutdown(ctx)
		cancel()
	}
	if a.cancel != nil {
		a.cancel()
		<-a.done
		<-a.Counted
	}
	a.Logins.Cleanup()
	a.Sender.Drain(5 * time.Second)
	a.closeBridges()
	a.Hub.Close()
	_ = a.Store.Close()
}

// Package egress keeps an inbox's proxied traffic (Messenger, Instagram, LinkedIn and X: bridges.MetaProxyEnv) on a
// working address when the host gives it a backup one. The networks' clients all take one small proxy on loopback as
// theirs; it passes their connections on through the address in use. When that address dies, new connections go out
// through the other one and every connection over the old one is closed, so the clients connect again as after any
// network drop: without a restart, and all of them on the same address, never half and half.
//
// Nothing here logs or shows an address, a user or a password: only "primary" or "backup", and why.
package egress

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	stdlog "log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/rs/zerolog"
)

// Timings say when an address counts as dead. Zero fields take DefaultTimings'.
type Timings struct {
	// Idle is between two probes while the address works, Busy after a failure.
	Idle, Busy time.Duration
	// Probe is how long one probe may take.
	Probe time.Duration
	// Dead is how long every probe must have failed before a move.
	Dead time.Duration
	// Stay is the least time between two moves.
	Stay time.Duration
}

// DefaultTimings move an inbox about a minute after its address died.
var DefaultTimings = Timings{Idle: 15 * time.Second, Busy: 3 * time.Second, Probe: 6 * time.Second, Dead: 55 * time.Second, Stay: 15 * time.Minute}

// DefaultProbes are hosts of independent companies: one that is down, or that a proxy refuses, says nothing of the address.
var DefaultProbes = []string{"www.google.com:443", "www.cloudflare.com:443", "www.apple.com:443"}

// Options are what Start needs. Primary and Backup are proxy URLs as bridges.MetaProxy gives them.
type Options struct {
	Primary, Backup string
	// DataDir keeps which address is in use across restarts (StateFile).
	DataDir string
	Log     zerolog.Logger
	Timings Timings
	Probes  []string
}

// StateFile is where, in the data directory, the last move is kept.
const StateFile = "egress.json"

// state is StateFile's content. Using is a hash: the file is in backups, the address must not be (nor, hashed or not, its
// password).
type state struct {
	Using  string    `json:"using"`
	Moved  time.Time `json:"moved"`
	Reason string    `json:"reason"`
}

// Status is what /v1/info says of the address in use.
type Status struct {
	// Using is "primary" or "backup", Since when it took over (or the start, when it never moved).
	Using string    `json:"using"`
	Since time.Time `json:"since"`
	// Reason is why it moved there (empty when it never did).
	Reason string `json:"reason,omitempty"`
}

// Forwarder is the proxy on loopback.
type Forwarder struct {
	opts       Options
	log        zerolog.Logger
	addresses  [2]*upstream // primary, backup
	listener   net.Listener
	server     *http.Server
	user, pass string

	ctx    context.Context
	cancel context.CancelFunc
	kick   chan struct{} // a dial failed: probe now
	moves  chan struct{}
	worked atomic.Int64 // when a client's own connection last went through the address in use (UnixNano)

	mu     sync.Mutex
	using  *upstream
	since  time.Time
	moved  time.Time // zero: never
	reason string
	// epoch ends at a move, and with it every connection made in it.
	epoch    context.Context
	endEpoch context.CancelFunc
}

// Start listens on loopback and watches the address in use: the one the last run moved to, or the primary.
func Start(opts Options) (*Forwarder, error) {
	t := &opts.Timings
	for _, d := range []struct{ v, def *time.Duration }{{&t.Idle, &DefaultTimings.Idle}, {&t.Busy, &DefaultTimings.Busy},
		{&t.Probe, &DefaultTimings.Probe}, {&t.Dead, &DefaultTimings.Dead}, {&t.Stay, &DefaultTimings.Stay}} {
		if *d.v == 0 {
			*d.v = *d.def
		}
	}
	if len(opts.Probes) == 0 {
		opts.Probes = DefaultProbes
	}
	f := &Forwarder{opts: opts, log: opts.Log, user: rand.Text(), pass: rand.Text(), since: time.Now(),
		kick: make(chan struct{}, 1), moves: make(chan struct{}, 1)}
	for i, raw := range []string{opts.Primary, opts.Backup} {
		u, err := newUpstream([]string{"primary", "backup"}[i], raw)
		if err != nil {
			return nil, err
		}
		f.addresses[i] = u
	}
	f.using = f.addresses[0]
	f.load()
	var err error
	if f.listener, err = net.Listen("tcp", "127.0.0.1:0"); err != nil {
		return nil, err
	}
	f.ctx, f.cancel = context.WithCancel(context.Background())
	f.epoch, f.endEpoch = context.WithCancel(f.ctx)
	f.server = &http.Server{Handler: f, ReadHeaderTimeout: 10 * time.Second, ErrorLog: stdlog.New(io.Discard, "", 0)}
	go func() { _ = f.server.Serve(f.listener) }()
	go f.watch()
	f.log.Info().Str("using", f.using.name).Msg("There is a backup proxy address: the networks' connections move to it by themselves")
	return f, nil
}

// URL is the proxy to give the networks' clients. Its password is this run's own: another process in the container
// cannot go out through it.
func (f *Forwarder) URL() string {
	return (&url.URL{Scheme: "http", User: url.UserPassword(f.user, f.pass), Host: f.listener.Addr().String()}).String()
}

// Status says which address is in use.
func (f *Forwarder) Status() Status {
	f.mu.Lock()
	defer f.mu.Unlock()
	return Status{Using: f.using.name, Since: f.since.UTC().Truncate(time.Second), Reason: f.reason}
}

// Moves gets a value after each move (one is kept for a reader that comes later).
func (f *Forwarder) Moves() <-chan struct{} { return f.moves }

// Close stops the proxy and closes every connection through it.
func (f *Forwarder) Close() {
	f.cancel()
	_ = f.server.Close()
}

// current is the address in use and its epoch.
func (f *Forwarder) current() (*upstream, context.Context) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.using, f.epoch
}

func (f *Forwarder) other(u *upstream) *upstream {
	if u == f.addresses[0] {
		return f.addresses[1]
	}
	return f.addresses[0]
}

// move puts the inbox on another address and closes every connection over the old one.
func (f *Forwarder) move(to *upstream, reason string) {
	now := time.Now()
	f.mu.Lock()
	end := f.endEpoch
	f.using, f.since, f.moved, f.reason = to, now, now, reason
	f.epoch, f.endEpoch = context.WithCancel(f.ctx)
	f.mu.Unlock()
	end()
	f.log.Warn().Str("using", to.name).Str("reason", reason).Msg("The proxy address in use died: moved to the other one")
	if err := f.save(state{Using: to.id, Moved: now, Reason: reason}); err != nil {
		f.log.Err(err).Msg("Could not keep which proxy address is in use: a restart begins with the primary")
	}
	select {
	case f.moves <- struct{}{}:
	default:
	}
}

// load takes the last run's choice. One that is neither of today's addresses (the host gave others) counts for nothing.
func (f *Forwarder) load() {
	raw, err := os.ReadFile(filepath.Join(f.opts.DataDir, StateFile))
	if errors.Is(err, fs.ErrNotExist) {
		return
	}
	var s state
	if err == nil {
		err = json.Unmarshal(raw, &s)
	}
	if err != nil {
		f.log.Err(err).Msg("Could not read which proxy address was in use: starting with the primary")
		return
	}
	for _, u := range f.addresses {
		if u.id == s.Using {
			f.using, f.reason = u, s.Reason
			// A clock set back since must not forbid the next move for longer than Stay.
			if f.moved = s.Moved; f.moved.After(f.since) {
				f.moved = f.since
			}
			f.since = f.moved
		}
	}
}

func (f *Forwarder) save(s state) error {
	raw, err := json.Marshal(s)
	if err != nil {
		return err
	}
	path := filepath.Join(f.opts.DataDir, StateFile)
	if err = os.WriteFile(path+".tmp", raw, 0o600); err != nil {
		return err
	}
	return os.Rename(path+".tmp", path)
}

// hash names an address without giving it away: the same one with a new password is still the same.
func hash(u *url.URL) string {
	sum := sha256.Sum256([]byte(u.Scheme + "://" + u.User.Username() + "@" + u.Host))
	return hex.EncodeToString(sum[:])
}

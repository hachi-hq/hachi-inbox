// hachi-bridged runs the open-source mautrix bridgev2 network connectors (WhatsApp, Telegram, Instagram, LinkedIn, Messenger and X) with no
// Matrix homeserver, keeps chats in local SQLite and serves the part of the Beeper Desktop API
// the HACHI connector uses, on 127.0.0.1. It replaces Beeper Server in a HACHI cloud container.
//
// Licensed under the GNU Affero General Public License v3.0 (see LICENSE): it links the
// AGPL mautrix connectors.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"slices"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/rs/zerolog"

	"github.com/hachi-hq/hachi-inbox/bridged/internal/app"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/bridges"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/demo"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/egress"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/networks/imessage"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/networks/instagram"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/networks/linkedin"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/networks/messenger"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/networks/telegram"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/networks/twitter"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/networks/whatsapp"
)

var version = "dev"

// clearLeftoversEnv is --clear-leftovers for an inbox in the cloud, whose arguments the connector gives: an image made for
// one inbox sets it (task #626). No other image does.
const clearLeftoversEnv = "HACHI_BRIDGED_CLEAR_LEFTOVERS"

// networks are the --networks names this binary knows. testcontrol.go adds fakenet.
var networks = map[string]func() bridges.Network{
	"whatsapp":  whatsapp.Network,
	"imessage":  func() bridges.Network { return imessage.Network("") }, // run gives it the data directory
	"instagram": instagram.Network,
	"linkedin":  linkedin.Network,
	"messenger": messenger.Network,
	"telegram":  telegram.Network,
	"twitter":   twitter.Network,
}

// extraRoutes mounts test control when built with -tags testcontrol.
var extraRoutes func(a *app.App, mux *http.ServeMux)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "hachi-bridged:", err)
		os.Exit(1)
	}
}

func run() error {
	listen := flag.String("listen", "127.0.0.1:23375", "where the API listens (loopback)")
	dataDir := flag.String("data", "", "data directory (store.db, net/, media/, cache/, LOCK)")
	tokenFile := flag.String("token-file", "", "file holding the API bearer token (HACHI_BRIDGED_TOKEN overrides it)")
	nets := flag.String("networks", "whatsapp", "comma-separated networks to run ("+strings.Join(knownNetworks(), ", ")+")")
	logLevel := flag.String("log-level", "info", "debug, info, warn or error")
	directMedia := flag.Bool("direct-media", true, "networks give their media by reference, fetched when first shown into the media cache (false: every file downloaded as it comes, as before)")
	cacheDir := flag.String("cache-dir", "", "the media cache's directory (default <user cache dir>/hachi-bridged/media: ~/Library/Caches on a Mac, $XDG_CACHE_HOME on Linux)")
	cacheMB := flag.Int64("media-cache-mb", 500, "the media cache's budget in MB")
	trimOld := flag.Bool("trim-old-media", false, "count the message files saved before direct media in the budget and remove them first, oldest first, when over it (they cannot be fetched again; off: they are kept)")
	clearLeft := flag.Bool("clear-leftovers", os.Getenv(clearLeftoversEnv) == "1", "at the start, delete what removed accounts left on a network without an account (off: it is only counted; "+clearLeftoversEnv+"=1 turns it on)")
	showVersion := flag.Bool("version", false, "print the version and exit")
	flag.Parse()
	if *showVersion {
		fmt.Println(version)
		return nil
	}

	level, err := zerolog.ParseLevel(*logLevel)
	if err != nil {
		return fmt.Errorf("--log-level: %w", err)
	}
	log := zerolog.New(zerolog.ConsoleWriter{Out: os.Stderr, NoColor: true, TimeFormat: time.RFC3339}).Level(level).With().Timestamp().Logger()

	if host, _, err := net.SplitHostPort(*listen); err != nil {
		return fmt.Errorf("--listen: %w", err)
	} else if ip := net.ParseIP(host); host != "localhost" && (ip == nil || !ip.IsLoopback()) {
		// The API holds every chat of every account: never reachable from outside the container.
		return fmt.Errorf("--listen must be a loopback address, got %q", host)
	}
	if *dataDir == "" {
		return errors.New("--data is required")
	}
	selected, err := parseNetworks(*nets)
	if err != nil {
		return err
	}
	// An image built without Telegram's api_hash runs the other networks; Telegram stays off (not offered).
	selected = slices.DeleteFunc(selected, func(n bridges.Network) bool {
		if n.Name == "telegram" && telegram.APIHash() == "" {
			log.Warn().Msg("Telegram is off: this image has no api_hash")
			return true
		}
		return false
	})
	selected = withIMessage(*dataDir, selected, log)
	selected = withDemo(*dataDir, selected, log)
	token, err := readToken(*tokenFile)
	if err != nil {
		return err
	}
	if err = os.MkdirAll(*dataDir, 0o700); err != nil {
		return err
	}
	unlock, err := lockDataDir(*dataDir)
	if err != nil {
		return err
	}
	defer unlock()
	setMemoryLimit(log)
	if used, err := bridges.UseMetaProxyFile(*dataDir); err != nil {
		return fmt.Errorf("%s: %w", bridges.MetaProxyFile, err)
	} else if used {
		log.Info().Msg("Messenger, Instagram, LinkedIn and X go through the proxy in the data directory's meta-proxy file")
	}
	eg := startEgress(*dataDir, log)
	if eg != nil {
		defer eg.Close()
	}

	if *cacheDir == "" {
		base, err := os.UserCacheDir()
		if err != nil {
			return fmt.Errorf("--cache-dir: no user cache directory (%w); give one", err)
		}
		*cacheDir = filepath.Join(base, "hachi-bridged", "media")
	}
	a, err := app.New(app.Options{DataDir: *dataDir, Listen: *listen, Token: token, Version: version, Networks: selected, Log: log, Extra: extraRoutes,
		DirectMedia: *directMedia, CacheDir: *cacheDir, MediaCacheBytes: *cacheMB << 20, TrimOldMedia: *trimOld, ClearLeftovers: *clearLeft, Egress: eg})
	if err != nil {
		return err
	}
	defer a.Close()
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	if err = a.StartBridges(ctx); err != nil {
		return err
	}
	return a.Serve(ctx)
}

// startEgress puts the forwarder between the networks and the inbox's proxy when the host gave a backup address too:
// MetaProxyEnv then names the forwarder. Without a backup, or with one that cannot be used, everything is as before
// (nil): a backup must never be what stops an inbox.
func startEgress(dataDir string, log zerolog.Logger) *egress.Forwarder {
	backup, err := bridges.MetaProxyBackup()
	if err != nil {
		log.Error().Err(err).Msg("No backup proxy address")
		return nil
	}
	primary, err := bridges.MetaProxy()
	if err != nil || primary == "" || backup == "" || backup == primary {
		return nil // a primary that cannot be read stops the networks that need it (their NewConnector)
	}
	f, err := egress.Start(egress.Options{Primary: primary, Backup: backup, DataDir: dataDir, Log: log.With().Str("component", "egress").Logger()})
	if err == nil {
		if err = os.Setenv(bridges.MetaProxyEnv, f.URL()); err == nil {
			return f
		}
		f.Close()
	}
	log.Error().Err(err).Msg("No backup proxy address: could not start the forwarder")
	return nil
}

func knownNetworks() []string {
	out := make([]string, 0, len(networks))
	for name := range networks {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// withDemo adds the Demo chat app when the data directory holds its marker file (demo.Enabled): one inbox's
// own data, which only an operator on the server writes. Never by --networks.
func withDemo(dataDir string, selected []bridges.Network, log zerolog.Logger) []bridges.Network {
	if !demo.Enabled(dataDir) {
		return selected
	}
	log.Info().Msg("The Demo chat app is on (its marker file is in the data directory)")
	return append(selected, demo.Network(log))
}

// withIMessage gives iMessage the data directory, where the Mac app says the owner turned it on. On a computer without
// Messages it stays off and the other networks run.
func withIMessage(dataDir string, selected []bridges.Network, log zerolog.Logger) []bridges.Network {
	i := slices.IndexFunc(selected, func(n bridges.Network) bool { return n.Name == imessage.Name })
	if i < 0 {
		return selected
	}
	if !imessage.Supported() {
		log.Warn().Msg("iMessage is off: only a Mac has Messages")
		return slices.Delete(selected, i, i+1)
	}
	selected[i] = imessage.Network(dataDir)
	return selected
}

func parseNetworks(list string) ([]bridges.Network, error) {
	var out []bridges.Network
	seen := map[string]bool{}
	for _, name := range strings.Split(list, ",") {
		name = strings.ToLower(strings.TrimSpace(name))
		if name == "" || seen[name] {
			continue
		}
		mk, ok := networks[name]
		if !ok {
			return nil, fmt.Errorf("--networks: unknown network %q (known: %s)", name, strings.Join(knownNetworks(), ", "))
		}
		seen[name] = true
		out = append(out, mk())
	}
	if len(out) == 0 {
		return nil, errors.New("--networks: no network given")
	}
	return out, nil
}

// readToken: HACHI_BRIDGED_TOKEN wins over --token-file. The supervisor makes a random one per
// container start and hands it to both the connector and us.
func readToken(file string) (string, error) {
	if t := strings.TrimSpace(os.Getenv("HACHI_BRIDGED_TOKEN")); t != "" {
		return checkToken(t)
	}
	if file == "" {
		return "", errors.New("no token: set HACHI_BRIDGED_TOKEN or --token-file")
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		return "", fmt.Errorf("--token-file: %w", err)
	}
	return checkToken(strings.TrimSpace(string(raw)))
}

func checkToken(t string) (string, error) {
	if len(t) < 16 {
		return "", errors.New("the API token must be at least 16 characters")
	}
	return t, nil
}

// lockDataDir takes an exclusive flock on <data>/LOCK: two instances on one data directory
// would corrupt the network sessions.
func lockDataDir(dir string) (func(), error) {
	f, err := os.OpenFile(filepath.Join(dir, "LOCK"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("another hachi-bridged is using %s (LOCK is held)", dir)
	}
	_ = f.Truncate(0)
	_, _ = f.WriteString(strconv.Itoa(os.Getpid()) + "\n")
	return func() {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		_ = f.Close()
	}, nil
}

// setMemoryLimit gives the GC a soft limit when GOMEMLIMIT is not set: 70% of the container's
// cgroup memory limit, so the heap is collected before the kernel OOM-kills the tenant.
func setMemoryLimit(log zerolog.Logger) {
	if os.Getenv("GOMEMLIMIT") != "" {
		return
	}
	raw, err := os.ReadFile("/sys/fs/cgroup/memory.max")
	if err != nil {
		return
	}
	limit, err := strconv.ParseInt(strings.TrimSpace(string(raw)), 10, 64)
	if err != nil || limit <= 0 {
		return
	}
	soft := limit * 7 / 10
	debug.SetMemoryLimit(soft)
	log.Info().Int64("bytes", soft).Msg("Set GC memory limit from cgroup")
}

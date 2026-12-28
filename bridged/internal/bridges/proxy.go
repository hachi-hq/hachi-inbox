package bridges

import (
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

// MetaProxyEnv names the proxy this inbox's Messenger, Instagram, LinkedIn and X traffic goes out through: a URL
// (http://, https:// or socks5://, with the user and password in it). The host gives each inbox its own address in
// its owner's country, so those networks see a home connection there, not our server's (tasks #160, #167).
// WhatsApp, Telegram and Signal do not use it. Empty: straight out.
const MetaProxyEnv = "HACHI_META_PROXY"

// MetaProxyBackupEnv names the address, written the same way, that takes over when MetaProxyEnv's dies (package
// egress). With one, hachi-bridged sets its own MetaProxyEnv to its forwarder's URL at start. Empty: no backup.
const MetaProxyBackupEnv = "HACHI_META_PROXY_BACKUP"

// MetaProxy is MetaProxyEnv's proxy, or "" when it is not set. A value that is not a proxy URL is an error: the
// inbox would otherwise reach those networks from the server's own address without anyone noticing.
func MetaProxy() (string, error) { return proxyFrom(MetaProxyEnv) }

// MetaProxyBackup is MetaProxyBackupEnv's proxy, read as MetaProxy reads its own.
func MetaProxyBackup() (string, error) { return proxyFrom(MetaProxyBackupEnv) }

func proxyFrom(env string) (string, error) {
	raw := strings.TrimSpace(os.Getenv(env))
	if raw == "" {
		return "", nil
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return "", fmt.Errorf("%s is not a proxy URL", env)
	}
	switch u.Scheme {
	case "http", "https", "socks5":
		return raw, nil
	case "socks5h":
		// Messenger's encrypted chats (whatsmeow) refuse socks5h and would go out straight (release review, 2026-11-25);
		// socks5 already has the proxy resolve names, for every network's client.
		u.Scheme = "socks5"
		return u.String(), nil
	}
	return "", fmt.Errorf("%s: unsupported proxy scheme %q", env, u.Scheme)
}

// MetaProxyFile is where, in the data directory, a proxy for MetaProxyEnv may be written by hand for a test (one
// line). It sits on the encrypted disk and in backups: remove it after the test. The host's own way is the env.
const MetaProxyFile = "meta-proxy"

// UseMetaProxyFile sets MetaProxyEnv from dataDir's MetaProxyFile when the env has none and the file exists. It says
// whether it did.
func UseMetaProxyFile(dataDir string) (bool, error) {
	if strings.TrimSpace(os.Getenv(MetaProxyEnv)) != "" {
		return false, nil
	}
	b, err := os.ReadFile(filepath.Join(dataDir, MetaProxyFile))
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	v := strings.TrimSpace(string(b))
	if v == "" {
		return false, nil
	}
	return true, os.Setenv(MetaProxyEnv, v)
}

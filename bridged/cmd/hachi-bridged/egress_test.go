package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/rs/zerolog"

	"github.com/hachi-hq/hachi-inbox/bridged/internal/bridges"
)

// The networks get the forwarder as their proxy only with a usable backup address. Without one nothing runs and their
// proxy is exactly the host's, as in production today.
func TestTheForwarderOnlyWithABackup(t *testing.T) {
	const primary = "http://user:primary-secret@primary.example:8080"
	for _, c := range []struct {
		name, primary, backup string
		on                    bool
	}{
		{"no backup", primary, "", false},
		{"no proxy at all", "", "", false},
		{"a backup without a primary", "", "http://user:backup-secret@backup.example:8080", false},
		{"the same address twice", primary, primary, false},
		{"a backup that is no proxy URL", primary, "user:backup-secret@backup.example", false},
		{"a backup", primary, "socks5h://user:backup-secret@backup.example:1080", true},
		{"another port of the same host, no password", "http://one.example:10001", "http://one.example:10008", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Setenv(bridges.MetaProxyEnv, c.primary)
			t.Setenv(bridges.MetaProxyBackupEnv, c.backup)
			var log bytes.Buffer
			f := startEgress(t.TempDir(), zerolog.New(&log))
			got, err := bridges.MetaProxy()
			if err != nil {
				t.Fatal(err)
			}
			if c.on {
				if f == nil {
					t.Fatalf("not started: %s", log.String())
				}
				defer f.Close()
				if got != f.URL() || !strings.HasPrefix(got, "http://") || !strings.Contains(got, "@127.0.0.1:") {
					t.Error("the networks do not go through the forwarder")
				}
			} else if f != nil || got != c.primary {
				t.Errorf("started: %v, the networks' proxy changed: %v", f != nil, got != c.primary)
			}
			if strings.Contains(log.String(), "secret") || strings.Contains(log.String(), ".example") {
				t.Errorf("the log gives an address away: %s", log.String())
			}
		})
	}
}

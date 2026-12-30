// Package logtest checks in a network's tests that the inbox's log says nobody's ID: what hachi-bridged writes goes
// through the same writer and the same codes as in an inbox (cmd/hachi-bridged, internal/supervise).
package logtest

import (
	"bytes"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rs/zerolog"

	"github.com/hachi-hq/hachi-inbox/bridged/internal/logcode"
)

type log struct {
	mu  sync.Mutex
	raw bytes.Buffer
}

func (l *log) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.raw.Write(p)
}

// New is a log for app.Options that, when the test is over, fails it if one of the secrets is still in a line. It holds
// debug lines too, which an inbox does not write except in a sign-in. `written` are secrets that must have been in the
// log before their codes: without them the test would look at a log with nothing in it.
func New(t *testing.T, written []string, secrets ...string) zerolog.Logger {
	t.Helper()
	l := &log{}
	codes, err := logcode.New(filepath.Join(t.TempDir(), "log.key"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		l.mu.Lock()
		defer l.mu.Unlock()
		raw := l.raw.String()
		for _, w := range written {
			if !strings.Contains(raw, w) {
				t.Errorf("%q was never logged: nothing was tested", w)
			}
		}
		said := 0
		for _, line := range strings.Split(raw, "\n") {
			out := codes.Line(line)
			for _, s := range append(secrets, written...) {
				if strings.Contains(strings.ToLower(out), strings.ToLower(s)) && said < 10 {
					said++
					t.Errorf("%q is in the log: %.600s", s, out)
				}
			}
		}
	})
	return zerolog.New(zerolog.ConsoleWriter{Out: l, NoColor: true, TimeFormat: time.RFC3339}).Level(zerolog.DebugLevel).With().Timestamp().Logger()
}

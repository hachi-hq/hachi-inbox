// Package testlog is a log for the Go tests: each line shows under its test (t.Log), and a line written after the test has
// ended is dropped. The bridge library starts goroutines that nothing waits for (Bridge.PostStart, DisappearLoop.Start):
// one of them, still running when a short test closed its database, logged the error after the end, and t.Log then panics,
// which failed the whole package (task #647: TestInstagramStartsAndOffersFlows, 2026-12-21 and 22).
package testlog

import (
	"sync"
	"testing"

	"github.com/rs/zerolog"
)

type writer struct {
	mu   sync.Mutex
	over bool
	to   zerolog.TestWriter
}

func (w *writer) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.over {
		return len(p), nil
	}
	return w.to.Write(p)
}

// New is the test's log, from `level` up.
func New(t testing.TB, level zerolog.Level) zerolog.Logger {
	w := &writer{to: zerolog.NewTestWriter(t)}
	t.Cleanup(func() {
		w.mu.Lock()
		defer w.mu.Unlock()
		w.over = true
	})
	return zerolog.New(w).Level(level)
}

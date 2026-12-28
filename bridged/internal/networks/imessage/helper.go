package imessage

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/rs/zerolog"
)

// hands is hachi-messages (hosting/mac/messages), the program that does what only Messages' own window can: answer one
// message, react, edit, unsend, mark read, fetch a file from iCloud. It drives Messages through macOS's accessibility,
// so it needs the owner's permission for that; everything else here works without it.
type hands interface {
	// do asks for one thing, one at a time. An error is a handsError.
	do(ctx context.Context, r handsRequest) error
}

type handsRequest struct {
	ID      int64    `json:"id"`
	Do      string   `json:"do"`
	Chat    string   `json:"chat,omitempty"`    // chat.guid
	Message string   `json:"message,omitempty"` // message.guid, "_<n>" after it for its other parts
	Text    string   `json:"text,omitempty"`
	File    string   `json:"file,omitempty"`
	Key     string   `json:"key,omitempty"`
	People  []string `json:"people,omitempty"`
	Touched int64    `json:"touched,omitempty"` // when the message was last reacted to or edited, by anyone (Unix ms)
}

// handsError is why a thing was not done. asked: Messages may have done (some of) it all the same.
type handsError struct {
	code, detail string
	asked        bool
}

func (e *handsError) Error() string {
	switch e.code {
	case "missing":
		return "This Hachi Inbox cannot do that in Messages"
	case "permission":
		return "Hachi Inbox may not control Messages on your Mac yet. Open Hachi Inbox there: it shows what to turn on."
	case "busy":
		return "Messages on your Mac is busy. Try again in a moment."
	}
	return "Messages on your Mac could not do that"
}

const (
	helperName = "hachi-messages"
	// handsFor is how long one thing may take; an answer waits for Messages to send, up to 45 seconds.
	handsFor = 75 * time.Second
	// handsQueue is how long one waits for its turn.
	handsQueue = 60 * time.Second
)

// helper runs hachi-messages, started at the first thing asked and kept.
type helper struct {
	bin, data, home string
	turn            chan struct{} // held while it is asked something
	mu              sync.Mutex
	in              io.WriteCloser
	out             *bufio.Reader
	stop            func()
	n               int64
}

// newHelper finds hachi-messages next to this program, or nil.
func newHelper(data, home string) hands {
	self, err := os.Executable()
	if err != nil {
		return nil
	}
	if real, err := filepath.EvalSymlinks(self); err == nil {
		self = real
	}
	bin := filepath.Join(filepath.Dir(self), helperName)
	if st, err := os.Stat(bin); err != nil || !st.Mode().IsRegular() {
		return nil
	}
	return &helper{bin: bin, data: data, home: home, turn: make(chan struct{}, 1)}
}

func (h *helper) do(ctx context.Context, r handsRequest) error {
	select {
	case h.turn <- struct{}{}:
	case <-time.After(handsQueue):
		return &handsError{code: "busy"}
	case <-ctx.Done():
		return &handsError{code: "busy"}
	}
	// Asked, it is waited for also when the one who asked is gone: Messages goes on with it.
	done := make(chan error, 1)
	go func() {
		defer func() { <-h.turn }()
		done <- h.ask(zerolog.Ctx(ctx), r)
	}()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return &handsError{code: "failed", detail: "not waited for", asked: true}
	}
}

func (h *helper) ask(log *zerolog.Logger, r handsRequest) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.in == nil {
		if err := h.start(log); err != nil {
			log.Err(err).Msg("Failed to start hachi-messages")
			return &handsError{code: "failed"}
		}
	}
	h.n++
	r.ID = h.n
	raw, _ := json.Marshal(r)
	if _, err := h.in.Write(append(raw, '\n')); err != nil {
		h.end()
		return &handsError{code: "failed", detail: "it ended"}
	}
	began := time.Now()
	type answer struct {
		ID            int64
		Error, Detail string
	}
	got := make(chan answer, 1)
	out := h.out
	go func() {
		defer close(got)
		for {
			line, err := out.ReadBytes('\n')
			if err != nil {
				return
			}
			var a answer
			if json.Unmarshal(line, &a) == nil && a.ID == r.ID {
				got <- a
				return
			}
		}
	}()
	select {
	case a, ok := <-got:
		if !ok {
			h.end()
			log.Warn().Str("do", r.Do).Msg("hachi-messages ended while it was asked something")
			return &handsError{code: "failed", detail: "it ended", asked: true}
		}
		log.Debug().Str("do", r.Do).Dur("took", time.Since(began)).Str("error", a.Error).Msg("Asked hachi-messages")
		if a.Error != "" {
			if a.Error != "permission" {
				log.Warn().Str("do", r.Do).Str("error", a.Error).Str("detail", a.Detail).Msg("Messages could not do what was asked")
			}
			return &handsError{code: a.Error, detail: a.Detail, asked: a.Error != "permission" && a.Error != "unsupported"}
		}
		return nil
	case <-time.After(handsFor):
		h.end()
		log.Warn().Str("do", r.Do).Msg("hachi-messages did not answer: stopped")
		return &handsError{code: "failed", detail: "no answer", asked: true}
	}
}

func (h *helper) start(log *zerolog.Logger) error {
	cmd := exec.Command(h.bin)
	// The inbox has a home folder of its own; Messages' is the owner's.
	cmd.Env = append(os.Environ(), "HOME="+h.home, "HACHI_MESSAGES_DATA="+h.data)
	in, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err = cmd.Start(); err != nil {
		return err
	}
	log.Info().Msg("Started hachi-messages")
	h.in, h.out = in, bufio.NewReader(out)
	h.stop = func() {
		_ = in.Close() // it ends with its input
		t := time.AfterFunc(2*time.Second, func() { _ = cmd.Process.Kill() })
		go func() { _ = cmd.Wait(); t.Stop() }()
	}
	return nil
}

func (h *helper) end() {
	if h.stop != nil {
		h.stop()
	}
	h.in, h.out, h.stop = nil, nil, nil
}

// ask does one thing in Messages, or says why not.
func (c *Connector) ask(ctx context.Context, r handsRequest) error {
	if c.hands == nil {
		return &handsError{code: "missing"}
	}
	return c.hands.do(ctx, r)
}

// partGUID is how the helper names a part of a message: Messages counts them, files first as Hachi shows them.
func partGUID(guid, part string, files int) string {
	n := files
	if part != "" {
		n = 0
		for _, r := range strings.TrimPrefix(part, "f") {
			n = n*10 + int(r-'0')
		}
	}
	if n == 0 {
		return guid
	}
	return guid + "_" + strconv.Itoa(n)
}

func isHands(err error) (*handsError, bool) {
	var e *handsError
	return e, errors.As(err, &e)
}

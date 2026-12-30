// Package supervise is `hachi-bridged supervise`: a HACHI cloud container's process manager, the Go port of
// connector/src/hosted/supervisor.ts (a whole Bun runtime, ~11 MB, for this; this is ~2 MB). `j-inbox hosted
// run` waits for the data key, makes the directories and hachi-bridged's bearer, then replaces itself with
// this (execve: same pid, the Bun runtime's memory gone), handing over the children in HACHI_SUPERVISE_SPEC.
//
// Each child is restarted when it exits, after a backoff (1 s doubling to MaxBackoff, back to 1 s after a run
// that lasted Healthy). A child with WaitsOn that exits 0 has nothing to do yet: it is started again when one
// of those files changes or IdleRetry passes, not counted as a failure. When every child keeps failing
// (GiveUpAfter quick failures in a row each), it stops them all and returns 1: the container exits and
// Docker's restart policy and hostd's alerts take it from there. SIGTERM/SIGINT stop the children (SIGTERM,
// then SIGKILL after StopGrace). Children's output goes to stdout line by line as "[name] line", redacted, and with a
// short code for every person and chat (package logcode): this is the one place the inbox's log is written.
package supervise

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/hachi-hq/hachi-inbox/bridged/internal/logcode"
)

// SpecEnv carries the Spec (JSON) from `j-inbox hosted run`. It holds no secret: those stay in the environment.
const SpecEnv = "HACHI_SUPERVISE_SPEC"

type Child struct {
	Name    string   `json:"name"`
	Cmd     []string `json:"cmd"`
	WaitsOn []string `json:"waitsOn,omitempty"`
}

type Spec struct {
	Children []Child `json:"children"`
	// RedactEnv names environment variables whose values are taken out of every child's line (the bearer).
	RedactEnv []string `json:"redactEnv,omitempty"`
	// LogKeyFile keeps the key that makes the codes for people and chats in the children's lines (package logcode).
	LogKeyFile string `json:"logKeyFile,omitempty"`
}

type Options struct {
	MinBackoff, MaxBackoff, Healthy, WatchEvery, IdleRetry, StopGrace time.Duration
	GiveUpAfter                                                       int
	// Out gets every line (children's and ours); Log is ours, with a timestamp.
	Out func(line string)
	Now func() time.Time
	// Env is what children get (default os.Environ() without SpecEnv).
	Env []string
}

func Defaults() Options {
	return Options{MinBackoff: time.Second, MaxBackoff: 30 * time.Second, Healthy: time.Minute, WatchEvery: time.Second, IdleRetry: 5 * time.Minute, StopGrace: 10 * time.Second, GiveUpAfter: 5}
}

func ParseSpec(raw string) (Spec, error) {
	var s Spec
	if err := json.Unmarshal([]byte(raw), &s); err != nil {
		return s, fmt.Errorf("%s: %w", SpecEnv, err)
	}
	if len(s.Children) == 0 {
		return s, fmt.Errorf("%s: no children", SpecEnv)
	}
	for _, c := range s.Children {
		if c.Name == "" || len(c.Cmd) == 0 || !strings.HasPrefix(c.Cmd[0], "/") {
			return s, fmt.Errorf("%s: a child needs a name and an absolute command", SpecEnv)
		}
	}
	return s, nil
}

type slot struct {
	child    Child
	mu       sync.Mutex
	proc     *os.Process
	done     chan struct{}
	failures int
	backoff  time.Duration
	starts   int
}

type Supervisor struct {
	spec    Spec
	o       Options
	ctx     context.Context
	cancel  context.CancelFunc
	slots   []*slot
	secrets []string
	codes   *logcode.Coder
	mu      sync.Mutex
	gaveUp  bool
	outMu   sync.Mutex
	stopped sync.Once
	stopWG  sync.WaitGroup
}

func New(spec Spec, o Options) *Supervisor {
	if o.Out == nil {
		o.Out = func(l string) { fmt.Println(l) }
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Env == nil {
		for _, kv := range os.Environ() {
			if !strings.HasPrefix(kv, SpecEnv+"=") {
				o.Env = append(o.Env, kv)
			}
		}
	}
	s := &Supervisor{spec: spec, o: o}
	s.ctx, s.cancel = context.WithCancel(context.Background())
	for _, c := range spec.Children {
		s.slots = append(s.slots, &slot{child: c, backoff: o.MinBackoff})
	}
	for _, name := range spec.RedactEnv {
		for _, kv := range o.Env {
			if v, ok := strings.CutPrefix(kv, name+"="); ok && len(v) >= 8 {
				s.secrets = append(s.secrets, v)
			}
		}
	}
	var err error
	if s.codes, err = logcode.New(spec.LogKeyFile); err != nil {
		s.log("the codes for people and chats in this log change at the next start (%s)", errName(err))
	}
	return s
}

func (s *Supervisor) out(line string) {
	s.outMu.Lock()
	defer s.outMu.Unlock()
	s.o.Out(line)
}

func (s *Supervisor) log(format string, a ...any) {
	s.out(s.o.Now().UTC().Format("2006-01-02T15:04:05.000Z") + " supervisor: " + fmt.Sprintf(format, a...))
}

// Starts is how many times the child was started (tests).
func (s *Supervisor) Starts(name string) int {
	for _, sl := range s.slots {
		if sl.child.Name == name {
			sl.mu.Lock()
			defer sl.mu.Unlock()
			return sl.starts
		}
	}
	return 0
}

// Run returns 0 after Stop, 1 when every child keeps failing.
func (s *Supervisor) Run() int {
	var wg sync.WaitGroup
	for _, sl := range s.slots {
		wg.Add(1)
		go func() { defer wg.Done(); s.keep(sl) }()
	}
	wg.Wait()
	s.stopWG.Wait()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.gaveUp {
		return 1
	}
	return 0
}

// Stop: SIGTERM to every child, SIGKILL after StopGrace, and Run returns.
func (s *Supervisor) Stop() {
	s.stopped.Do(func() {
		s.cancel()
		for _, sl := range s.slots {
			sl.mu.Lock()
			p, done := sl.proc, sl.done
			sl.mu.Unlock()
			if p == nil {
				continue
			}
			s.stopWG.Add(1)
			go func() {
				defer s.stopWG.Done()
				_ = p.Signal(syscall.SIGTERM)
				select {
				case <-done:
				case <-time.After(s.o.StopGrace):
					_ = syscall.Kill(-p.Pid, syscall.SIGKILL)
					_ = p.Kill()
					<-done
				}
			}()
		}
	})
}

func (s *Supervisor) allFailing() bool {
	for _, sl := range s.slots {
		sl.mu.Lock()
		f := sl.failures
		sl.mu.Unlock()
		if f < s.o.GiveUpAfter {
			return false
		}
	}
	return true
}

func (s *Supervisor) sleep(d time.Duration) {
	select {
	case <-s.ctx.Done():
	case <-time.After(d):
	}
}

func (s *Supervisor) keep(sl *slot) {
	for s.ctx.Err() == nil {
		stamps := stampAll(sl.child.WaitsOn)
		started := s.o.Now()
		code, err := s.runOnce(sl)
		if err != nil {
			code = 127
			s.log("%s could not start (%s)", sl.child.Name, errName(err))
		}
		if s.ctx.Err() != nil {
			return
		}
		ran := s.o.Now().Sub(started)
		sl.mu.Lock()
		if code == 0 && len(sl.child.WaitsOn) > 0 {
			// On purpose: nothing to do until its files change. Not a failure.
			sl.failures, sl.backoff = 0, s.o.MinBackoff
			sl.mu.Unlock()
			s.log("%s has nothing to do yet; waiting for its files to change", sl.child.Name)
			s.waitForChange(sl.child.WaitsOn, stamps)
			continue
		}
		if ran >= s.o.Healthy {
			sl.failures, sl.backoff = 0, s.o.MinBackoff
		}
		sl.failures++
		backoff := sl.backoff
		sl.mu.Unlock()
		s.log("%s exited (code %d) after %d s; restarting in %d s", sl.child.Name, code, int(ran.Round(time.Second)/time.Second), int(backoff.Round(time.Second)/time.Second))
		if s.allFailing() {
			s.mu.Lock()
			s.gaveUp = true
			s.mu.Unlock()
			s.log("every process keeps failing (%d times in a row each); stopping", s.o.GiveUpAfter)
			s.Stop()
			return
		}
		s.sleep(backoff)
		sl.mu.Lock()
		sl.backoff = min(sl.backoff*2, s.o.MaxBackoff)
		sl.mu.Unlock()
	}
}

// runOnce starts the child, pumps its output and waits for it. The error is only for a start that failed.
func (s *Supervisor) runOnce(sl *slot) (int, error) {
	cmd := exec.Command(sl.child.Cmd[0], sl.child.Cmd[1:]...)
	cmd.Env = s.o.Env
	cmd.Stdin = nil
	// Its own process group: a SIGKILL takes whatever it started too.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	outR, outW, err := os.Pipe()
	if err != nil {
		return 0, err
	}
	errR, errW, err := os.Pipe()
	if err != nil {
		outR.Close()
		outW.Close()
		return 0, err
	}
	cmd.Stdout, cmd.Stderr = outW, errW
	err = cmd.Start()
	outW.Close()
	errW.Close()
	if err != nil {
		outR.Close()
		errR.Close()
		return 0, err
	}
	done := make(chan struct{})
	sl.mu.Lock()
	sl.proc, sl.done = cmd.Process, done
	sl.starts++
	sl.mu.Unlock()
	s.log("started %s (pid %d)", sl.child.Name, cmd.Process.Pid)
	// A Stop that raced the start: the child is told too.
	if s.ctx.Err() != nil {
		_ = cmd.Process.Signal(syscall.SIGTERM)
	}
	pumped := make(chan struct{})
	go func() {
		var pumps sync.WaitGroup
		for _, r := range []io.Reader{outR, errR} {
			pumps.Add(1)
			go func() { defer pumps.Done(); s.pump(sl.child.Name, r) }()
		}
		pumps.Wait()
		close(pumped)
	}()
	werr := cmd.Wait()
	// Its last lines; a process it left behind may hold the pipes open: not waited for long.
	select {
	case <-pumped:
	case <-time.After(2 * time.Second):
	}
	outR.Close()
	errR.Close()
	sl.mu.Lock()
	sl.proc = nil
	sl.mu.Unlock()
	close(done)
	code := 0
	if werr != nil {
		var ee *exec.ExitError
		if errors.As(werr, &ee) {
			code = ee.ExitCode()
			if code < 0 { // killed by a signal
				code = 128
				if ws, ok := ee.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
					code = 128 + int(ws.Signal())
				}
			}
		} else {
			code = 1
		}
	}
	return code, nil
}

const maxLine = 4000

func (s *Supervisor) pump(name string, r io.Reader) {
	br := bufio.NewReaderSize(r, 64*1024)
	cut := false // the last piece ended in the middle of a line
	for {
		line, err := br.ReadSlice('\n')
		if len(line) > 0 {
			l := strings.TrimRight(string(line), "\n")
			// A line longer than the buffer comes in pieces: each piece its own line (as the TS cut at 16 000). A number
			// cut in two is not known as one: neither half is written.
			if cut {
				l = strings.TrimLeftFunc(l, notSpace)
			}
			if cut = errors.Is(err, bufio.ErrBufferFull); cut {
				l = strings.TrimRightFunc(l, notSpace)
			}
			// Cut to maxLine only once every ID in it has its code, for the same reason.
			if l = s.redact(l); len(l) > maxLine {
				l = l[:maxLine]
			}
			s.out("[" + name + "] " + l)
		}
		if err != nil {
			if errors.Is(err, bufio.ErrBufferFull) {
				continue
			}
			return
		}
	}
}

func notSpace(r rune) bool { return r != ' ' }

func (s *Supervisor) redact(l string) string {
	for _, v := range s.secrets {
		l = strings.ReplaceAll(l, v, "[redacted]")
	}
	return s.codes.Line(RedactLine(l))
}

var (
	reBearer   = regexp.MustCompile(`(?i)(bearer\s+)[^\s"',;]+`)
	reMatrix   = regexp.MustCompile(`\b(syt|syd|mat|jid|hst)_[A-Za-z0-9_-]{8,}`)
	reKeyValue = regexp.MustCompile(`(?i)("?(?:access_?token|accessToken|recovery_?key|recoveryKey|password|code)"?\s*[:=]\s*)"[^"]*"`)
	reRecovery = regexp.MustCompile(`\b[A-Za-z0-9]{4}(?:[ -][A-Za-z0-9]{4}){11}\b`)
)

// RedactLine removes what could be a credential from a child's log line (supervisor.ts redactLine).
func RedactLine(l string) string {
	l = reBearer.ReplaceAllString(l, "${1}[redacted]")
	l = reMatrix.ReplaceAllString(l, "${1}_[redacted]")
	l = reKeyValue.ReplaceAllString(l, `${1}"[redacted]"`)
	return reRecovery.ReplaceAllString(l, "[redacted]")
}

func (s *Supervisor) waitForChange(files, before []string) {
	until := s.o.Now().Add(s.o.IdleRetry)
	for s.ctx.Err() == nil && s.o.Now().Before(until) {
		now := stampAll(files)
		for i := range files {
			if now[i] != before[i] {
				return
			}
		}
		s.sleep(s.o.WatchEvery)
	}
}

func stampAll(files []string) []string {
	out := make([]string, len(files))
	for i, f := range files {
		st, err := os.Stat(f)
		if err != nil {
			out[i] = "missing"
		} else {
			out[i] = fmt.Sprintf("%d:%d", st.Size(), st.ModTime().UnixNano())
		}
	}
	return out
}

func errName(err error) string {
	var pe *os.PathError
	if errors.As(err, &pe) {
		return pe.Err.Error()
	}
	return "error"
}

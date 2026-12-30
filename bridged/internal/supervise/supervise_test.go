package supervise

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type lines struct {
	mu sync.Mutex
	l  []string
}

func (c *lines) add(s string) { c.mu.Lock(); c.l = append(c.l, s); c.mu.Unlock() }
func (c *lines) has(sub string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, l := range c.l {
		if strings.Contains(l, sub) {
			return true
		}
	}
	return false
}
func (c *lines) all() string { c.mu.Lock(); defer c.mu.Unlock(); return strings.Join(c.l, "\n") }

func fast(out *lines, env ...string) Options {
	o := Defaults()
	o.MinBackoff, o.MaxBackoff, o.Healthy, o.WatchEvery, o.IdleRetry, o.StopGrace = 10*time.Millisecond, 40*time.Millisecond, time.Hour, 10*time.Millisecond, time.Hour, 300*time.Millisecond
	o.GiveUpAfter = 3
	o.Out = out.add
	o.Env = append([]string{"PATH=/usr/bin:/bin"}, env...)
	return o
}

func sh(name, script string, waitsOn ...string) Child {
	return Child{Name: name, Cmd: []string{"/bin/sh", "-c", script}, WaitsOn: waitsOn}
}

func until(t *testing.T, what string, f func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if f() {
			return
		}
	}
	t.Fatalf("timed out waiting for %s", what)
}

func TestRestartsAChildThatExitsAndPrefixesItsLines(t *testing.T) {
	out := &lines{}
	s := New(Spec{Children: []Child{sh("bridged", "echo hello; sleep 10"), sh("connector", "echo once; exit 3")}}, fast(out))
	done := make(chan int)
	go func() { done <- s.Run() }()
	until(t, "connector restarted", func() bool { return s.Starts("connector") >= 2 })
	if s.Starts("bridged") != 1 {
		t.Fatalf("bridged started %d times", s.Starts("bridged"))
	}
	until(t, "prefixed lines", func() bool { return out.has("[bridged] hello") && out.has("[connector] once") })
	if !out.has("supervisor: connector exited (code 3)") {
		t.Fatalf("no exit line:\n%s", out.all())
	}
	s.Stop()
	if code := <-done; code != 0 {
		t.Fatalf("run after stop: %d", code)
	}
}

func TestGivesUpWhenEveryChildKeepsFailing(t *testing.T) {
	out := &lines{}
	s := New(Spec{Children: []Child{sh("a", "exit 1"), sh("b", "exit 2")}}, fast(out))
	done := make(chan int)
	go func() { done <- s.Run() }()
	select {
	case code := <-done:
		if code != 1 || !out.has("every process keeps failing (3 times in a row each)") {
			t.Fatalf("code %d\n%s", code, out.all())
		}
	case <-time.After(5 * time.Second):
		t.Fatal("did not give up")
	}
}

func TestOneHealthyChildKeepsItGoing(t *testing.T) {
	out := &lines{}
	s := New(Spec{Children: []Child{sh("ok", "sleep 10"), sh("bad", "exit 1")}}, fast(out))
	done := make(chan int)
	go func() { done <- s.Run() }()
	until(t, "bad restarted several times", func() bool { return s.Starts("bad") >= 5 })
	select {
	case <-done:
		t.Fatal("gave up although one child runs")
	default:
	}
	s.Stop()
	<-done
}

func TestNothingToDoWaitsForItsFilesNotAFailure(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "config.json")
	out := &lines{}
	s := New(Spec{Children: []Child{sh("connector", "exit 0", f)}}, fast(out))
	done := make(chan int)
	go func() { done <- s.Run() }()
	until(t, "first start", func() bool { return s.Starts("connector") == 1 && out.has("nothing to do yet") })
	time.Sleep(150 * time.Millisecond)
	if n := s.Starts("connector"); n != 1 {
		t.Fatalf("restarted without a file change: %d", n)
	}
	// Written whole, then renamed in: os.WriteFile creates the file empty and then writes it, and a look in
	// between sees two changes (two starts), which the old "== 2" could step over on a busy CI machine.
	tmp := f + ".tmp"
	if err := os.WriteFile(tmp, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, f); err != nil {
		t.Fatal(err)
	}
	until(t, "start after the file changed", func() bool { return s.Starts("connector") >= 2 })
	time.Sleep(150 * time.Millisecond)
	if n := s.Starts("connector"); n != 2 {
		t.Fatalf("one change, %d starts (want 2)", n)
	}
	s.Stop()
	<-done
}

func TestStopTermsThenKills(t *testing.T) {
	out := &lines{}
	// The child ignores SIGTERM: SIGKILL after StopGrace.
	s := New(Spec{Children: []Child{sh("stubborn", "trap '' TERM; echo up; sleep 30 & wait; sleep 30")}}, fast(out))
	done := make(chan int)
	go func() { done <- s.Run() }()
	until(t, "child up", func() bool { return out.has("[stubborn] up") })
	t0 := time.Now()
	s.Stop()
	select {
	case <-done:
		if d := time.Since(t0); d < 250*time.Millisecond {
			t.Fatalf("returned before the grace: %v", d)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("stop did not end run")
	}
}

func TestRedactsTheBearerByValueAndCredentialShapes(t *testing.T) {
	out := &lines{}
	tok := "tok_abcdefghijklmnopqrstuvwxyz0123456789"
	s := New(Spec{Children: []Child{sh("bridged", `echo "listening with $HACHI_BRIDGED_TOKEN"; echo 'Authorization: Bearer abc.def'; echo '{"password":"hunter2"}'; sleep 10`)}, RedactEnv: []string{"HACHI_BRIDGED_TOKEN"}}, fast(out, "HACHI_BRIDGED_TOKEN="+tok))
	done := make(chan int)
	go func() { done <- s.Run() }()
	until(t, "three lines", func() bool { return out.has(`"password"`) })
	all := out.all()
	if strings.Contains(all, tok) || strings.Contains(all, "abc.def") || strings.Contains(all, "hunter2") {
		t.Fatalf("leaked:\n%s", all)
	}
	if !out.has("[bridged] listening with [redacted]") {
		t.Fatalf("bearer line:\n%s", all)
	}
	s.Stop()
	<-done
}

func TestChildrenDoNotGetTheSpec(t *testing.T) {
	out := &lines{}
	o := fast(out)
	o.Env = nil
	t.Setenv(SpecEnv, `{"children":[]}`)
	t.Setenv("KEEP_ME", "yes")
	s := New(Spec{Children: []Child{sh("c", `echo "spec=${`+SpecEnv+`:-none} keep=$KEEP_ME"; sleep 10`)}}, o)
	done := make(chan int)
	go func() { done <- s.Run() }()
	until(t, "line", func() bool { return out.has("[c] spec=none keep=yes") })
	s.Stop()
	<-done
}

func TestParseSpec(t *testing.T) {
	if _, err := ParseSpec(`{"children":[{"name":"x","cmd":["rel"]}]}`); err == nil {
		t.Fatal("relative command accepted")
	}
	if _, err := ParseSpec(``); err == nil {
		t.Fatal("empty accepted")
	}
	s, err := ParseSpec(`{"children":[{"name":"connector","cmd":["/usr/local/bin/j-inbox","run"],"waitsOn":["/data/c.json"]}],"redactEnv":["HACHI_BRIDGED_TOKEN"]}`)
	if err != nil || s.Children[0].WaitsOn[0] != "/data/c.json" || s.RedactEnv[0] != "HACHI_BRIDGED_TOKEN" {
		t.Fatalf("%v %+v", err, s)
	}
}

func TestRedactLine(t *testing.T) {
	for in, want := range map[string]string{
		"got syt_abcdefghijkl here": "got syt_[redacted] here",
		`"accessToken": "x.y"`:      `"accessToken": "[redacted]"`,
		"key abcd efgh ijkl mnop qrst uvwx yzab cdef ghij klmn opqr stuv end": "key [redacted] end",
		"plain line": "plain line",
	} {
		if got := RedactLine(in); got != want {
			t.Errorf("RedactLine(%q) = %q, want %q", in, got, want)
		}
	}
}

// Nobody's ID leaves the supervisor, also not half of one: a line cut at the end, or longer than the buffer.
func TestPeopleAndChatsAreCodesInEveryLine(t *testing.T) {
	const number = "15550101001"
	dir := t.TempDir()
	script := `echo "INF hi portal_id=+` + number + `"; echo "panic: ` + number + `@s.whatsapp.net" >&2
		head -c 3990 /dev/zero | tr '\0' x; echo " +` + number + `"
		head -c 65530 /dev/zero | tr '\0' ' '; echo "+` + number + ` end"; echo done; sleep 10`
	out := &lines{}
	s := New(Spec{Children: []Child{sh("bridged", script), sh("connector", `echo "cloud: chatID=`+number+`"; sleep 10`)}, LogKeyFile: filepath.Join(dir, "log.key")}, fast(out))
	go s.Run()
	until(t, "the lines", func() bool { return out.has("[bridged] done") && out.has("[connector] cloud: chatID=#") })
	s.Stop()
	for i := 4; i <= len(number); i++ {
		if out.has(number[:i]) || out.has(number[len(number)-i:]) {
			t.Fatalf("%q or %q is in the log", number[:i], number[len(number)-i:])
		}
	}
	code := s.codes.Code(number)
	if !out.has("[bridged] INF hi portal_id=+"+code) || !out.has("[bridged] panic: "+code+"@s.whatsapp.net") || !out.has("chatID="+code) {
		t.Fatalf("no codes: %.500s", out.all())
	}
	if raw, err := os.ReadFile(filepath.Join(dir, "log.key")); err != nil || len(raw) != 32 {
		t.Fatalf("the key: %d bytes, %v", len(raw), err)
	}
	// The next start gives the same code; without a place for the key it still gives codes, and says so.
	if again := New(Spec{LogKeyFile: filepath.Join(dir, "log.key")}, fast(&lines{})); again.codes.Code(number) != code {
		t.Fatal("another code after a restart")
	}
	none := &lines{}
	if New(Spec{}, fast(none)).redact(number) == number || !none.has("change at the next start") {
		t.Fatalf("without a key: %s", none.all())
	}
}

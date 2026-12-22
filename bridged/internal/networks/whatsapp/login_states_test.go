package whatsapp_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// TestEveryStateIsListed reads the connector's own sign-in code, at the version we build with, and login.go: a step, an
// error code or an event of WhatsApp's that login_states.json does not list is one nobody decided a screen for.
func TestEveryStateIsListed(t *testing.T) {
	raw, err := os.ReadFile("login_states.json")
	if err != nil {
		t.Fatal(err)
	}
	var table struct {
		States []struct{ ID string }
		From   map[string]map[string]string
	}
	if err = json.Unmarshal(raw, &table); err != nil {
		t.Fatal(err)
	}
	ids := map[string]bool{}
	for _, s := range table.States {
		if ids[s.ID] {
			t.Errorf("state %q is listed twice", s.ID)
		}
		ids[s.ID] = true
	}
	dir, err := exec.Command("go", "list", "-m", "-f", "{{.Dir}}", "go.mau.fi/mautrix-whatsapp").Output()
	if err != nil {
		t.Fatal(err)
	}
	upstream, err := os.ReadFile(filepath.Join(strings.TrimSpace(string(dir)), "pkg", "connector", "login.go"))
	if err != nil {
		t.Fatal(err)
	}
	ours, err := os.ReadFile("login.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(upstream) + string(ours)
	found := map[string]map[string]bool{"codes": {}, "steps": {}, "events": {}}
	for _, m := range regexp.MustCompile(`"((?:FI\.MAU|HACHI)\.WHATSAPP\.[A-Z_]+)"`).FindAllStringSubmatch(src, -1) {
		found["codes"][m[1]] = true
	}
	for _, m := range regexp.MustCompile(`"((?:fi\.mau|hachi)\.whatsapp\.login\.[a-z_]+)"`).FindAllStringSubmatch(src, -1) {
		found["steps"][m[1]] = true
	}
	for _, line := range regexp.MustCompile(`(?m)^\s*case (\*events\..*):`).FindAllStringSubmatch(string(upstream), -1) {
		for _, m := range regexp.MustCompile(`\*events\.(\w+)`).FindAllStringSubmatch(line[1], -1) {
			found["events"][m[1]] = true
		}
	}
	for kind, names := range found {
		if len(names) < 5 {
			t.Errorf("only %d %s found: the connector's login.go is written another way now, so this test reads nothing", len(names), kind)
		}
		for name := range names {
			if to, ok := table.From[kind][name]; !ok {
				t.Errorf("%s %s is not in login_states.json: decide what the owner sees, and list it", kind, name)
			} else if !ids[to] {
				t.Errorf("%s %s leads to %q, which is no state", kind, name, to)
			}
		}
		for name := range table.From[kind] {
			if !names[name] {
				t.Errorf("%s %s is in login_states.json but no longer in the code", kind, name)
			}
		}
	}
}

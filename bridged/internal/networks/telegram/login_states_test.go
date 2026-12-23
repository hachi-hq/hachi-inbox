package telegram_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// TestEveryStateIsListed reads the connector's own sign-in code and Telegram's client, at the version we build with, and
// login.go: a step, an error code or a way of sending a code that login_states.json does not list is one nobody decided a
// screen for.
func TestEveryStateIsListed(t *testing.T) {
	raw, err := os.ReadFile("login_states.json")
	if err != nil {
		t.Fatal(err)
	}
	var table struct {
		States []struct {
			ID    string
			State *struct {
				Step   *struct{ StepID string }
				Reason *struct{ Code string }
			}
		}
		From  map[string]map[string]string
		Never map[string]string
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
		// A sample is one the bridge can give, and leads to its own state.
		if s.State == nil {
			continue
		}
		if r := s.State.Reason; r != nil {
			if table.From["codes"][r.Code] != s.ID {
				t.Errorf("state %q has a sample with %s, which is %q", s.ID, r.Code, table.From["codes"][r.Code])
			}
		} else if p := s.State.Step; p != nil && table.From["steps"][p.StepID] != s.ID && s.ID != "qr-renewed" && s.ID != "reconnect" {
			t.Errorf("state %q has a sample with %s, which is %q", s.ID, p.StepID, table.From["steps"][p.StepID])
		}
	}
	dir, err := exec.Command("go", "list", "-m", "-f", "{{.Dir}}", "go.mau.fi/mautrix-telegram").Output()
	if err != nil {
		t.Fatal(err)
	}
	pkg := filepath.Join(strings.TrimSpace(string(dir)), "pkg")
	files, err := filepath.Glob(filepath.Join(pkg, "connector", "login*.go"))
	if err != nil || len(files) < 4 {
		t.Fatal("the connector's login*.go are elsewhere now, so this test reads nothing", files, err)
	}
	var src strings.Builder
	for _, name := range append(files, "login.go") {
		b, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		src.Write(b)
	}
	client, err := os.ReadFile(filepath.Join(pkg, "gotd", "tg", "tl_auth_sent_code_type_gen.go"))
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]map[string]bool{"codes": {}, "steps": {}, "ways": {}}
	for _, m := range regexp.MustCompile(`"((?:FI\.MAU|HACHI)\.TELEGRAM\.[A-Z_]+)"`).FindAllStringSubmatch(src.String(), -1) {
		found["codes"][m[1]] = true
	}
	found["codes"]["UNSUPPORTED_STEP"] = true // the connector package's (connector/src/chat-login.ts), for a step it cannot show
	for _, m := range regexp.MustCompile(`"((?:fi\.mau|hachi)\.telegram\.login\.[a-z_.]+)"`).FindAllStringSubmatch(src.String(), -1) {
		found["steps"][m[1]] = true
	}
	for _, m := range regexp.MustCompile(`(?m)^type AuthSentCodeType(\w+) struct`).FindAllStringSubmatch(string(client), -1) {
		if m[1] != "Box" { // the client's own wrapper
			found["ways"][m[1]] = true
		}
	}
	for kind, names := range found {
		if len(names) < 8 {
			t.Errorf("only %d %s found: the sign-in is written another way now, so this test reads nothing", len(names), kind)
		}
		for name := range names {
			to, ok := table.From[kind][name]
			if table.Never[name] != "" {
				if ok {
					t.Errorf("%s %s is both listed and never met", kind, name)
				}
			} else if !ok {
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
	for name := range table.Never {
		if !found["codes"][name] && !found["steps"][name] {
			t.Errorf("%s is under never but no longer in the code", name)
		}
	}
}

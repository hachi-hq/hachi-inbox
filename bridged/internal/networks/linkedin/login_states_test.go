package linkedin_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// TestEveryStateIsListed reads the connector's own sign-in code and ours: a step, an error code or a way linkedingo says a sign-in goes wrong that login_states.json does
// not list is one nobody decided a screen for.
func TestEveryStateIsListed(t *testing.T) {
	raw, err := os.ReadFile("login_states.json")
	if err != nil {
		t.Fatal(err)
	}
	var table struct {
		States []struct {
			ID, How string
			Says    *string
			State   *struct {
				Status string
				Retry  bool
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
	from := func(kind, name string) string { return table.From[kind][name] }
	ids := map[string]bool{}
	// States that share their step with another one: what tells them apart is not the step.
	shared := map[string]string{"several-checks": "sms-code", "reconnect": "password"}
	for _, s := range table.States {
		if ids[s.ID] {
			t.Errorf("state %q is listed twice", s.ID)
		}
		ids[s.ID] = true
		if s.Says == nil && s.How != "cancel" && s.How != "leave" {
			t.Errorf("state %q says nothing", s.ID)
		}
		if (s.How == "state") != (s.State != nil) && s.How != "reconnect" && s.How != "mac" && s.How != "other-account" {
			t.Errorf("state %q: how %q does not go with its sample", s.ID, s.How)
		}
		// A sample is one the bridge can give, and leads to its own state.
		if s.State == nil {
			continue
		}
		if r := s.State.Reason; r != nil {
			code := regexp.MustCompile(`\.\d+$`).ReplaceAllString(r.Code, "")
			if from("codes", code) != s.ID && from("onWebsite", code) != s.ID {
				t.Errorf("state %q has a sample with %s, which is %q", s.ID, r.Code, from("codes", code))
			}
		} else if p := s.State.Step; p != nil && !s.State.Retry {
			step := regexp.MustCompile(`^(hachi\.client_http\.)\d+$`).ReplaceAllString(p.StepID, "$1")
			if to := from("steps", step); to != s.ID && shared[s.ID] != to || to == "" {
				t.Errorf("state %q has a sample with %s, which is %q", s.ID, p.StepID, to)
			}
		}
	}
	read := func(atLeast int, patterns ...string) string {
		var src strings.Builder
		n := 0
		for _, p := range patterns {
			files, err := filepath.Glob(p)
			if err != nil {
				t.Fatal(err)
			}
			for _, name := range files {
				if strings.HasSuffix(name, "_test.go") {
					continue
				}
				b, err := os.ReadFile(name)
				if err != nil {
					t.Fatal(err)
				}
				n++
				src.Write(b)
			}
		}
		if n < atLeast {
			t.Fatalf("only %d files of %v: they are elsewhere now, so this test reads nothing", n, patterns)
		}
		return src.String()
	}
	const pkg = "../../../third_party/mautrix-linkedin/pkg/"
	src := read(4, pkg+"connector/login*.go", "login.go")
	found := map[string]map[string]bool{"codes": {
		// The connector package's (connector/src/chat-login.ts): a step it cannot show, a website that did not open.
		"UNSUPPORTED_STEP": true, "HACHI.WEBSITE_NOT_OPENED": true,
	}, "steps": {}, "kinds": {}}
	for _, m := range regexp.MustCompile(`"((?:FI\.MAU|HACHI)\.LINKEDIN\.[A-Z_]+|M_UNKNOWN)"`).FindAllStringSubmatch(src, -1) {
		found["codes"][m[1]] = true
	}
	for _, m := range regexp.MustCompile(`"((?:fi\.mau|hachi)\.linkedin\.login\.[a-z_.]+)"`).FindAllStringSubmatch(src, -1) {
		found["steps"][m[1]] = true
	}
	for _, m := range regexp.MustCompile(`PasswordLoginErrorKind = "([a-z_]+)"`).FindAllStringSubmatch(read(1, pkg+"linkedingo/login.go"), -1) {
		found["kinds"][m[1]] = true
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
	for name, to := range table.From["onWebsite"] {
		if from("codes", name) == "" || !ids[to] {
			t.Errorf("onWebsite: %s leads to %q", name, to)
		}
	}
	for name := range table.Never {
		if !found["codes"][name] && !found["steps"][name] {
			t.Errorf("%s is under never but no longer in the code", name)
		}
	}
}

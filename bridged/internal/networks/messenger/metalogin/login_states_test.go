package metalogin_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

const meta = "../../../../third_party/mautrix-meta/pkg/"

// read is the text of the files, which must all be there: a test that reads nothing says nothing.
func read(t *testing.T, patterns ...string) string {
	t.Helper()
	var src strings.Builder
	for _, p := range patterns {
		names, err := filepath.Glob(p)
		if err != nil || len(names) == 0 {
			t.Fatalf("%s is elsewhere now, so this test reads nothing", p)
		}
		for _, name := range names {
			if strings.HasSuffix(name, "_test.go") {
				continue
			}
			b, err := os.ReadFile(name)
			if err != nil {
				t.Fatal(err)
			}
			src.Write(b)
		}
	}
	return src.String()
}

func all(src, pattern string) (out []string) {
	for _, m := range regexp.MustCompile(pattern).FindAllStringSubmatch(src, -1) {
		out = append(out, m[1])
	}
	return out
}

// TestEveryStateIsListed reads the sign-ins' own code, mautrix-meta's and ours: a step, an error code or a way to confirm
// that a network's login_states.json does not list is one nobody decided a screen for.
func TestEveryStateIsListed(t *testing.T) {
	shell := read(t, "metalogin.go")
	browser := read(t, meta+"messagix/bloks/selenium.go")
	shared := shell + browser + read(t, meta+"messagix/loginerrors/errors.go", meta+"messagix/bloks/selenium_platform.go", meta+"messagix/messengerlite.go")
	for _, network := range []struct{ name, dir, up, own string }{
		{"instagram", "../../instagram/", "fi.mau.meta.instagram.caa", read(t, "../../instagram/login.go", meta+"igconnector/login*.go", meta+"instameow/login*.go")},
		{"messenger", "../", "fi.mau.meta.messengerlite", read(t, "../login.go", meta+"connector/login*.go")},
	} {
		t.Run(network.name, func(t *testing.T) {
			raw, err := os.ReadFile(network.dir + "login_states.json")
			if err != nil {
				t.Fatal(err)
			}
			type state struct {
				Step   *struct{ StepID string }
				Reason *struct{ Code string }
			}
			var table struct {
				States []struct {
					ID           string
					State, After *state
				}
				From  map[string]map[string]string
				Never map[string]string
			}
			if err = json.Unmarshal(raw, &table); err != nil {
				t.Fatal(err)
			}
			hachi := "hachi." + network.name + ".login."
			found := map[string]map[string]bool{"codes": {}, "steps": {}, "ways": {}}
			add := func(kind, prefix string, names []string) {
				for _, n := range names {
					found[kind][prefix+n] = true
				}
			}
			src := shared + network.own
			add("codes", "", all(src, `"((?:FI\.MAU|HACHI)\.[A-Z0-9_.]+)"`))
			add("codes", "", []string{"UNSUPPORTED_STEP"}) // the connector package's (connector/src/chat-login.ts), for a step it cannot show

			// Whole ids, but the two names that ids are made of.
			add("steps", "", all(network.own, `"((?:fi\.mau\.meta|hachi)\.[a-z_.]*[a-z_])"`))
			delete(found["steps"], network.up)
			add("steps", "fi.mau.meta.instagram.auth_platform.", all(network.own, `(?:ID: |field\.ID, field\.Options = )"(method|action|verification_code)"`))
			add("steps", network.up+".", all(browser, `b\.stepID\("([a-z_]+)"\)`))
			add("steps", network.up+".", all(browser, `authCodeActionFieldID\s*= "([a-z_]+)"`))
			add("steps", hachi, all(shell, `at\w+\s*= "(code\.[a-z]+|approve[a-z_.]*|sms_unavailable)"`))
			add("steps", hachi, all(shell, `l\.id\("([a-z_]+)"\)`))
			add("steps", "", all(browser, `"(fi\.mau\.meta\.messengerlite\.[a-z_]+)"`)) // on Instagram's pages too, by this name
			if network.name == "messenger" {                                            // Instagram's connector has this step itself
				add("steps", hachi, all(shell, `atInbox\s*= "([a-z_]+)"`))
			}

			methods := regexp.MustCompile(`(?s)var (?:mfaPickerMethods|initiateViewMethods) = .*?\n}`).FindAllString(browser, -1)
			if len(methods) != 2 {
				t.Fatal("Meta's list of ways is written another way now")
			}
			add("ways", "", all(methods[0], `"([^"]+)":`))
			add("ways", "", all(methods[1], `:\s+"([^"]+)"`))

			ids := map[string]bool{}
			for _, s := range table.States {
				if ids[s.ID] {
					t.Errorf("state %q is listed twice", s.ID)
				}
				ids[s.ID] = true
				for _, at := range []*state{s.State, s.After} {
					if at == nil || at.Step == nil {
						continue
					}
					if id, _, _ := strings.Cut(at.Step.StepID, "+"); table.From["steps"][id] == "" {
						t.Errorf("state %q has a sample of a step that is not listed: %s", s.ID, id)
					}
				}
				// A sample is one the bridge can give, and leads to its own state.
				if s.State == nil {
					continue
				}
				if r := s.State.Reason; r != nil {
					code := regexp.MustCompile(`\.\d$`).ReplaceAllString(r.Code, "")
					to := table.From["codes"][code]
					if to == "" {
						to = table.From["steps"][code] // a website step, where no website can open
					}
					if to != s.ID {
						t.Errorf("state %q has a sample with %s, which is %q", s.ID, r.Code, to)
					}
				} else if p := s.State.Step; p != nil && s.ID != "reconnect" && s.ID != "pin-short" {
					if id, _, _ := strings.Cut(p.StepID, "+"); table.From["steps"][id] != s.ID {
						t.Errorf("state %q has a sample with %s, which is %q", s.ID, id, table.From["steps"][id])
					}
				}
			}
			for kind, names := range found {
				if len(names) < 7 {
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
				if !found["codes"][name] && !found["steps"][name] && !found["ways"][name] {
					t.Errorf("%s is under never but no longer in the code", name)
				}
			}
		})
	}
}

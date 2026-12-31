package logcode

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

func coder(t *testing.T) *Coder {
	t.Helper()
	c, err := New(filepath.Join(t.TempDir(), "log.key"))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// Every form an ID has on the networks' lines: the code is there, and what says whose it is is not.
func TestLine(t *testing.T) {
	c := coder(t)
	n, m := c.Code("15550101001"), c.Code("15550101002")
	for _, x := range []struct{ line, want string }{
		// iMessage, as bridgev2 writes it.
		{`2026-12-28T19:33:30Z INF Creating Matrix room network=imessage portal_id=+15550101001 portal_receiver=mac remote_timestamp=2026-12-28T19:33:30.123456789Z`,
			`2026-12-28T19:33:30Z INF Creating Matrix room network=imessage portal_id=+` + n + ` portal_receiver=` + c.Code("mac") + ` remote_timestamp=2026-12-28T19:33:30.123456789Z`},
		{`portal_key={"portal_id":"+15550101001","portal_receiver":"mac"}`, `portal_key={"portal_id":"+` + n + `","portal_receiver":"` + c.Code("mac") + `"}`},
		{`chat_id=bob@example.com`, `chat_id=` + c.Code("bob@example.com")},
		{`ERR no answer from Bob@Example.com, try again`, `ERR no answer from ` + c.Code("bob@example.com") + `, try again`},
		// WhatsApp: a device, a group, a message's ID with chat and sender in it.
		{`sender=15550101001:12@s.whatsapp.net`, `sender=` + n + `:12@s.whatsapp.net`},
		{`message_id=15550101001@s.whatsapp.net:15550101002@s.whatsapp.net:3EB0AF`, `message_id=` + n + `@s.whatsapp.net:` + m + `@s.whatsapp.net:` + c.Code("3EB0AF")},
		{`chat_jid=15550101001-1609459200@g.us`, `chat_jid=` + n + `-` + c.Code("1609459200") + `@g.us`},
		{`lid=15550101001@lid`, `lid=` + n + `@lid`},
		// Our own user, account, chat and message IDs. A chat's is a plain hash of the network's.
		{`user_mxid=@local-imessage_+15550101001:hachi.local`, `user_mxid=@local-imessage_+` + n + `:hachi.local`},
		{`gone: @local-imessage_bob=40example.com:hachi.local`, `gone: @local-imessage_` + c.Code("bob@example.com") + `:hachi.local`},
		{`account local-whatsapp_15550101001 is there`, `account local-whatsapp_` + n + ` is there`},
		{`account local-linkedin_ACoAABcDeFgHiJkLmN`, `account local-linkedin_` + c.Code("ACoAABcDeFgHiJkLmN")},
		{`user @local-linkedin__a_co_a_a_bcdefghij:hachi.local`, `user @local-linkedin_` + c.Code("ACoAABcdefghij") + `:hachi.local`},
		{`room !zLE68GAMIcAAAABBBBCCCCDD:hachi.local`, `room !` + c.Code("zLE68GAMIcAAAABBBBCCCCDD") + `:hachi.local`},
		{`event_id=$zLE68GAMIcAAAABBBBCCCCDDEEEEFFFF`, `event_id=$` + c.Code("zLE68GAMIcAAAABBBBCCCCDDEEEEFFFF")},
		// LinkedIn, X, Telegram, and usernames.
		{`entity_urn=urn:li:fsd_profile:ACoAABcDeFgHiJkLmN`, `entity_urn=urn:li:fsd_profile:` + c.Code("ACoAABcDeFgHiJkLmN")},
		{`failed for ACoAABcDeFgHiJkLmN`, `failed for ` + c.Code("ACoAABcDeFgHiJkLmN")},
		{`portal_id=1234567890-9876543210`, `portal_id=` + c.Code("1234567890") + `-` + c.Code("9876543210")},
		{`portal_id=user:12345 chat_id=98765`, `portal_id=user:` + c.Code("12345") + ` chat_id=` + c.Code("98765")},
		{`username=bob_smith login_id=bob`, `username=` + c.Code("bob_smith") + ` login_id=` + c.Code("bob")},
		{`jids=["15550101001@s.whatsapp.net","bob"] ids=[7,8]`, `jids=["` + n + `@s.whatsapp.net","` + c.Code("bob") + `"] ids=[7,8]`},
		// Errors' texts, also with a line of JSON in them.
		{`error="can't reach (555) 010-1001 or +1 (555) 010-1001: timeout"`, `error="can't reach ` + c.Code("5550101001") + ` or +` + n + `: timeout"`},
		{`error="answer {\"user_id\":\"bob\",\"pn\":15550101001}"`, `error="answer {\"user_id\":\"` + c.Code("bob") + `\",\"pn\":` + n + `}"`},
		{`panic: no chat 15550101001 [recovered]`, `panic: no chat ` + n + ` [recovered]`},
		{`name="Ann Bee" title=Family`, `name="` + c.Code("Ann") + ` ` + c.Code("Bee") + `" title=` + c.Code("Family")},
		{`event_data={"BusinessName":"Bee Cakes","Platform":"smba"}`, `event_data={"BusinessName":"` + c.Code("Bee") + ` ` + c.Code("Cakes") + `","Platform":"smba"}`},
		{`WRN Ghost profile drifted from the server copy, re-pushing actual_name= expected_name="Ann Bee" name_drift=true`,
			`WRN Ghost profile drifted from the server copy, re-pushing actual_name= expected_name="` + c.Code("Ann") + ` ` + c.Code("Bee") + `" name_drift=true`},
		// What is no ID stays.
		{`ERR Failed to set field_name=ThreadKey struct_name=LSVerifyThreadExists has_name=true`, ``},
		{`2026-12-28T19:30:22Z INF Media cache budget_bytes=524288000 cached_bytes=0 component=media took=1.234567891s`, ``},
		{`INF Deleted what removed accounts had left network=imessage people=0 rows=301 tables={"ghost":301,"message":820,"portal":260,"user":1}`, ``},
		{`INF hachi-bridged ready listen=127.0.0.1:49169 version=dev`, ``},
		{`2026-12-28T19:30:23.104Z cloud: disconnected {"code":4001,"retryMs":12345678}`, ``},
		{`2026-12-01T22:40:00.000Z Open https://app.hachi.im/pair and enter the code BCDF-GHJK to link this inbox to your Hachi account (the code works for 10 minutes).`, ``},
		{`2026-12-01T22:40:00.000Z j-inbox: could not link this inbox: Hachi could not be reached. Trying again in 30 s.`, ``},
		{`bridge_id=local-whatsapp request_id=ab-12`, ``},
	} {
		if x.want == "" {
			x.want = x.line
		}
		if got := c.Line(x.line); got != x.want {
			t.Errorf("\nline %s\ngot  %s\nwant %s", x.line, got, x.want)
		}
	}
}

func TestTheKeyIsKeptAndDecidesTheCodes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "log.key")
	a, err := New(path)
	if err != nil {
		t.Fatal(err)
	}
	if st, _ := os.Stat(path); st.Mode().Perm() != 0o600 || st.Size() != keySize {
		t.Fatalf("the key's file: %v", st)
	}
	b, err := New(path)
	if err != nil || a.Code("1") != b.Code("1") {
		t.Fatalf("another code after a restart: %v", err)
	}
	if a.Code("1") == coder(t).Code("1") {
		t.Fatal("another inbox has the same code")
	}
	if !regexp.MustCompile(`^#[a-z0-9]{8}$`).MatchString(a.Code("1")) {
		t.Fatal(a.Code("1"))
	}
	// A file that is no key is replaced.
	if err = os.WriteFile(path, []byte("short"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err = New(path); err != nil {
		t.Fatal(err)
	}
	if raw, _ := os.ReadFile(path); len(raw) != keySize {
		t.Fatalf("still %d bytes", len(raw))
	}
	// Nowhere to keep it: codes all the same.
	c, err := New(filepath.Join(path, "no", "log.key"))
	if err == nil || strings.Contains(c.Line("portal_id=+15550101001"), "1555") {
		t.Fatalf("without a key: %v", err)
	}
}

// peoplesNames are the fields the chat libraries log a person's, a chat's or a file's name in.
var peoplesNames = []string{"actual_name", "alt_push_name", "expected_name", "file_name", "lid_ghost_name", "new_name", "pn_ghost_name",
	"screen_name", "source_push_name", "target_username", "username"}

// Somebody has looked at every "...name" field that a library in hachi-bridged logs, and said whose name is in it. A new
// one already gets codes; it fails here so that it is either listed above, or in notName when it names no person.
func TestNameFields(t *testing.T) {
	cmd := exec.Command("go", "list", "-deps", "-f", "{{if not .Standard}}{{.Dir}}{{end}}", "./cmd/hachi-bridged")
	cmd.Dir = filepath.Join("..", "..")
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("go list: %v", err)
	}
	field := regexp.MustCompile(`\.\s*(?:Str|Strs|Stringer|Stringers|Any|Interface|Bytes|Array|Object|RawJSON|Type)\(\s*"([A-Za-z0-9_.-]*[nN]ames?)"\s*,`)
	where := map[string]string{} // the field, and one file that logs it
	for _, dir := range strings.Fields(string(out)) {
		files, err := filepath.Glob(filepath.Join(dir, "*.go"))
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range files {
			if strings.HasSuffix(f, "_test.go") {
				continue
			}
			src, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			for _, m := range field.FindAllSubmatch(src, -1) {
				where[string(m[1])] = f
			}
		}
	}
	c := coder(t)
	for name, f := range where {
		coded := !strings.Contains(c.Line(name+`="Ann Bee"`), "Ann")
		switch listed := slices.Contains(peoplesNames, name); {
		case listed && !coded:
			t.Errorf("%s holds a person's name and is written as it is (%s)", name, f)
		case !listed && coded:
			t.Errorf("%s is new (%s): add it to peoplesNames, or to notName if it names no person", name, f)
		}
	}
	for _, name := range peoplesNames {
		if where[name] == "" {
			t.Errorf("no library logs %s any more: take it out of peoplesNames", name)
		}
	}
}

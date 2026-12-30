package app_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/bridgev2/status"

	"github.com/hachi-hq/hachi-inbox/bridged/internal/app"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/bridges"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/fakenet"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/store"
)

// Task #626: a removed account takes its people with it, from store.db and from the network's own database.

func (h *harness) bridge() *bridges.Bridge { return h.app.Bridges[0] }

func (h *harness) signIn(loginID string) {
	h.t.Helper()
	if err := h.fn.LogIn(context.Background(), loginID, loginID); err != nil {
		h.t.Fatal(err)
	}
}

func (h *harness) group(loginID, chatID string, people ...fakenet.Participant) {
	h.t.Helper()
	if _, err := h.fn.CreateChat(context.Background(), loginID, chatID, "Group "+chatID, true, people); err != nil {
		h.t.Fatal(err)
	}
}

func (h *harness) remove(loginID string) {
	h.t.Helper()
	h.must("POST", "/v1/bridges/local-fakenet/logins/"+loginID+"/remove", obj{"scope": "current-device"}, nil)
}

// userID is a fakenet person's ID in store.db.
func (h *harness) userID(id string) string {
	return string(h.bridge().Matrix.FormatGhostMXID(networkid.UserID(id)))
}

func (h *harness) person(id string) store.Person {
	return h.app.Store.Person(context.Background(), h.userID(id))
}

// ghostRow is someone's name in bridgev2's table, and whether they are in it.
func (h *harness) ghostRow(id string) (name string, there bool) {
	h.t.Helper()
	g, err := h.bridge().BR.DB.Ghost.GetByID(context.Background(), networkid.UserID(id))
	if err != nil {
		h.t.Fatal(err)
	}
	if g == nil {
		return "", false
	}
	return g.Name, true
}

func (h *harness) netRows(table string) (n int) {
	h.t.Helper()
	if err := h.bridge().BR.DB.QueryRow(context.Background(), `SELECT COUNT(*) FROM `+table).Scan(&n); err != nil {
		h.t.Fatal(err)
	}
	return n
}

// profile gives someone a phone number and a picture, as a network's contact sync does.
func (h *harness) profile(id, phone string, picture []byte) string {
	h.t.Helper()
	ctx := context.Background()
	g, err := h.bridge().BR.GetGhostByID(ctx, networkid.UserID(id))
	if err != nil {
		h.t.Fatal(err)
	}
	g.UpdateInfo(ctx, &bridgev2.UserInfo{Identifiers: []string{"tel:" + phone},
		Avatar: &bridgev2.Avatar{ID: networkid.AvatarID("pic-" + id), Get: func(context.Context) ([]byte, error) { return picture, nil }}})
	p := h.person(id)
	if p.Avatar == "" || p.Phone != phone {
		h.t.Fatalf("profile of %s: %+v", id, p)
	}
	return p.Avatar
}

// onDisk are the files under the data directory that hold a text.
func onDisk(t *testing.T, dir, text string) (files []string) {
	t.Helper()
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		raw, err := os.ReadFile(path)
		if err == nil && bytes.Contains(raw, []byte(text)) {
			files = append(files, filepath.Base(path))
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

var (
	ann    = fakenet.Participant{ID: "ann", Name: "Zebulonia Quackenbush"}
	shared = fakenet.Participant{ID: "shared", Name: "Shared Friend"}
	bob    = fakenet.Participant{ID: "bob", Name: "Bob Other"}
)

// Two accounts share a person: removing one deletes only who the other's chats do not name, and signing in again
// brings the names back.
func TestRemovedAccountTakesItsPeople(t *testing.T) {
	h := start(t, t.TempDir())
	defer h.stop()
	h.signIn("one")
	h.signIn("two")
	h.group("one", "g1", ann, shared)
	h.group("two", "g2", shared, bob)
	annPic, sharedPic := h.profile("ann", "+15550001111", []byte("ann's picture")), h.profile("shared", "+15550002222", []byte("shared picture"))

	h.remove("one")
	if p := h.person("ann"); p != (store.Person{}) {
		t.Fatalf("ann stayed: %+v", p)
	}
	if name, there := h.ghostRow("ann"); name != "" || !there {
		t.Fatalf("ann's ghost: %q there=%v, want an empty row", name, there)
	}
	g, _ := h.bridge().BR.GetExistingGhostByID(context.Background(), "ann")
	if g.Name != "" || g.NameSet || g.AvatarMXC != "" || g.AvatarSet || len(g.Identifiers) > 0 || g.ContactInfoSet {
		t.Fatalf("ann in memory: %+v", g.Ghost)
	}
	if p := h.person("shared"); p.Name != shared.Name || p.Phone != "+15550002222" || p.Avatar != sharedPic {
		t.Fatalf("shared: %+v", p)
	}
	if name, _ := h.ghostRow("shared"); name != shared.Name {
		t.Fatalf("shared's ghost: %q", name)
	}
	if p := h.person("bob"); p.Name != bob.Name {
		t.Fatalf("bob: %+v", p)
	}
	for mxc, want := range map[string]bool{annPic: false, sharedPic: true} {
		_, err := h.app.Store.GetMedia(context.Background(), mxc)
		if (err == nil) != want {
			t.Fatalf("picture %s: %v, want there=%v", mxc, err, want)
		}
	}
	if left, err := h.app.Store.Leaving(context.Background(), "local-fakenet"); err != nil || len(left) > 0 {
		t.Fatalf("still noted: %v %v", left, err)
	}

	// The same account again, in the same run: bridgev2 has ann in memory, and her name must be written again.
	h.signIn("one")
	h.group("one", "g1", ann, shared)
	if p := h.person("ann"); p.Name != ann.Name {
		t.Fatalf("ann after signing in again: %+v", p)
	}
	if name, _ := h.ghostRow("ann"); name != ann.Name {
		t.Fatalf("ann's ghost after signing in again: %q", name)
	}
	// A message of hers in the other account's chat finds her too.
	h.incoming("g2", "ann", "hi", 0)
}

// What is deleted cannot be read in the files either, while hachi-bridged still runs.
func TestRemovedPeopleAreGoneFromTheDisk(t *testing.T) {
	dir := t.TempDir()
	h := start(t, dir)
	defer h.stop()
	h.signIn("one")
	h.signIn("two")
	if _, err := h.fn.CreateChat(context.Background(), "one", "dm", ann.Name, false, []fakenet.Participant{ann}); err != nil {
		t.Fatal(err)
	}
	h.group("two", "g2", bob)
	h.profile("ann", "+15550001111", []byte("ann's picture"))
	// The fake network keeps its world in the same file: not what is tested.
	if _, err := h.bridge().BR.DB.Exec(context.Background(), `DELETE FROM fakenet_chat WHERE id = 'dm'`); err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{ann.Name, "+15550001111", "ann's picture"} {
		if len(onDisk(t, dir, text)) == 0 {
			t.Fatalf("%q is not on the disk before: the test looks at the wrong files", text)
		}
	}
	h.remove("one")
	for _, text := range []string{ann.Name, "+15550001111", "ann's picture"} {
		if files := onDisk(t, dir, text); len(files) > 0 {
			t.Errorf("%q still in %v", text, files)
		}
	}
	if len(onDisk(t, dir, bob.Name)) == 0 {
		t.Error("bob is gone too")
	}
}

// A stop halfway through a removal is finished at the next start; a removal that never began changes nothing.
func TestRemovalFinishesAfterAStop(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct {
		name string
		stop func(t *testing.T, h *harness)
		gone bool
	}{
		{"before the account is deleted", func(t *testing.T, h *harness) {}, false},
		{"before its chats are", func(t *testing.T, h *harness) {
			if err := h.bridge().BR.DB.UserLogin.Delete(ctx, "one"); err != nil {
				t.Fatal(err)
			}
		}, true},
		{"with a chat's portal gone and its room not", func(t *testing.T, h *harness) {
			if err := h.bridge().BR.DB.UserLogin.Delete(ctx, "one"); err != nil {
				t.Fatal(err)
			}
			if err := h.bridge().BR.DB.Portal.Delete(ctx, networkid.PortalKey{ID: "g1", Receiver: "one"}); err != nil {
				t.Fatal(err)
			}
		}, true},
		{"before its people are", func(t *testing.T, h *harness) {
			h.bridge().Login("one").Delete(ctx, noState, bridgev2.DeleteOpts{BlockingCleanup: true})
		}, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			h := start(t, dir)
			h.signIn("one")
			h.signIn("two")
			h.group("one", "g1", ann, shared)
			h.group("two", "g2", shared, bob)
			if err := h.app.Store.NoteLeaving(ctx, "local-fakenet", "one"); err != nil {
				t.Fatal(err)
			}
			c.stop(t, h)
			h.stop()

			h = start(t, dir)
			defer h.stop()
			rooms, err := h.app.Store.RoomsOf(ctx, "local-fakenet", "one")
			if err != nil || (len(rooms) == 0) != c.gone {
				t.Fatalf("chats of the account: %v %v", rooms, err)
			}
			name, _ := h.ghostRow("ann")
			if (h.person("ann").Name == "") != c.gone || (name == "") != c.gone {
				t.Fatalf("ann: %q, ghost %q, want gone=%v", h.person("ann").Name, name, c.gone)
			}
			if h.person("shared").Name != shared.Name || h.person("bob").Name != bob.Name {
				t.Fatal("the other account's people went")
			}
			if left, err := h.app.Store.Leaving(ctx, "local-fakenet"); err != nil || len(left) > 0 {
				t.Fatalf("still noted: %v %v", left, err)
			}
		})
	}
}

// leftBehind makes what removing an account left before task #626: its people in store.db and in bridgev2's table.
func leftBehind(t *testing.T, dir string) {
	t.Helper()
	h := start(t, dir)
	h.signIn("one")
	h.group("one", "g1", ann, shared)
	h.bridge().Login("one").Delete(context.Background(), noState, bridgev2.DeleteOpts{BlockingCleanup: true})
	h.stop()
}

// logBuffer is a log a test reads while the app still writes it.
type logBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *logBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *logBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

func logTo(buf *logBuffer, clear bool) func(*app.Options) {
	return func(o *app.Options) {
		o.Log = zerolog.New(buf).Level(zerolog.InfoLevel)
		o.ClearLeftovers = clear
	}
}

// counted waits until what removed accounts left has been counted.
func (h *harness) counted() {
	h.t.Helper()
	select {
	case <-h.app.Counted:
	case <-time.After(10 * time.Second):
		h.t.Fatal("not counted")
	}
}

// said are the log's lines with a text in their message.
func said(buf *logBuffer, text string) (lines []obj) {
	for _, l := range strings.Split(buf.String(), "\n") {
		var o obj
		if json.Unmarshal([]byte(l), &o) == nil {
			if m, _ := o["message"].(string); strings.Contains(m, text) {
				lines = append(lines, o)
			}
		}
	}
	return lines
}

// What earlier removals left is only counted until ClearLeftovers is on; then it goes, and the next start finds nothing.
func TestLeftoversAtTheStart(t *testing.T) {
	dir := t.TempDir()
	leftBehind(t, dir)

	log := &logBuffer{}
	h := startWith(t, dir, logTo(log, false))
	h.counted()
	lines := said(log, "would be deleted")
	// ann and shared; bridgev2 has a row for the owner on that account too.
	if len(lines) != 1 || lines[0]["people"] != float64(2) || lines[0]["tables"].(obj)["ghost"] != float64(3) {
		t.Fatalf("counted: %v", lines)
	}
	if h.person("ann").Name != ann.Name || h.netRows("ghost") != 3 {
		t.Fatal("counting deleted")
	}
	h.stop()
	for _, secret := range []string{ann.Name, shared.Name} {
		if strings.Contains(log.String(), secret) {
			t.Fatalf("the log names %q: %s", secret, log.String())
		}
	}

	log = &logBuffer{}
	h = startWith(t, dir, logTo(log, true))
	if len(said(log, "Deleted what removed accounts had left")) != 1 || h.person("ann").Name != "" || h.netRows("ghost") != 0 || h.netRows(`"user"`) != 1 {
		t.Fatalf("cleared: ann %+v, %d ghosts: %s", h.person("ann"), h.netRows("ghost"), log.String())
	}
	h.stop()

	log = &logBuffer{}
	h = startWith(t, dir, logTo(log, true))
	defer h.stop()
	h.counted()
	if n := len(said(log, "removed accounts")); n != 0 {
		t.Fatalf("a second start found %d things: %s", n, log.String())
	}
	// The network works on after it.
	h.signIn("one")
	h.group("one", "g1", ann)
	if h.person("ann").Name != ann.Name {
		t.Fatal("no name after signing in again")
	}
}

// An account that must sign in again, or is paused, is an account: nothing of its network goes, not even whom no chat
// names. They are counted.
func TestLeftoversStayWithAnAccount(t *testing.T) {
	for _, how := range []string{"BAD_CREDENTIALS", "paused"} {
		t.Run(how, func(t *testing.T) {
			dir := t.TempDir()
			leftBehind(t, dir)
			h := start(t, dir)
			h.signIn("two")
			h.group("two", "g2", bob)
			if how == "paused" {
				h.must("POST", "/v1/bridges/local-fakenet/logins/two/pause", nil, nil)
			} else {
				h.must("POST", "/_test/disconnect", obj{"loginID": "two", "state": how}, nil)
			}
			ghosts := h.netRows("ghost")
			h.stop()

			log := &logBuffer{}
			h = startWith(t, dir, logTo(log, true))
			defer h.stop()
			if h.person("ann").Name != ann.Name || h.person("bob").Name != bob.Name || h.netRows("ghost") != ghosts {
				t.Fatal("people went")
			}
			h.counted()
			if lines := said(log, "People no chat names"); len(lines) != 1 || lines[0]["people"] != float64(2) {
				t.Fatalf("counted: %v", lines)
			}
		})
	}
}

// When the accounts cannot be read, nothing is deleted.
func TestLeftoversStayWhenAccountsCannotBeRead(t *testing.T) {
	dir := t.TempDir()
	leftBehind(t, dir)
	h := start(t, dir)
	if _, err := h.bridge().BR.DB.Exec(context.Background(), `ALTER TABLE user_login RENAME TO user_login_away`); err != nil {
		t.Fatal(err)
	}
	h.stop()

	log := &logBuffer{}
	opts := app.Options{DataDir: dir, Listen: "127.0.0.1:0", Token: token, Networks: []bridges.Network{fakenet.Network(fakenet.New())}}
	logTo(log, true)(&opts)
	a, err := app.New(opts)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if err = a.StartBridges(context.Background()); err == nil {
		t.Fatal("started without the accounts' table")
	}
	h.app = a
	if h.person("ann").Name != ann.Name || h.netRows("ghost") != 3 || len(said(log, "the next start tries again")) != 1 {
		t.Fatalf("ann %+v, %d ghosts: %s", h.person("ann"), h.netRows("ghost"), log.String())
	}
}

// noState: an account deleted without a word to the hooks.
var noState status.BridgeState

// Someone whose ID is their phone number, as on iMessage.
var (
	nina = fakenet.Participant{ID: "+15550101001", Name: "Nina Number"}
	omar = fakenet.Participant{ID: "+15550101002", Name: "Omar Number"}
	pete = fakenet.Participant{ID: "+15550101003", Name: "Pete Number"}
	quin = fakenet.Participant{ID: "+15550101004", Name: "Quin Number"}
)

// numbers is an account "one" with a direct chat with nina and a group with nina, omar and shared, all of whom wrote.
func (h *harness) numbers() {
	h.t.Helper()
	h.signIn("one")
	if _, err := h.fn.CreateChat(context.Background(), "one", "dm-nina", nina.Name, false, []fakenet.Participant{nina}); err != nil {
		h.t.Fatal(err)
	}
	h.group("one", "g1", nina, omar, shared)
	h.incoming("dm-nina", nina.ID, "hello", 0)
	for _, p := range []fakenet.Participant{nina, omar, shared} {
		h.incoming("g1", p.ID, "hi all", 0)
	}
}

// forgetWorld takes the fake network's own tables out of the way: it keeps its world in the same file.
func (h *harness) forgetWorld(chats ...string) {
	h.t.Helper()
	for _, c := range chats {
		if _, err := h.bridge().BR.DB.Exec(context.Background(), `DELETE FROM fakenet_chat WHERE id = $1`, c); err != nil {
			h.t.Fatal(err)
		}
	}
}

func noneOnDisk(t *testing.T, dir string, texts ...string) {
	t.Helper()
	for _, text := range texts {
		if files := onDisk(t, dir, text); len(files) > 0 {
			t.Errorf("%q still in %v", text, files)
		}
	}
}

// The owner removed the last account of a network: at the next start nothing of it is left, not even IDs that are phone
// numbers, nor what earlier removals left there. The switch for earlier leftovers is off all along.
func TestStartAfterTheLastAccountIsRemoved(t *testing.T) {
	dir := t.TempDir()
	leftBehind(t, dir) // ann and shared, by an earlier version
	h := start(t, dir)
	h.numbers()
	h.remove("one")
	if _, there := h.ghostRow(nina.ID); !there {
		t.Fatal("nina's row went while bridgev2 may have her in memory")
	}
	h.forgetWorld("dm-nina", "g1")
	h.stop()
	if len(onDisk(t, dir, nina.ID)) == 0 {
		t.Fatal("the number is not on the disk before: the test looks at the wrong files")
	}

	log := &logBuffer{}
	h = startWith(t, dir, logTo(log, false))
	h.counted()
	if len(said(log, "Deleted what removed accounts had left")) != 1 || h.netRows("ghost") != 0 || h.person("ann") != (store.Person{}) {
		t.Fatalf("cleared: %d ghosts, ann %+v: %s", h.netRows("ghost"), h.person("ann"), log.String())
	}
	noneOnDisk(t, dir, nina.ID, omar.ID, nina.Name, ann.Name)
	h.stop()
	noneOnDisk(t, dir, nina.ID, omar.ID, nina.Name, ann.Name)

	log = &logBuffer{}
	h = startWith(t, dir, logTo(log, false))
	h.counted()
	if n := len(said(log, "removed account")); n != 0 {
		t.Fatalf("a second start found %d things: %s", n, log.String())
	}
	// It works on after it, and an account is not cleared for a removal that is dealt with.
	h.numbers()
	h.stop()
	h = start(t, dir)
	defer h.stop()
	if h.person(nina.ID).Name != nina.Name {
		t.Fatal("nina went without a removal")
	}
	h.incoming("dm-nina", nina.ID, "again", 0)
}

// Another account is there: only the rows the removal emptied go, and only where nothing refers to them.
func TestStartAfterOneOfTwoAccountsIsRemoved(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	h := start(t, dir)
	h.numbers()
	h.group("one", "g3", pete, quin)
	h.signIn("two")
	h.group("two", "g2", shared, bob)
	h.incoming("g2", "bob", "hi", 0)
	// Someone without a name whom no removal emptied.
	if _, err := h.bridge().BR.GetGhostByID(ctx, "nameless"); err != nil {
		t.Fatal(err)
	}
	h.remove("one")
	// Omar then writes in the other account's chat, and the network does not say his name.
	h.incoming("g2", omar.ID, "it is me", 0)
	// And it has a direct chat with pete, without a name or a message.
	if _, err := h.fn.CreateChat(ctx, "two", "dm-pete", "", false, []fakenet.Participant{{ID: pete.ID}}); err != nil {
		t.Fatal(err)
	}
	// And a new group with quin, by name, who does not write.
	h.group("two", "g4", quin)
	h.forgetWorld("dm-nina", "g1", "g3")
	// The network did not say who they are: their rows stay empty.
	if _, err := h.bridge().BR.DB.Exec(ctx, `UPDATE ghost SET name = '', name_set = false, contact_info_set = false, identifiers = '[]' WHERE id IN ($1, $2)`, omar.ID, pete.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := h.bridge().BR.DB.Exec(ctx, `UPDATE ghost SET contact_info_set = false, identifiers = '[]' WHERE id = $1`, quin.ID); err != nil {
		t.Fatal(err)
	}
	if name, _ := h.ghostRow(quin.ID); name != quin.Name {
		t.Fatalf("quin was not named again: %q", name)
	}
	messages := h.netRows("message")
	h.stop()

	log := &logBuffer{}
	h = startWith(t, dir, logTo(log, false))
	defer h.stop()
	if lines := said(log, "Deleted the empty profiles"); len(lines) != 1 || lines[0]["rows"] != float64(2) { // nina, and the owner on that account
		t.Fatalf("deleted: %v", lines)
	}
	if _, there := h.ghostRow(nina.ID); there {
		t.Fatal("nina's row stayed")
	}
	noneOnDisk(t, dir, nina.ID)
	for _, id := range []string{omar.ID, pete.ID, quin.ID, "nameless", "bob", "shared"} {
		if _, there := h.ghostRow(id); !there {
			t.Errorf("the row of %s went", id)
		}
	}
	if n := h.netRows("message"); n != messages {
		t.Fatalf("%d messages, want %d", n, messages)
	}
	if h.person("shared").Name != shared.Name || h.person("bob").Name != bob.Name {
		t.Fatal("the other account's people went")
	}
	if _, removed, err := h.app.Store.Emptied(ctx, "local-fakenet"); err != nil || removed {
		t.Fatalf("the note stayed: %v", err)
	}
	// She is found again when she writes.
	h.incoming("g2", nina.ID, "hi", 0)
	if _, there := h.ghostRow(nina.ID); !there {
		t.Fatal("nina wrote and has no row")
	}
}

// The same account added again before the next start: everything of it is there after it.
func TestStartAfterAnAccountIsAddedAgain(t *testing.T) {
	dir := t.TempDir()
	h := start(t, dir)
	h.numbers()
	h.remove("one")
	h.numbers()
	messages := h.netRows("message")
	rooms, err := h.app.Store.RoomsOf(context.Background(), "local-fakenet", "one")
	if err != nil || len(rooms) != 2 {
		t.Fatalf("chats before: %v %v", rooms, err)
	}
	h.stop()

	h = start(t, dir)
	defer h.stop()
	if after, err := h.app.Store.RoomsOf(context.Background(), "local-fakenet", "one"); err != nil || len(after) != len(rooms) {
		t.Fatalf("chats after: %v %v", after, err)
	}
	if n := h.netRows("message"); n != messages {
		t.Fatalf("%d messages, want %d", n, messages)
	}
	for _, p := range []fakenet.Participant{nina, omar, shared} {
		if name, _ := h.ghostRow(p.ID); name != p.Name || h.person(p.ID).Name != p.Name {
			t.Errorf("%s: %q in the network's database, %+v", p.Name, name, h.person(p.ID))
		}
	}
	h.incoming("dm-nina", nina.ID, "again", 0)
}

// The last account's removal was stopped halfway: the next start finishes it and clears the network at once, and the
// people are found again in the same run.
func TestStartAfterAStopWithNoAccountLeft(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	h := start(t, dir)
	h.numbers()
	if err := h.app.Store.NoteLeaving(ctx, "local-fakenet", "one"); err != nil {
		t.Fatal(err)
	}
	h.bridge().Login("one").Delete(ctx, noState, bridgev2.DeleteOpts{BlockingCleanup: true})
	h.forgetWorld("dm-nina", "g1")
	h.stop()

	h = start(t, dir)
	defer h.stop()
	if h.netRows("ghost") != 0 {
		t.Fatalf("%d ghosts", h.netRows("ghost"))
	}
	noneOnDisk(t, dir, nina.ID, nina.Name)
	h.numbers()
	if name, _ := h.ghostRow(nina.ID); name != nina.Name {
		t.Fatalf("nina's row after signing in again: %q", name)
	}
}

// Chats there without an account: nothing is cleared, and the note stays for a later start.
func TestStartAfterARemovalWithChatsLeft(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	h := start(t, dir)
	h.numbers()
	h.remove("one")
	h.signIn("two")
	h.group("two", "g2", bob)
	if err := h.bridge().BR.DB.UserLogin.Delete(ctx, "two"); err != nil {
		t.Fatal(err)
	}
	ghosts := h.netRows("ghost")
	h.stop()

	h = start(t, dir)
	defer h.stop()
	if n := h.netRows("ghost"); n != ghosts || h.person("bob").Name != bob.Name {
		t.Fatalf("%d ghosts, want %d; bob %+v", n, ghosts, h.person("bob"))
	}
	if _, removed, err := h.app.Store.Emptied(ctx, "local-fakenet"); err != nil || !removed {
		t.Fatalf("the note went: %v", err)
	}
}

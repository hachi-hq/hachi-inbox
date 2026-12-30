package store

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

// Task #626: who and which pictures go with a removed account, and who stays.
func TestForgetPeople(t *testing.T) {
	ctx := context.Background()
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := s.db.ExecContext(ctx, q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	room := func(id, bridge, login, other, avatar string) {
		exec(`INSERT INTO rooms (room_id, bridge_id, receiver, other_user, avatar, created_ms, last_activity_ms) VALUES (?, ?, ?, ?, ?, 1, 1)`, id, bridge, login, other, avatar)
	}
	member := func(room, user, membership, avatar string) {
		exec(`INSERT INTO members (room_id, user_id, membership, avatar) VALUES (?, ?, ?, ?)`, room, user, membership, avatar)
	}
	picture := func(mxc, room string) string {
		path := filepath.Join(s.MediaDir(), mxc)
		if err := os.WriteFile(path, []byte(mxc), 0o600); err != nil {
			t.Fatal(err)
		}
		exec(`INSERT INTO media (mxc, path, room_id, created_ms) VALUES (?, ?, ?, 1)`, "mxc://h/"+mxc, path, room)
		return "mxc://h/" + mxc
	}
	message := func(id, room, sender, content string) {
		exec(`INSERT INTO events (event_id, room_id, sender, sort_key, ts_ms, type, content) VALUES (?, ?, ?, 1, 1, 'TEXT', ?)`, id, room, sender, content)
	}

	// The account being removed names all of these in one chat or another way.
	goes := []string{"@n_dm:h", "@n_gone:h", "@n_wrote1:h", "@n_reacted1:h", "@n_read1:h", "@n_left1:h", "@n_self1:h"}
	// Each of these is in a remaining chat in one way only.
	stays := []string{"@n_member:h", "@n_leftmember:h", "@n_wrote:h", "@n_reacted:h", "@n_read:h", "@n_other:h", "@n_own2:h"}
	for _, u := range append(slices.Clone(goes), stays...) {
		exec(`INSERT INTO people (user_id, name) VALUES (?, 'x')`, u)
	}
	// A contact without a chat, and someone of another network: not noted, so not touched.
	exec(`INSERT INTO people (user_id, name) VALUES ('@n_contact:h', 'x'), ('@m_else:h', 'x')`)

	room("!1", "n", "one", "@n_dm:h", picture("room1", ""))
	room("!2", "n", "two", "@n_other:h", picture("room2", ""))
	room("!3", "m", "one", "@m_else:h", "") // another network's account of the same ID
	member("!1", "@n_gone:h", "join", picture("member1", ""))
	member("!1", "@n_left1:h", "leave", "")
	for _, u := range stays {
		member("!1", u, "join", "")
	}
	message("$1", "!1", "@n_wrote1:h", `{}`)
	exec(`INSERT INTO reactions (event_id, room_id, target_id, sender, key, ts_ms) VALUES ('$r1', '!1', '$1', '@n_reacted1:h', 'x', 1), ('$r2', '!2', '$2', '@n_reacted:h', 'x', 1)`)
	exec(`INSERT INTO receipts (room_id, user_id, sort_key) VALUES ('!1', '@n_read1:h', 1), ('!2', '@n_read:h', 1)`)
	member("!2", "@n_member:h", "join", "")
	member("!2", "@n_leftmember:h", "leave", "")
	message("$2", "!2", "@n_wrote:h", `{"com.beeper.per_message_profile":{"id":"x","displayname":"x","avatar_url":"`+picture("inmessage", "")+`"}}`)

	// Pictures: one of someone who goes; the same one also used by someone, a chat or a member who stays; one a
	// message shows; one waiting to be sent; and a chat's own file.
	avatar := func(user, mxc string) { exec(`UPDATE people SET avatar = ? WHERE user_id = ?`, mxc, user) }
	avatar("@n_dm:h", picture("own", ""))
	sharedPic := picture("shared", "")
	avatar("@n_gone:h", sharedPic)
	avatar("@n_member:h", sharedPic)
	avatar("@n_wrote1:h", "mxc://h/room2")
	avatar("@n_reacted1:h", "mxc://h/inmessage")
	avatar("@n_read1:h", picture("upload", ""))
	exec(`INSERT INTO uploads (upload_id, mxc, name, mime, size, created_ms) VALUES ('u', 'mxc://h/upload', '', '', 1, 1)`)
	avatar("@n_left1:h", picture("file2", "!2"))

	if err = s.NoteLeaving(ctx, "n", "one", "@n_self1:h"); err != nil {
		t.Fatal(err)
	}
	if left, err := s.Leaving(ctx, "n"); err != nil || !slices.Equal(left, []string{"one"}) {
		t.Fatalf("noted: %v %v", left, err)
	}
	// Nobody goes while the chat is there, except who no chat names.
	keep := []string{"@n_own2:h"}
	if who, err := s.LeavingPeople(ctx, "n", "one", keep); err != nil || !slices.Equal(who, []string{"@n_self1:h"}) {
		t.Fatalf("with its chat still there: %v %v", who, err)
	}
	if err = s.DeleteRoom(ctx, "!1"); err != nil {
		t.Fatal(err)
	}
	n, err := s.ForgetPeople(ctx, "n", "one", keep, nil)
	if err != nil || n != (Forgotten{People: len(goes), Pictures: 3}) {
		t.Fatalf("forgot %+v %v, want %d people and 3 pictures", n, err, len(goes))
	}
	left, err := queryStrings(ctx, s.db, `SELECT user_id FROM people ORDER BY user_id`)
	want := append(slices.Clone(stays), "@n_contact:h", "@m_else:h")
	slices.Sort(want)
	if err != nil || !slices.Equal(left, want) {
		t.Fatalf("people left: %v %v\nwant %v", left, err, want)
	}
	for mxc, want := range map[string]bool{"own": false, "room1": false, "member1": false, "shared": true, "room2": true, "inmessage": true, "upload": true, "file2": true} {
		_, fileErr := os.Stat(filepath.Join(s.MediaDir(), mxc))
		_, rowErr := s.GetMedia(ctx, "mxc://h/"+mxc)
		if (fileErr == nil) != want || (rowErr == nil) != want {
			t.Errorf("picture %s: file %v, row %v, want there=%v", mxc, fileErr, rowErr, want)
		}
	}
	// A second time finds nothing.
	if n, err = s.ForgetPeople(ctx, "n", "one", keep, nil); err != nil || n != (Forgotten{}) {
		t.Fatalf("again: %+v %v", n, err)
	}

	// What no chat names: counted without a change, then deleted, of this network alone.
	if n, err = s.CountLeftovers(ctx, "n", "@n_", keep, true); err != nil || n != (Forgotten{People: 1}) {
		t.Fatalf("leftovers: %+v %v", n, err)
	}
	if s.Person(ctx, "@n_contact:h").Name == "" {
		t.Fatal("counting deleted")
	}
	if n, err = s.ForgetLeftovers(ctx, "n", "@n_"); err != nil || n.People != 2 { // the contact, and own2 (no longer kept)
		t.Fatalf("leftovers deleted: %+v %v", n, err)
	}
	if s.Person(ctx, "@m_else:h").Name == "" || s.Person(ctx, "@n_wrote:h").Name == "" {
		t.Fatal("deleted too much")
	}
}

// A deleted chat's title leaves the title index too: a deletion there only marks it, until EmptyLog.
func TestEmptyLogClearsTheTitleIndex(t *testing.T) {
	ctx := context.Background()
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	inIndex := func() (n int) {
		// The index holds words by their three-letter parts, in small letters.
		if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM chats_fts_data WHERE instr(block, CAST('qxz' AS BLOB)) > 0`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	for id, title := range map[string]string{"!1": "Qxz", "!2": "Other"} {
		if _, err = s.CreateRoom(ctx, Room{ID: id, BridgeID: "n", Receiver: "one", Name: title, CreatedMS: 1}); err != nil {
			t.Fatal(err)
		}
		if _, err = s.db.ExecContext(ctx, `INSERT OR REPLACE INTO chats_fts (rowid, title) SELECT rowid, ? FROM rooms WHERE room_id = ?`, title, id); err != nil {
			t.Fatal(err)
		}
	}
	if inIndex() == 0 {
		t.Fatal("the title is not in the index before: the test looks for the wrong thing")
	}
	if err = s.DeleteRoom(ctx, "!1"); err != nil {
		t.Fatal(err)
	}
	if err = s.EmptyLog(ctx); err != nil {
		t.Fatal(err)
	}
	if n := inIndex(); n != 0 {
		t.Fatalf("the title is still in %d pages of the index", n)
	}
	if found, err := queryStrings(ctx, s.db, `SELECT r.room_id FROM chats_fts f JOIN rooms r ON r.rowid = f.rowid WHERE chats_fts MATCH '"other"'`); err != nil || len(found) != 1 {
		t.Fatalf("the other chat's title: %v %v", found, err)
	}
}

// An event made just before its chat was deleted, with names and text in it, is not stored after.
func TestNoLogOfADeletedChat(t *testing.T) {
	ctx := context.Background()
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err = s.CreateRoom(ctx, Room{ID: "!1", BridgeID: "n"}); err != nil {
		t.Fatal(err)
	}
	for _, typ := range []string{"chat.upserted", "message.upserted"} {
		if _, err = s.AppendLog(ctx, 1, typ, "!1", "{}"); err != nil {
			t.Fatalf("%s with its chat: %v", typ, err)
		}
	}
	if err = s.DeleteRoom(ctx, "!1"); err != nil {
		t.Fatal(err)
	}
	for _, typ := range []string{"chat.upserted", "message.upserted"} {
		if _, err = s.AppendLog(ctx, 1, typ, "!1", "{}"); !errors.Is(err, ErrNotFound) {
			t.Fatalf("%s after its chat: %v", typ, err)
		}
	}
	if _, err = s.AppendLog(ctx, 1, "chat.deleted", "!1", "{}"); err != nil {
		t.Fatal(err)
	}
	if _, err = s.AppendLog(ctx, 1, "app.state.updated", "", "{}"); err != nil {
		t.Fatal(err)
	}
	if log, err := s.LogSince(ctx, 0, 10); err != nil || len(log) != 2 {
		t.Fatalf("log: %v %v", log, err)
	}
}

// whileReading has f run while the store is being read for a count or a removal, as another network's work would.
func whileReading(t *testing.T, f func()) (ran *int) {
	ran = new(int)
	readHook = func() { *ran++; f() }
	t.Cleanup(func() { readHook = nil })
	return ran
}

// Reading every message takes seconds in a large store: other writes go on meanwhile, also when the write-ahead log is to
// be emptied just then.
func TestWritesGoOnWhileLeftoversAreRead(t *testing.T) {
	ctx := context.Background()
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, q := range []string{
		`INSERT INTO rooms (room_id, bridge_id, receiver, created_ms, last_activity_ms) VALUES ('!1', 'n', 'one', 1, 1), ('!2', 'm', 'one', 1, 1)`,
		`INSERT INTO people (user_id, name, avatar) VALUES ('@n_gone:h', 'x', 'mxc://h/a')`,
		`INSERT INTO members (room_id, user_id, membership) VALUES ('!1', '@n_gone:h', 'join')`,
		`INSERT INTO media (mxc, path, created_ms) VALUES ('mxc://h/a', '', 1)`,
	} {
		if _, err = s.db.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	if err = s.NoteLeaving(ctx, "n", "one"); err != nil {
		t.Fatal(err)
	}
	if err = s.DeleteRoom(ctx, "!1"); err != nil {
		t.Fatal(err)
	}
	var emptied chan error
	n := 0
	ran := whileReading(t, func() {
		emptied = make(chan error, 1)
		go func() { emptied <- s.EmptyLog(ctx) }()
		time.Sleep(20 * time.Millisecond) // it waits by now
		soon, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		n++
		if ok, err := s.InsertEvent(soon, &Event{ID: fmt.Sprintf("$%d", n), RoomID: "!2", Sender: "@m_x:h", TSMS: 1, Type: "TEXT", Text: "hi"}); err != nil || !ok {
			t.Errorf("a message during the read: %v %v", ok, err)
		}
	})
	for _, c := range []struct {
		name string
		read func() (Forgotten, error)
		want Forgotten
	}{
		{"count", func() (Forgotten, error) { return s.CountLeftovers(ctx, "n", "@n_", nil, false) }, Forgotten{People: 1}},
		{"count with pictures", func() (Forgotten, error) { return s.CountLeftovers(ctx, "n", "@n_", nil, true) }, Forgotten{People: 1, Pictures: 1}},
		{"forget", func() (Forgotten, error) { return s.ForgetPeople(ctx, "n", "one", nil, nil) }, Forgotten{People: 1, Pictures: 1}},
	} {
		*ran = 0
		got, err := c.read()
		if err != nil || got != c.want || *ran != 1 {
			t.Fatalf("%s: %+v %v (read %d times), want %+v", c.name, got, err, *ran, c.want)
		}
		if err = <-emptied; err != nil {
			t.Fatalf("%s: the log was not emptied after it: %v", c.name, err)
		}
	}
}

// What comes while a removal reads the store counts too: whoever is named by then stays, and so does a picture shown by then.
func TestForgetSeesWhatCameWhileItRead(t *testing.T) {
	ctx := context.Background()
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := s.db.ExecContext(ctx, q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	shows := func(mxc string) string {
		return `{"com.beeper.per_message_profile":{"id":"x","displayname":"x","avatar_url":"` + mxc + `"}}`
	}
	insert := func(id, sender, content string) {
		t.Helper()
		if ok, err := s.InsertEvent(ctx, &Event{ID: id, RoomID: "!2", Sender: sender, TSMS: 1, Type: "TEXT", Content: content}); err != nil || !ok {
			t.Fatalf("message %s: %v %v", id, ok, err)
		}
	}
	exec(`INSERT INTO rooms (room_id, bridge_id, receiver, created_ms, last_activity_ms) VALUES ('!1', 'n', 'one', 1, 1), ('!2', 'n', 'two', 1, 1)`)
	users := []string{"gone", "writes", "joins", "reacts", "reads", "pic_new", "pic_edit", "pic_member"}
	for _, u := range users {
		exec(`INSERT INTO people (user_id, name, avatar) VALUES (?, 'x', ?)`, "@n_"+u+":h", "mxc://h/"+u)
		exec(`INSERT INTO media (mxc, path, created_ms) VALUES (?, '', 1)`, "mxc://h/"+u)
		exec(`INSERT INTO members (room_id, user_id, membership) VALUES ('!1', ?, 'join')`, "@n_"+u+":h")
	}
	insert("$old", "@n_someone:h", "{}")
	insert("$last", "@n_someone:h", "{}")
	if err = s.NoteLeaving(ctx, "n", "one"); err != nil {
		t.Fatal(err)
	}
	if err = s.DeleteRoom(ctx, "!1"); err != nil {
		t.Fatal(err)
	}
	ran := whileReading(t, func() {
		// The newest message goes and another takes its row number.
		exec(`DELETE FROM events WHERE event_id = '$last'`)
		insert("$new", "@n_writes:h", shows("mxc://h/pic_new"))
		if err := s.EditEvent(ctx, "$old", "", shows("mxc://h/pic_edit"), "", 0); err != nil {
			t.Fatal(err)
		}
		exec(`INSERT INTO members (room_id, user_id, membership, avatar) VALUES ('!2', '@n_joins:h', 'join', ''), ('!2', '@n_someone:h', 'join', 'mxc://h/pic_member')`)
		exec(`INSERT INTO reactions (event_id, room_id, target_id, sender, key, ts_ms) VALUES ('$r', '!2', '$old', '@n_reacts:h', 'x', 1)`)
		exec(`INSERT INTO receipts (room_id, user_id, sort_key) VALUES ('!2', '@n_reads:h', 1)`)
	})
	n, err := s.ForgetPeople(ctx, "n", "one", nil, nil)
	if err != nil || *ran != 1 || n != (Forgotten{People: 4, Pictures: 1}) {
		t.Fatalf("forgot %+v %v (read %d times), want 4 people and 1 picture", n, err, *ran)
	}
	people, err := queryStrings(ctx, s.db, `SELECT user_id FROM people ORDER BY user_id`)
	if want := []string{"@n_joins:h", "@n_reacts:h", "@n_reads:h", "@n_writes:h"}; err != nil || !slices.Equal(people, want) {
		t.Errorf("people left: %v %v, want %v", people, err, want)
	}
	pictures, err := queryStrings(ctx, s.db, `SELECT mxc FROM media ORDER BY mxc`)
	if want := []string{"mxc://h/joins", "mxc://h/pic_edit", "mxc://h/pic_member", "mxc://h/pic_new", "mxc://h/reacts", "mxc://h/reads", "mxc://h/writes"}; err != nil || !slices.Equal(pictures, want) {
		t.Errorf("pictures left: %v %v, want %v", pictures, err, want)
	}
	if s.written != nil {
		t.Error("messages are still noted after it")
	}
}

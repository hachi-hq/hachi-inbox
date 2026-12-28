package store

import (
	"context"
	"fmt"
	"math/rand"
	"sort"
	"strings"
	"testing"

	"github.com/hachi-hq/hachi-inbox/bridged/internal/ids"
)

// Task #508 (audit inbox-5): the unread counts and the list's unreadOnly are read from two partial indexes
// (events_unread, events_unread_mentions). These tests hold them to a count made by hand from every message's row.

// naiveUnread counts each room's unread messages and unread mentions from the rows themselves, read whole with no
// WHERE (so from no partial index), and says which rooms a list's unreadOnly shows.
func naiveUnread(t *testing.T, s *Store) (unread, mentions map[string]int, marked map[string]bool) {
	t.Helper()
	ctx := context.Background()
	lastRead := map[string]int64{}
	marked = map[string]bool{}
	rows, err := s.db.QueryContext(ctx, `SELECT room_id, last_read_sort, marked_unread FROM inbox_state`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var id string
		var key int64
		var m bool
		if err = rows.Scan(&id, &key, &m); err != nil {
			t.Fatal(err)
		}
		lastRead[id], marked[id] = key, m
	}
	rows.Close()
	unread, mentions = map[string]int{}, map[string]int{}
	rows, err = s.db.QueryContext(ctx, `SELECT room_id, sort_key, is_sender, hidden, deleted OR type = 'NOTICE', mentions_me FROM events NOT INDEXED`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var key int64
		var mine, hidden, deleted, mention bool
		if err = rows.Scan(&id, &key, &mine, &hidden, &deleted, &mention); err != nil {
			t.Fatal(err)
		}
		if key > lastRead[id] && !mine && !hidden && !deleted {
			unread[id]++
			if mention {
				mentions[id]++
			}
		}
	}
	if err = rows.Err(); err != nil {
		t.Fatal(err)
	}
	return unread, mentions, marked
}

// checkUnread compares every room's counts (GetRoom and the whole list) and the unreadOnly lists with naiveUnread.
func checkUnread(t *testing.T, s *Store, when string) {
	t.Helper()
	ctx := context.Background()
	unread, mentions, marked := naiveUnread(t, s)
	all, _, err := s.ListRooms(ctx, RoomQuery{Limit: 1000})
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != len(marked) {
		t.Fatalf("%s: %d rooms listed, %d in the store", when, len(all), len(marked))
	}
	var wantUnread, wantPrimary []string
	for _, listed := range all {
		one, err := s.GetRoom(ctx, listed.ID)
		if err != nil {
			t.Fatal(err)
		}
		for how, r := range map[string]*Room{"ListRooms": listed, "GetRoom": one} {
			if r.Unread != unread[r.ID] || r.UnreadMentions != mentions[r.ID] {
				t.Fatalf("%s: %s %s: unread %d (mentions %d), counted by hand %d (%d); read marker %d", when, how, r.ID, r.Unread, r.UnreadMentions, unread[r.ID], mentions[r.ID], r.LastReadSort)
			}
		}
		if unread[listed.ID] > 0 || marked[listed.ID] {
			wantUnread = append(wantUnread, listed.ID)
			if !listed.Archived && !listed.LowPriority {
				wantPrimary = append(wantPrimary, listed.ID)
			}
		}
	}
	for _, c := range []struct {
		name string
		q    RoomQuery
		want []string
	}{
		{"unreadOnly", RoomQuery{UnreadOnly: true, Limit: 1000}, wantUnread},
		{"unreadOnly primary", RoomQuery{UnreadOnly: true, Inbox: "primary", Limit: 1000}, wantPrimary},
	} {
		got, _, err := s.ListRooms(ctx, c.q)
		if err != nil {
			t.Fatal(err)
		}
		ids := make([]string, len(got))
		for i, r := range got {
			ids[i] = r.ID
		}
		// The same chats in the same order: the whole list's order, filtered.
		if strings.Join(ids, " ") != strings.Join(c.want, " ") {
			t.Fatalf("%s: %s lists %v, want %v", when, c.name, ids, c.want)
		}
	}
	if len(wantUnread) == 0 || len(wantUnread) == len(all) || len(wantPrimary) == len(wantUnread) {
		t.Fatalf("%s: the data does not try the filter: %d rooms, %d unread, %d of them in the main inbox", when, len(all), len(wantUnread), len(wantPrimary))
	}
}

// seedUnread fills a store with `rooms` rooms of every mix of the flags, read marker and inbox state the counts depend
// on, and gives each room's sort keys.
func seedUnread(t *testing.T, s *Store, rnd *rand.Rand, rooms int) map[string][]int64 {
	t.Helper()
	ctx := context.Background()
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := s.db.ExecContext(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	keys := map[string][]int64{}
	n := 0
	for r := 0; r < rooms; r++ {
		id := fmt.Sprintf("!r%02d", r)
		room(t, s, id, "l1", id, r%2 == 0)
		// Every mix of the four flags, several times over, in rooms of 0 to 80 messages.
		count := []int{0, 1, 2, 17, 80}[r%5] + rnd.Intn(3)*(r%5)
		for e := 0; e < count; e++ {
			n++
			key := ids.SortKey(int64(1000+e*10), int64(e%3))
			flags := rnd.Intn(16)
			if r%7 == 0 {
				flags &= 8 // a room of plain messages from others, some of them mentions
			}
			exec(`INSERT INTO events (event_id, room_id, sender, sort_key, ts_ms, type, text, is_sender, hidden, deleted, mentions_me) VALUES (?, ?, '@a:x', ?, ?, iif(? % 5 = 0, 'NOTICE', 'TEXT'), 'x', ?, ?, ?, ?)`,
				fmt.Sprintf("$e%d", n), id, key, 1000+e*10, n, flags&1, flags>>1&1, flags>>2&1, flags>>3&1)
			keys[id] = append(keys[id], key)
		}
		// The read marker: nothing read, before everything, exactly on a message, just before and just after one, on
		// the newest, and past it.
		ks := keys[id]
		var lastRead int64
		if len(ks) > 0 {
			mid := ks[rnd.Intn(len(ks))]
			lastRead = []int64{0, ks[0] - 1, mid, mid - 1, mid + 1, ks[len(ks)-1], ks[len(ks)-1] + 1000, ks[0]}[r%8]
		}
		exec(`UPDATE inbox_state SET last_read_sort = ?, marked_unread = ?, archived = ?, low_priority = ? WHERE room_id = ?`,
			lastRead, boolInt(r%6 == 1), boolInt(r%9 == 2), boolInt(r%11 == 3), id)
	}
	return keys
}

func TestUnreadCountsMatchACountByHand(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	rnd := rand.New(rand.NewSource(508))
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := s.db.ExecContext(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	const rooms = 60
	keys := seedUnread(t, s, rnd, rooms)
	checkUnread(t, s, "as written")

	// What the store itself does to a message or a marker moves the counts with it: the indexes follow every write.
	var live []string
	for r := 0; r < rooms; r++ {
		id := fmt.Sprintf("!r%02d", r)
		switch r % 6 {
		case 0: // a new message from someone else, one that mentions the owner, and one of the owner's own
			for i, e := range []*Event{{Sender: "@a:x"}, {Sender: "@a:x", MentionsMe: true}, {Sender: "@me", IsSender: r%12 == 0}} {
				e.ID, e.RoomID, e.TSMS, e.Type, e.Text = fmt.Sprintf("$live%d_%d", r, i), id, int64(5000+i), "TEXT", "y"
				if ok, err := s.InsertEvent(ctx, e); err != nil || !ok {
					t.Fatalf("insert: %v %v", ok, err)
				}
				live = append(live, e.ID)
			}
		case 1: // read up to the middle
			if ks := keys[id]; len(ks) > 0 {
				if err := s.MarkRead(ctx, id, ks[len(ks)/2], false); err != nil {
					t.Fatal(err)
				}
			}
		case 2: // the network says three are unread
			if err := s.KeepNewestUnread(ctx, id, 3); err != nil {
				t.Fatal(err)
			}
		case 3: // marked unread, with nothing unread
			if ks := keys[id]; len(ks) > 0 {
				if err := s.MarkRead(ctx, id, ks[len(ks)-1], false); err != nil {
					t.Fatal(err)
				}
			}
			if err := s.SetInbox(ctx, id, "marked_unread", true, false); err != nil {
				t.Fatal(err)
			}
		case 4: // a backfill of read history, then unread history
			old := []*Event{{ID: fmt.Sprintf("$old%d", r), RoomID: id, Sender: "@a:x", TSMS: 500, Type: "TEXT", Text: "o"}}
			if _, err := s.InsertEvents(ctx, old, true, true); err != nil {
				t.Fatal(err)
			}
			late := []*Event{{ID: fmt.Sprintf("$late%d", r), RoomID: id, Sender: "@a:x", TSMS: 9000, Type: "TEXT", Text: "l", MentionsMe: true}}
			if _, err := s.InsertEvents(ctx, late, false, true); err != nil {
				t.Fatal(err)
			}
		}
	}
	checkUnread(t, s, "after writes")
	// Unsent messages (deleted) and messages turned hidden or back leave and rejoin the counts.
	for i, id := range live {
		if i%2 == 0 {
			if err := s.RedactEvent(ctx, id); err != nil {
				t.Fatal(err)
			}
		}
	}
	exec(`UPDATE events SET hidden = 1 - hidden WHERE rowid % 5 = 0`)
	exec(`UPDATE events SET is_sender = 1 - is_sender WHERE rowid % 7 = 0`)
	exec(`UPDATE events SET mentions_me = 1 - mentions_me WHERE rowid % 3 = 0`)
	checkUnread(t, s, "after unsends and flag changes")
	// A chat removed takes its part of the indexes with it.
	if err := s.DeleteRoom(ctx, "!r07"); err != nil {
		t.Fatal(err)
	}
	checkUnread(t, s, "after a chat was removed")
	var ok string
	if err := s.db.QueryRowContext(ctx, `PRAGMA integrity_check`).Scan(&ok); err != nil || ok != "ok" {
		t.Fatalf("integrity_check: %q %v", ok, err)
	}
}

// plan is EXPLAIN QUERY PLAN's lines for a query.
func plan(t *testing.T, s *Store, query string, args ...any) []string {
	t.Helper()
	rows, err := s.db.QueryContext(context.Background(), "EXPLAIN QUERY PLAN "+query, args...)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err = rows.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatal(err)
		}
		out = append(out, detail)
	}
	return out
}

// The counts and unreadOnly never open a message's row: each reads `events` through a covering index. A change to
// their WHERE, or to the indexes', that loses this fails here instead of only making every list slower.
func TestUnreadCountsReadTheIndexAlone(t *testing.T) {
	s := open(t)
	for name, c := range map[string]struct {
		query string
		args  []any
		want  []string
	}{
		"GetRoom": {"SELECT " + roomCols + roomFrom + " WHERE r.room_id = ?", []any{"!r"},
			[]string{"SEARCH e USING COVERING INDEX events_unread (room_id=? AND sort_key>?)", "SEARCH e USING COVERING INDEX events_unread_mentions (room_id=? AND sort_key>?)"}},
		"ListRooms unreadOnly": {"SELECT " + roomCols + roomFrom + " WHERE r.is_space = 0 AND i.archived = 0 AND i.low_priority = 0 AND " + roomIsUnread + " ORDER BY r.last_activity_ms DESC, r.room_id ASC LIMIT ?", []any{201},
			[]string{"SEARCH e USING COVERING INDEX events_unread (room_id=? AND sort_key>?)", "SEARCH e USING COVERING INDEX events_unread (room_id=? AND sort_key>?)", "SEARCH e USING COVERING INDEX events_unread_mentions (room_id=? AND sort_key>?)"}},
	} {
		var got []string
		for _, line := range plan(t, s, c.query, c.args...) {
			if strings.Contains(line, " e ") {
				got = append(got, line)
			}
		}
		sort.Strings(got)
		if strings.Join(got, "\n") != strings.Join(c.want, "\n") {
			t.Errorf("%s reads events as:\n  %s\nwant:\n  %s", name, strings.Join(got, "\n  "), strings.Join(c.want, "\n  "))
		}
	}
}

func indexNames(t *testing.T, s *Store) []string {
	t.Helper()
	names, err := queryStrings(context.Background(), s.db, `SELECT name FROM sqlite_master WHERE type = 'index' AND name LIKE 'events_unread%' ORDER BY name`)
	if err != nil {
		t.Fatal(err)
	}
	return names
}

// A store.db made before the unread indexes gets them at its next start, with its messages in them; and one whose
// meta names a later version than this binary's (made by a newer binary) opens as it is.
func TestUnreadIndexesAddedToAnOlderStore(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	room(t, s, "!r", "l1", "R", false)
	room(t, s, "!read", "l1", "Read", true)
	for i := 0; i < 30; i++ {
		e := &Event{ID: fmt.Sprintf("$m%d", i), RoomID: "!r", Sender: "@a:x", TSMS: int64(1000 + i), Type: "TEXT", Text: "t", MentionsMe: i%10 == 0, Hidden: i%7 == 3}
		if ok, err := s.InsertEvent(ctx, e); err != nil || !ok {
			t.Fatalf("insert: %v %v", ok, err)
		}
	}
	msg(t, s, "!read", "$mine", 2000, "mine", true)
	want, wantMentions, _ := naiveUnread(t, s)
	if want["!r"] != 26 || wantMentions["!r"] != 2 {
		t.Fatalf("by hand: %d unread, %d mentions", want["!r"], wantMentions["!r"])
	}
	// As version 4 left it: no such index, and the version it wrote.
	for _, q := range []string{`DROP INDEX events_unread`, `DROP INDEX events_unread_mentions`, `UPDATE meta SET value = '4' WHERE key = 'schema_version'`} {
		if _, err = s.db.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	if got := indexNames(t, s); len(got) != 0 {
		t.Fatalf("indexes left: %v", got)
	}
	// Without them the answers are the same (only slower): what a binary from before reads.
	checkOld := func(when string) {
		t.Helper()
		r, err := s.GetRoom(ctx, "!r")
		if err != nil || r.Unread != 26 || r.UnreadMentions != 2 {
			t.Fatalf("%s: unread %d, mentions %d, %v", when, r.Unread, r.UnreadMentions, err)
		}
		rooms, _, err := s.ListRooms(ctx, RoomQuery{UnreadOnly: true})
		if err != nil || len(rooms) != 1 || rooms[0].ID != "!r" || rooms[0].Unread != 26 || rooms[0].UnreadMentions != 2 {
			t.Fatalf("%s: unreadOnly %v %v", when, rooms, err)
		}
	}
	checkOld("without the indexes")
	_ = s.Close()

	if s, err = Open(dir); err != nil {
		t.Fatal(err)
	}
	if got := indexNames(t, s); strings.Join(got, " ") != "events_unread events_unread_mentions" {
		t.Fatalf("indexes after the upgrade: %v", got)
	}
	if v := s.Meta(ctx, "schema_version"); v != fmt.Sprint(schemaVersion) {
		t.Fatalf("schema_version %q", v)
	}
	checkOld("after the upgrade")
	// Each index holds exactly the old messages it is of.
	for index, n := range map[string]int{"events_unread": 26, "events_unread_mentions": 2} {
		var got int
		where := "is_sender = 0 AND hidden = 0 AND deleted = 0 AND type <> 'NOTICE'"
		if index == "events_unread_mentions" {
			where += " AND mentions_me = 1"
		}
		if err = s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM events INDEXED BY "+index+" WHERE "+where).Scan(&got); err != nil || got != n {
			t.Fatalf("%s holds %d messages, want %d (%v)", index, got, n, err)
		}
	}
	// A message after the upgrade counts too.
	msg(t, s, "!r", "$new", 3000, "new", false)
	if r, _ := s.GetRoom(ctx, "!r"); r.Unread != 27 {
		t.Fatalf("unread after a new message: %d", r.Unread)
	}

	// A newer binary's store.db: a later version in meta and an index this binary does not know. It opens, the version
	// stays, the unknown index stays and is kept up to date by SQLite (as ours are for a binary from before them).
	for _, q := range []string{`UPDATE meta SET value = '99' WHERE key = 'schema_version'`, `CREATE INDEX events_later ON events (room_id, ts_ms) WHERE deleted = 0`} {
		if _, err = s.db.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	_ = s.Close()
	if s, err = Open(dir); err != nil {
		t.Fatalf("a store.db from a newer binary: %v", err)
	}
	defer s.Close()
	if v := s.Meta(ctx, "schema_version"); v != "99" {
		t.Fatalf("schema_version lowered to %q", v)
	}
	msg(t, s, "!r", "$newer", 4000, "newer", false)
	if err = s.RedactEvent(ctx, "$new"); err != nil {
		t.Fatal(err)
	}
	var later int
	if err = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM events INDEXED BY events_later WHERE room_id = '!r' AND deleted = 0`).Scan(&later); err != nil || later != 31 {
		t.Fatalf("the unknown index holds %d of the chat's messages, want 31 (%v)", later, err)
	}
	if r, _ := s.GetRoom(ctx, "!r"); r.Unread != 27 {
		t.Fatalf("unread in a newer store: %d", r.Unread)
	}
	var ok string
	if err = s.db.QueryRowContext(ctx, `PRAGMA integrity_check`).Scan(&ok); err != nil || ok != "ok" {
		t.Fatalf("integrity_check: %q %v", ok, err)
	}
}

// An unread index that cannot be built (the disk fills while a big one is written) never stops the start, as it only
// makes the counts faster: the store opens, says which index it is without, writes its version, counts as ever, and
// the next start builds it. Here a table or a view of the index's name is in its way, which SQLite refuses with or
// without IF NOT EXISTS.
func TestOpenGoesOnWhenAnUnreadIndexCannotBeBuilt(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	seedUnread(t, s, rand.New(rand.NewSource(509)), 40)
	checkUnread(t, s, "with the indexes")
	if len(s.IndexErrors()) != 0 {
		t.Fatalf("index errors of a plain start: %v", s.IndexErrors())
	}
	reopen := func(before ...string) {
		t.Helper()
		for _, q := range append(before, `UPDATE meta SET value = '4' WHERE key = 'schema_version'`) {
			if _, err := s.db.ExecContext(ctx, q); err != nil {
				t.Fatalf("%s: %v", q, err)
			}
		}
		_ = s.Close()
		if s, err = Open(dir); err != nil {
			t.Fatalf("Open with an index that cannot be built: %v", err)
		}
		// The version is written whatever became of the indexes.
		if v := s.Meta(ctx, "schema_version"); v != fmt.Sprint(schemaVersion) {
			t.Fatalf("schema_version %q", v)
		}
	}
	said := func() string {
		var out []string
		for _, e := range s.IndexErrors() {
			out = append(out, e.Error())
		}
		return strings.Join(out, "\n")
	}
	msgs := 0
	// The store reads and writes as ever: the counts by hand, and a new message counted.
	works := func(when string) {
		t.Helper()
		checkUnread(t, s, when)
		before, err := s.GetRoom(ctx, "!r01")
		if err != nil {
			t.Fatal(err)
		}
		msgs++
		msg(t, s, "!r01", fmt.Sprintf("$late%d", msgs), int64(900_000+msgs), "late", false)
		if after, err := s.GetRoom(ctx, "!r01"); err != nil || after.Unread != before.Unread+1 {
			t.Fatalf("%s: unread %d after a new message, was %d (%v)", when, after.Unread, before.Unread, err)
		}
		checkUnread(t, s, when+", after a message")
	}

	// One of the two: the other is built all the same.
	reopen(`DROP INDEX events_unread`, `DROP INDEX events_unread_mentions`, `CREATE TABLE events_unread (x)`)
	if errs := s.IndexErrors(); len(errs) != 1 || !strings.HasPrefix(errs[0].Error(), "index events_unread: ") {
		t.Fatalf("index errors: %q", said())
	}
	if got := indexNames(t, s); strings.Join(got, " ") != "events_unread_mentions" {
		t.Fatalf("indexes: %v", got)
	}
	works("without events_unread")

	// Both.
	reopen(`DROP INDEX events_unread_mentions`, `CREATE VIEW events_unread_mentions AS SELECT 1 AS x`)
	if errs := s.IndexErrors(); len(errs) != 2 || !strings.HasPrefix(errs[0].Error(), "index events_unread: ") || !strings.HasPrefix(errs[1].Error(), "index events_unread_mentions: ") {
		t.Fatalf("index errors: %q", said())
	}
	if got := indexNames(t, s); len(got) != 0 {
		t.Fatalf("indexes: %v", got)
	}
	// Counted from the messages' rows, as before the indexes.
	for _, line := range plan(t, s, "SELECT "+roomCols+roomFrom+" WHERE r.room_id = ?", "!r01") {
		if strings.Contains(line, "events_unread") {
			t.Fatalf("the count reads %q", line)
		}
	}
	works("without either index")

	// What was in their way is gone: the next start builds both.
	reopen(`DROP TABLE events_unread`, `DROP VIEW events_unread_mentions`)
	defer s.Close()
	if len(s.IndexErrors()) != 0 {
		t.Fatalf("index errors: %q", said())
	}
	if got := indexNames(t, s); strings.Join(got, " ") != "events_unread events_unread_mentions" {
		t.Fatalf("indexes: %v", got)
	}
	works("with both built at the next start")
	var ok string
	if err = s.db.QueryRowContext(ctx, `PRAGMA integrity_check`).Scan(&ok); err != nil || ok != "ok" {
		t.Fatalf("integrity_check: %q %v", ok, err)
	}
}

// MembersAmong says its error (a cancelled call) instead of counting none, as Membership does.
func TestMembersAmong(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	room(t, s, "!g", "l1", "G", false)
	for user, membership := range map[string]string{"@me:x": "join", "@ghost:x": "invite", "@left:x": "leave"} {
		if err := s.SetMember(ctx, "!g", user, membership, "", ""); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		a, b string
		want int
	}{{"@me:x", "@ghost:x", 2}, {"@me:x", "@left:x", 1}, {"@left:x", "@nobody:x", 0}, {"@me:x", "@me:x", 1}} {
		if n, err := s.MembersAmong(ctx, "!g", c.a, c.b); err != nil || n != c.want {
			t.Fatalf("MembersAmong(%s, %s) = %d, %v; want %d", c.a, c.b, n, err, c.want)
		}
	}
	if n, err := s.MembersAmong(ctx, "!other", "@me:x", "@ghost:x"); err != nil || n != 0 {
		t.Fatalf("another room: %d, %v", n, err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := s.MembersAmong(cancelled, "!g", "@me:x", "@ghost:x"); err == nil {
		t.Fatal("a cancelled call counted, with no error")
	}
}

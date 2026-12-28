package store

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
)

// Task #602 (P46): a message that comes after the owner looked is newer than what they saw, whatever the clocks say.
// "Looked" is the chat's lastActivity at that moment, which is what a read mark holds.
func TestALiveMessageMovesTheChatForward(t *testing.T) {
	const now = 1_700_000_000_000
	ctx := context.Background()
	for _, c := range []struct {
		name     string
		seen, ts int64 // the message the owner saw, and the one that comes then
	}{
		{"later", now - 9000, now},
		{"in the same millisecond", now, now},
		{"stamped before it", now, now - 60_000},
		{"after one from a clock that runs fast", now + 3_600_000, now},
	} {
		s := open(t)
		s.SetClock(func() time.Time { return time.UnixMilli(now) })
		room(t, s, "!r", "l1", "R", true)
		msg(t, s, "!r", "$seen", c.seen, "hi", false)
		r, _ := s.GetRoom(ctx, "!r")
		if r.LastActivityMS > now {
			t.Errorf("%s: a message from the future: %d", c.name, r.LastActivityMS-now)
		}
		upTo := r.LastActivityMS
		_ = s.MarkRead(ctx, "!r", 1<<62, false)
		msg(t, s, "!r", "$new", c.ts, "there", false)
		if r, _ = s.GetRoom(ctx, "!r"); r.LastActivityMS <= upTo {
			t.Errorf("%s: lastActivity %d is not after the mark %d", c.name, r.LastActivityMS, upTo)
		}
		// History says when things were: it moves nothing back or past its own time.
		at := r.LastActivityMS
		if _, err := s.InsertEvents(ctx, []*Event{{ID: "$old", RoomID: "!r", Sender: "@a:x", TSMS: now - 90_000, Type: "TEXT", Text: "old"}}, false, true); err != nil {
			t.Fatal(err)
		}
		if r, _ = s.GetRoom(ctx, "!r"); r.LastActivityMS != at {
			t.Errorf("%s: history moved lastActivity by %d", c.name, r.LastActivityMS-at)
		}
	}
}

// A line of the chat itself is shown, and is never something new to read.
func TestALineOfTheChatIsNotUnread(t *testing.T) {
	s, ctx := open(t), context.Background()
	room(t, s, "!r", "l1", "R", true)
	line := func(id string, ts int64, mine bool) {
		t.Helper()
		if ok, err := s.InsertEvent(ctx, &Event{ID: id, RoomID: "!r", Sender: "@a:x", TSMS: ts, Type: Notice, IsSender: mine}); err != nil || !ok {
			t.Fatal(ok, err)
		}
	}
	line("$first", 1000, false)
	r, _ := s.GetRoom(ctx, "!r")
	if r.Unread != 0 || r.LastActivityMS != 1000 {
		t.Fatalf("a chat with one line: unread %d, last activity %d", r.Unread, r.LastActivityMS)
	}
	msg(t, s, "!r", "$m", 2000, "hi", false)
	line("$call", 3000, false)
	line("$timer", 4000, true) // the owner's own does not read what is above it
	if r, _ = s.GetRoom(ctx, "!r"); r.Unread != 1 || r.LastActivityMS != 2000 {
		t.Fatalf("unread %d, last activity %d, want 1 and 2000", r.Unread, r.LastActivityMS)
	}
	if err := s.KeepNewestUnread(ctx, "!r", 1); err != nil {
		t.Fatal(err)
	}
	if r, _ = s.GetRoom(ctx, "!r"); r.Unread != 1 {
		t.Fatalf("the network says one is unread, and the lines are not it: %d", r.Unread)
	}
	if evts, _, _ := s.ListEvents(ctx, "!r", nil, false, 10, false); len(evts) != 4 {
		t.Fatalf("%d shown, want all 4", len(evts))
	}
}

// P66: mute, archive and pin follow the network's word when it changes. Said again it changes nothing, so the owner's
// own archive or pin in Hachi stays.
func TestTheNetworksWordCountsWhenItChanges(t *testing.T) {
	ctx := context.Background()
	for _, field := range []string{"archived", "pinned", "muted_until_ms"} {
		s := open(t)
		room(t, s, "!new", "l1", "New", true)
		room(t, s, "!old", "l1", "Old", true)
		// A room from before the last word was kept.
		if _, err := s.db.Exec(`UPDATE inbox_state SET net_archived = NULL, net_pinned = NULL, net_muted_until_ms = NULL WHERE room_id = '!old'`); err != nil {
			t.Fatal(err)
		}
		get := func(id string) (v int64) {
			if err := s.db.QueryRow("SELECT "+field+" FROM inbox_state WHERE room_id = ?", id).Scan(&v); err != nil {
				t.Fatal(err)
			}
			return v
		}
		for i, step := range []struct {
			room    string
			network bool
			value   int64
			want    int64
		}{
			{"!new", true, 1, 1},  // so when the chat is made
			{"!new", false, 0, 0}, // the owner here
			{"!new", true, 1, 0},  // the same word at the next sync
			{"!new", true, 0, 0},
			{"!new", true, 1, 1}, // changed on the phone
			{"!new", true, 0, 0}, // and back
			{"!old", true, 1, 0}, // the first word is only noted
			{"!old", true, 0, 0},
			{"!old", true, 1, 1},
		} {
			set := s.SetInboxFromNetwork
			if !step.network {
				set = func(ctx context.Context, id, field string, v any) error { return s.SetInbox(ctx, id, field, v, false) }
			}
			if err := set(ctx, step.room, field, step.value); err != nil {
				t.Fatal(err)
			}
			if got := get(step.room); got != step.want {
				t.Fatalf("%s, step %d %+v: %d", field, i, step, got)
			}
		}
	}
}

// P68: a blank name is no name, and never takes the place of a known one.
func TestABlankNameIsNoName(t *testing.T) {
	s, ctx := open(t), context.Background()
	room(t, s, "!r", "l1", "R", true)
	for _, name := range []string{"Ana Souza", "", " ", "\u00a0"} {
		if err := s.UpdatePerson(ctx, "@a:x", PersonUpdate{Name: &name}); err != nil {
			t.Fatal(err)
		}
		if err := s.SetMember(ctx, "!r", "@a:x", "join", name, ""); err != nil {
			t.Fatal(err)
		}
		if p := s.Person(ctx, "@a:x"); p.Name != "Ana Souza" {
			t.Fatalf("after %q: %q", name, p.Name)
		}
		if ms, _, _ := s.Members(ctx, "!r", -1); len(ms) != 1 || ms[0].Name != "Ana Souza" {
			t.Fatalf("after %q: %+v", name, ms)
		}
	}
}

// P50: a chat that turns out to be a space is gone from the lists, and the clients that have it hear so.
func TestARoomThatIsASpaceIsNoChat(t *testing.T) {
	s, ctx := open(t), context.Background()
	room(t, s, "!r", "l1", "Community", false)
	var heard []string
	s.SetNotifier(func(c Change) { heard = append(heard, fmt.Sprint(c.Kind == ChatDeleted, c.ChatID)) })
	for range 2 {
		if err := s.SetRoomField(ctx, "!r", "is_space", true); err != nil {
			t.Fatal(err)
		}
	}
	if got := strings.Join(heard, ","); got != "true!r" {
		t.Fatalf("heard %q", got)
	}
	if rooms, _, _ := s.ListRooms(ctx, RoomQuery{}); len(rooms) != 0 {
		t.Fatalf("listed: %v", rooms)
	}
}

// The unread indexes of version 5 (without the type) are made again at the next start.
func TestOlderUnreadIndexesAreMadeAgain(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{`DROP INDEX events_unread`, `CREATE INDEX events_unread ON events (room_id, sort_key, is_sender, hidden, deleted) WHERE is_sender = 0 AND hidden = 0 AND deleted = 0`} {
		if _, err = s.db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	_ = s.Close()
	for range 2 {
		if s, err = Open(dir); err != nil {
			t.Fatal(err)
		}
		var sql string
		if err = s.db.QueryRow(`SELECT sql FROM sqlite_master WHERE name = 'events_unread'`).Scan(&sql); err != nil || !strings.Contains(sql, "NOTICE") {
			t.Fatalf("%q %v", sql, err)
		}
		_ = s.Close()
	}
}

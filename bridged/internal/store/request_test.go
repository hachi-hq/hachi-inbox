package store

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"testing"
)

// Task #371: a store.db made before rooms had message_request gets the column at its next start, its rooms are no
// requests, and a change to it is a chat change (chat.upserted) as any other field's; the same value again is none.
func TestMessageRequestColumnAddedInPlace(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	old, err := sql.Open("sqlite", "file:"+filepath.Join(dir, "store.db"))
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		// rooms and inbox_state as schema version 3 made them.
		`CREATE TABLE rooms (room_id TEXT PRIMARY KEY, bridge_id TEXT NOT NULL, portal_id TEXT NOT NULL DEFAULT '',
			receiver TEXT NOT NULL DEFAULT '', name TEXT NOT NULL DEFAULT '', topic TEXT NOT NULL DEFAULT '',
			avatar TEXT NOT NULL DEFAULT '', is_dm INTEGER NOT NULL DEFAULT 0, other_user TEXT NOT NULL DEFAULT '',
			is_space INTEGER NOT NULL DEFAULT 0, read_only INTEGER NOT NULL DEFAULT 0, power_levels TEXT NOT NULL DEFAULT '',
			created_ms INTEGER NOT NULL, last_activity_ms INTEGER NOT NULL)`,
		`CREATE TABLE inbox_state (room_id TEXT PRIMARY KEY REFERENCES rooms (room_id) ON DELETE CASCADE,
			archived INTEGER NOT NULL DEFAULT 0, marked_unread INTEGER NOT NULL DEFAULT 0, low_priority INTEGER NOT NULL DEFAULT 0,
			pinned INTEGER NOT NULL DEFAULT 0, muted_until_ms INTEGER NOT NULL DEFAULT 0, draft TEXT NOT NULL DEFAULT '',
			last_read_sort INTEGER NOT NULL DEFAULT 0)`,
		`INSERT INTO rooms (room_id, bridge_id, portal_id, receiver, name, is_dm, created_ms, last_activity_ms)
			VALUES ('!old', 'local-twitter', 'p1', 'l1', 'Dan Reyes', 1, 1000, 2000)`,
		`INSERT INTO inbox_state (room_id) VALUES ('!old')`,
	} {
		if _, err = old.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	_ = old.Close()

	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	r, err := s.GetRoom(ctx, "!old")
	if err != nil {
		t.Fatal(err)
	}
	if r.MessageRequest || r.Name != "Dan Reyes" {
		t.Fatalf("old room: request %v name %q", r.MessageRequest, r.Name)
	}
	if v := s.Meta(ctx, "schema_version"); v != fmt.Sprint(schemaVersion) {
		t.Fatalf("schema_version %q", v)
	}

	var changes []Change
	s.SetNotifier(func(c Change) { changes = append(changes, c) })
	set := func(v bool) {
		t.Helper()
		if err := s.SetRoomField(ctx, "!old", "message_request", v); err != nil {
			t.Fatal(err)
		}
	}
	set(true)
	if r, _ = s.GetRoom(ctx, "!old"); !r.MessageRequest {
		t.Fatal("not a request after setting it")
	}
	set(true)
	set(false)
	if r, _ = s.GetRoom(ctx, "!old"); r.MessageRequest {
		t.Fatal("still a request after it was accepted")
	}
	if len(changes) != 2 || changes[0].Kind != ChatUpserted || changes[1].Kind != ChatUpserted || changes[1].ChatID != "!old" {
		t.Fatalf("changes %+v, want two chat changes (set, accepted), none for the same value", changes)
	}

	// Opened again: the column is not added twice.
	_ = s.Close()
	if s, err = Open(dir); err != nil {
		t.Fatalf("second open: %v", err)
	}
	defer s.Close()
	if rooms, _, err := s.ListRooms(ctx, RoomQuery{}); err != nil || len(rooms) != 1 || rooms[0].MessageRequest {
		t.Fatalf("listed after a second open: %v %v", rooms, err)
	}
}

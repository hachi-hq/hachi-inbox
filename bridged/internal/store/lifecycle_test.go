package store

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Creating a room is not activity: a first sync makes every portal before backfilling it, so the
// list must order chats by their newest message, not by when their room was made.
func TestRoomActivityIsItsNewestMessage(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	now := time.Now()
	for _, r := range []string{"!recent", "!old", "!empty"} {
		if _, err := s.CreateRoom(ctx, Room{ID: r, BridgeID: "local-fakenet", PortalID: r, Receiver: "l1", Name: r}); err != nil {
			t.Fatal(err)
		}
	}
	yesterday, twoYears := now.Add(-24*time.Hour).UnixMilli(), now.Add(-2*365*24*time.Hour).UnixMilli()
	if _, err := s.InsertEvents(ctx, []*Event{{ID: "$y", RoomID: "!recent", Sender: "@a:x", TSMS: yesterday, Type: "TEXT", Text: "y"}}, true, true); err != nil {
		t.Fatal(err)
	}
	if _, err := s.InsertEvents(ctx, []*Event{{ID: "$o", RoomID: "!old", Sender: "@a:x", TSMS: twoYears, Type: "TEXT", Text: "o"}}, true, true); err != nil {
		t.Fatal(err)
	}
	rooms, _, err := s.ListRooms(ctx, RoomQuery{})
	if err != nil {
		t.Fatal(err)
	}
	want := []struct {
		id string
		at int64
	}{{"!recent", yesterday}, {"!old", twoYears}, {"!empty", 0}}
	if len(rooms) != len(want) {
		t.Fatalf("rooms: %d", len(rooms))
	}
	for i, w := range want {
		if rooms[i].ID != w.id || rooms[i].LastActivityMS != w.at {
			t.Fatalf("rooms[%d] = %s at %d, want %s at %d", i, rooms[i].ID, rooms[i].LastActivityMS, w.id, w.at)
		}
	}
	if rooms[2].CreatedMS == 0 {
		t.Fatal("created_ms not set")
	}
}

func writeMedia(t *testing.T, s *Store, mxc, roomID string) string {
	t.Helper()
	path := filepath.Join(s.MediaDir(), filepath.Base(mxc))
	if err := os.WriteFile(path, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := s.PutMedia(context.Background(), Media{MXC: mxc, Path: path, Mime: "image/png", Size: 6, RoomID: roomID}); err != nil {
		t.Fatal(err)
	}
	return path
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// A deleted chat (a removed account) takes its files and its replayable events with it.
func TestDeleteRoomTakesMediaAndLog(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	room(t, s, "!gone", "l1", "Gone", true)
	room(t, s, "!kept", "l2", "Kept", true)
	gone := writeMedia(t, s, "mxc://hachi.local/m1", "!gone")
	kept := writeMedia(t, s, "mxc://hachi.local/m2", "!kept")
	avatar := writeMedia(t, s, "mxc://hachi.local/m3", "")
	for _, c := range []string{"!gone", "!kept"} {
		if _, err := s.AppendLog(ctx, time.Now().UnixMilli(), "message.upserted", c, `{"text":"secret"}`); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.DeleteRoom(ctx, "!gone"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetMedia(ctx, "mxc://hachi.local/m1"); err != ErrNotFound || exists(gone) {
		t.Fatalf("media of the deleted chat: %v, file %v", err, exists(gone))
	}
	if _, err := s.GetMedia(ctx, "mxc://hachi.local/m2"); err != nil || !exists(kept) || !exists(avatar) {
		t.Fatal("other media went too")
	}
	log, _ := s.LogSince(ctx, 0, 10)
	if len(log) != 1 || log[0].ChatID != "!kept" {
		t.Fatalf("log after delete: %+v", log)
	}
}

func TestCollectMedia(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	room(t, s, "!r", "l1", "R", true)
	unsent := writeMedia(t, s, "mxc://hachi.local/unsent", "")
	sent := writeMedia(t, s, "mxc://hachi.local/sent", "")
	fresh := writeMedia(t, s, "mxc://hachi.local/fresh", "")
	inRoom := writeMedia(t, s, "mxc://hachi.local/inroom", "!r")
	avatar := writeMedia(t, s, "mxc://hachi.local/avatar", "")
	stray := writeMedia(t, s, "mxc://hachi.local/stray", "!vanished")
	orphan := filepath.Join(s.MediaDir(), "nomediarow")
	if err := os.WriteFile(orphan, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	s.SetClock(func() time.Time { return start })
	for _, u := range []Upload{{ID: "u1", MXC: "mxc://hachi.local/unsent"}, {ID: "u2", MXC: "mxc://hachi.local/sent"}} {
		if err := s.PutUpload(ctx, u); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.AttachMedia(ctx, "mxc://hachi.local/sent", "!r"); err != nil {
		t.Fatal(err)
	}
	s.SetClock(func() time.Time { return start.Add(UploadTTL - time.Hour) })
	if err := s.PutUpload(ctx, Upload{ID: "u3", MXC: "mxc://hachi.local/fresh"}); err != nil {
		t.Fatal(err)
	}
	s.SetClock(func() time.Time { return start.Add(UploadTTL + time.Minute) })
	n, err := s.CollectMedia(ctx)
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name, path string
		kept       bool
	}{
		{"upload never sent", unsent, false},
		{"upload sent in a chat", sent, true},
		{"upload still young", fresh, true},
		{"media of a chat", inRoom, true},
		{"avatar", avatar, true},
		{"media of a chat that is gone", stray, false},
		{"file with no row", orphan, false},
	}
	for _, c := range cases {
		if exists(c.path) != c.kept {
			t.Errorf("%s: kept %v, want %v", c.name, exists(c.path), c.kept)
		}
	}
	if n != 3 {
		t.Errorf("removed %d files, want 3", n)
	}
	if _, err := s.GetUpload(ctx, "u1"); err != ErrNotFound {
		t.Errorf("old upload row: %v", err)
	}
	if _, err := s.GetUpload(ctx, "u3"); err != nil {
		t.Errorf("young upload row: %v", err)
	}
}

func TestAccountFirstSeenIsKept(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	t0 := time.UnixMilli(1_000_000)
	s.SetClock(func() time.Time { return t0 })
	_ = s.SetAccountState(ctx, AccountState{BridgeID: "b", LoginID: "l", State: "CONNECTING"})
	s.SetClock(func() time.Time { return t0.Add(time.Minute) })
	_ = s.SetAccountState(ctx, AccountState{BridgeID: "b", LoginID: "l", State: "UNKNOWN_ERROR"})
	a := s.GetAccountState(ctx, "b", "l")
	if a.FirstSeenMS != t0.UnixMilli() || a.UpdatedMS != t0.Add(time.Minute).UnixMilli() || a.State != "UNKNOWN_ERROR" {
		t.Fatalf("account state: %+v", a)
	}
}

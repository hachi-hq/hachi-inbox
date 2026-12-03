package store

import (
	"context"
	"fmt"
	"reflect"
	"testing"
)

func TestReceiptsMoveForwardAndAnnounceOwnMessages(t *testing.T) {
	ctx := context.Background()
	s := open(t)
	room(t, s, "!r", "u", "R", true)
	var changes []Change
	s.SetNotifier(func(c Change) {
		if c.Kind == MessageUpserted {
			changes = append(changes, c)
		}
	})
	a := msg(t, s, "!r", "$a", 1000, "mine 1", true)
	b := msg(t, s, "!r", "$b", 2000, "theirs", false)
	c := msg(t, s, "!r", "$c", 3000, "mine 2", true)
	changes = nil

	moved, err := s.SetReceipt(ctx, "!r", "@bob", b.SortKey, 2500)
	if err != nil || !moved {
		t.Fatalf("first receipt: %v %v", moved, err)
	}
	if len(changes) != 1 || !reflect.DeepEqual(changes[0].MessageIDs, []string{"$a"}) {
		t.Fatalf("announced %+v, want $a", changes)
	}
	// Back or level: ignored, nothing announced.
	changes = nil
	for _, key := range []int64{a.SortKey, b.SortKey} {
		if moved, err = s.SetReceipt(ctx, "!r", "@bob", key, 9999); err != nil || moved {
			t.Fatalf("receipt at %d moved: %v %v", key, moved, err)
		}
	}
	if len(changes) != 0 {
		t.Fatalf("announced %+v", changes)
	}
	if moved, _ = s.SetReceipt(ctx, "!r", "@bob", c.SortKey, 3500); !moved || len(changes) != 1 || !reflect.DeepEqual(changes[0].MessageIDs, []string{"$c"}) {
		t.Fatalf("forward: %v %+v", moved, changes)
	}
	got, err := s.Receipts(ctx, "!r", 0)
	if err != nil || !reflect.DeepEqual(got, []Receipt{{UserID: "@bob", SortKey: c.SortKey, TSMS: 3500}}) {
		t.Fatalf("receipts: %+v %v", got, err)
	}
	if got, _ = s.Receipts(ctx, "!r", c.SortKey+1); len(got) != 0 {
		t.Fatalf("receipts past the newest: %+v", got)
	}

	// Unknown rooms and empty targets are ignored.
	if moved, err = s.SetReceipt(ctx, "!nope", "@bob", c.SortKey, 1); err != nil || moved {
		t.Fatalf("unknown room: %v %v", moved, err)
	}
	if moved, err = s.SetReceipt(ctx, "!r", "@carol", 0, 1); err != nil || moved {
		t.Fatalf("no target: %v %v", moved, err)
	}

	if err = s.DeleteRoom(ctx, "!r"); err != nil {
		t.Fatal(err)
	}
	var n int
	_ = s.DB().QueryRow(`SELECT COUNT(*) FROM receipts`).Scan(&n)
	if n != 0 {
		t.Fatalf("%d receipts left after the room went", n)
	}
}

func TestReceiptAnnouncesNewestOwnMessagesOnly(t *testing.T) {
	ctx := context.Background()
	s := open(t)
	room(t, s, "!r", "u", "R", false)
	var last *Event
	for i := 0; i < MaxReceiptAnnounce+20; i++ {
		last = msg(t, s, "!r", fmt.Sprintf("$m%03d", i), int64(1000+i), "x", i%2 == 0 || i >= 20)
	}
	var changes []Change
	s.SetNotifier(func(c Change) { changes = append(changes, c) })
	if _, err := s.SetReceipt(ctx, "!r", "@bob", last.SortKey, 0); err != nil {
		t.Fatal(err)
	}
	if len(changes) != 1 {
		t.Fatalf("changes: %+v", changes)
	}
	ids := changes[0].MessageIDs
	if len(ids) != MaxReceiptAnnounce || ids[0] != "$m020" || ids[len(ids)-1] != fmt.Sprintf("$m%03d", MaxReceiptAnnounce+19) {
		t.Fatalf("announced %d: %v ... %v", len(ids), ids[0], ids[len(ids)-1])
	}
}

func TestReceiptsTableAddedToAnOlderStore(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	// A store.db from before receipts.
	for _, q := range []string{`DROP TABLE receipts`, `UPDATE meta SET value = '1' WHERE key = 'schema_version'`} {
		if _, err = s.DB().Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	_ = s.Close()
	if s, err = Open(dir); err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if v := s.Meta(context.Background(), "schema_version"); v != fmt.Sprint(schemaVersion) {
		t.Fatalf("schema_version %q", v)
	}
	room(t, s, "!r", "u", "R", true)
	e := msg(t, s, "!r", "$a", 1000, "mine", true)
	if moved, err := s.SetReceipt(context.Background(), "!r", "@bob", e.SortKey, 1); err != nil || !moved {
		t.Fatalf("receipt after upgrade: %v %v", moved, err)
	}
}

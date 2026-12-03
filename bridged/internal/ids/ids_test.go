package ids

import (
	"strings"
	"testing"
)

func TestSortKey(t *testing.T) {
	cases := []struct {
		ts, counter int64
		want        string
	}{
		{0, 0, "0"},
		{1, 0, "4096"},
		{1, 1, "4097"},
		{1762905600000, 0, "7220861337600000"},
		{1762905600000, 4095, "7220861337604095"},
		// The counter never spills into the timestamp.
		{1762905600000, 4096, "7220861337600000"},
	}
	for _, c := range cases {
		got := FormatSortKey(SortKey(c.ts, c.counter))
		if got != c.want {
			t.Errorf("SortKey(%d, %d) = %s, want %s", c.ts, c.counter, got, c.want)
		}
		if SortKeyTS(SortKey(c.ts, c.counter)) != c.ts {
			t.Errorf("SortKeyTS(SortKey(%d)) lost the timestamp", c.ts)
		}
	}
}

func TestDeterministicIDs(t *testing.T) {
	a := Room("local-whatsapp", "15551234567@s.whatsapp.net", "15550000000")
	if a != Room("local-whatsapp", "15551234567@s.whatsapp.net", "15550000000") {
		t.Fatal("room IDs are not stable")
	}
	if !strings.HasPrefix(a, "!") || !strings.HasSuffix(a, ":"+ServerName) {
		t.Fatalf("room ID shape: %s", a)
	}
	distinct := []string{
		a,
		Room("local-instagram", "15551234567@s.whatsapp.net", "15550000000"),
		Room("local-whatsapp", "15551234567@s.whatsapp.net", "15550000001"),
		Room("local-whatsapp", "x", ""),
	}
	seen := map[string]bool{}
	for _, id := range distinct {
		if seen[id] {
			t.Fatalf("collision: %s", id)
		}
		seen[id] = true
	}
	if Event(a, "m1", "") == Event(a, "m1", "1") || Event(a, "m1", "") != Event(a, "m1", "") {
		t.Fatal("event IDs must depend on the part and be stable")
	}
	if Reaction(a, "m1", "", "u", "👍") == Reaction(a, "m1", "", "u", "❤️") {
		t.Fatal("reaction IDs must depend on the key")
	}
}

func TestSplitAccount(t *testing.T) {
	bridges := []string{"local-whatsapp", "local-whatsapp-business"}
	cases := []struct {
		in, bridge, login string
		ok                bool
	}{
		{"local-whatsapp_15550000000", "local-whatsapp", "15550000000", true},
		{"local-whatsapp_a_b", "local-whatsapp", "a_b", true},
		{"local-whatsapp_", "", "", false},
		{"local-telegram_1", "", "", false},
		{"matrix", "", "", false},
	}
	for _, c := range cases {
		b, l, ok := SplitAccount(c.in, bridges)
		if b != c.bridge || l != c.login || ok != c.ok {
			t.Errorf("SplitAccount(%q) = %q %q %v", c.in, b, l, ok)
		}
		if ok && Account(b, l) != c.in {
			t.Errorf("Account does not undo SplitAccount for %q", c.in)
		}
	}
}

package localmatrix

import (
	"strings"
	"testing"

	"maunium.net/go/mautrix/bridgev2/database"
)

// A backfilled reaction whose part is not in its batch comes with no target (2026-11-23, Instagram on dev): an ID of its
// own, not a nil pointer that fails the whole batch. With a target the ID is the same each time.
func TestReactionEventIDWithoutTarget(t *testing.T) {
	m := &Matrix{}
	a := m.GenerateReactionEventID("!room", nil, "u1", "👍")
	b := m.GenerateReactionEventID("!room", nil, "u1", "👍")
	if !strings.HasPrefix(string(a), "$") || a == b {
		t.Fatalf("without a target: %q and %q", a, b)
	}
	msg := &database.Message{ID: "m1", PartID: "p1"}
	if x, y := m.GenerateReactionEventID("!room", msg, "u1", "👍"), m.GenerateReactionEventID("!room", msg, "u1", "👍"); x != y || x == a {
		t.Fatalf("with a target: %q and %q", x, y)
	}
}

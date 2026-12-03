package localmatrix

import (
	"context"
	"errors"
	"strings"
	"testing"

	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/id"
)

// A reference this bridge makes is signed and read back; one with a wrong MAC, another network's, or an
// unsigned one not recorded from before signing is refused. With direct media off (a rollback) none is made
// but those already made are still read.
func TestDirectReferences(t *testing.T) {
	ctx := context.Background()
	m := New("local-fakenet", "fakenet", nil, t.TempDir(), Hooks{})
	m.Key = []byte(strings.Repeat("k", 32))
	recorded := DirectPrefix + "fakenet.b2xk"
	m.Unsigned = func(_ context.Context, uri string) bool { return uri == recorded }
	m.direct = true
	uri, err := m.GenerateContentURI(ctx, []byte("media-1"))
	if err != nil {
		t.Fatal(err)
	}
	if parts := strings.Split(strings.TrimPrefix(string(uri), DirectPrefix), "."); len(parts) != 3 || parts[0] != "fakenet" {
		t.Fatalf("not signed: %s", uri)
	}
	if got, err := m.ParseContentURI(ctx, uri); err != nil || string(got) != "media-1" {
		t.Fatalf("read back: %q %v", got, err)
	}
	other := New("local-other", "other", nil, t.TempDir(), Hooks{})
	other.Key = m.Key
	bad := []string{
		string(uri[:len(uri)-2]) + "AA",                                   // a wrong MAC
		strings.Replace(string(uri), ".bWVk", ".eWVk", 1),                 // another ID under the same MAC
		DirectPrefix + "fakenet.aHR0cHM6Ly9ldmlsLmV4YW1wbGUv",             // unsigned, never recorded
		DirectPrefix + "fakenet." + strings.Repeat("A", 8) + "." + "AAAA", // made up
	}
	for _, b := range bad {
		if _, err := m.ParseContentURI(ctx, id.ContentURIString(b)); !errors.Is(err, ErrBadReference) {
			t.Fatalf("%s taken: %v", b, err)
		}
	}
	if _, err := other.ParseContentURI(ctx, uri); !errors.Is(err, ErrBadReference) {
		t.Fatalf("another bridge read it: %v", err)
	}
	if got, err := m.ParseContentURI(ctx, id.ContentURIString(recorded)); err != nil || string(got) != "old" {
		t.Fatalf("a recorded unsigned one: %q %v", got, err)
	}
	m.direct = false
	if _, err := m.GenerateContentURI(ctx, []byte("media-2")); !errors.Is(err, bridgev2.ErrDirectMediaNotEnabled) {
		t.Fatalf("made with direct media off: %v", err)
	}
	if got, err := m.ParseContentURI(ctx, uri); err != nil || string(got) != "media-1" {
		t.Fatalf("read with direct media off: %q %v", got, err)
	}
}

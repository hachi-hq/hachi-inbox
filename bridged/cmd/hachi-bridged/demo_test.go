package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/rs/zerolog"

	"github.com/hachi-hq/hachi-inbox/bridged/internal/demo"
)

// The Demo chat app is on only for an inbox whose own data directory holds its marker file: never by
// --networks, never for another inbox.
func TestTheDemoChatAppOnlyWithItsMarkerFile(t *testing.T) {
	if _, err := parseNetworks("whatsapp,demo"); err == nil {
		t.Fatal("--networks took demo")
	}
	base, err := parseNetworks("whatsapp,instagram")
	if err != nil {
		t.Fatal(err)
	}
	names := func(dir string) []string {
		var out []string
		for _, n := range withDemo(dir, base, zerolog.Nop()) {
			out = append(out, n.Name)
		}
		return out
	}
	plain := t.TempDir()
	marked := t.TempDir()
	if err := os.WriteFile(filepath.Join(marked, demo.MarkerFile), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := names(plain); len(got) != 2 || got[0] != "whatsapp" || got[1] != "instagram" {
		t.Fatalf("an inbox without the marker: %v", got)
	}
	if got := names(marked); len(got) != 3 || got[2] != demo.Name {
		t.Fatalf("the inbox with the marker: %v", got)
	}
	if got := names(plain); len(got) != 2 {
		t.Fatalf("another inbox after the marked one: %v", got)
	}
}

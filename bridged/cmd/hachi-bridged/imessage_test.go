package main

import (
	"path/filepath"
	"runtime"
	"testing"

	"github.com/rs/zerolog"

	"github.com/hachi-hq/hachi-inbox/bridged/internal/bridges"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/networks/imessage"
)

// iMessage runs where Messages is; anywhere else it is left out and the other networks run.
func TestIMessageOnlyWhereMessagesIs(t *testing.T) {
	names := func(list []bridges.Network) (out []string) {
		for _, n := range list {
			out = append(out, n.Name)
		}
		return
	}
	pick := func() []bridges.Network {
		list, err := parseNetworks("whatsapp,imessage,twitter")
		if err != nil {
			t.Fatal(err)
		}
		return withIMessage(t.TempDir(), list, zerolog.Nop())
	}
	if runtime.GOOS != "darwin" {
		if got := names(pick()); len(got) != 2 || got[0] != "whatsapp" || got[1] != "twitter" {
			t.Fatalf("without Messages: %v", got)
		}
	}
	t.Setenv(imessage.DatabaseEnv, filepath.Join(t.TempDir(), "chat.db"))
	if got := names(pick()); len(got) != 3 || got[1] != imessage.Name {
		t.Fatalf("with Messages: %v", got)
	}
}

package testlog

import (
	"testing"

	"github.com/rs/zerolog"
)

func TestALineAfterTheEndIsDropped(t *testing.T) {
	var log zerolog.Logger
	t.Run("short", func(t *testing.T) {
		log = New(t, zerolog.WarnLevel)
		log.Warn().Msg("shown")
	})
	log.Error().Msg("after the end") // zerolog.NewTestWriter alone panics here
}

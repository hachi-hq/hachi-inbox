package lightspeed

import (
	"bytes"
	"strings"
	"testing"

	"github.com/rs/zerolog"
	badGlobalLog "github.com/rs/zerolog/log"
)

// What Meta sends and the decoder does not know is said in the log without its words: they can be a name or a message.
func TestUnknownDataIsLoggedWithoutItsWords(t *testing.T) {
	const secret = "Ann says hello"
	call := func(args ...any) []any { return append([]any{float64(CALL_STORED_PROCEDURE), "row"}, args...) }
	for name, step := range map[string][]any{
		"a new field":            call([]any{float64(I64_FROM_STRING), "1"}, secret),
		"a new field, a list":    call([]any{float64(I64_FROM_STRING), "1"}, []any{float64(NATIVE_OP_ARRAY_APPEND), []any{float64(NATIVE_OP_ARRAY_CREATE)}, secret}),
		"a new field, a map":     call([]any{float64(I64_FROM_STRING), "1"}, []any{float64(NATIVE_OP_MAP_CREATE)}, secret),
		"a new field, a blob":    call([]any{float64(I64_FROM_STRING), "1"}, []any{float64(TO_BLOB), "QW5uIHNheXMgaGVsbG8="}),
		"a word for a number":    {float64(I64_FROM_STRING), secret},
		"no blob":                {float64(TO_BLOB), secret},
		"a block that is none":   {float64(BLOCK), secret},
		"a step that is unknown": {float64(9999), secret, []any{secret}},
		"a native operation":     {float64(CALL_NATIVE_OPERATION), []any{float64(1), secret}},
	} {
		t.Run(name, func(t *testing.T) {
			var out bytes.Buffer
			before := badGlobalLog.Logger
			badGlobalLog.Logger = zerolog.New(&out).Level(zerolog.DebugLevel)
			defer func() { badGlobalLog.Logger = before }()
			type row struct {
				ID int64 `index:"0"`
			}
			table := &struct{ Rows []*row }{}
			NewLightSpeedDecoder(DependencyMap{"row": "Rows"}, table).Decode(step)
			line := out.String()
			if line == "" {
				t.Fatal("no line in the log")
			}
			if strings.Contains(line, "Ann") || strings.Contains(line, "QW5u") {
				t.Errorf("the log has the words: %s", line)
			}
		})
	}
}

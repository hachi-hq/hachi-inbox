package connector

import (
	"errors"
	"testing"

	"go.mau.fi/mautrix-meta/pkg/messagix/table"
)

// Hachi test (bridged/third_party/README.md, task #602): a reaction that Facebook refused is not one that was given.
func TestHachiARefusedTask(t *testing.T) {
	for name, c := range map[string]struct {
		resp    *table.LSTable
		refused bool
	}{
		"nothing":   {nil, false},
		"empty":     {&table.LSTable{}, false},
		"confirmed": {&table.LSTable{LSReplaceOptimisticReaction: []*table.LSReplaceOptimisticReaction{{}}}, false},
		"done":      {&table.LSTable{LSMailboxTaskCompletionApiOnTaskCompletion: []*table.LSMailboxTaskCompletionApiOnTaskCompletion{{Success: true}}}, false},
		"there":     {&table.LSTable{LSReplaceOptimisticReaction: []*table.LSReplaceOptimisticReaction{{}}, LSMailboxTaskCompletionApiOnTaskCompletion: []*table.LSMailboxTaskCompletionApiOnTaskCompletion{{}}}, false},
		"failed":    {&table.LSTable{LSHandleFailedTask: []*table.LSHandleFailedTask{{Message: "no"}}}, true},
		"error":     {&table.LSTable{LSIssueNewError: []*table.LSIssueNewError{{ErrorMessage: "no"}}}, true},
		"not done":  {&table.LSTable{LSMailboxTaskCompletionApiOnTaskCompletion: []*table.LSMailboxTaskCompletionApiOnTaskCompletion{{}}}, true},
	} {
		if err := refusedTask(c.resp); errors.Is(err, ErrServerRejectedMessage) != c.refused {
			t.Errorf("%s: %v", name, err)
		}
	}
}

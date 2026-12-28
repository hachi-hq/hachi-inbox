package payload

import (
	"fmt"
	"sync"

	"github.com/apache/thrift/lib/go/thrift"
)

// Hachi (task #602): what X sends that no struct here names, so that the first real one can be looked for. Never a value.
var newFields struct {
	sync.Mutex
	seen map[string]bool
	news []string
}

const maxNewFields = 200

func sawNewField(structName string, field int16, fieldType thrift.TType) {
	name := fmt.Sprintf("%s.%d:%s", structName, field, fieldType)
	newFields.Lock()
	defer newFields.Unlock()
	if !newFields.seen[name] && len(newFields.seen) < maxNewFields { // the fields of a secret message are its sender's, any number
		if newFields.seen == nil {
			newFields.seen = map[string]bool{}
		}
		newFields.seen[name] = true
		newFields.news = append(newFields.news, name)
	}
}

// NewFields gives each field without a name once: struct, number and type.
func NewFields() (names []string) {
	newFields.Lock()
	defer newFields.Unlock()
	names, newFields.news = newFields.news, nil
	return names
}

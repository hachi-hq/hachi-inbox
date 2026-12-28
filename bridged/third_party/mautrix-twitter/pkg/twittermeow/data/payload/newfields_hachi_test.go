package payload

import (
	"testing"

	"github.com/apache/thrift/lib/go/thrift"
)

// The fields of a secret message are its sender's: any number of them.
func TestHachiNewFieldsHaveAnEnd(t *testing.T) {
	for field := range int16(5000) {
		sawNewField("MessageContents", field, thrift.STRING)
	}
	if n := len(NewFields()); n != maxNewFields {
		t.Fatalf("%d names", n)
	}
}

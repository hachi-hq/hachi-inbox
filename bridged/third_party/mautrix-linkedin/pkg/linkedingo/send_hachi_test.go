package linkedingo

// Hachi test (bridged/third_party/README.md, task #602).

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
)

type answers []int

func (a *answers) RoundTrip(*http.Request) (*http.Response, error) {
	code := (*a)[0]
	*a = (*a)[1:]
	return &http.Response{StatusCode: code, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("{}"))}, nil
}

// A refusal says that the message did not go only when no try before it may have arrived.
func TestHachiARefusalAfterALostTryIsNotCertain(t *testing.T) {
	for _, c := range []struct {
		answers   answers
		maybeSent bool
	}{
		{answers{429}, false},
		{answers{502, 429}, true},
		{answers{504, 401}, true},
	} {
		synctest.Test(t, func(t *testing.T) {
			client := NewClient(context.Background(), NewURN("me"), NewEmptyStringCookieJar(), "", "", "", Handlers{})
			client.http.Transport = &c.answers
			_, err := client.SendMessage(t.Context(), NewURN("chat"), SendMessageBody{Text: "hi"}, nil, "txn")
			if err == nil || errors.Is(err, ErrMaybeSent) != c.maybeSent {
				t.Errorf("want maybe sent %v, got %v", c.maybeSent, err)
			}
		})
	}
}

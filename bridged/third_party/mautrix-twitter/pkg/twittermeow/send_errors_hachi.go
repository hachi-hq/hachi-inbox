package twittermeow

// Hachi (task #544): GraphQL errors in a 200 answer to an X Chat send.
//
// X can answer a send mutation with HTTP 200 and a GraphQL error list. Some of those errors are refusals (the request
// itself was rejected, so X does not have the message) and some are X's own trouble (a timeout or an internal error,
// after which X may still have the message). Only a clear refusal is a definite failure; anything else is
// ErrSendOutcomeUnknown, so the send is never replayed.

import (
	"encoding/json"
	"strings"

	"go.mau.fi/mautrix-twitter/pkg/twittermeow/data/response"
)

// sendMutationError is one GraphQL error with the fields X uses to say whose fault it is. X sends them both at the top
// level and under extensions.
type sendMutationError struct {
	Message    string    `json:"message"`
	Code       errorCode `json:"code"`
	Kind       string    `json:"kind"`
	Source     string    `json:"source"`
	Extensions struct {
		Code   errorCode `json:"code"`
		Kind   string    `json:"kind"`
		Source string    `json:"source"`
	} `json:"extensions"`
}

// errorCode reads a code X sends as a number or a string; anything else reads as 0, so one odd field can't hide the
// rest of the error (a clear refusal must still read as one).
type errorCode int

func (c *errorCode) UnmarshalJSON(raw []byte) error {
	var n json.Number
	if json.Unmarshal(raw, &n) != nil {
		var s string
		if json.Unmarshal(raw, &s) != nil {
			return nil
		}
		n = json.Number(s)
	}
	if v, err := n.Int64(); err == nil {
		*c = errorCode(v)
	}
	return nil
}

// refusedSendCodes are X error codes that refuse a request before it is carried out.
var refusedSendCodes = map[int]bool{
	32:  true, // could not authenticate
	61:  true, // client not permitted
	63:  true, // account suspended
	88:  true, // rate limit exceeded
	141: true, // account not active
	150: true, // can't message this account
	279: true, // conversation doesn't exist
	326: true, // account temporarily locked
	349: true, // can't message this account
	353: true, // CSRF token mismatch
}

func (e sendMutationError) code() int {
	if e.Code != 0 {
		return int(e.Code)
	}
	return int(e.Extensions.Code)
}

// refused is true when X says the request itself was rejected.
func (e sendMutationError) refused() bool {
	if refusedSendCodes[e.code()] {
		return true
	}
	for _, source := range []string{e.Source, e.Extensions.Source} {
		if strings.EqualFold(source, "Client") {
			return true
		}
	}
	for _, kind := range []string{e.Kind, e.Extensions.Kind} {
		if strings.EqualFold(kind, "Permissions") || strings.EqualFold(kind, "Validation") {
			return true
		}
	}
	return false
}

// sendMutationRefusal reads the GraphQL errors of a send mutation answer. It returns the refusal when X clearly refused
// the send, and ok=false when the errors don't say so (the send may have reached X).
func sendMutationRefusal(body []byte) (refusal error, ok bool) {
	var parsed struct {
		Errors []sendMutationError `json:"errors"`
	}
	if json.Unmarshal(body, &parsed) != nil {
		return nil, false
	}
	for _, e := range parsed.Errors {
		if e.refused() {
			return response.XChatGraphQLError{Message: e.Message, Code: e.code()}, true
		}
	}
	return nil, false
}

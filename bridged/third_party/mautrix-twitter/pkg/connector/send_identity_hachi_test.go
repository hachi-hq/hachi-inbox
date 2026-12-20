package connector

// Hachi test (task #544): X's answer to a send confirms it only when it is the send itself. Over REST that is a
// message with an ID, from the account owner, in this chat, with this request ID; anything else waits for the echo.
// X Chat's answer is checked on the identity fields it carries, and a field X left out is not held against it.

import (
	"testing"

	"go.mau.fi/util/ptr"

	"go.mau.fi/mautrix-twitter/pkg/twittermeow/data/payload"
	"go.mau.fi/mautrix-twitter/pkg/twittermeow/data/types"
)

func TestHachiRESTSendConfirmationIdentity(t *testing.T) {
	tc := hachiOfflineClient("1111")
	own := func(edit func(*types.Message)) *types.Message {
		m := &types.Message{ID: "77", RequestID: "req-1", ConversationID: "1111-2222",
			MessageData: types.MessageData{ID: "77", SenderID: "1111", Text: "sample reply"}}
		if edit != nil {
			edit(m)
		}
		return m
	}
	for _, c := range []struct {
		name string
		msg  *types.Message
		want bool
	}{
		{"the send itself", own(nil), true},
		{"another sender", own(func(m *types.Message) { m.MessageData.SenderID = "2222" }), false},
		{"another request", own(func(m *types.Message) { m.RequestID = "req-2" }), false},
		{"no request ID", own(func(m *types.Message) { m.RequestID = "" }), false},
		{"another chat", own(func(m *types.Message) { m.ConversationID = "1111-3333" }), false},
		{"no message ID", own(func(m *types.Message) { m.ID = "" }), false},
		{"no message", nil, false},
	} {
		if got := tc.confirmedSendIdentity(c.msg, "1111-2222", "req-1"); got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}

func TestHachiXChatSendAnswerIdentity(t *testing.T) {
	tc := hachiOfflineClient("1111")
	answer := func(edit func(*payload.MessageEvent)) *payload.MessageEvent {
		e := &payload.MessageEvent{SequenceId: ptr.Ptr("9001"), MessageId: ptr.Ptr("req-1"),
			SenderId: ptr.Ptr("1111"), ConversationId: ptr.Ptr("1111-2222")}
		if edit != nil {
			edit(e)
		}
		return e
	}
	for _, c := range []struct {
		name string
		evt  *payload.MessageEvent
		want string
	}{
		{"the send itself", answer(nil), ""},
		{"fields left out", answer(func(e *payload.MessageEvent) { e.MessageId, e.SenderId, e.ConversationId = nil, nil, nil }), ""},
		{"empty fields", answer(func(e *payload.MessageEvent) { e.MessageId, e.SenderId = ptr.Ptr(""), ptr.Ptr("") }), ""},
		{"another message", answer(func(e *payload.MessageEvent) { e.MessageId = ptr.Ptr("req-2") }), "message_id"},
		{"another chat", answer(func(e *payload.MessageEvent) { e.ConversationId = ptr.Ptr("1111-3333") }), "conversation_id"},
		{"another sender", answer(func(e *payload.MessageEvent) { e.SenderId = ptr.Ptr("2222") }), "sender_id"},
	} {
		if got := tc.xchatSendMismatch(c.evt, "1111-2222", "req-1"); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

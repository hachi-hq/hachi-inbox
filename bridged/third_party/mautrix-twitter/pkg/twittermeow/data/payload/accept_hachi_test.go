package payload

// Hachi test (bridged/third_party/README.md, task #371): the accept of an X Chat request is X web's
// AcceptMessageRequestMutation, with the other user's id and the signed accept event to send.

import (
	"encoding/json"
	"testing"

	"go.mau.fi/util/ptr"
)

func TestHachiAcceptMessageRequestMutationShape(t *testing.T) {
	sig := "sig"
	body, err := json.Marshal(NewAcceptMessageRequestMutationPayload("2009540015605600256", &SendMessageMutationVariables{
		ConversationID:               "1560347335166726144:2009540015605600256",
		MessageID:                    "m",
		ConversationToken:            ptr.Ptr("token"),
		EncodedMessageCreateEvent:    "mce",
		EncodedMessageEventSignature: &sig,
	}))
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		OperationName string `json:"operationName"`
		Variables     struct {
			TargetUserID string          `json:"targetUserId"`
			SendMCE      map[string]any  `json:"send_mce"`
			AddCkey      json.RawMessage `json:"add_ckey"`
		} `json:"variables"`
		Extensions struct {
			PersistedQuery struct {
				Sha256Hash string `json:"sha256Hash"`
			} `json:"persistedQuery"`
		} `json:"extensions"`
	}
	if err = json.Unmarshal(body, &got); err != nil {
		t.Fatal(err)
	}
	if got.OperationName != "AcceptMessageRequestMutation" || got.Extensions.PersistedQuery.Sha256Hash != "4YtAUhUwROL6ejia63Lj6Q" {
		t.Fatalf("operation: %s", body)
	}
	if got.Variables.TargetUserID != "2009540015605600256" || string(got.Variables.AddCkey) != "null" {
		t.Fatalf("variables: %s", body)
	}
	mce := got.Variables.SendMCE
	if mce["conversation_id"] != "1560347335166726144:2009540015605600256" || mce["conversation_token"] != "token" ||
		mce["encoded_message_create_event"] != "mce" || mce["encoded_message_event_signature"] != "sig" {
		t.Fatalf("send_mce: %s", body)
	}
}

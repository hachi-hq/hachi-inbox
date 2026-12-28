package payload

// Backport for ../../xchat_dm_key_hachi.go: the mutation that gives an X Chat conversation its key.

type GroupParticipantKey struct {
	EncryptedConversationKey string `json:"encrypted_conversation_key"`
	PublicKeyVersion         string `json:"public_key_version"`
	UserID                   string `json:"user_id"`
}

type AddEncryptedConversationKeysMutationVariables struct {
	ConversationID              string                         `json:"conversation_id"`
	ConversationKeyVersion      string                         `json:"conversation_key_version"`
	ConversationParticipantKeys []GroupParticipantKey          `json:"conversation_participant_keys"`
	ActionSignatures            []DeleteMessageActionSignature `json:"action_signatures"`
	TTLMsec                     *string                        `json:"ttl_msec"`
	RotatedPMKBundle            any                            `json:"rotated_pmk_bundle"`
}

type AddEncryptedConversationKeysMutationPayload struct {
	OperationName string                                        `json:"operationName"`
	Variables     AddEncryptedConversationKeysMutationVariables `json:"variables"`
	Extensions    ApolloExtensions                              `json:"extensions"`
}

func NewAddEncryptedConversationKeysMutationPayload(vars AddEncryptedConversationKeysMutationVariables) *AddEncryptedConversationKeysMutationPayload {
	ext := DefaultApolloExtensions()
	ext.PersistedQuery.Sha256Hash = "F29KnUNMCNhCDFDgJhdhyA"
	return &AddEncryptedConversationKeysMutationPayload{
		OperationName: "AddEncryptedConversationKeysMutation",
		Variables:     vars,
		Extensions:    ext,
	}
}

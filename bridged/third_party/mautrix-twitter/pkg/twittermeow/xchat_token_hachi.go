package twittermeow

import "context"

// EnsureConversationToken returns the chat's X Chat token, asking X Chat for it when the key store has none.
// Hachi (task #371, bridged/third_party/README.md): the connector asks for it before it accepts a 1:1 request that
// was only seen over REST, so the accept goes over X Chat.
func (c *Client) EnsureConversationToken(ctx context.Context, conversationID string) (string, error) {
	return c.ensureConversationToken(ctx, conversationID)
}

package api

import (
	"context"
	"encoding/json"

	"github.com/hachi-hq/hachi-inbox/bridged/internal/store"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/ws"
)

var _ ws.Renderer = (*API)(nil)

// ChatEntry is a chat.upserted entry: the chat as GET /v1/chats/{id} shows it (no preview).
func (a *API) ChatEntry(ctx context.Context, chatID string) (json.RawMessage, bool) {
	room, err := a.room(ctx, chatID)
	if err != nil {
		return nil, false
	}
	c, err := a.Views.Chat(ctx, room, listParticipants, false)
	if err != nil {
		return nil, false
	}
	raw, err := json.Marshal(c)
	return raw, err == nil
}

// MessageEntries are message.upserted entries, for the messages that still exist.
func (a *API) MessageEntries(ctx context.Context, chatID string, ids []string) []json.RawMessage {
	room, err := a.room(ctx, chatID)
	if err != nil {
		return nil
	}
	var evts []*store.Event
	for _, id := range ids {
		if e, err := a.Store.GetEvent(ctx, id); err == nil && e.RoomID == chatID {
			evts = append(evts, e)
		}
	}
	msgs, err := a.Views.Messages(ctx, room, evts)
	if err != nil {
		return nil
	}
	out := make([]json.RawMessage, 0, len(msgs))
	for _, m := range msgs {
		if raw, err := json.Marshal(m); err == nil {
			out = append(out, raw)
		}
	}
	return out
}

// TypingEntries are chat.typing's people: their participant IDs (as in senderID) and names, the owner left out.
func (a *API) TypingEntries(ctx context.Context, chatID string, users []string) ([]json.RawMessage, bool) {
	room, err := a.room(ctx, chatID)
	if err != nil {
		return nil, false
	}
	out := []json.RawMessage{}
	for _, t := range a.Views.Typists(ctx, room, users) {
		if raw, err := json.Marshal(t); err == nil {
			out = append(out, raw)
		}
	}
	return out, true
}

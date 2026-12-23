package ws

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"
)

// MaxTyping is the longest one typing notice holds: a network that says longer (or forgets to say it stopped) is
// cut to this.
const MaxTyping = 30 * time.Second

// typingChat is who is typing in one chat, and what clients were last told of it.
type typingChat struct {
	users     map[string]time.Time // user -> when their typing runs out
	sentKey   string               // the users last sent, sorted
	sentUntil time.Time            // the until last sent
	timer     *time.Timer          // at the first until, to take that user out
}

// summary is the users (sorted, as a key), the latest until and the earliest.
func (r *typingChat) summary() (key string, users []string, until, first time.Time) {
	for u, t := range r.users {
		users = append(users, u)
		if t.After(until) {
			until = t
		}
		if first.IsZero() || t.Before(first) {
			first = t
		}
	}
	slices.Sort(users)
	return strings.Join(users, "\x00"), users, until, first
}

// Typing is bridgev2's MarkTyping for someone in a chat: typing for timeout from now (at most MaxTyping), or stopped
// (timeout 0; their message does the same). Clients hear it as our own chat.typing, with the chat's next flush, after
// its messages: only when it says something new (someone started or stopped, or the typing now runs out at least half
// its time later than clients were told: a network that repeats its notice every few seconds is passed on, the same
// notice twice is not), and again when someone's typing runs out. Live only: no seq, never logged.
func (h *Hub) Typing(chatID, user string, timeout time.Duration) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return
	}
	now := time.Now()
	r := h.typing[chatID]
	if timeout <= 0 {
		if r == nil {
			return
		}
		if _, ok := r.users[user]; !ok {
			return
		}
		delete(r.users, user)
	} else {
		if r == nil {
			r = &typingChat{users: map[string]time.Time{}}
			h.typing[chatID] = r
		}
		r.users[user] = now.Add(min(timeout, MaxTyping))
	}
	h.typingChangedLocked(chatID, r, now)
}

// typingChangedLocked queues the chat's typing for the next flush when it says something new, and sets the timer for
// the first typing to run out.
func (h *Hub) typingChangedLocked(chatID string, r *typingChat, now time.Time) {
	key, _, until, first := r.summary()
	if key != r.sentKey || (key != "" && until.Sub(r.sentUntil) > until.Sub(now)/2) {
		h.pendLocked(chatID).typing = true
		if h.timer == nil {
			h.timer = time.AfterFunc(h.waitLocked(), h.Flush)
		}
	}
	if r.timer != nil {
		r.timer.Stop()
		r.timer = nil
	}
	if len(r.users) > 0 {
		r.timer = time.AfterFunc(first.Sub(now), func() { h.expireTyping(chatID) })
	} else if r.sentKey == "" {
		delete(h.typing, chatID)
	}
}

// expireTyping takes out whoever's typing ran out.
func (h *Hub) expireTyping(chatID string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	r := h.typing[chatID]
	if r == nil || h.closed {
		return
	}
	now := time.Now()
	for u, t := range r.users {
		if !t.After(now) {
			delete(r.users, u)
		}
	}
	h.typingChangedLocked(chatID, r, now)
}

func (h *Hub) forgetTypingLocked(chatID string) {
	if r := h.typing[chatID]; r != nil && r.timer != nil {
		r.timer.Stop()
	}
	delete(h.typing, chatID)
}

// typingEvent is chat.typing: who is typing in the chat now (none: nobody any more) and until when the latest of them
// holds, unless another one comes.
type typingEvent struct {
	Type   string            `json:"type"`
	TS     string            `json:"ts"`
	ChatID string            `json:"chatID"`
	Typing []json.RawMessage `json:"typing"`
	Until  string            `json:"until,omitempty"`
}

func (h *Hub) publishTypingLocked(ctx context.Context, chatID string) {
	r := h.typing[chatID]
	if r == nil {
		return
	}
	key, users, until, _ := r.summary()
	entries, ok := []json.RawMessage{}, true
	if len(users) > 0 {
		entries, ok = h.render.TypingEntries(ctx, chatID, users)
	}
	r.sentKey, r.sentUntil = key, until
	if len(users) == 0 {
		h.forgetTypingLocked(chatID)
	}
	if !ok {
		return
	}
	evt := typingEvent{Type: "chat.typing", TS: isoNow(time.Now()), ChatID: chatID, Typing: entries}
	if len(entries) > 0 {
		evt.Until = isoNow(until)
	}
	if evt.Typing == nil {
		evt.Typing = []json.RawMessage{}
	}
	raw, _ := json.Marshal(evt)
	for c := range h.clients {
		if c.wants(chatID) {
			c.push(raw)
		}
	}
}

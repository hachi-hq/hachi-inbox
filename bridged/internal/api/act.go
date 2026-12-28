package api

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/id"

	"github.com/hachi-hq/hachi-inbox/bridged/internal/bridges"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/store"
)

// What the owner does to a message on a network that does it at once and says so (bridges.Actor: iMessage). The answer
// comes when it is done; the message changes when the network's own echo comes, a moment before or after.

// act has the network do something to a message. done is false when this network has no such way (the caller's own is used).
func (a *API) act(ctx context.Context, b *bridges.Bridge, room *store.Room, target *store.Event, do func(context.Context, bridges.Actor, *bridgev2.UserLogin, *database.Message) error) (done bool, err error) {
	n, ok := b.Connector.(bridges.Actor)
	if !ok {
		return false, nil
	}
	if target.Deleted {
		return false, notFound("Message")
	}
	m, err := b.BR.DB.Message.GetPartByMXID(ctx, id.EventID(target.ID))
	if err != nil {
		return false, err
	} else if m == nil {
		return false, notSupported("This message is not sent yet")
	}
	if err = do(b.Log.WithContext(ctx), n, b.Login(room.Receiver), m); err != nil {
		return false, actError(err)
	}
	return true, nil
}

// reactAtOnce puts a reaction on a message, or takes it off, as act does. done is false when this network has no such way.
func (a *API) reactAtOnce(ctx context.Context, room *store.Room, target *store.Event, key string, on bool) (done bool, err error) {
	b := a.Bridge(room.BridgeID)
	if b == nil {
		return false, nil // ask says why it cannot
	} else if _, ok := b.Connector.(bridges.Actor); !ok {
		return false, nil
	}
	if err = a.reachable(ctx, room); err != nil {
		return false, err
	}
	if b.Net.NoReactions {
		return false, notSupported(b.Net.DisplayName + " does not let Hachi react to messages")
	}
	return a.act(ctx, b, room, target, func(ctx context.Context, n bridges.Actor, ul *bridgev2.UserLogin, m *database.Message) error {
		return n.React(ctx, ul, m, key, on)
	})
}

func actError(err error) error {
	var no *bridges.Refused
	var unsure *bridges.Unsure
	switch {
	case errors.As(err, &no):
		return notSupported(no.Message)
	case errors.As(err, &unsure):
		return &HTTPError{http.StatusBadGateway, "UNKNOWN_OUTCOME", unsure.Message}
	}
	return err
}

// messageAct is a request that does something to one message.
func (a *API) messageAct(w http.ResponseWriter, r *http.Request, what string, do func(context.Context, bridges.Actor, *bridgev2.UserLogin, *database.Message) error) error {
	ctx := r.Context()
	room, err := a.room(ctx, r.PathValue("chatID"))
	if err != nil {
		return err
	}
	if err = a.roomPaused(ctx, room); err != nil {
		return err
	}
	target, err := a.message(ctx, room, r.PathValue("messageID"))
	if err != nil {
		return err
	}
	b, err := a.roomBridge(room)
	if err != nil {
		return err
	}
	if done, err := a.act(ctx, b, room, target, do); err != nil {
		return err
	} else if !done {
		return notSupported(b.Net.DisplayName + " does not let Hachi " + what + " messages")
	}
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "chatID": room.ID, "messageID": target.ID})
	return nil
}

// editMessage gives one of the owner's messages new words (Beeper's route).
func (a *API) editMessage(w http.ResponseWriter, r *http.Request) error {
	var body struct {
		Text string `json:"text"`
	}
	if err := readJSON(r, &body, "text"); err != nil {
		return err
	}
	if strings.TrimSpace(body.Text) == "" {
		return bad("text is required")
	}
	return a.messageAct(w, r, "edit", func(ctx context.Context, n bridges.Actor, ul *bridgev2.UserLogin, m *database.Message) error {
		return n.Edit(ctx, ul, m, body.Text)
	})
}

// unsendMessage takes one of the owner's messages back, for everyone; with ?forEveryone=false it takes any message away for
// the owner only.
func (a *API) unsendMessage(w http.ResponseWriter, r *http.Request) error {
	if r.URL.Query().Get("forEveryone") == "false" {
		return a.messageAct(w, r, "delete", func(ctx context.Context, n bridges.Actor, ul *bridgev2.UserLogin, m *database.Message) error {
			return n.Delete(ctx, ul, m)
		})
	}
	return a.messageAct(w, r, "unsend", func(ctx context.Context, n bridges.Actor, ul *bridgev2.UserLogin, m *database.Message) error {
		return n.Unsend(ctx, ul, m)
	})
}

// newChat writes a first message to people by phone number or email (Beeper's route). Answers with the chat's ID once
// the inbox has it.
func (a *API) newChat(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	var body struct {
		AccountID string   `json:"accountID"`
		People    []string `json:"participantIDs"`
		Type      string   `json:"type"`
		Text      string   `json:"messageText"`
	}
	if err := readJSON(r, &body, "accountID", "participantIDs", "type", "messageText"); err != nil {
		return err
	}
	if len(body.People) == 0 || len(body.People) > 31 || strings.TrimSpace(body.Text) == "" {
		return bad("participantIDs and messageText are required")
	}
	for _, b := range a.Bridges {
		for _, ul := range b.Logins(ctx) {
			if b.AccountID(string(ul.ID)) != body.AccountID {
				continue
			}
			if a.IsPaused(ctx, b.Net.BridgeID, string(ul.ID)) {
				return pausedErr()
			}
			n, ok := b.Connector.(bridges.Actor)
			if !ok {
				return notSupported(b.Net.DisplayName + " does not let Hachi start a chat")
			}
			chat, err := n.NewChat(b.Log.WithContext(ctx), ul, body.People, body.Text)
			if err != nil {
				return actError(err)
			}
			key := networkid.PortalKey{ID: chat, Receiver: ul.ID}
			for end := time.Now().Add(10 * time.Second); ; time.Sleep(50 * time.Millisecond) {
				// From the database: the bridge is still writing the portal it keeps in memory.
				if p, err := b.BR.DB.Portal.GetByKey(ctx, key); err != nil {
					return err
				} else if p != nil && p.MXID != "" {
					writeJSON(w, http.StatusOK, map[string]any{"chatID": string(p.MXID)})
					return nil
				}
				if time.Now().After(end) || ctx.Err() != nil {
					return &HTTPError{http.StatusBadGateway, "UNKNOWN_OUTCOME", "The message was sent, but its chat is not in Hachi yet"}
				}
			}
		}
	}
	return notFound("Account")
}

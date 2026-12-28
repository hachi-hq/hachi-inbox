package imessage

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/rs/zerolog"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/bridgev2/simplevent"

	"github.com/hachi-hq/hachi-inbox/bridged/internal/bridges"
)

// What the owner does to a message or a chat is done in Messages first; what Messages then writes in its database is what
// Hachi shows (client.go), so a thing Messages did not do is never shown as done.

var _ bridges.Actor = (*Connector)(nil)

// Apple's own limits (support.apple.com/guide/messages: undo send for 2 minutes, edit for 15).
const (
	unsendFor = 2 * time.Minute
	editFor   = 15 * time.Minute
	// seenFor is how long Messages may take to write what it did.
	seenFor = 8 * time.Second
)

// tapbackKeys are the reactions Messages takes from another program. Any other emoji it can only be given by hand.
var tapbackKeys = map[string]string{"❤": "heart", "👍": "like", "👎": "dislike", "😂": "laugh", "‼": "emphasize", "❓": "question"}

func refuse(message string) error { return &bridges.Refused{Message: message} }

func (c *Connector) client(login *bridgev2.UserLogin) (*Client, *messagesDB, error) {
	cl, ok := login.Client.(*Client)
	db := c.messages()
	if !ok || db == nil {
		return nil, nil, refuse(noAccess)
	}
	return cl, db, nil
}

// partGUID is how Messages names the part of a message Hachi shows as this one.
func (cl *Client) partGUID(ctx context.Context, db *messagesDB, m *database.Message) (string, error) {
	r, err := db.byGUID(ctx, string(m.ID))
	if err != nil {
		return "", err
	} else if r == nil {
		return "", sql.ErrNoRows
	}
	files, err := db.files(ctx, []*row{r})
	if err != nil {
		return "", err
	}
	return partGUID(r.GUID, string(m.PartID), len(files[r.ID])), nil
}

// inMessages does something to a message in Messages, and waits until its database shows it.
func (c *Connector) inMessages(ctx context.Context, login *bridgev2.UserLogin, m *database.Message, r handsRequest, may func(*row) error, done func(context.Context, *messagesDB) (bool, error)) error {
	cl, db, err := c.client(login)
	if err != nil {
		return err
	}
	was, err := db.byGUID(ctx, string(m.ID))
	if err != nil {
		return err
	} else if was == nil {
		return refuse("This message is not in Messages any more")
	}
	if may != nil {
		if err = may(was); err != nil {
			return err
		}
	}
	chat, err := db.chat(ctx, was.Chat)
	if err != nil {
		return refuse(chatNotFound)
	}
	if r.Chat = chat.GUID; r.Message == "" {
		if r.Message, err = cl.partGUID(ctx, db, m); err != nil {
			return err
		}
	}
	asked := c.ask(ctx, r)
	h, failed := isHands(asked)
	if failed && !h.asked {
		return refuse(h.Error())
	}
	limit := seenFor
	if failed {
		limit = time.Second // it may have been done all the same: the database knows
	}
	for end := time.Now().Add(limit); ; {
		if ok, err := done(ctx, db); err != nil {
			return err
		} else if ok {
			return nil
		}
		if time.Now().After(end) || ctx.Err() != nil {
			return refuse("Messages on your Mac did not do that")
		}
		wait(ctx, confirmEvery)
	}
}

func (c *Connector) React(ctx context.Context, login *bridgev2.UserLogin, m *database.Message, emoji string, on bool) error {
	key := tapbackKeys[strings.TrimSuffix(emoji, "\ufe0f")]
	if key == "" {
		return refuse("From Hachi, Messages takes only ❤️ 👍 👎 😂 ‼️ and ❓")
	}
	do := "react"
	if !on {
		do = "unreact"
	}
	return c.inMessages(ctx, login, m, handsRequest{Do: do, Key: key}, nil, func(ctx context.Context, db *messagesDB) (bool, error) {
		rows, err := db.reactions(ctx, []string{string(m.ID)})
		var last *row
		for _, r := range rows {
			if r.FromMe {
				last = r
			}
		}
		if err != nil || last == nil {
			return !on && err == nil, err
		}
		now, removed := last.tapback()
		if !on {
			return removed || tapbackKeys[strings.TrimSuffix(now, "\ufe0f")] != key, nil
		}
		return !removed && tapbackKeys[strings.TrimSuffix(now, "\ufe0f")] == key, nil
	})
}

// changed waits for a message to be edited after what it was.
func changed(m *database.Message, was *int64) func(context.Context, *messagesDB) (bool, error) {
	return func(ctx context.Context, db *messagesDB) (bool, error) {
		r, err := db.byGUID(ctx, string(m.ID))
		return r == nil || r.Edited > *was, err
	}
}

func own(r *row, within time.Duration, what string, minutes string) error {
	switch {
	case !r.FromMe:
		return refuse("You can " + what + " only your own messages")
	case r.Service != "iMessage":
		return refuse("Messages can " + what + " only an iMessage, not an SMS or RCS message")
	case time.Since(r.Date) > within:
		return refuse("Messages lets you " + what + " a message only for " + minutes + " minutes after you sent it")
	}
	return nil
}

func (c *Connector) Edit(ctx context.Context, login *bridgev2.UserLogin, m *database.Message, text string) error {
	var was int64
	return c.inMessages(ctx, login, m, handsRequest{Do: "edit", Text: text}, func(r *row) error {
		was = r.Edited
		return own(r, editFor, "edit", "15")
	}, changed(m, &was))
}

func (c *Connector) Unsend(ctx context.Context, login *bridgev2.UserLogin, m *database.Message) error {
	var was int64
	return c.inMessages(ctx, login, m, handsRequest{Do: "unsend"}, func(r *row) error {
		was = r.Edited
		return own(r, unsendFor, "unsend", "2")
	}, changed(m, &was))
}

// Delete takes a message out of the owner's Messages (into its Recently Deleted). The others keep it.
func (c *Connector) Delete(ctx context.Context, login *bridgev2.UserLogin, m *database.Message) error {
	chat := string(m.Room.ID)
	err := c.inMessages(ctx, login, m, handsRequest{Do: "delete"}, nil, func(ctx context.Context, db *messagesDB) (bool, error) {
		// Its row stays for 30 days, in no chat.
		r, err := db.byGUID(ctx, string(m.ID))
		return r == nil || r.Chat == "", err
	})
	if err != nil {
		return err
	}
	cl := login.Client.(*Client)
	cl.queue(ctx, "deleted", &simplevent.MessageRemove{EventMeta: simplevent.EventMeta{Type: bridgev2.RemoteEventMessageRemove,
		PortalKey: cl.key(chat), Sender: cl.me(), Timestamp: time.Now()}, TargetMessage: m.ID, OnlyForMe: true})
	return nil
}

// fetchFor is how long a file may take to come from iCloud, after Messages was asked (the connector waits 55 s in all).
const fetchFor = 40 * time.Second

// FetchFile has Messages get a file it keeps in iCloud only. Messages opens the file to do so, so this is done when the
// owner asks for that file, not for every one a chat shows.
func (c *Connector) FetchFile(ctx context.Context, login *bridgev2.UserLogin, m *database.Message) error {
	cl, db, err := c.client(login)
	if err != nil {
		return err
	}
	here := func() (bool, error) {
		r, err := db.byGUID(ctx, string(m.ID))
		if err != nil || r == nil {
			return false, err
		}
		files, err := db.files(ctx, []*row{r})
		if err != nil {
			return false, err
		}
		for i, f := range files[r.ID] {
			if filePart(i) == m.PartID {
				_, err = db.localPath(f)
				return err == nil, nil
			}
		}
		return true, nil // no file of a message
	}
	if ok, err := here(); ok || err != nil {
		return err
	}
	r, err := db.byGUID(ctx, string(m.ID))
	if err != nil {
		return err
	} else if r == nil {
		return refuse("This message is not in Messages any more")
	}
	chat, err := db.chat(ctx, r.Chat)
	if err != nil {
		return refuse(chatNotFound)
	}
	part, err := cl.partGUID(ctx, db, m)
	if err != nil {
		return err
	}
	if h, failed := isHands(c.ask(ctx, handsRequest{Do: "file", Chat: chat.GUID, Message: part})); failed && !h.asked {
		return refuse(h.Error())
	}
	for end := time.Now().Add(c.waits.fetch); ; {
		if ok, err := here(); ok || err != nil {
			return err
		}
		if time.Now().After(end) || ctx.Err() != nil {
			return refuse("Messages could not get this file from iCloud")
		}
		wait(ctx, confirmEvery)
	}
}

// NewChat writes the first message to one person or several, and gives the chat it is in.
func (c *Connector) NewChat(ctx context.Context, login *bridgev2.UserLogin, people []string, text string) (networkid.PortalID, error) {
	cl, db, err := c.client(login)
	if err != nil {
		return "", err
	}
	var to []string
	for _, p := range people {
		p = normalHandle(p)
		if len(identifiers(p)) == 0 {
			return "", refuse("Write each person's phone number with its country code (+1…), or their email address")
		}
		if !slices.Contains(to, p) {
			to = append(to, p)
		}
	}
	if len(to) == 0 || strings.TrimSpace(text) == "" {
		return "", refuse("A new chat needs someone and a first message")
	}
	start, err := db.maxRow(ctx)
	if err != nil {
		return "", err
	}
	asked := c.ask(ctx, handsRequest{Do: "new", People: to, Text: text})
	h, failed := isHands(asked)
	if failed && !h.asked {
		return "", refuse(h.Error())
	}
	want := slices.Sorted(slices.Values(to))
	for end := time.Now().Add(seenFor); ; {
		rows, err := db.own(ctx, start, 100)
		if err != nil {
			return "", err
		}
		for _, r := range rows {
			if r.Chat == "" || squash(r.Text) != squash(text) {
				continue
			}
			if chat, err := db.chat(ctx, r.Chat); err == nil && slices.Equal(slices.Sorted(slices.Values(chat.People)), want) {
				if r.Error != 0 {
					return networkid.PortalID(r.Chat), refuse("Not delivered. Messages on your Mac could not send it.")
				}
				return networkid.PortalID(r.Chat), nil
			}
		}
		if time.Now().After(end) || ctx.Err() != nil {
			zerolog.Ctx(ctx).Warn().Int("people", len(to)).Msg("A new chat's first message did not show up in Messages")
			if cl.login.Client == nil || !failed {
				return "", &bridges.Unsure{Message: "Messages did not say whether it was sent. Look in Messages before you send it again."}
			}
			return "", &bridges.Unsure{Message: h.Error() + ". Look in Messages before you send it again."}
		}
		wait(ctx, confirmEvery)
	}
}

// MarkUnread marks a chat unread in Messages too, so it is on the owner's other devices. Hachi shows it already.
func (c *Connector) MarkUnread(ctx context.Context, login *bridgev2.UserLogin, chat networkid.PortalID) {
	c.mark(ctx, login, string(chat), "unread")
}

// HandleMatrixReadReceipt: the owner read a chat in Hachi. Messages is told, and with it their other devices and the
// person who wrote (when the owner has read receipts on).
func (cl *Client) HandleMatrixReadReceipt(ctx context.Context, msg *bridgev2.MatrixReadReceipt) error {
	cl.c.mark(ctx, cl.login, string(msg.Portal.ID), "read")
	return nil
}

// mark says it in the background, once a chat: only the last of read and unread counts.
func (c *Connector) mark(ctx context.Context, login *bridgev2.UserLogin, chat, how string) {
	if c.hands == nil {
		return
	}
	c.mu.Lock()
	_, busy := c.marks[chat]
	if c.marks == nil {
		c.marks = map[string]string{}
	}
	c.marks[chat] = how
	c.mu.Unlock()
	if busy {
		return
	}
	go func() {
		ctx := login.Log.WithContext(c.br.BackgroundCtx)
		for last := ""; ; {
			c.mu.Lock()
			how := c.marks[chat]
			if how == last {
				delete(c.marks, chat)
				c.mu.Unlock()
				return
			}
			c.mu.Unlock()
			last = how
			db := c.messages()
			if db == nil {
				continue
			}
			if left, err := db.unreadIn(ctx, chat); err != nil || (left == 0) == (how == "read") {
				continue // so in Messages already
			}
			info, err := db.chat(ctx, chat)
			if err != nil {
				continue
			}
			if err = c.ask(ctx, handsRequest{Do: how, Chat: info.GUID}); err != nil {
				var h *handsError
				if errors.As(err, &h) && h.code != "permission" {
					zerolog.Ctx(ctx).Warn().Str("mark", how).Msg("Messages could not mark a chat")
				}
			}
		}
	}()
}

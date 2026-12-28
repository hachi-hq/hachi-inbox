package imessage

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/rs/zerolog"
	"golang.org/x/text/unicode/norm"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"
)

// Messages gives no id when asked to send, and can take minutes (a large file) or say nothing at all. So each send is
// written down before Messages is asked, and its rows in the database are looked for until they say how it ended, also
// after the send was answered "not known" and after a restart. Until then its rows are not shown as other messages.

const sendsKey database.Key = "imessage_sends"

const (
	// lookFor is how long a send's rows are looked for when none came: Messages did not take it.
	lookFor = 10 * time.Minute
	// waitFor is how long a row may stay unsent (the Mac is offline) before the send is given up as not known.
	waitFor = 24 * time.Hour
	// partFor is how long rows that are only the start of a text wait for the rest of it.
	partFor = 30 * time.Second
)

// outgoing is one send whose end is not known yet.
type outgoing struct {
	Event   string    `json:"event"` // Hachi's message
	Chat    string    `json:"chat"`
	Text    string    `json:"text,omitempty"`
	File    bool      `json:"file,omitempty"`
	Reply   bool      `json:"reply,omitempty"` // it answers one message
	Start   int64     `json:"start"`           // the last rowid before Messages was asked
	At      time.Time `json:"at"`
	Pending bool      `json:"pending,omitempty"` // the inbox still shows it as being sent
	Rows    []int64   `json:"rows,omitempty"`    // its rows, once seen

	active bool // HandleMatrixMessage is at it
}

type outcome int

const (
	nothing outcome = iota // no row
	part                   // rows that are the start of its text
	waiting                // its rows, not sent yet
	went                   // its rows, sent
	refused                // Messages could not send it
)

// squash is a text without what Messages changes when it splits or stores it: spaces, line ends, accents taken apart.
func squash(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		return r
	}, norm.NFC.String(s))
}

// pick finds a send's rows among the owner's own in its chat, oldest first. A text with a link in it can become several
// rows ("look", the link, "ok"): rows that follow each other and make the text together.
func (o *outgoing) pick(rows []*row) ([]*row, outcome) {
	mine := func(r *row) bool {
		return r.Chat == o.Chat && r.FromMe && !r.isTapback() && r.ItemType == 0 && r.Schedule == 0
	}
	var found []*row
	if o.File {
		if i := slices.IndexFunc(rows, func(r *row) bool { return mine(r) && r.HasFiles && r.Balloon == "" }); i >= 0 {
			found = rows[i : i+1]
		}
	} else {
		var texts []*row
		for _, r := range rows {
			// A link's preview card counts as a file of its row.
			if mine(r) && (!r.HasFiles || r.Balloon == linkBalloon) && r.Text != "" {
				texts = append(texts, r)
			}
		}
		want := squash(o.Text)
		var start []*row
		for i := range texts {
			got := ""
			for j := i; j < len(texts) && len(got) < len(want); j++ {
				if got += squash(texts[j].Text); !strings.HasPrefix(want, got) {
					break
				}
				if got == want {
					found = texts[i : j+1]
				} else if j == len(texts)-1 && start == nil {
					start = texts[i:]
				}
			}
			if found != nil {
				break
			}
		}
		if found == nil && start != nil {
			return start, part
		}
	}
	if found == nil {
		return nil, nothing
	}
	out := went
	for _, r := range found {
		if r.Error != 0 {
			return found, refused
		}
		if !r.Sent && !r.Delivered {
			out = waiting
		}
	}
	return found, out
}

// see looks a send up in Messages' database.
func (cl *Client) see(ctx context.Context, db *messagesDB, o *outgoing) ([]*row, outcome, error) {
	rows, err := db.own(ctx, o.Start, 300)
	if err != nil {
		return nil, nothing, err
	}
	// A row another send already has is not this one's: two alike are not mixed up.
	free := rows[:0]
	for _, r := range rows {
		if r.Chat != o.Chat {
			continue
		}
		if !slices.Contains(o.Rows, r.ID) {
			if cl.taken(o, r.ID) {
				continue
			}
			if known, err := cl.c.br.DB.Message.GetFirstPartByID(ctx, cl.login.ID, networkid.MessageID(r.GUID)); err != nil {
				return nil, nothing, err
			} else if known != nil {
				continue
			}
		}
		free = append(free, r)
	}
	found, how := o.pick(free)
	return found, how, nil
}

func (cl *Client) taken(o *outgoing, rowid int64) bool {
	cl.mu.Lock()
	defer cl.mu.Unlock()
	for _, x := range cl.sends {
		if x != o && slices.Contains(x.Rows, rowid) {
			return true
		}
	}
	return false
}

// isOutgoing: the row is a send's whose end is not known yet; the inbox shows that send already.
func (cl *Client) isOutgoing(rowid int64) bool { return cl.taken(nil, rowid) }

func (cl *Client) loadSends(ctx context.Context) {
	cl.mu.Lock()
	defer cl.mu.Unlock()
	if cl.sends != nil {
		return
	}
	cl.sends = []*outgoing{}
	if raw := cl.c.br.DB.KV.Get(ctx, sendsKey); raw != "" {
		if err := json.Unmarshal([]byte(raw), &cl.sends); err != nil {
			zerolog.Ctx(ctx).Err(err).Msg("Failed to read the sends the last run did not finish")
			cl.sends = []*outgoing{}
		}
	}
	for _, o := range cl.sends {
		o.Pending = false // the inbox said after the restart that it does not know
	}
}

// change does something to the sends under way and keeps them.
func (cl *Client) change(ctx context.Context, do func()) {
	cl.mu.Lock()
	defer cl.mu.Unlock()
	do()
	raw, _ := json.Marshal(cl.sends)
	if err := cl.c.br.DB.KV.SetWithError(context.WithoutCancel(ctx), sendsKey, string(raw)); err != nil {
		zerolog.Ctx(ctx).Err(err).Msg("Failed to keep the sends under way")
	}
}

func (cl *Client) begin(ctx context.Context, o *outgoing) {
	cl.change(ctx, func() { cl.sends = append(cl.sends, o) })
}

func (cl *Client) end(ctx context.Context, o *outgoing) {
	cl.change(ctx, func() { cl.sends = slices.DeleteFunc(cl.sends, func(x *outgoing) bool { return x == o }) })
}

// keep tells the bridge which message a send became, so its rows are never shown as other messages. first is false when
// the bridge itself keeps the first one (it does when the send is answered at once).
func (cl *Client) keep(ctx context.Context, o *outgoing, rows []*row, first bool) error {
	if _, err := cl.c.br.GetGhostByID(ctx, selfID); err != nil { // a message's sender must be there
		return err
	}
	for i, r := range rows {
		if i == 0 && !first {
			continue
		}
		m := cl.sent(r, o.part())
		m.BridgeID, m.Room, m.SenderMXID = cl.c.br.ID, cl.key(o.Chat), cl.login.UserMXID
		if m.MXID = id.EventID(o.Event); i > 0 {
			m.SetFakeMXID()
		}
		if err := cl.c.br.DB.Message.Insert(ctx, m); err != nil {
			return err
		}
	}
	return nil
}

func (o *outgoing) part() networkid.PartID {
	if o.File {
		return filePart(0)
	}
	return textPart
}

// settle looks at the sends whose end was not known when they were answered, and tells the inbox how they ended.
func (cl *Client) settle(ctx context.Context, db *messagesDB) error {
	cl.mu.Lock()
	var late []*outgoing
	for _, o := range cl.sends {
		if !o.active && cl.sending[o.Chat] == 0 {
			late = append(late, o)
		}
	}
	cl.mu.Unlock()
	for _, o := range late {
		rows, how, err := cl.see(ctx, db, o)
		if err != nil {
			return err
		}
		age := time.Since(o.At)
		if how == part && age > partFor {
			rows, how = nil, nothing
		}
		over := (how == nothing && age > lookFor) || (how == waiting && age > waitFor)
		// Said first, then kept: stopped in between, the next run finds the rows again and says the same.
		switch {
		case how == went:
			cl.checkQuote(ctx, o, rows[0])
			cl.say(ctx, o, bridgev2.MessageStatus{Status: event.MessageStatusSuccess})
		case how == refused:
			cl.say(ctx, o, statusOf(notDelivered()))
		case over:
			cl.say(ctx, o, statusOf(notSaid()))
		default:
			ids := rowIDs(rows)
			if !slices.Equal(ids, o.Rows) {
				cl.change(ctx, func() { o.Rows = ids })
			}
			continue
		}
		if err = cl.keep(ctx, o, rows, true); err != nil {
			return err
		}
		cl.end(ctx, o)
	}
	return nil
}

func statusOf(err error) bridgev2.MessageStatus {
	var st bridgev2.MessageStatus
	if errors.As(failed(err), &st) {
		return st
	}
	return bridgev2.WrapErrorInStatus(err)
}

func (cl *Client) say(ctx context.Context, o *outgoing, st bridgev2.MessageStatus) {
	portal, err := cl.c.br.GetExistingPortalByKey(ctx, cl.key(o.Chat))
	if err != nil || portal == nil {
		return // the chat is gone from the inbox
	}
	cl.c.br.Matrix.SendMessageStatus(ctx, &st, &bridgev2.MessageStatusEventInfo{RoomID: portal.MXID, SourceEventID: id.EventID(o.Event),
		EventType: event.EventMessage, Sender: cl.login.UserMXID})
}

// checkQuote: Messages now and then sends an answer without its quote. Then the inbox shows it without one too.
func (cl *Client) checkQuote(ctx context.Context, o *outgoing, r *row) {
	if !o.Reply || r.ReplyTo != "" {
		return
	}
	zerolog.Ctx(ctx).Warn().Msg("Messages sent an answer without its quote")
	if m, ok := cl.c.br.Matrix.(interface {
		DropReply(ctx context.Context, eventID string) error
	}); ok {
		if err := m.DropReply(ctx, o.Event); err != nil {
			zerolog.Ctx(ctx).Err(err).Msg("Failed to take the quote off an answer")
		}
	}
}

func notDelivered() error {
	return &sendError{message: "Not delivered. Messages on your Mac could not send it.", certain: true}
}

func notSaid() error {
	return &sendError{message: "Messages did not say whether it was sent. Look in Messages before you send it again."}
}

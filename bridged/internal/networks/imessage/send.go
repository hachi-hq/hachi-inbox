package imessage

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/rs/zerolog"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/event"
)

const (
	// confirmFor is how long a message may take from Messages' answer to being in its database.
	confirmFor = 30 * time.Second
	// unsureFor is the same when Messages did not answer well.
	unsureFor = 5 * time.Second
	// slowAfter is how long one that is there may take to be sent before the chat goes on without waiting for it.
	slowAfter = 5 * time.Second
	// confirmEvery is how often its row is looked at.
	confirmEvery = 100 * time.Millisecond
)

func readAll(r io.Reader, into []byte) ([]byte, error) {
	rest, err := io.ReadAll(r)
	return append(into, rest...), err
}

// failed is a send's error as the outbox takes it (send.outcome): not sent for sure, or not known. The second must not
// have the status Fail, which there means that nothing went: the owner would be asked to send it again.
func failed(err error) error {
	var se *sendError
	if errors.As(err, &se) && se.certain {
		return bridgev2.WrapErrorInStatus(err).WithErrorReason(event.MessageStatusGenericError).WithStatus(event.MessageStatusFail).WithIsCertain(true).WithMessage(se.message)
	}
	return bridgev2.WrapErrorInStatus(err).WithErrorReason(event.MessageStatusTooOld).WithStatus(event.MessageStatusRetriable).WithIsCertain(false).WithMessage(err.Error())
}

// HandleMatrixMessage sends through Messages and waits until Messages' database says it went. Messages gives no id
// when asked to send, so the message is found by what it is: the first own one in this chat, after the rows there were,
// with the same words (or a file). One send at a time runs in a chat (the bridge's lock), so two alike are not mixed up.
// One that takes longer goes on being looked for (settle), and the chat goes on meanwhile.
func (cl *Client) HandleMatrixMessage(ctx context.Context, msg *bridgev2.MatrixMessage) (*bridgev2.MatrixMessageResponse, error) {
	db := cl.c.messages()
	if db == nil {
		return nil, failed(&sendError{message: noAccess, certain: true})
	}
	chat, err := db.chat(ctx, string(msg.Portal.ID))
	if err != nil {
		return nil, failed(&sendError{message: chatNotFound, certain: true})
	}
	to := target{guid: chat.GUID}
	if chat.Style == styleDM {
		to.person, to.sms = chat.Identifier, !strings.HasPrefix(db.lastService(ctx, chat), "iMessage")
	}
	o := &outgoing{Event: string(msg.Event.ID), Chat: string(msg.Portal.ID), At: time.Now(), active: true, Reply: msg.ReplyTo != nil}
	quote := ""
	if !o.Reply && msg.Content.RelatesTo.GetReplyTo() != "" {
		return nil, failed(&sendError{message: "The message you answered is not in Messages any more", certain: true})
	}
	if o.Reply {
		if quote, err = cl.partGUID(ctx, db, msg.ReplyTo); err != nil {
			return nil, failed(&sendError{message: "The message you answered is not in Messages any more", certain: true})
		}
	}
	path := ""
	if msg.Content.URL == "" {
		o.Text = msg.Content.Body
	} else {
		o.File = true
		name := msg.Content.FileName
		if name == "" {
			name = msg.Content.Body
		}
		data, err := cl.c.br.Bot.DownloadMedia(ctx, msg.Content.URL, msg.Content.File)
		if err != nil {
			return nil, failed(&sendError{message: "The file could not be read: " + err.Error(), certain: true})
		}
		if path, err = db.stage(name, data); err != nil {
			return nil, failed(&sendError{message: "The file could not be given to Messages: " + err.Error(), certain: true})
		}
	}
	cl.setSending(o.Chat, 1)
	defer cl.setSending(o.Chat, -1)
	if o.Start, err = db.maxRow(ctx); err != nil {
		return nil, failed(&sendError{message: "Messages could not be read", certain: true})
	}
	cl.begin(ctx, o)
	rows, how := []*row(nil), nothing
	if quote != "" {
		rows, how, err = cl.answer(ctx, db, o, handsRequest{Do: "reply", Chat: to.guid, Message: quote, Text: o.Text, File: path, Touched: db.touched(ctx, string(msg.ReplyTo.ID))})
	} else if path == "" && hasLink(o.Text) && cl.c.ask(ctx, handsRequest{Do: "check"}) == nil {
		// Only a link typed in Messages' own window gets its preview.
		rows, how, err = cl.answer(ctx, db, o, handsRequest{Do: "send", Chat: to.guid, Text: o.Text})
	} else {
		err = cl.c.mac.send(ctx, to, o.Text, path)
	}
	if isCertain(err) {
		cl.end(ctx, o)
		if path != "" {
			// Sent, the file stays: Messages shows it from there. Not sent, nothing needs it.
			_ = os.RemoveAll(filepath.Dir(path))
		}
		return nil, failed(err)
	} else if how == went || how == refused {
	} else if err != nil {
		rows, how = cl.confirm(ctx, db, o, cl.c.waits.unsure) // it may have gone all the same: the database knows
	} else {
		rows, how = cl.confirm(ctx, db, o, cl.c.waits.confirm)
	}
	switch how {
	case went:
		if err := cl.keep(ctx, o, rows, false); err != nil {
			zerolog.Ctx(ctx).Err(err).Msg("Failed to keep the rest of a sent message")
		}
		cl.checkQuote(ctx, o, rows[0])
		cl.end(ctx, o)
		return &bridgev2.MatrixMessageResponse{DB: cl.sent(rows[0], o.part()), StreamOrder: rows[0].ID}, nil
	case refused:
		if err := cl.keep(ctx, o, rows, true); err != nil {
			zerolog.Ctx(ctx).Err(err).Msg("Failed to keep a message that was not delivered")
		}
		cl.end(ctx, o)
		return nil, failed(notDelivered())
	case waiting:
		// Messages has it and is still at it (a large file, a slow network): it goes on being sent here too.
		cl.change(ctx, func() { o.Pending, o.active, o.Rows = true, false, rowIDs(rows) })
		return &bridgev2.MatrixMessageResponse{Pending: true}, nil
	}
	cl.change(ctx, func() { o.active = false })
	if err == nil {
		err = notSaid()
	}
	return nil, failed(err)
}

// answer has Messages' own window send, and looks for the message meanwhile: it is there seconds before the window is done.
func (cl *Client) answer(ctx context.Context, db *messagesDB, o *outgoing, r handsRequest) ([]*row, outcome, error) {
	done := make(chan error, 1)
	go func() { done <- cl.c.ask(context.WithoutCancel(ctx), r) }()
	for {
		rows, how, err := cl.see(ctx, db, o)
		if err == nil && (how == went || how == refused) {
			return rows, how, nil
		}
		select {
		case err := <-done:
			if h, ok := isHands(err); ok {
				return nil, nothing, &sendError{message: h.Error(), certain: !h.asked}
			}
			return nil, nothing, err
		case <-time.After(confirmEvery):
		}
	}
}

var linkRE = regexp.MustCompile(`(?i)\bhttps?://\S`)

func hasLink(text string) bool { return linkRE.MatchString(text) }

func isCertain(err error) bool {
	if err == nil {
		return false
	}
	var se *sendError
	return !errors.As(err, &se) || se.certain
}

func rowIDs(rows []*row) []int64 {
	out := make([]int64, len(rows))
	for i, r := range rows {
		out[i] = r.ID
	}
	return out
}

func (cl *Client) setSending(chat string, by int) {
	cl.mu.Lock()
	defer cl.mu.Unlock()
	if cl.sending[chat] += by; cl.sending[chat] <= 0 {
		delete(cl.sending, chat)
	}
}

func (cl *Client) sent(r *row, part networkid.PartID) *database.Message {
	return &database.Message{ID: networkid.MessageID(r.GUID), PartID: part, SenderID: selfID, Timestamp: r.Date}
}

// confirm waits for a send's rows to say how it ended: until limit when none come, and only slowAfter once they are there.
func (cl *Client) confirm(ctx context.Context, db *messagesDB, o *outgoing, limit time.Duration) ([]*row, outcome) {
	began := time.Now()
	var seen time.Time
	for {
		rows, how, err := cl.see(ctx, db, o)
		if err != nil {
			zerolog.Ctx(ctx).Warn().Err(err).Msg("Messages could not be read after sending")
			return nil, nothing
		}
		switch how {
		case went, refused:
			return rows, how
		case waiting:
			if seen.IsZero() {
				seen = time.Now()
			}
			if time.Since(seen) > cl.c.waits.slow {
				return rows, how
			}
		}
		if time.Since(began) > limit || ctx.Err() != nil {
			return rows, how
		}
		wait(ctx, confirmEvery)
	}
}

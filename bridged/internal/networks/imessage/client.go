package imessage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sync"
	"time"

	"github.com/rs/zerolog"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/bridgev2/simplevent"
	"maunium.net/go/mautrix/bridgev2/status"
	"maunium.net/go/mautrix/event"

	"github.com/hachi-hq/hachi-inbox/bridged/internal/localmatrix"
)

const (
	// pollEvery is how often the database is asked whether anything was written (PRAGMA data_version: it reads a few
	// bytes of shared memory, no table). A new message is seen half of this after Messages wrote it, on average.
	pollEvery = 200 * time.Millisecond
	// holdFor is how long a message waits for the rest of it: Messages writes a row, then puts it in its chat and adds its files.
	holdFor = 10 * time.Minute
	// wordsFor is how long words wait for the files sent with them; then they are shown, and the files when they come.
	wordsFor = 15 * time.Second
	// lookEvery reads the changes even when none was seen, and looks whether Contacts or the database file changed.
	lookEvery = 30 * time.Second
	// changesBack is how far back edits are looked for again: one can arrive after a newer one.
	changesBack = 10 * time.Minute
)

// stateKey keeps, across restarts, what of the database was already handed over.
const stateKey database.Key = "imessage_state"

type syncState struct {
	Synced bool    `json:"synced"`          // the first sync ended
	Last   int64   `json:"last"`            // every message up to this rowid was handed over
	Since  int64   `json:"since"`           // edits and reads up to this time (Apple's) too
	Unread []int64 `json:"unread"`          // unread in Messages when last looked
	Timed  []int64 `json:"timed,omitempty"` // the owner's own, written to go later (Send Later) and not gone yet
}

// Client is the account's connection: one goroutine that follows the database.
type Client struct {
	c     *Connector
	login *bridgev2.UserLogin

	mu      sync.Mutex
	cancel  context.CancelFunc
	done    chan struct{}
	up      bool
	names   *book
	sending map[string]int // chats with a send under way: their new messages wait for it
	sends   []*outgoing    // sends whose end is not known yet

	// Only the goroutine's.
	state   syncState
	unread  map[int64]bool
	held    map[int64]time.Time // messages not complete yet, since when
	worded  map[int64]bool      // of those, the ones whose words are shown already: their files are still to come
	changes map[string]int64    // edits and reads already handed over, by message
	stamp   time.Time           // Contacts' last change read
	later   bool                // something was left for the next turn, when a send ends
}

var (
	_ bridgev2.BackfillingNetworkAPI = (*Client)(nil)
	_ bridgev2.NetworkAPIWithUserID  = (*Client)(nil)
)

func (cl *Client) Connect(ctx context.Context) {
	cl.mu.Lock()
	defer cl.mu.Unlock()
	if cl.cancel != nil {
		return
	}
	ctx, cl.cancel = context.WithCancel(cl.login.Log.WithContext(cl.c.br.BackgroundCtx))
	cl.done = make(chan struct{})
	go cl.run(ctx, cl.done)
}

func (cl *Client) Disconnect() {
	cl.mu.Lock()
	cancel, done := cl.cancel, cl.done
	cl.cancel = nil
	cl.mu.Unlock()
	if cancel == nil {
		return
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
	}
}

// LogoutRemote: the owner removed the account. It stays away until they turn it on again; Messages itself is not touched.
func (cl *Client) LogoutRemote(ctx context.Context) {
	_ = os.Remove(cl.c.namesFile())
	if err := os.Remove(cl.c.marker); err != nil && !errors.Is(err, os.ErrNotExist) {
		zerolog.Ctx(ctx).Err(err).Msg("Failed to turn iMessage off")
	}
	cl.Disconnect()
}

func (cl *Client) IsLoggedIn() bool {
	cl.mu.Lock()
	defer cl.mu.Unlock()
	return cl.up
}
func (cl *Client) GetUserID() networkid.UserID { return selfID }
func (cl *Client) IsThisUser(_ context.Context, u networkid.UserID) bool {
	return u == selfID
}

func (cl *Client) book() *book {
	cl.mu.Lock()
	defer cl.mu.Unlock()
	return cl.names
}

// run keeps the database open (waiting while macOS does not allow it) and hands over what is new in it.
func (cl *Client) run(ctx context.Context, done chan struct{}) {
	defer close(done)
	log, began := zerolog.Ctx(ctx), time.Now()
	cl.login.BridgeState.Send(status.BridgeState{StateEvent: status.StateConnecting})
	said := ""
	for ctx.Err() == nil {
		db, err := openMessages(ctx, cl.c.path)
		if err == nil {
			said = ""
			cl.follow(ctx, db)
			cl.c.setMessages(nil)
			cl.setUp(false)
			db.close()
			continue
		}
		if errors.Is(err, errNoAccess) && time.Since(began) < cl.c.grace {
			wait(ctx, cl.c.retry)
			continue
		}
		if err.Error() != said && ctx.Err() == nil {
			said = err.Error()
			log.Warn().Err(err).Msg("Cannot read Messages")
			st := status.BridgeState{StateEvent: status.StateUnknownError, Error: "imessage-unreadable", Message: "Hachi cannot read Messages on your Mac"}
			if errors.Is(err, errNoAccess) {
				st = status.BridgeState{StateEvent: status.StateBadCredentials, Error: "imessage-no-access", Message: noAccess}
			}
			cl.login.BridgeState.Send(st)
		}
		wait(ctx, cl.c.retry)
	}
}

func wait(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}

func (cl *Client) setUp(up bool) {
	cl.mu.Lock()
	cl.up = up
	cl.mu.Unlock()
}

// follow hands over what is new until the database must be opened again.
func (cl *Client) follow(ctx context.Context, db *messagesDB) {
	log := zerolog.Ctx(ctx)
	cl.c.setMessages(db)
	opened, _ := os.Stat(db.path)
	cl.readBook(ctx)
	if err := cl.load(ctx, db); err != nil {
		log.Err(err).Msg("Failed to read where the last run stopped")
		wait(ctx, cl.c.retry)
		return
	}
	cl.setUp(true)
	cl.login.BridgeState.Send(status.BridgeState{StateEvent: status.StateConnected})
	version, err := db.version(ctx)
	if err == nil && !cl.state.Synced {
		err = cl.firstSync(ctx, db)
	}
	fails, looked, scan := 0, time.Now(), true
	for ctx.Err() == nil {
		if err == nil && (scan || cl.later) {
			err = cl.scan(ctx, db)
			scan = false
		}
		if err != nil && ctx.Err() == nil {
			fails++
			log.Err(err).Int("fails", fails).Msg("Failed to read what is new in Messages")
			if fails >= 5 {
				return
			}
			scan = true
			wait(ctx, cl.c.retry)
		} else {
			fails = 0
		}
		wait(ctx, cl.c.every)
		if time.Since(looked) >= cl.c.waits.look {
			looked, scan = time.Now(), true
			now, serr := os.Stat(db.path)
			if serr != nil || !os.SameFile(opened, now) {
				log.Info().Msg("Messages' database was replaced: opening it again")
				return
			}
			cl.readBook(ctx)
		}
		var v int64
		if v, err = db.version(ctx); err == nil && v != version {
			version, scan = v, true
		}
	}
}

func (cl *Client) load(ctx context.Context, db *messagesDB) error {
	cl.state, cl.unread, cl.held, cl.worded, cl.changes = syncState{}, map[int64]bool{}, map[int64]time.Time{}, map[int64]bool{}, map[string]int64{}
	cl.loadSends(ctx)
	raw := cl.c.br.DB.KV.Get(ctx, stateKey)
	if raw != "" {
		if err := json.Unmarshal([]byte(raw), &cl.state); err != nil {
			cl.state = syncState{}
		}
	}
	last, err := db.maxRow(ctx)
	if err != nil {
		return err
	}
	if last < cl.state.Last {
		// Another database (Messages was reset): its rowids start again. Chats already here are matched by message.
		cl.state = syncState{}
		cl.change(ctx, func() { cl.sends = []*outgoing{} })
	}
	if cl.state.Synced {
		for _, id := range cl.state.Unread {
			cl.unread[id] = true
		}
		return nil
	}
	cl.state = syncState{Last: last, Since: toApple(time.Now())}
	cl.unread, err = db.unread(ctx)
	return err
}

// save keeps the state. A message still held is read again after a restart: the bridge knows the ones it has by their GUID.
func (cl *Client) save(ctx context.Context) {
	st := cl.state
	for id := range cl.held {
		st.Last = min(st.Last, id-1)
	}
	st.Unread = make([]int64, 0, len(cl.unread))
	for id := range cl.unread {
		st.Unread = append(st.Unread, id)
	}
	raw, _ := json.Marshal(st)
	if err := cl.c.br.DB.KV.SetWithError(ctx, stateKey, string(raw)); err != nil && ctx.Err() == nil {
		zerolog.Ctx(ctx).Err(err).Msg("Failed to keep where this run is")
	}
}

func (cl *Client) key(chat string) networkid.PortalKey {
	return networkid.PortalKey{ID: networkid.PortalID(chat), Receiver: cl.login.ID}
}

func (cl *Client) sender(r *row) bridgev2.EventSender {
	if r.FromMe {
		return bridgev2.EventSender{IsFromMe: true, SenderLogin: cl.login.ID, Sender: selfID}
	}
	return bridgev2.EventSender{Sender: networkid.UserID(r.Handle)}
}

// firstSync makes every chat, the most recent first, each with its newest messages (FetchMessages); the bridge asks for
// the older ones after that.
func (cl *Client) firstSync(ctx context.Context, db *messagesDB) error {
	start := time.Now()
	chats, err := db.chats(ctx, "")
	if err != nil {
		return err
	}
	for _, c := range chats {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		res := cl.login.QueueRemoteEvent(&simplevent.ChatResync{
			EventMeta:       simplevent.EventMeta{Type: bridgev2.RemoteEventChatResync, PortalKey: cl.key(c.Identifier), CreatePortal: true},
			ChatInfo:        cl.chatInfo(c),
			LatestMessageTS: c.Last,
		})
		if !res.Success {
			zerolog.Ctx(ctx).Warn().Err(res.Error).Msg("A chat of the first sync was not taken")
		}
	}
	cl.state.Synced = true
	cl.save(ctx)
	zerolog.Ctx(ctx).Info().Int("chats", len(chats)).Dur("took", time.Since(start)).Msg("First sync of Messages done")
	return nil
}

// scan hands over everything written since the last one: messages, then what changed on earlier ones.
func (cl *Client) scan(ctx context.Context, db *messagesDB) error {
	before := cl.state.Last
	did := false
	cl.later = false
	if err := cl.settle(ctx, db); err != nil {
		return err
	}
	if len(cl.held)+len(cl.state.Timed) > 0 {
		timed := cl.state.Timed
		cl.state.Timed = nil // handOver keeps the ones still to go
		ids := append([]int64(nil), timed...)
		for id := range cl.held {
			ids = append(ids, id)
		}
		rows, err := db.byRowIDs(ctx, ids)
		if err != nil {
			cl.state.Timed = timed
			return err
		}
		here := map[int64]bool{}
		for _, r := range rows {
			here[r.ID] = true
		}
		for _, id := range ids {
			if !here[id] {
				delete(cl.held, id) // deleted before it was complete
				delete(cl.worded, id)
			}
		}
		n, err := cl.handOver(ctx, db, rows)
		if err != nil {
			cl.state.Timed = timed
			return err
		}
		did = n > 0 || len(timed) != len(cl.state.Timed)
	}
	const page = 500
	if ctx.Err() != nil {
		return ctx.Err()
	}
	for ctx.Err() == nil {
		rows, err := db.after(ctx, cl.state.Last, page)
		if err != nil {
			return err
		}
		if len(rows) == 0 {
			break
		}
		if _, err = cl.handOver(ctx, db, rows); err != nil {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		cl.state.Last = rows[len(rows)-1].ID
		cl.save(ctx)
		if len(rows) < page {
			break
		}
	}
	changed, err := cl.handChanges(ctx, db)
	if err != nil {
		return err
	}
	if did || changed || cl.state.Last != before {
		cl.save(ctx)
	}
	return ctx.Err()
}

// isSending: a send is under way in the chat, or ("") in any.
func (cl *Client) isSending(chat string) bool {
	cl.mu.Lock()
	defer cl.mu.Unlock()
	if chat == "" {
		return len(cl.sending) > 0
	}
	return cl.sending[chat] > 0
}

// handOver gives messages to the bridge, or holds the ones that are not complete yet. It returns how many it gave.
func (cl *Client) handOver(ctx context.Context, db *messagesDB, rows []*row) (int, error) {
	files, err := db.files(ctx, rows)
	if err != nil {
		return 0, err
	}
	// Looked up after the rows were read, so a send's own row among them is known to be one.
	if err = cl.settle(ctx, db); err != nil {
		return 0, err
	}
	n := 0
	for _, r := range rows {
		if ctx.Err() != nil {
			return n, ctx.Err()
		}
		since, held := cl.held[r.ID]
		if !held {
			since = time.Now()
		}
		// A chat Hachi is sending in waits: an own message may be that send (once it knows its message, the bridge sees it
		// has it), and the bridge takes nothing for the chat before the send ends, which would stop every other chat here.
		if r.Chat != "" && cl.isSending(r.Chat) {
			cl.held[r.ID], cl.later = since, true
			continue
		}
		// A send whose end is not known yet: shown as that send. When it ends, this row is known to be it.
		if r.FromMe && cl.isOutgoing(r.ID) {
			cl.held[r.ID] = since
			continue
		}
		if r.timed() {
			cl.state.Timed = append(cl.state.Timed, r.ID)
			delete(cl.held, r.ID)
			continue
		}
		filesHere := !r.HasFiles || len(files[r.ID]) > 0 || r.Balloon != ""
		complete := r.Chat != "" && filesHere &&
			(r.Text != "" || r.HasFiles || r.isTapback() || r.groupEvent() || r.Balloon != "" || r.Edited > 0)
		if age := time.Since(since); !complete && age < holdFor {
			cl.held[r.ID] = since
			if r.Chat != "" && !filesHere && r.Text != "" && age >= cl.c.waits.words && !cl.worded[r.ID] {
				cl.worded[r.ID] = true
				cl.give(ctx, r, nil)
				n++
			}
			continue
		}
		delete(cl.held, r.ID)
		worded := cl.worded[r.ID]
		delete(cl.worded, r.ID)
		if r.Chat == "" {
			zerolog.Ctx(ctx).Warn().Int64("row", r.ID).Msg("A message Messages never put in a chat was left out")
			continue
		}
		if worded {
			cl.addFiles(ctx, r, files[r.ID])
		} else {
			cl.give(ctx, r, files[r.ID])
		}
		n++
	}
	return n, nil
}

func (cl *Client) queue(ctx context.Context, what string, evt bridgev2.RemoteEvent) {
	if res := cl.login.QueueRemoteEvent(evt); !res.Success && ctx.Err() == nil {
		zerolog.Ctx(ctx).Warn().Err(res.Error).Str("what", what).Msg("The bridge did not take something from Messages")
	}
}

func (cl *Client) give(ctx context.Context, r *row, files []*file) {
	meta := simplevent.EventMeta{PortalKey: cl.key(r.Chat), Sender: cl.sender(r), Timestamp: r.Date, StreamOrder: r.ID}
	switch {
	case r.groupEvent():
		info, err := cl.info(ctx, r.Chat)
		if err != nil {
			return
		}
		cl.queue(ctx, "group change", &simplevent.ChatResync{EventMeta: meta.WithType(bridgev2.RemoteEventChatResync), ChatInfo: info})
		if cl.note(r) == "" {
			return
		}
		cl.queue(ctx, "note", cl.message(ctx, meta, r, nil))
		if db := cl.c.messages(); !r.FromMe && db != nil {
			// Messages counts no such line as unread.
			if left, err := db.unreadIn(ctx, r.Chat); err == nil && left == 0 {
				cl.readUpTo(ctx, r, cl.me(), time.Now())
			}
		}
	case r.AssocType == pollVote:
	case r.isTapback():
		emoji, removed := r.tapback()
		if emoji == "" && !removed {
			return
		}
		// One tapback a person: a new one takes the place of the old, so they all have the same (empty) ID.
		t := bridgev2.RemoteEventReaction
		if removed {
			t = bridgev2.RemoteEventReactionRemove
		}
		cl.queue(ctx, "tapback", &simplevent.Reaction{EventMeta: meta.WithType(t), TargetMessage: networkid.MessageID(r.target()), Emoji: emoji})
	default:
		if cl.words(r, len(files)) == "" && len(files) == 0 {
			return
		}
		meta.CreatePortal = true
		cl.queue(ctx, "message", cl.message(ctx, meta, r, files))
		if r.Read && !r.FromMe {
			cl.readUpTo(ctx, r, cl.me(), time.Now())
		}
	}
}

func (cl *Client) me() bridgev2.EventSender {
	return bridgev2.EventSender{IsFromMe: true, SenderLogin: cl.login.ID, Sender: selfID}
}

func (cl *Client) message(ctx context.Context, meta simplevent.EventMeta, r *row, files []*file) *simplevent.Message[*row] {
	return &simplevent.Message[*row]{EventMeta: meta.WithType(bridgev2.RemoteEventMessage), Data: r, ID: networkid.MessageID(r.GUID),
		ConvertMessageFunc: func(ctx context.Context, portal *bridgev2.Portal, intent bridgev2.MatrixAPI, r *row) (*bridgev2.ConvertedMessage, error) {
			cm, err := cl.convert(r, files, cl.fileURI(ctx, portal, intent))
			if err == nil && cm == nil {
				err = errors.New("nothing to show")
			}
			if err != nil {
				return nil, err
			}
			// iCloud brings old messages days later and in any order; Messages shows them by date.
			for _, p := range cm.Parts {
				if p.Extra == nil {
					p.Extra = map[string]any{}
				}
				p.Extra[localmatrix.ByDate] = true
			}
			return cm, nil
		}}
}

// addFiles shows a message's files that came after its words were shown.
func (cl *Client) addFiles(ctx context.Context, r *row, files []*file) {
	if len(files) == 0 {
		return
	}
	bare := *r
	bare.Text = ""
	evt := cl.message(ctx, simplevent.EventMeta{PortalKey: cl.key(r.Chat), Sender: cl.sender(r), Timestamp: r.Date, StreamOrder: r.ID}, &bare, files)
	evt.EventMeta = evt.EventMeta.WithType(bridgev2.RemoteEventMessageUpsert)
	evt.HandleExistingFunc = func(_ context.Context, _ *bridgev2.Portal, _ bridgev2.MatrixAPI, existing []*database.Message, _ *row) (bridgev2.UpsertResult, error) {
		for _, m := range existing {
			if m.PartID != textPart {
				return bridgev2.UpsertResult{}, nil
			}
		}
		return bridgev2.UpsertResult{ContinueMessageHandling: true}, nil
	}
	cl.queue(ctx, "files", evt)
}

func (cl *Client) readUpTo(ctx context.Context, r *row, who bridgev2.EventSender, at time.Time) {
	cl.queue(ctx, "read", &simplevent.Receipt{EventMeta: simplevent.EventMeta{Type: bridgev2.RemoteEventReadReceipt, PortalKey: cl.key(r.Chat), Sender: who, Timestamp: at},
		LastTarget: networkid.MessageID(r.GUID)})
}

// handChanges hands over what happened to messages already there: read by the owner in Messages (on any of their
// devices), read by the other person, edited, unsent.
func (cl *Client) handChanges(ctx context.Context, db *messagesDB) (bool, error) {
	// The bridge takes nothing for a chat while it sends: looked at again on the next turn, not waited for.
	if cl.isSending("") {
		cl.later = true
		return false, nil
	}
	now, err := db.unread(ctx)
	if err != nil {
		return false, err
	}
	var read []int64
	for id := range cl.unread {
		if !now[id] {
			read = append(read, id)
		}
	}
	did := len(read) > 0 || len(now) != len(cl.unread)
	newest := map[string]*row{}
	for start := 0; start < len(read); start += 500 {
		rows, err := db.byRowIDs(ctx, read[start:min(len(read), start+500)])
		if err != nil {
			return false, err
		}
		for _, r := range rows {
			if was := newest[r.Chat]; r.Chat != "" && (was == nil || r.ID > was.ID) {
				newest[r.Chat] = r
			}
		}
	}
	for _, r := range newest {
		// Everything read: up to the chat's last line, also one Messages does not count (someone joined).
		if left, err := db.unreadIn(ctx, r.Chat); err != nil {
			return false, err
		} else if left == 0 {
			if last, err := db.newest(ctx, r.Chat); err != nil {
				return false, err
			} else if last != nil && last.ID <= cl.state.Last && cl.held[last.ID].IsZero() {
				r = last
			}
		}
		cl.readUpTo(ctx, r, cl.me(), time.Now())
	}
	cl.unread = now

	since := cl.state.Since - changesBack.Nanoseconds()
	rows, err := db.changed(ctx, since)
	if err != nil {
		return did, err
	}
	for _, r := range rows {
		if ctx.Err() != nil {
			return did, ctx.Err()
		}
		if r.Chat == "" || r.ID > cl.state.Last || cl.held[r.ID] != (time.Time{}) {
			continue
		}
		if r.Edited > since && cl.changes["e"+r.GUID] != r.Edited {
			cl.changes["e"+r.GUID] = r.Edited
			did = true
			files, err := db.files(ctx, []*row{r})
			if err != nil {
				return did, err
			}
			cl.giveEdit(ctx, r, len(files[r.ID]) > 0)
		}
		if r.FromMe && r.ReadAt > since && r.Style == styleDM && cl.changes["r"+r.GUID] != r.ReadAt {
			cl.changes["r"+r.GUID] = r.ReadAt
			did = true
			cl.readUpTo(ctx, r, bridgev2.EventSender{Sender: networkid.UserID(normalHandle(r.Chat))}, appleTime(r.ReadAt))
		}
		cl.state.Since = max(cl.state.Since, r.Edited, r.ReadAt)
	}
	for k, at := range cl.changes {
		if at < cl.state.Since-2*changesBack.Nanoseconds() {
			delete(cl.changes, k)
		}
	}
	return did, nil
}

// giveEdit hands over a message's new words, or that it was unsent (Messages empties it).
func (cl *Client) giveEdit(ctx context.Context, r *row, files bool) {
	meta := simplevent.EventMeta{PortalKey: cl.key(r.Chat), Sender: cl.sender(r), Timestamp: appleTime(r.Edited)}
	if r.Text == "" && !files {
		cl.queue(ctx, "unsent", &simplevent.MessageRemove{EventMeta: meta.WithType(bridgev2.RemoteEventMessageRemove), TargetMessage: networkid.MessageID(r.GUID)})
		return
	}
	cl.queue(ctx, "edit", &simplevent.Message[*row]{EventMeta: meta.WithType(bridgev2.RemoteEventEdit), Data: r, ID: networkid.MessageID(r.GUID), TargetMessage: networkid.MessageID(r.GUID),
		ConvertEditFunc: func(ctx context.Context, portal *bridgev2.Portal, intent bridgev2.MatrixAPI, existing []*database.Message, r *row) (*bridgev2.ConvertedEdit, error) {
			for _, part := range existing {
				if part.PartID == textPart {
					return &bridgev2.ConvertedEdit{ModifiedParts: []*bridgev2.ConvertedEditPart{{Part: part, Type: event.EventMessage,
						Content: &event.MessageEventContent{MsgType: event.MsgText, Body: cl.words(r, 0)}}}}, nil
				}
			}
			return nil, fmt.Errorf("%w: no words to edit", bridgev2.ErrIgnoringRemoteEvent)
		}})
}

// fileURI is a file's address: a reference, or (with direct media off) a copy.
func (cl *Client) fileURI(ctx context.Context, portal *bridgev2.Portal, intent bridgev2.MatrixAPI) func(*file) (string, error) {
	return func(f *file) (string, error) {
		if cl.c.direct {
			u, err := cl.c.br.Matrix.GenerateContentURI(ctx, networkid.MediaID(f.GUID))
			return string(u), err
		}
		db := cl.c.messages()
		if db == nil {
			return "", errNoAccess
		}
		rd, mime, size, err := cl.c.open(ctx, db, f)
		if err != nil {
			return "", err
		}
		defer rd.Close()
		data := make([]byte, 0, size)
		if data, err = readAll(rd, data); err != nil {
			return "", err
		}
		_, name := f.shown()
		u, _, err := intent.UploadMedia(ctx, portal.MXID, data, name, mime)
		return string(u), err
	}
}

// chats and people

func (cl *Client) info(ctx context.Context, chat string) (*bridgev2.ChatInfo, error) {
	db := cl.c.messages()
	if db == nil {
		return nil, errNoAccess
	}
	c, err := db.chat(ctx, chat)
	if err != nil {
		return nil, err
	}
	return cl.chatInfo(c), nil
}

func (cl *Client) GetChatInfo(ctx context.Context, portal *bridgev2.Portal) (*bridgev2.ChatInfo, error) {
	return cl.info(ctx, string(portal.ID))
}

func (cl *Client) chatInfo(c *chatInfo) *bridgev2.ChatInfo {
	members := bridgev2.ChatMemberMap{}
	members.Set(bridgev2.ChatMember{EventSender: bridgev2.EventSender{IsFromMe: true, SenderLogin: cl.login.ID, Sender: selfID}, Membership: event.MembershipJoin})
	for _, h := range c.People {
		members.Set(bridgev2.ChatMember{EventSender: bridgev2.EventSender{Sender: networkid.UserID(h)}, Membership: event.MembershipJoin, UserInfo: cl.userInfo(h)})
	}
	out := &bridgev2.ChatInfo{Members: &bridgev2.ChatMemberList{IsFull: true, MemberMap: members, TotalMemberCount: len(members)}, CanBackfill: true}
	t := database.RoomTypeDefault
	if c.Style == styleDM && len(c.People) == 1 {
		t = database.RoomTypeDM
		out.Members.OtherUserID = networkid.UserID(c.People[0])
	} else {
		name := c.Name
		out.Name = &name
	}
	out.Type = &t
	return out
}

func (cl *Client) userInfo(handle string) *bridgev2.UserInfo {
	name := cl.book().name(handle)
	if name == "" {
		name = handle
	}
	return &bridgev2.UserInfo{Name: &name, Identifiers: identifiers(handle)}
}

func (cl *Client) GetUserInfo(ctx context.Context, ghost *bridgev2.Ghost) (*bridgev2.UserInfo, error) {
	if ghost.ID == selfID {
		return nil, nil
	}
	return cl.userInfo(string(ghost.ID)), nil
}

// readBook reads the owner's Contacts when they changed, and gives the people already in chats their new names.
func (cl *Client) readBook(ctx context.Context) {
	stamp := contactsStamp(cl.c.contacts, cl.c.namesFile())
	if cl.book() != nil && stamp.Equal(cl.stamp) {
		return
	}
	first := cl.book() == nil
	b := readContacts(ctx, cl.c.contacts, cl.c.namesFile())
	cl.stamp = stamp
	cl.mu.Lock()
	cl.names = b
	cl.mu.Unlock()
	zerolog.Ctx(ctx).Info().Int("addresses", len(b.exact)).Bool("first", first).Msg("Read Contacts")
	rows, err := cl.c.br.DB.Query(ctx, `SELECT id, name FROM ghost WHERE bridge_id = $1`, cl.c.br.ID)
	if err != nil {
		zerolog.Ctx(ctx).Err(err).Msg("Failed to list people")
		return
	}
	var renamed []string
	for rows.Next() {
		var id, name string
		if rows.Scan(&id, &name) == nil && id != string(selfID) && *cl.userInfo(id).Name != name {
			renamed = append(renamed, id)
		}
	}
	_ = rows.Close()
	for _, id := range renamed {
		if ghost, err := cl.c.br.GetGhostByID(ctx, networkid.UserID(id)); err == nil && ghost != nil {
			ghost.UpdateInfo(ctx, cl.userInfo(id))
		}
	}
}

// FetchMessages reads a chat's history from the database, which has all of it.
func (cl *Client) FetchMessages(ctx context.Context, p bridgev2.FetchMessagesParams) (*bridgev2.FetchMessagesResponse, error) {
	db := cl.c.messages()
	if db == nil {
		return nil, errNoAccess
	}
	chat, err := db.chat(ctx, string(p.Portal.ID))
	if err != nil {
		return nil, err
	}
	var before, after *place
	switch {
	case p.Forward && p.AnchorMessage != nil:
		after = &place{date: toApple(p.AnchorMessage.Timestamp), id: 1 << 62}
	case p.Cursor != "":
		before = &place{}
		if _, err = fmt.Sscanf(string(p.Cursor), "%d:%d", &before.date, &before.id); err != nil {
			return nil, fmt.Errorf("history cursor: %w", err)
		}
	case p.AnchorMessage != nil:
		before = &place{date: toApple(p.AnchorMessage.Timestamp)}
	}
	rows, places, err := db.history(ctx, chat, before, after, p.Count)
	if err != nil {
		return nil, err
	}
	out := &bridgev2.FetchMessagesResponse{Forward: p.Forward, HasMore: !p.Forward && len(rows) >= p.Count, AggressiveDeduplication: true}
	if len(rows) == 0 {
		return out, nil
	}
	out.Cursor = networkid.PaginationCursor(fmt.Sprintf("%d:%d", places[0].date, places[0].id))
	files, err := db.files(ctx, rows)
	if err != nil {
		return nil, err
	}
	reactions, err := cl.reactions(ctx, db, rows)
	if err != nil {
		return nil, err
	}
	unread := false
	for _, r := range rows {
		if !r.FromMe && !r.Read && !r.groupEvent() {
			unread = true
		}
		if r.timed() || r.AssocType == pollVote || cl.isOutgoing(r.ID) {
			continue
		}
		cm, err := cl.convert(r, files[r.ID], cl.fileURI(ctx, p.Portal, cl.c.br.Bot))
		if err != nil {
			zerolog.Ctx(ctx).Warn().Err(err).Msg("A message of the history could not be converted")
			continue
		} else if cm == nil {
			continue
		}
		out.Messages = append(out.Messages, &bridgev2.BackfillMessage{ConvertedMessage: cm, Sender: cl.sender(r), ID: networkid.MessageID(r.GUID), Timestamp: r.Date, StreamOrder: r.ID, Reactions: reactions[r.GUID]})
	}
	out.MarkRead = p.Forward && !unread
	return out, nil
}

// reactions are the tapbacks a page of messages has now: each person's last one, unless they took it back.
func (cl *Client) reactions(ctx context.Context, db *messagesDB, rows []*row) (map[string][]*bridgev2.BackfillReaction, error) {
	guids := make([]string, len(rows))
	for i, r := range rows {
		guids[i] = r.GUID
	}
	all, err := db.reactions(ctx, guids)
	if err != nil {
		return nil, err
	}
	type of struct{ msg, who string }
	last := map[of]*row{}
	var order []of
	for _, r := range all {
		k := of{r.target(), r.Handle}
		if last[k] == nil {
			order = append(order, k)
		}
		last[k] = r
	}
	out := map[string][]*bridgev2.BackfillReaction{}
	for _, k := range order {
		if emoji, removed := last[k].tapback(); emoji != "" && !removed {
			out[k.msg] = append(out[k.msg], &bridgev2.BackfillReaction{Sender: cl.sender(last[k]), Emoji: emoji, Timestamp: last[k].Date})
		}
	}
	return out, nil
}

func (cl *Client) GetCapabilities(ctx context.Context, portal *bridgev2.Portal) *event.RoomFeatures {
	file := &event.FileFeatures{MimeTypes: map[string]event.CapabilitySupportLevel{"*/*": event.CapLevelFullySupported},
		Caption: event.CapLevelDropped, // the words are a message of their own in Messages: the outbox sends them after the file
		MaxSize: 100 << 20}
	// Without Reply the bridge library takes the quote off before this connector sees the message.
	id, reply := "im.hachi.imessage.1", event.CapLevelDropped
	if cl.c.hands != nil {
		id, reply = "im.hachi.imessage.2", event.CapLevelFullySupported
	}
	return &event.RoomFeatures{
		ID: id, Reply: reply,
		File: event.FileFeatureMap{event.MsgImage: file, event.MsgVideo: file, event.MsgAudio: file, event.MsgFile: file,
			event.CapMsgVoice: file, event.CapMsgGIF: file, event.CapMsgSticker: file},
	}
}

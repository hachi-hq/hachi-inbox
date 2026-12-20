package connector

// Hachi (task #544): X message sends whose outcome is unknown.
//
// Before a message goes to X, its request ID is saved against the original Matrix event (one key per request in the
// bridge's key-value store). The link is cleared once X confirms or definitely refuses the send. When X's answer is
// lost (twittermeow.ErrSendOutcomeUnknown), the send is not replayed and stays pending: X's echo of the message carries
// the request ID as its transaction ID, and bridgev2 points it at the original event, so the message stays one row.
// bridgev2 keeps pending entries in memory only, so after a restart an echo from the account owner whose request ID is
// still saved first restores the pending entry (live echoes and forward catch-up alike).
//
// Hachi Bridge runs portals without an event loop (PortalEventBuffer 0), so bridgev2's own outgoing timeouts never
// run: a send that gets no echo in time is reported here, as an uncertain timeout (Hachi Bridge: UNKNOWN_OUTCOME, never
// resent). Its pending entry stays, so a later echo still confirms the original message. After unconfirmedSendMaxAge
// the entry and the saved link are dropped.
//
// X Chat conversation catch-up runs outside the portal lock, so it can meet the echo while the send is still waiting for
// X's answer. bridgev2 then drops the echo (the send's ignore entry). If X's answer is then lost or reads as a refusal,
// the send would wait for (or give up on) an echo that already came, so the echo is noted here and confirms the send at
// once.
//
// Known gaps (nothing is ever resent through them):
//   - The timer that drops a link after unconfirmedSendMaxAge lives in memory. If the bridge restarts before then and
//     the send's echo never comes, its link stays in the key-value store (there is no sweep); it is dropped when an
//     echo with that request ID next arrives.
//   - If bridgev2 fails to save a confirmed message and X never delivers its echo again, X's ID for the message has no
//     row (an edit or delete of it from X is not bridged), and its link stays the same way (its entry in memory too,
//     until the bridge restarts).
//
// The link is cleared only once bridgev2 saved the confirmed message (PostSave for X's own confirmation; once the
// original's row exists for a matched echo, since bridgev2 runs the echo handler before it saves), so a crash or a
// failed save leaves it for the echo. A live echo restores the send only when bridgev2 reads its transaction ID
// (ownEcho), under the portal lock, where no send of the chat is between X's answer and bridgev2's save: if the
// original's row exists by then, nothing is restored and bridgev2 drops the echo as a duplicate; if the save failed,
// the echo is matched to the original and saved for it. Forward catch-up restores while it fetches. bridgev2's own runs
// under the portal lock; X Chat's gap catch-up does not, so for a send X confirmed it restores in the chat's turn
// (underPortalLock), after bridgev2's save of the send. A matched echo whose message has a row by then is not saved
// again (echoMatched). A confirmation counts only when it is the send
// itself: the owner's message, in this chat, with this request ID (confirmedSendIdentity, xchatSendMismatch).
//
// An echo with the send's request ID proves which message the send is, even when X's message already has a row: the
// send's own (saved, but the link or Hachi Bridge's status not cleared yet), or a copy from a delivery of the echo
// without the request ID. The send is then reported sent, and a copy is merged into it (adoptEcho). X's row for a send's
// event is that proof too, so at start Hachi Bridge settles a send X confirmed as sent instead of failing it
// (TwitterConnector.HachiSendConfirmed).

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/rs/zerolog"
	"go.mau.fi/util/ptr"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/bridgev2/simplevent"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"

	"go.mau.fi/mautrix-twitter/pkg/twittermeow/data/payload"
	"go.mau.fi/mautrix-twitter/pkg/twittermeow/data/types"
)

const (
	unconfirmedSendKeyPrefix = "hachi_x_send:"
	// A saved link older than this is dropped instead of restored.
	unconfirmedSendMaxAge = 7 * 24 * time.Hour
	unconfirmedSendNotice = "X did not confirm this message. It may or may not have been sent."
)

// unconfirmedSendEchoTimeout is how long a send X did not confirm waits for its echo before it is reported.
var unconfirmedSendEchoTimeout = 3 * time.Minute

// unconfirmedSend is the saved link from a request ID to the event that asked for the send.
type unconfirmedSend struct {
	PortalID  networkid.PortalID    `json:"portal_id"`
	Receiver  networkid.UserLoginID `json:"receiver,omitempty"`
	EventID   id.EventID            `json:"event_id"`
	Sender    id.UserID             `json:"sender"`
	MsgType   event.MessageType     `json:"msgtype,omitempty"`
	Timestamp int64                 `json:"ts"`
}

// sendInFlight is a send of this run whose saved link is not cleared yet.
type sendInFlight struct {
	// portal is the chat the send is for: an echo with its request ID counts only there.
	portal networkid.PortalKey
	mu     sync.Mutex
	// ignoring: bridgev2 drops an echo of the send (its ignore entry) while it waits for X's answer.
	ignoring bool
	// awaiting: X's answer was lost and the send waits for its echo.
	awaiting bool
	// seen: an echo catch-up met while ignoring, so bridgev2 dropped it.
	seen *seenEcho
	// confirmedAt: when X confirmed the send. bridgev2 saves it next, under the portal lock; PostSave clears the entry,
	// so an entry still confirmed under that lock is one whose save failed.
	confirmedAt time.Time
	// release drops bridgev2's pending entry of a send waiting for its echo (awaitEcho, or a restore), for catch-up to
	// confirm the send itself (takeOverWaiting).
	release func()
}

type seenEcho struct {
	id networkid.MessageID
	ts time.Time
}

func (tc *TwitterClient) inFlight(requestID string) *sendInFlight {
	if v, ok := tc.sendsInFlight.Load(requestID); ok {
		return v.(*sendInFlight)
	}
	return nil
}

func unconfirmedSendKey(login networkid.UserLoginID, requestID string) database.Key {
	return database.Key(unconfirmedSendKeyPrefix + string(login) + ":" + requestID)
}

// echoTransactionID is the transaction ID an X echo carries: the request ID, only for the account owner's own messages,
// so a message from anyone else can never be matched to (and consume) one of the owner's pending sends.
func (tc *TwitterClient) echoTransactionID(senderID, requestID string) networkid.TransactionID {
	if requestID == "" || MakeUserLoginID(senderID) != tc.userLogin.ID {
		return ""
	}
	return networkid.TransactionID(requestID)
}

// backfillTransactionID is the transaction ID of a backfilled message. bridgev2 matches pending sends in forward
// catch-up only, so there an own message with a request ID carries it (restoring the send first). bridgev2's own
// catch-up runs under the portal lock; X Chat's gap catch-up does not (outsidePortalLock), so a send it may only restore
// in the chat's turn (restorePendingSend) it restores there. The echo of a send that waits for it, whose message already
// has a row (a copy), confirms the send here (takeOverWaiting): bridgev2's catch-up drops it as a duplicate before it
// matches it to the send. An echo catch-up skips (catchUpSkipped) is matched the same way.
func (tc *TwitterClient) backfillTransactionID(ctx context.Context, portalKey networkid.PortalKey, forward bool, senderID, requestID, messageID string, ts time.Time) networkid.TransactionID {
	if forward {
		if txnID := tc.echoTransactionID(senderID, requestID); txnID != "" {
			if ctx == nil {
				ctx = context.Background()
			}
			tc.noteEcho(portalKey, requestID, MakeMessageID(messageID), ts)
			locked := ctx.Value(outsidePortalLockKey{}) == nil
			if tc.restorePendingSend(ctx, portalKey, txnID, messageID, locked) {
				tc.underPortalLock(ctx, portalKey, func() { tc.restorePendingSend(ctx, portalKey, txnID, messageID, true) })
			} else if messageID != "" && tc.waitingFor(portalKey, requestID) && tc.hasRow(ctx, portalKey.Receiver, MakeMessageID(messageID)) {
				tc.inChatsTurn(ctx, portalKey, locked, func() { tc.takeOverWaiting(ctx, portalKey, txnID, messageID) })
			}
			return txnID
		}
	}
	return networkid.TransactionID(messageID)
}

// catchUpSkipped is for an owner's message forward catch-up skips without converting it: at or before its anchor, so
// bridgev2 never sees it. If it is the echo of a send of this run or a saved one (its request ID) and X's message
// already has a row (a copy bridged before the request ID was known, or the send's own), it still proves the send: it is
// matched in the chat's turn as backfillTransactionID would (takeOverWaiting, or restorePendingSend, which finds the
// row). Without a row nothing is done: a message catch-up does not bridge is left to the echo's next delivery.
func (tc *TwitterClient) catchUpSkipped(ctx context.Context, portalKey networkid.PortalKey, forward bool, senderID, requestID, messageID string) {
	txnID := tc.echoTransactionID(senderID, requestID)
	if !forward || txnID == "" || messageID == "" {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if tc.inFlight(requestID) == nil {
		if raw, err := tc.connector.br.DB.KV.GetWithError(ctx, unconfirmedSendKey(tc.userLogin.ID, requestID)); err != nil || raw == "" {
			return // no send of this request ID (sql.ErrNoRows), or one that cannot be read now
		}
	}
	if row, err := tc.connector.br.DB.Message.GetFirstPartByID(ctx, portalKey.Receiver, MakeMessageID(messageID)); err != nil || row == nil {
		return
	}
	tc.inChatsTurn(ctx, portalKey, ctx.Value(outsidePortalLockKey{}) == nil, func() {
		if tc.waitingFor(portalKey, requestID) {
			tc.takeOverWaiting(ctx, portalKey, txnID, messageID)
		} else {
			tc.restorePendingSend(ctx, portalKey, txnID, messageID, true)
		}
	})
}

// inChatsTurn runs fn now if the caller holds the portal lock (locked), else in the chat's turn (underPortalLock).
func (tc *TwitterClient) inChatsTurn(ctx context.Context, portalKey networkid.PortalKey, locked bool, fn func()) {
	if locked {
		fn()
	} else {
		tc.underPortalLock(ctx, portalKey, fn)
	}
}

// outsidePortalLockKey marks the context of a catch-up that holds no portal lock (X Chat's gap catch-up). bridgev2's
// own forward catch-up runs under the lock, after any save of the chat's sends.
type outsidePortalLockKey struct{}

func outsidePortalLock(ctx context.Context) context.Context {
	return context.WithValue(ctx, outsidePortalLockKey{}, true)
}

// portalLockWait bounds how long underPortalLock waits for the chat's turn.
var portalLockWait = 30 * time.Second

// underPortalLock runs fn in the chat's turn: bridgev2 handles a portal's events one at a time, under its lock (Hachi
// Bridge: PortalEventBuffer 0, in the goroutine that queues the event), and a remote event's PreHandleWithResult runs
// in that turn. So fn runs after the event the chat is handling now, a send and its save included. Only for a caller
// that holds no portal lock. fn runs without the lock if bridgev2 drops the event first (no room yet, the bridge
// stopping) or the chat is still busy after portalLockWait; it does not run here once ctx is done (the caller is
// stopping, and so is a turn that comes later: its database reads fail with ctx).
func (tc *TwitterClient) underPortalLock(ctx context.Context, portalKey networkid.PortalKey, fn func()) {
	var once sync.Once
	run := func() { once.Do(fn) }
	done := make(chan struct{})
	go func() {
		defer close(done)
		tc.userLogin.QueueRemoteEvent(&portalTurn{key: portalKey, run: run})
	}()
	var stopping <-chan struct{}
	if ctx != nil {
		stopping = ctx.Done()
	}
	select {
	case <-done:
	case <-stopping:
		return
	case <-time.After(portalLockWait):
		zerolog.Ctx(ctx).Warn().Str("portal_id", string(portalKey.ID)).Msg("Chat still busy, restoring an X send without waiting for its turn")
	}
	run()
}

// portalTurn is a remote event that only runs its function in the chat's turn (underPortalLock); bridgev2 then ignores
// it.
type portalTurn struct {
	key networkid.PortalKey
	run func()
}

var _ bridgev2.RemotePreHandlerWithResult = (*portalTurn)(nil)

func (e *portalTurn) GetType() bridgev2.RemoteEventType { return bridgev2.RemoteEventUnknown }
func (e *portalTurn) GetPortalKey() networkid.PortalKey { return e.key }
func (e *portalTurn) GetSender() bridgev2.EventSender   { return bridgev2.EventSender{} }
func (e *portalTurn) AddLogContext(c zerolog.Context) zerolog.Context {
	return c.Str("hachi_x", "send restore turn")
}
func (e *portalTurn) PreHandleWithResult(context.Context, *bridgev2.Portal) *bridgev2.EventHandlingResult {
	e.run()
	res := bridgev2.EventHandlingResultIgnored
	return &res
}

// rememberSend saves the request ID against the original event. It runs before the send goes to X, so a restart
// after X took the message (but before its answer) can still match the echo. If it can't be saved, nothing is sent.
func (tc *TwitterClient) rememberSend(ctx context.Context, msg *bridgev2.MatrixMessage, requestID string) error {
	rec := unconfirmedSend{
		PortalID:  msg.Portal.ID,
		Receiver:  msg.Portal.Receiver,
		EventID:   msg.Event.ID,
		Sender:    msg.Event.Sender,
		Timestamp: msg.Event.Timestamp,
	}
	if msg.Content != nil {
		rec.MsgType = msg.Content.MsgType
	}
	if rec.Timestamp == 0 {
		rec.Timestamp = time.Now().UnixMilli()
	}
	raw, _ := json.Marshal(&rec)
	if err := tc.connector.br.DB.KV.SetWithError(ctx, unconfirmedSendKey(tc.userLogin.ID, requestID), string(raw)); err != nil {
		return fmt.Errorf("couldn't save the message before sending it to X: %w", err)
	}
	tc.sendsInFlight.Store(requestID, &sendInFlight{portal: msg.Portal.PortalKey})
	return nil
}

// forgetSend clears the saved link once X confirmed or definitely refused the send (or its echo was matched). The
// saved link goes first, so restorePendingSend never finds it without the send in memory, except once the send is
// confirmed: a matched echo's entry goes at once (echoMatched), and forgetSend runs once the message is saved.
func (tc *TwitterClient) forgetSend(ctx context.Context, requestID string) {
	if err := tc.connector.br.DB.KV.DeleteWithError(ctx, unconfirmedSendKey(tc.userLogin.ID, requestID)); err != nil {
		zerolog.Ctx(ctx).Warn().Err(err).Str("request_id", requestID).Msg("Failed to clear the request ID of an X send")
	}
	tc.sendsInFlight.Delete(requestID)
}

// settleSend clears the saved link unless the send's outcome is unknown. For a send X confirmed, the saved link stays
// until bridgev2 saved the message (PostSave): a restart before that must still match the echo to the original.
func (tc *TwitterClient) settleSend(ctx context.Context, requestID string, resp *bridgev2.MatrixMessageResponse, err error) {
	if err == nil && resp != nil {
		if resp.Pending {
			return
		}
		if resp.DB != nil {
			// Confirmed: a new entry stops the send's timers. PostSave never runs if the save fails, and then the link
			// stays for the echo, which is matched to the original (see the top of this file).
			if s := tc.inFlight(requestID); s != nil {
				tc.sendsInFlight.Store(requestID, &sendInFlight{portal: s.portal, confirmedAt: time.Now()})
			}
			postSave := resp.PostSave
			resp.PostSave = func(ctx context.Context, saved *database.Message) {
				if postSave != nil {
					postSave(ctx, saved)
				}
				tc.forgetSend(ctx, requestID)
			}
			return
		}
	}
	tc.forgetSend(ctx, requestID)
}

// ignoreEcho is AddPendingToIgnore for an X Chat send waiting for X's answer.
func (tc *TwitterClient) ignoreEcho(msg *bridgev2.MatrixMessage, txnID networkid.TransactionID) {
	if s := tc.inFlight(string(txnID)); s != nil {
		s.mu.Lock()
		s.ignoring = true
		s.mu.Unlock()
	}
	msg.AddPendingToIgnore(txnID)
}

// stopIgnoringEcho undoes ignoreEcho once X refused the send. If catch-up already met the send's echo (and bridgev2
// dropped it), X has the message after all: it returns true and leaves the entry, and the caller confirms the send
// through awaitEcho. Under the send's lock, so an echo is either noted before this or no longer ignored after it.
func (tc *TwitterClient) stopIgnoringEcho(msg *bridgev2.MatrixMessage, txnID networkid.TransactionID) (echoSeen bool) {
	s := tc.inFlight(string(txnID))
	if s == nil {
		msg.RemovePending(txnID)
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.seen != nil {
		return true
	}
	s.ignoring = false
	msg.RemovePending(txnID)
	return false
}

// noteEcho records an echo that catch-up met while bridgev2 still ignores it (see the top of this file). Only an echo in
// the send's own chat counts: bridgev2 keeps pending entries per chat, so one elsewhere is a message of its own.
func (tc *TwitterClient) noteEcho(portalKey networkid.PortalKey, requestID string, id networkid.MessageID, ts time.Time) {
	s := tc.inFlight(requestID)
	if s == nil || id == "" || s.portal != portalKey {
		return
	}
	s.mu.Lock()
	if s.ignoring && !s.awaiting && s.seen == nil {
		s.seen = &seenEcho{id: id, ts: ts}
	}
	s.mu.Unlock()
}

// awaitEcho keeps a send whose outcome is unknown pending under its request ID instead of failing it. If its echo was
// already dropped while the send waited for X, that echo confirms the send now.
func (tc *TwitterClient) awaitEcho(ctx context.Context, msg *bridgev2.MatrixMessage, dbMsg *database.Message, txnID networkid.TransactionID, sendErr error) (*bridgev2.MatrixMessageResponse, error) {
	requestID := string(txnID)
	var seen *seenEcho
	s := tc.inFlight(requestID)
	if s != nil {
		// Under the lock, so an echo is either noted before this (and dropped by the ignore entry, which stays) or
		// matched by the pending entry after it.
		s.mu.Lock()
		if seen = s.seen; seen == nil {
			s.awaiting = true
			s.release = func() { msg.RemovePending(txnID) }
			msg.AddPendingToSave(dbMsg, txnID, tc.echoMatched(msg.Portal, requestID)) // replaces the X Chat ignore entry, if any
		}
		s.mu.Unlock()
	} else {
		msg.AddPendingToSave(dbMsg, txnID, tc.echoMatched(msg.Portal, requestID))
	}
	log := zerolog.Ctx(ctx).With().Err(sendErr).Str("request_id", requestID).Logger()
	if seen != nil {
		log.Info().Str("message_id", string(seen.id)).Msg("X did not confirm the send, but its echo already came, so X has it")
		dbMsg.ID = seen.id
		if !seen.ts.IsZero() {
			dbMsg.Timestamp = seen.ts
		}
		return &bridgev2.MatrixMessageResponse{DB: dbMsg, RemovePending: txnID}, nil
	}
	log.Warn().Msg("X did not confirm the send, waiting for its echo instead of sending again")
	tc.reportUnechoed(msg.Event, msg.Portal.Bridge, func() { msg.RemovePending(txnID) }, requestID, s)
	return &bridgev2.MatrixMessageResponse{DB: dbMsg, Pending: true}, nil
}

// reportUnechoed reports a send still waiting for its echo after unconfirmedSendEchoTimeout, and drops it (with
// release) after unconfirmedSendMaxAge. s is the send's entry as awaitEcho left it: once the echo is matched (or the
// send dropped), the entry is another one and nothing is reported.
func (tc *TwitterClient) reportUnechoed(evt *event.Event, br *bridgev2.Bridge, release func(), requestID string, s *sendInFlight) {
	waiting := func() bool { return s != nil && tc.inFlight(requestID) == s }
	time.AfterFunc(unconfirmedSendEchoTimeout, func() {
		if !waiting() {
			return
		}
		ctx := tc.userLogin.Log.WithContext(context.Background())
		status := bridgev2.ErrRemoteEchoTimeout.WithMessage(unconfirmedSendNotice)
		br.Matrix.SendMessageStatus(ctx, &status, bridgev2.StatusEventInfoFromEvent(evt))
		time.AfterFunc(unconfirmedSendMaxAge, func() {
			if waiting() {
				release()
				tc.forgetSend(ctx, requestID)
			}
		})
	})
}

// echoMatched runs when the echo confirmed the send, under the portal lock. bridgev2 calls it before it saves the
// message (and before it looks for an existing row), so the saved link is cleared only once the original's row exists
// (a restart or a failed save still matches the echo's next delivery to the original). A message that has a row by now
// is not saved again (adoptEcho), and bridgev2 reports the send as sent.
func (tc *TwitterClient) echoMatched(portal *bridgev2.Portal, requestID string) bridgev2.RemoteEchoHandler {
	return func(_ bridgev2.RemoteMessage, matched *database.Message) (bool, error) {
		ctx := tc.userLogin.Log.WithContext(context.Background())
		tc.sendsInFlight.Delete(requestID) // confirmed: this stops the send's timers
		if matched == nil || matched.ID == "" {
			// No message ID to look the row up by: clear the link now.
			tc.forgetSend(ctx, requestID)
			return true, nil
		}
		// matched.MXID is the original event (bridgev2 fills it in from the send's event).
		switch tc.adoptEcho(ctx, portal, matched.ID, matched.MXID) {
		case adoptNoRow:
			go tc.forgetOnceSaved(portal.Receiver, matched.ID, matched.MXID, requestID)
			return true, nil
		case adoptFailed:
			// The link stays, so the echo's next delivery (or the next start) finishes this. Until then the send reads as
			// one X did not confirm (UNKNOWN_OUTCOME), never as still sending.
			return false, bridgev2.ErrRemoteEchoTimeout.WithMessage(unconfirmedSendNotice)
		default:
			tc.forgetSend(ctx, requestID)
			return false, nil
		}
	}
}

// bridgedCopies is Hachi Bridge's Matrix side (localmatrix): the owner's messages the bridge put in a room from X,
// which it can hide.
type bridgedCopies interface {
	BridgedCopy(ctx context.Context, roomID id.RoomID, eventID id.EventID) (bool, error)
	HideBridgedCopy(ctx context.Context, roomID id.RoomID, eventID id.EventID) error
}

const echoCopyKeyPrefix = "hachi_x_copy:"

// echoCopy is a merge adoptEcho has not finished: X's message is the send's (event) now, and its copy is still shown.
type echoCopy struct {
	RoomID id.RoomID  `json:"room_id"`
	Copy   id.EventID `json:"copy"`
}

func echoCopyKey(send id.EventID) database.Key { return database.Key(echoCopyKeyPrefix + string(send)) }

type adoptResult int

const (
	// adoptNoRow: X's message has no row yet; bridgev2 saves it for the send.
	adoptNoRow adoptResult = iota
	// adoptSent: its row is the send's (it was, or it is now): the send is confirmed.
	adoptSent
	// adoptKept: its row is another event that is not merged (see adoptEcho). The send is confirmed; the copy stays.
	adoptKept
	// adoptFailed: reading or writing failed. The echo's next delivery or the next start tries again.
	adoptFailed
)

// adoptEcho runs once an echo proved it is the send of the event original: the account owner's message, in the send's
// chat (portal), with the send's saved request ID, and with X's ID for the message (msgID). If X's message already has a
// row for another event, that is the same message bridged before its request ID was known (X delivered the echo without
// it first). The row is then pointed at the send and the copy hidden, so the message is one row, the send's. Only a
// copy of one part, in this chat, that the bridge put there as the owner's message (never a send through Hachi
// Bridge) is merged, and only while the send has no other X message; anything else stays as it is. A repeat the owner
// sent on purpose is another X message, with its own ID, and never meets this.
//
// The row and a record of the copy are written in one transaction, and the record is cleared once the copy is hidden:
// a stop in between is finished by the next start (TwitterConnector.HachiSendConfirmed) or the echo's next delivery.
func (tc *TwitterClient) adoptEcho(ctx context.Context, portal *bridgev2.Portal, msgID networkid.MessageID, original id.EventID) adoptResult {
	log := zerolog.Ctx(ctx).With().Str("message_id", string(msgID)).Stringer("event_id", original).Logger()
	db := tc.connector.br.DB
	parts, err := db.Message.GetAllPartsByID(ctx, portal.Receiver, msgID)
	if err != nil {
		log.Warn().Err(err).Msg("Failed to look up the row of an X send's echo")
		return adoptFailed
	} else if len(parts) == 0 {
		return adoptNoRow
	}
	row := parts[0]
	if row.MXID == original {
		// The send's own row, or one an unfinished merge pointed at it.
		if err = tc.connector.hideEchoCopy(ctx, original); err != nil {
			log.Warn().Err(err).Msg("Failed to finish merging a copy into an X send")
			return adoptFailed
		}
		return adoptSent
	}
	copies, _ := tc.connector.br.Matrix.(bridgedCopies)
	var reason string
	switch {
	case copies == nil:
		reason = "no way to hide it"
	case len(parts) != 1:
		reason = "it has more than one part"
	case row.Room != portal.PortalKey:
		reason = "it is in another chat"
	}
	if reason == "" {
		if other, err := db.Message.GetPartByMXID(ctx, original); err != nil {
			log.Warn().Err(err).Msg("Failed to look up the row of an X send")
			return adoptFailed
		} else if other != nil {
			reason = "the send has another X message"
		}
	}
	if reason == "" {
		if isCopy, err := copies.BridgedCopy(ctx, portal.MXID, row.MXID); err != nil {
			log.Warn().Err(err).Msg("Failed to check the earlier copy of an X send's echo")
			return adoptFailed
		} else if !isCopy {
			reason = "it is not a copy of the owner's message the bridge put there"
		}
	}
	copyID := row.MXID
	if reason != "" {
		log.Warn().Stringer("copy_event_id", copyID).Str("reason", reason).
			Msg("Echo of an X send is already bridged as its own message, not merging it")
		return adoptKept
	}
	raw, _ := json.Marshal(&echoCopy{RoomID: portal.MXID, Copy: copyID})
	row.MXID = original
	err = db.DoTxn(ctx, nil, func(ctx context.Context) error {
		if err := db.Message.Update(ctx, row); err != nil {
			return err
		}
		return db.KV.SetWithError(ctx, echoCopyKey(original), string(raw))
	})
	if err != nil {
		log.Warn().Err(err).Stringer("copy_event_id", copyID).Msg("Failed to point an X message at its send")
		return adoptFailed
	}
	log.Info().Stringer("copy_event_id", copyID).Msg("X message bridged before its send was confirmed is the send's now")
	if err = tc.connector.hideEchoCopy(ctx, original); err != nil {
		log.Warn().Err(err).Msg("Failed to hide the copy of an X send")
		return adoptFailed
	}
	return adoptSent
}

// hideEchoCopy finishes a merge (adoptEcho) of the send event: it hides the copy the merge's record names and clears the
// record. With no record there is nothing to do. An error means it is still to do (the record stays for the next try).
func (tc *TwitterConnector) hideEchoCopy(ctx context.Context, send id.EventID) error {
	raw, err := tc.br.DB.KV.GetWithError(ctx, echoCopyKey(send))
	if errors.Is(err, sql.ErrNoRows) || (err == nil && raw == "") {
		return nil
	} else if err != nil {
		return fmt.Errorf("read the copy to hide: %w", err)
	}
	var rec echoCopy
	if err = json.Unmarshal([]byte(raw), &rec); err != nil || rec.Copy == "" {
		zerolog.Ctx(ctx).Warn().Err(err).Stringer("event_id", send).Msg("Dropping an unreadable copy of an X send to hide")
	} else if copies, ok := tc.br.Matrix.(bridgedCopies); ok {
		// One no longer there (or never one: a merge checks first) has nothing to hide.
		if isCopy, err := copies.BridgedCopy(ctx, rec.RoomID, rec.Copy); err != nil {
			return fmt.Errorf("check the copy %s: %w", rec.Copy, err)
		} else if isCopy {
			if err = copies.HideBridgedCopy(ctx, rec.RoomID, rec.Copy); err != nil {
				return fmt.Errorf("hide the copy %s: %w", rec.Copy, err)
			}
		}
	}
	if err = tc.br.DB.KV.DeleteWithError(ctx, echoCopyKey(send)); err != nil {
		zerolog.Ctx(ctx).Warn().Err(err).Stringer("event_id", send).Msg("Failed to clear the copy of an X send (hidden again next time)")
	}
	return nil
}

// HachiSendConfirmed is for Hachi Bridge at start, before any login connects: whether X confirmed the send of the
// Matrix event eventID. X's message has a row for that event only once X confirmed that exact send (X's answer passing
// the identity check, or the owner's echo with its request ID), so a send whose status a stop or a failed write left
// pending or uncertain is sent after all. A merge a stop left unfinished (adoptEcho) is finished first; until it is,
// the send is not reported confirmed.
func (tc *TwitterConnector) HachiSendConfirmed(ctx context.Context, eventID id.EventID) (bool, error) {
	if zerolog.Ctx(ctx).GetLevel() == zerolog.Disabled {
		ctx = tc.br.Log.WithContext(ctx)
	}
	// This runs before bridgev2 creates its tables (Bridge.Start): a new database has no message of the send.
	if exists, err := tc.br.DB.TableExists(ctx, "message"); err != nil || !exists {
		return false, err
	}
	row, err := tc.br.DB.Message.GetPartByMXID(ctx, eventID)
	if err != nil || row == nil {
		return false, err
	}
	if err = tc.hideEchoCopy(ctx, eventID); err != nil {
		return false, err
	}
	return true, nil
}

// HachiFinishMerges is for Hachi Bridge at start, after the check of sends left unsettled (HachiSendConfirmed): it
// finishes every merge a stop or a failed hide left unfinished (adoptEcho), whatever the send's status, so the copy of
// a send already reported sent is hidden too. One that fails again stays for the next start or the echo's next
// delivery. It returns how many are left.
func (tc *TwitterConnector) HachiFinishMerges(ctx context.Context) (int, error) {
	if zerolog.Ctx(ctx).GetLevel() == zerolog.Disabled {
		ctx = tc.br.Log.WithContext(ctx)
	}
	kv := tc.br.DB.KV
	// This runs before bridgev2 creates its tables (Bridge.Start): a new database has no merge to finish.
	if exists, err := kv.TableExists(ctx, "kv_store"); err != nil || !exists {
		return 0, err
	}
	rows, err := kv.Query(ctx, `SELECT key FROM kv_store WHERE bridge_id = $1 AND key LIKE $2`, kv.BridgeID, echoCopyKeyPrefix+"%")
	if err != nil {
		return 0, err
	}
	var sends []id.EventID
	for rows.Next() {
		var key string
		if err = rows.Scan(&key); err != nil {
			_ = rows.Close()
			return 0, err
		}
		if send, ok := strings.CutPrefix(key, echoCopyKeyPrefix); ok && send != "" { // LIKE's _ matches any character
			sends = append(sends, id.EventID(send))
		}
	}
	if err = errors.Join(rows.Err(), rows.Close()); err != nil {
		return 0, err
	}
	left := 0
	for _, send := range sends {
		if err = tc.hideEchoCopy(ctx, send); err != nil {
			zerolog.Ctx(ctx).Warn().Err(err).Stringer("event_id", send).Msg("Failed to finish merging a copy into an X send")
			left++
		}
	}
	return left, nil
}

// reportSent tells the bridge the send of rec is confirmed (its echo proved it), as bridgev2 does for a matched echo.
func (tc *TwitterClient) reportSent(ctx context.Context, portal *bridgev2.Portal, rec *unconfirmedSend) {
	evt := &event.Event{ID: rec.EventID, RoomID: portal.MXID, Sender: rec.Sender, Type: event.EventMessage, Timestamp: rec.Timestamp}
	tc.connector.br.Matrix.SendMessageStatus(ctx, &bridgev2.MessageStatus{Status: event.MessageStatusSuccess}, bridgev2.StatusEventInfoFromEvent(evt))
}

// echoSaveWait is how long forgetOnceSaved looks for the matched echo's row (bridgev2 saves it in milliseconds).
var echoSaveWait = 10 * time.Second

// forgetOnceSaved clears the saved link once the original's row exists: the echo's message ID, saved for the original
// event (mxid), not the echo as a row of its own. If it never shows up (the save failed), the link stays, so the echo's
// next delivery is matched to the original (restorePendingSend). If the bridge stops first, the link stays for the
// restart.
func (tc *TwitterClient) forgetOnceSaved(receiver networkid.UserLoginID, msgID networkid.MessageID, mxid id.EventID, requestID string) {
	ctx := tc.connector.br.BackgroundCtx
	if ctx == nil {
		ctx = context.Background()
	}
	ctx = tc.userLogin.Log.WithContext(ctx)
	for waited, delay := time.Duration(0), 50*time.Millisecond; waited < echoSaveWait; delay = min(delay*2, 2*time.Second) {
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
			waited += delay
		}
		if row, err := tc.connector.br.DB.Message.GetFirstPartByID(ctx, receiver, msgID); err == nil && row != nil && row.MXID == mxid {
			tc.forgetSend(ctx, requestID)
			return
		}
	}
	zerolog.Ctx(ctx).Warn().Str("request_id", requestID).Str("message_id", string(msgID)).
		Msg("Matched echo of an X send was not saved, keeping its request ID for its next echo")
}

// confirmedSendIdentity reports whether a message in X's answer to a REST send is the send itself: a message ID, the
// account owner as sender, this chat and this request ID. Anything else (another sender's message, another request,
// no ID) is no confirmation, and the send waits for its echo.
func (tc *TwitterClient) confirmedSendIdentity(msg *types.Message, conversationID, requestID string) bool {
	return msg != nil && msg.ID != "" && msg.ConversationID == conversationID && msg.RequestID == requestID &&
		MakeUserLoginID(msg.MessageData.SenderID) == tc.userLogin.ID
}

// xchatSendMismatch names an identity field of X Chat's answer to a send that belongs to another message, or "". Fields
// X left out are not checked.
func (tc *TwitterClient) xchatSendMismatch(evt *payload.MessageEvent, conversationID, requestID string) string {
	if v := ptr.Val(evt.MessageId); v != "" && v != requestID {
		return "message_id"
	}
	if v := ptr.Val(evt.ConversationId); v != "" && v != conversationID {
		return "conversation_id"
	}
	if v := ptr.Val(evt.SenderId); v != "" && MakeUserLoginID(v) != tc.userLogin.ID {
		return "sender_id"
	}
	return ""
}

// ownEcho is a live X message from the account owner that carries a request ID. bridgev2 reads its transaction ID under
// the portal lock, right before it matches pending sends; restore (restorePendingSend) runs then, so it sees whether
// the original's row was saved, and never runs while a send of the chat is between X's answer and bridgev2's save.
type ownEcho struct {
	*simplevent.Message[*types.MessageData]
	restore func()
}

func (e *ownEcho) GetTransactionID() networkid.TransactionID {
	e.restore()
	return e.Message.GetTransactionID()
}

// restoringEcho is the live event to queue for an X message: an echo of the owner's (echo, with its request ID as the
// transaction ID) restores its send when bridgev2 matches it (ownEcho).
func (tc *TwitterClient) restoringEcho(ctx context.Context, evt *simplevent.Message[*types.MessageData], echo bool, messageID string) bridgev2.RemoteEvent {
	if !echo || evt.TransactionID == "" {
		return evt
	}
	if ctx != nil {
		ctx = context.WithoutCancel(ctx) // the restore reads the database when bridgev2 handles the event
	}
	return &ownEcho{Message: evt, restore: func() { tc.restorePendingSend(ctx, evt.PortalKey, evt.TransactionID, messageID, true) }}
}

// waitingFor reports whether a send in this chat waits for the echo of requestID (awaitEcho, or a restore).
func (tc *TwitterClient) waitingFor(portalKey networkid.PortalKey, requestID string) bool {
	s := tc.inFlight(requestID)
	if s == nil || s.portal != portalKey || !s.confirmedAt.IsZero() {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.release != nil
}

// hasRow reports whether X's message has a row (true when that cannot be read: the caller then leaves it to the chat's
// turn, which reads it again).
func (tc *TwitterClient) hasRow(ctx context.Context, receiver networkid.UserLoginID, msgID networkid.MessageID) bool {
	row, err := tc.connector.br.DB.Message.GetFirstPartByID(ctx, receiver, msgID)
	return err != nil || row != nil
}

// takeOverWaiting runs in the chat's turn when catch-up brings the echo of a send that waits for it (waitingFor) and X's
// message already has a row: a copy, bridged before its request ID was known. bridgev2's catch-up drops such an echo as
// a duplicate before it matches it to the send, so it is matched here: the copy is merged into the send (adoptEcho) and
// the send reported sent, as echoMatched does. If the merge fails, the send keeps waiting (its timeout reports
// UNKNOWN_OUTCOME), and the echo's next delivery or the next start finishes it.
func (tc *TwitterClient) takeOverWaiting(ctx context.Context, portalKey networkid.PortalKey, txnID networkid.TransactionID, messageID string) {
	requestID := string(txnID)
	s := tc.inFlight(requestID)
	if s == nil || s.portal != portalKey || !s.confirmedAt.IsZero() {
		return
	}
	s.mu.Lock()
	release := s.release
	s.mu.Unlock()
	if release == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if zerolog.Ctx(ctx).GetLevel() == zerolog.Disabled {
		ctx = tc.userLogin.Log.WithContext(ctx)
	}
	raw, err := tc.connector.br.DB.KV.GetWithError(ctx, unconfirmedSendKey(tc.userLogin.ID, requestID))
	if err != nil {
		return
	}
	var rec unconfirmedSend
	if err = json.Unmarshal([]byte(raw), &rec); err != nil || rec.EventID == "" || rec.PortalID != portalKey.ID || rec.Receiver != portalKey.Receiver {
		return
	}
	portal, err := tc.connector.br.GetExistingPortalByKey(ctx, portalKey)
	if err != nil || portal == nil || portal.MXID == "" {
		return
	}
	switch tc.adoptEcho(ctx, portal, MakeMessageID(messageID), rec.EventID) {
	case adoptNoRow, adoptFailed:
		return
	}
	tc.sendsInFlight.CompareAndDelete(requestID, s) // confirmed: this stops the send's timers
	release()
	tc.reportSent(ctx, portal, &rec)
	tc.forgetSend(ctx, requestID)
	zerolog.Ctx(ctx).Info().Str("request_id", requestID).Str("message_id", messageID).
		Msg("Catch-up brought the echo of a waiting X send after a copy of it, confirmed the send")
}

// restorePendingSend runs before bridgev2 matches an echo from the account owner (ownEcho, or forward catch-up). When the
// echo's request ID is saved but no send in this run is waiting for it (the bridge restarted, or bridgev2 failed to save
// the confirmed message), it points the request ID at the original event again, so the echo confirms that event instead
// of becoming a second message. When the echo's message already has a row, the send is reported sent instead (with a
// copy merged into it, adoptEcho) and its link is cleared.
// locked: the caller holds the portal lock. Without it, a send X confirmed in this chat, or an echo with X's message ID,
// is left alone and needsTurn reports that the restore must run in the chat's turn (underPortalLock), after bridgev2's
// save of the send.
func (tc *TwitterClient) restorePendingSend(ctx context.Context, portalKey networkid.PortalKey, txnID networkid.TransactionID, messageID string, locked bool) (needsTurn bool) {
	requestID := string(txnID)
	if requestID == "" {
		return false
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if zerolog.Ctx(ctx).GetLevel() == zerolog.Disabled {
		ctx = tc.userLogin.Log.WithContext(ctx) // polling passes a context without a logger
	}
	// Reserve the request ID first, so two deliveries never both restore it.
	s := &sendInFlight{portal: portalKey, awaiting: true}
	var replaced *sendInFlight
	if v, busy := tc.sendsInFlight.LoadOrStore(requestID, s); busy {
		// A send X confirmed whose entry is still here. Under the portal lock that is after bridgev2's save of the send,
		// which clears it (PostSave) unless it failed. Without the lock bridgev2 may be saving it right now: restored
		// then, the send would be dropped with the send's own entry (RemovePending, even when the save fails), and the
		// echo bridged as a new message. Deciding here, on the entry this call found, leaves no gap for X's answer.
		prev := v.(*sendInFlight)
		if prev.confirmedAt.IsZero() || prev.portal != portalKey {
			return false // waiting for X's answer or its echo, restored already, or confirmed in another chat
		}
		if !locked {
			return true
		}
		if !tc.sendsInFlight.CompareAndSwap(requestID, prev, s) {
			return false
		}
		replaced = prev
	}
	restoredOK := false
	defer func() {
		if restoredOK {
			return
		}
		if replaced != nil {
			tc.sendsInFlight.CompareAndSwap(requestID, s, replaced)
		} else {
			tc.sendsInFlight.CompareAndDelete(requestID, s)
		}
	}()
	log := zerolog.Ctx(ctx).With().Str("request_id", requestID).Logger()
	raw, err := tc.connector.br.DB.KV.GetWithError(ctx, unconfirmedSendKey(tc.userLogin.ID, requestID))
	if err != nil || raw == "" {
		return false
	}
	var rec unconfirmedSend
	if err = json.Unmarshal([]byte(raw), &rec); err != nil || rec.EventID == "" {
		log.Warn().Err(err).Msg("Dropping an unreadable saved X send")
		tc.forgetSend(ctx, requestID)
		return false
	}
	if rec.PortalID != portalKey.ID || rec.Receiver != portalKey.Receiver {
		log.Warn().Str("portal_id", string(portalKey.ID)).Msg("Echo request ID was saved for another chat, not matching it")
		return false
	}
	if time.Since(time.UnixMilli(rec.Timestamp)) > unconfirmedSendMaxAge {
		tc.forgetSend(ctx, requestID)
		return false
	}
	portal, err := tc.connector.br.GetExistingPortalByKey(ctx, portalKey)
	if err != nil || portal == nil || portal.MXID == "" {
		return false
	}
	if messageID != "" {
		// The message has a row: the original's (saved after all), or a copy from a delivery without the request ID. The
		// echo proved the send either way: it is reported sent (a copy merged into it, adoptEcho), and bridgev2 drops the
		// echo as a duplicate. adoptEcho may write the row, so it runs in the chat's turn only (whether the row is there
		// yet is known only there): never beside the copy's save, an edit or a delete of the same row.
		if !locked {
			return true
		}
		switch tc.adoptEcho(ctx, portal, MakeMessageID(messageID), rec.EventID) {
		case adoptNoRow:
		case adoptFailed:
			return false // the link stays for the echo's next delivery or the next start
		default:
			tc.reportSent(ctx, portal, &rec)
			tc.forgetSend(ctx, requestID)
			return false
		}
	}
	msgType := rec.MsgType
	if msgType == "" {
		msgType = event.MsgText
	}
	restored := &bridgev2.MatrixMessage{MatrixEventBase: bridgev2.MatrixEventBase[*event.MessageEventContent]{
		Event: &event.Event{
			ID:        rec.EventID,
			RoomID:    portal.MXID,
			Sender:    rec.Sender,
			Type:      event.EventMessage,
			Timestamp: rec.Timestamp,
			Content:   event.Content{Parsed: &event.MessageEventContent{MsgType: msgType}},
		},
		Portal: portal,
	}}
	restored.AddPendingToSave(&database.Message{
		SenderID:  MakeUserID(ParseUserLoginID(tc.userLogin.ID)),
		Timestamp: time.UnixMilli(rec.Timestamp),
		Metadata:  &MessageMetadata{XChatClientMsgID: requestID},
	}, txnID, tc.echoMatched(portal, requestID))
	s.mu.Lock()
	s.release = func() { restored.RemovePending(txnID) }
	s.mu.Unlock()
	restoredOK = true
	// Dropped like awaitEcho's entries once the link is too old (its timeout was already reported before the restart).
	time.AfterFunc(unconfirmedSendMaxAge-time.Since(time.UnixMilli(rec.Timestamp)), func() {
		if tc.inFlight(requestID) == s {
			restored.RemovePending(txnID)
			tc.forgetSend(tc.userLogin.Log.WithContext(context.Background()), requestID)
		}
	})
	log.Info().Stringer("event_id", rec.EventID).Msg("Restored a send for its echo (after a restart or a failed save)")
	return false
}

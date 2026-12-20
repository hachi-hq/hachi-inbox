package connector

// Hachi tests (task #544): an echo with a send's request ID that comes after X's message was already bridged without it
// (a copy) proves the send, and the copy is merged into the send (adoptEcho). These run on a real bridge database
// (SQLite, bridgev2's own tables, so CGO is needed), with Hachi Bridge's Matrix side faked: which events are bridged
// copies of the owner's messages, hiding one, and the send statuses reported.
//
// Every echo here comes under the portal lock, as bridgev2's own catch-up and live events do. X Chat's gap catch-up
// holds no lock and runs the match in the chat's turn (underPortalLock), which goes through bridgev2's queue for a
// logged-in user; that path is not run here.

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"go.mau.fi/util/dbutil"
	_ "go.mau.fi/util/dbutil/litestream"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/bridgev2/simplevent"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"

	"go.mau.fi/mautrix-twitter/pkg/twittermeow"
	"go.mau.fi/mautrix-twitter/pkg/twittermeow/cookies"
	"go.mau.fi/mautrix-twitter/pkg/twittermeow/data/payload"
	"go.mau.fi/mautrix-twitter/pkg/twittermeow/data/types"
)

const (
	hachiSelf  = "1560347335166726144"
	hachiOther = "2009540015605600256"
)

var (
	hachiChat      = networkid.PortalKey{ID: hachiSelf + "-" + hachiOther, Receiver: hachiSelf}
	hachiChatRoom  = id.RoomID("!chat:hachi.local")
	hachiOtherChat = networkid.PortalKey{ID: "g1234567890", Receiver: hachiSelf}
	hachiOtherRoom = id.RoomID("!group:hachi.local")
)

// hachiMatrix is the Matrix side of the test bridge, without Hachi Bridge's bridged copies.
type hachiMatrix struct {
	bridgev2.MatrixConnector // only the methods below are called

	mu       sync.Mutex
	statuses []hachiStatus
}

type hachiStatus struct {
	event  id.EventID
	status event.MessageStatus
}

func (m *hachiMatrix) Init(*bridgev2.Bridge)         {}
func (m *hachiMatrix) BotIntent() bridgev2.MatrixAPI { return nil }
func (m *hachiMatrix) SendMessageStatus(_ context.Context, st *bridgev2.MessageStatus, evt *bridgev2.MessageStatusEventInfo) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.statuses = append(m.statuses, hachiStatus{evt.SourceEventID, st.Status})
}

func (m *hachiMatrix) reported() []hachiStatus {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.statuses)
}

// hachiLog is a log that passes its lines on (dropped when nobody reads them).
type hachiLog chan string

func (l hachiLog) Write(p []byte) (int, error) {
	select {
	case l <- string(p):
	default:
	}
	return len(p), nil
}

// hachiCopies is the Matrix side with bridged copies (localmatrix): shown holds the bridged copies of the owner's
// messages still shown, by room.
type hachiCopies struct {
	hachiMatrix

	shown    map[id.EventID]id.RoomID
	anyRoom  bool // BridgedCopy does not check the room (the merge must not rely on it)
	hidden   []id.EventID
	checkErr map[id.EventID]error // checking whether the event is a copy fails
	hideErr  map[id.EventID]error // "" key: every hide fails
}

var _ bridgedCopies = (*hachiCopies)(nil)

func (m *hachiCopies) BridgedCopy(_ context.Context, roomID id.RoomID, eventID id.EventID) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.checkErr[eventID]; err != nil {
		return false, err
	}
	room, ok := m.shown[eventID]
	return ok && (room == roomID || m.anyRoom), nil
}

func (m *hachiCopies) HideBridgedCopy(_ context.Context, roomID id.RoomID, eventID id.EventID) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.hideErr[""]; err != nil {
		return err
	} else if err = m.hideErr[eventID]; err != nil {
		return err
	}
	if m.shown[eventID] == roomID {
		delete(m.shown, eventID)
		m.hidden = append(m.hidden, eventID)
	}
	return nil
}

func (m *hachiCopies) setHideErr(eventID id.EventID, err error) { m.setErr(m.hideErr, eventID, err) }

func (m *hachiCopies) setCheckErr(eventID id.EventID, err error) { m.setErr(m.checkErr, eventID, err) }

func (m *hachiCopies) setErr(errs map[id.EventID]error, eventID id.EventID, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err == nil {
		delete(errs, eventID)
	} else {
		errs[eventID] = err
	}
}

func (m *hachiCopies) hiddenCopies() []id.EventID {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.hidden)
}

// hachiBridge is a bridge with an X login (tc) on a fresh database holding two chats: hachiChat, where the sends go, and
// hachiOtherChat.
type hachiBridge struct {
	t      *testing.T
	ctx    context.Context
	br     *bridgev2.Bridge
	conn   *TwitterConnector
	tc     *TwitterClient
	matrix *hachiMatrix
	copies *hachiCopies // nil without bridged copies
}

func newHachiBridge(t *testing.T, withCopies, upgrade bool) *hachiBridge {
	t.Helper()
	db, err := dbutil.NewWithDialect("file:"+filepath.Join(t.TempDir(), "twitter.db")+"?_txlock=immediate", "sqlite3-fk-wal")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	// Cleanups run last first: the bridge's background work (forgetOnceSaved) stops before the database closes.
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	hb := &hachiBridge{t: t, ctx: ctx, conn: &TwitterConnector{}}
	var matrix bridgev2.MatrixConnector
	if withCopies {
		hb.copies = &hachiCopies{shown: map[id.EventID]id.RoomID{}, checkErr: map[id.EventID]error{}, hideErr: map[id.EventID]error{}}
		hb.matrix, matrix = &hb.copies.hachiMatrix, hb.copies
	} else {
		hb.matrix = &hachiMatrix{}
		matrix = hb.matrix
	}
	hb.br = bridgev2.NewBridge("twitter", db, zerolog.Nop(), nil, matrix, hb.conn, func(*bridgev2.Bridge) bridgev2.CommandProcessor { return nil })
	hb.br.BackgroundCtx = ctx
	hb.restart()
	if !upgrade {
		return hb
	}
	if err = hb.br.DB.Upgrade(ctx); err != nil {
		t.Fatal(err)
	}
	for _, user := range []string{hachiSelf, hachiOther} {
		if err = hb.br.DB.Ghost.Insert(ctx, &database.Ghost{ID: MakeUserID(user)}); err != nil {
			t.Fatal(err)
		}
	}
	for key, room := range map[networkid.PortalKey]id.RoomID{hachiChat: hachiChatRoom, hachiOtherChat: hachiOtherRoom} {
		if err = hb.br.DB.Portal.Insert(ctx, &database.Portal{PortalKey: key, MXID: room, Metadata: &PortalMetadata{}}); err != nil {
			t.Fatal(err)
		}
	}
	return hb
}

// restart is a new run of the X login: nothing of the last run's sends is left in memory.
func (hb *hachiBridge) restart() {
	hb.tc = &TwitterClient{connector: hb.conn, userLogin: &bridgev2.UserLogin{UserLogin: &database.UserLogin{ID: MakeUserLoginID(hachiSelf)}}}
}

func (hb *hachiBridge) portal(key networkid.PortalKey) *bridgev2.Portal {
	hb.t.Helper()
	portal, err := hb.br.GetExistingPortalByKey(hb.ctx, key)
	if err != nil || portal == nil {
		hb.t.Fatalf("portal %s: %v", key.ID, err)
	}
	return portal
}

// send is the owner's Matrix message eventID being sent to X with requestID: its link is saved (rememberSend).
func (hb *hachiBridge) send(requestID string, eventID id.EventID) *bridgev2.MatrixMessage {
	hb.t.Helper()
	msg := &bridgev2.MatrixMessage{MatrixEventBase: bridgev2.MatrixEventBase[*event.MessageEventContent]{
		Event: &event.Event{
			ID:        eventID,
			RoomID:    hachiChatRoom,
			Sender:    "@owner:hachi.local",
			Type:      event.EventMessage,
			Timestamp: time.Now().UnixMilli(),
		},
		Content: &event.MessageEventContent{MsgType: event.MsgText, Body: "sample reply"},
		Portal:  hb.portal(hachiChat),
	}}
	if err := hb.tc.rememberSend(hb.ctx, msg, requestID); err != nil {
		hb.t.Fatal(err)
	}
	return msg
}

// row bridges part of X message msgID as eventID in the chat key, from the owner.
func (hb *hachiBridge) row(key networkid.PortalKey, msgID string, part networkid.PartID, eventID id.EventID) {
	hb.t.Helper()
	err := hb.br.DB.Message.Insert(hb.ctx, &database.Message{
		ID:         MakeMessageID(msgID),
		PartID:     part,
		MXID:       eventID,
		Room:       key,
		SenderID:   MakeUserID(hachiSelf),
		SenderMXID: "@owner:hachi.local",
		Timestamp:  time.Now(),
		Metadata:   &MessageMetadata{},
	})
	if err != nil {
		hb.t.Fatal(err)
	}
}

// bridgedCopy is X message msgID bridged as the owner's message eventID in the chat key without its request ID: a copy
// Hachi Bridge can hide.
func (hb *hachiBridge) bridgedCopy(key networkid.PortalKey, msgID string, eventID id.EventID) {
	hb.t.Helper()
	hb.row(key, msgID, "", eventID)
	room := map[networkid.PortalKey]id.RoomID{hachiChat: hachiChatRoom, hachiOtherChat: hachiOtherRoom}[key]
	hb.copies.mu.Lock()
	hb.copies.shown[eventID] = room
	hb.copies.mu.Unlock()
}

func (hb *hachiBridge) eventOf(msgID string) id.EventID {
	hb.t.Helper()
	row, err := hb.br.DB.Message.GetFirstPartByID(hb.ctx, hachiSelf, MakeMessageID(msgID))
	if err != nil || row == nil {
		hb.t.Fatalf("row of X message %s: %v", msgID, err)
	}
	return row.MXID
}

func (hb *hachiBridge) hasKey(key database.Key) bool {
	hb.t.Helper()
	_, err := hb.br.DB.KV.GetWithError(hb.ctx, key)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		hb.t.Fatal(err)
	}
	return err == nil
}

func (hb *hachiBridge) linked(requestID string) bool {
	return hb.hasKey(unconfirmedSendKey(MakeUserLoginID(hachiSelf), requestID))
}

func (hb *hachiBridge) mergeLeft(send id.EventID) bool { return hb.hasKey(echoCopyKey(send)) }

// merged checks that X message msgID is the send's (one row, the send's event), its copy hidden, the send reported sent
// and nothing of it left.
func (hb *hachiBridge) merged(msgID string, send, cp id.EventID, requestID string) {
	hb.t.Helper()
	if got := hb.eventOf(msgID); got != send {
		hb.t.Errorf("row of X message %s: got %s, want the send %s", msgID, got, send)
	}
	if row, err := hb.br.DB.Message.GetPartByMXID(hb.ctx, cp); err != nil || row != nil {
		hb.t.Errorf("the copy %s still has a row (%v)", cp, err)
	}
	if got := hb.copies.hiddenCopies(); !slices.Equal(got, []id.EventID{cp}) {
		hb.t.Errorf("hidden: got %v, want the copy %s", got, cp)
	}
	hb.settled(send, requestID)
}

// settled checks that the send was reported sent once and nothing of it is left: no link, no unfinished merge, nothing
// in memory.
func (hb *hachiBridge) settled(send id.EventID, requestID string) {
	hb.t.Helper()
	if got := hb.matrix.reported(); !slices.Equal(got, []hachiStatus{{send, event.MessageStatusSuccess}}) {
		hb.t.Errorf("statuses: got %v, want the send reported sent once", got)
	}
	if hb.linked(requestID) {
		hb.t.Error("the send's link is still saved")
	}
	if hb.mergeLeft(send) {
		hb.t.Error("a merge into the send is still to finish")
	}
	if hb.tc.inFlight(requestID) != nil {
		hb.t.Error("the send is still in memory")
	}
}

// untouched checks that nothing happened to the send: no status, its link kept, no merge.
func (hb *hachiBridge) untouched(send id.EventID, requestID string) {
	hb.t.Helper()
	if got := hb.matrix.reported(); len(got) != 0 {
		hb.t.Errorf("statuses: got %v, want none", got)
	}
	if !hb.linked(requestID) {
		hb.t.Error("the send's link was cleared")
	}
	if hb.mergeLeft(send) {
		hb.t.Error("a merge into the send was started")
	}
	if hb.copies != nil {
		if got := hb.copies.hiddenCopies(); len(got) != 0 {
			hb.t.Errorf("hidden: got %v, want nothing", got)
		}
	}
}

func hachiLiveEcho(key networkid.PortalKey, requestID, msgID string) *simplevent.Message[*types.MessageData] {
	return &simplevent.Message[*types.MessageData]{
		EventMeta: simplevent.EventMeta{
			Type:      bridgev2.RemoteEventMessage,
			PortalKey: key,
			Sender:    bridgev2.EventSender{IsFromMe: true, Sender: MakeUserID(hachiSelf)},
			Timestamp: time.Now(),
		},
		ID:            MakeMessageID(msgID),
		TransactionID: networkid.TransactionID(requestID),
		Data:          &types.MessageData{ID: msgID, SenderID: hachiSelf, Text: "sample reply"},
	}
}

// hachiEchoPaths are the ways an echo of the owner's send reaches the connector under the portal lock: live (bridgev2
// reads its transaction ID), converted by forward catch-up, and skipped by forward catch-up at or before its anchor.
var hachiEchoPaths = []struct {
	name string
	run  func(hb *hachiBridge, key networkid.PortalKey, requestID, msgID string)
}{
	{"live echo", func(hb *hachiBridge, key networkid.PortalKey, requestID, msgID string) {
		echo := hb.tc.restoringEcho(hb.ctx, hachiLiveEcho(key, requestID, msgID), true, msgID)
		if got := echo.(bridgev2.RemoteMessageWithTransactionID).GetTransactionID(); got != networkid.TransactionID(requestID) {
			hb.t.Errorf("transaction ID: got %q, want the request ID", got)
		}
	}},
	{"catch-up", func(hb *hachiBridge, key networkid.PortalKey, requestID, msgID string) {
		if got := hb.tc.backfillTransactionID(hb.ctx, key, true, hachiSelf, requestID, msgID, time.Now()); got != networkid.TransactionID(requestID) {
			hb.t.Errorf("transaction ID: got %q, want the request ID", got)
		}
	}},
	{"catch-up skip", func(hb *hachiBridge, key networkid.PortalKey, requestID, msgID string) {
		hb.tc.catchUpSkipped(hb.ctx, key, true, hachiSelf, requestID, msgID)
	}},
}

func TestHachiEchoAfterARestartMergesItsCopy(t *testing.T) {
	for _, path := range hachiEchoPaths {
		t.Run(path.name, func(t *testing.T) {
			hb := newHachiBridge(t, true, true)
			hb.send("req-1", "$send")
			hb.restart()
			hb.bridgedCopy(hachiChat, "100", "$copy")

			path.run(hb, hachiChat, "req-1", "100")
			hb.merged("100", "$send", "$copy", "req-1")
		})
	}
}

func TestHachiCatchUpConfirmsAWaitingSendWithACopy(t *testing.T) {
	timeout := unconfirmedSendEchoTimeout
	unconfirmedSendEchoTimeout = time.Hour
	t.Cleanup(func() { unconfirmedSendEchoTimeout = timeout })

	// waiting is a send whose X answer was lost, waiting for its echo; released counts drops of its pending entry.
	waiting := func(t *testing.T) (*hachiBridge, *int) {
		hb := newHachiBridge(t, true, true)
		msg := hb.send("req-2", "$send")
		resp, err := hb.tc.awaitEcho(hb.ctx, msg, &database.Message{SenderID: MakeUserID(hachiSelf)}, "req-2", errors.New("X's answer was lost"))
		if err != nil || resp == nil || !resp.Pending {
			t.Fatalf("awaitEcho: got %+v, %v; want the send pending", resp, err)
		}
		released := new(int)
		s := hb.tc.inFlight("req-2")
		s.mu.Lock()
		release := s.release
		s.release = func() { *released++; release() }
		s.mu.Unlock()
		if !hb.tc.waitingFor(hachiChat, "req-2") {
			t.Fatal("the send does not wait for its echo")
		}
		return hb, released
	}
	for _, path := range hachiEchoPaths[1:] {
		t.Run(path.name, func(t *testing.T) {
			hb, released := waiting(t)
			hb.bridgedCopy(hachiChat, "200", "$copy")

			path.run(hb, hachiChat, "req-2", "200")
			hb.merged("200", "$send", "$copy", "req-2")
			if *released != 1 {
				t.Errorf("the send's pending entry was dropped %d times, want once", *released)
			}
		})
	}
	t.Run("no row yet", func(t *testing.T) {
		hb, released := waiting(t)
		for _, path := range hachiEchoPaths[1:] {
			path.run(hb, hachiChat, "req-2", "200")
		}
		// bridgev2 matches a converted echo to the pending send itself; a skipped one without a row proves nothing yet.
		hb.untouched("$send", "req-2")
		if *released != 0 || !hb.tc.waitingFor(hachiChat, "req-2") {
			t.Error("the send no longer waits for its echo")
		}
	})
}

func TestHachiCopiesThatAreNotMerged(t *testing.T) {
	for _, c := range []struct {
		name   string
		copies bool
		setup  func(hb *hachiBridge)
		cp     id.EventID
	}{
		{"not a bridged copy", true, func(hb *hachiBridge) { hb.row(hachiChat, "100", "", "$own") }, "$own"},
		{"a copy in another chat", true, func(hb *hachiBridge) {
			hb.bridgedCopy(hachiOtherChat, "100", "$copy")
			hb.copies.anyRoom = true
		}, "$copy"},
		{"a copy of more than one part", true, func(hb *hachiBridge) {
			hb.bridgedCopy(hachiChat, "100", "$copy")
			hb.row(hachiChat, "100", "1", "$copy-1")
		}, "$copy"},
		{"the send has another X message", true, func(hb *hachiBridge) {
			hb.bridgedCopy(hachiChat, "100", "$copy")
			hb.row(hachiChat, "99", "", "$send")
		}, "$copy"},
		{"no bridged copies on the Matrix side", false, func(hb *hachiBridge) { hb.row(hachiChat, "100", "", "$copy") }, "$copy"},
	} {
		t.Run(c.name, func(t *testing.T) {
			hb := newHachiBridge(t, c.copies, true)
			hb.send("req-3", "$send")
			hb.restart()
			c.setup(hb)

			hachiEchoPaths[1].run(hb, hachiChat, "req-3", "100")
			// The echo still proves the send: it is reported sent, and the copy stays as it is.
			if got := hb.eventOf("100"); got != c.cp {
				t.Errorf("row of X message 100: got %s, want it kept as %s", got, c.cp)
			}
			if hb.copies != nil {
				if got := hb.copies.hiddenCopies(); len(got) != 0 {
					t.Errorf("hidden: got %v, want nothing", got)
				}
			}
			hb.settled("$send", "req-3")
		})
	}
}

func TestHachiEchoesThatProveNoSendChangeNothing(t *testing.T) {
	for _, c := range []struct {
		name string
		run  func(hb *hachiBridge)
	}{
		{"another sender's message", func(hb *hachiBridge) {
			if got := hb.tc.backfillTransactionID(hb.ctx, hachiChat, true, hachiOther, "req-4", "100", time.Now()); got != "100" {
				hb.t.Errorf("transaction ID: got %q, want X's message ID", got)
			}
			hb.tc.catchUpSkipped(hb.ctx, hachiChat, true, hachiOther, "req-4", "100")
		}},
		{"backward backfill", func(hb *hachiBridge) {
			hb.tc.backfillTransactionID(hb.ctx, hachiChat, false, hachiSelf, "req-4", "100", time.Now())
			hb.tc.catchUpSkipped(hb.ctx, hachiChat, false, hachiSelf, "req-4", "100")
		}},
		{"another request ID", func(hb *hachiBridge) {
			hachiEchoPaths[1].run(hb, hachiChat, "req-5", "100")
			hachiEchoPaths[2].run(hb, hachiChat, "req-5", "100")
		}},
		{"an echo in another chat", func(hb *hachiBridge) {
			hb.bridgedCopy(hachiOtherChat, "101", "$copy-2")
			for _, path := range hachiEchoPaths {
				path.run(hb, hachiOtherChat, "req-4", "101")
			}
		}},
		// Catch-up does not bridge a message it skips: without a row it is left to the echo's next delivery, and nothing
		// is restored for it.
		{"a skipped echo with no row", func(hb *hachiBridge) { hachiEchoPaths[2].run(hb, hachiChat, "req-4", "300") }},
	} {
		t.Run(c.name, func(t *testing.T) {
			hb := newHachiBridge(t, true, true)
			hb.send("req-4", "$send")
			hb.restart()
			hb.bridgedCopy(hachiChat, "100", "$copy")

			c.run(hb)
			hb.untouched("$send", "req-4")
			if hb.tc.inFlight("req-4") != nil {
				t.Error("the send was restored for an echo that proves nothing")
			}
			if got := hb.eventOf("100"); got != "$copy" {
				t.Errorf("row of X message 100: got %s, want the copy", got)
			}
		})
	}
}

func TestHachiMergeFinishesAfterAFailedHide(t *testing.T) {
	failedHide := func(t *testing.T) *hachiBridge {
		hb := newHachiBridge(t, true, true)
		hb.send("req-6", "$send")
		hb.restart()
		hb.bridgedCopy(hachiChat, "100", "$copy")
		hb.copies.setHideErr("", errors.New("Matrix side unreachable"))

		hachiEchoPaths[1].run(hb, hachiChat, "req-6", "100")
		// The row is the send's; the copy is still shown and the merge's record says so.
		if got := hb.eventOf("100"); got != "$send" {
			t.Errorf("row of X message 100: got %s, want the send", got)
		}
		if got := hb.matrix.reported(); len(got) != 0 {
			t.Errorf("statuses: got %v, want none until the copy is hidden", got)
		}
		if !hb.linked("req-6") || !hb.mergeLeft("$send") {
			t.Fatal("the send's link or the merge's record is gone before the copy is hidden")
		}
		if ok, err := hb.conn.HachiSendConfirmed(hb.ctx, "$send"); ok || err == nil {
			t.Errorf("HachiSendConfirmed with the hide still failing: got %v, %v; want false and the error", ok, err)
		}
		hb.copies.setHideErr("", nil)
		return hb
	}
	t.Run("at start", func(t *testing.T) {
		hb := failedHide(t)
		// Hachi Bridge checks the send left unsettled first: that finishes its merge.
		if ok, err := hb.conn.HachiSendConfirmed(hb.ctx, "$send"); !ok || err != nil {
			t.Errorf("HachiSendConfirmed: got %v, %v; want the send confirmed", ok, err)
		}
		if got := hb.copies.hiddenCopies(); !slices.Equal(got, []id.EventID{"$copy"}) {
			t.Errorf("hidden: got %v, want the copy", got)
		}
		if hb.mergeLeft("$send") {
			t.Error("the merge's record is still there")
		}
		if left, err := hb.conn.HachiFinishMerges(hb.ctx); left != 0 || err != nil {
			t.Errorf("HachiFinishMerges: got %d left, %v; want nothing left", left, err)
		}
		if got := hb.copies.hiddenCopies(); len(got) != 1 {
			t.Errorf("hidden: got %v, want the copy once", got)
		}
	})
	t.Run("at the echo's next delivery", func(t *testing.T) {
		hb := failedHide(t)
		hachiEchoPaths[2].run(hb, hachiChat, "req-6", "100")
		hb.merged("100", "$send", "$copy", "req-6")
	})
}

func TestHachiMergeRollsBackWhenAWriteFails(t *testing.T) {
	for _, c := range []struct{ name, trigger string }{
		{"the merge's record", `CREATE TRIGGER hachi_write_fails BEFORE INSERT ON kv_store
			WHEN NEW.key LIKE 'hachi_x_copy:%' BEGIN SELECT RAISE(ABORT, 'disk full'); END`},
		{"the row", `CREATE TRIGGER hachi_write_fails BEFORE UPDATE ON message
			WHEN NEW.mxid = '$send' BEGIN SELECT RAISE(ABORT, 'disk full'); END`},
	} {
		t.Run(c.name, func(t *testing.T) {
			hb := newHachiBridge(t, true, true)
			hb.send("req-7", "$send")
			hb.restart()
			hb.bridgedCopy(hachiChat, "100", "$copy")
			if _, err := hb.br.DB.Exec(hb.ctx, c.trigger); err != nil {
				t.Fatal(err)
			}

			hachiEchoPaths[1].run(hb, hachiChat, "req-7", "100")
			// Neither is written without the other: a row pointing at the send with the copy shown and nothing left to
			// hide it, or a record of a merge that did not happen.
			if got := hb.eventOf("100"); got != "$copy" {
				t.Errorf("row of X message 100: got %s, want the copy (the merge rolled back)", got)
			}
			hb.untouched("$send", "req-7")

			if _, err := hb.br.DB.Exec(hb.ctx, `DROP TRIGGER hachi_write_fails`); err != nil {
				t.Fatal(err)
			}
			hachiEchoPaths[1].run(hb, hachiChat, "req-7", "100")
			hb.merged("100", "$send", "$copy", "req-7")
		})
	}
}

func TestHachiMergeWaitsWhenTheCopyCannotBeChecked(t *testing.T) {
	hb := newHachiBridge(t, true, true)
	hb.send("req-11", "$send")
	hb.restart()
	hb.bridgedCopy(hachiChat, "100", "$copy")
	hb.copies.setCheckErr("$copy", errors.New("Matrix side unreachable"))

	hachiEchoPaths[1].run(hb, hachiChat, "req-11", "100")
	// Whether X's message is a copy is not known: nothing is merged or reported, and the link stays for the echo's next
	// delivery.
	if got := hb.eventOf("100"); got != "$copy" {
		t.Errorf("row of X message 100: got %s, want the copy", got)
	}
	hb.untouched("$send", "req-11")
	if hb.tc.inFlight("req-11") != nil {
		t.Error("the send was restored for an echo whose message has a row")
	}

	hb.copies.setCheckErr("$copy", nil)
	hachiEchoPaths[2].run(hb, hachiChat, "req-11", "100")
	hb.merged("100", "$send", "$copy", "req-11")
}

func TestHachiMatchedEchoMergesACopy(t *testing.T) {
	// bridgev2 matched a live echo to the pending send (echoMatched) and passes it the send's event.
	matched := func(hb *hachiBridge, msgID string) (bool, error) {
		return hb.tc.echoMatched(hb.portal(hachiChat), "req-8")(nil, &database.Message{ID: MakeMessageID(msgID), MXID: "$send"})
	}
	// First: it shortens echoSaveWait, which only its own forgetOnceSaved reads; it is set back once that one logged
	// that it gave up.
	t.Run("saved for another event", func(t *testing.T) {
		hb := newHachiBridge(t, true, true)
		logged := make(hachiLog, 256)
		hb.tc.userLogin.Log = zerolog.New(logged)
		hb.send("req-8", "$send")
		wait := echoSaveWait
		echoSaveWait = 300 * time.Millisecond
		if save, err := matched(hb, "100"); !save || err != nil {
			t.Fatalf("echo handler: got %v, %v; want bridgev2 to save the message for the send", save, err)
		}
		hb.row(hachiChat, "100", "", "$other") // X's message saved, but not as the send
		for timeout := time.After(10 * time.Second); ; {
			select {
			case line := <-logged:
				if !strings.Contains(line, "was not saved") {
					continue
				}
			case <-timeout:
				t.Fatal("the matched echo's row was looked for past echoSaveWait")
			}
			break
		}
		echoSaveWait = wait
		if !hb.linked("req-8") {
			t.Error("the link was cleared though the send's row was never saved")
		}
	})
	t.Run("a copy", func(t *testing.T) {
		hb := newHachiBridge(t, true, true)
		hb.send("req-8", "$send")
		hb.bridgedCopy(hachiChat, "100", "$copy")
		if save, err := matched(hb, "100"); save || err != nil {
			t.Fatalf("echo handler: got %v, %v; want no save and no error (bridgev2 reports the send sent)", save, err)
		}
		if got := hb.eventOf("100"); got != "$send" {
			t.Errorf("row of X message 100: got %s, want the send", got)
		}
		if got := hb.copies.hiddenCopies(); !slices.Equal(got, []id.EventID{"$copy"}) {
			t.Errorf("hidden: got %v, want the copy", got)
		}
		if hb.linked("req-8") || hb.tc.inFlight("req-8") != nil {
			t.Error("the send is not settled")
		}
	})
	t.Run("a failed hide", func(t *testing.T) {
		hb := newHachiBridge(t, true, true)
		hb.send("req-8", "$send")
		hb.bridgedCopy(hachiChat, "100", "$copy")
		hb.copies.setHideErr("$copy", errors.New("Matrix side unreachable"))
		if save, err := matched(hb, "100"); save || !errors.Is(err, bridgev2.ErrRemoteEchoTimeout) {
			t.Fatalf("echo handler: got %v, %v; want the send reported as one X did not confirm", save, err)
		}
		if !hb.linked("req-8") || !hb.mergeLeft("$send") {
			t.Error("the send's link or the merge's record is gone before the copy is hidden")
		}
	})
	t.Run("no row yet", func(t *testing.T) {
		hb := newHachiBridge(t, true, true)
		hb.send("req-8", "$send")
		if save, err := matched(hb, "100"); !save || err != nil {
			t.Fatalf("echo handler: got %v, %v; want bridgev2 to save the message for the send", save, err)
		}
		if !hb.linked("req-8") {
			t.Fatal("the link was cleared before bridgev2 saved the message")
		}
		hb.row(hachiChat, "100", "", "$send") // bridgev2's save
		deadline := time.Now().Add(echoSaveWait)
		for hb.linked("req-8") && time.Now().Before(deadline) {
			time.Sleep(20 * time.Millisecond)
		}
		if hb.linked("req-8") {
			t.Error("the link stayed after bridgev2 saved the message")
		}
	})
}

func TestHachiFinishMergesAtStart(t *testing.T) {
	hb := newHachiBridge(t, true, true)
	record := func(send id.EventID, raw string) {
		if err := hb.br.DB.KV.SetWithError(hb.ctx, echoCopyKey(send), raw); err != nil {
			t.Fatal(err)
		}
	}
	merge := func(send, cp id.EventID, shown bool) {
		raw, _ := json.Marshal(&echoCopy{RoomID: hachiChatRoom, Copy: cp})
		record(send, string(raw))
		if shown {
			hb.copies.shown[cp] = hachiChatRoom
		}
	}
	merge("$send-1", "$copy-1", true)  // finished now
	merge("$send-2", "$copy-2", false) // the copy is gone already: nothing to hide
	merge("$send-3", "$copy-3", true)  // its hide fails again
	hb.copies.setHideErr("$copy-3", errors.New("Matrix side unreachable"))
	record("$send-4", "not a record") // dropped
	merge("$send-5", "$copy-5", true) // whether it is a copy cannot be checked
	hb.copies.setCheckErr("$copy-5", errors.New("Matrix side unreachable"))

	left, err := hb.conn.HachiFinishMerges(hb.ctx)
	if left != 2 || err != nil {
		t.Fatalf("HachiFinishMerges: got %d left, %v; want 2 left", left, err)
	}
	if got := hb.copies.hiddenCopies(); !slices.Equal(got, []id.EventID{"$copy-1"}) {
		t.Errorf("hidden: got %v, want $copy-1", got)
	}
	for send, want := range map[id.EventID]bool{"$send-1": false, "$send-2": false, "$send-3": true, "$send-4": false, "$send-5": true} {
		if got := hb.mergeLeft(send); got != want {
			t.Errorf("record of %s left: got %v, want %v", send, got, want)
		}
	}

	hb.row(hachiChat, "100", "", "$send-1")
	hb.row(hachiChat, "101", "", "$send-3")
	for send, want := range map[id.EventID]bool{"$send-1": true, "$send-6": false} {
		if ok, err := hb.conn.HachiSendConfirmed(hb.ctx, send); ok != want || err != nil {
			t.Errorf("HachiSendConfirmed(%s): got %v, %v; want %v", send, ok, err, want)
		}
	}
	if ok, err := hb.conn.HachiSendConfirmed(hb.ctx, "$send-3"); ok || err == nil {
		t.Errorf("HachiSendConfirmed with its merge unfinished: got %v, %v; want false and the error", ok, err)
	}
}

func TestHachiStartChecksOnANewDatabase(t *testing.T) {
	// Hachi Bridge runs both before bridgev2 creates its tables.
	hb := newHachiBridge(t, true, false)
	if ok, err := hb.conn.HachiSendConfirmed(hb.ctx, "$send"); ok || err != nil {
		t.Errorf("HachiSendConfirmed: got %v, %v; want false without an error", ok, err)
	}
	if left, err := hb.conn.HachiFinishMerges(hb.ctx); left != 0 || err != nil {
		t.Errorf("HachiFinishMerges: got %d, %v; want 0 without an error", left, err)
	}
}

// hachiPage answers every request with one X Chat conversation page.
type hachiPage struct{ body string }

func (p hachiPage) RoundTrip(r *http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: http.StatusOK, Request: r, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(p.body))}, nil
}

// xchatCatchUp is X Chat's forward catch-up of hachiChat after anchor, fetching one page that holds only X message
// seqID from sender, with requestID, sent at sentAt. Under the portal lock (bridgev2's own catch-up). Adapted from
// hachi's verification of task #544 (a synthetic X Chat page).
func (hb *hachiBridge) xchatCatchUp(anchor id.EventID, seqID, sender, requestID string, sentAt time.Time) {
	hb.t.Helper()
	conv := string(hachiChat.ID)
	text, now := "sample reply", fmt.Sprint(sentAt.UnixMilli())
	contents, err := payload.Encode(&payload.MessageEntryHolder{Contents: &payload.MessageEntryContents{Message: &payload.MessageContents{MessageText: &text}}})
	if err != nil {
		hb.t.Fatal(err)
	}
	raw, err := payload.Encode(&payload.MessageEvent{SequenceId: &seqID, MessageId: &requestID, SenderId: &sender, ConversationId: &conv, CreatedAtMsec: &now,
		Detail: &payload.MessageEventDetail{MessageCreateEvent: &payload.MessageCreateEvent{Contents: contents}}})
	if err != nil {
		hb.t.Fatal(err)
	}
	row, err := hb.br.DB.Message.GetPartByMXID(hb.ctx, anchor)
	if err != nil || row == nil {
		hb.t.Fatalf("anchor %s: %v", anchor, err)
	}
	client := twittermeow.NewClient(cookies.NewCookies(map[string]string{}), nil, zerolog.Nop())
	client.HTTP = &http.Client{Transport: hachiPage{fmt.Sprintf(`{"data":{"get_conversation_page":{"encoded_message_events":[%q],"has_more":false}}}`, base64.StdEncoding.EncodeToString(raw))}}
	hb.tc.client = client
	page, err := hb.tc.fetchXChatPage(hb.ctx, hb.portal(hachiChat), conv, "0", 10, row, true)
	if err != nil {
		hb.t.Fatal(err)
	}
	if page.encodedEventCount != 1 || page.decodeFailedCount != 0 || len(page.messages) != 0 || page.nextCursor != seqID {
		hb.t.Fatalf("the page's message was not decoded and skipped at the anchor: %+v", page)
	}
}

// hachiAnchors are the rows forward catch-up can start after when the echo comes again: the copy itself, or a later
// message (the echo is then older than the anchor). Either way catch-up skips the echo without converting it.
var hachiAnchors = []struct {
	name  string
	setup func(hb *hachiBridge) id.EventID
}{
	{"anchored at the copy", func(hb *hachiBridge) id.EventID { return "$copy" }},
	{"anchored at a later reply", func(hb *hachiBridge) id.EventID {
		hb.row(hachiChat, "1880000000000000000", "", "$reply")
		return "$reply"
	}},
}

func TestHachiXChatCatchUpSkipMergesTheCopy(t *testing.T) {
	const seqID = "1870000000000000000"
	for _, anchor := range hachiAnchors {
		t.Run(anchor.name, func(t *testing.T) {
			hb := newHachiBridge(t, true, true)
			hb.send("req-9", "$send")
			hb.restart()
			hb.bridgedCopy(hachiChat, seqID, "$copy")
			after := anchor.setup(hb)
			sentAt := time.Now().Add(-time.Minute)

			hb.xchatCatchUp(after, seqID, hachiOther, "req-9", sentAt)
			hb.untouched("$send", "req-9")
			if got := hb.eventOf(seqID); got != "$copy" {
				t.Errorf("another sender's message with the request ID: got the row %s, want the copy", got)
			}

			hb.xchatCatchUp(after, seqID, hachiSelf, "req-9", sentAt)
			hb.merged(seqID, "$send", "$copy", "req-9")
		})
	}
}

// restCatchUp is REST forward catch-up of hachiChat after anchor, fetching one page that holds only X message seqID from
// sender, with requestID. Under the portal lock (bridgev2's own catch-up).
func (hb *hachiBridge) restCatchUp(anchor id.EventID, seqID, sender, requestID string) {
	hb.t.Helper()
	conv := ConvertConversationIDToRESTAPI(string(hachiChat.ID))
	msg := &types.Message{ID: seqID, Time: fmt.Sprint(time.Now().UnixMilli()), RequestID: requestID, ConversationID: conv,
		MessageData: types.MessageData{ID: seqID, Time: fmt.Sprint(time.Now().UnixMilli()), SenderID: sender, RecipientID: hachiOther, Text: "sample reply"}}
	body, err := json.Marshal(map[string]any{"conversation_timeline": map[string]any{"entries": []any{map[string]any{"message": msg}}}})
	if err != nil {
		hb.t.Fatal(err)
	}
	row, err := hb.br.DB.Message.GetPartByMXID(hb.ctx, anchor)
	if err != nil || row == nil {
		hb.t.Fatalf("anchor %s: %v", anchor, err)
	}
	client := twittermeow.NewClient(cookies.NewCookies(map[string]string{}), nil, zerolog.Nop())
	client.HTTP = &http.Client{Transport: hachiPage{string(body)}}
	hb.tc.client = client
	resp, err := hb.tc.fetchRESTMessages(hb.ctx, conv, bridgev2.FetchMessagesParams{Portal: hb.portal(hachiChat), Forward: true, AnchorMessage: row, Count: 10})
	if err != nil {
		hb.t.Fatal(err)
	}
	if len(resp.Messages) != 0 {
		hb.t.Fatalf("the page's message was not skipped at the anchor: %d messages", len(resp.Messages))
	}
}

func TestHachiRESTCatchUpSkipMergesTheCopy(t *testing.T) {
	const seqID = "1870000000000000001" // X's ID dates the message (December 2024), before any anchor row here
	for _, anchor := range hachiAnchors {
		t.Run(anchor.name, func(t *testing.T) {
			hb := newHachiBridge(t, true, true)
			hb.send("req-10", "$send")
			hb.restart()
			hb.bridgedCopy(hachiChat, seqID, "$copy")
			after := anchor.setup(hb)

			hb.restCatchUp(after, seqID, hachiOther, "req-10")
			hb.untouched("$send", "req-10")
			if got := hb.eventOf(seqID); got != "$copy" {
				t.Errorf("another sender's message with the request ID: got the row %s, want the copy", got)
			}

			hb.restCatchUp(after, seqID, hachiSelf, "req-10")
			hb.merged(seqID, "$send", "$copy", "req-10")
		})
	}
}

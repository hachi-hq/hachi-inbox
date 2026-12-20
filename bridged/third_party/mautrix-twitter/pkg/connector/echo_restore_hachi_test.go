package connector

// Hachi test (task #544): a live echo of the owner's send restores the send only when bridgev2 reads its transaction ID,
// which bridgev2 does under the portal lock right before it matches pending sends. Everything else about the event is
// the X message itself.

import (
	"context"
	"testing"
	"time"

	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/bridgev2/simplevent"

	"go.mau.fi/mautrix-twitter/pkg/twittermeow/data/types"
)

func hachiEchoEvent(txnID networkid.TransactionID) *simplevent.Message[*types.MessageData] {
	return &simplevent.Message[*types.MessageData]{
		EventMeta: simplevent.EventMeta{
			Type:      bridgev2.RemoteEventMessage,
			PortalKey: networkid.PortalKey{ID: "1111-2222", Receiver: "1111"},
			Sender:    bridgev2.EventSender{IsFromMe: true},
			Timestamp: time.UnixMilli(1_700_000_000_000),
		},
		ID:            "77",
		TransactionID: txnID,
		Data:          &types.MessageData{ID: "77", SenderID: "1111", Text: "sample reply"},
	}
}

func TestHachiOwnEchoRestoresWhenBridgev2ReadsItsTransactionID(t *testing.T) {
	restores := 0
	evt := hachiEchoEvent("req-1")
	var echo bridgev2.RemoteEvent = &ownEcho{Message: evt, restore: func() { restores++ }}

	msg, ok := echo.(bridgev2.RemoteMessageWithTransactionID)
	if !ok {
		t.Fatal("ownEcho is not a RemoteMessageWithTransactionID: bridgev2 would never match it to the send")
	}
	if _, ok := echo.(bridgev2.RemoteMessageUpsert); !ok {
		t.Error("ownEcho lost the X message's HandleExisting")
	}
	if _, ok := echo.(bridgev2.RemoteEventWithTimestamp); !ok {
		t.Error("ownEcho lost the X message's timestamp")
	}
	if msg.GetID() != "77" || msg.GetType() != bridgev2.RemoteEventMessage || msg.GetPortalKey() != evt.PortalKey || !msg.GetSender().IsFromMe {
		t.Errorf("ownEcho changed the X message: id %q, type %v, portal %v", msg.GetID(), msg.GetType(), msg.GetPortalKey())
	}
	if restores != 0 {
		t.Fatalf("restored %d times before bridgev2 read the transaction ID", restores)
	}
	if got := msg.GetTransactionID(); got != "req-1" {
		t.Errorf("transaction ID %q, want req-1", got)
	}
	if restores != 1 {
		t.Errorf("restored %d times on reading the transaction ID, want 1", restores)
	}
}

func TestHachiRestoringEchoWrapsOnlyAnEchoWithItsRequestID(t *testing.T) {
	tc := hachiOfflineClient("1111")
	ctx := context.Background()

	plain := hachiEchoEvent("77")
	if got := tc.restoringEcho(ctx, plain, false, "77"); got != bridgev2.RemoteEvent(plain) {
		t.Errorf("someone else's message: got %T, want the X message as it is", got)
	}
	noTxn := hachiEchoEvent("")
	if got := tc.restoringEcho(ctx, noTxn, true, "77"); got != bridgev2.RemoteEvent(noTxn) {
		t.Errorf("own message without a request ID: got %T, want the X message as it is", got)
	}

	own := hachiEchoEvent("req-1")
	wrapped, ok := tc.restoringEcho(ctx, own, true, "77").(*ownEcho)
	if !ok || wrapped.Message != own {
		t.Fatalf("own echo: got %T, want an ownEcho around the X message", wrapped)
	}
	// A send of this run is still in memory (waiting for X's answer or its echo): restoring leaves it to bridgev2's own
	// pending entry, and touches nothing else.
	busy := &sendInFlight{portal: own.PortalKey, awaiting: true}
	tc.sendsInFlight.Store("req-1", busy)
	if got := wrapped.GetTransactionID(); got != "req-1" {
		t.Errorf("transaction ID %q, want req-1", got)
	}
	if tc.inFlight("req-1") != busy {
		t.Error("restoring replaced the send that is still in memory")
	}
}

func TestHachiRestoreWithoutThePortalLockLeavesAConfirmedSendToTheChatsTurn(t *testing.T) {
	tc := hachiOfflineClient("1111")
	ctx := context.Background()
	key := networkid.PortalKey{ID: "1111-2222", Receiver: "1111"}
	other := networkid.PortalKey{ID: "1111-3333", Receiver: "1111"}
	sends := map[string]*sendInFlight{
		"req-waiting":   {portal: key, ignoring: true},
		"req-awaiting":  {portal: key, awaiting: true},
		"req-confirmed": {portal: key, confirmedAt: time.Now()},
	}
	for requestID, s := range sends {
		tc.sendsInFlight.Store(requestID, s)
	}

	if !tc.restorePendingSend(ctx, key, "req-confirmed", "77", false) {
		t.Error("gap catch-up, a send X confirmed in this chat: want the restore in the chat's turn, after its save")
	}
	for name, c := range map[string]struct {
		key       networkid.PortalKey
		requestID networkid.TransactionID
	}{
		"a send waiting for X's answer":      {key, "req-waiting"},
		"a send waiting for its echo":        {key, "req-awaiting"},
		"a send X confirmed in another chat": {other, "req-confirmed"},
	} {
		if tc.restorePendingSend(ctx, c.key, c.requestID, "77", false) {
			t.Errorf("%s: want no restore at all, not one in the chat's turn", name)
		}
	}
	// Without the lock nothing is taken over: the confirmed send may be being saved.
	for requestID, s := range sends {
		if tc.inFlight(requestID) != s {
			t.Errorf("%s: the send in memory was replaced", requestID)
		}
	}
}

func TestHachiPortalTurnOnlyRunsItsFunction(t *testing.T) {
	ran := 0
	var evt bridgev2.RemoteEvent = &portalTurn{key: networkid.PortalKey{ID: "1111-2222", Receiver: "1111"}, run: func() { ran++ }}
	if evt.GetType() != bridgev2.RemoteEventUnknown || evt.GetPortalKey().ID != "1111-2222" {
		t.Errorf("type %v, portal %v: want an unknown event for the chat", evt.GetType(), evt.GetPortalKey())
	}
	// Nothing bridgev2 would bridge, or create a room for.
	if _, ok := evt.(bridgev2.RemoteMessage); ok {
		t.Error("a turn is a message")
	}
	if _, ok := evt.(bridgev2.RemoteEventThatMayCreatePortal); ok {
		t.Error("a turn may create a room")
	}
	pre, ok := evt.(bridgev2.RemotePreHandlerWithResult)
	if !ok {
		t.Fatal("a turn has no PreHandleWithResult: bridgev2 would not run it in the chat's turn")
	}
	res := pre.PreHandleWithResult(context.Background(), nil)
	if ran != 1 || res == nil || !res.Success || !res.Ignored {
		t.Errorf("ran %d times, result %+v: want once, then ignored", ran, res)
	}
}

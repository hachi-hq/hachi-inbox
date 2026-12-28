package bridges_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/networkid"

	"github.com/hachi-hq/hachi-inbox/bridged/internal/bridges"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/fakenet"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/store"
	"github.com/hachi-hq/hachi-inbox/bridged/msgpart"
)

// history is fakenet with older messages: left batches of two, then the chat's start.
type history struct {
	*fakenet.Connector
	left, asked int
	out         bool         // signed out
	meanwhile   func() error // another fill stores some, then this fetch fails
	kind        string
}

type client struct {
	*fakenet.Client
	h *history
}

func (h *history) LoadUserLogin(ctx context.Context, login *bridgev2.UserLogin) error {
	if err := h.Connector.LoadUserLogin(ctx, login); err != nil {
		return err
	}
	login.Client = &client{login.Client.(*fakenet.Client), h}
	return nil
}

func (c *client) IsLoggedIn() bool { return !c.h.out }

func (c *client) FetchMessages(_ context.Context, p bridgev2.FetchMessagesParams) (*bridgev2.FetchMessagesResponse, error) {
	if c.h.meanwhile != nil {
		return nil, c.h.meanwhile()
	}
	if c.h.asked++; c.h.left == 0 {
		return &bridgev2.FetchMessagesResponse{}, nil
	}
	c.h.left--
	resp := &bridgev2.FetchMessagesResponse{HasMore: c.h.left > 0}
	for i := 2; i > 0; i-- {
		resp.Messages = append(resp.Messages, &bridgev2.BackfillMessage{
			ConvertedMessage: &bridgev2.ConvertedMessage{Parts: []*bridgev2.ConvertedMessagePart{msgpart.Of(msgpart.Contact, "older")}},
			Sender:           bridgev2.EventSender{Sender: "ann"}, ID: networkid.MessageID(fmt.Sprintf("old%d-%d", c.h.left, i)),
			Timestamp: p.AnchorMessage.Timestamp.Add(-time.Duration(i) * time.Minute),
		})
	}
	return resp, nil
}

func open(t *testing.T, dir string, h *history) (*bridges.Bridge, *store.Store) {
	t.Helper()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	h.Connector = fakenet.New()
	net := fakenet.Network(h.Connector)
	net.NewConnector = func() (bridgev2.NetworkConnector, error) { return h, nil }
	net.ChatKind = func(p *database.Portal) (string, int) { return h.kind, 1000 }
	b, err := bridges.Open(net, dir, st, zerolog.Nop(), bridges.Hooks{})
	if err == nil {
		err = b.Start(context.Background())
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { b.Stop(); _ = st.Close() })
	return b, st
}

func chat(t *testing.T, h *history, st *store.Store, text string) *store.Room {
	t.Helper()
	ctx := context.Background()
	if err := h.LogIn(ctx, "me", "Me"); err != nil {
		t.Fatal(err)
	}
	if _, err := h.CreateChat(ctx, "me", "c", "Ann", true, []fakenet.Participant{{ID: "ann", Name: "Ann"}}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.Receive(ctx, fakenet.Incoming{ChatID: "c", SenderID: "ann", Text: text}); err != nil {
		t.Fatal(err)
	}
	return theRoom(t, st)
}

func theRoom(t *testing.T, st *store.Store) *store.Room {
	t.Helper()
	rooms, _, err := st.ListRooms(context.Background(), store.RoomQuery{Limit: 2})
	if err != nil || len(rooms) != 1 {
		t.Fatal(rooms, err)
	}
	return rooms[0]
}

// Older pages come from the network where the store ends, past the batches the bridge fetches by itself, to the start.
func TestPageGoesOnAtTheNetwork(t *testing.T) {
	h := &history{left: 3}
	b, st := open(t, t.TempDir(), h)
	room, ctx := chat(t, h, st, "newest"), context.Background()
	page := func(cursor *int64) ([]*store.Event, bool, error) {
		return bridges.Page(ctx, st, b, room, cursor, false, 10)
	}

	evts, more, err := page(nil)
	if len(evts) != 1 || more || err != nil {
		t.Fatalf("a chat without a history task: %d %v %v", len(evts), more, err)
	}
	// The bridge fetched its most batches (BridgeConfig: 10) and calls it done.
	task := &database.BackfillTask{PortalKey: networkid.PortalKey{ID: "c", Receiver: "me"}, UserLoginID: "me", BatchCount: 10, IsDone: true, QueueDone: true, NextDispatchMinTS: time.Now().Add(time.Hour)}
	if err = b.BR.DB.BackfillTask.Upsert(ctx, task); err != nil {
		t.Fatal(err)
	}
	if evts, more, err = page(nil); len(evts) != 1 || !more || err != nil || h.asked != 0 {
		t.Fatalf("the newest page: %d %v %v, asked %d", len(evts), more, err, h.asked)
	}
	h.out = true
	if evts, _, err = page(&evts[0].SortKey); !errors.Is(err, bridgev2.ErrNotLoggedIn) {
		t.Fatalf("signed out: %d %v", len(evts), err)
	}
	h.out = false
	// A fetch that fails: the error, but not when messages came in while it ran.
	top, _, _ := page(nil)
	newest := top[0]
	h.meanwhile = func() error { return errors.New("no answer") }
	if evts, _, err = page(&newest.SortKey); err == nil {
		t.Fatalf("a failed fetch: %d", len(evts))
	}
	h.meanwhile = func() error {
		early := *newest
		early.ID, early.NetMsgID, early.TSMS = "$early", "early", newest.TSMS-1000
		if _, err := st.InsertEvents(ctx, []*store.Event{&early}, false, true); err != nil {
			t.Error(err)
		}
		return errors.New("no answer")
	}
	if evts, more, err = page(&newest.SortKey); len(evts) != 1 || !more || err != nil {
		t.Fatalf("a failed fetch, some came meanwhile: %d %v %v", len(evts), more, err)
	}
	h.meanwhile = nil
	if err = st.HideEvent(ctx, "$early"); err != nil {
		t.Fatal(err)
	}
	evts, more, err = page(nil)
	for i := range 3 {
		if evts, more, err = page(&evts[0].SortKey); len(evts) != 2 || more != (i < 2) || err != nil {
			t.Fatalf("older page %d: %d %v %v", i, len(evts), more, err)
		}
	}
	if evts, more, err = page(&evts[0].SortKey); len(evts) != 0 || more || err != nil || h.asked != 3 {
		t.Fatalf("before the start: %d %v %v, asked %d", len(evts), more, err, h.asked)
	}
}

// Nothing of a long message is cut on its way to the store (bridgev2 cuts at a homeserver's 64 KB unless told).
func TestLongMessageKeepsItsEnd(t *testing.T) {
	h := &history{}
	_, st := open(t, t.TempDir(), h)
	text := strings.Repeat("é", 60_000) + "end"
	room := chat(t, h, st, text)
	evts, _, err := st.ListEvents(context.Background(), room.ID, nil, false, 1, false)
	if err != nil || evts[0].Text != text {
		t.Fatalf("%d bytes of %d, %v", len(evts[0].Text), len(text), err)
	}
}

// What a chat is on its network is kept as bridgev2 says it, and said of every chat again at each start, so a chat from
// before this was kept has it too.
func TestChatFactsFromThePortal(t *testing.T) {
	dir, ctx := t.TempDir(), context.Background()
	h := &history{kind: "channel"}
	b, st := open(t, dir, h)
	room := chat(t, h, st, "hi")
	if room.Kind != "channel" || room.MemberCount != 1000 || room.IsSpace {
		t.Fatalf("%+v", room)
	}
	if err := st.SetRoomField(ctx, room.ID, "kind", ""); err != nil {
		t.Fatal(err)
	}
	portal, err := b.BR.GetExistingPortalByKey(ctx, networkid.PortalKey{ID: "c", Receiver: "me"})
	if err != nil {
		t.Fatal(err)
	}
	b.Stop()
	_ = st.Close()
	b, st = open(t, dir, h)
	if room = theRoom(t, st); room.Kind != "channel" {
		t.Fatalf("after a start: %+v", room)
	}
	portal, _ = b.BR.GetExistingPortalByKey(ctx, portal.PortalKey)
	portal.RoomType = database.RoomTypeSpace
	portal.UpdateBridgeInfo(ctx)
	if room, err = st.GetRoom(ctx, room.ID); err != nil || !room.IsSpace {
		t.Fatalf("a space is no chat: %+v %v", room, err)
	}
}

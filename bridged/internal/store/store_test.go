package store

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/hachi-hq/hachi-inbox/bridged/internal/ids"
)

func open(t *testing.T) *Store {
	t.Helper()
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func room(t *testing.T, s *Store, id, receiver, name string, dm bool) {
	t.Helper()
	if _, err := s.CreateRoom(context.Background(), Room{ID: id, BridgeID: "local-fakenet", PortalID: id, Receiver: receiver, Name: name, IsDM: dm, CreatedMS: 1000}); err != nil {
		t.Fatal(err)
	}
}

func msg(t *testing.T, s *Store, room, id string, ts int64, text string, mine bool) *Event {
	t.Helper()
	e := &Event{ID: id, RoomID: room, Sender: "@a:x", TSMS: ts, Type: "TEXT", Text: text, IsSender: mine}
	if ok, err := s.InsertEvent(context.Background(), e); err != nil || !ok {
		t.Fatalf("insert %s: %v %v", id, ok, err)
	}
	return e
}

func TestSortKeysAndDedupe(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	room(t, s, "!r", "l1", "R", false)
	a := msg(t, s, "!r", "$a", 5000, "one", false)
	b := msg(t, s, "!r", "$b", 5000, "two", false)
	// History (backfill) lands by its timestamp, before the newer live messages.
	c := &Event{ID: "$c", RoomID: "!r", Sender: "@a:x", TSMS: 4000, Type: "TEXT", Text: "older"}
	if got, err := s.InsertEvents(ctx, []*Event{c}, false, true); err != nil || len(got) != 1 {
		t.Fatalf("backfill: %v %v", got, err)
	}
	if a.SortKey != ids.SortKey(5000, 0) || b.SortKey != ids.SortKey(5000, 1) || c.SortKey != ids.SortKey(4000, 0) {
		t.Fatalf("sort keys: %d %d %d", a.SortKey, b.SortKey, c.SortKey)
	}
	// The same event again (backfill + live) is skipped.
	if ok, err := s.InsertEvent(ctx, &Event{ID: "$a", RoomID: "!r", TSMS: 9999, Type: "TEXT"}); ok || err != nil {
		t.Fatalf("duplicate insert: %v %v", ok, err)
	}
	// Events for an unknown room are dropped.
	if ok, err := s.InsertEvent(ctx, &Event{ID: "$z", RoomID: "!nope", TSMS: 1, Type: "TEXT"}); ok || err != nil {
		t.Fatalf("orphan insert: %v %v", ok, err)
	}
	page, more, err := s.ListEvents(ctx, "!r", nil, false, 2, false)
	if err != nil || !more || len(page) != 2 || page[0].ID != "$a" || page[1].ID != "$b" {
		t.Fatalf("newest page: %v %v %v", page, more, err)
	}
	older, more, _ := s.ListEvents(ctx, "!r", &page[0].SortKey, false, 2, false)
	if more || len(older) != 1 || older[0].ID != "$c" {
		t.Fatalf("older page: %v %v", older, more)
	}
	newer, _, _ := s.ListEvents(ctx, "!r", &older[0].SortKey, true, 10, false)
	if len(newer) != 2 || newer[0].ID != "$a" {
		t.Fatalf("newer page: %v", newer)
	}
}

// A live event sorts after everything already in the room, whatever its timestamp says: a reply
// stamped in whole seconds (WhatsApp) in the same second as our own send comes after it and is
// unread, not hidden behind the read marker our send moved.
func TestLiveEventsSortByArrival(t *testing.T) {
	cases := []struct {
		name      string
		mineTS    int64
		replyTS   int64
		wantAfter bool
	}{
		{"reply stamped earlier in the same second", 1_700_000_000_300, 1_700_000_000_000, true},
		{"reply stamped later", 1_700_000_000_300, 1_700_000_001_000, true},
		{"reply stamped minutes earlier (clock skew)", 1_700_000_300_000, 1_700_000_000_000, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := open(t)
			ctx := context.Background()
			room(t, s, "!r", "l1", "R", true)
			mine := msg(t, s, "!r", "$mine", c.mineTS, "hi", true)
			reply := msg(t, s, "!r", "$reply", c.replyTS, "hello back", false)
			if (reply.SortKey > mine.SortKey) != c.wantAfter {
				t.Fatalf("reply key %d, mine %d", reply.SortKey, mine.SortKey)
			}
			if reply.SortKey < ids.SortKey(c.replyTS, 0) {
				t.Fatalf("reply key %d is below its own timestamp", reply.SortKey)
			}
			r, _ := s.GetRoom(ctx, "!r")
			if r.Unread != 1 {
				t.Fatalf("unread %d, want 1", r.Unread)
			}
			if last, _ := s.LastEvent(ctx, "!r"); last == nil || last.ID != "$reply" {
				t.Fatalf("preview %+v, want the reply", last)
			}
		})
	}
}

func TestConcurrentSortKeysUnique(t *testing.T) {
	s := open(t)
	room(t, s, "!r", "l1", "R", false)
	var wg sync.WaitGroup
	for i := 0; i < 40; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, _ = s.InsertEvent(context.Background(), &Event{ID: fmt.Sprintf("$%d", i), RoomID: "!r", TSMS: 7000, Type: "TEXT"})
		}(i)
	}
	wg.Wait()
	evts, _, err := s.ListEvents(context.Background(), "!r", nil, false, 100, true)
	if err != nil || len(evts) != 40 {
		t.Fatalf("events: %d %v", len(evts), err)
	}
	seen := map[int64]bool{}
	for _, e := range evts {
		if seen[e.SortKey] {
			t.Fatalf("duplicate sort key %d", e.SortKey)
		}
		seen[e.SortKey] = true
	}
}

func TestUnreadReadAndInbox(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	room(t, s, "!r", "l1", "R", true)
	msg(t, s, "!r", "$1", 1000, "a", false)
	e2 := msg(t, s, "!r", "$2", 2000, "b", false)
	msg(t, s, "!r", "$3", 3000, "c", false)
	r, _ := s.GetRoom(ctx, "!r")
	if r.Unread != 3 || r.LastActivityMS != 3000 {
		t.Fatalf("unread %d, activity %d", r.Unread, r.LastActivityMS)
	}
	_ = s.MarkRead(ctx, "!r", e2.SortKey, false)
	r, _ = s.GetRoom(ctx, "!r")
	if r.Unread != 1 {
		t.Fatalf("after read: %d", r.Unread)
	}
	// Our own message means we read the chat up to there.
	msg(t, s, "!r", "$4", 4000, "mine", true)
	r, _ = s.GetRoom(ctx, "!r")
	if r.Unread != 0 {
		t.Fatalf("after own message: %d", r.Unread)
	}
	// The read marker never moves back.
	_ = s.MarkRead(ctx, "!r", e2.SortKey, false)
	if r2, _ := s.GetRoom(ctx, "!r"); r2.LastReadSort != r.LastReadSort {
		t.Fatal("read marker moved back")
	}
	if err := s.SetDraft(ctx, "!r", "x"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetDraft(ctx, "!r", "y"); !errors.Is(err, ErrDraftExists) {
		t.Fatalf("draft over draft: %v", err)
	}
	if err := s.SetDraft(ctx, "!r", ""); err != nil {
		t.Fatal(err)
	}
}

func TestListRoomsFilters(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	room(t, s, "!dm", "l1", "Alice Chen", true)
	room(t, s, "!grp", "l1", "Book club 陈小明", false)
	room(t, s, "!other", "l2", "Bob", true)
	msg(t, s, "!dm", "$d", 3000, "hi", false)
	msg(t, s, "!grp", "$g", 2000, "hey", true)
	msg(t, s, "!other", "$o", 1000, "yo", false)
	_ = s.SetInbox(ctx, "!other", "archived", true, false)
	_ = s.SetInbox(ctx, "!grp", "low_priority", true, false)
	_ = s.SetInbox(ctx, "!grp", "pinned", true, false)
	_ = s.SetInbox(ctx, "!other", "pinned", true, false)
	cases := []struct {
		name string
		q    RoomQuery
		want []string
	}{
		{"all, newest first", RoomQuery{}, []string{"!dm", "!grp", "!other"}},
		{"account", RoomQuery{AccountIDs: []string{"local-fakenet_l1"}}, []string{"!dm", "!grp"}},
		{"primary", RoomQuery{Inbox: "primary"}, []string{"!dm"}},
		{"archive", RoomQuery{Inbox: "archive"}, []string{"!other"}},
		{"low priority", RoomQuery{Inbox: "low-priority"}, []string{"!grp"}},
		{"unread only", RoomQuery{UnreadOnly: true}, []string{"!dm", "!other"}},
		{"groups", RoomQuery{Type: "group"}, []string{"!grp"}},
		{"title trigram", RoomQuery{Query: "chen"}, []string{"!dm"}},
		{"title CJK", RoomQuery{Query: "陈小明"}, []string{"!grp"}},
		{"title short word", RoomQuery{Query: "bo"}, []string{"!grp", "!other"}},
		{"title two words", RoomQuery{Query: "book club"}, []string{"!grp"}},
		{"title miss", RoomQuery{Query: "zebra"}, nil},
		{"activity before", RoomQuery{ActivityBefore: 2500}, []string{"!grp", "!other"}},
		{"pinned", RoomQuery{PinnedOnly: true}, []string{"!grp", "!other"}},
		{"pinned, archived", RoomQuery{PinnedOnly: true, Inbox: "archive"}, []string{"!other"}},
		{"pinned, primary", RoomQuery{PinnedOnly: true, Inbox: "primary"}, nil},
		{"pinned, unread", RoomQuery{PinnedOnly: true, UnreadOnly: true}, []string{"!other"}},
		{"pinned, account", RoomQuery{PinnedOnly: true, AccountIDs: []string{"local-fakenet_l1"}}, []string{"!grp"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, _, err := s.ListRooms(ctx, c.q)
			if err != nil {
				t.Fatal(err)
			}
			var ids []string
			for _, r := range got {
				ids = append(ids, r.ID)
			}
			if fmt.Sprint(ids) != fmt.Sprint(c.want) {
				t.Fatalf("got %v, want %v", ids, c.want)
			}
		})
	}
	// Paging: before the first, then after the last.
	page, more, _ := s.ListRooms(ctx, RoomQuery{Limit: 1})
	if len(page) != 1 || !more {
		t.Fatal("first page")
	}
	next, _, _ := s.ListRooms(ctx, RoomQuery{Limit: 2, Cursor: &Cursor{T: page[0].LastActivityMS, ID: page[0].ID}})
	if len(next) != 2 || next[0].ID != "!grp" {
		t.Fatalf("next page: %v", next)
	}
	back, _, _ := s.ListRooms(ctx, RoomQuery{Limit: 5, After: true, Cursor: &Cursor{T: next[1].LastActivityMS, ID: next[1].ID}})
	if len(back) != 2 || back[0].ID != "!dm" || back[1].ID != "!grp" {
		t.Fatalf("after page: %v", back)
	}
}

// The owner's pins are listed whole however far down the list they are: a chat pinned long ago, below a
// thousand newer ones, is on the first page of pinnedOnly, and its pages follow on with the cursor like any list's.
func TestListRoomsPinnedPaging(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	for i := 0; i < 1200; i++ {
		id := fmt.Sprintf("!r%04d", i)
		room(t, s, id, "l1", fmt.Sprintf("Chat %d", i), true)
		msg(t, s, id, "$"+id, int64(10_000+i), "hi", false)
	}
	// The three oldest, one of them archived.
	for _, id := range []string{"!r0000", "!r0001", "!r0002"} {
		if err := s.SetInbox(ctx, id, "pinned", true, false); err != nil {
			t.Fatal(err)
		}
	}
	_ = s.SetInbox(ctx, "!r0000", "archived", true, false)
	page, more, err := s.ListRooms(ctx, RoomQuery{PinnedOnly: true, Limit: 2})
	if err != nil || len(page) != 2 || !more || page[0].ID != "!r0002" || page[1].ID != "!r0001" || !page[0].Pinned {
		t.Fatalf("first page: %v %v %v", page, more, err)
	}
	next, more, _ := s.ListRooms(ctx, RoomQuery{PinnedOnly: true, Limit: 2, Cursor: &Cursor{T: page[1].LastActivityMS, ID: page[1].ID}})
	if len(next) != 1 || more || next[0].ID != "!r0000" {
		t.Fatalf("next page: %v %v", next, more)
	}
	all, more, _ := s.ListRooms(ctx, RoomQuery{PinnedOnly: true, Inbox: "primary", Limit: 50})
	if len(all) != 2 || more {
		t.Fatalf("primary pins: %v %v", all, more)
	}
}

// Task #544: a hidden copy leaves the timeline, search and the chat's preview, and clients are told it is gone.
func TestHideEvent(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	room(t, s, "!a", "l1", "A", true)
	msg(t, s, "!a", "$1", 1000, "first", false)
	msg(t, s, "!a", "$2", 2000, "sample reply", true)
	var mu sync.Mutex
	var got []Change
	s.SetNotifier(func(c Change) { mu.Lock(); got = append(got, c); mu.Unlock() })
	if err := s.HideEvent(ctx, "$2"); err != nil {
		t.Fatal(err)
	}
	if e, err := s.GetEvent(ctx, "$2"); err != nil || !e.Hidden || e.Deleted {
		t.Fatalf("hidden event: %+v %v", e, err)
	}
	evs, _, err := s.ListEvents(ctx, "!a", nil, false, 10, false)
	if err != nil || len(evs) != 1 || evs[0].ID != "$1" {
		t.Fatalf("timeline: %v %v", evs, err)
	}
	if hits, _, err := s.SearchEvents(ctx, SearchQuery{Query: "sample"}); err != nil || len(hits) != 0 {
		t.Fatalf("search finds the hidden event: %v %v", hits, err)
	}
	if last, err := s.LastEvent(ctx, "!a"); err != nil || last.ID != "$1" {
		t.Fatalf("chat preview: %+v %v", last, err)
	}
	mu.Lock()
	var deleted []string
	for _, c := range got {
		if c.Kind == MessageDeleted && c.ChatID == "!a" {
			deleted = append(deleted, c.MessageIDs...)
		}
	}
	mu.Unlock()
	if len(deleted) != 1 || deleted[0] != "$2" {
		t.Fatalf("message.deleted: %v (%+v)", deleted, got)
	}
	if err := s.HideEvent(ctx, "$nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown event: %v", err)
	}
}

func TestSearchEvents(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	room(t, s, "!a", "l1", "A", true)
	room(t, s, "!b", "l2", "B", false)
	msg(t, s, "!a", "$1", 1000, "Dinner tonight at 8?", false)
	msg(t, s, "!a", "$2", 2000, "dinner sounds great", true)
	msg(t, s, "!b", "$3", 3000, "明天见！dinner", false)
	msg(t, s, "!b", "$4", 4000, "see https://example.com", false)
	_ = s.RedactEvent(ctx, "$4")
	msg(t, s, "!b", "$5", 5000, "link https://example.org", false)
	if err := s.EditEvent(ctx, "$1", "Lunch tomorrow?", "{}", "", 1500); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name string
		q    SearchQuery
		want []string
	}{
		{"word, newest first", SearchQuery{Query: "dinner"}, []string{"$3", "$2"}},
		{"edited text is found", SearchQuery{Query: "lunch"}, []string{"$1"}},
		{"case and CJK", SearchQuery{Query: "明天见"}, []string{"$3"}},
		{"short word", SearchQuery{Query: "at"}, []string{"$2"}},
		{"chat", SearchQuery{Query: "dinner", RoomIDs: []string{"!a"}}, []string{"$2"}},
		{"account", SearchQuery{Query: "dinner", AccountIDs: []string{"local-fakenet_l2"}}, []string{"$3"}},
		{"sender me", SearchQuery{Sender: "me"}, []string{"$2"}},
		{"sender others", SearchQuery{Query: "dinner", Sender: "others"}, []string{"$3"}},
		{"date after", SearchQuery{DateAfter: 2000}, []string{"$5", "$3"}},
		{"date before", SearchQuery{DateBefore: 2000}, []string{"$1"}},
		{"group chats", SearchQuery{ChatType: "group"}, []string{"$5", "$3"}},
		{"links (deleted excluded)", SearchQuery{MediaTypes: []string{"link"}}, []string{"$5"}},
		{"miss", SearchQuery{Query: "zebra"}, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, _, err := s.SearchEvents(ctx, c.q)
			if err != nil {
				t.Fatal(err)
			}
			var ids []string
			for _, e := range got {
				ids = append(ids, e.ID)
			}
			if fmt.Sprint(ids) != fmt.Sprint(c.want) {
				t.Fatalf("got %v, want %v", ids, c.want)
			}
		})
	}
	page, more, _ := s.SearchEvents(ctx, SearchQuery{Limit: 2})
	if len(page) != 2 || !more {
		t.Fatal("search page")
	}
	rest, _, _ := s.SearchEvents(ctx, SearchQuery{Limit: 10, Cursor: &Cursor{T: page[1].TSMS, ID: SearchKey(page[1])}})
	if len(rest) != 2 || rest[0].ID != "$2" {
		t.Fatalf("search next page: %v", rest)
	}
}

func TestOutboxIdempotency(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	if err := s.AddOutbox(ctx, OutboxEntry{EventID: "$1", RoomID: "!r", IdemKey: "k"}); err != nil {
		t.Fatal(err)
	}
	if err := s.AddOutbox(ctx, OutboxEntry{EventID: "$2", RoomID: "!r", IdemKey: "k"}); !errors.Is(err, ErrDuplicate) {
		t.Fatalf("duplicate key: %v", err)
	}
	// The same key in another chat is another message.
	if err := s.AddOutbox(ctx, OutboxEntry{EventID: "$3", RoomID: "!other", IdemKey: "k"}); err != nil {
		t.Fatal(err)
	}
	if moved, _ := s.SetOutbox(ctx, "$1", OutboxSent, "", ""); !moved {
		t.Fatal("pending → sent")
	}
	// A late status cannot move a finished send.
	if moved, _ := s.SetOutbox(ctx, "$1", OutboxFailed, "X", ""); moved {
		t.Fatal("sent → failed")
	}
	pending, _ := s.PendingOutbox(ctx)
	if len(pending) != 1 || pending[0].EventID != "$3" {
		t.Fatalf("pending: %v", pending)
	}
}

func TestWSLogSeqSurvivesReset(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	now := time.Now().UnixMilli()
	for i := 0; i < 3; i++ {
		if _, err := s.AppendLog(ctx, now, "chat.upserted", "!r", "{}"); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Reset(ctx); err != nil {
		t.Fatal(err)
	}
	seq, _ := s.AppendLog(ctx, now, "chat.upserted", "!r", "{}")
	if seq != 4 {
		t.Fatalf("seq after reset = %d, want 4", seq)
	}
	_, _ = s.AppendLog(ctx, now-8*24*3600*1000, "chat.upserted", "!r", "{}")
	if err := s.PruneLog(ctx, now-7*24*3600*1000); err != nil {
		t.Fatal(err)
	}
	oldest, newest, top := s.LogBounds(ctx)
	if oldest != 4 || newest != 4 || top != 5 {
		t.Fatalf("bounds %d %d %d", oldest, newest, top)
	}
}

// The unsigned direct-media references the store holds where only a bridge writes one (a message's media
// fields, an edit's new content, link previews' pictures, chats' and people's pictures, the cache) are recorded
// once; one written in a message's words (anyone can) and a signed one are not; the second run does nothing.
func TestCollectUnsignedRefs(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	room(t, s, "!a", "l1", "A", true)
	old := "mxc://hachi.local/d_whatsapp.b2xkMQ"
	signed := "mxc://hachi.local/d_whatsapp.bmV3.bWFjbWFjbWFjbWFjbWFj"
	planted := "mxc://hachi.local/d_twitter.aHR0cHM6Ly9ldmlsLmV4YW1wbGUv"
	preview := "mxc://hachi.local/d_whatsapp.cHJldmlldw"
	edited := "mxc://hachi.local/d_whatsapp.ZWRpdGVk"
	put := func(id, content string) {
		if _, err := s.InsertEvent(ctx, &Event{ID: id, RoomID: "!a", Sender: "@x", TSMS: 1, Type: "IMAGE", Content: content}); err != nil {
			t.Fatal(err)
		}
	}
	put("$1", `{"msgtype":"m.image","body":"look `+planted+`","url":"`+old+`","info":{"thumbnail_url":"`+signed+`"}}`)
	put("$2", `{"msgtype":"m.text","body":"`+planted+`","formatted_body":"<a href='`+planted+`'>x</a>","com.beeper.linkpreviews":[{"og:image":"`+preview+`","og:title":"`+planted+`"}]}`)
	put("$3", `{"msgtype":"m.text","body":"* x","m.new_content":{"msgtype":"m.image","body":"`+planted+`","url":"`+edited+`"}}`)
	avatar := "mxc://hachi.local/d_instagram.YXZhdGFy"
	if err := s.UpdatePerson(ctx, "@p", PersonUpdate{Avatar: &avatar}); err != nil {
		t.Fatal(err)
	}
	// The cache's own keys are no source (a key is only what was once asked for), and a list an earlier run left (an
	// earlier, looser one could have taken a planted reference) is made again from the fields alone.
	cached := "mxc://hachi.local/d_x.Y2FjaGVk"
	if err := s.PutCached(ctx, Cached{MXC: cached, File: "f", Size: 1, UsedMS: 1}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(ctx, `INSERT INTO media_unsigned (mxc) VALUES (?)`, planted); err != nil {
		t.Fatal(err)
	}
	n, err := s.CollectUnsignedRefs(ctx)
	if err != nil || n != 4 {
		t.Fatalf("collected %d %v", n, err)
	}
	for uri, want := range map[string]bool{old: true, preview: true, edited: true, avatar: true, cached: false, planted: false, signed: false, "mxc://hachi.local/d_whatsapp.bmV3": false} {
		if got := s.IsUnsignedRef(ctx, uri); got != want {
			t.Fatalf("%s recorded %v, want %v", uri, got, want)
		}
	}
	if n, err = s.CollectUnsignedRefs(ctx); err != nil || n != 0 {
		t.Fatalf("second run: %d %v", n, err)
	}
}

// Task #544: a send's outcome moves its outbox entry and its visible message together. An X echo timeout that has
// already marked the outbox failed cannot overwrite the message after the echo's confirmation: the confirmation
// waits for the timeout's transaction, then moves both to sent.
func TestSettleOutboxIsAtomic(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	if _, err := s.CreateRoom(ctx, Room{ID: "!r", BridgeID: "local-twitter"}); err != nil {
		t.Fatal(err)
	}
	if err := s.AddOutbox(ctx, OutboxEntry{EventID: "$1", RoomID: "!r"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.InsertEvent(ctx, &Event{ID: "$1", RoomID: "!r", Sender: "@me:hachi.local", TSMS: 1, Type: "TEXT", IsSender: true, SendStatus: "PENDING"}); err != nil {
		t.Fatal(err)
	}
	paused, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	settleHook = func(eventID, state string) {
		if eventID == "$1" && state == OutboxFailed {
			once.Do(func() {
				close(paused)
				<-release
			})
		}
	}
	t.Cleanup(func() { settleHook = nil })
	timedOut := make(chan bool)
	go func() {
		moved, _ := s.SettleOutbox(ctx, "$1", OutboxFailed, "UNKNOWN_OUTCOME", "timeout", "FAIL_PERMANENT", "")
		timedOut <- moved
	}()
	<-paused // the timeout has moved the outbox, not yet the message
	confirmed := make(chan bool)
	go func() {
		moved, _ := s.SettleOutbox(ctx, "$1", OutboxSent, "", "", "SUCCESS", "UNKNOWN_OUTCOME")
		confirmed <- moved
	}()
	select {
	case <-confirmed:
		t.Fatal("the confirmation ran inside the timeout's update")
	case <-time.After(100 * time.Millisecond):
	}
	close(release)
	if !<-timedOut || !<-confirmed {
		t.Fatal("both outcomes should apply, in turn")
	}
	o, _ := s.OutboxByEvent(ctx, "$1")
	e, _ := s.GetEvent(ctx, "$1")
	if o.State != OutboxSent || e.SendStatus != "SUCCESS" || e.SendReason != "" {
		t.Fatalf("outbox %s, message %s %s", o.State, e.SendStatus, e.SendReason)
	}
	// The other order: a timeout after the confirmation changes neither record.
	if moved, _ := s.SettleOutbox(ctx, "$1", OutboxFailed, "UNKNOWN_OUTCOME", "timeout", "FAIL_PERMANENT", ""); moved {
		t.Fatal("a stale timeout moved a sent message")
	}
	if e, _ = s.GetEvent(ctx, "$1"); e.SendStatus != "SUCCESS" {
		t.Fatalf("stale timeout overwrote the message: %s", e.SendStatus)
	}
	// Without the unknown reason (any network but X), a failed send stays failed.
	if err := s.AddOutbox(ctx, OutboxEntry{EventID: "$2", RoomID: "!r"}); err != nil {
		t.Fatal(err)
	}
	_, _ = s.SettleOutbox(ctx, "$2", OutboxFailed, "UNKNOWN_OUTCOME", "restart", "FAIL_PERMANENT", "")
	if moved, _ := s.SettleOutbox(ctx, "$2", OutboxSent, "", "", "SUCCESS", ""); moved {
		t.Fatal("a late success resurrected a send without the X rule")
	}
}

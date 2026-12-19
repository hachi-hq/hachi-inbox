package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"testing"
	"time"

	"github.com/hachi-hq/hachi-inbox/bridged/internal/ids"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/localmatrix"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/store"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/views"
)

// BenchmarkBigStore (task #508, audit inbox-5) times what the connector asks of a big store.db through the API's own
// handler: an unread page of 200 chats, the unread summary's walk, a read_chat, opening the store, and a write.
//
// It is a benchmark, so `go test ./...` (CI) never runs it. By hand, from bridged/:
//
//	go test -run '^$' -bench BenchmarkBigStore -benchtime 20x ./internal/api
//
// The store is synthetic (seeded, the same every run: no real chats), about 2,000 rooms and 400,000 messages, built in
// a temporary directory that the run removes. HACHI_BENCH_EVENTS scales the read history (default 170 a room).
func BenchmarkBigStore(b *testing.B) {
	dir := b.TempDir()
	built := time.Now()
	big := buildBigStore(b, dir)
	b.Logf("built %d rooms, %d events, %d reactions in %s (store.db %d MiB)", big.rooms, big.events, big.reactions, time.Since(built).Round(time.Millisecond), fileMiB(dir+"/store.db"))

	// The one-time cost of an update: the first Open of a store.db made before the unread index builds it.
	b.Run("OpenFirstAfterUpdate", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			b.StopTimer()
			dropUnreadIndex(b, dir)
			b.StartTimer()
			st, err := store.Open(dir)
			if err != nil {
				b.Fatal(err)
			}
			b.StopTimer()
			_ = st.Close()
			b.StartTimer()
		}
	})
	// Every later start.
	b.Run("Open", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			st, err := store.Open(dir)
			if err != nil {
				b.Fatal(err)
			}
			b.StopTimer()
			_ = st.Close()
			b.StartTimer()
		}
	})

	st, err := store.Open(dir)
	if err != nil {
		b.Fatal(err)
	}
	defer st.Close()
	a := &API{Token: "bench", Version: "bench", Store: st}
	a.Views = &views.Views{Store: st, Dir: a, Now: time.Now}
	h := a.Handler()
	get := func(b *testing.B, path string) map[string]any {
		b.Helper()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer bench")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			b.Fatalf("GET %s: %d", path, rec.Code)
		}
		var out map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			b.Fatal(err)
		}
		return out
	}
	items := func(page map[string]any) []any { v, _ := page["items"].([]any); return v }

	// list_chats for the cloud's walk of an agent's unread chats (connector/src/actions.ts listChatsCollect, a page
	// bigger than a caller's on hachi-bridged): one call of up to 200.
	const unreadPage = "/v1/chats?limit=200&inbox=primary&unreadOnly=true"
	b.Run("ChatsUnreadPage200", func(b *testing.B) {
		if n := len(items(get(b, unreadPage))); n != 200 {
			b.Fatalf("unread page: %d chats, want 200", n)
		}
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			get(b, unreadPage)
		}
	})
	// The store's part of that page alone: the rows with their two counts, no members, no previews.
	b.Run("ChatsUnreadPage200StoreOnly", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			rooms, _, err := st.ListRooms(context.Background(), store.RoomQuery{Inbox: "primary", UnreadOnly: true, Limit: 200})
			if err != nil || len(rooms) != 200 {
				b.Fatalf("ListRooms: %d %v", len(rooms), err)
			}
		}
	})
	// unread_summary (unreadCollect): every unread chat of the main inbox, 50 a call.
	b.Run("UnreadWalk50", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			path, n := "/v1/chats?limit=50&inbox=primary&unreadOnly=true", 0
			for {
				page := get(b, path)
				n += len(items(page))
				cur, _ := page["oldestCursor"].(string)
				if page["hasMore"] != true || cur == "" {
					break
				}
				path = "/v1/chats?limit=50&inbox=primary&unreadOnly=true&direction=before&cursor=" + url.QueryEscape(cur)
			}
			if n != big.unreadPrimary {
				b.Fatalf("unread walk: %d chats, want %d", n, big.unreadPrimary)
			}
		}
	})
	// The first page of the whole list (no filter), 50 a call as the connector asks.
	b.Run("ChatsPage50", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			get(b, "/v1/chats?limit=50")
		}
	})

	// read_chat with its default 30 (connector/src/actions.ts read_chat) and with the inbox sync's 50: the chat, and its
	// history either as the 20 a call hachi-bridged answers with no limit (two calls, three), or as one call that says limit.
	readChat := func(b *testing.B, chatID string, want int, paged bool) {
		b.Helper()
		base := "/v1/chats/" + url.PathEscape(chatID)
		get(b, base)
		path, n := base+"/messages", 0
		limit := want
		if paged {
			limit = 0
		}
		if limit > 0 {
			path += fmt.Sprintf("?limit=%d", limit)
		}
		for n < want {
			page := get(b, path)
			n += len(items(page))
			cur, _ := page["oldestCursor"].(string)
			if page["hasMore"] != true || cur == "" {
				break
			}
			path = base + "/messages?direction=before&cursor=" + url.QueryEscape(cur)
			if limit > 0 {
				path += fmt.Sprintf("&limit=%d", limit)
			}
		}
		if n < want {
			b.Fatalf("read_chat %s: %d messages", chatID, n)
		}
	}
	for _, c := range []struct {
		name  string
		chats []string
	}{{"BusyGroup", big.busy}, {"UnreadChats", big.someUnread}, {"ReadChats", big.someRead}} {
		for _, want := range []int{30, 50} {
			for _, paged := range []bool{true, false} {
				name := fmt.Sprintf("ReadChat%d/%s/Limit%d", want, c.name, want)
				if paged {
					name = fmt.Sprintf("ReadChat%d/%s/Pages20", want, c.name)
				}
				b.Run(name, func(b *testing.B) {
					for i := 0; i < b.N; i++ {
						readChat(b, c.chats[i%len(c.chats)], want, paged)
					}
				})
			}
		}
	}

	// A live message from someone else (its own transaction, as the bridges write them), and a backfill batch of 500.
	b.Run("InsertEvent", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			e := big.newEvent(big.someRead[i%len(big.someRead)])
			if ok, err := st.InsertEvent(context.Background(), e); err != nil || !ok {
				b.Fatalf("InsertEvent: %v %v", ok, err)
			}
		}
	})
	b.Run("InsertEvents500", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			batch := make([]*store.Event, 500)
			for j := range batch {
				batch[j] = big.newEvent(big.someRead[(i+j)%len(big.someRead)])
			}
			if got, err := st.InsertEvents(context.Background(), batch, false, true); err != nil || len(got) != len(batch) {
				b.Fatalf("InsertEvents: %d %v", len(got), err)
			}
		}
	})
}

type bigStore struct {
	rooms, events, reactions int
	unreadPrimary            int
	busy                     []string // the group chats with thousands of unread messages
	someUnread, someRead     []string // ordinary chats with a few unread messages, and with none
	seq                      int
	nowMS                    int64
}

// newEvent is one more message from someone else, newer than everything in the store.
func (s *bigStore) newEvent(roomID string) *store.Event {
	s.seq++
	return &store.Event{ID: fmt.Sprintf("$new%d", s.seq), RoomID: roomID, Sender: "@fakenet_p1:hachi.local", TSMS: s.nowMS + int64(s.seq), Type: "TEXT", Text: benchText(s.seq)}
}

func fileMiB(path string) int64 {
	st, err := os.Stat(path)
	if err != nil {
		return 0
	}
	return st.Size() >> 20
}

// dropUnreadIndex makes dir's store.db what a store made before the unread index is: without it.
func dropUnreadIndex(b *testing.B, dir string) {
	b.Helper()
	db, err := sql.Open("sqlite", "file:"+dir+"/store.db?_pragma=busy_timeout(10000)")
	if err != nil {
		b.Fatal(err)
	}
	defer db.Close()
	for _, name := range []string{"events_unread", "events_unread_mentions"} {
		if _, err = db.Exec("DROP INDEX IF EXISTS " + name); err != nil {
			b.Fatal(err)
		}
	}
	// What the dropped index held goes back to the file's free pages, as in a store that never had it.
	if _, err = db.Exec("PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
		b.Fatal(err)
	}
}

func benchText(n int) string {
	const words = "alpha bravo charlie delta echo foxtrot golf hotel india juliet kilo lima mike november oscar papa quebec romeo sierra tango "
	l := 20 + (n*37)%160
	return fmt.Sprintf("m%d ", n) + (words + words + words)[n%len(words):][:l]
}

// buildBigStore fills dir's store.db: 2,000 rooms (60% one-to-one, groups of 3 to 200), 5,000 people, about 300 chats
// with unread messages (5 busy groups with 5,000 to 20,000 each, the rest 1 to 60), a read history for every room,
// hidden, deleted, own and mentioning messages among them, reactions on about 3% and read receipts in the one-to-one
// chats. Rows go in with plain SQL in one transaction (the store's own inserts would take minutes); messages_fts is
// left empty, as no measured read uses it.
func buildBigStore(b *testing.B, dir string) *bigStore {
	b.Helper()
	ctx := context.Background()
	st, err := store.Open(dir)
	if err != nil {
		b.Fatal(err)
	}
	defer st.Close()
	perRoom := 170
	if v := os.Getenv("HACHI_BENCH_EVENTS"); v != "" {
		if _, err = fmt.Sscan(v, &perRoom); err != nil {
			b.Fatal(err)
		}
	}
	rnd := rand.New(rand.NewSource(508))
	out := &bigStore{nowMS: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC).UnixMilli()}
	tx, err := st.DB().BeginTx(ctx, nil)
	if err != nil {
		b.Fatal(err)
	}
	defer tx.Rollback()
	prep := func(q string) *sql.Stmt {
		s, err := tx.PrepareContext(ctx, q)
		if err != nil {
			b.Fatal(err)
		}
		return s
	}
	exec := func(s *sql.Stmt, args ...any) {
		if _, err := s.ExecContext(ctx, args...); err != nil {
			b.Fatal(err)
		}
	}
	const people = 5000
	user := func(n int) string { return fmt.Sprintf("@fakenet_p%d:hachi.local", n) }
	insPerson := prep(`INSERT INTO people (user_id, name, avatar, phone, username) VALUES (?, ?, ?, ?, ?)`)
	for n := 1; n <= people; n++ {
		avatar := ""
		if n%3 != 0 {
			avatar = fmt.Sprintf("mxc://hachi.local/avatar%d", n)
		}
		exec(insPerson, user(n), fmt.Sprintf("Person %d", n), avatar, fmt.Sprintf("+1555%07d", n), fmt.Sprintf("p%d", n))
	}
	insRoom := prep(`INSERT INTO rooms (room_id, bridge_id, portal_id, receiver, name, topic, avatar, is_dm, other_user, created_ms, last_activity_ms) VALUES (?, 'local-fakenet', ?, 'u', ?, ?, ?, ?, ?, ?, ?)`)
	insInbox := prep(`INSERT INTO inbox_state (room_id, archived, marked_unread, low_priority, pinned, last_read_sort) VALUES (?, ?, ?, ?, ?, ?)`)
	insMember := prep(`INSERT INTO members (room_id, user_id, membership, name, avatar) VALUES (?, ?, ?, ?, '')`)
	insEvent := prep(`INSERT INTO events (event_id, room_id, sender, sort_key, ts_ms, type, text, content, net_msg_id, deleted, hidden, is_sender, mentions_me) VALUES (?, ?, ?, ?, ?, 'TEXT', ?, ?, ?, ?, ?, ?, ?)`)
	insReaction := prep(`INSERT INTO reactions (event_id, room_id, target_id, sender, key, ts_ms) VALUES (?, ?, ?, ?, ?, ?)`)
	insReceipt := prep(`INSERT INTO receipts (room_id, user_id, sort_key, ts_ms) VALUES (?, ?, ?, ?)`)

	const rooms = 2000
	busyUnread := []int{20000, 15000, 10000, 8000, 5000}
	for n := 0; n < rooms; n++ {
		roomID := fmt.Sprintf("!room%04d:hachi.local", n)
		isDM := n >= len(busyUnread) && n%5 < 3
		// Members: the owner and the others, in the order they joined.
		size := 2
		if !isDM {
			switch {
			case n < len(busyUnread) || n%50 == 4:
				size = 200
			case n%10 == 9:
				size = 40 + rnd.Intn(80)
			default:
				size = 3 + rnd.Intn(20)
			}
		}
		first := rnd.Intn(people)
		members := make([]string, 0, size)
		for m := 0; m < size-1; m++ {
			members = append(members, user(1+(first+m*7)%people))
		}
		// Unread: the busy groups, then about one chat in seven.
		unread := 0
		if n < len(busyUnread) {
			unread = busyUnread[n]
		} else if n%7 == 3 {
			unread = 1 + rnd.Intn(60)
		}
		history := perRoom/8 + rnd.Intn(perRoom*7/4)
		// The busy groups are the newest chats; the others are spread over the two years before.
		last := out.nowMS - int64(n)*30*60*1000 - int64(rnd.Intn(60*1000))
		total := history + unread
		name := fmt.Sprintf("Chat %d", n)
		if isDM && n%2 == 0 {
			name = "" // a one-to-one chat the network gave no name: its title is the other person's
		}
		avatar := ""
		if !isDM && n%3 == 0 {
			avatar = fmt.Sprintf("mxc://hachi.local/room%d", n)
		}
		other := ""
		if isDM {
			other = members[0]
		}
		exec(insRoom, roomID, fmt.Sprintf("portal%d", n), name, "", avatar, boolN(isDM), other, last-int64(total)*45*1000, last)
		exec(insMember, roomID, string(localmatrix.Me), "join", "Me")
		for m, u := range members {
			membership, nick := "join", ""
			if m%17 == 16 {
				membership = "leave"
			}
			if m%4 == 0 {
				nick = fmt.Sprintf("Nick %d", m)
			}
			exec(insMember, roomID, u, membership, nick)
		}
		var lastRead int64
		unreadShown := 0
		for e := 0; e < total; e++ {
			ts := last - int64(total-1-e)*45*1000
			sort := ids.SortKey(ts, 0)
			isUnread := e >= history
			mine := !isUnread && rnd.Intn(10) < 3
			sender := string(localmatrix.Me)
			if !mine {
				sender = members[rnd.Intn(len(members))]
			}
			hidden, deleted, mention := rnd.Intn(50) == 0, rnd.Intn(100) == 0, !isDM && !mine && rnd.Intn(100) == 0
			out.events++
			id := fmt.Sprintf("$e%d", out.events)
			text := benchText(out.events)
			if deleted {
				text = ""
			}
			content, _ := json.Marshal(map[string]string{"msgtype": "m.text", "body": text})
			exec(insEvent, id, roomID, sender, sort, ts, text, string(content), fmt.Sprintf("net%d", out.events), boolN(deleted), boolN(hidden), boolN(mine), boolN(mention))
			if !isUnread {
				lastRead = sort
			} else if !hidden && !deleted {
				unreadShown++
			}
			// Reactions: about 3% of messages, and the newest message of one chat in four (the list's preview).
			if !deleted && (rnd.Intn(33) == 0 || (e == total-1 && n%4 == 0)) {
				for k := 0; k < 1+rnd.Intn(3); k++ {
					out.reactions++
					exec(insReaction, fmt.Sprintf("$x%d", out.reactions), roomID, id, members[(k+e)%len(members)], []string{"👍", "❤️", "😂"}[k], ts+1000)
				}
			}
		}
		if isDM && n%3 == 0 {
			exec(insReceipt, roomID, members[0], lastRead, last)
		}
		archived, lowPriority := n%23 == 11, n%29 == 13
		markedUnread := unread == 0 && n%97 == 50
		exec(insInbox, roomID, boolN(archived), boolN(markedUnread), boolN(lowPriority), boolN(n%211 == 7), lastRead)
		out.rooms++
		if (unreadShown > 0 || markedUnread) && !archived && !lowPriority {
			out.unreadPrimary++
		}
		switch {
		case n < len(busyUnread):
			out.busy = append(out.busy, roomID)
		case unread > 0 && total >= 60 && len(out.someUnread) < 40:
			out.someUnread = append(out.someUnread, roomID)
		case unread == 0 && total >= 60 && len(out.someRead) < 40:
			out.someRead = append(out.someRead, roomID)
		}
	}
	if err = tx.Commit(); err != nil {
		b.Fatal(err)
	}
	if _, err = st.DB().ExecContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
		b.Fatal(err)
	}
	return out
}

func boolN(v bool) int {
	if v {
		return 1
	}
	return 0
}

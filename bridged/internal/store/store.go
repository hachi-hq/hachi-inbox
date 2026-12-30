// Package store keeps everything hachi-bridged shows through the API in one SQLite file
// (<data>/store.db): rooms, members, people, timeline events, reactions, others' read receipts,
// inbox state, media, uploads, the send outbox, account states and the /v1/ws event log, with FTS5
// indexes for search. bridgev2 keeps only ID mappings in its own per-network databases; message content
// lives here.
//
// It uses modernc.org/sqlite (pure Go, FTS5 built in), so `go test ./...` needs no build tags.
// The bridge databases (<data>/net/*.db) use mattn/go-sqlite3 through mautrix's dbutil, which is
// why the binary still needs CGO.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

// ChangeKind is what kind of /v1/ws event a change becomes.
type ChangeKind int

const (
	ChatUpserted ChangeKind = iota
	ChatDeleted
	MessageUpserted
	MessageDeleted
)

// Change says a chat or some of its messages changed. The ws hub coalesces them into events.
type Change struct {
	Kind       ChangeKind
	ChatID     string
	MessageIDs []string
	// Immediate skips the hub's coalescing delay (archive answers with an event at once).
	Immediate bool
}

type Store struct {
	db       *sql.DB
	mediaDir string

	// writeMu serialises writes that read-then-write (sort keys, unread math), so two bridges
	// writing into one room at the same millisecond never get the same sort key.
	writeMu sync.Mutex
	// written is set while a removed account's people are being deleted (forget.go). Under writeMu.
	written *written
	// longReadMu: one read of every message at a time (forget.go), and none while the write-ahead log is emptied.
	// Taken before writeMu.
	longReadMu sync.Mutex

	notifyMu sync.RWMutex
	notify   func(Change)

	// stmts: the compiled statements of the reads made for every chat of a list and every chat opened (read).
	stmts sync.Map // query text -> *sql.Stmt

	// indexErrs: the speed indexes this start could not build (IndexErrors). Set by Open only.
	indexErrs []error

	now func() time.Time
}

// Open opens (and creates or upgrades) <dir>/store.db and makes <dir>/media.
func Open(dir string) (*Store, error) {
	mediaDir := filepath.Join(dir, "media")
	if err := os.MkdirAll(mediaDir, 0o700); err != nil {
		return nil, err
	}
	// secure_delete: what is deleted is overwritten in the file, not only marked free. On every connection, since a removed
	// account's names are deleted with its chats (DeleteRoom) as well as with its people (task #626).
	dsn := "file:" + filepath.Join(dir, "store.db") +
		"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(10000)&_pragma=foreign_keys(1)&_pragma=synchronous(NORMAL)&_pragma=secure_delete(1)&_txlock=immediate"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(4)
	s := &Store{db: db, mediaDir: mediaDir, now: time.Now}
	if err = s.migrate(context.Background()); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("store schema: %w", err)
	}
	return s, nil
}

func (s *Store) Close() error {
	s.stmts.Range(func(_, st any) bool {
		_ = st.(*sql.Stmt).Close()
		return true
	})
	return s.db.Close()
}

// read runs a query whose text is one of a fixed few (a constant: never one made from what a caller sent, as the
// statements are kept for good) with its statement compiled once for each connection, not at every call. Task #508: a
// list of 200 chats makes five such reads for each chat, and compiling each was most of what they cost (this SQLite is
// compiled to Go). The same text, the same answer; a text that does not compile fails as it would in the call itself.
func (s *Store) read(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	st, err := s.stmt(ctx, query)
	if err != nil {
		return nil, err
	}
	return st.QueryContext(ctx, args...)
}

// readRow is read for a query of one row.
func (s *Store) readRow(ctx context.Context, query string, args ...any) *sql.Row {
	st, err := s.stmt(ctx, query)
	if err != nil {
		// The same failure, where a caller looks for it: in the row's Scan.
		return s.db.QueryRowContext(ctx, query, args...)
	}
	return st.QueryRowContext(ctx, args...)
}

func (s *Store) stmt(ctx context.Context, query string) (*sql.Stmt, error) {
	if st, ok := s.stmts.Load(query); ok {
		return st.(*sql.Stmt), nil
	}
	st, err := s.db.PrepareContext(ctx, query)
	if err != nil {
		return nil, err
	}
	if kept, loaded := s.stmts.LoadOrStore(query, st); loaded {
		_ = st.Close()
		return kept.(*sql.Stmt), nil
	}
	return st, nil
}

// DB is the raw handle, for tests.
func (s *Store) DB() *sql.DB { return s.db }

// MediaDir is where media files live.
func (s *Store) MediaDir() string { return s.mediaDir }

// SetNotifier sets who hears about changes (the ws hub).
func (s *Store) SetNotifier(fn func(Change)) {
	s.notifyMu.Lock()
	s.notify = fn
	s.notifyMu.Unlock()
}

// SetClock replaces time.Now, for tests.
func (s *Store) SetClock(now func() time.Time) { s.now = now }

func (s *Store) nowMS() int64 { return s.now().UnixMilli() }

func (s *Store) emit(c Change) {
	s.notifyMu.RLock()
	fn := s.notify
	s.notifyMu.RUnlock()
	if fn != nil {
		fn(c)
	}
}

// ChatChanged reports a chat change to the notifier (for callers that changed derived state).
func (s *Store) ChatChanged(chatID string, immediate bool) {
	s.emit(Change{Kind: ChatUpserted, ChatID: chatID, Immediate: immediate})
}

// MessagesChanged reports message changes to the notifier.
func (s *Store) MessagesChanged(chatID string, ids ...string) {
	s.emit(Change{Kind: MessageUpserted, ChatID: chatID, MessageIDs: ids})
}

// schemaVersion 2 added receipts, 3 the media cache, 4 rooms.message_request, 5 the unread indexes (events_unread,
// events_unread_mentions: speedIndexes), 6 what a chat is and the network's last words (addedColumns), 7 leaving. A table or an index added later is created by its CREATE ... IF NOT EXISTS
// on the next start, and a column added later by addedColumns, so an older store.db upgrades in place. The number is
// only a note in meta, never lowered and never checked: a binary from before a version opens a store.db made after it
// as its own (it leaves the tables, columns and indexes it does not know, and SQLite keeps those indexes up to date
// for it). It is written before the speed indexes are built and whether or not they could be.
const schemaVersion = 7

var schema = []string{
	`CREATE TABLE IF NOT EXISTS meta (key TEXT PRIMARY KEY, value TEXT NOT NULL)`,
	`CREATE TABLE IF NOT EXISTS rooms (
		room_id TEXT PRIMARY KEY,
		bridge_id TEXT NOT NULL,
		portal_id TEXT NOT NULL DEFAULT '',
		receiver TEXT NOT NULL DEFAULT '',
		name TEXT NOT NULL DEFAULT '',
		topic TEXT NOT NULL DEFAULT '',
		avatar TEXT NOT NULL DEFAULT '',
		is_dm INTEGER NOT NULL DEFAULT 0,
		other_user TEXT NOT NULL DEFAULT '',
		is_space INTEGER NOT NULL DEFAULT 0,
		read_only INTEGER NOT NULL DEFAULT 0,
		power_levels TEXT NOT NULL DEFAULT '',
		created_ms INTEGER NOT NULL,
		last_activity_ms INTEGER NOT NULL,
		message_request INTEGER NOT NULL DEFAULT 0,
		kind TEXT NOT NULL DEFAULT '',
		member_count INTEGER NOT NULL DEFAULT 0,
		parent_id TEXT NOT NULL DEFAULT ''
	)`,
	`CREATE INDEX IF NOT EXISTS rooms_activity ON rooms (last_activity_ms DESC, room_id)`,
	`CREATE TABLE IF NOT EXISTS members (
		room_id TEXT NOT NULL REFERENCES rooms (room_id) ON DELETE CASCADE,
		user_id TEXT NOT NULL,
		membership TEXT NOT NULL,
		name TEXT NOT NULL DEFAULT '',
		avatar TEXT NOT NULL DEFAULT '',
		power INTEGER NOT NULL DEFAULT 0,
		PRIMARY KEY (room_id, user_id)
	)`,
	`CREATE INDEX IF NOT EXISTS members_user ON members (user_id)`,
	`CREATE TABLE IF NOT EXISTS people (
		user_id TEXT PRIMARY KEY,
		name TEXT NOT NULL DEFAULT '',
		avatar TEXT NOT NULL DEFAULT '',
		phone TEXT NOT NULL DEFAULT '',
		email TEXT NOT NULL DEFAULT '',
		username TEXT NOT NULL DEFAULT '',
		is_bot INTEGER NOT NULL DEFAULT 0,
		remote_id TEXT NOT NULL DEFAULT ''
	)`,
	// Who and what may go with an account being removed (NoteLeaving), until it is done (ForgetPeople), and what the next start then deletes (Emptied).
	`CREATE TABLE IF NOT EXISTS leaving (
		bridge_id TEXT NOT NULL,
		login_id TEXT NOT NULL,
		kind TEXT NOT NULL,
		id TEXT NOT NULL,
		PRIMARY KEY (bridge_id, login_id, kind, id)
	) WITHOUT ROWID`,
	`CREATE TABLE IF NOT EXISTS events (
		rowid INTEGER PRIMARY KEY,
		event_id TEXT NOT NULL UNIQUE,
		room_id TEXT NOT NULL REFERENCES rooms (room_id) ON DELETE CASCADE,
		sender TEXT NOT NULL,
		sort_key INTEGER NOT NULL,
		ts_ms INTEGER NOT NULL,
		type TEXT NOT NULL,
		text TEXT NOT NULL DEFAULT '',
		content TEXT NOT NULL DEFAULT '{}',
		reply_to TEXT NOT NULL DEFAULT '',
		net_msg_id TEXT NOT NULL DEFAULT '',
		net_part_id TEXT NOT NULL DEFAULT '',
		edited_ms INTEGER NOT NULL DEFAULT 0,
		deleted INTEGER NOT NULL DEFAULT 0,
		hidden INTEGER NOT NULL DEFAULT 0,
		is_sender INTEGER NOT NULL DEFAULT 0,
		mentions_me INTEGER NOT NULL DEFAULT 0,
		send_status TEXT NOT NULL DEFAULT '',
		send_reason TEXT NOT NULL DEFAULT '',
		send_message TEXT NOT NULL DEFAULT '',
		send_ms INTEGER NOT NULL DEFAULT 0
	)`,
	`CREATE INDEX IF NOT EXISTS events_room_sort ON events (room_id, sort_key)`,
	`CREATE INDEX IF NOT EXISTS events_ts ON events (ts_ms)`,
	`CREATE INDEX IF NOT EXISTS events_net ON events (room_id, net_msg_id)`,
	`CREATE TABLE IF NOT EXISTS reactions (
		event_id TEXT PRIMARY KEY,
		room_id TEXT NOT NULL REFERENCES rooms (room_id) ON DELETE CASCADE,
		target_id TEXT NOT NULL,
		sender TEXT NOT NULL,
		key TEXT NOT NULL,
		ts_ms INTEGER NOT NULL,
		UNIQUE (target_id, sender, key)
	)`,
	`CREATE TABLE IF NOT EXISTS inbox_state (
		room_id TEXT PRIMARY KEY REFERENCES rooms (room_id) ON DELETE CASCADE,
		archived INTEGER NOT NULL DEFAULT 0,
		marked_unread INTEGER NOT NULL DEFAULT 0,
		low_priority INTEGER NOT NULL DEFAULT 0,
		pinned INTEGER NOT NULL DEFAULT 0,
		muted_until_ms INTEGER NOT NULL DEFAULT 0,
		draft TEXT NOT NULL DEFAULT '', -- not used: an older binary reads it
		last_read_sort INTEGER NOT NULL DEFAULT 0,
		net_archived INTEGER,
		net_pinned INTEGER,
		net_muted_until_ms INTEGER
	)`,
	// room_id: the chat the file belongs to (deleted with it); '' for avatars and uploads not yet sent.
	`CREATE TABLE IF NOT EXISTS media (
		mxc TEXT PRIMARY KEY,
		path TEXT NOT NULL,
		mime TEXT NOT NULL DEFAULT '',
		name TEXT NOT NULL DEFAULT '',
		size INTEGER NOT NULL DEFAULT 0,
		room_id TEXT NOT NULL DEFAULT '',
		created_ms INTEGER NOT NULL
	)`,
	`CREATE INDEX IF NOT EXISTS media_room ON media (room_id)`,
	`CREATE TABLE IF NOT EXISTS uploads (
		upload_id TEXT PRIMARY KEY,
		mxc TEXT NOT NULL,
		name TEXT NOT NULL,
		mime TEXT NOT NULL,
		size INTEGER NOT NULL,
		created_ms INTEGER NOT NULL
	)`,
	`CREATE TABLE IF NOT EXISTS outbox (
		event_id TEXT PRIMARY KEY,
		room_id TEXT NOT NULL,
		idem_key TEXT NOT NULL DEFAULT '',
		content_hash TEXT NOT NULL DEFAULT '',
		retry_key TEXT NOT NULL DEFAULT '',
		state TEXT NOT NULL,
		reason TEXT NOT NULL DEFAULT '',
		message TEXT NOT NULL DEFAULT '',
		created_ms INTEGER NOT NULL,
		updated_ms INTEGER NOT NULL
	)`,
	`CREATE UNIQUE INDEX IF NOT EXISTS outbox_idem ON outbox (room_id, idem_key) WHERE idem_key <> ''`,
	`CREATE INDEX IF NOT EXISTS outbox_state ON outbox (state)`,
	`CREATE TABLE IF NOT EXISTS account_state (
		bridge_id TEXT NOT NULL,
		login_id TEXT NOT NULL,
		state TEXT NOT NULL DEFAULT '',
		error TEXT NOT NULL DEFAULT '',
		message TEXT NOT NULL DEFAULT '',
		updated_ms INTEGER NOT NULL DEFAULT 0,
		connected_ms INTEGER NOT NULL DEFAULT 0,
		first_seen_ms INTEGER NOT NULL DEFAULT 0,
		first_sync_done INTEGER NOT NULL DEFAULT 0,
		PRIMARY KEY (bridge_id, login_id)
	)`,
	`CREATE TABLE IF NOT EXISTS ws_log (
		seq INTEGER PRIMARY KEY AUTOINCREMENT,
		ts_ms INTEGER NOT NULL,
		type TEXT NOT NULL,
		chat_id TEXT NOT NULL DEFAULT '',
		payload TEXT NOT NULL
	)`,
	// Each other person's newest read receipt per room: read up to sort_key, at ts_ms (0: unknown).
	`CREATE TABLE IF NOT EXISTS receipts (
		room_id TEXT NOT NULL REFERENCES rooms (room_id) ON DELETE CASCADE,
		user_id TEXT NOT NULL,
		sort_key INTEGER NOT NULL,
		ts_ms INTEGER NOT NULL DEFAULT 0,
		PRIMARY KEY (room_id, user_id)
	)`,
	// Media a network gives on request (direct media), kept in the cache directory (internal/mediacache):
	// file is its name there; used_ms when it was last shown (the least recently shown go first).
	`CREATE TABLE IF NOT EXISTS media_cache (
		mxc TEXT PRIMARY KEY,
		file TEXT NOT NULL,
		mime TEXT NOT NULL DEFAULT '',
		size INTEGER NOT NULL,
		used_ms INTEGER NOT NULL
	)`,
	`CREATE INDEX IF NOT EXISTS media_cache_used ON media_cache (used_ms)`,
	// Direct-media references made before references were signed, still served (CollectUnsignedRefs).
	`CREATE TABLE IF NOT EXISTS media_unsigned (mxc TEXT PRIMARY KEY)`,
	`CREATE INDEX IF NOT EXISTS ws_log_ts ON ws_log (ts_ms)`,
	`CREATE INDEX IF NOT EXISTS ws_log_chat ON ws_log (chat_id)`,
	// Trigram: substring matching in every script (CJK has no spaces to split words on).
	`CREATE VIRTUAL TABLE IF NOT EXISTS messages_fts USING fts5 (text, content='', contentless_delete=1, tokenize='trigram')`,
	`CREATE VIRTUAL TABLE IF NOT EXISTS chats_fts USING fts5 (title, content='', contentless_delete=1, tokenize='trigram')`,
}

// addedColumns are columns added to a table after stores with that table were made: added to such a store at its next
// start (a new store has them from its CREATE). Each with its type and default, as in the CREATE.
var addedColumns = []struct{ table, column, def string }{
	// Task #371: the chat is a message request on its network (localmatrix, the networks that say so).
	{"rooms", "message_request", "INTEGER NOT NULL DEFAULT 0"},
	// Task #602: what the chat is, and the network's last word on archived, pinned and muted (SetInboxFromNetwork).
	{"rooms", "kind", "TEXT NOT NULL DEFAULT ''"},
	{"rooms", "member_count", "INTEGER NOT NULL DEFAULT 0"},
	{"rooms", "parent_id", "TEXT NOT NULL DEFAULT ''"},
	{"inbox_state", "net_archived", "INTEGER"},
	{"inbox_state", "net_pinned", "INTEGER"},
	{"inbox_state", "net_muted_until_ms", "INTEGER"},
	{"outbox", "content_hash", "TEXT NOT NULL DEFAULT ''"},
	{"outbox", "retry_key", "TEXT NOT NULL DEFAULT ''"},
}

// speedIndexes only make reads faster: every query answers the same without them. So, unlike the schema above, one
// that cannot be built (a full disk while it is written, on a big store.db) does not stop the start: migrate goes on,
// IndexErrors says which, and the next start tries again (IF NOT EXISTS).
//
// Task #508: the messages that can be unread (from someone else, shown, not deleted, not a line of the chat itself) by room and position, and those of
// them that mention the owner. A chat's unread count, its unread mentions and the list's unreadOnly (roomCols,
// ListRooms) are read from these two alone, never from the messages' own rows: before, every unread message's row was
// read twice for each chat listed or opened. The queries' WHERE says the index's WHERE term for term, which is what
// lets SQLite use a partial index. The flags and the type are in the key so that the index
// holds every column those queries name: SQLite then never opens the row, whatever its version makes of the WHERE.
// No message text is in either. An older store.db gets them at its next start (migrate), once.
var speedIndexes = []struct{ name, create string }{
	{"events_unread", `CREATE INDEX IF NOT EXISTS events_unread ON events (room_id, sort_key, is_sender, hidden, deleted, type) WHERE is_sender = 0 AND hidden = 0 AND deleted = 0 AND type <> 'NOTICE'`},
	{"events_unread_mentions", `CREATE INDEX IF NOT EXISTS events_unread_mentions ON events (room_id, sort_key, is_sender, hidden, deleted, type, mentions_me) WHERE is_sender = 0 AND hidden = 0 AND deleted = 0 AND type <> 'NOTICE' AND mentions_me = 1`},
}

func (s *Store) migrate(ctx context.Context) error {
	for _, q := range schema {
		if _, err := s.db.ExecContext(ctx, q); err != nil {
			return fmt.Errorf("%w (%.60s)", err, q)
		}
	}
	for _, c := range addedColumns {
		var n int
		if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM pragma_table_info(?) WHERE name = ?`, c.table, c.column).Scan(&n); err != nil {
			return fmt.Errorf("%w (columns of %s)", err, c.table)
		}
		if n > 0 {
			continue
		}
		if _, err := s.db.ExecContext(ctx, "ALTER TABLE "+c.table+" ADD COLUMN "+c.column+" "+c.def); err != nil {
			return fmt.Errorf("%w (adding %s.%s)", err, c.table, c.column)
		}
	}
	for _, q := range upgradeOutbox {
		if _, err := s.db.ExecContext(ctx, q); err != nil {
			return fmt.Errorf("%w (%.60s)", err, q)
		}
	}
	if _, err := s.db.ExecContext(ctx, `INSERT INTO meta (key, value) VALUES ('schema_version', ?)
		ON CONFLICT (key) DO UPDATE SET value = excluded.value WHERE CAST(value AS INTEGER) < CAST(excluded.value AS INTEGER)`, fmt.Sprint(schemaVersion)); err != nil {
		return err
	}
	// Last, and never an error of the start: the store is whole without them.
	for _, x := range speedIndexes {
		// One of the same name with other terms is an older version's: made again.
		var old int
		_ = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE type = 'index' AND name = ? AND sql <> ?`, x.name, strings.Replace(x.create, "IF NOT EXISTS ", "", 1)).Scan(&old)
		if old > 0 {
			_, _ = s.db.ExecContext(ctx, "DROP INDEX "+x.name)
		}
		if _, err := s.db.ExecContext(ctx, x.create); err != nil {
			s.indexErrs = append(s.indexErrs, fmt.Errorf("index %s: %w", x.name, err))
		}
	}
	return nil
}

// IndexErrors says which speed indexes (speedIndexes) this start could not build, for the log: the store works
// without them, only slower, and the next start builds them. Each names the index and SQLite's reason, nothing of a
// message.
func (s *Store) IndexErrors() []error { return s.indexErrs }

// Meta reads a value from the meta table ("" when unset).
func (s *Store) Meta(ctx context.Context, key string) string {
	var v string
	_ = s.db.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = ?`, key).Scan(&v)
	return v
}

// SetMeta writes a value to the meta table.
func (s *Store) SetMeta(ctx context.Context, key, value string) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO meta (key, value) VALUES (?, ?) ON CONFLICT (key) DO UPDATE SET value = excluded.value`, key, value)
	return err
}

// Reset empties every table except meta, keeping the ws seq counter (sqlite_sequence), so seq
// stays monotonic for clients that remember one. Test control only.
func (s *Store) Reset(ctx context.Context) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	for _, t := range []string{"reactions", "receipts", "events", "members", "inbox_state", "rooms", "people", "leaving", "uploads", "media", "media_cache", "media_unsigned", "outbox", "account_state", "ws_log", "messages_fts", "chats_fts"} {
		if _, err := s.db.ExecContext(ctx, "DELETE FROM "+t); err != nil {
			return err
		}
	}
	entries, _ := os.ReadDir(s.mediaDir)
	for _, e := range entries {
		_ = os.RemoveAll(filepath.Join(s.mediaDir, e.Name()))
	}
	return nil
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

var ErrNotFound = errors.New("not found")

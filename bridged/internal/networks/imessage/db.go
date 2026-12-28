package imessage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

// Messages' own database, read and never written: opened read-only, with query_only on top.

// appleEpoch is 2001-01-01, what Messages counts from: nanoseconds since macOS 10.13, seconds before.
const appleEpoch = 978307200

func appleTime(v int64) time.Time {
	if v <= 0 {
		return time.Time{}
	}
	if v < 1e11 {
		return time.Unix(v+appleEpoch, 0)
	}
	return time.Unix(appleEpoch, 0).Add(time.Duration(v))
}

func toApple(t time.Time) int64 { return t.Sub(time.Unix(appleEpoch, 0)).Nanoseconds() }

// Chat styles (chat.style).
const (
	styleGroup = 43
	styleDM    = 45
)

// errNoAccess: macOS does not let this program read Messages' database (Full Disk Access is off).
var errNoAccess = errors.New("no access to Messages (Full Disk Access is off)")

type messagesDB struct {
	path string
	db   *sql.DB
	// watch is one connection of its own: PRAGMA data_version changes on it when any other program commits.
	watch *sql.Conn
	has   map[string]bool // optional columns this macOS has ("message.date_edited")
}

// openMessages opens the database, or errNoAccess, or os.ErrNotExist when Messages was never used here.
func openMessages(ctx context.Context, path string) (*messagesDB, error) {
	// The plain open says why it is refused; SQLite only says "unable to open database file".
	f, err := os.Open(path)
	if errors.Is(err, os.ErrPermission) {
		return nil, errNoAccess
	} else if err != nil {
		return nil, err
	}
	_ = f.Close()
	dsn := (&url.URL{Scheme: "file", Opaque: (&url.URL{Path: path}).EscapedPath(), RawQuery: "mode=ro&_pragma=query_only(1)&_pragma=busy_timeout(5000)"}).String()
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(4)
	m := &messagesDB{path: path, db: db, has: map[string]bool{}}
	for _, table := range []string{"message", "chat", "attachment"} {
		rows, err := db.QueryContext(ctx, `SELECT name FROM pragma_table_info('`+table+`')`)
		if err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("reading Messages' tables: %w", err)
		}
		for rows.Next() {
			var name string
			if err = rows.Scan(&name); err == nil {
				m.has[table+"."+name] = true
			}
		}
		if err = errors.Join(err, rows.Err()); err != nil {
			_ = db.Close()
			return nil, err
		}
	}
	for _, need := range []string{"message.guid", "message.attributedBody", "message.is_from_me", "message.associated_message_guid", "chat.chat_identifier", "chat.guid", "attachment.filename"} {
		if !m.has[need] {
			_ = db.Close()
			return nil, fmt.Errorf("this macOS keeps Messages' data another way (%s is missing)", need)
		}
	}
	if m.watch, err = db.Conn(ctx); err != nil {
		_ = db.Close()
		return nil, err
	}
	return m, nil
}

func (m *messagesDB) close() {
	_ = m.watch.Close()
	_ = m.db.Close()
}

// col is a column this macOS may not have, or the value to read instead.
func (m *messagesDB) col(table, name, otherwise string) string {
	if !m.has[table+"."+name] {
		return otherwise
	}
	return "COALESCE(" + table[:1] + "." + name + ", " + otherwise + ")"
}

// version changes when another program wrote to the database.
func (m *messagesDB) version(ctx context.Context) (v int64, err error) {
	err = m.watch.QueryRowContext(ctx, `PRAGMA data_version`).Scan(&v)
	return
}

func (m *messagesDB) maxRow(ctx context.Context) (n int64, err error) {
	err = m.db.QueryRowContext(ctx, `SELECT COALESCE(MAX(ROWID), 0) FROM message`).Scan(&n)
	return
}

// row is one row of the message table with its sender and chat.
type row struct {
	ID         int64
	GUID       string
	Text       string
	FromMe     bool
	Date       time.Time
	Edited     int64
	Read       bool
	ReadAt     int64
	Sent       bool
	Delivered  bool
	Error      int64
	ItemType   int64
	AssocGUID  string
	AssocType  int64
	AssocEmoji string
	Balloon    string
	ReplyTo    string
	HasFiles   bool
	Audio      bool
	Service    string // "iMessage", "SMS", "RCS"
	Subject    string
	Schedule   int64  // not 0: the owner wrote it to go later (Send Later)
	GroupTitle string // of a group event (ItemType): the new name,
	GroupDid   int64  // what was done (group_action_type),
	Other      string // and to whom
	Stopped    bool   // sharing one's location ended (share_status)
	Handle     string // who wrote it; "" for the owner's
	Chat       string // the chat's identifier; "" while Messages has not put it in a chat yet
	Style      int64
}

func (m *messagesDB) rowQuery(where string) string {
	return `SELECT m.ROWID, m.guid, COALESCE(m.text, ''), m.attributedBody, COALESCE(m.is_from_me, 0), COALESCE(m.date, 0), ` +
		m.col("message", "date_edited", "0") + `, COALESCE(m.is_read, 0), COALESCE(m.date_read, 0), COALESCE(m.is_sent, 0), COALESCE(m.is_delivered, 0), COALESCE(m.error, 0), COALESCE(m.item_type, 0),
		COALESCE(m.associated_message_guid, ''), COALESCE(m.associated_message_type, 0), ` + m.col("message", "associated_message_emoji", "''") + `,
		COALESCE(m.balloon_bundle_id, ''), ` + m.col("message", "thread_originator_guid", "''") + `, COALESCE(m.cache_has_attachments, 0), COALESCE(m.is_audio_message, 0),
		COALESCE(m.service, ''), ` + m.col("message", "subject", "''") + `, ` + m.col("message", "schedule_type", "0") + `, ` + m.col("message", "group_title", "''") + `, ` + m.col("message", "group_action_type", "0") + `,
		` + m.other() + `, ` + m.col("message", "share_status", "0") + `, COALESCE(h.id, ''), COALESCE(c.chat_identifier, ''), COALESCE(c.style, 0)
		FROM message m LEFT JOIN handle h ON h.ROWID = m.handle_id
		LEFT JOIN chat_message_join j ON j.message_id = m.ROWID LEFT JOIN chat c ON c.ROWID = j.chat_id ` + where
}

// other is the address of the person a group event is about.
func (m *messagesDB) other() string {
	if !m.has["message.other_handle"] {
		return "''"
	}
	return "COALESCE((SELECT id FROM handle WHERE ROWID = m.other_handle), '')"
}

func (m *messagesDB) rows(ctx context.Context, where string, args ...any) ([]*row, error) {
	res, err := m.db.QueryContext(ctx, m.rowQuery(where), args...)
	if err != nil {
		return nil, err
	}
	defer res.Close()
	var out []*row
	seen := map[int64]bool{}
	for res.Next() {
		var r row
		var body []byte
		var date int64
		if err = res.Scan(&r.ID, &r.GUID, &r.Text, &body, &r.FromMe, &date, &r.Edited, &r.Read, &r.ReadAt, &r.Sent, &r.Delivered, &r.Error, &r.ItemType,
			&r.AssocGUID, &r.AssocType, &r.AssocEmoji, &r.Balloon, &r.ReplyTo, &r.HasFiles, &r.Audio,
			&r.Service, &r.Subject, &r.Schedule, &r.GroupTitle, &r.GroupDid, &r.Other, &r.Stopped, &r.Handle, &r.Chat, &r.Style); err != nil {
			return nil, err
		}
		if seen[r.ID] {
			continue // in two chats: the first is enough
		}
		seen[r.ID] = true
		r.Text, r.Date = messageText(r.Text, body), appleTime(date)
		if r.FromMe {
			r.Handle = ""
		} else if r.Handle == "" && r.Style == styleDM {
			r.Handle = r.Chat
		}
		r.Handle, r.Other, r.Subject = normalHandle(r.Handle), normalHandle(r.Other), strings.TrimSpace(r.Subject)
		out = append(out, &r)
	}
	return out, res.Err()
}

// after are the rows written since rowid, oldest first.
func (m *messagesDB) after(ctx context.Context, rowid int64, limit int) ([]*row, error) {
	return m.rows(ctx, `WHERE m.ROWID > ? ORDER BY m.ROWID LIMIT ?`, rowid, limit)
}

// byGUID is one message, or nil.
func (m *messagesDB) byGUID(ctx context.Context, guid string) (*row, error) {
	rows, err := m.rows(ctx, `WHERE m.guid = ?`, guid)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	return rows[0], nil
}

// own are the owner's own rows since rowid, oldest first.
func (m *messagesDB) own(ctx context.Context, rowid int64, limit int) ([]*row, error) {
	return m.rows(ctx, `WHERE m.ROWID > ? AND m.is_from_me = 1 ORDER BY m.ROWID LIMIT ?`, rowid, limit)
}

func (m *messagesDB) byRowIDs(ctx context.Context, ids []int64) ([]*row, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	return m.rows(ctx, `WHERE m.ROWID IN (`+marks(len(ids))+`) ORDER BY m.ROWID`, anys(ids)...)
}

// changed are the messages edited, unsent or (the owner's own) read by the other person since a time.
func (m *messagesDB) changed(ctx context.Context, since int64) ([]*row, error) {
	out, err := m.rows(ctx, `WHERE m.date_read > ? AND m.is_from_me = 1 ORDER BY m.date_read`, since)
	if err != nil || !m.has["message.date_edited"] {
		return out, err
	}
	edited, err := m.rows(ctx, `WHERE m.date_edited > ? ORDER BY m.date_edited`, since)
	return append(edited, out...), err
}

// unreadIn is how many messages of a chat the owner has not read in Messages.
func (m *messagesDB) unreadIn(ctx context.Context, chat string) (n int, err error) {
	err = m.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM message m JOIN chat_message_join j ON j.message_id = m.ROWID JOIN chat c ON c.ROWID = j.chat_id
		WHERE m.is_read = 0 AND m.is_from_me = 0 AND m.item_type = 0 AND m.is_finished = 1 AND COALESCE(m.associated_message_type, 0) NOT BETWEEN 2000 AND 4999 AND c.chat_identifier = ?`, chat).Scan(&n)
	return
}

// newest is a chat's last row that is shown as a line of its own, or nil.
func (m *messagesDB) newest(ctx context.Context, chat string) (*row, error) {
	rows, err := m.rows(ctx, `WHERE c.chat_identifier = ? AND COALESCE(m.associated_message_type, 0) NOT BETWEEN 2000 AND 4999 ORDER BY j.message_date DESC, m.ROWID DESC LIMIT 10`, chat)
	for _, r := range rows {
		if !r.timed() {
			return r, err
		}
	}
	return nil, err
}

// unread are the rowids of the messages from others the owner has not read in Messages.
func (m *messagesDB) unread(ctx context.Context) (map[int64]bool, error) {
	rows, err := m.db.QueryContext(ctx, `SELECT ROWID FROM message WHERE is_read = 0 AND is_from_me = 0 AND item_type = 0 AND is_finished = 1`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]bool{}
	for rows.Next() {
		var id int64
		if err = rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}

// chatInfo is a conversation: every row of the chat table with one identifier. Messages keeps a person's iMessage, SMS
// and RCS apart in the table (and "any" for all since macOS 26) and shows them as one, as Hachi does.
type chatInfo struct {
	Identifier string
	Style      int64
	Name       string
	// GUID names it to Messages when sending: the row written to last.
	GUID    string
	Service string
	IDs     []int64
	People  []string
	Last    time.Time
}

// chats are the conversations with messages, the most recent first; one (identifier) or all ("").
func (m *messagesDB) chats(ctx context.Context, identifier string) ([]*chatInfo, error) {
	where, args := "", []any{}
	if identifier != "" {
		where, args = `WHERE c.chat_identifier = ?`, append(args, identifier)
	}
	rows, err := m.db.QueryContext(ctx, `SELECT c.ROWID, c.chat_identifier, COALESCE(c.style, 0), COALESCE(c.display_name, ''), c.guid, COALESCE(c.service_name, ''),
		COALESCE((SELECT MAX(message_date) FROM chat_message_join WHERE chat_id = c.ROWID), 0) AS last FROM chat c `+where+` ORDER BY last DESC, c.ROWID DESC`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	by := map[string]*chatInfo{}
	var out []*chatInfo
	for rows.Next() {
		var id, last int64
		var ident, name, guid, service string
		var style int64
		if err = rows.Scan(&id, &ident, &style, &name, &guid, &service, &last); err != nil {
			return nil, err
		}
		if ident == "" || (identifier == "" && last == 0) {
			continue
		}
		c := by[ident]
		if c == nil {
			c = &chatInfo{Identifier: ident, Style: style, GUID: guid, Service: service, Last: appleTime(last)}
			by[ident] = c
			out = append(out, c)
		}
		if c.Name == "" {
			c.Name = name
		}
		c.IDs = append(c.IDs, id)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	for _, c := range out {
		people, err := m.db.QueryContext(ctx, `SELECT DISTINCT h.id FROM chat_handle_join j JOIN handle h ON h.ROWID = j.handle_id WHERE j.chat_id IN (`+marks(len(c.IDs))+`) ORDER BY h.id`, anys(c.IDs)...)
		if err != nil {
			return nil, err
		}
		seen := map[string]bool{}
		for people.Next() {
			var h string
			if err = people.Scan(&h); err == nil && !seen[normalHandle(h)] {
				seen[normalHandle(h)] = true
				c.People = append(c.People, normalHandle(h))
			}
		}
		if err = errors.Join(err, people.Err()); err != nil {
			return nil, err
		}
		if len(c.People) == 0 && c.Style == styleDM {
			c.People = []string{normalHandle(c.Identifier)}
		}
	}
	return out, nil
}

func (m *messagesDB) chat(ctx context.Context, identifier string) (*chatInfo, error) {
	list, err := m.chats(ctx, identifier)
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, fmt.Errorf("Messages has no such chat: %w", sql.ErrNoRows)
	}
	return list[0], nil
}

// lastService is what the chat's last message went by. A chat's own service_name can be old.
func (m *messagesDB) lastService(ctx context.Context, c *chatInfo) string {
	service := c.Service
	_ = m.db.QueryRowContext(ctx, `SELECT m.service FROM chat_message_join x JOIN message m ON m.ROWID = x.message_id
		WHERE x.chat_id IN (`+marks(len(c.IDs))+`) AND COALESCE(m.service, '') <> '' ORDER BY x.message_date DESC LIMIT 1`, anys(c.IDs)...).Scan(&service)
	return service
}

// place is a message's place in a chat's history: its date (Apple's), then its rowid.
type place struct{ date, id int64 }

// history is a page of a chat's messages, oldest first: the newest before a place, or the ones after it. Reactions are
// left out (reactions gives them), so a page is messages only.
func (m *messagesDB) history(ctx context.Context, c *chatInfo, before, after *place, limit int) ([]*row, []place, error) {
	q := `SELECT x.message_id, x.message_date FROM chat_message_join x JOIN message m ON m.ROWID = x.message_id
		WHERE x.chat_id IN (` + marks(len(c.IDs)) + `) AND COALESCE(m.associated_message_type, 0) NOT BETWEEN 2000 AND 4999`
	args := anys(c.IDs)
	order := "DESC"
	switch {
	case before != nil:
		q += ` AND (x.message_date < ? OR (x.message_date = ? AND x.message_id < ?))`
		args = append(args, before.date, before.date, before.id)
	case after != nil:
		q += ` AND (x.message_date > ? OR (x.message_date = ? AND x.message_id > ?))`
		args = append(args, after.date, after.date, after.id)
	}
	q += ` ORDER BY x.message_date ` + order + `, x.message_id ` + order + ` LIMIT ?`
	res, err := m.db.QueryContext(ctx, q, append(args, limit)...)
	if err != nil {
		return nil, nil, err
	}
	var places []place
	var ids []int64
	for res.Next() {
		var p place
		if err = res.Scan(&p.id, &p.date); err != nil {
			break
		}
		places, ids = append(places, p), append(ids, p.id)
	}
	err = errors.Join(err, res.Err())
	_ = res.Close()
	if err != nil || len(ids) == 0 {
		return nil, nil, err
	}
	rows, err := m.byRowIDs(ctx, ids)
	if err != nil {
		return nil, nil, err
	}
	by := map[int64]*row{}
	for _, r := range rows {
		by[r.ID] = r
	}
	var out []*row
	var at []place
	for i := len(places) - 1; i >= 0; i-- {
		if r := by[places[i].id]; r != nil {
			out, at = append(out, r), append(at, places[i])
		}
	}
	return out, at, nil
}

// reactions are the tapbacks on some messages, oldest first.
// touched is when a message was last reacted to or edited, by anyone (Unix ms; 0: never).
func (m *messagesDB) touched(ctx context.Context, guid string) (at int64) {
	if r, err := m.byGUID(ctx, guid); err == nil && r != nil && r.Edited > 0 {
		at = appleTime(r.Edited).UnixMilli()
	}
	rows, _ := m.reactions(ctx, []string{guid})
	for _, r := range rows {
		at = max(at, r.Date.UnixMilli())
	}
	return at
}

func (m *messagesDB) reactions(ctx context.Context, guids []string) ([]*row, error) {
	var out []*row
	for start := 0; start < len(guids); start += 100 {
		var args []any
		for _, g := range guids[start:min(len(guids), start+100)] {
			args = append(args, g, "bp:"+g)
			for part := range 6 {
				args = append(args, fmt.Sprintf("p:%d/%s", part, g))
			}
		}
		rows, err := m.rows(ctx, `WHERE m.associated_message_guid IN (`+marks(len(args))+`) AND m.associated_message_type BETWEEN 2000 AND 3999 ORDER BY m.ROWID`, args...)
		if err != nil {
			return nil, err
		}
		out = append(out, rows...)
	}
	return out, nil
}

// file is an attachment. Path is where Messages keeps it on this Mac ("" when it is only in iCloud).
type file struct {
	GUID, Path, Mime, UTI, Name string
	Size                        int64
	Sticker                     bool
}

func (m *messagesDB) fileQuery(ctx context.Context, where string, args ...any) (map[int64][]*file, error) {
	rows, err := m.db.QueryContext(ctx, `SELECT COALESCE(j.message_id, 0), a.guid, COALESCE(a.filename, ''), COALESCE(a.mime_type, ''), COALESCE(a.uti, ''), COALESCE(a.transfer_name, ''), COALESCE(a.total_bytes, 0),
		`+m.col("attachment", "is_sticker", "0")+`, `+m.col("attachment", "hide_attachment", "0")+` FROM attachment a LEFT JOIN message_attachment_join j ON j.attachment_id = a.ROWID `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64][]*file{}
	for rows.Next() {
		var f file
		var msg int64
		var hidden bool
		if err = rows.Scan(&msg, &f.GUID, &f.Path, &f.Mime, &f.UTI, &f.Name, &f.Size, &f.Sticker, &hidden); err != nil {
			return nil, err
		}
		// A link's preview or an app's own data: not a file someone sent.
		if hidden || strings.HasSuffix(f.Name, ".pluginPayloadAttachment") || strings.HasSuffix(f.Path, ".pluginPayloadAttachment") {
			continue
		}
		if f.Name == "" {
			f.Name = filepath.Base(f.Path)
		}
		out[msg] = append(out[msg], &f)
	}
	return out, rows.Err()
}

func (m *messagesDB) files(ctx context.Context, rows []*row) (map[int64][]*file, error) {
	var ids []int64
	for _, r := range rows {
		if r.HasFiles {
			ids = append(ids, r.ID)
		}
	}
	if len(ids) == 0 {
		return nil, nil
	}
	return m.fileQuery(ctx, `WHERE j.message_id IN (`+marks(len(ids))+`) ORDER BY a.ROWID`, anys(ids)...)
}

func (m *messagesDB) file(ctx context.Context, guid string) (*file, error) {
	by, err := m.fileQuery(ctx, `WHERE a.guid = ?`, guid)
	if err != nil {
		return nil, err
	}
	for _, list := range by {
		return list[0], nil
	}
	return nil, sql.ErrNoRows
}

// localPath is where a file is on this Mac: inside Messages' own folder, or refused.
func (m *messagesDB) localPath(f *file) (string, error) {
	dir := filepath.Dir(m.path)
	p := f.Path
	if rest, ok := strings.CutPrefix(p, "~/Library/Messages/"); ok {
		p = filepath.Join(dir, rest)
	}
	real, err := filepath.EvalSymlinks(p)
	if err != nil {
		return "", err
	}
	if base, err := filepath.EvalSymlinks(dir); err != nil || !strings.HasPrefix(real, base+string(filepath.Separator)) {
		return "", errors.New("the file is not in Messages' folder")
	}
	return real, nil
}

// owner is the address Messages last sent from, for the account's name ("+15550100", "me@example.com"). The owner's
// messages carry it. A chat carries the account it runs on: for iMessage the Apple Account's email, also when Messages
// sends from the phone number.
func (m *messagesDB) owner(ctx context.Context) string {
	var from string
	if m.has["message.destination_caller_id"] {
		// SMS and RCS rows may hold an ID of the line there, not an address.
		_ = m.db.QueryRowContext(ctx, `SELECT destination_caller_id FROM message WHERE is_from_me = 1
			AND (destination_caller_id LIKE '+%' OR (destination_caller_id LIKE '%_@_%' AND destination_caller_id NOT LIKE '%:%'))
			ORDER BY date DESC LIMIT 1`).Scan(&from)
	}
	if from != "" {
		return normalHandle(from)
	}
	_ = m.db.QueryRowContext(ctx, `SELECT c.account_login FROM chat c JOIN chat_message_join j ON j.chat_id = c.ROWID
		WHERE COALESCE(c.account_login, '') NOT IN ('', 'E:', 'P:') ORDER BY j.message_date DESC LIMIT 1`).Scan(&from)
	if len(from) > 2 && from[1] == ':' {
		from = from[2:]
	}
	return normalHandle(from)
}

func marks(n int) string { return strings.TrimSuffix(strings.Repeat("?,", n), ",") }

func anys[T any](in []T) []any {
	out := make([]any, len(in))
	for i, v := range in {
		out[i] = v
	}
	return out
}

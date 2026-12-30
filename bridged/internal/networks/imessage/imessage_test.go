package imessage

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hachi-hq/hachi-inbox/bridged/internal/app"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/bridges"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/logcode/logtest"
)

// Everything here runs on made-up people and messages, in a database with the tables macOS 15 makes (the columns read).

const schema = `
CREATE TABLE message (ROWID INTEGER PRIMARY KEY AUTOINCREMENT, guid TEXT UNIQUE NOT NULL, text TEXT, handle_id INTEGER DEFAULT 0, attributedBody BLOB, service TEXT, error INTEGER DEFAULT 0, date INTEGER, date_read INTEGER, is_delivered INTEGER DEFAULT 0, is_finished INTEGER DEFAULT 0, is_from_me INTEGER DEFAULT 0, is_read INTEGER DEFAULT 0, is_sent INTEGER DEFAULT 0, cache_has_attachments INTEGER DEFAULT 0, is_audio_message INTEGER DEFAULT 0, item_type INTEGER DEFAULT 0, group_title TEXT, associated_message_guid TEXT, associated_message_type INTEGER DEFAULT 0, balloon_bundle_id TEXT, thread_originator_guid TEXT, date_edited INTEGER, associated_message_emoji TEXT, subject TEXT, schedule_type INTEGER DEFAULT 0, group_action_type INTEGER DEFAULT 0, other_handle INTEGER DEFAULT 0, share_status INTEGER DEFAULT 0, destination_caller_id TEXT);
CREATE TABLE chat (ROWID INTEGER PRIMARY KEY AUTOINCREMENT, guid TEXT UNIQUE NOT NULL, style INTEGER, chat_identifier TEXT, service_name TEXT, account_login TEXT, display_name TEXT);
CREATE TABLE attachment (ROWID INTEGER PRIMARY KEY AUTOINCREMENT, guid TEXT UNIQUE NOT NULL, filename TEXT, uti TEXT, mime_type TEXT, transfer_name TEXT, total_bytes INTEGER DEFAULT 0, is_sticker INTEGER DEFAULT 0, hide_attachment INTEGER DEFAULT 0);
CREATE TABLE handle (ROWID INTEGER PRIMARY KEY AUTOINCREMENT UNIQUE, id TEXT NOT NULL, service TEXT NOT NULL, UNIQUE (id, service));
CREATE TABLE chat_message_join (chat_id INTEGER, message_id INTEGER, message_date INTEGER DEFAULT 0, PRIMARY KEY (chat_id, message_id));
CREATE TABLE chat_handle_join (chat_id INTEGER, handle_id INTEGER, UNIQUE(chat_id, handle_id));
CREATE TABLE message_attachment_join (message_id INTEGER, attachment_id INTEGER, UNIQUE(message_id, attachment_id));`

var longText = strings.TrimSpace(strings.Repeat("a long one ", 30))

const (
	ana  = "+15550100001"
	bo   = "bo@example.com"
	club = "chat100200300"
)

// messagesApp stands in for Messages: it writes the database as Messages does, and is the mac that sends.
type messagesApp struct {
	t    *testing.T
	dir  string // ~/Library/Messages
	db   *sql.DB
	mu   sync.Mutex
	n    int
	sent []string // what was asked to be sent: "guid|text" or "guid|file:name"
	fail error
	slow bool // the row comes, but never says sent

	hands    []string // what hachi-messages was asked: "react heart <guid>"
	refuses  error    // what it answers instead of doing it
	unquoted bool     // Messages sends an answer without its quote
	away     string   // where a file still in iCloud comes when it is fetched
}

func newMessagesApp(t *testing.T) *messagesApp {
	t.Helper()
	home := t.TempDir()
	m := &messagesApp{t: t, dir: filepath.Join(home, "Library", "Messages")}
	if err := os.MkdirAll(filepath.Join(m.dir, "Attachments"), 0o700); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", "file:"+m.path()+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=synchronous(0)")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	m.db = db
	t.Cleanup(func() { _ = db.Close() })
	m.exec(schema)
	m.chat(ana, "iMessage;-;"+ana, styleDM, "", ana)
	m.chat(bo, "iMessage;-;"+bo, styleDM, "", bo)
	m.chat(club, "iMessage;+;"+club, styleGroup, "Book club", ana, bo)
	return m
}

func (m *messagesApp) path() string { return filepath.Join(m.dir, "chat.db") }

func (m *messagesApp) exec(q string, args ...any) int64 {
	m.t.Helper()
	r, err := m.db.Exec(q, args...)
	if err != nil {
		m.t.Fatalf("%s: %v", q, err)
	}
	id, _ := r.LastInsertId()
	return id
}

func (m *messagesApp) one(q string, args ...any) (n int64) {
	m.t.Helper()
	if err := m.db.QueryRow(q, args...).Scan(&n); err != nil {
		m.t.Fatalf("%s: %v", q, err)
	}
	return
}

func (m *messagesApp) chat(identifier, guid string, style int, name string, people ...string) {
	id := m.exec(`INSERT INTO chat (guid, style, chat_identifier, service_name, account_login, display_name) VALUES (?, ?, ?, 'iMessage', 'E:owner@example.com', ?)`, guid, style, identifier, name)
	for _, p := range people {
		m.exec(`INSERT OR IGNORE INTO handle (id, service) VALUES (?, 'iMessage')`, p)
		m.exec(`INSERT INTO chat_handle_join VALUES (?, ?)`, id, m.one(`SELECT ROWID FROM handle WHERE id = ?`, p))
	}
}

// msg is a message to write; from "" is the owner.
type msg struct {
	chat, from, text string
	at               time.Time
	set              map[string]any // other columns
	file             string         // a file with it: its name
	mime             string
	noChat           bool // Messages has not put it in its chat yet
	unsent           bool // is_sent stays 0
}

func (m *messagesApp) add(x msg) (guid string, rowid int64) {
	m.t.Helper()
	m.mu.Lock()
	m.n++
	guid = fmt.Sprintf("00000000-0000-4000-8000-%012d", m.n)
	m.mu.Unlock()
	if x.at.IsZero() {
		x.at = time.Now()
	}
	handle, fromMe, sent := int64(0), 1, 1
	if x.from != "" {
		handle, fromMe, sent = m.one(`SELECT ROWID FROM handle WHERE id = ?`, x.from), 0, 0
	}
	if x.unsent {
		sent = 0
	}
	// As macOS 13 and later do: no text, only the archived body.
	var body any
	if x.text != "" {
		body = archived(x.text)
	}
	tx, err := m.db.Begin()
	if err != nil {
		m.t.Fatal(err)
	}
	must := func(r sql.Result, err error) int64 {
		m.t.Helper()
		if err != nil {
			_ = tx.Rollback()
			m.t.Fatal(err)
		}
		id, _ := r.LastInsertId()
		return id
	}
	rowid = must(tx.Exec(`INSERT INTO message (guid, attributedBody, handle_id, service, date, is_from_me, is_sent, is_finished, is_read, cache_has_attachments) VALUES (?, ?, ?, 'iMessage', ?, ?, ?, 1, ?, ?)`,
		guid, body, handle, toApple(x.at), fromMe, sent, fromMe, x.file != ""))
	for k, v := range x.set {
		must(tx.Exec(`UPDATE message SET `+k+` = ? WHERE ROWID = ?`, v, rowid))
	}
	if x.file != "" {
		p := filepath.Join(m.dir, "Attachments", guid, x.file)
		if err = errors.Join(os.MkdirAll(filepath.Dir(p), 0o700), os.WriteFile(p, []byte("bytes of "+x.file), 0o600)); err != nil {
			m.t.Fatal(err)
		}
		a := must(tx.Exec(`INSERT INTO attachment (guid, filename, mime_type, transfer_name, total_bytes) VALUES (?, ?, ?, ?, ?)`, "at_0_"+guid, "~/Library/Messages/Attachments/"+guid+"/"+x.file, x.mime, x.file, len("bytes of "+x.file)))
		must(tx.Exec(`INSERT INTO message_attachment_join VALUES (?, ?)`, rowid, a))
	}
	if !x.noChat {
		must(tx.Exec(`INSERT INTO chat_message_join SELECT ROWID, ?, ? FROM chat WHERE chat_identifier = ? ORDER BY ROWID DESC LIMIT 1`, rowid, toApple(x.at), x.chat))
	}
	if err = tx.Commit(); err != nil {
		m.t.Fatal(err)
	}
	return
}

func (m *messagesApp) send(_ context.Context, to target, text, path string) error {
	m.mu.Lock()
	what := text
	if path != "" {
		what = "file:" + filepath.Base(path)
	}
	m.sent = append(m.sent, to.guid+"|"+what)
	fail, slow := m.fail, m.slow
	m.mu.Unlock()
	if fail != nil {
		return fail
	}
	chat := to.guid[strings.LastIndexByte(to.guid, ';')+1:]
	x := msg{chat: chat, text: text, unsent: true}
	if path != "" {
		x.file, x.mime = filepath.Base(path), "image/png"
	}
	_, id := m.add(x)
	if !slow {
		go func() {
			time.Sleep(60 * time.Millisecond)
			_, _ = m.db.Exec(`UPDATE message SET is_sent = 1 WHERE ROWID = ?`, id)
		}()
	}
	return nil
}

func (m *messagesApp) convert(_ context.Context, src, dir, mime string) (string, error) {
	b, err := os.ReadFile(src)
	if err != nil {
		return "", err
	}
	out := filepath.Join(dir, "out")
	return out, os.WriteFile(out, append([]byte(mime+" from "), b...), 0o600)
}

func (m *messagesApp) asked() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.sent...)
}

// archived is a string as NSArchiver writes an NSAttributedString (the start of attributedBody).
func archived(s string) []byte {
	b := []byte("\x04\x0bstreamtyped\x81\xe8\x03\x84\x01@\x84\x84\x84\x12NSAttributedString\x00\x84\x84\x08NSObject\x00\x85\x92\x84\x84\x84\x08NSString\x01\x94\x84\x01+")
	if n := len(s); n < 0x80 {
		b = append(b, byte(n))
	} else {
		b = append(b, 0x81, byte(n), byte(n>>8))
	}
	return append(append(b, s...), "\x86\x84\x02iI\x01"...)
}

const token = "test-token-0123456789"

type obj = map[string]any

type harness struct {
	t    *testing.T
	m    *messagesApp
	data string
	c    *Connector
	a    *app.App
	srv  *httptest.Server
}

func start(t *testing.T, m *messagesApp, data string) *harness {
	t.Helper()
	return startWith(t, m, data, fakeHands{m})
}

func startWith(t *testing.T, m *messagesApp, data string, hands hands) *harness {
	t.Helper()
	// In every test here: nobody's number or address is in the inbox's log.
	log := logtest.New(t, nil, "5550100001", "15550100", bo, "bo=40example")
	c := &Connector{path: m.path(), contacts: filepath.Join(filepath.Dir(m.dir), "Application Support", "AddressBook"), marker: filepath.Join(data, MarkerFile), mac: m, hands: hands,
		every: 20 * time.Millisecond, retry: 50 * time.Millisecond,
		waits: waits{look: 200 * time.Millisecond, words: time.Second, confirm: 2 * time.Second, unsure: 500 * time.Millisecond, slow: 500 * time.Millisecond, fetch: time.Second}}
	a, err := app.New(app.Options{DataDir: data, Listen: "127.0.0.1:0", Token: token, Version: "test", Networks: []bridges.Network{network(c)}, Log: log,
		DirectMedia: true, CacheDir: t.TempDir(), MediaCacheBytes: 50 << 20})
	if err != nil {
		t.Fatal(err)
	}
	if err = a.StartBridges(context.Background()); err != nil {
		t.Fatal(err)
	}
	return &harness{t: t, m: m, data: data, c: c, a: a, srv: httptest.NewServer(a.Handler())}
}

func (h *harness) stop() { h.srv.Close(); h.a.Close() }

func (h *harness) raw(method, path string, body any) (int, []byte, http.Header) {
	h.t.Helper()
	var rd io.Reader
	if body != nil {
		raw, _ := json.Marshal(body)
		rd = bytes.NewReader(raw)
	}
	req, _ := http.NewRequest(method, h.srv.URL+path, rd)
	req.Header.Set("Authorization", "Bearer "+token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	return res.StatusCode, raw, res.Header
}

func (h *harness) do(method, path string, body, out any) {
	h.t.Helper()
	code, raw, _ := h.raw(method, path, body)
	if code >= 300 {
		h.t.Fatalf("%s %s: %d %s", method, path, code, raw)
	}
	if out != nil {
		if err := json.Unmarshal(raw, out); err != nil {
			h.t.Fatal(err)
		}
	}
}

func eventually(t *testing.T, what string, f func() bool) {
	t.Helper()
	for end := time.Now().Add(15 * time.Second); !f(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}

func (h *harness) accounts() (out []obj) { h.do("GET", "/v1/accounts", nil, &out); return }

func (h *harness) chats() map[string]obj {
	var list struct{ Items []obj }
	h.do("GET", "/v1/chats?limit=50", nil, &list)
	out := map[string]obj{}
	for _, c := range list.Items {
		out[c["title"].(string)] = c
	}
	return out
}

func (h *harness) chatID(title string) string {
	h.t.Helper()
	var id string
	eventually(h.t, "the chat "+title, func() bool {
		if c, ok := h.chats()[title]; ok {
			id = c["id"].(string)
		}
		return id != ""
	})
	return id
}

func (h *harness) messages(chatID string) []obj {
	var msgs struct{ Items []obj }
	h.do("GET", "/v1/chats/"+url.PathEscape(chatID)+"/messages", nil, &msgs)
	return msgs.Items
}

func (h *harness) find(chatID, text string) obj {
	for _, m := range h.messages(chatID) {
		if m["text"] == text {
			return m
		}
	}
	return nil
}

func (h *harness) wait(chatID, text string) (m obj) {
	h.t.Helper()
	eventually(h.t, "the message "+text, func() bool { m = h.find(chatID, text); return m != nil })
	return
}

func (h *harness) on() {
	h.t.Helper()
	if err := os.WriteFile(h.c.marker, nil, 0o600); err != nil {
		h.t.Fatal(err)
	}
	eventually(h.t, "the account connected", func() bool {
		a := h.accounts()
		return len(a) == 1 && a[0]["status"] == "connected"
	})
}

func ago(d time.Duration) time.Time { return time.Now().Add(-d) }

func TestTurnedOnInTheMacAppItConnectsByItselfAndBringsTheChats(t *testing.T) {
	t.Parallel()
	m := newMessagesApp(t)
	writeContacts(t, filepath.Join(filepath.Dir(m.dir), "Application Support", "AddressBook"))
	first, _ := m.add(msg{chat: ana, from: ana, text: "are we still on for friday?", at: ago(3 * time.Hour)})
	m.add(msg{chat: ana, text: "yes, at seven", at: ago(2 * time.Hour)})
	m.add(msg{chat: ana, from: ana, at: ago(119 * time.Minute), set: map[string]any{"associated_message_guid": "p:0/" + first, "associated_message_type": 2001}})
	m.add(msg{chat: club, from: bo, text: longText, at: ago(time.Hour)})
	m.add(msg{chat: club, from: ana, at: ago(50 * time.Minute), file: "cover.heic", mime: "image/heic"})
	h := start(t, m, t.TempDir())
	defer h.stop()
	time.Sleep(200 * time.Millisecond)
	if a := h.accounts(); len(a) != 0 {
		t.Fatalf("connected before the owner turned it on: %v", a)
	}
	h.on()
	if a := h.accounts()[0]; a["network"] != "iMessage" {
		t.Fatalf("account: %v", a)
	}
	id := h.chatID("Ana Example")
	h.wait(id, "yes, at seven")
	if q := h.wait(id, "are we still on for friday?"); q["isSender"] == true {
		t.Fatalf("Ana's message is the owner's: %v", q)
	} else if rs, _ := q["reactions"].([]any); len(rs) != 1 {
		t.Fatalf("no tapback in the history: %v", q)
	}
	book := h.chatID("Book club")
	h.wait(book, longText)
	if n := len(h.messages(book)); n != 2 {
		t.Fatalf("the group has %d messages", n)
	}
	// Nobody wrote in the chat with Bo: it is not shown.
	if n := len(h.chats()); n != 2 {
		t.Fatalf("%d chats: %v", n, h.chats())
	}
}

func TestWhatHappensInMessagesShowsAtOnce(t *testing.T) {
	t.Parallel()
	m := newMessagesApp(t)
	m.add(msg{chat: ana, from: ana, text: "hello", at: ago(time.Hour)})
	h := start(t, m, t.TempDir())
	defer h.stop()
	h.on()
	id := h.chatID(ana)
	h.wait(id, "hello")

	at := time.Now()
	g, row := m.add(msg{chat: ana, from: ana, text: "new one"})
	h.wait(id, "new one")
	t.Logf("a new message showed after %v (polling every %v)", time.Since(at), h.c.every)

	reactions := func() int { rs, _ := h.find(id, "new one")["reactions"].([]any); return len(rs) }
	m.add(msg{chat: ana, set: map[string]any{"associated_message_guid": "p:0/" + g, "associated_message_type": 2000}})
	eventually(t, "the tapback", func() bool { return reactions() == 1 })
	m.add(msg{chat: ana, set: map[string]any{"associated_message_guid": "p:0/" + g, "associated_message_type": 2003}})
	eventually(t, "the other tapback in its place", func() bool {
		b, _ := json.Marshal(h.find(id, "new one")["reactions"])
		return reactions() == 1 && strings.Contains(string(b), "😂")
	})
	m.add(msg{chat: ana, set: map[string]any{"associated_message_guid": "p:0/" + g, "associated_message_type": 3003}})
	eventually(t, "the tapback gone", func() bool { return reactions() == 0 })

	m.exec(`UPDATE message SET attributedBody = ?, date_edited = ? WHERE ROWID = ?`, archived("new words"), toApple(time.Now()), row)
	h.wait(id, "new words")
	m.exec(`UPDATE message SET attributedBody = NULL, date_edited = ? WHERE ROWID = ?`, toApple(time.Now()), row)
	eventually(t, "the unsent message gone", func() bool {
		b, _ := json.Marshal(h.messages(id))
		return h.find(id, "new words") == nil && strings.Contains(string(b), `"isDeleted":true`)
	})

	// Written by the owner on their iPhone.
	m.add(msg{chat: ana, text: "from my phone"})
	if x := h.wait(id, "from my phone"); x["isSender"] != true {
		t.Fatalf("not the owner's: %v", x)
	}
	// The first message ever in a chat makes the chat.
	m.add(msg{chat: bo, from: bo, text: "hi, new here"})
	h.wait(h.chatID(bo), "hi, new here")
}

func TestAMessageNotCompleteYetWaits(t *testing.T) {
	t.Parallel()
	m := newMessagesApp(t)
	m.add(msg{chat: ana, from: ana, text: "hello", at: ago(time.Hour)})
	h := start(t, m, t.TempDir())
	defer h.stop()
	h.on()
	id := h.chatID(ana)
	h.wait(id, "hello")
	_, row := m.add(msg{chat: ana, from: ana, text: "late", noChat: true})
	m.add(msg{chat: ana, from: ana, text: "after it"})
	h.wait(id, "after it")
	if h.find(id, "late") != nil {
		t.Fatal("shown without a chat")
	}
	m.exec(`INSERT INTO chat_message_join SELECT ROWID, ?, ? FROM chat WHERE chat_identifier = ?`, row, toApple(time.Now()), ana)
	h.wait(id, "late")
}

func TestReadInMessagesIsReadInHachi(t *testing.T) {
	t.Parallel()
	m := newMessagesApp(t)
	m.add(msg{chat: ana, from: ana, text: "hello", at: ago(time.Hour), set: map[string]any{"is_read": 1}})
	h := start(t, m, t.TempDir())
	defer h.stop()
	h.on()
	id := h.chatID(ana)
	h.wait(id, "hello")
	_, row := m.add(msg{chat: ana, from: ana, text: "unread"})
	h.wait(id, "unread")
	eventually(t, "one unread", func() bool { return h.chats()[ana]["unreadCount"] == float64(1) })
	m.exec(`UPDATE message SET is_read = 1, date_read = ? WHERE ROWID = ?`, toApple(time.Now()), row)
	eventually(t, "none unread", func() bool { return h.chats()[ana]["unreadCount"] == float64(0) })
}

func (h *harness) send(chatID string, body obj) string {
	h.t.Helper()
	var out struct{ PendingMessageID string }
	h.do("POST", "/v1/chats/"+url.PathEscape(chatID)+"/messages", body, &out)
	return out.PendingMessageID
}

// sendOff sends without the answer, which a slow send does not have for a while. The message is in the outbox after it.
func (h *harness) sendOff(chatID string, body obj) {
	h.t.Helper()
	raw, _ := json.Marshal(body)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "POST", h.srv.URL+"/v1/chats/"+url.PathEscape(chatID)+"/messages", bytes.NewReader(raw))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	if res, err := http.DefaultClient.Do(req); err == nil {
		defer res.Body.Close()
		h.t.Fatalf("a slow send was answered: %d", res.StatusCode)
	}
}

// sendFails sends and wants this answer.
func (h *harness) sendFails(chatID string, body obj, code int, says string) {
	h.t.Helper()
	h.refused("POST", "/v1/chats/"+url.PathEscape(chatID)+"/messages", body, code, says)
}

func TestSendsThroughMessagesOnce(t *testing.T) {
	t.Parallel()
	m := newMessagesApp(t)
	m.add(msg{chat: ana, from: ana, text: "hello", at: ago(time.Hour)})
	h := start(t, m, t.TempDir())
	defer h.stop()
	h.on()
	id := h.chatID(ana)
	h.wait(id, "hello")
	at := time.Now()
	h.send(id, obj{"text": `it's "quoted" & $(done)`})
	h.wait(id, `it's "quoted" & $(done)`)
	t.Logf("sent after %v", time.Since(at))
	eventually(t, "Messages asked", func() bool { return len(m.asked()) > 0 })
	if got := m.asked(); len(got) != 1 || got[0] != "iMessage;-;"+ana+`|it's "quoted" & $(done)` {
		t.Fatalf("asked Messages: %v", got)
	}
	time.Sleep(500 * time.Millisecond) // the row Messages wrote is this message, not a second one
	if n := len(h.messages(id)); n != 2 {
		t.Fatalf("%d messages: %v", n, h.messages(id))
	}
	// Written by Ana at the same time as a send: both there.
	h.send(id, obj{"text": "one"})
	m.add(msg{chat: ana, from: ana, text: "two"})
	h.wait(id, "one")
	h.wait(id, "two")
}

func TestASlowSendHoldsUpNoOtherChat(t *testing.T) {
	t.Parallel()
	m := newMessagesApp(t)
	m.add(msg{chat: ana, from: ana, text: "hello", at: ago(time.Hour)})
	m.add(msg{chat: bo, from: bo, text: "hi", at: ago(time.Hour)})
	h := start(t, m, t.TempDir())
	defer h.stop()
	h.on()
	toAna, toBo := h.chatID(ana), h.chatID(bo)
	h.wait(toAna, "hello")
	h.wait(toBo, "hi")
	m.mu.Lock()
	m.slow = true
	m.mu.Unlock()
	h.sendOff(toAna, obj{"text": "slow one"})
	eventually(t, "Messages asked", func() bool { return len(m.asked()) == 1 })
	m.add(msg{chat: ana, from: ana, text: "while it goes"})
	at := time.Now()
	m.add(msg{chat: bo, from: bo, text: "not waiting"})
	h.wait(toBo, "not waiting")
	if d := time.Since(at); d > 3*time.Second {
		t.Fatalf("another chat waited %v", d)
	}
	m.exec(`UPDATE message SET is_sent = 1 WHERE is_from_me = 1`)
	h.wait(toAna, "while it goes")
}

func (h *harness) upload(name, mime, data string) string {
	h.t.Helper()
	var b bytes.Buffer
	w := multipart.NewWriter(&b)
	part, _ := w.CreatePart(textproto.MIMEHeader{"Content-Disposition": {`form-data; name="file"; filename="` + name + `"`}, "Content-Type": {mime}})
	_, _ = part.Write([]byte(data))
	_ = w.WriteField("fileName", name)
	_ = w.WriteField("mimeType", mime)
	_ = w.Close()
	req, _ := http.NewRequest("POST", h.srv.URL+"/v1/assets/upload", &b)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", w.FormDataContentType())
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	var out struct{ UploadID string }
	if _ = json.Unmarshal(raw, &out); out.UploadID == "" {
		h.t.Fatalf("upload: %d %s", res.StatusCode, raw)
	}
	return out.UploadID
}

func TestFilesBothWays(t *testing.T) {
	t.Parallel()
	m := newMessagesApp(t)
	m.add(msg{chat: ana, from: ana, text: "look", at: ago(time.Hour), file: "photo.HEIC", mime: "image/heic"})
	h := start(t, m, t.TempDir())
	defer h.stop()
	h.on()
	id := h.chatID(ana)
	h.wait(id, "look")
	served := func() (string, string) {
		for _, x := range h.messages(id) {
			atts, _ := x["attachments"].([]any)
			for _, a := range atts {
				if x["isSender"] == true {
					continue
				}
				src, _ := a.(obj)["srcURL"].(string)
				_, raw, head := h.raw("GET", "/v1/assets/serve?url="+url.QueryEscape(src), nil)
				return string(raw), head.Get("Content-Type")
			}
		}
		return "", ""
	}
	if raw, mime := served(); raw != "image/jpeg from bytes of photo.HEIC" || mime != "image/jpeg" {
		t.Fatalf("an iPhone picture came as %q, %s", raw, mime)
	}

	h.send(id, obj{"text": "see this", "attachment": obj{"uploadID": h.upload("a b.png", "image/png", "\x89PNG\r\n\x1a\nrest"), "fileName": "a b.png", "mimeType": "image/png"}})
	eventually(t, "the file and its words asked for", func() bool { return len(m.asked()) == 2 })
	if got := m.asked(); got[0] != "iMessage;-;"+ana+"|file:a b.png" || got[1] != "iMessage;-;"+ana+"|see this" {
		t.Fatalf("asked Messages: %v", got)
	}
	time.Sleep(700 * time.Millisecond)
	// As Messages has them: the file, then its words, and what came before.
	h.expect(id, "look", "file", "file SUCCESS", "see this SUCCESS")
}

func TestAFailedSendIsSaidAndNeverSentAgain(t *testing.T) {
	t.Parallel()
	m := newMessagesApp(t)
	m.add(msg{chat: ana, from: ana, text: "hello", at: ago(time.Hour)})
	h := start(t, m, t.TempDir())
	defer h.stop()
	h.on()
	id := h.chatID(ana)
	h.wait(id, "hello")
	m.mu.Lock()
	m.fail = scriptError("execution error: Not authorized to send Apple events to Messages. (-1743)", errors.New("exit status 1"))
	m.mu.Unlock()
	h.sendFails(id, obj{"text": "will not go"}, 403, "Automation")
	eventually(t, "the failure", func() bool {
		b, _ := json.Marshal(h.find(id, "will not go"))
		return strings.Contains(string(b), "Automation")
	})
	time.Sleep(300 * time.Millisecond)
	if n := len(m.asked()); n != 1 {
		t.Fatalf("asked %d times", n)
	}
}

func TestWithoutTheHelperReactionsAndAnswersAreRefused(t *testing.T) {
	t.Parallel()
	m := newMessagesApp(t)
	m.add(msg{chat: ana, from: ana, text: "hello", at: ago(time.Hour)})
	h := startWith(t, m, t.TempDir(), nil)
	defer h.stop()
	h.on()
	id := h.chatID(ana)
	mid := h.wait(id, "hello")["id"].(string)
	base := "/v1/chats/" + url.PathEscape(id) + "/messages"
	if code, raw, _ := h.raw("POST", base+"/"+url.PathEscape(mid)+"/reactions", obj{"reactionKey": "👍"}); code != 422 {
		t.Fatalf("react: %d %s", code, raw)
	}
	if code, raw, _ := h.raw("POST", base, obj{"text": "x", "replyToMessageID": mid}); code != 422 {
		t.Fatalf("reply: %d %s", code, raw)
	}
	if len(m.asked()) != 0 || len(h.messages(id)) != 1 {
		t.Fatal("something went all the same")
	}
}

func TestARestartMissesNothingAndDoublesNothing(t *testing.T) {
	t.Parallel()
	m := newMessagesApp(t)
	m.add(msg{chat: ana, from: ana, text: "hello", at: ago(time.Hour)})
	data := t.TempDir()
	h := start(t, m, data)
	h.on()
	h.wait(h.chatID(ana), "hello")
	h.stop()
	_, row := m.add(msg{chat: ana, from: ana, text: "while it was off"})
	h = start(t, m, data)
	defer h.stop()
	id := h.chatID(ana)
	h.wait(id, "while it was off")
	m.exec(`UPDATE message SET is_read = 1 WHERE ROWID = ?`, row)
	time.Sleep(300 * time.Millisecond)
	if n := len(h.messages(id)); n != 2 {
		t.Fatalf("%d messages", n)
	}
}

func TestRemovedItStaysAwayUntilTurnedOnAgain(t *testing.T) {
	t.Parallel()
	m := newMessagesApp(t)
	m.add(msg{chat: ana, from: ana, text: "hello", at: ago(time.Hour)})
	h := start(t, m, t.TempDir())
	defer h.stop()
	h.on()
	h.wait(h.chatID(ana), "hello")
	before, _ := os.ReadFile(m.path())
	h.do("POST", "/v1/bridges/local-imessage/logins/mac/remove", obj{"scope": "current-device"}, nil)
	time.Sleep(300 * time.Millisecond)
	if a := h.accounts(); len(a) != 0 {
		t.Fatalf("still there: %v", a)
	}
	if h.c.on() {
		t.Fatal("still turned on")
	}
	if after, _ := os.ReadFile(m.path()); !bytes.Equal(before, after) {
		t.Fatal("Messages' own database was written")
	}
	h.on()
	h.wait(h.chatID(ana), "hello")
}

func TestWithoutPermissionItSaysWhatToTurnOn(t *testing.T) {
	t.Parallel()
	if os.Getuid() == 0 {
		t.Skip("root reads everything")
	}
	m := newMessagesApp(t)
	m.add(msg{chat: ana, from: ana, text: "hello", at: ago(time.Hour)})
	data := t.TempDir()
	h := start(t, m, data)
	h.on()
	h.wait(h.chatID(ana), "hello")
	h.stop()
	if err := os.Chmod(m.path(), 0); err != nil {
		t.Fatal(err)
	}
	h = start(t, m, data)
	defer h.stop()
	eventually(t, "the account to say so", func() bool {
		b, _ := json.Marshal(h.accounts())
		return !strings.Contains(string(b), `"status":"connected"`) && len(h.accounts()) == 1
	})
	if err := os.Chmod(m.path(), 0o600); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the account connected again", func() bool { return h.accounts()[0]["status"] == "connected" })
}

func writeContacts(t *testing.T, dir string) {
	t.Helper()
	at := filepath.Join(dir, "Sources", "one")
	if err := os.MkdirAll(at, 0o700); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", filepath.Join(at, "AddressBook-v22.abcddb"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec(`CREATE TABLE ZABCDRECORD (Z_PK INTEGER PRIMARY KEY, ZFIRSTNAME TEXT, ZLASTNAME TEXT, ZNICKNAME TEXT, ZORGANIZATION TEXT);
		CREATE TABLE ZABCDPHONENUMBER (ZOWNER INTEGER, ZFULLNUMBER TEXT); CREATE TABLE ZABCDEMAILADDRESS (ZOWNER INTEGER, ZADDRESS TEXT);
		INSERT INTO ZABCDRECORD VALUES (1, 'Ana', 'Example', NULL, NULL), (2, '小明', '王', NULL, NULL), (3, NULL, NULL, NULL, 'Shop');
		INSERT INTO ZABCDPHONENUMBER VALUES (1, '(555) 010-0001'), (3, '+44 20 7946 0000'); INSERT INTO ZABCDEMAILADDRESS VALUES (2, 'Ming@Example.com');`); err != nil {
		t.Fatal(err)
	}
}

func TestTheAccountIsNamedByTheAddressMessagesSendsFrom(t *testing.T) {
	m := newMessagesApp(t)
	db, err := openMessages(t.Context(), m.path())
	if err != nil {
		t.Fatal(err)
	}
	defer db.close()
	at := time.Now().Add(-time.Hour)
	add := func(from, sentFrom, want string) {
		t.Helper()
		at = at.Add(time.Minute)
		m.add(msg{chat: ana, from: from, text: "hi", at: at, set: map[string]any{"destination_caller_id": sentFrom}})
		if got := db.owner(t.Context()); got != want {
			t.Errorf("after a message with %q the owner is %q, want %q", sentFrom, got, want)
		}
	}
	// Until a message of the owner's says it, the chat's account does.
	add("", "", "owner@example.com")
	add("", "Owner@example.com", "owner@example.com")
	add("", "+15550100", "+15550100")
	// One who writes to the owner's other address changes nothing, nor does a line's ID.
	add(ana, "owner@example.com", "+15550100")
	add("", "7B0C1D2E-0000-4000-8000-000000000001", "+15550100")
	add("", "sip:+15550100@example.com", "+15550100")
	add("", "", "+15550100")
}

func TestNamesComeFromContacts(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeContacts(t, dir)
	b := readContacts(context.Background(), dir, "")
	for handle, want := range map[string]string{ana: "Ana Example", "ming@example.com": "王小明", "+442079460000": "Shop", "+15550100002": "", "22000": ""} {
		if got := b.name(handle); got != want {
			t.Errorf("%s: %q, want %q", handle, got, want)
		}
	}
}

// macOS 27.3 with the Messages folder alone: the names come from the file Hachi Inbox writes, also while it runs.
func TestNamesComeFromHachiInboxWhenContactsAreClosed(t *testing.T) {
	t.Parallel()
	m := newMessagesApp(t)
	m.add(msg{chat: ana, from: ana, text: "are we still on for friday?", at: ago(3 * time.Hour)})
	h := start(t, m, t.TempDir())
	defer h.stop()
	h.on()
	h.chatID(ana)
	names := h.c.namesFile()
	if err := os.WriteFile(names, []byte(`[{"first":"Ana","last":"Example","nick":"","org":"","to":["+1 (555) 010-0001","ana@example.com"]},{"first":"小明","last":"王","nick":"","org":"","to":["ming@example.com"]}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	h.chatID("Ana Example")
	b := readContacts(context.Background(), t.TempDir(), names)
	if got := b.name("ming@example.com"); got != "王小明" {
		t.Errorf("name: %q", got)
	}
	if err := os.WriteFile(names, []byte(`{`), 0o600); err != nil {
		t.Fatal(err)
	}
	if b = readContacts(context.Background(), t.TempDir(), names); len(b.exact) != 0 {
		t.Errorf("names from a broken file: %v", b.exact)
	}
}

func TestReadsTheArchivedBody(t *testing.T) {
	t.Parallel()
	for _, s := range []string{"hi", "你好 👋🏽", strings.Repeat("x", 127), strings.Repeat("y", 128), strings.Repeat("長", 5000)} {
		if got, ok := decodeBody(archived(s)); !ok || got != s {
			t.Errorf("%d bytes: ok=%v, %d bytes back", len(s), ok, len(got))
		}
	}
	for _, b := range [][]byte{nil, []byte("x"), []byte("\x04\x0bstreamtyped"), archived("cut short")[:70]} {
		if s, ok := decodeBody(b); ok {
			t.Errorf("read %q from a broken body", s)
		}
	}
}

func TestFilesOutsideMessagesFolderAreRefused(t *testing.T) {
	t.Parallel()
	m := newMessagesApp(t)
	db, err := openMessages(context.Background(), m.path())
	if err != nil {
		t.Fatal(err)
	}
	defer db.close()
	secret := filepath.Join(filepath.Dir(m.dir), "secret")
	if err = os.WriteFile(secret, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err = os.Symlink(secret, filepath.Join(m.dir, "Attachments", "link")); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{secret, "~/Library/Messages/../secret", "~/Library/Messages/Attachments/link", "/etc/passwd"} {
		if got, err := db.localPath(&file{Path: p}); err == nil {
			t.Errorf("%s gave %s", p, got)
		}
	}
}

package imessage

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

// What Messages does late, in parts or without saying (found comparing with Beeper:#586): nothing is
// lost, shown twice, or said to have failed when it went.

// lines are a chat's messages as the owner sees them: each its words (or "file"), then how its send stands.
func (h *harness) lines(chatID string) []string {
	var out []string
	for _, m := range h.messages(chatID) {
		l, _ := m["text"].(string)
		if atts, _ := m["attachments"].([]any); len(atts) > 0 {
			l = "file"
		}
		if m["isDeleted"] == true {
			l = "deleted"
		}
		if m["type"] == "NOTICE" {
			l = "- " + l
		}
		if s, ok := m["sendStatus"].(obj); ok {
			l += fmt.Sprintf(" %v", s["status"])
			if r, _ := s["reason"].(string); r != "" {
				l += "/" + r
			}
		}
		out = append(out, l)
	}
	return out
}

// expect waits for a chat to show exactly these lines (in any order), and to stay so.
func (h *harness) expect(chatID string, want ...string) {
	h.t.Helper()
	same := func() bool {
		got := h.lines(chatID)
		left := map[string]int{}
		for _, l := range want {
			left[l]++
		}
		for _, l := range got {
			left[l]--
		}
		for _, n := range left {
			if n != 0 {
				return false
			}
		}
		return len(got) == len(want)
	}
	for end := time.Now().Add(10 * time.Second); !same(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			h.t.Fatalf("shown:\n  %s\nwant:\n  %s", strings.Join(h.lines(chatID), "\n  "), strings.Join(want, "\n  "))
		}
	}
	time.Sleep(400 * time.Millisecond)
	if !same() {
		h.t.Fatalf("it changed to:\n  %s", strings.Join(h.lines(chatID), "\n  "))
	}
}

// withAna is an inbox with one chat, where Ana said hello.
func withAna(t *testing.T) (*messagesApp, *harness, string) {
	t.Helper()
	t.Parallel()
	m := newMessagesApp(t)
	m.add(msg{chat: ana, from: ana, text: "hello", at: ago(time.Hour), set: map[string]any{"is_read": 1}})
	h := start(t, m, t.TempDir())
	t.Cleanup(func() { h.stop() })
	h.on()
	id := h.chatID(ana)
	h.wait(id, "hello")
	return m, h, id
}

func (m *messagesApp) fails(err error) {
	m.mu.Lock()
	m.fail = err
	m.mu.Unlock()
}

func (m *messagesApp) slowly() {
	m.mu.Lock()
	m.slow = true
	m.mu.Unlock()
}

func (m *messagesApp) attach(row int64, name string) {
	a := m.exec(`INSERT INTO attachment (guid, filename, mime_type, transfer_name, total_bytes) VALUES (?, ?, 'image/png', ?, 5)`, "at_"+name, "~/Library/Messages/Attachments/"+name, name)
	m.exec(`INSERT INTO message_attachment_join VALUES (?, ?)`, row, a)
}

func (h *harness) asked(n int) {
	h.t.Helper()
	eventually(h.t, "Messages asked", func() bool { return len(h.m.asked()) == n })
}

func TestAFileThatComesLateIsShown(t *testing.T) {
	m, h, id := withAna(t)
	_, alone := m.add(msg{chat: ana, from: ana, set: map[string]any{"cache_has_attachments": 1}})
	_, worded := m.add(msg{chat: ana, from: ana, text: "the words", set: map[string]any{"cache_has_attachments": 1}})
	h.expect(id, "hello", "the words") // the words do not wait for long
	m.attach(alone, "a.png")
	m.attach(worded, "b.png")
	h.expect(id, "hello", "the words", "file", "file")
}

func TestASendThatTakesLongIsBeingSentUntilItWent(t *testing.T) {
	m, h, id := withAna(t)
	m.slowly()
	h.sendOff(id, obj{"text": "big one"})
	h.asked(1)
	time.Sleep(time.Second)
	h.expect(id, "hello", "big one PENDING")
	// The chat goes on meanwhile.
	m.add(msg{chat: ana, from: ana, text: "are you there?"})
	h.expect(id, "hello", "big one PENDING", "are you there?")
	m.exec(`UPDATE message SET is_sent = 1 WHERE is_from_me = 1`)
	h.expect(id, "hello", "big one SUCCESS", "are you there?")
}

func TestASendRefusedLateFailsOnce(t *testing.T) {
	m, h, id := withAna(t)
	m.slowly()
	h.sendOff(id, obj{"text": "no way"})
	h.expect(id, "hello", "no way PENDING")
	m.exec(`UPDATE message SET error = 22 WHERE is_from_me = 1`)
	eventually(t, "the failure", func() bool { return strings.Contains(strings.Join(h.lines(id), "|"), "no way FAIL_PERMANENT") })
	time.Sleep(400 * time.Millisecond)
	if n := len(h.messages(id)); n != 2 {
		t.Fatalf("shown: %v", h.lines(id))
	}
}

func TestASendNotAnsweredIsMarkedSentWhenItTurnsOutToHaveGone(t *testing.T) {
	m, h, id := withAna(t)
	m.fails(scriptError("execution error: Connection is invalid. (-609)", errors.New("exit status 1")))
	h.sendFails(id, obj{"text": "taken, then quit"}, 504, "UNKNOWN_OUTCOME")
	h.expect(id, "hello", "taken, then quit FAIL_RETRIABLE/UNKNOWN_OUTCOME")
	m.add(msg{chat: ana, text: "taken, then quit"})
	h.expect(id, "hello", "taken, then quit SUCCESS")
	// The same words written again, on the phone: a message of its own.
	m.add(msg{chat: ana, text: "taken, then quit"})
	h.expect(id, "hello", "taken, then quit SUCCESS", "taken, then quit")
}

func TestASendIsFoundAlsoAfterARestart(t *testing.T) {
	m, h, id := withAna(t)
	m.slowly()
	h.sendOff(id, obj{"text": "before the restart"})
	h.expect(id, "hello", "before the restart PENDING")
	h.stop()
	*h = *start(t, m, h.data)
	eventually(t, "the account connected", func() bool { a := h.accounts(); return len(a) == 1 && a[0]["status"] == "connected" })
	h.expect(id, "hello", "before the restart FAIL_RETRIABLE/UNKNOWN_OUTCOME")
	m.exec(`UPDATE message SET is_sent = 1 WHERE is_from_me = 1`)
	h.expect(id, "hello", "before the restart SUCCESS")
}

func TestATextMessagesSplitsIsOneMessage(t *testing.T) {
	m, h, id := withAna(t)
	m.refuse(&handsError{code: "permission"}) // so the link goes the plain way
	m.fails(&sendError{message: "Messages did not answer"})
	h.sendFails(id, obj{"text": "look https://example.com ok"}, 504, "UNKNOWN_OUTCOME") // not said yet, not refused
	h.asked(1)
	for _, s := range []string{"look", "https://example.com", "ok"} {
		x := msg{chat: ana, text: s}
		if s[0] == 'h' { // its preview card comes with it, as a file
			x.set = map[string]any{"balloon_bundle_id": linkBalloon, "cache_has_attachments": 1}
		}
		m.add(x)
		time.Sleep(50 * time.Millisecond)
	}
	h.expect(id, "hello", "look https://example.com ok SUCCESS")
}

func TestAFileWhoseWordsFailWentAllTheSame(t *testing.T) {
	m, h, id := withAna(t)
	go func() {
		for len(m.asked()) == 0 {
			time.Sleep(2 * time.Millisecond)
		}
		m.fails(&sendError{message: "Messages is not running on your Mac", certain: true})
	}()
	h.sendFails(id, obj{"text": "the words", "attachment": obj{"uploadID": h.upload("a.png", "image/png", "\x89PNG\r\n\x1a\nrest"), "fileName": "a.png", "mimeType": "image/png"}}, 504, "UNKNOWN_OUTCOME") // the file went
	h.asked(2)
	eventually(t, "the failure", func() bool { return strings.Contains(strings.Join(h.lines(id), "|"), "the words FAIL_PERMANENT") })
	time.Sleep(400 * time.Millisecond)
	if got := h.lines(id); len(got) != 3 || !strings.Contains(strings.Join(got, "|"), "file SUCCESS") {
		t.Fatalf("shown: %v", got)
	}
}

func TestKindsOfRows(t *testing.T) {
	m, h, id := withAna(t)
	g, _ := m.add(msg{chat: ana, from: ana, text: "target"})
	h.wait(id, "target")
	m.add(msg{chat: ana, from: ana, text: "body", set: map[string]any{"subject": "SUBJECT"}})
	m.add(msg{chat: ana, from: ana, set: map[string]any{"associated_message_type": 4000, "associated_message_guid": g, "balloon_bundle_id": "com.apple.messages.Polls"}})
	m.add(msg{chat: ana, from: ana, set: map[string]any{"balloon_bundle_id": "com.apple.messages.Polls"}})
	m.add(msg{chat: ana, from: ana, text: "$(kIMTranscriptPluginBreadcrumbTextSenderIdentifier) moved", set: map[string]any{"associated_message_type": 2, "associated_message_guid": g, "balloon_bundle_id": "game"}})
	_, timed := m.add(msg{chat: ana, text: "later", unsent: true, set: map[string]any{"schedule_type": 2}, at: time.Now().Add(24 * time.Hour)})
	m.add(msg{chat: ana, from: ana, set: map[string]any{"associated_message_type": 2007, "associated_message_guid": "p:0/" + g}})
	m.add(msg{chat: ana, from: ana, set: map[string]any{"item_type": 2, "group_title": "New"}})
	m.add(msg{chat: ana, set: map[string]any{"item_type": 3}})
	m.add(msg{chat: ana, set: map[string]any{"item_type": 1, "group_action_type": 1, "other_handle": m.one(`SELECT ROWID FROM handle WHERE id = ?`, bo)}})
	shown := []string{"hello", "target", "SUBJECT\nbody", "Sent a poll. Open Messages to see it.", ana + " moved",
		"- " + ana + " named the conversation “New”", "- You left the conversation", "- You removed " + bo + " from the conversation"}
	h.expect(id, shown...)
	if rs, _ := h.find(id, "target")["reactions"].([]any); len(rs) != 1 {
		t.Fatalf("a sticker on a message: %v", rs)
	}
	m.exec(`UPDATE message SET is_sent = 1 WHERE ROWID = ?`, timed)
	h.expect(id, append(shown, "later")...)
	// Lines Messages does not count are not left unread.
	m.exec(`UPDATE message SET is_read = 1 WHERE is_from_me = 0`)
	eventually(t, "none unread", func() bool { return h.chats()[ana]["unreadCount"] == float64(0) })
	m.add(msg{chat: ana, from: ana, set: map[string]any{"item_type": 2}})
	h.wait(id, ana+" removed the name from the conversation")
	eventually(t, "still none unread", func() bool { return h.chats()[ana]["unreadCount"] == float64(0) })
}

func TestAllOfTheHistoryComes(t *testing.T) {
	t.Parallel()
	m := newMessagesApp(t)
	for i := range 1300 {
		m.add(msg{chat: ana, from: ana, text: fmt.Sprintf("n%04d", i), at: ago(time.Duration(2000-i) * time.Minute), set: map[string]any{"is_read": 1}})
	}
	for i := range 210 {
		p := fmt.Sprintf("+1555020%04d", i)
		m.chat(p, "iMessage;-;"+p, styleDM, "", p)
		m.add(msg{chat: p, from: p, text: "old chat", at: ago(time.Duration(i+3000) * time.Minute), set: map[string]any{"is_read": 1}})
	}
	h := start(t, m, t.TempDir())
	t.Cleanup(h.stop)
	h.on()
	count := func(q string, args ...any) (n int) {
		_ = h.c.br.DB.QueryRow(context.Background(), q, args...).Scan(&n)
		return
	}
	eventually(t, "every chat", func() bool { return count(`SELECT COUNT(*) FROM portal WHERE mxid IS NOT NULL`) == 211 })
	// The older messages are asked for a minute after the chat is made: not waited for here.
	if _, err := h.c.br.DB.Exec(context.Background(), `UPDATE backfill_task SET next_dispatch_min_ts = 0`); err != nil {
		t.Fatal(err)
	}
	eventually(t, "every message", func() bool { return count(`SELECT COUNT(*) FROM message WHERE room_id = $1`, ana) == 1300 })
}

// iCloud can bring old messages days later, in any order.
func TestOldMessagesThatComeLateStandAtTheirDate(t *testing.T) {
	m, h, id := withAna(t)
	m.add(msg{chat: ana, from: ana, text: "now"})
	h.wait(id, "now")
	for _, d := range []int{2, 4, 3} {
		m.add(msg{chat: ana, from: ana, text: fmt.Sprintf("%d days old", d), at: ago(time.Duration(d) * 24 * time.Hour), set: map[string]any{"is_read": 1}})
	}
	h.expect(id, "hello", "now", "2 days old", "3 days old", "4 days old")
	if got := strings.Join(h.lines(id), ", "); got != "now, hello, 2 days old, 3 days old, 4 days old" {
		t.Fatal(got)
	}
}

// Also what came while the app was closed: a restart goes on where the last run stopped, and is no new sign-in.
func TestARestartGoesOnWhereItStopped(t *testing.T) {
	m, h, id := withAna(t)
	m.add(msg{chat: ana, from: ana, text: "now"})
	h.wait(id, "now")
	for i := range 3 {
		h.stop()
		m.add(msg{chat: ana, from: ana, text: fmt.Sprintf("old %d", i), at: ago(time.Duration(48+i) * time.Hour), set: map[string]any{"is_read": 1}})
		*h = *start(t, m, h.data)
		h.wait(id, fmt.Sprintf("old %d", i))
	}
	if got := strings.Join(h.lines(id), ", "); got != "now, hello, old 0, old 1, old 2" {
		t.Fatal(got)
	}
}

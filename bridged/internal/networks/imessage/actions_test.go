package imessage

import (
	"context"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fakeHands is hachi-messages for the made-up Messages: it writes what Messages would.
type fakeHands struct{ m *messagesApp }

func (f fakeHands) do(_ context.Context, r handsRequest) error {
	m := f.m
	m.mu.Lock()
	no, unquoted := m.refuses, m.unquoted
	if r.Do != "check" {
		m.hands = append(m.hands, strings.TrimSpace(strings.Join([]string{r.Do, r.Key, r.Message, r.Text, strings.Join(r.People, ",")}, " ")))
	}
	m.mu.Unlock()
	if no != nil {
		return no
	}
	chat := r.Chat[strings.LastIndexByte(r.Chat, ';')+1:]
	guid, _, _ := strings.Cut(r.Message, "_")
	now := toApple(time.Now())
	switch r.Do {
	case "send", "reply":
		x := msg{chat: chat, text: r.Text, set: map[string]any{}}
		if r.File != "" {
			x.file, x.mime = "f.png", "image/png"
		}
		if r.Do == "reply" && !unquoted {
			x.set["thread_originator_guid"] = guid
		}
		m.add(x)
	case "react", "unreact":
		t := map[string]int{"heart": 2000, "like": 2001, "dislike": 2002, "laugh": 2003, "emphasize": 2004, "question": 2005}[r.Key]
		if r.Do == "unreact" {
			t += 1000
		}
		m.add(msg{chat: chat, set: map[string]any{"associated_message_guid": "p:0/" + guid, "associated_message_type": t}})
	case "edit":
		m.exec(`UPDATE message SET attributedBody = ?, date_edited = ? WHERE guid = ?`, archived(r.Text), now, guid)
	case "unsend":
		m.exec(`UPDATE message SET attributedBody = NULL, date_edited = ? WHERE guid = ?`, now, guid)
	case "delete":
		m.exec(`DELETE FROM chat_message_join WHERE message_id = (SELECT ROWID FROM message WHERE guid = ?)`, guid)
	case "read":
		m.exec(`UPDATE message SET is_read = 1 WHERE is_from_me = 0`)
	case "unread":
		m.exec(`UPDATE message SET is_read = 0 WHERE ROWID = (SELECT MAX(ROWID) FROM message WHERE is_from_me = 0)`)
	case "file":
		m.mu.Lock()
		p := m.away
		m.mu.Unlock()
		if err := os.WriteFile(p, []byte("from iCloud"), 0o600); err != nil {
			return err
		}
	case "new":
		id := "chat777"
		if len(r.People) == 1 {
			id = r.People[0]
		}
		m.chat(id, "iMessage;+;"+id, styleGroup, "", r.People...)
		m.add(msg{chat: id, text: r.Text})
	}
	return nil
}

func (m *messagesApp) did() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.hands...)
}

func (m *messagesApp) refuse(err error) {
	m.mu.Lock()
	m.refuses = err
	m.mu.Unlock()
}

func (h *harness) path(chatID, messageID string) string {
	return "/v1/chats/" + url.PathEscape(chatID) + "/messages/" + url.PathEscape(messageID)
}

func (h *harness) refused(method, path string, body any, code int, says string) {
	h.t.Helper()
	if got, raw, _ := h.raw(method, path, body); got != code || !strings.Contains(string(raw), says) {
		h.t.Fatalf("%s: %d %s, want %d %q", method, got, raw, code, says)
	}
}

func TestReactionsAreDoneInMessages(t *testing.T) {
	m, h, id := withAna(t)
	mid := h.wait(id, "hello")["id"].(string)
	reactions := func() (out []string) {
		rs, _ := h.find(id, "hello")["reactions"].([]any)
		for _, r := range rs {
			out = append(out, r.(obj)["reactionKey"].(string))
		}
		return
	}
	is := func(want ...string) {
		t.Helper()
		eventually(t, "the reactions "+strings.Join(want, " "), func() bool { return strings.Join(reactions(), " ") == strings.Join(want, " ") })
	}
	h.do("POST", h.path(id, mid)+"/reactions", obj{"reactionKey": "👍"}, nil)
	is("👍")
	h.do("POST", h.path(id, mid)+"/reactions", obj{"reactionKey": "❤️"}, nil)
	is("❤️")
	h.do("DELETE", h.path(id, mid)+"/reactions/"+url.PathEscape("❤️"), nil, nil)
	is()
	h.refused("POST", h.path(id, mid)+"/reactions", obj{"reactionKey": "🎉"}, 422, "takes only")
	m.refuse(&handsError{code: "permission"})
	h.refused("POST", h.path(id, mid)+"/reactions", obj{"reactionKey": "👍"}, 422, "Open Hachi Inbox")
	time.Sleep(300 * time.Millisecond)
	is() // not done, not shown
	if got := m.did(); len(got) != 4 || !strings.HasPrefix(got[1], "react heart ") || !strings.HasPrefix(got[2], "unreact heart ") {
		t.Fatalf("asked: %v", got)
	}
}

func TestAnswersKeepTheirQuoteOrSayTheyLostIt(t *testing.T) {
	m, h, id := withAna(t)
	mid := h.wait(id, "hello")["id"].(string)
	linked := func(text string) any { return h.find(id, text)["linkedMessageID"] }
	h.send(id, obj{"text": "an answer", "replyToMessageID": mid})
	h.expect(id, "hello", "an answer SUCCESS")
	if got := m.did(); len(got) != 1 || !strings.HasPrefix(got[0], "reply ") {
		t.Fatalf("asked: %v", got)
	}
	if linked("an answer") != mid {
		t.Fatalf("no quote: %v", h.find(id, "an answer"))
	}
	m.mu.Lock()
	m.unquoted = true
	m.mu.Unlock()
	h.send(id, obj{"text": "lost its quote", "replyToMessageID": mid})
	h.expect(id, "hello", "an answer SUCCESS", "lost its quote SUCCESS")
	if l := linked("lost its quote"); l != nil && l != "" {
		t.Fatalf("shown with a quote it does not have: %v", l)
	}
	m.refuse(&handsError{code: "permission"})
	h.sendFails(id, obj{"text": "not allowed", "replyToMessageID": mid}, 403, "Open Hachi Inbox")
	eventually(t, "the refusal", func() bool { return strings.Contains(strings.Join(h.lines(id), "|"), "not allowed FAIL_PERMANENT") })
	if len(m.asked()) != 0 {
		t.Fatalf("sent without the quote instead: %v", m.asked())
	}
	// A link goes the plain way when Messages may not be controlled.
	h.send(id, obj{"text": "see https://example.com"})
	eventually(t, "the link sent", func() bool { return len(m.asked()) == 1 })
}

func TestEditAndUnsend(t *testing.T) {
	m, h, id := withAna(t)
	h.send(id, obj{"text": "frist"})
	h.expect(id, "hello", "frist SUCCESS")
	mine, hers := h.find(id, "frist")["id"].(string), h.find(id, "hello")["id"].(string)
	h.do("PUT", h.path(id, mine), obj{"text": "first"}, nil)
	h.expect(id, "hello", "first SUCCESS")
	h.refused("PUT", h.path(id, hers), obj{"text": "x"}, 422, "your own")
	h.refused("DELETE", h.path(id, hers), nil, 422, "your own")
	h.do("DELETE", h.path(id, mine), nil, nil)
	eventually(t, "it gone", func() bool { return h.find(id, "first") == nil })
	h.do("DELETE", h.path(id, hers)+"?forEveryone=false", nil, nil)
	eventually(t, "her message gone from the owner's side", func() bool { return h.find(id, "hello") == nil })
	m.add(msg{chat: ana, text: "old", at: ago(time.Hour)})
	old := h.wait(id, "old")["id"].(string)
	h.refused("DELETE", h.path(id, old), nil, 422, "2 minutes")
	h.refused("PUT", h.path(id, old), obj{"text": "x"}, 422, "15 minutes")
}

func TestReadAndUnreadGoToMessages(t *testing.T) {
	m, h, id := withAna(t)
	m.add(msg{chat: ana, from: ana, text: "news"})
	h.wait(id, "news")
	unread := func() int64 { return m.one(`SELECT COUNT(*) FROM message WHERE is_read = 0 AND is_from_me = 0`) }
	h.do("POST", "/v1/chats/"+url.PathEscape(id)+"/read", obj{}, nil)
	eventually(t, "read in Messages", func() bool { return unread() == 0 })
	h.do("POST", "/v1/chats/"+url.PathEscape(id)+"/unread", obj{}, nil)
	eventually(t, "unread in Messages", func() bool { return unread() == 1 })
	time.Sleep(300 * time.Millisecond)
	if got := m.did(); len(got) != 2 {
		t.Fatalf("asked: %v", got)
	}
}

func TestANewChat(t *testing.T) {
	_, h, _ := withAna(t)
	account := h.accounts()[0]["accountID"].(string)
	var out struct{ ChatID string }
	h.do("POST", "/v1/chats", obj{"accountID": account, "participantIDs": []string{ana, "BO@example.com"}, "messageText": "hi both"}, &out)
	h.expect(out.ChatID, "hi both")
	h.refused("POST", "/v1/chats", obj{"accountID": account, "participantIDs": []string{"ana"}, "messageText": "hi"}, 422, "country code")
}

func TestAFileInICloudIsFetchedWhenAsked(t *testing.T) {
	t.Parallel()
	m := newMessagesApp(t)
	guid, _ := m.add(msg{chat: ana, from: ana, file: "photo.png", mime: "image/png", at: ago(time.Hour)})
	m.away = filepath.Join(m.dir, "Attachments", guid, "photo.png")
	if err := os.Remove(m.away); err != nil {
		t.Fatal(err)
	}
	h := start(t, m, t.TempDir())
	defer h.stop()
	h.on()
	id := h.chatID(ana)
	var mid, src string
	eventually(t, "the photo", func() bool {
		for _, x := range h.messages(id) {
			if atts, _ := x["attachments"].([]any); len(atts) == 1 {
				mid, src = x["id"].(string), atts[0].(obj)["srcURL"].(string)
			}
		}
		return mid != ""
	})
	serve := func() (int, string) {
		code, raw, _ := h.raw("GET", "/v1/assets/serve?url="+url.QueryEscape(src), nil)
		return code, string(raw)
	}
	if code, _ := serve(); code != 404 {
		t.Fatalf("a file not on this Mac: %d", code)
	} else if len(m.did()) != 0 {
		t.Fatalf("fetched without being asked: %v", m.did())
	}
	m.refuse(&handsError{code: "permission"})
	h.refused("POST", h.path(id, mid)+"/resolve-media", nil, 422, "Open Hachi Inbox")
	m.refuse(nil)
	h.do("POST", h.path(id, mid)+"/resolve-media", nil, nil)
	if code, raw := serve(); code != 200 || raw != "from iCloud" {
		t.Fatalf("after it was fetched: %d %s", code, raw)
	}
	before := len(m.did())
	h.do("POST", h.path(id, mid)+"/resolve-media", nil, nil)
	if len(m.did()) != before {
		t.Fatal("fetched again although it is here")
	}
}

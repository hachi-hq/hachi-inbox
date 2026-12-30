package app_test

import (
	"context"
	"testing"

	"github.com/hachi-hq/hachi-inbox/bridged/internal/app"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/fakenet"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/logcode/logtest"
)

// The inbox's log names nobody: a chat, messages, a send, a removal and a restart, with people whose IDs look as each
// network's do, and nothing of them in any line once it has its codes (task #626).
func TestTheLogNamesNobody(t *testing.T) {
	for _, c := range []struct {
		network, login, chat string
		who                  fakenet.Participant
		secrets              []string
	}{
		{"imessage", "owner@example.com", "+15550101001", fakenet.Participant{ID: "+15550101001", Name: "Nina Number"}, []string{"5550101001", "owner"}},
		{"imessage by address", "mac", "nina@example.com", fakenet.Participant{ID: "nina@example.com", Name: "Nina Number"}, []string{"nina@", "nina=40"}},
		{"whatsapp", "15550101009", "15550101001@s.whatsapp.net", fakenet.Participant{ID: "15550101001", Name: "Nina Number"}, []string{"5550101001", "5550101009"}},
		{"whatsapp group", "15550101009", "15550101001-1609459200@g.us", fakenet.Participant{ID: "lid-240123456789012", Name: "Nina Number"}, []string{"5550101001", "5550101009", "240123456789012"}},
		{"messenger", "100012345678901", "7234567890123456", fakenet.Participant{ID: "100098765432109", Name: "Nina Number"}, []string{"100012345678901", "7234567890123456", "100098765432109"}},
		{"telegram", "54321", "user:98765", fakenet.Participant{ID: "98765", Name: "Nina Number"}, []string{"54321", "98765"}},
		{"twitter", "1234567890", "1234567890-9876543210", fakenet.Participant{ID: "9876543210", Name: "Nina Number"}, []string{"1234567890", "9876543210"}},
		{"linkedin", "ACoAABowneRownerOwner", "urn:li:msg_conversation:(urn:li:fsd_profile:ACoAABowneRownerOwner,2-MTIzNDU2Nzg5MDEyMzQ1Njc4OTA=)",
			fakenet.Participant{ID: "ACoAABninaNinanINa", Name: "Nina Number"}, []string{"ACoAABowneRownerOwner", "ACoAABninaNinanINa", "MTIzNDU2Nzg5MDEyMzQ1Njc4OTA"}},
	} {
		t.Run(c.network, func(t *testing.T) {
			dir := t.TempDir()
			log := logtest.New(t, []string{c.chat}, append(c.secrets, c.who.Name)...)
			with := func(o *app.Options) { o.Log = log }
			h := startWith(t, dir, with)
			h.signIn(c.login)
			if _, err := h.fn.CreateChat(context.Background(), c.login, c.chat, c.who.Name, false, []fakenet.Participant{c.who}); err != nil {
				t.Fatal(err)
			}
			h.incoming(c.chat, c.who.ID, "hello", 0)
			h.stop()
			h = startWith(t, dir, with)
			h.incoming(c.chat, c.who.ID, "hello again", 0)
			h.remove(c.login)
			h.stop()
			h = startWith(t, dir, with)
			h.counted()
			h.stop()
		})
	}
}

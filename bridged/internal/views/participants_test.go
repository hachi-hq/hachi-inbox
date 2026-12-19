package views

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/hachi-hq/hachi-inbox/bridged/internal/localmatrix"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/store"
)

// chatFromAllMembers is a chat's participants, title and picture made the way Chat made them before task #508: from
// every member of the room, cut to maxParticipants afterwards.
func chatFromAllMembers(t *testing.T, v *Views, r *store.Room, maxParticipants int) (Participants, string, *string) {
	t.Helper()
	self := v.Dir.Self(r.BridgeID, r.Receiver)
	members, total, err := v.Store.Members(context.Background(), r.ID, -1)
	if err != nil {
		t.Fatal(err)
	}
	var parts, others []Participant
	sawSelf := false
	for _, m := range members {
		p := v.participant(m, self)
		if p.IsSelf {
			if sawSelf {
				total--
				continue
			}
			sawSelf = true
		} else {
			others = append(others, p)
		}
		parts = append(parts, p)
	}
	hasMore := false
	if maxParticipants >= 0 && len(parts) > maxParticipants {
		parts, hasMore = parts[:maxParticipants], true
	}
	if parts == nil {
		parts = []Participant{}
	}
	title, img := r.Name, r.Avatar
	if title == "" || (img == "" && r.IsDM) {
		var names []string
		for _, p := range others {
			if p.FullName != "" {
				names = append(names, p.FullName)
			}
			if img == "" && r.IsDM && p.ImgURL != "" {
				img = p.ImgURL
			}
		}
		if title == "" && len(names) > 0 {
			if len(names) > 4 {
				names = names[:4]
			}
			title = strings.Join(names, ", ")
		}
	}
	var imgURL *string
	if img != "" {
		imgURL = &img
	}
	return Participants{Items: parts, HasMore: hasMore, Total: total}, title, imgURL
}

// Task #508 (audit inbox-5): a chat reads only the members it shows. Its participants, their total (the owner counted
// once, wherever in the room their two selves are), hasMore, its title and its picture are what they were when every
// member was read.
func TestChatParticipantsAsWhenAllMembersWereRead(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	v := &Views{Store: st, Dir: dir{}, Now: time.Now}
	me, ghost := string(localmatrix.Me), dir{}.Self("", "").RemoteUser

	type member struct{ id, membership, name string }
	others := func(from, n int) []member {
		out := make([]member, n)
		for i := range out {
			out[i] = member{id: fmt.Sprintf("@fakenet_u%d:hachi.local", from+i), membership: "join"}
			if (from+i)%3 == 0 {
				out[i].name = fmt.Sprintf("Nick %d", from+i)
			}
			if (from+i)%5 == 4 {
				out[i].membership = "invite"
			}
		}
		return out
	}
	// People 0 to 59 have a profile (every fourth no picture, every seventh no name); 60 and on have none.
	for i := 0; i < 60; i++ {
		name, avatar, phone := fmt.Sprintf("Person %d", i), fmt.Sprintf("mxc://hachi.local/p%d", i), fmt.Sprintf("+1555000%04d", i)
		if i%4 == 0 {
			avatar = ""
		}
		if i%7 == 0 {
			name = ""
		}
		if err := st.UpdatePerson(ctx, fmt.Sprintf("@fakenet_u%d:hachi.local", i), store.PersonUpdate{Name: &name, Avatar: &avatar, Phone: &phone}); err != nil {
			t.Fatal(err)
		}
	}
	owner, ownerGhost := member{me, "join", "Me"}, member{ghost, "join", "Me too"}
	join := func(lists ...[]member) []member {
		var out []member
		for _, l := range lists {
			out = append(out, l...)
		}
		return out
	}
	rooms := []struct {
		name    string
		room    store.Room
		members []member
	}{
		{"both selves among the first", store.Room{Name: "G1"}, join([]member{owner}, others(0, 3), []member{ownerGhost}, others(3, 30))},
		{"ghost past those shown", store.Room{Name: "G2"}, join([]member{owner}, others(0, 25), []member{ownerGhost}, others(25, 10))},
		{"both selves past those shown", store.Room{Name: "G3"}, join(others(0, 24), []member{owner}, others(24, 3), []member{ownerGhost}, others(27, 2))},
		{"ghost first, owner last", store.Room{Name: "G4"}, join([]member{ownerGhost}, others(0, 40), []member{owner})},
		{"ghost left", store.Room{Name: "G5"}, join([]member{owner}, others(0, 2), []member{{ghost, "leave", ""}}, others(2, 30))},
		{"owner left, ghost stays", store.Room{Name: "G6"}, join([]member{{me, "leave", ""}}, others(0, 30), []member{ownerGhost})},
		{"ghost only, past those shown", store.Room{Name: "G7"}, join(others(0, 30), []member{ownerGhost})},
		{"no owner", store.Room{Name: "G8"}, others(0, 40)},
		{"21 rows, 20 people", store.Room{Name: "G9"}, join([]member{owner}, others(0, 19), []member{ownerGhost})},
		{"22 rows, 21 people", store.Room{Name: "G10"}, join([]member{owner}, others(0, 20), []member{ownerGhost})},
		{"20 people", store.Room{Name: "G11"}, join([]member{owner}, others(0, 19))},
		{"members who left among them", store.Room{Name: "G12", Avatar: "mxc://hachi.local/g12"}, join([]member{owner, {"@fakenet_u50:hachi.local", "leave", "Gone"}}, others(0, 10), []member{{"@fakenet_u51:hachi.local", "ban", ""}}, others(10, 20))},
		{"no name, the named members last", store.Room{}, join([]member{owner}, others(70, 25), others(1, 6))},
		{"no name, few named", store.Room{}, join([]member{owner}, others(70, 30), []member{{"@fakenet_u2:hachi.local", "join", ""}})},
		{"one-to-one, no picture", store.Room{IsDM: true, Name: "Ann"}, join([]member{owner}, others(1, 1))},
		{"one-to-one, no name, no picture, the picture past those shown", store.Room{IsDM: true}, join([]member{owner}, others(70, 24), others(1, 1))},
		{"one-to-one with both", store.Room{IsDM: true, Name: "Bo", Avatar: "mxc://hachi.local/bo"}, join([]member{owner, ownerGhost}, others(2, 1))},
		{"nobody", store.Room{Name: "Empty"}, nil},
	}
	for i, c := range rooms {
		c.room.ID, c.room.BridgeID, c.room.Receiver = fmt.Sprintf("!p%d", i), "local-fakenet", "u"
		if _, err := st.CreateRoom(ctx, c.room); err != nil {
			t.Fatal(err)
		}
		for _, m := range c.members {
			if err := st.SetMember(ctx, c.room.ID, m.id, m.membership, m.name, ""); err != nil {
				t.Fatal(err)
			}
		}
		r, err := st.GetRoom(ctx, c.room.ID)
		if err != nil {
			t.Fatal(err)
		}
		for _, max := range []int{-1, 0, 1, 2, 19, 20, 21, 22, 100} {
			got, err := v.Chat(ctx, r, max, false)
			if err != nil {
				t.Fatal(err)
			}
			wantParts, wantTitle, wantImg := chatFromAllMembers(t, v, r, max)
			gotJSON, _ := json.Marshal(map[string]any{"participants": got.Participants, "title": got.Title, "imgURL": got.ImgURL})
			wantJSON, _ := json.Marshal(map[string]any{"participants": wantParts, "title": wantTitle, "imgURL": wantImg})
			if string(gotJSON) != string(wantJSON) {
				t.Errorf("%s, up to %d participants:\n got %s\nwant %s", c.name, max, gotJSON, wantJSON)
			}
		}
	}
	// What the cases are for, said once by hand so the reference above cannot hide a mistake both share.
	check := func(roomID string, max, items, total int, hasMore bool) {
		t.Helper()
		r, _ := st.GetRoom(ctx, roomID)
		c, err := v.Chat(ctx, r, max, false)
		if err != nil {
			t.Fatal(err)
		}
		if len(c.Participants.Items) != items || c.Participants.Total != total || c.Participants.HasMore != hasMore {
			t.Errorf("%s up to %d: %d items, total %d, hasMore %v; want %d, %d, %v", roomID, max, len(c.Participants.Items), c.Participants.Total, c.Participants.HasMore, items, total, hasMore)
		}
	}
	// G2: the owner, 25 others (5 of them invited, all counted) then the ghost and 10 more: 37 rows, 36 people.
	check("!p1", 20, 20, 36, true)
	// G9: 21 rows are 20 people: all of them fit a list's 20.
	check("!p8", 20, 20, 20, false)
	// G10: 22 rows are 21 people.
	check("!p9", 20, 20, 21, true)
	check("!p9", 21, 21, 21, false)
}

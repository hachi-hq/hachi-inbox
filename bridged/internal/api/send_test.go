package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/rs/zerolog"

	"github.com/hachi-hq/hachi-inbox/bridged/internal/app"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/bridges"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/fakenet"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/store"
)

type obj = map[string]any

// The answers of the send routes, as the connector reads them: 200 taken, 403 with the reason, 504 not known.
func TestSendRoutes(t *testing.T) {
	ctx := context.Background()
	fn := fakenet.New()
	a, err := app.New(app.Options{DataDir: t.TempDir(), Listen: "127.0.0.1:0", Token: "t", Version: "test", Networks: []bridges.Network{fakenet.Network(fn)}, Log: zerolog.Nop()})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if err = a.StartBridges(ctx); err != nil {
		t.Fatal(err)
	}
	if err = fn.LogIn(ctx, "me", "Me"); err != nil {
		t.Fatal(err)
	}
	if _, err = fn.CreateChat(ctx, "me", "c1", "Alice", false, []fakenet.Participant{{ID: "alice", Name: "Alice"}}); err != nil {
		t.Fatal(err)
	}
	h := a.Handler()
	rooms, _, _ := a.Store.ListRooms(ctx, store.RoomQuery{Limit: 1})
	base := "/v1/chats/" + url.PathEscape(rooms[0].ID)
	call := func(method, path string, body obj, key string) (int, obj) {
		raw, _ := json.Marshal(body)
		r := httptest.NewRequest(method, base+path, bytes.NewReader(raw))
		r.Header.Set("Authorization", "Bearer t")
		if key != "" {
			r.Header.Set("Idempotency-Key", key)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		out := obj{}
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out
	}
	status, sent := call("POST", "/messages", obj{"text": "hi"}, "k1")
	if status != http.StatusOK {
		t.Fatalf("send: %d %v", status, sent)
	}
	message := "/messages/" + url.PathEscape(sent["pendingMessageID"].(string))
	if status, m := call("GET", message, nil, ""); status != http.StatusOK || m["sendStatus"].(obj)["status"] != "SUCCESS" {
		t.Fatalf("the answer came before the network's: %v", m)
	}
	if status, refused := call("POST", "/messages", obj{"text": fakenet.FailText}, "k2"); status != http.StatusForbidden || refused["code"] != "NOT_SENT" || refused["message"] != "fakenet refused the message" {
		t.Fatalf("refused: %d %v", status, refused)
	}
	failed, _ := a.Store.OutboxByKey(ctx, rooms[0].ID, "k2")
	// One an older image shows although the network refused it.
	if err = a.Store.AddReaction(ctx, store.Reaction{EventID: "$old", RoomID: rooms[0].ID, TargetID: sent["pendingMessageID"].(string), Sender: "@me:hachi.local", Key: "👻", TSMS: 1}); err != nil {
		t.Fatal(err)
	}
	reaction := obj{"reactionKey": "👍"}
	for _, c := range []struct {
		name, method, path, key string
		body                    obj
		line                    string
		status                  int
		code                    any
	}{
		{"the same key, other words", "POST", "/messages", "k1", obj{"text": "ho"}, "", http.StatusConflict, "CONFLICT"},
		{"retry of a refused one", "POST", "/messages/" + url.PathEscape(failed.EventID) + "/retry", "", obj{}, "", http.StatusForbidden, "NOT_SENT"},
		{"retry of one that is there", "POST", message + "/retry", "", obj{}, "", http.StatusOK, nil},
		{"retry of nothing", "POST", "/messages/nope/retry", "", obj{}, "", http.StatusNotFound, "NOT_FOUND"},
		{"reaction", "POST", message + "/reactions", "", reaction, "", http.StatusOK, nil},
		{"reaction taken back", "DELETE", message + "/reactions/" + url.PathEscape("👍"), "", nil, "", http.StatusOK, nil},
		{"reaction the network never had, taken back", "DELETE", message + "/reactions/" + url.PathEscape("👻"), "", nil, "", http.StatusOK, nil},
		{"it is gone", "DELETE", message + "/reactions/" + url.PathEscape("👻"), "", nil, "", http.StatusNotFound, "NOT_FOUND"},
		{"draft", "PATCH", "", "", obj{"draft": nil}, "", http.StatusNotFound, "NOT_FOUND"},
		{"no line", "POST", "/messages", "k3", obj{"text": "later"}, "TRANSIENT_DISCONNECT", http.StatusGatewayTimeout, "UNKNOWN_OUTCOME"},
		{"reaction, no line", "POST", message + "/reactions", "", reaction, "", http.StatusForbidden, "NOT_CONNECTED"},
	} {
		if c.line != "" {
			if err = fn.Disconnect("me", c.line, ""); err != nil {
				t.Fatal(err)
			}
			for a.Store.GetAccountState(ctx, rooms[0].BridgeID, "me").State != c.line { // it is saved a moment later
				time.Sleep(time.Millisecond)
			}
		}
		if status, got := call(c.method, c.path, c.body, c.key); status != c.status || got["code"] != c.code {
			t.Fatalf("%s: %d %v", c.name, status, got)
		}
	}
	if log := fn.Sent(); len(log.Messages) != 1 || len(log.Reactions) != 2 {
		t.Fatalf("the network got %+v", log)
	}
}

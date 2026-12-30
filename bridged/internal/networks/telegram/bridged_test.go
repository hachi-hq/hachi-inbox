package telegram_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/rs/zerolog"

	"github.com/hachi-hq/hachi-inbox/bridged/internal/app"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/bridges"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/networks/telegram"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/testlog"
)

const token = "test-token-0123456789"

func call(t *testing.T, method, url, body string, out any) int {
	t.Helper()
	req, _ := http.NewRequest(method, url, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if out != nil {
		_ = json.NewDecoder(res.Body).Decode(out)
	}
	return res.StatusCode
}

// The real connector starts inside hachi-bridged (its store, its commands) and a phone-number login
// starts at the number, before anything goes to Telegram.
func TestTelegramStartsInBridged(t *testing.T) {
	t.Setenv("HACHI_TELEGRAM_API_HASH", "0123456789abcdef0123456789abcdef")
	n := telegram.Network()
	a, err := app.New(app.Options{DataDir: t.TempDir(), Listen: "127.0.0.1:0", Token: token, Networks: []bridges.Network{n},
		Log: testlog.New(t, zerolog.WarnLevel)})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if err = a.StartBridges(context.Background()); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(a.Handler())
	defer srv.Close()
	var br struct {
		Items []struct{ ID, Type, Network, Status string }
	}
	call(t, "GET", srv.URL+"/v1/bridges", "", &br)
	if len(br.Items) != 1 || br.Items[0].ID != "local-telegram" || br.Items[0].Status != "available" {
		t.Fatalf("bridges: %+v", br)
	}
	var sess struct {
		LoginSessionID string
		Status         string
		CurrentStep    struct {
			Type, StepID string
			Fields       []struct{ ID, Type string }
		}
	}
	if st := call(t, "POST", srv.URL+"/v1/bridges/local-telegram/login-sessions", `{"flowID":"phone"}`, &sess); st != http.StatusOK {
		t.Fatalf("create: %d %+v", st, sess)
	}
	if sess.CurrentStep.StepID != "fi.mau.telegram.login.phone_number" || len(sess.CurrentStep.Fields) != 1 || sess.CurrentStep.Fields[0].Type != "phone_number" {
		t.Fatalf("first step: %+v", sess)
	}
	call(t, "DELETE", srv.URL+"/v1/bridges/local-telegram/login-sessions/"+sess.LoginSessionID, "", nil)
}

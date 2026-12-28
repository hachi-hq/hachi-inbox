// Package api serves the subset of the Beeper Desktop API the HACHI connector calls, with
// Beeper's JSON shapes (vendor/beeper-client-api-spec.json; fake-beeper/ is the reference
// behaviour), on top of the store, the bridges, the login manager, the sender and the ws hub.
package api

import (
	"context"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/rs/zerolog"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/status"

	"github.com/hachi-hq/hachi-inbox/bridged/internal/accounts"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/bridges"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/egress"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/ids"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/localmatrix"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/login"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/mediacache"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/send"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/store"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/views"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/ws"
)

const AppName = "hachi-bridged"

// MaxUpload is the upload cap (HACHI attachments are at most 25 MiB).
const MaxUpload = 25 << 20

// MaxMedia is the largest media of a network that is shown (more than can be sent).
const MaxMedia = 100 << 20

type API struct {
	Token   string
	Version string
	// BaseURL is what /v1/info reports (http://127.0.0.1:23375).
	BaseURL string
	Store   *store.Store
	Views   *views.Views
	Bridges []*bridges.Bridge
	Logins  *login.Manager
	Sender  *send.Sender
	Hub     *ws.Hub
	Log     zerolog.Logger
	// Media is the media cache: networks' media by reference, fetched when shown (nil: none).
	Media *mediacache.Cache
	// Egress moves the inbox's proxied networks to a backup address (nil: it has none).
	Egress *egress.Forwarder
	// Extra routes (test control) mounted behind the same auth.
	Extra func(mux *http.ServeMux)

	ready func() bool
	// fetchFailed: message ID -> when the network last refused its media (resolveMedia; "reel:"+ID: reelStream).
	fetchFailed sync.Map
	// reelLinks: message ID -> its reel's link (*reelLink) while it works (reelStream).
	reelLinks sync.Map
}

// SetReady sets how /v1/info decides `ready`.
func (a *API) SetReady(fn func() bool) { a.ready = fn }

// Ready reports whether every login finished its first sync.
func (a *API) Ready() bool {
	if a.ready == nil {
		return accounts.Ready(context.Background(), a.Store, a.Bridges, time.Now())
	}
	return a.ready()
}

// Bridge finds a bridge by its ID.
func (a *API) Bridge(id string) *bridges.Bridge {
	for _, b := range a.Bridges {
		if b.Net.BridgeID == id {
			return b
		}
	}
	return nil
}

func (a *API) bridgeIDs() []string {
	out := make([]string, len(a.Bridges))
	for i, b := range a.Bridges {
		out[i] = b.Net.BridgeID
	}
	return out
}

// HTTPError is an error answer: Beeper's {message, code}.
type HTTPError struct {
	Status  int
	Code    string
	Message string
}

func (e *HTTPError) Error() string { return e.Message }

func bad(msg string) *HTTPError { return &HTTPError{http.StatusBadRequest, "VALIDATION_ERROR", msg} }
func notSupported(msg string) *HTTPError {
	return &HTTPError{http.StatusUnprocessableEntity, "NOT_SUPPORTED", msg}
}
func notFound(what string) *HTTPError {
	return &HTTPError{http.StatusNotFound, "NOT_FOUND", what + " not found"}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (a *API) writeError(w http.ResponseWriter, r *http.Request, err error) {
	var he *HTTPError
	var le *login.Error
	var no *send.Refused
	switch {
	case errors.As(err, &no):
		writeJSON(w, http.StatusForbidden, map[string]string{"message": no.Message, "code": no.Code()})
	case errors.Is(err, send.ErrUnknown):
		writeJSON(w, http.StatusGatewayTimeout, map[string]string{"message": err.Error(), "code": store.ReasonUnknownOutcome})
	case errors.Is(err, send.ErrConflict):
		writeJSON(w, http.StatusConflict, map[string]string{"message": err.Error(), "code": "CONFLICT"})
	case errors.As(err, &he):
		writeJSON(w, he.Status, map[string]string{"message": he.Message, "code": he.Code})
	case errors.As(err, &le):
		writeJSON(w, le.Status, map[string]string{"message": le.Message, "code": le.Code})
	default:
		a.Log.Err(err).Str("method", r.Method).Str("path", r.URL.Path).Msg("Request failed")
		writeJSON(w, http.StatusInternalServerError, map[string]string{"message": "Internal error", "code": "INTERNAL_ERROR"})
	}
}

type handler func(w http.ResponseWriter, r *http.Request) error

func (a *API) wrap(h handler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if err := h(w, r); err != nil {
			a.writeError(w, r, err)
		}
	}
}

// Handler is the whole API with auth.
func (a *API) Handler() http.Handler {
	mux := http.NewServeMux()
	route := func(pattern string, h handler) { mux.HandleFunc(pattern, a.wrap(h)) }
	route("GET /v1/info", a.info)
	route("GET /v1/accounts", a.listAccounts)
	route("GET /v1/accounts/{accountID}", a.getAccount)
	route("GET /v1/chats", a.listChats)
	route("POST /v1/chats", a.newChat)
	route("GET /v1/chats/search", a.searchChats)
	route("GET /v1/chats/{chatID}", a.getChat)
	route("GET /v1/chats/{chatID}/messages", a.listMessages)
	route("POST /v1/chats/{chatID}/messages", a.sendMessage)
	route("GET /v1/chats/{chatID}/messages/{messageID}", a.getMessage)
	route("PUT /v1/chats/{chatID}/messages/{messageID}", a.editMessage)
	route("DELETE /v1/chats/{chatID}/messages/{messageID}", a.unsendMessage)
	route("POST /v1/chats/{chatID}/messages/{messageID}/retry", a.retryMessage)
	route("POST /v1/chats/{chatID}/messages/{messageID}/reactions", a.addReaction)
	route("POST /v1/chats/{chatID}/messages/{messageID}/resolve-media", a.resolveMedia)
	route("POST /v1/chats/{chatID}/messages/{messageID}/reel-stream", a.reelStream)
	route("DELETE /v1/chats/{chatID}/messages/{messageID}/reactions/{reactionKey}", a.removeReaction)
	route("POST /v1/chats/{chatID}/read", a.markRead)
	route("POST /v1/chats/{chatID}/unread", a.markUnread)
	route("POST /v1/chats/{chatID}/archive", a.archive)
	route("POST /v1/chats/{chatID}/pin", a.pin)
	route("POST /v1/assets/upload", a.upload)
	route("GET /v1/assets/serve", a.serveAsset)
	route("GET /v1/messages/search", a.searchMessages)
	route("GET /v1/bridges", a.listBridges)
	route("GET /v1/bridges/{bridgeID}", a.getBridge)
	route("GET /v1/bridges/{bridgeID}/login-flows", a.loginFlows)
	route("POST /v1/bridges/{bridgeID}/login-sessions", a.createLoginSession)
	route("GET /v1/bridges/{bridgeID}/login-sessions/{sessionID}", a.getLoginSession)
	route("DELETE /v1/bridges/{bridgeID}/login-sessions/{sessionID}", a.cancelLoginSession)
	route("POST /v1/bridges/{bridgeID}/login-sessions/{sessionID}/steps/{stepID}", a.submitStep)
	route("GET /v1/bridges/{bridgeID}/logins/{loginID}", a.getBridgeLogin)
	route("POST /v1/bridges/{bridgeID}/logins/{loginID}/remove", a.removeBridgeLogin)
	route("POST /v1/bridges/{bridgeID}/logins/{loginID}/pause", a.pauseLogin)
	route("POST /v1/bridges/{bridgeID}/logins/{loginID}/resume", a.resumeLogin)
	mux.Handle("GET /v1/ws", a.Hub)
	a.debugRoutes(mux)
	route("/", func(w http.ResponseWriter, r *http.Request) error { return notFound("Route") })
	if a.Extra != nil {
		a.Extra(mux)
	}
	return a.auth(mux)
}

func (a *API) auth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Hachi-Bridged-Version", a.Version)
		if r.URL.Path == "/v1/info" && r.Method == http.MethodGet {
			next.ServeHTTP(w, r)
			return
		}
		token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok || a.Token == "" || subtle.ConstantTimeCompare([]byte(strings.TrimSpace(token)), []byte(a.Token)) != 1 {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"message": "Access token is missing or invalid", "code": "UNAUTHORIZED"})
			return
		}
		next.ServeHTTP(w, r)
	})
}

// readJSON decodes a JSON object body (empty is {}), refusing unknown fields.
func readJSON(r *http.Request, v any, allowed ...string) error {
	body, err := readBody(r, 2<<20)
	if err != nil {
		return err
	}
	return decodeJSON(body, v, allowed...)
}

// readBody reads a request body of at most limit bytes.
func readBody(r *http.Request, limit int64) ([]byte, error) {
	body, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
	if err != nil {
		return nil, bad("Body could not be read")
	}
	if int64(len(body)) > limit {
		return nil, &HTTPError{http.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE", "Body too large"}
	}
	return body, nil
}

// decodeJSON is readJSON's decoding: a JSON object (empty: {}) with only the allowed keys (nil: any).
func decodeJSON(body []byte, v any, allowed ...string) error {
	var err error
	if strings.TrimSpace(string(body)) == "" {
		body = []byte("{}")
	}
	var generic map[string]json.RawMessage
	if err = json.Unmarshal(body, &generic); err != nil {
		return bad("Body must be a JSON object")
	}
	if allowed != nil {
		for k := range generic {
			if !contains(allowed, k) {
				return bad("Unknown field " + k)
			}
		}
	}
	if err = json.Unmarshal(body, v); err != nil {
		return bad("Invalid body: " + err.Error())
	}
	return nil
}

func contains(ss []string, v string) bool {
	for _, s := range ss {
		if s == v {
			return true
		}
	}
	return false
}

// ---- query helpers (same validation as fake-beeper) ----

func qInt(r *http.Request, key string, def, lo, hi int) (int, error) {
	raw := r.URL.Query().Get(key)
	if raw == "" {
		return def, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil {
		return 0, bad(key + " must be an integer")
	}
	if n < lo || n > hi {
		return 0, bad(key + " must be between " + strconv.Itoa(lo) + " and " + strconv.Itoa(hi))
	}
	return n, nil
}

func qBool(r *http.Request, key string) (*bool, error) {
	switch r.URL.Query().Get(key) {
	case "":
		return nil, nil
	case "true":
		t := true
		return &t, nil
	case "false":
		f := false
		return &f, nil
	}
	return nil, bad(key + " must be true or false")
}

func qEnum(r *http.Request, key string, values ...string) (string, error) {
	raw := r.URL.Query().Get(key)
	if raw == "" || contains(values, raw) {
		return raw, nil
	}
	return "", bad(key + " must be one of " + strings.Join(values, ", "))
}

func qDate(r *http.Request, key string) (int64, error) {
	raw := r.URL.Query().Get(key)
	if raw == "" {
		return 0, nil
	}
	t, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return 0, bad(key + " must be an ISO 8601 date-time")
	}
	return t.UnixMilli(), nil
}

func qList(r *http.Request, key string) []string {
	q := r.URL.Query()
	vals := append(append([]string{}, q[key]...), q[key+"[]"]...)
	var out []string
	for _, v := range vals {
		if v != "" {
			out = append(out, v)
		}
	}
	return out
}

func qAfter(r *http.Request) (bool, error) {
	d, err := qEnum(r, "direction", "before", "after")
	return d == "after", err
}

// Cursors are opaque base64url JSON, like fake-beeper's: {k: kind, ...}.
func encCursor(v map[string]any) string {
	raw, _ := json.Marshal(v)
	return base64.RawURLEncoding.EncodeToString(raw)
}

func decCursor(r *http.Request, kind string) (map[string]any, error) {
	raw := r.URL.Query().Get("cursor")
	if raw == "" {
		return nil, nil
	}
	data, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(raw, "="))
	var v map[string]any
	if err == nil {
		err = json.Unmarshal(data, &v)
	}
	if err != nil || v["k"] != kind {
		return nil, bad("Invalid cursor")
	}
	return v, nil
}

func cursorTime(v map[string]any) (*store.Cursor, error) {
	if v == nil {
		return nil, nil
	}
	t, ok1 := v["t"].(float64)
	id, ok2 := v["id"].(string)
	if !ok1 || !ok2 {
		return nil, bad("Invalid cursor")
	}
	return &store.Cursor{T: int64(t), ID: id}, nil
}

// ---- info ----

func (a *API) info(w http.ResponseWriter, r *http.Request) error {
	base := a.BaseURL
	port := 0
	if i := strings.LastIndex(base, ":"); i >= 0 {
		port, _ = strconv.Atoi(base[i+1:])
	}
	info := map[string]any{
		"app":      map[string]any{"name": AppName, "version": a.Version, "bundle_id": "im.hachi.bridged"},
		"platform": map[string]any{"os": runtime.GOOS, "arch": runtime.GOARCH},
		"server":   map[string]any{"status": "running", "base_url": base, "port": port, "hostname": "127.0.0.1", "remote_access": false, "mcp_enabled": false},
		// oauth, spec and mcp are required by the spec but we serve none of them: the URLs are
		// Beeper's, and answer 404 here. Only ws_events is used.
		"endpoints": map[string]any{
			"oauth": map[string]any{
				"authorization_endpoint": base + "/oauth/authorize",
				"token_endpoint":         base + "/oauth/token",
				"introspection_endpoint": base + "/oauth/introspect",
				"userinfo_endpoint":      base + "/oauth/userinfo",
				"revocation_endpoint":    base + "/oauth/revoke",
				"registration_endpoint":  base + "/oauth/register",
			},
			"spec":      base + "/v1/spec",
			"mcp":       base + "/v0/mcp",
			"ws_events": strings.Replace(base, "http", "ws", 1) + "/v1/ws",
		},
		"ready": a.Ready(),
	}
	if a.Egress != nil {
		info["egress"] = a.Egress.Status()
	}
	writeJSON(w, http.StatusOK, info)
	return nil
}

// AppState is what app.state.updated says: Beeper's "ready", or "needs-first-sync" until every
// login finished its first sync.
func (a *API) AppState(context.Context) string {
	if a.Ready() {
		return "ready"
	}
	return "needs-first-sync"
}

// ---- accounts ----

// Self is the owner of a login, for views.Directory.
func (a *API) Self(bridgeID, loginID string) views.Self {
	b := a.Bridge(bridgeID)
	if b == nil {
		return views.Self{ID: string(localmatrix.Me)}
	}
	ul := b.Login(loginID)
	if ul == nil {
		return views.Self{ID: string(localmatrix.Me)}
	}
	return selfOf(b, ul)
}

func selfOf(b *bridges.Bridge, ul *bridgev2.UserLogin) views.Self {
	p := ul.RemoteProfile
	s := views.Self{ID: string(localmatrix.Me), Name: p.Name, Avatar: string(p.Avatar), Phone: p.Phone, Email: p.Email, Username: p.Username,
		RemoteUser: b.RemoteUser(ul)}
	if s.RemoteUser != "" {
		s.ID = s.RemoteUser
	}
	if s.Name == "" {
		s.Name = ul.RemoteName
	}
	return s
}

// Network is the chat network name of a bridge, for views.Directory.
func (a *API) Network(bridgeID string) string {
	if b := a.Bridge(bridgeID); b != nil {
		return b.Net.ChatNetwork
	}
	return ""
}

type accountUser struct {
	ID          string `json:"id"`
	Username    string `json:"username,omitempty"`
	PhoneNumber string `json:"phoneNumber,omitempty"`
	Email       string `json:"email,omitempty"`
	FullName    string `json:"fullName,omitempty"`
	ImgURL      string `json:"imgURL,omitempty"`
	IsSelf      bool   `json:"isSelf"`
}

type accountBridge struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Provider string `json:"provider"`
}

type Account struct {
	AccountID  string        `json:"accountID"`
	LoginID    string        `json:"loginID"`
	Bridge     accountBridge `json:"bridge"`
	Network    string        `json:"network"`
	User       accountUser   `json:"user"`
	Status     string        `json:"status"`
	StatusText string        `json:"statusText,omitempty"`
}

// Account renders a login as a Beeper Account.
func (a *API) Account(b *bridges.Bridge, ul *bridgev2.UserLogin) any { return a.account(b, ul) }

func (a *API) account(b *bridges.Bridge, ul *bridgev2.UserLogin) Account {
	self := selfOf(b, ul)
	st := a.Store.GetAccountState(context.Background(), b.Net.BridgeID, string(ul.ID))
	stat, text := accounts.StatusOn(st, b.Net)
	if a.IsPaused(context.Background(), b.Net.BridgeID, string(ul.ID)) {
		stat, text = "paused", PausedStatusText
	}
	return Account{
		AccountID: b.AccountID(string(ul.ID)),
		LoginID:   string(ul.ID),
		Bridge:    accountBridge{ID: b.Net.BridgeID, Type: b.Net.Type, Provider: ids.Provider},
		Network:   b.Net.ChatNetwork,
		User: accountUser{ID: self.ID, Username: self.Username, PhoneNumber: self.Phone, Email: self.Email, FullName: self.Name,
			ImgURL: self.Avatar, IsSelf: true},
		Status:     stat,
		StatusText: text,
	}
}

func (a *API) allAccounts(ctx context.Context) []Account {
	out := []Account{}
	for _, b := range a.Bridges {
		logins := b.Logins(ctx)
		sort.Slice(logins, func(i, j int) bool { return logins[i].ID < logins[j].ID })
		for _, ul := range logins {
			out = append(out, a.account(b, ul))
		}
	}
	return out
}

func (a *API) listAccounts(w http.ResponseWriter, r *http.Request) error {
	writeJSON(w, http.StatusOK, a.allAccounts(r.Context()))
	return nil
}

func (a *API) loginOf(accountID string) (*bridges.Bridge, *bridgev2.UserLogin) {
	bridgeID, loginID, ok := ids.SplitAccount(accountID, a.bridgeIDs())
	if !ok {
		return nil, nil
	}
	b := a.Bridge(bridgeID)
	ul := b.Login(loginID)
	if ul == nil {
		return nil, nil
	}
	return b, ul
}

func (a *API) getAccount(w http.ResponseWriter, r *http.Request) error {
	b, ul := a.loginOf(r.PathValue("accountID"))
	if ul == nil {
		return notFound("Account")
	}
	writeJSON(w, http.StatusOK, a.account(b, ul))
	return nil
}

// ---- bridges and logins ----

func (a *API) bridgeJSON(ctx context.Context, b *bridges.Bridge) map[string]any {
	accs := []Account{}
	for _, ul := range b.Logins(ctx) {
		accs = append(accs, a.account(b, ul))
	}
	sort.Slice(accs, func(i, j int) bool { return accs[i].AccountID < accs[j].AccountID })
	st := "available"
	if len(accs) > 0 {
		st = "connected"
	}
	return map[string]any{
		"id": b.Net.BridgeID, "type": b.Net.Type, "provider": ids.Provider, "displayName": b.Net.DisplayName, "network": b.Net.ChatNetwork,
		"activeAccountCount": len(accs), "supportsMultipleAccounts": true, "status": st, "accounts": accs,
	}
}

func (a *API) listBridges(w http.ResponseWriter, r *http.Request) error {
	items := []map[string]any{}
	for _, b := range a.Bridges {
		items = append(items, a.bridgeJSON(r.Context(), b))
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
	return nil
}

func (a *API) pathBridge(r *http.Request) (*bridges.Bridge, error) {
	b := a.Bridge(r.PathValue("bridgeID"))
	if b == nil {
		return nil, notFound("Bridge")
	}
	return b, nil
}

func (a *API) getBridge(w http.ResponseWriter, r *http.Request) error {
	b, err := a.pathBridge(r)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, a.bridgeJSON(r.Context(), b))
	return nil
}

func (a *API) loginFlows(w http.ResponseWriter, r *http.Request) error {
	b, err := a.pathBridge(r)
	if err != nil {
		return err
	}
	items := []map[string]any{}
	for _, f := range b.Connector.GetLoginFlows() {
		item := map[string]any{"id": f.ID, "name": f.Name}
		if f.Description != "" {
			item["description"] = f.Description
		}
		items = append(items, item)
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
	return nil
}

func (a *API) createLoginSession(w http.ResponseWriter, r *http.Request) error {
	b, err := a.pathBridge(r)
	if err != nil {
		return err
	}
	var body struct {
		FlowID    *string `json:"flowID"`
		AccountID *string `json:"accountID"`
		LoginID   *string `json:"loginID"`
		// Not in Beeper's API: the caller's app can run the sign-in's requests to the network (login/clienthttp.go).
		ClientHTTP bool `json:"clientHTTP"`
	}
	if err = readJSON(r, &body, "flowID", "accountID", "loginID", "clientHTTP"); err != nil {
		return err
	}
	val := func(name string, p *string) (string, error) {
		if p == nil {
			return "", nil
		}
		if *p == "" {
			return "", bad(name + " must be a non-empty string")
		}
		return *p, nil
	}
	flow, err := val("flowID", body.FlowID)
	if err != nil {
		return err
	}
	acc, err := val("accountID", body.AccountID)
	if err != nil {
		return err
	}
	lid, err := val("loginID", body.LoginID)
	if err != nil {
		return err
	}
	s, err := a.Logins.Create(r.Context(), b, flow, acc, lid, body.ClientHTTP)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, s.View())
	return nil
}

func (a *API) session(r *http.Request) (*login.Session, error) {
	s := a.Logins.Get(r.PathValue("bridgeID"), r.PathValue("sessionID"))
	if s == nil {
		return nil, notFound("Login session")
	}
	return s, nil
}

func (a *API) getLoginSession(w http.ResponseWriter, r *http.Request) error {
	s, err := a.session(r)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, s.View())
	return nil
}

func (a *API) cancelLoginSession(w http.ResponseWriter, r *http.Request) error {
	s, err := a.session(r)
	if err != nil {
		return err
	}
	s.Cancel()
	writeJSON(w, http.StatusOK, map[string]any{"bridgeID": s.Bridge.Net.BridgeID, "loginSessionID": s.ID, "status": "cancelled"})
	return nil
}

func (a *API) submitStep(w http.ResponseWriter, r *http.Request) error {
	s, err := a.session(r)
	if err != nil {
		return err
	}
	raw, err := readBody(r, login.MaxClientHTTPBody*4/3+64<<10)
	if err != nil {
		return err
	}
	var kind struct {
		Type string `json:"type"`
	}
	_ = json.Unmarshal(raw, &kind)
	if kind.Type == "http_response" {
		return a.submitHTTPResponse(w, r, s, raw)
	}
	if len(raw) > 2<<20 {
		return &HTTPError{http.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE", "Body too large"}
	}
	var body struct {
		Type   string            `json:"type"`
		Fields map[string]string `json:"fields"`
	}
	if err = decodeJSON(raw, &body, "type", "fields", "lastURL", "source"); err != nil {
		return err
	}
	if body.Type == "" {
		return bad("type is required")
	}
	if err = s.Submit(r.Context(), r.PathValue("stepID"), body.Type, body.Fields); err != nil {
		return err
	}
	if a.Logins.Get(s.Bridge.Net.BridgeID, s.ID) == nil {
		return notFound("Login session")
	}
	writeJSON(w, http.StatusOK, s.View())
	return nil
}

// submitHTTPResponse is the app's answer to an http_request step (login/clienthttp.go):
// {type: http_response, status, url, headers: [[name, value]...], bodyBase64} or {type: http_response, failed: true, message}.
func (a *API) submitHTTPResponse(w http.ResponseWriter, r *http.Request, s *login.Session, raw []byte) error {
	var body struct {
		Type       string      `json:"type"`
		Status     int         `json:"status"`
		URL        string      `json:"url"`
		Headers    [][2]string `json:"headers"`
		BodyBase64 string      `json:"bodyBase64"`
		Failed     bool        `json:"failed"`
		Message    string      `json:"message"`
		Code       string      `json:"code"`
	}
	if err := decodeJSON(raw, &body, "type", "status", "url", "headers", "bodyBase64", "failed", "message", "code"); err != nil {
		return err
	}
	ans := &login.HTTPAnswer{Status: body.Status, URL: body.URL, Headers: body.Headers, Failed: body.Failed, Message: body.Message}
	if ans.Failed && ans.Message == "" {
		ans.Message = body.Code
	}
	if !ans.Failed && body.BodyBase64 != "" {
		b, err := base64.StdEncoding.DecodeString(body.BodyBase64)
		if err != nil {
			return bad("bodyBase64 is not base64")
		}
		ans.Body = b
	}
	if err := s.SubmitHTTP(r.Context(), r.PathValue("stepID"), ans); err != nil {
		return err
	}
	if a.Logins.Get(s.Bridge.Net.BridgeID, s.ID) == nil {
		return notFound("Login session")
	}
	writeJSON(w, http.StatusOK, s.View())
	return nil
}

func (a *API) getBridgeLogin(w http.ResponseWriter, r *http.Request) error {
	b, err := a.pathBridge(r)
	if err != nil {
		return err
	}
	ul := b.Login(r.PathValue("loginID"))
	if ul == nil {
		return notFound("Bridge login")
	}
	acc := a.account(b, ul)
	st := a.Store.GetAccountState(r.Context(), b.Net.BridgeID, string(ul.ID))
	writeJSON(w, http.StatusOK, map[string]any{
		"loginID": string(ul.ID), "bridgeID": b.Net.BridgeID, "accountIDs": []string{acc.AccountID}, "user": acc.User,
		"status": accounts.BridgeLoginStatus(st), "removeScopes": []string{"current-device"},
	})
	return nil
}

func (a *API) removeBridgeLogin(w http.ResponseWriter, r *http.Request) error {
	b, err := a.pathBridge(r)
	if err != nil {
		return err
	}
	ul := b.Login(r.PathValue("loginID"))
	if ul == nil {
		return notFound("Bridge login")
	}
	var body struct {
		Scope string `json:"scope"`
	}
	if err = readJSON(r, &body, "scope"); err != nil {
		return err
	}
	if body.Scope != "current-device" {
		return bad("scope must be one of current-device")
	}
	accountID := b.AccountID(string(ul.ID))
	// Logs out on the network too, then deletes the login and its chats (CleanupOnLogout).
	ul.Delete(r.Context(), status.BridgeState{StateEvent: status.StateLoggedOut, Reason: "LOGOUT"}, bridgev2.DeleteOpts{LogoutRemote: true, BlockingCleanup: true})
	_ = a.Store.DeleteAccountState(r.Context(), b.Net.BridgeID, string(ul.ID))
	// Its media in the cache go too (the app's logged-out hook does it as well, without waiting): once this
	// answers, nothing of the account is served.
	a.ForgetMedia(r.Context(), b)
	writeJSON(w, http.StatusOK, map[string]any{"bridgeID": b.Net.BridgeID, "loginID": string(ul.ID), "affectedAccountIDs": []string{accountID},
		"status": "removed", "scope": body.Scope})
	return nil
}

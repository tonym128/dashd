package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/tonym128/dashd/internal/store"
)

func TestAdminConsoleOpenServer(t *testing.T) {
	srv, _ := newTestServer(t)
	h := srv.Handler()
	call := func(method, path, body, remote string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.RemoteAddr = remote
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	// An open server administers only from this machine.
	if rec := call(http.MethodGet, "/api/admin/overview", "", "192.0.2.1:5"); rec.Code != http.StatusForbidden {
		t.Errorf("remote overview: %d", rec.Code)
	}
	rec := call(http.MethodGet, "/api/admin/overview", "", "127.0.0.1:5")
	var d adminOverview
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &d) != nil || d.You.Method != "open" || d.Server.Schema < 17 {
		t.Fatalf("local overview: %d %s", rec.Code, rec.Body)
	}
	if page := call(http.MethodGet, "/?range=7d", "", "127.0.0.1:5").Body.String(); !strings.Contains(page, `id="tab-admin"`) {
		t.Error("no Admin tab on loopback")
	}
	if page := call(http.MethodGet, "/?range=7d", "", "192.0.2.1:5").Body.String(); strings.Contains(page, `id="tab-admin"`) {
		t.Error("Admin tab for a remote viewer of an open server")
	}
	if rec := call(http.MethodGet, "/api/me", "", "127.0.0.1:5"); !strings.Contains(rec.Body.String(), `"role":"admin"`) {
		t.Errorf("me: %s", rec.Body)
	}

	local := func(path, body string) *httptest.ResponseRecorder {
		return call(http.MethodPost, path, body, "127.0.0.1:5")
	}
	// A read token first would lock the operator out of the dashboard.
	if rec := local("/api/admin/tokens", `{"action":"create","role":"read"}`); rec.Code != http.StatusConflict {
		t.Errorf("read before admin: %d %s", rec.Code, rec.Body)
	}
	rec = local("/api/admin/tokens", `{"action":"create","role":"admin","label":"ops"}`)
	var created struct {
		Token  store.Token `json:"token"`
		Secret string      `json:"secret"`
	}
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &created) != nil || !strings.HasPrefix(created.Secret, "dashd_") {
		t.Fatalf("admin token: %d %s", rec.Code, rec.Body)
	}
	if rec := local("/api/admin/tokens", `{"action":"create","role":"read","developer":"alice"}`); rec.Code != http.StatusOK {
		t.Errorf("read after admin: %d %s", rec.Code, rec.Body)
	}
	// The only admin token cannot be revoked; with a second it can.
	if rec := local("/api/admin/tokens", `{"action":"revoke","id":"`+created.Token.ID+`"}`); rec.Code != http.StatusConflict {
		t.Errorf("revoke last admin: %d", rec.Code)
	}
	local("/api/admin/tokens", `{"action":"create","role":"admin"}`)
	if rec := local("/api/admin/tokens", `{"action":"revoke","id":"`+created.Token.ID+`"}`); rec.Code != http.StatusOK {
		t.Errorf("revoke with another admin: %d %s", rec.Code, rec.Body)
	}
	for body, want := range map[string]int{
		`{"action":"revoke","id":"tok_nope"}`:                                            http.StatusNotFound,
		`{"action":"frob"}`:                                                              http.StatusBadRequest,
		`{"action":"create","role":"root"}`:                                              http.StatusBadRequest,
		`{"action":"create","role":"ingest","machine":"bad/name"}`:                       http.StatusBadRequest,
		`{"action":"create","role":"read","machine":"desk"}`:                             http.StatusBadRequest,
		`{"action":"create","role":"ingest","label":"` + strings.Repeat("x", 201) + `"}`: http.StatusBadRequest,
		`not json`: http.StatusBadRequest,
	} {
		if rec := local("/api/admin/tokens", body); rec.Code != want {
			t.Errorf("%.60s: %d want %d", body, rec.Code, want)
		}
	}
	// Developers.
	if rec := local("/api/admin/developers", `{"name":"alice","share":true}`); rec.Code != http.StatusOK {
		t.Errorf("share: %d", rec.Code)
	}
	if rec := local("/api/admin/developers", `{"name":"-bad","share":true}`); rec.Code != http.StatusBadRequest {
		t.Errorf("bad developer: %d", rec.Code)
	}
	// Users can be prepared before single sign-on is on.
	if rec := local("/api/admin/users", `{"action":"save","email":"a@example.com","role":"admin"}`); rec.Code != http.StatusOK {
		t.Errorf("save user: %d %s", rec.Code, rec.Body)
	}
	rec = call(http.MethodGet, "/api/admin/overview", "", "127.0.0.1:5")
	_ = json.Unmarshal(rec.Body.Bytes(), &d)
	if len(d.Tokens) != 3 || len(d.Users) != 1 || len(d.Developers) != 1 || !d.Developers[0].Share {
		t.Errorf("overview after changes: %+v", d)
	}
	// Methods and content types.
	if rec := call(http.MethodGet, "/api/admin/tokens", "", "127.0.0.1:5"); rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET tokens: %d", rec.Code)
	}
	if rec := call(http.MethodPost, "/api/admin/overview", "", "127.0.0.1:5"); rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST overview: %d", rec.Code)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/admin/developers", strings.NewReader(`{}`))
	req.RemoteAddr = "127.0.0.1:5"
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnsupportedMediaType {
		t.Errorf("no content type: %d", rec.Code)
	}
	if rec := call(http.MethodPost, "/api/admin/users", `{}`, "192.0.2.1:5"); rec.Code != http.StatusForbidden {
		t.Errorf("remote change: %d", rec.Code)
	}
	if rec := call(http.MethodPost, "/api/me", "", "127.0.0.1:5"); rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST me: %d", rec.Code)
	}
}

func TestAdminConsoleWithTokens(t *testing.T) {
	f := newTeamFixture(t)
	f.srv.Auth = AuthSummary{StaticTokens: []string{}}
	// An issued admin token reaches the console; a read token does not.
	if rec := f.do(t, "admin", http.MethodGet, "/api/admin/overview", ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"method":"token"`) {
		t.Errorf("admin overview: %d %s", rec.Code, rec.Body)
	}
	if rec := f.do(t, "alice", http.MethodGet, "/api/admin/overview", ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("read token overview: %d", rec.Code)
	}
	if rec := f.do(t, "alice", http.MethodGet, "/api/me", ""); !strings.Contains(rec.Body.String(), `"developer":"alice"`) {
		t.Errorf("me: %s", rec.Body)
	}
	// The fixture's admin token is the only admin way in.
	if rec := f.do(t, "admin", http.MethodPost, "/api/admin/tokens", `{"action":"revoke","id":"`+f.tokenID["admin"]+`"}`); rec.Code != http.StatusConflict {
		t.Errorf("revoke only admin: %d", rec.Code)
	}
	// A static admin token always remains, so then it may go.
	f.srv.Auth.StaticAdmin = true
	if rec := f.do(t, "admin", http.MethodPost, "/api/admin/tokens", `{"action":"revoke","id":"`+f.tokenID["admin"]+`"}`); rec.Code != http.StatusOK {
		t.Errorf("revoke with a static admin: %d %s", rec.Code, rec.Body)
	}
}

func TestAdminScriptIsServed(t *testing.T) {
	srv, _ := newTestServer(t)
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/assets/admin.js", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "dashdLoadAdmin") {
		t.Errorf("admin.js: %d", rec.Code)
	}
}

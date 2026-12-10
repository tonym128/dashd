package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/tonym128/dashd/internal/model"
	"github.com/tonym128/dashd/internal/store"
)

// teamFixture is a server behind issued tokens only: an admin, alice (read
// and ingest), bob who shares, and carol who does not.
type teamFixture struct {
	srv     *Server
	st      *store.Store
	h       http.Handler
	auth    *authHandler
	tokens  map[string]string
	tokenID map[string]string
}

func newTeamFixture(t *testing.T) *teamFixture {
	t.Helper()
	srv, st := newTestServer(t)
	srv.IngestEnabled = false // an issued token must be enough on its own
	f := &teamFixture{srv: srv, st: st, tokens: map[string]string{}, tokenID: map[string]string{}}
	issue := func(name, role, dev string) {
		tok, secret, err := st.CreateToken(role, dev, "", name)
		if err != nil {
			t.Fatal(err)
		}
		f.tokens[name], f.tokenID[name] = secret, tok.ID
	}
	issue("admin", store.TokenRoleAdmin, "")
	issue("alice", store.TokenRoleRead, "alice")
	issue("alice-push", store.TokenRoleIngest, "alice")
	issue("bob-push", store.TokenRoleIngest, "bob")
	issue("carol-push", store.TokenRoleIngest, "carol")
	issue("nobody", store.TokenRoleRead, "")
	if err := st.SetSharing("bob", true); err != nil {
		t.Fatal(err)
	}
	h := WithAuthConfig(AuthConfig{Tokens: st, Log: discardLog()}, srv.Handler())
	f.h, f.auth = h, h.(*authHandler)
	return f
}

func (f *teamFixture) do(t *testing.T, token, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+f.tokens[token])
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	f.h.ServeHTTP(rec, req)
	return rec
}

// push sends one session with one $1 call as a token's developer.
func (f *teamFixture) push(t *testing.T, token, machine, uid, project, claimed string) *httptest.ResponseRecorder {
	t.Helper()
	at := f.srv.Generated().Add(-time.Hour).Format(time.RFC3339)
	body := `{"machine":"` + machine + `","developer":"` + claimed + `","sessions":[{"mode":"replace","session":{"UID":"` + uid +
		`","Agent":"claude","Project":"` + project + `","Developer":"mallory","Calls":[{"CallKey":"k","Model":"claude-sonnet-4-5","Time":"` + at +
		`","InputTokens":1000000}]}}],"project_repos":[{"project":"` + project + `","repo":"github.com/o/r"}]}`
	return f.do(t, token, http.MethodPost, "/api/ingest", body)
}

func TestIssuedTokensAndDeveloperBinding(t *testing.T) {
	f := newTeamFixture(t)
	// alice's push token claims to be bob, and the session claims mallory:
	// the token decides.
	if rec := f.push(t, "alice-push", "laptop", "s1", "/w/a", "bob"); rec.Code != http.StatusOK {
		t.Fatalf("alice push: %d %s", rec.Code, rec.Body)
	}
	row, ok, err := f.st.Session(context.Background(), "s1")
	if err != nil || !ok {
		t.Fatal("session not stored", err)
	}
	if dev := sessionDeveloper(t, f.st, "s1"); dev != "alice" {
		t.Errorf("stored developer %q, want alice (row %+v)", dev, row)
	}
	// carol pushes the same uid from a machine with the same name: it is
	// namespaced, not written over alice's.
	if rec := f.push(t, "carol-push", "laptop", "s1", "/elsewhere/a", ""); rec.Code != http.StatusOK {
		t.Fatalf("carol push: %d", rec.Code)
	}
	if dev := sessionDeveloper(t, f.st, "s1"); dev != "alice" {
		t.Errorf("carol's push replaced alice's session: developer %q", dev)
	}
	if dev := sessionDeveloper(t, f.st, "laptop::carol::s1"); dev != "carol" {
		t.Errorf("carol's session stored as %q", dev)
	}
	if rec := f.push(t, "bob-push", "desk", "s3", "/w/b", ""); rec.Code != http.StatusOK {
		t.Fatalf("bob push: %d", rec.Code)
	}

	// Roles: a read token cannot push, an ingest token cannot read, no token
	// is refused, and a revoked token stops working at once.
	if rec := f.push(t, "alice", "laptop", "s9", "/w/a", ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("read token pushed: %d", rec.Code)
	}
	if rec := f.do(t, "alice-push", http.MethodGet, "/api/team", ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("ingest token read: %d", rec.Code)
	}
	if rec := f.do(t, "", http.MethodGet, "/api/team", ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("no token read: %d", rec.Code)
	}
	if ok, err := f.st.RevokeToken(f.tokenID["nobody"]); err != nil || !ok {
		t.Fatal("revoke", err)
	}
	if rec := f.do(t, "nobody", http.MethodGet, "/api/team", ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("revoked token read: %d", rec.Code)
	}
	if rec := f.do(t, "alice-push", http.MethodPost, "/api/ingest", `{"developer":"bad name!","sessions":[]}`); rec.Code != http.StatusOK {
		// The token's developer wins, so the bad claimed name is never used.
		t.Errorf("claimed name with a developer token: %d", rec.Code)
	}
}

func sessionDeveloper(t *testing.T, st *store.Store, uid string) string {
	t.Helper()
	res, err := st.QueryReadOnly(context.Background(), "SELECT developer FROM session WHERE uid = '"+uid+"'", 1)
	if err != nil || len(res.Rows) != 1 {
		t.Fatalf("read developer of %s: %v %+v", uid, err, res)
	}
	return res.Rows[0][0].(string)
}

func TestTeamPrivacy(t *testing.T) {
	f := newTeamFixture(t)
	for _, p := range []struct{ tok, machine, uid, project string }{
		{"alice-push", "laptop", "a1", "/w/r"},
		{"bob-push", "desk", "b1", "/w/r"},
		{"carol-push", "box", "c1", "/w/r"},
	} {
		if rec := f.push(t, p.tok, p.machine, p.uid, p.project, ""); rec.Code != http.StatusOK {
			t.Fatalf("push %s: %d %s", p.tok, rec.Code, rec.Body)
		}
	}
	team := func(token string) teamDoc {
		t.Helper()
		rec := f.do(t, token, http.MethodGet, "/api/team", "")
		if rec.Code != http.StatusOK {
			t.Fatalf("team as %s: %d %s", token, rec.Code, rec.Body)
		}
		var d teamDoc
		if err := json.Unmarshal(rec.Body.Bytes(), &d); err != nil {
			t.Fatal(err)
		}
		return d
	}
	names := func(d teamDoc) []string {
		var out []string
		for _, x := range d.Developers {
			out = append(out, x.Name)
		}
		return out
	}

	admin := team("admin")
	if got := strings.Join(names(admin), ","); len(admin.Developers) != 3 || admin.Private.Developers != 0 {
		t.Errorf("admin sees %s, private %d", got, admin.Private.Developers)
	}
	alice := team("alice")
	if got := strings.Join(names(alice), ","); got != "alice,bob" && got != "bob,alice" {
		t.Errorf("alice sees %q, want herself and bob", got)
	}
	if alice.Private.Developers != 1 || alice.Private.Calls != 1 || alice.Viewer.Sharing || alice.Viewer.Developer != "alice" {
		t.Errorf("alice's private row = %+v viewer %+v", alice.Private, alice.Viewer)
	}
	if body := f.do(t, "alice", http.MethodGet, "/api/team", "").Body.String(); strings.Contains(body, "carol") {
		t.Error("carol is named to alice")
	}
	// The three checkouts are one repository, whose total includes carol's
	// usage without naming her.
	if len(alice.Repos) != 1 || alice.Repos[0].Repo != "github.com/o/r" || alice.Repos[0].Calls != 3 || alice.Repos[0].Developers != 3 {
		t.Fatalf("repos = %+v", alice.Repos)
	}
	for _, top := range alice.Repos[0].Top {
		if top.Name == "carol" {
			t.Error("carol listed as a top developer to alice")
		}
	}

	// Filtering to a private developer is reading their figures.
	for path, want := range map[string]int{
		"/api/summary?developer=carol":                  http.StatusForbidden,
		"/api/summary?developer=bob":                    http.StatusOK,
		"/api/summary?developer=alice":                  http.StatusOK,
		"/api/sessions?developer=bob,carol":             http.StatusForbidden,
		"/api/query?sql=" + url.QueryEscape("SELECT 1"): http.StatusForbidden,
		"/api/schema":                                   http.StatusForbidden,
	} {
		if rec := f.do(t, "alice", http.MethodGet, path, ""); rec.Code != want {
			t.Errorf("alice GET %s = %d, want %d", path, rec.Code, want)
		}
	}
	if rec := f.do(t, "admin", http.MethodGet, "/api/query?sql="+url.QueryEscape("SELECT 1"), ""); rec.Code != http.StatusOK {
		t.Errorf("admin query = %d", rec.Code)
	}
	// MCP over HTTP follows the same rule.
	mcp := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"query_sql","arguments":{"sql":"SELECT 1"}}}`
	if body := f.do(t, "alice", http.MethodPost, "/mcp", mcp).Body.String(); !strings.Contains(body, "admin token") {
		t.Errorf("mcp query_sql as alice = %s", body)
	}

	// carol opts in through her own token's identity: here, a read token.
	carolTok, carolSecret, err := f.st.CreateToken(store.TokenRoleRead, "carol", "", "")
	if err != nil {
		t.Fatal(err)
	}
	f.tokens["carol"] = carolSecret
	_ = carolTok
	if rec := f.do(t, "carol", http.MethodPost, "/api/me/sharing", `{"share":true}`); rec.Code != http.StatusOK {
		t.Fatalf("carol share: %d %s", rec.Code, rec.Body)
	}
	alice = team("alice")
	if len(alice.Developers) != 3 || alice.Private.Developers != 0 {
		t.Errorf("after carol shares, alice sees %v private %d", names(alice), alice.Private.Developers)
	}
	if rec := f.do(t, "alice", http.MethodGet, "/api/query?sql="+url.QueryEscape("SELECT 1"), ""); rec.Code != http.StatusOK {
		t.Errorf("alice query once nobody is private = %d", rec.Code)
	}

	// Sharing needs a developer, a body and POST.
	if rec := f.do(t, "admin", http.MethodPost, "/api/me/sharing", `{"share":true}`); rec.Code != http.StatusBadRequest {
		t.Errorf("admin without developer: %d", rec.Code)
	}
	if rec := f.do(t, "alice", http.MethodPost, "/api/me/sharing", `{}`); rec.Code != http.StatusBadRequest {
		t.Errorf("empty body: %d", rec.Code)
	}
	if rec := f.do(t, "alice", http.MethodGet, "/api/me/sharing", ""); rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET sharing: %d", rec.Code)
	}
	if rec := f.do(t, "alice", http.MethodPost, "/api/team", ""); rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST team: %d", rec.Code)
	}
}

func TestIssuedTokenCookieLogin(t *testing.T) {
	f := newTeamFixture(t)
	form := url.Values{"token": {f.tokens["alice"]}, "next": {"/"}}
	req := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", "http://example.com")
	req.Host = "example.com"
	rec := httptest.NewRecorder()
	f.h.ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("login: %d %s", rec.Code, rec.Body)
	}
	cookies := rec.Result().Cookies()
	if len(cookies) != 1 || !strings.HasPrefix(cookies[0].Value, "tok.") {
		t.Fatalf("cookie = %+v", cookies)
	}
	get := func() int {
		req := httptest.NewRequest(http.MethodGet, "/api/team", nil)
		req.AddCookie(cookies[0])
		rec := httptest.NewRecorder()
		f.h.ServeHTTP(rec, req)
		return rec.Code
	}
	if code := get(); code != http.StatusOK {
		t.Fatalf("cookie request: %d", code)
	}
	// The cookie carries alice's identity: the Team view knows her.
	req = httptest.NewRequest(http.MethodGet, "/api/team", nil)
	req.AddCookie(cookies[0])
	rec = httptest.NewRecorder()
	f.h.ServeHTTP(rec, req)
	if !strings.Contains(rec.Body.String(), `"developer":"alice"`) {
		t.Errorf("cookie viewer: %s", rec.Body)
	}
	// A forged cookie for another token id fails; revoking ends the real one.
	bad := *cookies[0]
	bad.Value = strings.Replace(bad.Value, f.tokenID["alice"], f.tokenID["admin"], 1)
	req = httptest.NewRequest(http.MethodGet, "/api/team", nil)
	req.AddCookie(&bad)
	rec = httptest.NewRecorder()
	f.h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("forged cookie: %d", rec.Code)
	}
	if _, err := f.st.RevokeToken(f.tokenID["alice"]); err != nil {
		t.Fatal(err)
	}
	if code := get(); code != http.StatusUnauthorized {
		t.Errorf("cookie after revoke: %d", code)
	}
	// An ingest token cannot sign in to the dashboard.
	form = url.Values{"token": {f.tokens["bob-push"]}}
	req = httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", "http://example.com")
	req.Host = "example.com"
	rec = httptest.NewRecorder()
	f.h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("ingest token login: %d", rec.Code)
	}
}

func TestIssuedTokensTurnAuthOn(t *testing.T) {
	srv, st := newTestServer(t)
	h := WithAuthConfig(AuthConfig{Tokens: st, Log: discardLog()}, srv.Handler()).(*authHandler)
	get := func(path string) int {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		return rec.Code
	}
	// No token of any kind: the single-user server stays open, and everyone
	// is an admin, so SQL works and no Team view appears.
	if code := get("/api/query?sql=SELECT+1"); code != http.StatusOK {
		t.Fatalf("open server query: %d", code)
	}
	if srv.teamEnabled(context.Background()) {
		t.Error("team view on a server with no developers")
	}
	// Only an ingest token: pushing needs it, the dashboard stays open.
	if _, _, err := st.CreateToken(store.TokenRoleIngest, "alice", "", ""); err != nil {
		t.Fatal(err)
	}
	h.resetCounts()
	if code := get("/api/summary"); code != http.StatusOK {
		t.Errorf("dashboard with only an ingest token issued: %d", code)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/ingest", strings.NewReader(`{}`)))
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("ingest without the token: %d", rec.Code)
	}
	// A read token protects the dashboard.
	if _, _, err := st.CreateToken(store.TokenRoleRead, "", "", ""); err != nil {
		t.Fatal(err)
	}
	h.resetCounts()
	if code := get("/api/summary"); code != http.StatusUnauthorized {
		t.Errorf("dashboard after a read token is issued: %d", code)
	}
	if code := get("/healthz"); code != http.StatusOK {
		t.Errorf("healthz: %d", code)
	}
}

func TestSessionsKeepDeveloperOnAppend(t *testing.T) {
	_, st := newTestServer(t)
	at := time.Now().Add(-time.Hour)
	if err := st.ReplaceSession(model.SessionWrite{Session: model.Session{UID: "u", Agent: "claude", Developer: "alice"},
		Calls: []model.Call{{SessionUID: "u", CallKey: "1", Model: "m", Time: at, InputTokens: 1}}}); err != nil {
		t.Fatal(err)
	}
	// A later append that names nobody keeps the developer on the new call.
	if err := st.AppendSession(model.SessionWrite{Session: model.Session{UID: "u", Agent: "claude"},
		Calls: []model.Call{{SessionUID: "u", CallKey: "2", Model: "m", Time: at, InputTokens: 1}}}); err != nil {
		t.Fatal(err)
	}
	stats, err := st.DeveloperStats(context.Background(), store.Filter{Developers: []string{"alice"}})
	if err != nil || len(stats) != 1 || stats[0].Calls != 2 {
		t.Errorf("alice's calls = %+v, %v", stats, err)
	}
}

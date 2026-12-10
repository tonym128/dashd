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

	"github.com/tonym128/dashd/internal/oidc"
	"github.com/tonym128/dashd/internal/oidc/oidctest"
	"github.com/tonym128/dashd/internal/store"
)

type ssoFixture struct {
	srv  *Server
	st   *store.Store
	fake *oidctest.Provider
	h    http.Handler
}

func newSSOFixture(t *testing.T, admins ...string) *ssoFixture {
	t.Helper()
	srv, st := newTestServer(t)
	fake := oidctest.New("RS256")
	t.Cleanup(fake.Close)
	p, err := oidc.New(oidc.Config{Issuer: fake.Issuer, ClientID: fake.ClientID, ClientSecret: fake.ClientSecret})
	if err != nil {
		t.Fatal(err)
	}
	cfg := &SSOConfig{Provider: p, Users: st, Name: "Test IdP", PublicURL: "https://dashd.example",
		Admins: admins, AllowedDomains: []string{"corp.example"}, SessionTTL: time.Hour}
	srv.Auth = AuthSummary{SSO: &SSOSummary{Issuer: fake.Issuer, Name: cfg.Name, Admins: admins}}
	h := WithAuthConfig(AuthConfig{Tokens: st, SSO: cfg, Log: discardLog()}, srv.Handler())
	return &ssoFixture{srv: srv, st: st, fake: fake, h: h}
}

func (f *ssoFixture) serve(req *http.Request) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	f.h.ServeHTTP(rec, req)
	return rec
}

// signIn runs the whole sign-in as user and returns the callback's response.
func (f *ssoFixture) signIn(t *testing.T, u oidctest.User) *httptest.ResponseRecorder {
	t.Helper()
	f.fake.User = u
	start := f.serve(httptest.NewRequest(http.MethodGet, "/auth/sso/login?next=/%3Frange%3D7d", nil))
	if start.Code != http.StatusSeeOther {
		t.Fatalf("login start: %d %s", start.Code, start.Body)
	}
	loc := start.Header().Get("Location")
	if !strings.Contains(loc, url.QueryEscape("https://dashd.example/auth/sso/callback")) {
		t.Fatalf("redirect_uri not from -public-url: %s", loc)
	}
	back, err := f.fake.Authorize(loc)
	if err != nil {
		t.Fatal(err)
	}
	cb := httptest.NewRequest(http.MethodGet, "/auth/sso/callback?"+back.Encode(), nil)
	for _, c := range start.Result().Cookies() {
		cb.AddCookie(c)
	}
	return f.serve(cb)
}

func sessionCookie(rec *httptest.ResponseRecorder) *http.Cookie {
	for _, c := range rec.Result().Cookies() {
		if c.Name == cookieName && c.Value != "" {
			return c
		}
	}
	return nil
}

func (f *ssoFixture) as(c *http.Cookie, method, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if c != nil {
		req.AddCookie(c)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Dashd-Request", "1")
	}
	return f.serve(req)
}

func meOf(t *testing.T, f *ssoFixture, c *http.Cookie) meDoc {
	t.Helper()
	rec := f.as(c, http.MethodGet, "/api/me", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("/api/me: %d", rec.Code)
	}
	var m meDoc
	_ = json.Unmarshal(rec.Body.Bytes(), &m)
	return m
}

func TestSSOSignIn(t *testing.T) {
	f := newSSOFixture(t, "boss@example.com")
	// The dashboard is protected, and the sign-in page offers the provider.
	if rec := f.as(nil, http.MethodGet, "/api/summary", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated read: %d", rec.Code)
	}
	if body := f.as(nil, http.MethodGet, "/login", "").Body.String(); !strings.Contains(body, "Sign in with Test IdP") {
		t.Error("login page has no SSO button")
	}

	// An -oidc-admins address becomes an admin on first sign-in.
	rec := f.signIn(t, oidctest.User{Subject: "b1", Email: "Boss@Example.com", Verified: true, Name: "Boss"})
	boss := sessionCookie(rec)
	if rec.Code != http.StatusOK || boss == nil || !strings.HasPrefix(boss.Value, ssoCookiePrefix) {
		t.Fatalf("boss sign-in: %d %s", rec.Code, rec.Body)
	}
	if !strings.Contains(rec.Body.String(), `url=/?range=7d`) || boss.SameSite != http.SameSiteStrictMode || !boss.HttpOnly {
		t.Errorf("callback page/cookie: %s %+v", rec.Body, boss)
	}
	if m := meOf(t, f, boss); m.Email != "boss@example.com" || m.Role != "admin" || m.Method != "sso" || m.Developer != "boss@example.com" {
		t.Errorf("boss = %+v", m)
	}
	if rec := f.as(boss, http.MethodGet, "/api/admin/overview", ""); rec.Code != http.StatusOK {
		t.Errorf("boss overview: %d", rec.Code)
	}
	// The cookie also gets the dashboard page, with the Admin tab.
	page := f.as(boss, http.MethodGet, "/?range=7d", "")
	if page.Code != http.StatusOK || !strings.Contains(page.Body.String(), `id="tab-admin"`) || !strings.Contains(page.Body.String(), "boss@example.com") {
		t.Errorf("dashboard for boss: %d", page.Code)
	}

	// An allowed domain signs in as read-only, without the Admin view.
	carol := sessionCookie(f.signIn(t, oidctest.User{Subject: "c1", Email: "carol@corp.example", Verified: true}))
	if m := meOf(t, f, carol); m.Role != "read" {
		t.Errorf("carol = %+v", m)
	}
	if rec := f.as(carol, http.MethodGet, "/api/admin/overview", ""); rec.Code == http.StatusOK {
		t.Error("read user reached the admin overview")
	}
	if strings.Contains(f.as(carol, http.MethodGet, "/?range=7d", "").Body.String(), `id="tab-admin"`) {
		t.Error("read user sees the Admin tab")
	}

	// Anyone else, or an unverified address, is refused with a reason.
	rec = f.signIn(t, oidctest.User{Subject: "x1", Email: "dave@else.example", Verified: true})
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "Ask an admin to add dave@else.example") || sessionCookie(rec) != nil {
		t.Errorf("stranger: %d %s", rec.Code, rec.Body)
	}
	if rec := f.signIn(t, oidctest.User{Subject: "c2", Email: "eve@corp.example"}); rec.Code != http.StatusForbidden {
		t.Errorf("unverified email: %d", rec.Code)
	}

	// The admin adds dave, who can then sign in with the developer given.
	if rec := f.as(boss, http.MethodPost, "/api/admin/users", `{"action":"save","email":"dave@else.example","role":"read","developer":"dave"}`); rec.Code != http.StatusOK {
		t.Fatalf("add dave: %d %s", rec.Code, rec.Body)
	}
	dave := sessionCookie(f.signIn(t, oidctest.User{Subject: "d1", Email: "dave@else.example", Verified: true}))
	if m := meOf(t, f, dave); m.Developer != "dave" {
		t.Errorf("dave = %+v", m)
	}
	// Another account claiming dave's email later is refused until reset.
	if rec := f.signIn(t, oidctest.User{Subject: "d2", Email: "dave@else.example", Verified: true}); rec.Code != http.StatusForbidden {
		t.Errorf("subject change accepted: %d", rec.Code)
	}
	f.as(boss, http.MethodPost, "/api/admin/users", `{"action":"reset","email":"dave@else.example"}`)
	if rec := f.signIn(t, oidctest.User{Subject: "d2", Email: "dave@else.example", Verified: true}); rec.Code != http.StatusOK {
		t.Errorf("after reset: %d", rec.Code)
	}
	// Disabling dave ends his sessions at once and stops new ones.
	if rec := f.as(boss, http.MethodPost, "/api/admin/users", `{"action":"save","email":"dave@else.example","role":"read","developer":"dave","disabled":true}`); rec.Code != http.StatusOK {
		t.Fatalf("disable: %d", rec.Code)
	}
	if rec := f.as(dave, http.MethodGet, "/api/summary", ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("disabled user's session: %d", rec.Code)
	}
	if rec := f.signIn(t, oidctest.User{Subject: "d2", Email: "dave@else.example", Verified: true}); rec.Code != http.StatusForbidden {
		t.Errorf("disabled sign-in: %d", rec.Code)
	}
	// Sign out everywhere, and sign out of one browser.
	if rec := f.as(boss, http.MethodPost, "/api/admin/users", `{"action":"signout","email":"carol@corp.example"}`); rec.Code != http.StatusOK {
		t.Errorf("signout: %d", rec.Code)
	}
	if rec := f.as(carol, http.MethodGet, "/api/summary", ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("signed-out session: %d", rec.Code)
	}
	logout := httptest.NewRequest(http.MethodPost, "/logout", nil)
	logout.AddCookie(boss)
	if rec := f.serve(logout); rec.Code != http.StatusSeeOther {
		t.Fatalf("logout: %d", rec.Code)
	}
	if rec := f.as(boss, http.MethodGet, "/api/summary", ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("session after logout: %d", rec.Code)
	}
	// -oidc-admins wins over a demotion made in the console.
	if err := f.st.SaveUser(store.User{Email: "boss@example.com", Role: store.UserRoleRead}); err != nil {
		t.Fatal(err)
	}
	boss = sessionCookie(f.signIn(t, oidctest.User{Subject: "b1", Email: "boss@example.com", Verified: true}))
	if m := meOf(t, f, boss); m.Role != "admin" {
		t.Errorf("listed admin demoted: %+v", m)
	}
}

func TestSSOCallbackRefusals(t *testing.T) {
	f := newSSOFixture(t)
	start := f.serve(httptest.NewRequest(http.MethodGet, "/auth/sso/login", nil))
	back, err := f.fake.Authorize(start.Header().Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	cb := func(q url.Values, withCookie bool) int {
		req := httptest.NewRequest(http.MethodGet, "/auth/sso/callback?"+q.Encode(), nil)
		if withCookie {
			for _, c := range start.Result().Cookies() {
				req.AddCookie(c)
			}
		}
		return f.serve(req).Code
	}
	// Another browser's state (no cookie) is refused: login CSRF.
	if code := cb(back, false); code != http.StatusBadRequest {
		t.Errorf("no state cookie: %d", code)
	}
	// The provider reporting an error.
	errQ := url.Values{"state": back["state"], "error": {"access_denied"}}
	if code := cb(errQ, true); code != http.StatusBadRequest && code != http.StatusUnauthorized {
		t.Errorf("provider error: %d", code)
	}
	// The state was used up by that attempt.
	if code := cb(back, true); code != http.StatusBadRequest {
		t.Errorf("reused state: %d", code)
	}
	// Methods, and a provider that cannot be reached.
	if rec := f.serve(httptest.NewRequest(http.MethodPost, "/auth/sso/login", nil)); rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST login: %d", rec.Code)
	}
	f.fake.Close()
	f2 := newSSOFixture(t)
	f2.fake.Close()
	if rec := f2.serve(httptest.NewRequest(http.MethodGet, "/auth/sso/login", nil)); rec.Code != http.StatusBadGateway {
		t.Errorf("provider down: %d", rec.Code)
	}
	// Without SSO the routes do not exist.
	srv, st := newTestServer(t)
	if _, _, err := st.CreateToken(store.TokenRoleRead, "", "", ""); err != nil {
		t.Fatal(err)
	}
	h := WithAuthConfig(AuthConfig{Tokens: st, Log: discardLog()}, srv.Handler())
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/auth/sso/login", nil))
	if rec.Code != http.StatusNotFound {
		t.Errorf("SSO route without SSO: %d", rec.Code)
	}
}

func TestSSOLastAdminCannotBeRemoved(t *testing.T) {
	f := newSSOFixture(t) // no -oidc-admins: the console is the only way
	if err := f.st.SaveUser(store.User{Email: "root@example.com", Role: store.UserRoleAdmin}); err != nil {
		t.Fatal(err)
	}
	root := sessionCookie(f.signIn(t, oidctest.User{Subject: "r", Email: "root@example.com", Verified: true}))
	for _, body := range []string{
		`{"action":"save","email":"root@example.com","role":"read"}`,
		`{"action":"save","email":"root@example.com","role":"admin","disabled":true}`,
		`{"action":"delete","email":"root@example.com"}`,
	} {
		if rec := f.as(root, http.MethodPost, "/api/admin/users", body); rec.Code != http.StatusConflict {
			t.Errorf("%s: %d", body, rec.Code)
		}
	}
	// With a second admin, the first can step down.
	f.as(root, http.MethodPost, "/api/admin/users", `{"action":"save","email":"two@example.com","role":"admin"}`)
	if rec := f.as(root, http.MethodPost, "/api/admin/users", `{"action":"save","email":"root@example.com","role":"read"}`); rec.Code != http.StatusOK {
		t.Errorf("demote with another admin: %d %s", rec.Code, rec.Body)
	}
	for body, want := range map[string]int{
		`{"action":"frob","email":"x@example.com"}`:   http.StatusBadRequest,
		`{"action":"save","email":"not-an-email"}`:    http.StatusBadRequest,
		`{"action":"save","email":"x@example.com"}`:   http.StatusBadRequest,
		`{"action":"delete","email":"x@example.com"}`: http.StatusNotFound,
	} {
		if rec := f.as(root, http.MethodPost, "/api/admin/users", body); rec.Code != http.StatusForbidden && rec.Code != http.StatusUnauthorized && rec.Code != want {
			t.Errorf("%s: %d want %d", body, rec.Code, want)
		}
	}
	users, _ := f.st.Users(context.Background())
	if len(users) != 2 {
		t.Errorf("users = %+v", users)
	}
}

package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestFaviconIsServedAndPublic(t *testing.T) {
	f := newTeamFixture(t) // a server that needs a token for everything else
	for _, path := range []string{"/favicon.svg", "/favicon.ico", "/assets/favicon.svg"} {
		token := ""
		if strings.HasPrefix(path, "/assets/") {
			token = "nobody"
		}
		rec := f.do(t, token, http.MethodGet, path, "")
		if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "image/svg+xml" ||
			!strings.Contains(rec.Body.String(), `aria-label="dashd"`) {
			t.Errorf("%s: %d %q", path, rec.Code, rec.Header().Get("Content-Type"))
		}
	}
	if rec := f.do(t, "", http.MethodGet, "/api/summary", ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("the exemption must not reach other paths: %d", rec.Code)
	}
	login := f.do(t, "", http.MethodGet, "/login", "")
	if !strings.Contains(login.Body.String(), `href="/favicon.svg"`) ||
		!strings.Contains(login.Header().Get("Content-Security-Policy"), "img-src 'self'") {
		t.Errorf("login page: %s", login.Header().Get("Content-Security-Policy"))
	}

	srv, _ := newTestServer(t)
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if !strings.Contains(rec.Body.String(), `<link rel="icon" type="image/svg+xml" href="/favicon.svg">`) {
		t.Error("dashboard does not link the favicon")
	}
}

package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

// A server with its own tokens and -default-developer admin: usage that names
// nobody is admin's, and signing in with the server's tokens is being admin.
func TestDefaultDeveloper(t *testing.T) {
	f := newTeamFixture(t)
	f.srv.DefaultDeveloper = "admin"
	f.srv.IngestEnabled = true
	if err := f.st.EnsureDeveloper("admin"); err != nil {
		t.Fatal(err)
	}
	cfg := AuthConfig{Tokens: f.st, Log: discardLog(), DefaultDeveloper: "admin",
		UIToken: "ui-secret", ReadToken: "read-secret", IngestToken: "ingest-secret", AdminToken: "admin-secret"}
	f.h = WithAuthConfig(cfg, f.srv.Handler())
	for name, secret := range map[string]string{"env-ui": "ui-secret", "env-read": "read-secret", "env-ingest": "ingest-secret"} {
		f.tokens[name] = secret
	}

	// The shared ingest token with no developer: the default's.
	if rec := f.push(t, "env-ingest", "box", "d1", "/w/a", ""); rec.Code != http.StatusOK {
		t.Fatalf("push: %d %s", rec.Code, rec.Body)
	}
	if dev := sessionDeveloper(t, f.st, "d1"); dev != "admin" {
		t.Errorf("unnamed push stored as %q, want admin", dev)
	}
	// An agent's -developer still wins, and the UI token's default viewer
	// does not bind what it pushes.
	if rec := f.push(t, "env-ingest", "box", "d2", "/w/a", "maya"); rec.Code != http.StatusOK {
		t.Fatalf("push: %d", rec.Code)
	}
	if dev := sessionDeveloper(t, f.st, "d2"); dev != "maya" {
		t.Errorf("agent's developer stored as %q, want maya", dev)
	}
	if rec := f.push(t, "env-ui", "box", "d3", "/w/a", "maya"); rec.Code != http.StatusOK {
		t.Fatalf("push: %d", rec.Code)
	}
	if dev := sessionDeveloper(t, f.st, "d3"); dev != "maya" {
		t.Errorf("UI token push stored as %q, want maya", dev)
	}
	// An issued token's developer is still the token's.
	if rec := f.push(t, "alice-push", "laptop", "d4", "/w/a", ""); rec.Code != http.StatusOK {
		t.Fatalf("push: %d", rec.Code)
	}
	if dev := sessionDeveloper(t, f.st, "d4"); dev != "alice" {
		t.Errorf("issued token push stored as %q, want alice", dev)
	}

	leaders := func(token string) map[string]bool {
		t.Helper()
		rec := f.do(t, token, http.MethodGet, "/api/leaderboard?by=developer&metric=calls", "")
		if rec.Code != http.StatusOK {
			t.Fatalf("leaderboard as %s: %d %s", token, rec.Code, rec.Body)
		}
		var doc struct {
			Entries []struct {
				Key string `json:"key"`
				You bool   `json:"you"`
			} `json:"entries"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
			t.Fatal(err)
		}
		out := map[string]bool{}
		for _, e := range doc.Entries {
			out[e.Key] = e.You
		}
		return out
	}
	// The read token is admin, so admin is on the board, marked as you.
	if got := leaders("env-read"); !got["admin"] {
		t.Errorf("read token's board %v: want admin marked as you", got)
	}
	// An issued token that names nobody is not the default developer.
	if got := leaders("nobody"); func() bool { _, ok := got["admin"]; return ok }() {
		t.Errorf("issued read token sees private admin: %v", got)
	}
}

// An unprotected server's viewer is the default developer, as an admin.
func TestDefaultDeveloperUnprotected(t *testing.T) {
	_, st := newTestServer(t)
	var got Viewer
	h := WithAuthConfig(AuthConfig{Tokens: st, Log: discardLog(), DefaultDeveloper: "admin"},
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { got = ViewerFrom(r.Context()) }))
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/api/summary", nil))
	if got != (Viewer{Developer: "admin", Admin: true}) {
		t.Errorf("viewer = %+v", got)
	}
	if BoundDeveloper(httptest.NewRequest(http.MethodGet, "/", nil).Context()) != "" {
		t.Error("bound developer set without a token")
	}
}

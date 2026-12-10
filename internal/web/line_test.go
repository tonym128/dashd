package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/tonym128/dashd/internal/line"
)

func TestLineAPI(t *testing.T) {
	srv := limitsServer(t)
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/line?session=s-laptop", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d %s", rec.Code, rec.Body.String())
	}
	var sum line.Summary
	if err := json.Unmarshal(rec.Body.Bytes(), &sum); err != nil {
		t.Fatal(err)
	}
	if sum.TodayUSD != 6 || sum.SessionUSD == nil || *sum.SessionUSD != 3 {
		t.Errorf("summary %+v", sum)
	}
	// The weekly window is at 120% of $5, above the provider's 61% for the
	// 5-hour block, so it is the one shown.
	if sum.Limit == nil || sum.Limit.Window != "weekly" || sum.Limit.Percent < 119 {
		t.Errorf("limit %+v", sum.Limit)
	}

	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/line?session="+strings.Repeat("x", 300), nil))
	if rec.Code != http.StatusBadRequest {
		t.Errorf("long session id: %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/line", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST: %d", rec.Code)
	}
}

func TestLineAPINeedsReadRole(t *testing.T) {
	srv, _ := newTestServer(t)
	h := WithAuthConfig(AuthConfig{UIToken: "u", ReadToken: "r", IngestToken: "i"}, srv.Handler())
	// An ingest token is refused like no token at all.
	for tok, want := range map[string]int{"": http.StatusUnauthorized, "i": http.StatusUnauthorized, "r": http.StatusOK} {
		req := httptest.NewRequest(http.MethodGet, "/api/line", nil)
		if tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Errorf("token %q: %d, want %d", tok, rec.Code, want)
		}
	}
}

func TestLineAPIFieldsAndText(t *testing.T) {
	srv := limitsServer(t)
	get := func(q string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/line"+q, nil))
		return rec
	}
	rec := get("?fields=today,limit&sep=%20%7C%20")
	var withText struct {
		line.Summary
		Text string `json:"text"`
	}
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &withText) != nil ||
		!strings.HasPrefix(withText.Text, "$6.00 today | ") || withText.Today.Calls == 0 {
		t.Errorf("fields: %d %s", rec.Code, rec.Body)
	}
	rec = get("?format=tmux&output=text")
	if rec.Code != http.StatusOK || !strings.HasPrefix(rec.Body.String(), "$6.00") || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/plain") {
		t.Errorf("text: %d %q", rec.Code, rec.Body)
	}
	if rec := get("?output=text"); !strings.Contains(rec.Body.String(), "today") {
		t.Errorf("default text: %q", rec.Body)
	}
	for _, q := range []string{"?fields=nope", "?format={{.Today}}", "?format=json", "?fields=today&sep=" + strings.Repeat("x", 20)} {
		if rec := get(q); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: %d", q, rec.Code)
		}
	}
}

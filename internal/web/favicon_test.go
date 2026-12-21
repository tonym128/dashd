package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/tonym128/dashd/internal/limits"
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

func TestFaviconReflectsDetectedUsage(t *testing.T) {
	srv, st := newTestServer(t)
	now := srv.Generated()
	h := srv.Handler()

	fetchIcon := func(etag string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/favicon.svg", nil)
		if etag != "" {
			req.Header.Set("If-None-Match", etag)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	// No limits configured: OK (green) at brand fill (85%).
	rec := fetchIcon("")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `stroke="#2FBF71"`) {
		t.Fatalf("no limits favicon: %d %s", rec.Code, rec.Body.String())
	}
	etag := rec.Header().Get("ETag")
	if notMod := fetchIcon(etag); notMod.Code != http.StatusNotModified {
		t.Errorf("matching ETag = %d, want 304", notMod.Code)
	}

	srv.Limits = limits.Config{Accounts: []limits.Account{{
		Name: "Claude Pro", Agents: []string{"claude"}, Provider: "claude",
		Windows: []limits.Window{
			{Name: "5-hour", Kind: limits.KindBlock, Hours: 5, ProviderWindow: "five_hour"},
			{Name: "weekly", Kind: limits.KindFixed, Hours: 168, Anchor: now.Add(-24 * time.Hour), ProviderWindow: "seven_day"},
		},
	}}}

	// 42% usage: green, partial arc, reflected in both favicon and topbar.
	if err := st.SaveProviderReadings("laptop", []limits.Reading{
		{Provider: "claude", Window: "five_hour", Utilization: 42, ResetsAt: now.Add(3 * time.Hour), ObservedAt: now},
	}); err != nil {
		t.Fatal(err)
	}
	rec42 := fetchIcon(etag)
	if rec42.Code != http.StatusOK || !strings.Contains(rec42.Body.String(), `stroke="#2FBF71"`) {
		t.Fatalf("42%% favicon: %d %s", rec42.Code, rec42.Body.String())
	}
	if rec42.Body.String() == rec.Body.String() {
		t.Error("42%% fill should differ from default 85%% brand fill")
	}

	// 85% usage: amber.
	if err := st.SaveProviderReadings("laptop", []limits.Reading{
		{Provider: "claude", Window: "five_hour", Utilization: 85, ResetsAt: now.Add(2 * time.Hour), ObservedAt: now},
	}); err != nil {
		t.Fatal(err)
	}
	rec85 := fetchIcon("")
	if !strings.Contains(rec85.Body.String(), `stroke="#F5A524"`) {
		t.Fatalf("85%% favicon should be amber: %s", rec85.Body.String())
	}
	page := httptest.NewRecorder()
	h.ServeHTTP(page, httptest.NewRequest(http.MethodGet, "/?range=all", nil))
	if !strings.Contains(page.Body.String(), `id="brand-icon"`) ||
		!strings.Contains(page.Body.String(), `stroke="#F5A524"`) ||
		!strings.Contains(page.Body.String(), `Claude Pro 5-hour: 85%`) {
		t.Errorf("dashboard topbar icon did not reflect 85%% amber limit")
	}

	// 105% on 5-hour window resetting soon: red, capped at 100% arc.
	if err := st.SaveProviderReadings("laptop", []limits.Reading{
		{Provider: "claude", Window: "five_hour", Utilization: 105, ResetsAt: now.Add(3 * time.Hour), ObservedAt: now},
	}); err != nil {
		t.Fatal(err)
	}
	recOver := fetchIcon("")
	if !strings.Contains(recOver.Body.String(), `stroke="#F0524A"`) ||
		!strings.Contains(recOver.Body.String(), `A15 15 0 1 1 37.61 48.61`) {
		t.Fatalf("105%% favicon should be red at full sweep: %s", recOver.Body.String())
	}

	// Spent weekly window resetting >24h away leaves the icon to the 5-hour window,
	// matching tray/status.go.
	if err := st.SaveProviderReadings("laptop", []limits.Reading{
		{Provider: "claude", Window: "five_hour", Utilization: 65, ResetsAt: now.Add(3 * time.Hour), ObservedAt: now},
		{Provider: "claude", Window: "seven_day", Utilization: 100, ResetsAt: now.Add(60 * time.Hour), ObservedAt: now},
	}); err != nil {
		t.Fatal(err)
	}
	recWeeklySpent := fetchIcon("")
	if !strings.Contains(recWeeklySpent.Body.String(), `stroke="#2FBF71"`) {
		t.Fatalf("spent weekly window >24h away should leave icon green for 65%% 5-hour: %s", recWeeklySpent.Body.String())
	}

	// Edge fills: 0% omits the arc; tiny positive fill draws the cap circle.
	svgZero := string(renderFaviconSVG(iconState{Level: iconLevelOK, Fill: 0, Color: iconLevelColors[iconLevelOK]}))
	if strings.Contains(svgZero, "<path ") {
		t.Errorf("0%% fill should not emit an arc path: %s", svgZero)
	}
	svgTiny := string(renderFaviconSVG(iconState{Level: iconLevelOK, Fill: 0.001, Color: iconLevelColors[iconLevelOK]}))
	if !strings.Contains(svgTiny, `<circle cx="16.39" cy="48.61" r="4" fill="#2FBF71"/>`) {
		t.Errorf("tiny positive fill should draw a round cap circle: %s", svgTiny)
	}
}

func TestProtectedFaviconDoesNotDiscloseUsageUnauthenticated(t *testing.T) {
	f := newTeamFixture(t)
	now := f.srv.Generated()
	f.srv.Limits = limits.Config{Accounts: []limits.Account{{
		Name: "Claude Pro", Agents: []string{"claude"}, Provider: "claude",
		Windows: []limits.Window{
			{Name: "5-hour", Kind: limits.KindBlock, Hours: 5, ProviderWindow: "five_hour"},
		},
	}}}
	if err := f.st.SaveProviderReadings("laptop", []limits.Reading{
		{Provider: "claude", Window: "five_hour", Utilization: 105, ResetsAt: now.Add(2 * time.Hour), ObservedAt: now},
	}); err != nil {
		t.Fatal(err)
	}

	// Unauthenticated request (e.g. /login) must serve the static brand icon,
	// never the live red usage state.
	anon := f.do(t, "", http.MethodGet, "/favicon.svg", "")
	if anon.Code != http.StatusOK || strings.Contains(anon.Body.String(), "#F0524A") {
		t.Fatalf("unauthenticated favicon leaked live usage: %d %s", anon.Code, anon.Body.String())
	}

	// Authenticated reader receives the live red usage icon.
	authed := f.do(t, "nobody", http.MethodGet, "/favicon.svg", "")
	if authed.Code != http.StatusOK || !strings.Contains(authed.Body.String(), `stroke="#F0524A"`) {
		t.Fatalf("authenticated favicon did not reflect live usage: %d %s", authed.Code, authed.Body.String())
	}
}

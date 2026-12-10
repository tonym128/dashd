package web

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/tonym128/dashd/internal/limits"
	"github.com/tonym128/dashd/internal/model"
)

// limitsServer is a server with one account, two machines' calls in its
// current block and a provider reading.
func limitsServer(t *testing.T) *Server {
	t.Helper()
	srv, st := newTestServer(t)
	now := srv.Generated()
	for i, machine := range []string{"laptop", "desk"} {
		uid := "s-" + machine
		var calls []model.Call
		for j := range 3 {
			at := now.Add(-time.Duration(60-20*j) * time.Minute)
			calls = append(calls, model.Call{SessionUID: uid, Agent: model.AgentClaude, Machine: machine, Model: "claude-sonnet-4-5",
				CallKey: at.String(), Time: at, Day: at.Format("2006-01-02"), InputTokens: 100_000 + i, OutputTokens: 0, CostUSD: 1, Priced: true})
		}
		if err := st.ReplaceSession(model.SessionWrite{Session: model.Session{UID: uid, Agent: model.AgentClaude, Machine: machine}, Calls: calls}); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.SaveProviderReadings("laptop", []limits.Reading{{Provider: "claude", Window: "five_hour", Utilization: 61,
		ResetsAt: now.Add(4 * time.Hour), ObservedAt: now.Add(-2 * time.Minute)}}); err != nil {
		t.Fatal(err)
	}
	srv.Limits = limits.Config{Accounts: []limits.Account{{Name: "Claude Max", Plan: "Max 20x", Agents: []string{"claude"}, Provider: "claude",
		Windows: []limits.Window{
			{Name: "5-hour", Kind: limits.KindBlock, Hours: 5, LimitTokens: 1_000_000, ProviderWindow: "five_hour"},
			{Name: "weekly", Kind: limits.KindFixed, Hours: 168, Anchor: now.Add(-24 * time.Hour), LimitUSD: 5},
		}}}}
	return srv
}

func TestLimitsAPI(t *testing.T) {
	srv := limitsServer(t)
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/limits", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d %s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Configured bool            `json:"configured"`
		Windows    []limits.Status `json:"windows"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if !resp.Configured || len(resp.Windows) != 2 {
		t.Fatalf("resp = %+v", resp)
	}
	block := resp.Windows[0]
	// Both machines' six calls make one combined window.
	if block.Calls != 6 || block.Tokens != 600_003 || block.Provider == nil || block.Provider.Utilization != 61 {
		t.Fatalf("block = %+v", block)
	}
	if !resp.Windows[1].Over {
		t.Fatalf("weekly $6 of $5 not over: %+v", resp.Windows[1])
	}

	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/limits", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST = %d", rec.Code)
	}

	// No accounts: an empty list, not null.
	srv.Limits = limits.Config{}
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/limits", nil))
	if !strings.Contains(rec.Body.String(), `"windows":[]`) || !strings.Contains(rec.Body.String(), `"configured":false`) {
		t.Fatalf("empty = %s", rec.Body.String())
	}
}

func TestLimitsOnPlanningPage(t *testing.T) {
	srv := limitsServer(t)
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	body := rec.Body.String()
	for _, want := range []string{`id="limits-table"`, "Claude Max", "Max 20x", "claude reports 61%", "600.0k tokens", "1.0M tokens",
		"has used its weekly window"} {
		if !strings.Contains(body, want) {
			t.Errorf("page missing %q", want)
		}
	}

	srv.Limits = limits.Config{}
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if !strings.Contains(rec.Body.String(), "No plan limits configured") {
		t.Error("empty state missing")
	}
}

func TestLimitViewsAndInsights(t *testing.T) {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	pct := func(v float64) *float64 { return &v }
	soon := now.Add(40 * time.Minute)
	views := limitViews([]limits.Status{
		{Account: "a", Window: "5-hour", Active: true, Reset: now.Add(2 * time.Hour), Calls: 1, Tokens: 1500, Percent: pct(50), LimitTokens: 3000, LimitAt: &soon},
		{Account: "a", Window: "weekly", Active: true, Reset: now.Add(50 * time.Hour), Percent: pct(85), LimitUSD: 100},
		{Account: "b", Window: "5-hour", Active: false},
		{Account: "c", Window: "5-hour", Active: true, Percent: pct(20), Provider: &limits.Reading{Provider: "claude", Utilization: 100, ObservedAt: now.Add(-10 * time.Second)}},
	}, now)
	if views[0].State != "warn" || !strings.HasPrefix(views[0].LimitAt, "in 40m (") || views[0].Limit != "3.0k tokens" {
		t.Errorf("projected = %+v", views[0])
	}
	if views[1].State != "warn" || !strings.HasPrefix(views[1].Reset, "in 2d 2h (") {
		t.Errorf("85%% = %+v", views[1])
	}
	if views[2].Reset != "no block running" || views[2].PctText != "" || views[2].State != "ok" {
		t.Errorf("inactive = %+v", views[2])
	}
	if views[3].State != "over" || views[3].PctText != "100%" || !strings.Contains(views[3].Provider, "read just now") {
		t.Errorf("provider over = %+v", views[3])
	}
	ins := limitInsights(views)
	if len(ins) != 3 || !strings.Contains(ins[0].Headline, "will reach its 5-hour limit in 40m") ||
		!strings.Contains(ins[1].Headline, "used 85%") || !strings.Contains(ins[2].Headline, "has used its 5-hour window") {
		t.Fatalf("insights = %+v", ins)
	}
}

func TestFormatHelpers(t *testing.T) {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	for n, want := range map[int64]string{999: "999", 1500: "1.5k", 2_500_000: "2.5M", 3_000_000_000: "3.0B"} {
		if got := compactCount(n); got != want {
			t.Errorf("compactCount(%d) = %s", n, got)
		}
	}
	if untilText(now.Add(-time.Second), now) != "now" {
		t.Error("past reset")
	}
	if got := agoText(now.Add(-3*time.Hour-5*time.Minute), now); got != "3h 5m ago" {
		t.Errorf("ago = %s", got)
	}
}

func TestIngestStoresProviderReadings(t *testing.T) {
	srv, st := newTestServer(t)
	now := time.Now().UTC()
	post := func(req model.IngestRequest) int {
		raw, _ := json.Marshal(req)
		r := httptest.NewRequest(http.MethodPost, "/api/ingest", bytes.NewReader(raw))
		r.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, r)
		return rec.Code
	}
	good := limits.Reading{Provider: "claude", Window: "five_hour", Machine: "spoofed", Utilization: 12, ObservedAt: now}
	if code := post(model.IngestRequest{Machine: "laptop", ProviderUsage: []limits.Reading{good}}); code != http.StatusOK {
		t.Fatalf("ingest = %d", code)
	}
	rs, err := st.ProviderReadings(context.Background(), now.Add(-time.Hour))
	if err != nil || len(rs) != 1 || rs[0].Machine != "laptop" || rs[0].Utilization != 12 {
		t.Fatalf("stored = %+v %v", rs, err)
	}
	bad := good
	bad.Provider = "<script>"
	if code := post(model.IngestRequest{Machine: "laptop", ProviderUsage: []limits.Reading{bad}}); code != http.StatusBadRequest {
		t.Fatalf("bad reading = %d", code)
	}
	many := make([]limits.Reading, maxIngestReadings+1)
	for i := range many {
		many[i] = good
	}
	if code := post(model.IngestRequest{Machine: "laptop", ProviderUsage: many}); code != http.StatusRequestEntityTooLarge {
		t.Fatalf("too many = %d", code)
	}
}

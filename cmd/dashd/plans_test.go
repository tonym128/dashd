package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/tonym128/dashd/internal/plans"
)

func TestPlansCommand(t *testing.T) {
	db := seededDB(t)
	out, code := cli(t, "plans", "-db", db, "-months", "12")
	if code != 0 || !strings.Contains(out, "Plan advisor (estimates)") {
		t.Fatalf("plans = %d %s", code, out)
	}
	out, code = cli(t, "plans", "-db", db, "-json")
	var adv plans.Advice
	if code != 0 || json.Unmarshal([]byte(out[strings.Index(out, "{"):]), &adv) != nil || adv.Subscriptions == nil {
		t.Errorf("plans -json = %d %s", code, out)
	}
	for _, args := range [][]string{{"-months", "0"}, {"-months", "13"}, {"-since", "2026-01-01"}, {"-plans-file", "/nonexistent.json"}, {"-limits-file", "/nonexistent.json"}} {
		if out, code := cli(t, append([]string{"plans", "-db", db}, args...)...); code == 0 {
			t.Errorf("plans %v was accepted: %s", args, out)
		}
	}
}

func TestRemotePlans(t *testing.T) {
	var query string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/plan-advice" || r.Header.Get("Authorization") != "Bearer rt" {
			http.Error(w, "no", http.StatusForbidden)
			return
		}
		query = r.URL.RawQuery
		_ = json.NewEncoder(w).Encode(plans.Advice{From: "2026-10", To: "2026-11", UndatedCalls: 2, Notes: []string{"A general note."},
			Subscriptions: []plans.Subscription{{Name: "Claude", Agents: []string{"claude"}, CompleteMonths: 2, PayPerTokenUSD: 1500,
				Months: []plans.Month{{Month: "2026-11", CostUSD: 1500, Calls: 9, Complete: true}, {Month: "2026-12", Partial: "this month so far", UnpricedCalls: 3}},
				Options: []plans.Option{
					{ID: "claude-pro", Name: "Claude Pro", MonthlyUSD: 20, TotalUSD: 40, Fit: plans.FitUnknown, FitReason: "nothing to go on", Source: "https://example.com/p", Checked: "2026-12-01"},
					{ID: plans.PayPerToken, Name: "Pay per token", TotalUSD: 1500, Fit: plans.FitNone}},
				Verdict: plans.Verdict{Status: plans.StatusOK, Headline: "A headline", Detail: "A detail."}, Notes: []string{"Its own note."}}}})
	}))
	defer srv.Close()
	out, code := cli(t, "plans", "-remote", srv.URL, "-read-token", "rt", "-months", "2", "-agent", "claude")
	if code != 0 {
		t.Fatalf("%d %s", code, out)
	}
	for _, want := range []string{"2026-10 to 2026-11", "Claude: A headline", "A detail.", "this month so far, not compared", "3 with no price",
		"unknown", "https://example.com/p, 2026-12-01", "Claude Pro: nothing to go on.", "$1,500.00", "Its own note.", "A general note.", "2 calls with no timestamp"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if !strings.Contains(query, "months=2") || !strings.Contains(query, "agent=claude") {
		t.Errorf("query %q", query)
	}
}

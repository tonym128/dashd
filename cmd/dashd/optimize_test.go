package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/tonym128/dashd/internal/money"

	"github.com/tonym128/dashd/internal/web"
)

func TestOptimizeCommand(t *testing.T) {
	db := seededDB(t)
	out, code := cli(t, "optimize", "-db", db, "-models", "/nonexistent.json")
	if code != 0 || !strings.Contains(out, "Cost-saving recommendations, ") || !strings.Contains(out, "over 2 calls") {
		t.Fatalf("optimize = %d %s", code, out)
	}
	// The unpriced call is said to count for nothing, not silently dropped.
	if !strings.Contains(out, "1 call has no price") {
		t.Errorf("unpriced calls not reported: %s", out)
	}

	out, code = cli(t, "optimize", "-db", db, "-models", "/nonexistent.json", "-json", "-since", "2000-01-01")
	if code != 0 {
		t.Fatalf("optimize -json = %d %s", code, out)
	}
	var rep web.OptimizeReport
	if err := json.Unmarshal([]byte(out[strings.Index(out, "{"):]), &rep); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if rep.Calls != 2 || rep.From != "2000-01-01" || rep.Items == nil {
		t.Errorf("report %+v", rep)
	}
}

func TestRemoteOptimize(t *testing.T) {
	var gotQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/optimize" || r.Header.Get("Authorization") != "Bearer rt" {
			http.Error(w, "no", http.StatusForbidden)
			return
		}
		gotQuery = r.URL.RawQuery
		_ = json.NewEncoder(w).Encode(web.OptimizeReport{From: "2026-11-01", To: "2026-11-30", SpendUSD: 1234.5,
			SavingsUSD: 200, Calls: 10, Items: []web.Recommendation{
				{ID: "x", Group: web.GroupFix, Title: "Subagents ran on big-model", Detail: "Detail text.",
					Fix: "Use small-model.", SavingsUSD: 200, Basis: web.BasisEstimated},
				{ID: "y", Group: web.GroupFYI, Title: "A session cost a lot", Detail: "More.", Fix: "Look.", SessionUID: "abc"},
			}})
	}))
	defer srv.Close()
	out, code := cli(t, "optimize", "-remote", srv.URL, "-read-token", "rt", "-project", "/p")
	if code != 0 {
		t.Fatalf("remote optimize = %d %s", code, out)
	}
	for _, want := range []string{"2026-11-01 to 2026-11-30", "Spend $1,234.50 over 10 calls", "up to $200.00",
		"Fix now", "save $200.00 (estimated)", "Fix: Use small-model.", "Worth knowing", "Session: abc"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if !strings.Contains(gotQuery, "project=%2Fp") {
		t.Errorf("query %q lost the filter", gotQuery)
	}
}

func TestMoneyAndWrap(t *testing.T) {
	for v, want := range map[float64]string{0: "$0.00", 12.345: "$12.35", 1234567.8: "$1,234,567.80", -1500: "-$1,500.00"} {
		if got := money.Grouped(v, 2); got != want {
			t.Errorf("money(%v) = %q, want %q", v, got, want)
		}
	}
	if got := grouped(12345); got != "12,345" {
		t.Errorf("grouped = %q", got)
	}
	lines := wrapText("one two three four five six seven", 10)
	for _, l := range lines {
		if len(l) > 10 {
			t.Errorf("line %q is longer than 10", l)
		}
	}
	if strings.Join(lines, " ") != "one two three four five six seven" {
		t.Errorf("wrap lost words: %q", lines)
	}
}

package line

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tonym128/dashd/internal/limits"
	"github.com/tonym128/dashd/internal/model"
	"github.com/tonym128/dashd/internal/store"
)

func TestPeriodsAndFields(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "d.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	// Thursday 10 Dec 2026, 10:00: the week began Monday the 7th.
	now := time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)
	add := func(uid, mdl string, at time.Time, cost float64, out int, secs float64) {
		c := model.Call{SessionUID: uid, Agent: model.AgentClaude, Model: mdl, CallKey: at.String() + mdl, Time: at,
			Day: at.Format("2006-01-02"), InputTokens: 1000, OutputTokens: out, TotalTokens: 1000 + out,
			LLMSeconds: secs, CostUSD: cost, Priced: true}
		if err := st.AppendSession(model.SessionWrite{Session: model.Session{UID: uid, Agent: model.AgentClaude}, Calls: []model.Call{c}}); err != nil {
			t.Fatal(err)
		}
	}
	add("a", "anthropic/claude-sonnet-4-5-20250929", now.Add(-time.Hour), 2, 500, 10)
	add("a", "anthropic/claude-sonnet-4-5-20250929", now.Add(-2*time.Hour), 1, 300, 0) // untimed
	add("b", "gpt-5", now.Add(-3*time.Hour), 2, 1000, 20)
	add("c", "gpt-5", now.AddDate(0, 0, -2), 10, 0, 0) // Tuesday: this week
	add("d", "gpt-5", now.AddDate(0, 0, -5), 20, 0, 0) // last week, this month
	sum, err := Compute(context.Background(), st, limits.Config{}, "", now)
	if err != nil {
		t.Fatal(err)
	}
	if sum.Today.Calls != 3 || sum.Today.Sessions != 2 || sum.Today.USD != 5 || sum.Week.USD != 15 || sum.Month.USD != 35 {
		t.Fatalf("periods: today %+v week %+v month %+v", sum.Today, sum.Week, sum.Month)
	}
	// 1500 timed output tokens over 30 seconds: the untimed call is left out.
	if sum.Today.TPS != 50 || sum.Today.TopModel != "anthropic/claude-sonnet-4-5-20250929" || sum.Today.TopModelCalls != 2 {
		t.Errorf("today %+v", sum.Today)
	}

	names, err := ParseFields("today, week ,month,tokens,output,tps,model-share,calls,sessions,burn,limit,session,reset")
	if err != nil {
		t.Fatal(err)
	}
	got := RenderFields(sum, names, " | ", now)
	want := "$5.00 today | $15.00 week | $35.00 month | 4.8k tok | 1.8k out | 50 tok/s | claude-sonnet-4-5 67% | 3 calls | 2 sessions | $0.50/h"
	if got != want {
		t.Errorf("fields:\n got %q\nwant %q", got, want)
	}
	if got := RenderFields(sum, []string{"model", "week-tokens", "month-tokens"}, " · ", now); got != "claude-sonnet-4-5 · 5.8k tok week · 6.8k tok month" {
		t.Errorf("model/tokens: %q", got)
	}
	for _, preset := range []string{"full", "tokens"} {
		text, err := Render(sum, preset, now)
		if err != nil || !strings.Contains(text, "tok") {
			t.Errorf("%s: %q %v", preset, text, err)
		}
	}
	text, err := Render(sum, "{{.TPS}}/{{.Model}}/{{.ModelShare}}/{{.CallsN}}/{{.Burn}}", now)
	if err != nil || text != "50/claude-sonnet-4-5/67%/3/$0.50/h" {
		t.Errorf("template: %q %v", text, err)
	}
	// A summary from an older server, with only today's cost, shows that.
	old := Summary{TodayUSD: 2}
	if got := RenderFields(old, names, " · ", now); got != "$2.00 today" {
		t.Errorf("old server: %q", got)
	}
	if got, _ := Render(old, "full", now); got != "$2.00 today" {
		t.Errorf("old server, full preset: %q", got)
	}
	for _, bad := range []string{"", " , ", "today,nope"} {
		if _, err := ParseFields(bad); err == nil {
			t.Errorf("ParseFields(%q) accepted", bad)
		}
	}
}

func TestFormatting(t *testing.T) {
	for n, want := range map[int64]string{0: "0", 950: "950", 1000: "1k", 12345: "12.3k", 4_500_000: "4.5M", 1_200_000_000: "1.2B"} {
		if got := Count(n); got != want {
			t.Errorf("Count(%d) = %q, want %q", n, got, want)
		}
	}
	for in, want := range map[string]string{
		"anthropic/claude-sonnet-4-5-20250929": "claude-sonnet-4-5",
		"gpt-5":                                "gpt-5",
		"qwen3-coder-30b":                      "qwen3-coder-30b",
		"x-2025092a":                           "x-2025092a",
	} {
		if got := ShortModel(in); got != want {
			t.Errorf("ShortModel(%q) = %q", in, got)
		}
	}
	slow := Summary{TodayUSD: 1, Today: Period{USD: 1, Calls: 1, Sessions: 1, TPS: 4.25, Tokens: 10}}
	if got := RenderFields(slow, []string{"tps"}, "", time.Date(2026, 1, 1, 0, 5, 0, 0, time.UTC)); got != "4.2 tok/s" {
		t.Errorf("slow tps: %q", got)
	}
	if len(FieldNames()) != len(Fields) {
		t.Error("FieldNames")
	}
}

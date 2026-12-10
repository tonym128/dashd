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

func ptr(v float64) *float64 { return &v }

func TestComputeTodaySessionAndLimit(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "d.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	loc := time.FixedZone("x", 10*3600)
	now := time.Date(2026, 12, 10, 9, 0, 0, 0, loc)
	add := func(uid string, at time.Time, cost float64) {
		c := model.Call{SessionUID: uid, Agent: model.AgentClaude, Model: "m", CallKey: at.String(), Time: at,
			Day: at.Format("2006-01-02"), InputTokens: 10, CostUSD: cost, Priced: true}
		if err := st.AppendSession(model.SessionWrite{Session: model.Session{UID: uid, Agent: model.AgentClaude}, Calls: []model.Call{c}}); err != nil {
			t.Fatal(err)
		}
	}
	add("sess-a", now.Add(-time.Hour), 1.5)
	add("laptop::sess-b", now.Add(-30*time.Minute), 2)
	add("sess-a", now.Add(-10*time.Hour), 4) // yesterday, local time

	cfg := limits.Config{Accounts: []limits.Account{{Name: "acct", Agents: []string{"claude"},
		Windows: []limits.Window{{Name: "5-hour", Kind: limits.KindBlock, Hours: 5, LimitUSD: 10}}}}}
	sum, err := Compute(context.Background(), st, cfg, "sess-b", now)
	if err != nil {
		t.Fatal(err)
	}
	if sum.TodayUSD != 3.5 {
		t.Errorf("today %v, want 3.5 (midnight in now's zone)", sum.TodayUSD)
	}
	if sum.SessionUSD == nil || *sum.SessionUSD != 2 {
		t.Errorf("session %v: a machine-prefixed uid must match the bare id", sum.SessionUSD)
	}
	if sum.Limit == nil || sum.Limit.Window != "5-hour" || sum.Limit.Percent != 35 {
		t.Errorf("limit %+v", sum.Limit)
	}

	none, err := Compute(context.Background(), st, limits.Config{}, "nope%", now)
	if err != nil || none.SessionUSD != nil || none.Limit != nil {
		t.Errorf("unknown session / no limits: %+v %v", none, err)
	}
}

func TestTightestPrefersProviderReading(t *testing.T) {
	reset := time.Date(2026, 12, 10, 14, 0, 0, 0, time.UTC)
	got := Tightest([]limits.Status{
		{Account: "a", Window: "5h", Percent: ptr(20), Provider: &limits.Reading{Utilization: 70, ResetsAt: reset}},
		{Account: "a", Window: "week", Percent: ptr(40)},
		{Account: "b", Window: "none"},
	})
	if got == nil || got.Window != "5h" || got.Percent != 70 || !got.Provider || !got.Reset.Equal(reset) {
		t.Errorf("tightest %+v", got)
	}
	if Tightest(nil) != nil {
		t.Error("no windows gave a limit")
	}
}

func TestRenderPresetsAndTemplates(t *testing.T) {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	full := Summary{TodayUSD: 12.345, SessionUSD: ptr(0.5),
		Limit: &Window{Account: "a", Window: "5-hour", Percent: 42.4, Reset: now.Add(80 * time.Minute)}}
	bare := Summary{TodayUSD: 0}
	for _, tc := range []struct {
		s      Summary
		format string
		want   string
	}{
		{full, "", "$12.35 today · $0.50 session · 42% 5-hour"},
		{full, "claude-code", "$12.35 today · $0.50 session · 42% 5-hour (resets 1h20m)"},
		{full, "tmux", "$12.35 42%"},
		{full, "prompt", "$12.35 42%"},
		{bare, "default", "$0.00 today"},
		{full, "{{.Account}}\n{{printf \"%.1f\" .LimitPercent}}", "a 42.4"},
	} {
		got, err := Render(tc.s, tc.format, now)
		if err != nil || got != tc.want {
			t.Errorf("Render(%q) = %q, %v; want %q", tc.format, got, err, tc.want)
		}
	}
	if js, err := Render(bare, "json", now); err != nil || !strings.Contains(js, `"today_usd":0`) {
		t.Errorf("json %q %v", js, err)
	}
	for _, bad := range []string{"{{.Nope}}", "{{"} {
		if _, err := Render(full, bad, now); err == nil {
			t.Errorf("template %q rendered without error", bad)
		}
	}
}

func TestMoneyAndDuration(t *testing.T) {
	for v, want := range map[float64]string{0: "$0.00", 99.994: "$99.99", 150.4: "$150", 12345: "$12.3k"} {
		if got := Money(v); got != want {
			t.Errorf("Money(%v) = %q, want %q", v, got, want)
		}
	}
	for d, want := range map[time.Duration]string{
		45 * time.Minute: "45m", 3 * time.Hour: "3h", 200 * time.Minute: "3h20m",
		52 * time.Hour: "2d4h", 48 * time.Hour: "2d",
	} {
		if got := Duration(d); got != want {
			t.Errorf("Duration(%v) = %q, want %q", d, got, want)
		}
	}
}

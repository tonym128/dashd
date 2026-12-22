package limits

import (
	"strings"
	"testing"
	"time"
)

func TestRoomNeedsACurrentFigure(t *testing.T) {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	pct := func(p float64) *float64 { return &p }
	reading := func(u float64, age, resets time.Duration) *Reading {
		r := &Reading{Provider: "claude", Window: "five_hour", Utilization: u, ObservedAt: now.Add(-age)}
		if resets != 0 {
			r.ResetsAt = now.Add(resets)
		}
		return r
	}
	fresh := now.Add(-time.Minute)
	for _, c := range []struct {
		name   string
		s      Status
		want   string
		source string
		reason string
	}{
		{name: "derived at the level", s: Status{LimitTokens: 100, Percent: pct(50), DataAt: fresh}, want: StateRoom, source: SourceDerived},
		{name: "derived just above", s: Status{LimitTokens: 100, Percent: pct(50.01), DataAt: fresh}, want: StateOver, source: SourceDerived},
		{name: "no block running", s: Status{LimitUSD: 5, Kind: KindBlock, DataAt: fresh}, want: StateRoom, source: SourceDerived},
		{name: "scanner stopped", s: Status{LimitTokens: 100, Percent: pct(1), DataAt: now.Add(-time.Hour)}, want: StateUnknown, reason: "1h0m0s ago"},
		{name: "server says nothing of freshness", s: Status{LimitTokens: 100, Percent: pct(1)}, want: StateUnknown, reason: "how recent"},
		{name: "no limit set", s: Status{Calls: 1, DataAt: fresh}, want: StateUnknown, reason: "no limit"},

		{name: "provider beats derived", s: Status{LimitTokens: 100, Percent: pct(1), DataAt: fresh, Provider: reading(80, time.Minute, time.Hour)}, want: StateOver, source: SourceProvider},
		{name: "provider needs no limit or data", s: Status{Provider: reading(20, time.Minute, time.Hour)}, want: StateRoom, source: SourceProvider},
		{name: "stale provider is not replaced by derived", s: Status{LimitTokens: 100, Percent: pct(1), DataAt: fresh, Provider: reading(20, time.Hour, time.Hour)}, want: StateUnknown, reason: "claude reading"},
		{name: "stale provider without a reset", s: Status{LimitTokens: 100, Percent: pct(1), DataAt: fresh, Provider: reading(0, time.Hour, 0)}, want: StateUnknown},
		{name: "day-old provider, window still running", s: Status{LimitTokens: 100, Percent: pct(1), DataAt: fresh, StaleProvider: reading(95, 30*time.Hour, time.Hour)}, want: StateUnknown},
		{name: "reading from the future", s: Status{Provider: reading(1, -time.Hour, 2*time.Hour)}, want: StateUnknown, reason: "clocks"},
		{name: "small skew is fine", s: Status{Provider: reading(1, -time.Minute, 2*time.Hour)}, want: StateRoom, source: SourceProvider},
		{name: "reset since the reading, no limit", s: Status{Provider: reading(20, time.Minute, -time.Second)}, want: StateUnknown, reason: "has reset since"},
		{name: "reset since the reading, derived", s: Status{LimitTokens: 100, Percent: pct(60), DataAt: fresh, Provider: reading(20, time.Minute, -time.Second)}, want: StateOver, source: SourceDerived},
	} {
		r := c.s.Room(50, now, 15*time.Minute)
		if r.State != c.want || r.Source != c.source || !strings.Contains(r.Reason, c.reason) {
			t.Errorf("%s: got %+v, want %s from %q", c.name, r, c.want, c.source)
		}
		if (r.State == StateUnknown) != (r.Percent == nil) || (r.State == StateUnknown) != (r.Reason != "") {
			t.Errorf("%s: percent and reason do not fit the state: %+v", c.name, r)
		}
	}
}

func TestPercentTextNeverHidesAnExcess(t *testing.T) {
	for p, want := range map[float64]string{50: "50%", 50.01: "50.1%", 82.3: "82.3%", 0: "0%", 100: "100%"} {
		if got := PercentText(p); got != want {
			t.Errorf("PercentText(%v) = %s, want %s", p, got, want)
		}
	}
}

package web

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tonym128/dashd/internal/limits"
)

func TestLimitAlerts(t *testing.T) {
	_, st := newTestServer(t)
	var mu sync.Mutex
	var sent []string
	hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		sent = append(sent, string(b))
		mu.Unlock()
	}))
	defer hook.Close()
	now := time.Now().Truncate(time.Second)
	cfg := NotifierConfig{WebhookURL: hook.URL, LimitThresholds: DefaultLimitThresholds, Now: func() time.Time { return now },
		Limits: limits.Config{Accounts: []limits.Account{
			{Name: "Max", Agents: []string{"claude"}, Windows: []limits.Window{{Name: "day", Kind: limits.KindRolling, Hours: 24, LimitUSD: 10}}},
			{Name: "Pro", Agents: []string{"claude"}, Provider: "claude", Windows: []limits.Window{
				{Name: "5-hour", Kind: limits.KindBlock, Hours: 5, LimitUSD: 1000, ProviderWindow: "five_hour"}}},
		}}}
	pass := func() []string {
		t.Helper()
		mu.Lock()
		before := len(sent)
		mu.Unlock()
		if err := NotifyOnce(context.Background(), st, cfg); err != nil {
			t.Fatal(err)
		}
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), sent[before:]...)
	}

	spend(t, st, "a", "/w/a", now.Add(-time.Hour), 8.5)
	got := pass()
	if len(got) != 1 || !strings.Contains(got[0], "Max day window is at 85%") || strings.Contains(got[0], "provider") {
		t.Fatalf("first crossing: %q", got)
	}
	if got := pass(); len(got) != 0 {
		t.Fatalf("repeated: %q", got)
	}
	spend(t, st, "b", "/w/a", now.Add(-30*time.Minute), 1.2)
	if got := pass(); len(got) != 1 || !strings.Contains(got[0], "is at 97%") {
		t.Fatalf("95%% crossing: %q", got)
	}

	// The provider's reading is used where there is one, and wins.
	if err := st.SaveProviderReadings("box", []limits.Reading{{Provider: "claude", Window: "five_hour", Utilization: 100,
		ResetsAt: now.Add(90 * time.Minute), ObservedAt: now}}); err != nil {
		t.Fatal(err)
	}
	got = pass()
	if len(got) != 1 || !strings.Contains(got[0], "Pro 5-hour window has reached its limit (100%) by the provider's own reading, resets in 1h30m") {
		t.Fatalf("provider: %q", got)
	}

	// A day later the rolling window is empty: it re-arms, and a new
	// crossing alerts again.
	now = now.Add(26 * time.Hour)
	if got := pass(); len(got) != 0 {
		t.Fatalf("after the window emptied: %q", got)
	}
	if v, _ := st.Meta("notify.limit.Max.day"); v != "" {
		t.Fatalf("not re-armed: %q", v)
	}
	spend(t, st, "c", "/w/a", now.Add(-time.Minute), 9)
	if got := pass(); len(got) != 1 || !strings.Contains(got[0], "is at 90%") {
		t.Fatalf("after re-arming: %q", got)
	}
}

func TestParseLimitThresholds(t *testing.T) {
	for in, want := range map[string]int{"": 0, "off": 0, "80": 1, "80, 95,100": 3} {
		got, err := ParseLimitThresholds(in)
		if err != nil || len(got) != want {
			t.Errorf("%q: %v %v", in, got, err)
		}
	}
	for _, bad := range []string{"x", "95,80", "0", "80,80", "-5"} {
		if _, err := ParseLimitThresholds(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/tonym128/dashd/internal/limits"
	"github.com/tonym128/dashd/internal/model"
)

func limitCall(uid, machine, agent string, at time.Time) model.Call {
	return model.Call{SessionUID: uid, Agent: agent, Machine: machine, Model: "claude-sonnet-4-5", CallKey: at.String(),
		Time: at, Day: at.Local().Format("2006-01-02"), InputTokens: 100, OutputTokens: 50, CacheReadTokens: 1000,
		CacheWriteTokens: 10, CostUSD: 0.5, Priced: true}
}

func TestLimitStatusesCombineMachines(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "l.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	for _, s := range []struct{ uid, machine, agent string }{
		{"a", "laptop", "claude"}, {"b", "desk", "claude"}, {"c", "desk", "codex"},
	} {
		calls := []model.Call{limitCall(s.uid, s.machine, s.agent, now.Add(-90*time.Minute)), limitCall(s.uid, s.machine, s.agent, now.Add(-30*time.Minute))}
		if err := st.ReplaceSession(model.SessionWrite{Session: model.Session{UID: s.uid, Agent: s.agent, Machine: s.machine}, Calls: calls}); err != nil {
			t.Fatal(err)
		}
	}
	cfg := limits.Config{Accounts: []limits.Account{{Name: "max", Agents: []string{"claude"}, Provider: limits.ProviderClaude,
		Windows: []limits.Window{{Name: "5-hour", Kind: limits.KindBlock, Hours: 5, LimitTokens: 10000, ProviderWindow: "five_hour"}}}}}

	// The reading is stored once per machine and replaced, not appended.
	for _, u := range []float64{10, 33} {
		if err := st.SaveProviderReadings("laptop", []limits.Reading{{Provider: "claude", Window: "five_hour", Utilization: u,
			ResetsAt: now.Add(time.Hour), ObservedAt: now.Add(-time.Minute)}}); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.SaveProviderReadings("laptop", nil); err != nil {
		t.Fatal(err)
	}

	got, err := st.LimitStatuses(context.Background(), cfg, now)
	if err != nil || len(got) != 1 {
		t.Fatalf("statuses = %+v %v", got, err)
	}
	s := got[0]
	// Both machines' claude calls, not codex: 4 calls of 1160 tokens.
	if s.Calls != 4 || s.Tokens != 4*1160 || s.Cost != 2 {
		t.Fatalf("combined = %d calls %d tokens $%v", s.Calls, s.Tokens, s.Cost)
	}
	if s.Provider == nil || s.Provider.Utilization != 33 || s.Provider.Machine != "laptop" || !s.Provider.ResetsAt.Equal(now.Add(time.Hour)) {
		t.Fatalf("provider = %+v", s.Provider)
	}

	// One machine only, and cache reads left out.
	cfg.Accounts[0].Machines = []string{"desk"}
	cfg.Accounts[0].ExcludeCacheReads = true
	got, err = st.LimitStatuses(context.Background(), cfg, now)
	if err != nil || got[0].Calls != 2 || got[0].Tokens != 2*160 || got[0].Provider != nil {
		t.Fatalf("desk only = %+v %v", got, err)
	}

	// No accounts: nothing measured.
	if got, err := st.LimitStatuses(context.Background(), limits.Config{}, now); err != nil || got != nil {
		t.Fatalf("no accounts = %+v %v", got, err)
	}

	// Renaming a machine carries its readings.
	if _, err := st.RenameMachine("laptop", "laptop2"); err != nil {
		t.Fatal(err)
	}
	rs, err := st.ProviderReadings(context.Background(), now.Add(-time.Hour))
	if err != nil || len(rs) != 1 || rs[0].Machine != "laptop2" {
		t.Fatalf("after rename = %+v %v", rs, err)
	}
	// Old readings are left out.
	if rs, _ := st.ProviderReadings(context.Background(), now); len(rs) != 0 {
		t.Fatalf("stale readings returned: %+v", rs)
	}
}

// TestLimitUsesModels splits one agent's calls into model groups, the way
// Antigravity meters Gemini apart from Claude and GPT.
func TestLimitUsesModels(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "m.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	var calls []model.Call
	for i, m := range []string{"gemini-4-neon", "gemini-4-argon", "claude-opus-5.5", "gpt-6", "gemini_x"} {
		c := limitCall("s", "m", "agy", now.Add(-time.Duration(i+1)*time.Minute))
		c.Model = m
		calls = append(calls, c)
	}
	if err := st.ReplaceSession(model.SessionWrite{Session: model.Session{UID: "s", Agent: "agy", Machine: "m"}, Calls: calls}); err != nil {
		t.Fatal(err)
	}
	count := func(models ...string) int {
		uses, err := st.LimitUses(context.Background(), limits.Account{Agents: []string{"agy"}, Models: models}, now.Add(-time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		return len(uses)
	}
	if n := count(); n != 5 {
		t.Errorf("no filter = %d, want 5", n)
	}
	if n := count("gemini-*"); n != 2 {
		t.Errorf("gemini-* = %d, want 2", n)
	}
	// The prefix is literal: _ is not LIKE's any-character wildcard here.
	if n := count("gemini_*"); n != 1 {
		t.Errorf("gemini_* = %d, want 1", n)
	}
	if n := count("claude-*", "gpt-6"); n != 2 {
		t.Errorf("claude-* and gpt-6 = %d, want 2", n)
	}
}

func TestLimitStatusesSayHowCurrentTheyAre(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "l.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	account := limits.Account{Name: "max", Agents: []string{"claude"}, Provider: limits.ProviderClaude,
		Windows: []limits.Window{{Name: "weekly", Kind: limits.KindRolling, Hours: 168, LimitTokens: 10000, ProviderWindow: "seven_day"}}}
	status := func(machines ...string) limits.Status {
		t.Helper()
		a := account
		a.Machines = machines
		got, err := st.LimitStatuses(ctx, limits.Config{Accounts: []limits.Account{a}}, now)
		if err != nil || len(got) != 1 {
			t.Fatalf("statuses = %+v %v", got, err)
		}
		return got[0]
	}
	at := func(what string, got limits.Status, want time.Time) {
		t.Helper()
		if !got.DataAt.Equal(want) {
			t.Errorf("%s: data at %v, want %v", what, got.DataAt, want)
		}
	}
	scan := func(agent string, when time.Time, msg string) {
		t.Helper()
		if err := st.RecordScanStatus(agent, model.ScanStatus{LastScanAt: when, Error: msg}); err != nil {
			t.Fatal(err)
		}
	}
	beat := func(machine string, when time.Time, msg string) {
		t.Helper()
		if err := st.RecordMachineHeartbeat(Heartbeat{Machine: machine, At: when, Error: msg}); err != nil {
			t.Fatal(err)
		}
	}

	at("empty database", status(), time.Time{})
	scan("codex", now, "")
	at("another agent's scan", status(), time.Time{})
	scan("claude", now.Add(-3*time.Minute), "")
	at("its agent's scan", status(), now.Add(-3*time.Minute))
	beat("laptop", now.Add(-10*time.Minute), "")
	beat("desk", now.Add(-time.Minute), "cannot read logs")
	at("the server's scan does not vouch for a laptop", status("laptop"), now.Add(-10*time.Minute))
	at("a failing machine vouches for nothing", status("desk"), time.Time{})
	scan("claude", now, "permission denied")
	at("a failed scan does not count", status(), now.Add(-10*time.Minute))

	// A reading more than a day old is not shown, but is reported while the
	// window it describes is still running.
	save := func(resets time.Time) {
		t.Helper()
		if err := st.SaveProviderReadings("laptop", []limits.Reading{{Provider: "claude", Window: "seven_day", Utilization: 95,
			ResetsAt: resets, ObservedAt: now.Add(-30 * time.Hour)}}); err != nil {
			t.Fatal(err)
		}
	}
	save(now.Add(time.Hour))
	if s := status(); s.Provider != nil || s.StaleProvider == nil || s.StaleProvider.Utilization != 95 {
		t.Errorf("old reading of a running window = %+v, %+v", s.Provider, s.StaleProvider)
	}
	save(now.Add(-time.Hour))
	if s := status(); s.Provider != nil || s.StaleProvider != nil {
		t.Errorf("old reading of a finished window = %+v, %+v", s.Provider, s.StaleProvider)
	}
}

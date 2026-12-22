package web

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/tonym128/dashd/internal/limits"
	"github.com/tonym128/dashd/internal/notify"
	"github.com/tonym128/dashd/internal/store"
)

// recorder is a channel that keeps what it was sent, or fails.
type recorder struct {
	name string
	down bool
	got  []notify.Message
}

func (r *recorder) Name() string { return r.name }

func (r *recorder) Send(_ context.Context, m notify.Message) error {
	if r.down {
		return errors.New(r.name + " is down")
	}
	r.got = append(r.got, m)
	return nil
}

func (r *recorder) take() []notify.Message {
	got := r.got
	r.got = nil
	return got
}

func TestChannelsFailAndRecoverAlone(t *testing.T) {
	_, st := newTestServer(t)
	now := time.Date(2026, 10, 15, 12, 0, 0, 0, time.Local)
	spend(t, st, "a", "/w/a", now.Add(-time.Hour), 60)
	_ = st.SetBudget(store.Budget{Scope: "project", Name: "/w/a", Monthly: 50})
	hook, ntfy, email := &recorder{name: "webhook"}, &recorder{name: "ntfy", down: true}, &recorder{name: "email"}
	cfg := NotifierConfig{Notifiers: []notify.Notifier{hook, ntfy, email}, DailyBudget: 1, DigestEvery: 24 * time.Hour,
		Now: func() time.Time { return now }}
	pass := func() error { return NotifyOnce(context.Background(), st, cfg) }

	// ntfy is down: its neighbours on both sides still get everything.
	if err := pass(); err == nil || !strings.Contains(err.Error(), "ntfy is down") {
		t.Fatalf("the failure was not reported: %v", err)
	}
	first := hook.take()
	if len(first) != 3 || len(email.take()) != 3 { // daily budget, project budget, digest
		t.Fatalf("webhook got %d messages, want 3: %+v", len(first), first)
	}
	for _, m := range first {
		if m.Title == "" || m.Text == "" {
			t.Errorf("incomplete message %+v", m)
		}
	}
	if d := first[2]; !d.Markdown || !strings.HasPrefix(d.Title, "dashd digest: ") || d.Severity != notify.Info {
		t.Errorf("digest %+v", d)
	}

	// Retrying it does not repeat the others, however often.
	for range 3 {
		_ = pass()
	}
	if len(hook.got)+len(email.got) != 0 {
		t.Fatalf("repeated: %+v %+v", hook.got, email.got)
	}
	// Once back it catches up, once.
	ntfy.down = false
	for range 2 {
		if err := pass(); err != nil {
			t.Fatal(err)
		}
	}
	if len(ntfy.got) != 3 || len(hook.got)+len(email.got) != 0 {
		t.Fatalf("after recovery: ntfy %d, others %d", len(ntfy.got), len(hook.got)+len(email.got))
	}
}

func TestWebhookKeepsItsMarksAcrossTheUpgrade(t *testing.T) {
	_, st := newTestServer(t)
	now := time.Date(2026, 10, 15, 12, 0, 0, 0, time.Local)
	spend(t, st, "a", "/w/a", now.Add(-time.Hour), 60)
	// What an earlier version stored after telling the webhook.
	_ = st.SetMeta("notify.daily_budget", "2026-10-15")
	_ = st.SetMeta("notify.digest_at", now.Add(-time.Hour).Format(time.RFC3339))
	hook, ntfy := &recorder{name: "webhook"}, &recorder{name: "ntfy"}
	cfg := NotifierConfig{Notifiers: []notify.Notifier{hook, ntfy}, DailyBudget: 1, DigestEvery: 24 * time.Hour,
		Now: func() time.Time { return now }}
	if err := NotifyOnce(context.Background(), st, cfg); err != nil {
		t.Fatal(err)
	}
	if len(hook.got) != 0 || len(ntfy.got) != 2 {
		t.Errorf("webhook got %d repeats; the new channel got %d of 2", len(hook.got), len(ntfy.got))
	}
}

func TestForecastIsNotNewsAfterGoingOver(t *testing.T) {
	_, st := newTestServer(t)
	now := time.Date(2026, 10, 15, 12, 0, 0, 0, time.Local)
	spend(t, st, "a", "/w/a", now.AddDate(0, 0, -1), 40)
	_ = st.SetBudget(store.Budget{Scope: "project", Name: "/w/a", Monthly: 50})
	knows, newcomer := &recorder{name: "email"}, &recorder{name: "ntfy"}
	_ = st.SetMeta(channelKey("email", "notify.budget.project./w/a"), "2026-10.over")
	cfg := NotifierConfig{Notifiers: []notify.Notifier{knows, newcomer}, Now: func() time.Time { return now }}
	if err := NotifyOnce(context.Background(), st, cfg); err != nil {
		t.Fatal(err)
	}
	if len(knows.got) != 0 || len(newcomer.got) != 1 || !strings.Contains(newcomer.got[0].Text, "projected") {
		t.Errorf("told already %+v, new %+v", knows.got, newcomer.got)
	}
}

func TestLimitAlertsPerChannel(t *testing.T) {
	_, st := newTestServer(t)
	now := time.Now().Truncate(time.Second)
	up, flaky := &recorder{name: "email"}, &recorder{name: "ntfy", down: true}
	cfg := NotifierConfig{Notifiers: []notify.Notifier{flaky, up}, LimitThresholds: DefaultLimitThresholds,
		Now: func() time.Time { return now },
		Limits: limits.Config{Accounts: []limits.Account{{Name: "Max", Agents: []string{"claude"},
			Windows: []limits.Window{{Name: "day", Kind: limits.KindRolling, Hours: 24, LimitUSD: 10}}}}}}
	pass := func() { _ = NotifyOnce(context.Background(), st, cfg) }

	spend(t, st, "a", "/w/a", now.Add(-time.Hour), 8.5)
	pass()
	pass()
	if got := up.take(); len(got) != 1 || got[0].Severity != notify.Warning {
		t.Fatalf("80%%: %+v", got)
	}
	spend(t, st, "b", "/w/a", now.Add(-30*time.Minute), 2)
	flaky.down = false
	pass()
	pass()
	// Both hear of the limit; the one that missed 80% is not sent it late.
	for _, r := range []*recorder{up, flaky} {
		if got := r.take(); len(got) != 1 || got[0].Severity != notify.Critical {
			t.Fatalf("%s at the limit: %+v", r.name, got)
		}
	}
	// The window empties, which re-arms every channel.
	now = now.Add(48 * time.Hour)
	pass()
	spend(t, st, "c", "/w/a", now.Add(-time.Hour), 9)
	pass()
	if len(up.got) != 1 || len(flaky.got) != 1 {
		t.Errorf("after a reset: %d and %d alerts, want 1 each", len(up.got), len(flaky.got))
	}
}

// A budget changed in the dashboard may alert again, on every channel and not
// only the webhook; marks for anything else stay.
func TestChangedBudgetAlertsEveryChannelAgain(t *testing.T) {
	_, st := newTestServer(t)
	now := time.Date(2026, 10, 15, 12, 0, 0, 0, time.Local)
	spend(t, st, "a", "/w/a", now.Add(-time.Hour), 60)
	_ = st.SetBudget(store.Budget{Scope: "project", Name: "/w/a", Monthly: 50})
	channels := []*recorder{{name: "webhook"}, {name: "ntfy"}, {name: "email"}}
	cfg := NotifierConfig{Now: func() time.Time { return now }}
	for _, c := range channels {
		cfg.Notifiers = append(cfg.Notifiers, c)
	}
	pass := func(step string, want int) {
		t.Helper()
		if err := NotifyOnce(context.Background(), st, cfg); err != nil {
			t.Fatal(err)
		}
		for _, c := range channels {
			if got := c.take(); len(got) != want {
				t.Errorf("%s: %s got %d messages, want %d: %+v", step, c.name, len(got), want, got)
			}
		}
	}
	set := func(was, limit float64) {
		t.Helper()
		if ok, err := st.SetSoftBudget(store.SoftDay, was, limit); !ok || err != nil {
			t.Fatalf("set the budget to %v: %v %v", limit, ok, err)
		}
	}
	set(0, 10)
	pass("first budget", 2) // it and the project's
	pass("nothing new", 0)
	set(10, 20)
	pass("changed", 1)
	pass("nothing new again", 0)
}

package plans

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tonym128/dashd/internal/limits"
	"github.com/tonym128/dashd/internal/model"
	"github.com/tonym128/dashd/internal/store"
)

// now is mid-December, so the default comparison is September to November.
var now = time.Date(2026, 12, 15, 12, 0, 0, 0, time.Local)

func openStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "d.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

type use struct {
	agent, machine, dev string
	at                  time.Time
	cost                float64
	unpriced            bool
}

func add(t *testing.T, st *store.Store, uses ...use) {
	t.Helper()
	for _, u := range uses {
		if u.machine == "" {
			u.machine = "box"
		}
		uid := fmt.Sprintf("%s-%s-%s-%d-%v", u.agent, u.machine, u.dev, u.at.UnixNano(), u.unpriced)
		if err := st.ReplaceSession(model.SessionWrite{
			Session: model.Session{UID: uid, Agent: u.agent, Machine: u.machine, Project: "/p", Developer: u.dev},
			Calls: []model.Call{{SessionUID: uid, CallKey: "k", Agent: u.agent, Machine: u.machine, Project: "/p", Model: "m",
				Time: u.at, Day: u.at.Format("2006-01-02"), InputTokens: 1000, TotalTokens: 1000, CostUSD: u.cost, Priced: !u.unpriced}},
		}); err != nil {
			t.Fatal(err)
		}
	}
}

// monthly is one call on the 1st and one on the 10th of each month from
// September to December, each costing half of cost.
func monthly(agent string, cost float64) []use {
	var out []use
	for m := time.September; m <= time.December; m++ {
		for _, d := range []int{1, 10} {
			out = append(out, use{agent: agent, at: time.Date(2026, m, d, 10, 0, 0, 0, time.Local), cost: cost / 2})
		}
	}
	return out
}

func advise(t *testing.T, st *store.Store, in Inputs) Advice {
	t.Helper()
	if in.Catalogue.Plans == nil {
		in.Catalogue = Default()
	}
	in.Now = now
	adv, err := Advise(context.Background(), st, in)
	if err != nil {
		t.Fatal(err)
	}
	return adv
}

func only(t *testing.T, adv Advice) Subscription {
	t.Helper()
	if len(adv.Subscriptions) != 1 {
		t.Fatalf("%d subscriptions, want 1: %+v", len(adv.Subscriptions), adv.Subscriptions)
	}
	return adv.Subscriptions[0]
}

func option(t *testing.T, s Subscription, id string) Option {
	t.Helper()
	for _, o := range s.Options {
		if o.ID == id {
			return o
		}
	}
	t.Fatalf("no option %q in %+v", id, s.Options)
	return Option{}
}

func claudeAccount(plan string, usd5h, usdWeek float64) limits.Config {
	return limits.Config{Accounts: []limits.Account{{Name: "mine", Plan: plan, Agents: []string{"claude"}, Provider: "claude",
		Windows: []limits.Window{
			{Name: "5-hour", Kind: limits.KindBlock, Hours: 5, LimitUSD: usd5h, ProviderWindow: "five_hour"},
			{Name: "weekly", Kind: limits.KindFixed, Hours: 168, Anchor: now, LimitUSD: usdWeek, ProviderWindow: "seven_day"},
		}}}}
}

// Every built-in price must be one a reader can check.
func TestEveryBuiltInPriceIsSourcedAndDated(t *testing.T) {
	c := Default()
	if err := c.validate(); err != nil {
		t.Fatal(err)
	}
	for _, p := range c.Plans {
		if !strings.HasPrefix(p.Source, "https://") || p.Checked == "" {
			t.Errorf("%s has source %q, checked %q", p.ID, p.Source, p.Checked)
		}
		for _, n := range append([]string{p.Name}, p.Aliases...) {
			if got := c.match(p.Provider, n); got == nil || got.ID != p.ID {
				t.Errorf("%q finds %+v, want %s", n, got, p.ID)
			}
		}
	}
	if p := c.match("Claude", "Max 20x"); p != nil {
		t.Errorf("a plan the table does not hold matched %s", p.ID)
	}
}

func TestUserFileOverridesTheTable(t *testing.T) {
	load := func(body string) (Catalogue, error) {
		path := filepath.Join(t.TempDir(), "plans.json")
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return Load(path)
	}
	c, err := load(`{"plans":[{"id":"claude-max","monthly_usd":110},{"id":"claude-ultra","remove":true},
		{"id":"acme","provider":"Acme","name":"Acme One","monthly_usd":5,"agents":["pi"]}]}`)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]Plan{}
	for _, p := range c.Plans {
		got[p.ID] = p
	}
	m := got["claude-max"]
	if m.MonthlyUSD != 110 || !m.User || m.Source != "" || m.Checked != "" || m.Multiples[sevenDay] != 5 {
		t.Errorf("the page still vouches for a user's price: %+v", m)
	}
	if _, ok := got["claude-ultra"]; ok || got["acme"].MonthlyUSD != 5 || len(c.Plans) != len(Default().Plans) {
		t.Errorf("catalogue %+v", c.Plans)
	}
	for name, body := range map[string]string{
		"unknown field":    `{"plans":[{"id":"x","allowance_tokens":5}]}`,
		"no id":            `{"plans":[{"name":"x"}]}`,
		"remove unknown":   `{"plans":[{"id":"x","remove":true}]}`,
		"no price":         `{"plans":[{"id":"x","provider":"X","name":"X","agents":["pi"]}]}`,
		"script source":    `{"plans":[{"id":"claude-pro","source":"javascript:alert(1)"}]}`,
		"bad date":         `{"plans":[{"id":"claude-pro","checked":"yesterday"}]}`,
		"bad window":       `{"plans":[{"id":"claude-pro","multiples":{"month":2}}]}`,
		"agent of another": `{"plans":[{"id":"x","provider":"X","name":"X","monthly_usd":1,"agents":["claude"]}]}`,
	} {
		if _, err := load(body); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := Load(filepath.Join(t.TempDir(), "missing.json")); err == nil {
		t.Error("a missing file was accepted")
	}
}

func TestOnlyWholeMonthsAreCompared(t *testing.T) {
	st := openStore(t)
	add(t, st, monthly("codex", 12)...)
	add(t, st, use{agent: "codex", at: time.Date(2026, 8, 5, 10, 0, 0, 0, time.Local), cost: 500})
	s := only(t, advise(t, st, Inputs{}))
	if s.CompleteMonths != 3 || s.PayPerTokenUSD != 36 || len(s.Months) != 4 || s.Months[3].Complete || s.Months[3].Partial == "" {
		t.Errorf("%+v", s)
	}
	// $12 a month is less than any plan costs, so its cheapness needs no evidence.
	if s.Verdict.Status != StatusOK || s.Verdict.Cheapest != PayPerToken || len(s.Verdict.PossiblyCheaper) != 0 {
		t.Errorf("verdict %+v", s.Verdict)
	}
}

func TestAMonthHistoryStartsInIsNotCompared(t *testing.T) {
	st := openStore(t)
	add(t, st, use{agent: "claude", at: time.Date(2026, 11, 12, 9, 0, 0, 0, time.Local), cost: 300})
	s := only(t, advise(t, st, Inputs{}))
	if s.CompleteMonths != 0 || s.Verdict.Status != StatusLittleHistory || s.Verdict.Cheapest != "" {
		t.Errorf("%+v", s.Verdict)
	}
	if !strings.Contains(s.Months[0].Partial, "12 November") {
		t.Errorf("months %+v", s.Months)
	}
	for _, o := range s.Options {
		if o.TotalUSD != 0 {
			t.Errorf("%s has a total of %v over no months", o.ID, o.TotalUSD)
		}
	}
}

// With no evidence, a cheaper plan is a possibility and never the answer.
func TestUnknownFitIsNeverCheapest(t *testing.T) {
	for _, agent := range []string{"claude", "codex", "agy", "copilot"} {
		st := openStore(t)
		add(t, st, monthly(agent, 300)...)
		s := only(t, advise(t, st, Inputs{}))
		for _, o := range s.Options {
			if o.ID != PayPerToken && (o.Fit != FitUnknown || o.FitReason == "") {
				t.Errorf("%s: %s is %q (%s) with nothing to go on", agent, o.ID, o.Fit, o.FitReason)
			}
		}
		if s.Verdict.Cheapest != PayPerToken || len(s.Verdict.PossiblyCheaper) == 0 || !strings.Contains(s.Verdict.Detail, "unknown") {
			t.Errorf("%s: %+v", agent, s.Verdict)
		}
	}
}

func TestConfiguredLimitsScaleByThePublishedMultiple(t *testing.T) {
	st := openStore(t)
	add(t, st, monthly("claude", 300)...) // $150 in one 5-hour block and week
	// On Max with $500 blocks and $1,000 weeks, Pro would have $100 and $200:
	// over in the block, though the week fits.
	s := only(t, advise(t, st, Inputs{Limits: claudeAccount("Max 5x", 500, 1000)}))
	if o := option(t, s, "claude-pro"); o.Fit != FitNo || !strings.Contains(o.FitReason, "150%") {
		t.Errorf("Pro: %+v", o)
	}
	if o := option(t, s, "claude-max"); !o.Current || o.Fit != FitCurrent {
		t.Errorf("Max: %+v", o)
	}
	if o := option(t, s, "claude-ultra"); o.Fit != FitYes {
		t.Errorf("Ultra: %+v", o)
	}
	if s.Verdict.Cheapest != "claude-max" || len(s.Verdict.PossiblyCheaper) != 0 {
		t.Errorf("verdict %+v", s.Verdict)
	}

	// Room to spare on both windows: Pro would have done.
	s = only(t, advise(t, st, Inputs{Limits: claudeAccount("Max 5x", 5000, 10000)}))
	if s.Verdict.Cheapest != "claude-pro" || option(t, s, "claude-pro").Fit != FitYes {
		t.Errorf("verdict %+v", s.Verdict)
	}
	// About the allowance is too close to call.
	s = only(t, advise(t, st, Inputs{Limits: claudeAccount("Max 5x", 750, 10000)}))
	if o := option(t, s, "claude-pro"); o.Fit != FitUnknown || !strings.Contains(o.FitReason, "too close") {
		t.Errorf("Pro at its limit: %+v", o)
	}
	// Ultra publishes no 5-hour multiple, so Pro's block cannot be scaled.
	s = only(t, advise(t, st, Inputs{Limits: claudeAccount("Ultra", 5000, 100000)}))
	if o := option(t, s, "claude-pro"); o.Fit != FitUnknown {
		t.Errorf("Pro from Ultra: %+v", o)
	}
	// A plan the table does not know has no multiple to scale from.
	s = only(t, advise(t, st, Inputs{Limits: claudeAccount("Max 20x", 5000, 10000)}))
	if o := option(t, s, "claude-pro"); o.Fit != FitUnknown {
		t.Errorf("Pro from an unknown plan: %+v", o)
	}
}

func TestProviderReadingGivesTheAllowance(t *testing.T) {
	reading := func(st *store.Store, pct float64) {
		t.Helper()
		var rs []limits.Reading
		for _, w := range []struct {
			name  string
			hours time.Duration
		}{{"five_hour", 5}, {"seven_day", 168}} {
			rs = append(rs, limits.Reading{Provider: "claude", Window: w.name, Utilization: pct,
				ResetsAt: now.Add(w.hours*time.Hour - 2*time.Hour), ObservedAt: now})
		}
		if err := st.SaveProviderReadings("box", rs); err != nil {
			t.Fatal(err)
		}
	}
	st := openStore(t)
	add(t, st, monthly("claude", 60)...)
	add(t, st, use{agent: "claude", at: now.Add(-time.Hour), cost: 50}) // in the window being read
	cfg := claudeAccount("Pro", 0, 0)
	reading(st, 50) // $50 is 50%: $100 a window on Pro
	s := only(t, advise(t, st, Inputs{Limits: cfg}))
	if o := option(t, s, "claude-max"); o.Fit != FitYes || !strings.Contains(o.FitReason, "reading of 50%") {
		t.Errorf("%+v", o)
	}
	cfg.Accounts[0].Plan = "Max"
	s = only(t, advise(t, st, Inputs{Limits: cfg})) // $20 a window on Pro
	if o := option(t, s, "claude-pro"); o.Fit != FitNo {
		t.Errorf("%+v", o)
	}
	reading(st, 4) // too low to divide by
	s = only(t, advise(t, st, Inputs{Limits: cfg}))
	if o := option(t, s, "claude-pro"); o.Fit != FitUnknown {
		t.Errorf("%+v", o)
	}
}

func TestUnpricedCallsWeakenTheClaims(t *testing.T) {
	st := openStore(t)
	add(t, st, monthly("claude", 10)...)
	add(t, st, use{agent: "claude", at: time.Date(2026, 10, 3, 9, 0, 0, 0, time.Local), unpriced: true})
	s := only(t, advise(t, st, Inputs{Limits: claudeAccount("Max", 5000, 10000)}))
	if s.UnpricedCalls != 1 || s.Verdict.Cheapest == PayPerToken {
		t.Errorf("a total that is too low was called cheapest: %+v", s.Verdict)
	}
	if o := option(t, s, "claude-pro"); o.Fit != FitUnknown {
		t.Errorf("a dollar share missing calls was trusted: %+v", o)
	}
	if !strings.Contains(strings.Join(s.Notes, " "), "no known price") {
		t.Errorf("notes %v", s.Notes)
	}
}

func TestTheUsersOwnFeeIsUsed(t *testing.T) {
	st := openStore(t)
	add(t, st, monthly("claude", 300)...)
	set := func(name string, fee float64) {
		t.Helper()
		if err := st.SetPlan(store.Plan{Name: name, Agent: "claude", Monthly: fee}); err != nil {
			t.Fatal(err)
		}
	}
	set("Claude Max", 112)
	s := only(t, advise(t, st, Inputs{}))
	if o := option(t, s, "claude-max"); !o.Current || o.TotalUSD != 336 || o.Source != "" {
		t.Errorf("%+v", o)
	}
	if s.Verdict.Cheapest != "claude-max" || !strings.Contains(s.Verdict.Detail, "plan you have") {
		t.Errorf("%+v", s.Verdict)
	}
	// Twice the table's fee is another plan under the same name.
	set("Claude Max", 200)
	s = only(t, advise(t, st, Inputs{}))
	if o := option(t, s, "current"); o.TotalUSD != 600 || option(t, s, "claude-max").Current {
		t.Errorf("%+v", s.Options)
	}
	// Two plans are two fees.
	set("Second", 20)
	s = only(t, advise(t, st, Inputs{}))
	if o := option(t, s, "current"); o.MonthlyUSD != 220 {
		t.Errorf("%+v", o)
	}
}

func TestProvidersAndAccountsAreComparedApart(t *testing.T) {
	st := openStore(t)
	add(t, st, monthly("claude", 30)...)
	add(t, st, monthly("codex", 20)...)
	add(t, st, monthly("pi", 10)...)
	for m := time.September; m <= time.November; m++ {
		add(t, st, use{agent: "claude", machine: "work", at: time.Date(2026, m, 1, 9, 0, 0, 0, time.Local), cost: 90})
	}
	cfg := claudeAccount("Pro", 100, 100)
	home := cfg.Accounts[0]
	home.Name, home.Machines = "home", []string{"box"}
	work := cfg.Accounts[0]
	work.Name, work.Machines = "work", []string{"work"}
	cfg.Accounts = []limits.Account{home, work}
	if err := st.SetPlan(store.Plan{Name: "work", Agent: "claude", Monthly: 20}); err != nil {
		t.Fatal(err)
	}
	got := map[string]Subscription{}
	for _, s := range advise(t, st, Inputs{Limits: cfg}).Subscriptions {
		got[s.Name] = s
	}
	if len(got) != 4 || got["Claude · home"].PayPerTokenUSD != 90 || got["Claude · work"].PayPerTokenUSD != 270 ||
		got["ChatGPT"].PayPerTokenUSD != 60 || got["pi"].Verdict.Status != StatusNoPlans {
		t.Fatalf("%+v", got)
	}
	if !option(t, got["Claude · work"], "current").Current {
		t.Error("the plan did not go to the account it names")
	}
	// A plan that names neither account is reported, not guessed at.
	if err := st.SetPlan(store.Plan{Name: "Claude Pro", Agent: "claude", Monthly: 20}); err != nil {
		t.Fatal(err)
	}
	cfg.Accounts[0].Plan, cfg.Accounts[1].Plan = "", ""
	for _, s := range advise(t, st, Inputs{Limits: cfg}).Subscriptions {
		if s.Provider == "Claude" && !strings.Contains(strings.Join(s.Notes, " "), "cannot tell which") {
			t.Errorf("%s: %v", s.Name, s.Notes)
		}
	}
	// Accounts that share a machine cannot be told apart.
	cfg.Accounts[1].Machines = nil
	n := 0
	for _, s := range advise(t, st, Inputs{Limits: cfg}).Subscriptions {
		if s.Provider == "Claude" {
			n++
			if option(t, s, "claude-max").Fit != FitUnknown {
				t.Error("a fit was claimed for two accounts at once")
			}
		}
	}
	if n != 1 {
		t.Errorf("%d Claude subscriptions, want 1", n)
	}
}

func TestPartOfTheUsageGetsNoVerdict(t *testing.T) {
	st := openStore(t)
	add(t, st, monthly("claude", 300)...)
	add(t, st, monthly("codex", 300)...)
	for name, f := range map[string]store.Filter{"model": {Models: []string{"m"}}, "project": {Projects: []string{"/p"}}, "machine": {Machines: []string{"box"}}} {
		for _, s := range advise(t, st, Inputs{Filter: f}).Subscriptions {
			if s.Verdict.Status != StatusFiltered || s.Verdict.Cheapest != "" {
				t.Errorf("%s filter: %+v", name, s.Verdict)
			}
		}
	}
	// One program is a whole subscription.
	if s := only(t, advise(t, st, Inputs{Filter: store.Filter{Agents: []string{"claude"}}})); s.Verdict.Status != StatusOK {
		t.Errorf("%+v", s.Verdict)
	}
}

func TestSeveralPeopleAreNotOneSubscription(t *testing.T) {
	st := openStore(t)
	for _, dev := range []string{"alice", "bob"} {
		for m := time.September; m <= time.November; m++ {
			add(t, st, use{agent: "claude", dev: dev, at: time.Date(2026, m, 1, 9, 0, 0, 0, time.Local), cost: 100})
		}
	}
	adv := advise(t, st, Inputs{Limits: claudeAccount("Pro", 9000, 9000)})
	if s := only(t, adv); s.Verdict.Status != StatusSeveralPeople || s.Verdict.Cheapest != "" {
		t.Errorf("%+v", s.Verdict)
	}
	if o := option(t, only(t, adv), "claude-max"); o.Fit != FitUnknown {
		t.Errorf("two people's usage was held to one account's limit: %+v", o)
	}
	if strings.Contains(fmt.Sprintf("%+v", adv), "alice") {
		t.Error("a developer is named")
	}
	s := only(t, advise(t, st, Inputs{Filter: store.Filter{Developers: []string{"alice"}}, Limits: claudeAccount("Pro", 9000, 9000)}))
	if s.Verdict.Status != StatusOK || s.PayPerTokenUSD != 300 || option(t, s, "claude-max").Fit != FitUnknown {
		t.Errorf("%+v", s)
	}
}

func TestUndatedCallsAreCountedApart(t *testing.T) {
	st := openStore(t)
	add(t, st, use{agent: "claude", cost: 5})
	adv := advise(t, st, Inputs{})
	if adv.UndatedCalls != 1 || len(adv.Subscriptions) != 0 {
		t.Errorf("%+v", adv)
	}
}

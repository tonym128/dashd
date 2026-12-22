package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/tonym128/dashd/internal/limits"
	"github.com/tonym128/dashd/internal/money"
	"github.com/tonym128/dashd/internal/notify"
	"github.com/tonym128/dashd/internal/store"
)

// ---------------------------------------------------------------- tags

// Tags maps a tag — a client, team or cost centre — to the project path
// prefixes that belong to it. A project may carry several tags.
type Tags map[string][]string

// LoadTags reads a JSON object of tag -> [prefix, ...]. An empty path yields no
// tags.
func LoadTags(path string) (Tags, error) {
	if path == "" {
		return nil, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("-tags-file: %w", err)
	}
	var t Tags
	if err := json.Unmarshal(data, &t); err != nil {
		return nil, fmt.Errorf("-tags-file %s: %w", path, err)
	}
	return t, nil
}

// Match reports whether project belongs to tag.
func (t Tags) Match(tag, project string) bool {
	for _, prefix := range t[tag] {
		if prefix != "" && strings.HasPrefix(project, prefix) {
			return true
		}
	}
	return false
}

// Names returns the tags, sorted.
func (t Tags) Names() []string {
	out := make([]string, 0, len(t))
	for k := range t {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// ProjectsFor expands tags into the matching projects from all.
func (t Tags) ProjectsFor(tags []string, all []string) []string {
	var out []string
	for _, p := range all {
		for _, tag := range tags {
			if t.Match(tag, p) {
				out = append(out, p)
				break
			}
		}
	}
	return out
}

// tagsJSON rolls per-project cost up by tag.
func tagsJSON(t Tags, projects []store.ProjectStat, totalCost float64) []map[string]any {
	if len(t) == 0 {
		return []map[string]any{}
	}
	type agg struct {
		cost            float64
		calls, sessions int
		projects        map[string]bool
	}
	by := map[string]*agg{}
	for _, name := range t.Names() {
		by[name] = &agg{projects: map[string]bool{}}
	}
	var untaggedCost float64
	var untaggedCalls, untaggedSessions int
	untagged := map[string]bool{}
	for _, p := range projects {
		matched := false
		for name, a := range by {
			if t.Match(name, p.Project) {
				a.cost += p.Cost
				a.calls += p.Calls
				a.sessions += p.Sessions
				a.projects[p.Project] = true
				matched = true
			}
		}
		if !matched {
			untaggedCost += p.Cost
			untaggedCalls += p.Calls
			untaggedSessions += p.Sessions
			untagged[p.Project] = true
		}
	}
	out := make([]map[string]any, 0, len(by)+1)
	row := func(name string, cost float64, calls, sessions, nproj int) map[string]any {
		pct := 0.0
		if totalCost > 0 {
			pct = cost / totalCost * 100
		}
		perSession := 0.0
		if sessions > 0 {
			perSession = cost / float64(sessions)
		}
		return map[string]any{"tag": name, "cost": cost, "calls": calls, "sessions": sessions,
			"projects": nproj, "pct": pct, "per_session": perSession}
	}
	for _, name := range t.Names() {
		a := by[name]
		out = append(out, row(name, a.cost, a.calls, a.sessions, len(a.projects)))
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i]["cost"].(float64) > out[j]["cost"].(float64) })
	if len(untagged) > 0 {
		out = append(out, row("(untagged)", untaggedCost, untaggedCalls, untaggedSessions, len(untagged)))
	}
	return out
}

// ---------------------------------------------------------------- forecast

// forecast projects month-end spend from two run rates: the month so far and
// the last seven days. Their spread is the band, which says how much the
// projection depends on which pace continues.
type forecast struct {
	MTD       float64
	Projected float64
	Low       float64
	High      float64
	DaysLeft  int
	OK        bool
}

func monthForecast(burn []burnWindow, now time.Time) forecast {
	var mtd, last7 burnWindow
	for _, b := range burn {
		switch b.Label {
		case "Month to date":
			mtd = b
		case "Last 7 days":
			last7 = b
		}
	}
	if mtd.Days == 0 || mtd.Cost <= 0 {
		return forecast{}
	}
	today := localDay(now)
	daysInMonth := time.Date(today.Year(), today.Month()+1, 0, 0, 0, 0, 0, time.Local).Day()
	left := daysInMonth - today.Day()
	rateMTD := mtd.Cost / float64(mtd.Days)
	rate7 := rateMTD
	if last7.Days > 0 {
		rate7 = last7.Cost / float64(last7.Days)
	}
	lo, hi := min(rateMTD, rate7), max(rateMTD, rate7)
	return forecast{
		MTD:       mtd.Cost,
		Projected: mtd.Cost + float64(left)*(rateMTD+rate7)/2,
		Low:       mtd.Cost + float64(left)*lo,
		High:      mtd.Cost + float64(left)*hi,
		DaysLeft:  left,
		OK:        true,
	}
}

func forecastCard(f forecast, monthlyBudget float64) burnCard {
	c := burnCard{
		Label:      "Projected month",
		Value:      usd(f.Projected),
		Detail:     fmt.Sprintf("range %s–%s · %d days left", money.Grouped(f.Low, 2), money.Grouped(f.High, 2), f.DaysLeft),
		Delta:      "forecast",
		DeltaClass: "burn-flat",
	}
	if monthlyBudget > 0 {
		pct := f.Projected / monthlyBudget * 100
		c.Delta = fmt.Sprintf("%.0f%% of budget", pct)
		switch {
		case pct > 100:
			c.DeltaClass = "burn-up"
		default:
			c.DeltaClass = "burn-down"
		}
	}
	return c
}

// ---------------------------------------------------------------- cache savings

// cacheSavings estimates what cache reads saved: each cached token priced at
// the model's input rate, minus what it was actually billed at the cache-read
// rate. Models without a known rate contribute nothing.
func cacheSavings(models []store.ModelStat, price PriceFunc) float64 {
	if price == nil {
		return 0
	}
	// The rollup has no dates, so savings are valued at today's rates.
	var saved float64
	now := time.Now().Unix()
	for _, m := range models {
		if m.CacheReadTokens <= 0 {
			continue
		}
		// Priced per thousand and scaled: the whole rollup as one prompt would
		// select a long-prompt tier no single call reached.
		asInput, ok1 := price(m.Model, 1000, 0, 0, 0, 0, now)
		asCache, ok2 := price(m.Model, 0, 0, 1000, 0, 0, now)
		if ok1 && ok2 && asInput > asCache {
			saved += (asInput - asCache) * float64(m.CacheReadTokens) / 1000
		}
	}
	return saved
}

// ---------------------------------------------------------------- digest

// DigestOptions configures BuildDigest.
type DigestOptions struct {
	Filter        store.Filter
	Days          int
	DailyBudget   float64
	MonthlyBudget float64
	Now           time.Time
}

// BuildDigest renders a Markdown summary of the last Days days: spend against
// the period before, top projects and models, the month forecast, budget
// status and the actionable insights.
func BuildDigest(ctx context.Context, st *store.Store, o DigestOptions) (string, error) {
	if o.Days <= 0 {
		o.Days = 7
	}
	if o.Now.IsZero() {
		o.Now = time.Now()
	}
	end := localDay(o.Now).AddDate(0, 0, 1).Add(-time.Second)
	start := localDay(o.Now).AddDate(0, 0, -(o.Days - 1))
	priorEnd := start.Add(-time.Second)
	priorStart := start.AddDate(0, 0, -o.Days)

	cur := o.Filter
	cur.DateFrom, cur.DateTo = &start, &end
	prior := o.Filter
	prior.DateFrom, prior.DateTo = &priorStart, &priorEnd
	undated := o.Filter
	undated.DateFrom, undated.DateTo = nil, nil

	var (
		tot, priorTot store.Totals
		projects      []store.ProjectStat
		models        []store.ModelStat
		daily         []store.DayBucket
		sig           store.InsightSignals
		notes         []store.ChartNote
	)
	err := st.ReadTx(ctx, func(tx *store.Store) error {
		var err error
		if tot, err = tx.Totals(ctx, cur); err != nil {
			return err
		}
		if priorTot, err = tx.Totals(ctx, prior); err != nil {
			return err
		}
		if projects, err = tx.Projects(ctx, cur); err != nil {
			return err
		}
		if models, err = tx.Models(ctx, cur); err != nil {
			return err
		}
		if daily, err = tx.Daily(ctx, undated); err != nil {
			return err
		}
		if notes, err = tx.ChartNotes(ctx); err != nil {
			return err
		}
		sig, err = tx.InsightSignals(ctx, cur, tot)
		return err
	})
	if err != nil {
		return "", err
	}
	burn := burnWindows(daily, o.Now)
	fc := monthForecast(burn, o.Now)

	var b strings.Builder
	fmt.Fprintf(&b, "## dashd digest: %s – %s\n\n", start.Format("Jan 2"), end.Format("Jan 2, 2006"))
	delta := "no spend in the prior period"
	if priorTot.Cost > 0 {
		delta = fmt.Sprintf("%+.0f%% vs the %d days before (%s)", (tot.Cost-priorTot.Cost)/priorTot.Cost*100, o.Days, money.Grouped(priorTot.Cost, 2))
	}
	fmt.Fprintf(&b, "**Spend:** %s over %d days (%s)\n", money.Grouped(tot.Cost, 2), o.Days, delta)
	fmt.Fprintf(&b, "**Activity:** %s calls · %s sessions · %s tokens\n", groupInt64(int64(tot.Calls)), groupInt64(int64(tot.Sessions)), formatCompact(tot.TotalTokens))
	if fc.OK {
		fmt.Fprintf(&b, "**Month forecast:** %s (range %s–%s, %s so far)\n", money.Grouped(fc.Projected, 2), money.Grouped(fc.Low, 2), money.Grouped(fc.High, 2), money.Grouped(fc.MTD, 2))
	}
	if o.MonthlyBudget > 0 && fc.OK {
		fmt.Fprintf(&b, "**Monthly budget:** %s — projected %.0f%%\n", money.Grouped(o.MonthlyBudget, 2), fc.Projected/o.MonthlyBudget*100)
	}
	if tot.UnpricedCalls > 0 {
		fmt.Fprintf(&b, "**Unpriced calls:** %s (not in the totals)\n", money.Count(tot.UnpricedCalls))
	}

	sort.Slice(projects, func(i, j int) bool { return projects[i].Cost > projects[j].Cost })
	if len(projects) > 0 {
		b.WriteString("\n### Top projects\n")
		for i, p := range projects {
			if i == 5 {
				break
			}
			fmt.Fprintf(&b, "- %s — %s (%s sessions)\n", displayProject(p.Project), money.Grouped(p.Cost, 2), money.Count(p.Sessions))
		}
	}
	if len(models) > 0 {
		b.WriteString("\n### Top models\n")
		for i, m := range models {
			if i == 5 {
				break
			}
			fmt.Fprintf(&b, "- %s — %s (%s calls)\n", m.Model, money.Grouped(m.Cost, 2), groupInt64(int64(m.Calls)))
		}
	}
	insights := BuildInsightsWithBudgets(sig, tot, burn, o.DailyBudget, o.MonthlyBudget)
	var actionable []Insight
	for _, in := range insights {
		if in.Severity != "info" {
			actionable = append(actionable, in)
		}
	}
	if len(actionable) > 0 {
		b.WriteString("\n### Worth a look\n")
		for _, in := range actionable {
			fmt.Fprintf(&b, "- **%s** — %s\n", in.Headline, in.Detail)
		}
	}
	b.WriteString(digestNotes(notes, cur))
	return b.String(), nil
}

func displayProject(p string) string {
	if p == "" {
		return "(no project)"
	}
	base := filepath.Base(p)
	if base == "." || base == "/" {
		return p
	}
	return base
}

// ---------------------------------------------------------------- notifier

// NotifierConfig configures RunNotifier.
type NotifierConfig struct {
	// WebhookURL and Notifiers are where alerts and digests go; any mix will
	// do. Client is the webhook's.
	WebhookURL string
	Notifiers  []notify.Notifier
	// The budgets set by flag; one of 0 uses the dashboard's, read each pass.
	DailyBudget   float64
	MonthlyBudget float64
	// Tags resolves tag budgets.
	Tags Tags
	// DigestEvery sends a digest covering the same span on this interval.
	DigestEvery time.Duration
	// Limits are the plan-limit windows to watch, and LimitThresholds the
	// percentages that alert, ascending; none disables limit alerts.
	Limits          limits.Config
	LimitThresholds []float64
	Log             *slog.Logger
	// Every is how often budgets are checked; default 5 minutes.
	Every  time.Duration
	Client *http.Client
	Now    func() time.Time
}

// channels are the configured destinations.
func (cfg NotifierConfig) channels() []notify.Notifier {
	var out []notify.Notifier
	if cfg.WebhookURL != "" {
		out = append(out, notify.Webhook{URL: cfg.WebhookURL, Client: cfg.Client})
	}
	return append(out, cfg.Notifiers...)
}

// channelKey is where a channel keeps its own copy of a last-sent mark, so
// one that failed is retried without repeating the others. The webhook keeps
// the plain key it has always used; "notify@" cannot collide with one.
func channelKey(channel, key string) string {
	if channel == "webhook" {
		return key
	}
	return "notify@" + channel + strings.TrimPrefix(key, "notify")
}

// alert is something to tell every channel that has not heard it yet.
type alert struct {
	key, mark string
	msg       notify.Message
	// heard reports whether a channel whose last mark was prev already knows;
	// nil means only the same mark counts.
	heard func(prev string) bool
}

// RunNotifier checks budgets and sends digests until ctx is done. Each alert
// fires at most once per channel per day (daily budget) or month (monthly
// budget and forecast); the last-sent marks live in the database so a restart
// does not repeat them.
func RunNotifier(ctx context.Context, st *store.Store, cfg NotifierConfig) {
	if cfg.Every <= 0 {
		cfg.Every = 5 * time.Minute
	}
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	ticker := time.NewTicker(cfg.Every)
	defer ticker.Stop()
	for {
		if err := NotifyOnce(ctx, st, cfg); err != nil {
			cfg.Log.Warn("notifier pass failed", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// NotifyOnce runs one notifier check. A channel that fails is left for the
// next pass and the rest still get everything; the error joins the failures.
func NotifyOnce(ctx context.Context, st *store.Store, cfg NotifierConfig) error {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	now := cfg.Now()
	var err error
	if cfg.DailyBudget, cfg.MonthlyBudget, err = SoftBudgets(st, cfg.DailyBudget, cfg.MonthlyBudget); err != nil {
		return err
	}
	daily, err := st.Daily(ctx, store.Filter{})
	if err != nil {
		return err
	}
	burn := burnWindows(daily, now)
	fc := monthForecast(burn, now)
	dayKey := localDay(now).Format("2006-01-02")
	monthKey := localDay(now).Format("2006-01")

	var alerts []alert
	add := func(key, mark string, sev notify.Severity, title, text string) *alert {
		alerts = append(alerts, alert{key: key, mark: mark, msg: notify.Message{Title: "dashd: " + title, Text: text, Severity: sev}})
		return &alerts[len(alerts)-1]
	}
	for _, b := range burn {
		if cfg.DailyBudget > 0 && b.Label == "Today" && b.Cost > cfg.DailyBudget {
			add("notify.daily_budget", dayKey, notify.Warning, "over the daily budget",
				fmt.Sprintf("⚠️ dashd: today's spend %s is over the %s daily budget.", money.Grouped(b.Cost, 2), money.Grouped(cfg.DailyBudget, 2)))
		}
		if cfg.MonthlyBudget > 0 && b.Label == "Month to date" && b.Cost > cfg.MonthlyBudget {
			add("notify.monthly_budget", monthKey, notify.Warning, "over the monthly budget",
				fmt.Sprintf("⚠️ dashd: month-to-date spend %s is over the %s monthly budget.", money.Grouped(b.Cost, 2), money.Grouped(cfg.MonthlyBudget, 2)))
		}
	}
	if cfg.MonthlyBudget > 0 && fc.OK && fc.Projected > cfg.MonthlyBudget {
		add("notify.monthly_forecast", monthKey, notify.Info, "on track to pass the monthly budget",
			fmt.Sprintf("📈 dashd: this month is projected at %s (range %s–%s), over the %s budget.",
				money.Grouped(fc.Projected, 2), money.Grouped(fc.Low, 2), money.Grouped(fc.High, 2), money.Grouped(cfg.MonthlyBudget, 2)))
	}
	budgets, err := budgetViews(ctx, st, cfg.Tags, now)
	if err != nil {
		return err
	}
	for _, b := range budgets {
		switch b.State {
		case "over":
			add("notify.budget."+b.Scope+"."+b.Name, monthKey+".over", notify.Warning,
				fmt.Sprintf("%s %s is over its monthly budget", b.Scope, b.Label),
				fmt.Sprintf("⚠️ dashd: %s %s has spent %s of its %s monthly budget.", b.Scope, b.Label, b.SpentText, b.MonthlyText))
		case "forecast":
			a := add("notify.budget."+b.Scope+"."+b.Name, monthKey+".forecast", notify.Info,
				fmt.Sprintf("%s %s is on track to pass its monthly budget", b.Scope, b.Label),
				fmt.Sprintf("📈 dashd: %s %s is projected at %s this month, over its %s budget.", b.Scope, b.Label, b.ProjectedText, b.MonthlyText))
			// Once a budget has gone over, a later dip back under is not news.
			a.heard = func(prev string) bool { return prev == monthKey+".forecast" || prev == monthKey+".over" }
		}
	}
	limitAlerts, rearmed, err := limitAlerts(ctx, st, cfg, now)
	if err != nil {
		return err
	}
	alerts = append(alerts, limitAlerts...)

	// The digest is the same for every channel that is due one, so it is
	// built at most once a pass.
	var digest string
	days := max(1, int(cfg.DigestEvery.Hours()/24))
	buildDigest := func() (string, error) {
		if digest != "" {
			return digest, nil
		}
		var err error
		digest, err = BuildDigest(ctx, st, DigestOptions{Days: days, DailyBudget: cfg.DailyBudget,
			MonthlyBudget: cfg.MonthlyBudget, Now: now})
		return digest, err
	}

	var errs []error
	for _, n := range cfg.channels() {
		if err := notifyChannel(ctx, st, cfg, n, alerts, rearmed); err != nil {
			errs = append(errs, err)
			continue
		}
		if cfg.DigestEvery <= 0 {
			continue
		}
		key := channelKey(n.Name(), "notify.digest_at")
		last, err := st.Meta(key)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if lastAt, _ := time.Parse(time.RFC3339, last); !lastAt.IsZero() && now.Sub(lastAt) < cfg.DigestEvery {
			continue
		}
		md, err := buildDigest()
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if err := n.Send(ctx, DigestMessage(md)); err != nil {
			errs = append(errs, err)
			continue
		}
		if err := st.SetMeta(key, now.Format(time.RFC3339)); err != nil {
			errs = append(errs, fmt.Errorf("digest sent by %s but not recorded: %w", n.Name(), err))
			continue
		}
		cfg.Log.Info("sent usage digest", "channel", n.Name(), "days", days)
	}
	return errors.Join(errs...)
}

// notifyChannel sends n the alerts it has not had. It stops at the first
// failure: a service that is down should cost a pass one timeout, not one per
// alert.
func notifyChannel(ctx context.Context, st *store.Store, cfg NotifierConfig, n notify.Notifier, alerts []alert, rearmed []string) error {
	for _, k := range rearmed {
		key := channelKey(n.Name(), k)
		if prev, err := st.Meta(key); err != nil {
			return err
		} else if prev != "" {
			if err := st.SetMeta(key, ""); err != nil {
				return err
			}
		}
	}
	for _, a := range alerts {
		key := channelKey(n.Name(), a.key)
		// Without the mark there is no telling whether this is a repeat.
		prev, err := st.Meta(key)
		if err != nil {
			return err
		}
		if prev == a.mark || (a.heard != nil && a.heard(prev)) {
			continue
		}
		if err := n.Send(ctx, a.msg); err != nil {
			return err
		}
		if err := st.SetMeta(key, a.mark); err != nil {
			return fmt.Errorf("alert sent by %s but not recorded: %w", n.Name(), err)
		}
		cfg.Log.Info("sent budget alert", "channel", n.Name(), "alert", a.key)
	}
	return nil
}

// DigestMessage wraps a digest from BuildDigest for delivery. The title is
// the digest's own heading, which names the period.
func DigestMessage(md string) notify.Message {
	title, _, _ := strings.Cut(md, "\n")
	title = strings.TrimSpace(strings.TrimLeft(title, "# "))
	if title == "" {
		title = "dashd digest"
	}
	return notify.Message{Title: title, Text: md, Markdown: true}
}

// ---------------------------------------------------------------- comparison

// comparisonWindow picks the period the page is about and the equal-length
// period before it: the filter's date range when there is one, otherwise the
// last seven days.
func comparisonWindow(f store.Filter, now time.Time) (curFrom, curTo, priorFrom, priorTo time.Time, label string) {
	curTo = localDay(now).AddDate(0, 0, 1).Add(-time.Second)
	curFrom = localDay(now).AddDate(0, 0, -6)
	label = "Last 7 days"
	if f.DateFrom != nil {
		curFrom = *f.DateFrom
		label = "Selected range"
	}
	if f.DateTo != nil {
		curTo = *f.DateTo
		label = "Selected range"
	}
	span := curTo.Sub(curFrom) + time.Second
	priorTo = curFrom.Add(-time.Second)
	priorFrom = curFrom.Add(-span)
	return
}

// comparisonJSON computes the period comparison shown on the Overview.
func comparisonJSON(ctx context.Context, st *store.Store, f store.Filter, now time.Time) (map[string]any, error) {
	cf, ct, pf, pt, label := comparisonWindow(f, now)
	cur, prior := f, f
	cur.DateFrom, cur.DateTo = &cf, &ct
	prior.DateFrom, prior.DateTo = &pf, &pt
	ctot, err := st.Totals(ctx, cur)
	if err != nil {
		return nil, err
	}
	ptot, err := st.Totals(ctx, prior)
	if err != nil {
		return nil, err
	}
	cm, err := st.Models(ctx, cur)
	if err != nil {
		return nil, err
	}
	pm, err := st.Models(ctx, prior)
	if err != nil {
		return nil, err
	}
	type pair struct{ cur, prior float64 }
	byModel := map[string]*pair{}
	for _, m := range cm {
		byModel[m.Model] = &pair{cur: m.Cost}
	}
	for _, m := range pm {
		if p, ok := byModel[m.Model]; ok {
			p.prior = m.Cost
		} else {
			byModel[m.Model] = &pair{prior: m.Cost}
		}
	}
	models := make([]map[string]any, 0, len(byModel))
	for name, p := range byModel {
		models = append(models, map[string]any{"name": name, "current": p.cur, "prior": p.prior, "delta": p.cur - p.prior})
	}
	sort.Slice(models, func(i, j int) bool {
		a, b := models[i]["delta"].(float64), models[j]["delta"].(float64)
		if a < 0 {
			a = -a
		}
		if b < 0 {
			b = -b
		}
		return a > b
	})
	if len(models) > 8 {
		models = models[:8]
	}
	side := func(t store.Totals) map[string]any {
		return map[string]any{"cost": t.Cost, "calls": t.Calls, "sessions": t.Sessions, "tokens": t.TotalTokens,
			"per_call": ratio(t.Cost, float64(t.Calls))}
	}
	return map[string]any{
		"label":       label,
		"currentFrom": cf.Format("2006-01-02"),
		"currentTo":   ct.Format("2006-01-02"),
		"priorFrom":   pf.Format("2006-01-02"),
		"priorTo":     pt.Format("2006-01-02"),
		"current":     side(ctot),
		"prior":       side(ptot),
		"models":      models,
	}, nil
}

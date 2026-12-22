package plans

import (
	"context"
	"fmt"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/tonym128/dashd/internal/limits"
	"github.com/tonym128/dashd/internal/store"
)

// The limit windows providers publish multiples for.
const (
	fiveHour = "five_hour"
	sevenDay = "seven_day"
)

var windowLabel = map[string]string{fiveHour: "5-hour", sevenDay: "weekly"}

const (
	// DefaultMonths is how many whole calendar months are compared.
	DefaultMonths = 3
	// MaxMonths bounds a request.
	MaxMonths = 12

	// minReading is the lowest provider percentage an allowance is worked out
	// from: at 3%, rounding alone moves the answer by a third.
	minReading = 10
	// Peak usage between these shares of an estimated allowance is too close
	// to call: the estimate is not better than that.
	fitsBelow, exceedsFrom = 0.8, 1.25
)

// Whether usage would have fitted in a plan.
const (
	FitYes     = "fits"
	FitNo      = "exceeds"
	FitUnknown = "unknown"
	// FitCurrent is the user's own plan: the usage was recorded, so there is
	// nothing to work out.
	FitCurrent = "current"
	// FitNone is pay-per-token, which has no allowance.
	FitNone = "no_limit"
)

// Verdict statuses.
const (
	StatusOK            = "ok"
	StatusUnknown       = "unknown"        // no option can be called cheapest
	StatusLittleHistory = "little_history" // no complete month yet
	StatusNoPlans       = "no_plans"       // nothing in the table covers it
	StatusFiltered      = "filtered"       // part of the usage against a whole fee
	StatusSeveralPeople = "several_people" // several people against one fee
)

// PayPerToken is the id of the option with no subscription.
const PayPerToken = "pay-per-token"

// Inputs is what the advice is worked out from.
type Inputs struct {
	// Filter narrows the usage. Its dates are ignored: fees are monthly, so
	// whole months are compared.
	Filter    store.Filter
	Months    int // whole months to compare; 0 means DefaultMonths
	Limits    limits.Config
	Catalogue Catalogue
	Now       time.Time
}

// Advice is the comparison for every subscription the usage falls under.
type Advice struct {
	Generated time.Time `json:"generated"`
	// From and To are the first and last whole month asked for, YYYY-MM.
	From          string         `json:"from"`
	To            string         `json:"to"`
	Subscriptions []Subscription `json:"subscriptions"`
	// UndatedCalls have no timestamp, so they are in no month.
	UndatedCalls int      `json:"undated_calls,omitempty"`
	Notes        []string `json:"notes"`
}

// Subscription is the usage one subscription would cover, and what it would
// have cost on each option.
type Subscription struct {
	Name     string   `json:"name"`
	Provider string   `json:"provider,omitempty"`
	Agents   []string `json:"agents"`
	Months   []Month  `json:"months"`
	// CompleteMonths is how many of Months the comparison rests on.
	CompleteMonths int `json:"complete_months"`
	// PayPerTokenUSD is the complete months' usage at list prices, an
	// estimate, and too low when UnpricedCalls is not 0.
	PayPerTokenUSD float64  `json:"pay_per_token_usd"`
	UnpricedCalls  int      `json:"unpriced_calls"`
	Options        []Option `json:"options"`
	Verdict        Verdict  `json:"verdict"`
	Notes          []string `json:"notes,omitempty"`
}

// Month is one calendar month's usage.
type Month struct {
	Month         string  `json:"month"`
	CostUSD       float64 `json:"cost_usd"`
	Calls         int     `json:"calls"`
	UnpricedCalls int     `json:"unpriced_calls,omitempty"`
	Complete      bool    `json:"complete"`
	// Partial says why a month is not complete.
	Partial string `json:"partial,omitempty"`
}

// Option is one way the complete months could have been paid for.
type Option struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// MonthlyUSD is the fee, or the average month for pay-per-token.
	MonthlyUSD float64 `json:"monthly_usd"`
	TotalUSD   float64 `json:"total_usd"`
	Current    bool    `json:"current,omitempty"`
	Fit        string  `json:"fit"`
	// FitReason is the evidence for Fit, or what is missing.
	FitReason string `json:"fit_reason"`
	Note      string `json:"note,omitempty"`
	Source    string `json:"source,omitempty"`
	Checked   string `json:"checked,omitempty"`
	// PriceFrom is "table", "your plan" or "your plans file".
	PriceFrom string `json:"price_from,omitempty"`
}

// Verdict says what would have been cheapest, as far as the evidence goes.
type Verdict struct {
	Status   string `json:"status"`
	Headline string `json:"headline"`
	Detail   string `json:"detail,omitempty"`
	// Cheapest is the id of the cheapest option known to have been possible.
	Cheapest string `json:"cheapest,omitempty"`
	// PossiblyCheaper are options that cost less but may not have been enough.
	PossiblyCheaper []string `json:"possibly_cheaper,omitempty"`
}

// unit is a subscription's usage while it is being gathered.
type unit struct {
	name, provider string
	rows           []store.MonthUse
	accounts       []limits.Account
	plans          []store.Plan
	notes          []string
}

// Advise compares the last whole months' usage, per subscription, with the
// fees in the catalogue.
func Advise(ctx context.Context, st *store.Store, in Inputs) (Advice, error) {
	if in.Months <= 0 {
		in.Months = DefaultMonths
	}
	in.Now = in.Now.In(time.Local)
	this := time.Date(in.Now.Year(), in.Now.Month(), 1, 0, 0, 0, 0, time.Local)
	from := this.AddDate(0, -in.Months, 0)
	adv := Advice{Generated: in.Now.UTC(), From: from.Format("2006-01"), To: this.AddDate(0, -1, 0).Format("2006-01"),
		Subscriptions: []Subscription{}}

	uses, err := st.MonthUses(ctx, in.Filter)
	if err != nil {
		return Advice{}, err
	}
	var dated []store.MonthUse
	for _, u := range uses {
		if u.Month == "" {
			adv.UndatedCalls += u.Calls
			continue
		}
		dated = append(dated, u)
	}
	owned, err := st.Plans(ctx)
	if err != nil {
		return Advice{}, err
	}
	readings, err := st.ProviderReadings(ctx, in.Now.AddDate(0, 0, -8))
	if err != nil {
		return Advice{}, err
	}
	for _, u := range units(in, dated, owned) {
		s, ok, err := compare(ctx, st, in, u, from, readings)
		if err != nil {
			return Advice{}, err
		}
		if ok {
			adv.Subscriptions = append(adv.Subscriptions, s)
		}
	}
	// The dearest usage first; it is where a plan matters most.
	sort.SliceStable(adv.Subscriptions, func(i, j int) bool {
		return spent(adv.Subscriptions[i]) > spent(adv.Subscriptions[j])
	})
	adv.Notes = []string{
		"Every figure is an estimate. Pay-per-token is the recorded calls at list prices; use of a provider's web or phone apps is not recorded, though it counts against a plan.",
		"Fees are for monthly billing, in US dollars before tax, on the date shown. They may have been different in the months compared.",
		"Each program is compared only with plans of the provider that serves it.",
	}
	return adv, nil
}

func spent(s Subscription) float64 {
	var t float64
	for _, m := range s.Months {
		t += m.CostUSD
	}
	return t
}

// units groups usage by the subscription that would cover it: one per
// provider, split by machine where the limits file gives separate accounts
// their own machines, and one for each program no plan covers.
func units(in Inputs, uses []store.MonthUse, owned []store.Plan) []unit {
	provider := map[string]string{}
	for _, p := range in.Catalogue.Plans {
		for _, a := range p.Agents {
			provider[a] = p.Provider
		}
	}
	// A limits account may count another program's calls too, such as
	// OpenCode signed in with the same subscription. Follow it when it says
	// so plainly: no model filter, and only one provider claims the program.
	claimed := map[string]string{}
	for _, a := range in.Limits.Accounts {
		p := accountProvider(a, provider)
		if p == "" || len(a.Models) > 0 {
			continue
		}
		for _, ag := range a.Agents {
			if provider[ag] != "" {
				continue
			}
			if prev, ok := claimed[ag]; ok && prev != p {
				claimed[ag] = ""
				continue
			}
			claimed[ag] = p
		}
	}
	keyOf := func(agent string) (key, prov string) {
		p := provider[agent]
		if p == "" {
			p = claimed[agent]
		}
		if p == "" {
			return "agent:" + agent, ""
		}
		return p, p
	}

	groups := map[string]*unit{}
	var keys []string
	for _, u := range uses {
		key, prov := keyOf(u.Agent)
		if groups[key] == nil {
			groups[key] = &unit{name: prov, provider: prov}
			if prov == "" {
				groups[key].name = u.Agent
			}
			keys = append(keys, key)
		}
		groups[key].rows = append(groups[key].rows, u)
	}
	for _, p := range owned {
		key, _ := keyOf(p.Agent)
		if g := groups[key]; g != nil {
			g.plans = append(g.plans, p)
		}
	}
	for _, a := range in.Limits.Accounts {
		if g := groups[accountProvider(a, provider)]; g != nil {
			g.accounts = append(g.accounts, a)
		}
	}
	sort.Strings(keys)
	var out []unit
	for _, k := range keys {
		out = append(out, splitByMachine(*groups[k])...)
	}
	return out
}

// accountProvider is the one catalogue provider an account's agents belong
// to, or "".
func accountProvider(a limits.Account, provider map[string]string) string {
	found := ""
	for _, ag := range a.Agents {
		p := provider[ag]
		if p == "" || p == found {
			continue
		}
		if found != "" {
			return ""
		}
		found = p
	}
	return found
}

// splitByMachine separates a provider's usage into one unit per account when
// every account lists its machines and none is shared.
func splitByMachine(u unit) []unit {
	owner := map[string]int{} // machine -> index into parts
	var parts []unit
	bySet := map[string]int{}
	for _, a := range u.accounts {
		if len(a.Machines) == 0 {
			return []unit{withAccountNote(u)}
		}
		ms := slices.Clone(a.Machines)
		slices.Sort(ms)
		set := strings.Join(ms, "\x00")
		i, ok := bySet[set]
		if !ok {
			i = len(parts)
			bySet[set] = i
			parts = append(parts, unit{name: u.name + " · " + a.Name, provider: u.provider})
			for _, m := range ms {
				if _, taken := owner[m]; taken {
					return []unit{withAccountNote(u)}
				}
				owner[m] = i
			}
		}
		parts[i].accounts = append(parts[i].accounts, a)
	}
	if len(parts) == 0 {
		return []unit{u}
	}
	rest := unit{name: u.name + " · other machines", provider: u.provider}
	for _, r := range u.rows {
		if i, ok := owner[r.Machine]; ok {
			parts[i].rows = append(parts[i].rows, r)
		} else {
			rest.rows = append(rest.rows, r)
		}
	}
	parts = append(parts, rest)
	parts = slices.DeleteFunc(parts, func(p unit) bool { return len(p.rows) == 0 })
	for _, p := range u.plans {
		var at []int
		for i := range parts {
			if slices.ContainsFunc(parts[i].accounts, func(a limits.Account) bool {
				return normalName(a.Name) == normalName(p.Name) || normalName(a.Plan) == normalName(p.Name)
			}) {
				at = append(at, i)
			}
		}
		switch {
		case len(parts) == 1:
			parts[0].plans = append(parts[0].plans, p)
		case len(at) == 1:
			parts[at[0]].plans = append(parts[at[0]].plans, p)
		default:
			for i := range parts {
				parts[i].notes = append(parts[i].notes, fmt.Sprintf(
					"You have several %s accounts, and dashd cannot tell which one %q pays for. Give the plan the account's name to settle it.", u.provider, p.Name))
			}
		}
	}
	return parts
}

func withAccountNote(u unit) unit {
	whole := 0
	for _, a := range u.accounts {
		if len(a.Models) == 0 {
			whole++
		}
	}
	if whole > 1 {
		u.notes = append(u.notes, fmt.Sprintf("Your limits file has %d %s accounts that share machines, so their usage is compared as one subscription.", whole, u.provider))
	}
	return u
}

// compare works out one unit. ok is false when it has no usage in the months
// looked at.
func compare(ctx context.Context, st *store.Store, in Inputs, u unit, from time.Time, readings []limits.Reading) (Subscription, bool, error) {
	s := Subscription{Name: u.name, Provider: u.provider, Notes: u.notes, Months: []Month{}}
	var firstTS int64
	byMonth := map[string]*Month{}
	people := map[string]bool{}
	since := from.Format("2006-01")
	for _, r := range u.rows {
		if r.FirstTS > 0 && (firstTS == 0 || r.FirstTS < firstTS) {
			firstTS = r.FirstTS
		}
		if r.Month < since {
			continue
		}
		m := byMonth[r.Month]
		if m == nil {
			m = &Month{Month: r.Month}
			byMonth[r.Month] = m
		}
		m.CostUSD += r.Cost
		m.Calls += r.Calls
		m.UnpricedCalls += r.Unpriced
		if r.Developer != "" {
			people[r.Developer] = true
		}
		if !slices.Contains(s.Agents, r.Agent) {
			s.Agents = append(s.Agents, r.Agent)
		}
	}
	if len(byMonth) == 0 {
		return s, false, nil
	}
	slices.Sort(s.Agents)

	first := time.Unix(firstTS, 0).In(time.Local)
	for i := range in.Months + 1 {
		start := from.AddDate(0, i, 0)
		end := start.AddDate(0, 1, 0)
		if !first.Before(end) {
			continue // before there was anything to record
		}
		m := byMonth[start.Format("2006-01")]
		if m == nil {
			m = &Month{Month: start.Format("2006-01")}
		}
		switch {
		case i == in.Months:
			m.Partial = "this month so far"
		case !first.Before(start.AddDate(0, 0, 1)):
			m.Partial = "history starts on " + first.Format("2 January")
		default:
			m.Complete = true
			s.CompleteMonths++
			s.PayPerTokenUSD += m.CostUSD
			s.UnpricedCalls += m.UnpricedCalls
		}
		s.Months = append(s.Months, *m)
	}

	narrowed := narrows(in, u)
	ev := evidence{}
	switch {
	case narrowed || len(in.Filter.Developers) > 0:
		ev.missing = "a filter is on, and limits apply to the whole account"
	case len(people) > 1:
		ev.missing = "several people's usage is combined, and limits apply to one account"
	default:
		var err error
		if ev, err = gather(ctx, st, in, u, from, readings); err != nil {
			return s, false, err
		}
	}
	for _, m := range s.Months {
		ev.unpriced = ev.unpriced || m.UnpricedCalls > 0
	}
	s.Options = options(in.Catalogue, u, s, ev)
	s.Verdict = decide(s, narrowed, len(people))
	if len(s.Options) > 1 && s.CompleteMonths > 0 && s.CompleteMonths < in.Months {
		s.Notes = append(s.Notes, fmt.Sprintf("Only %s of history to compare, so this may not be your usual use.", count(s.CompleteMonths, "complete month")))
	}
	if s.UnpricedCalls > 0 {
		s.Notes = append(s.Notes, fmt.Sprintf("%s went to models with no known price and count as $0, so paying per token would have cost more than shown.", count(s.UnpricedCalls, "call")))
	}
	return s, true, nil
}

// narrows reports whether the filter leaves out part of the usage a
// subscription pays for.
func narrows(in Inputs, u unit) bool {
	f := in.Filter
	if len(f.Models) > 0 || len(f.Projects) > 0 || len(f.Machines) > 0 || f.UnpricedOnly {
		return true
	}
	if len(f.Agents) == 0 {
		return false
	}
	for _, p := range in.Catalogue.Plans {
		if p.Provider != u.provider {
			continue
		}
		for _, a := range p.Agents {
			if !slices.Contains(f.Agents, a) {
				return true
			}
		}
	}
	for _, a := range u.accounts {
		for _, ag := range a.Agents {
			if !slices.Contains(f.Agents, ag) {
				return true
			}
		}
	}
	return false
}

// options lists pay-per-token, the user's plan and the provider's others,
// cheapest first.
func options(c Catalogue, u unit, s Subscription, ev evidence) []Option {
	n := float64(s.CompleteMonths)
	pay := Option{ID: PayPerToken, Name: "Pay per token", TotalUSD: s.PayPerTokenUSD, Fit: FitNone, FitReason: "no allowance to run out of"}
	if n > 0 {
		pay.MonthlyUSD = s.PayPerTokenUSD / n
	}
	out := []Option{pay}

	const recorded = "this is the usage you recorded; if you were on this plan throughout, it was enough, apart from any extra usage you paid for"
	current := currentPlan(c, u)
	var fee float64
	var names []string
	for _, p := range u.plans {
		fee += p.Monthly
		names = append(names, p.Name)
	}
	if fee > 0 && current == nil {
		out = append(out, Option{ID: "current", Name: strings.Join(names, " + "), MonthlyUSD: fee, TotalUSD: fee * n,
			Current: true, Fit: FitCurrent, FitReason: recorded, PriceFrom: "your plan"})
	}
	for _, p := range c.Plans {
		if u.provider == "" || p.Provider != u.provider {
			continue
		}
		o := Option{ID: p.ID, Name: p.Name, MonthlyUSD: p.MonthlyUSD, Note: p.Note, Source: p.Source, Checked: p.Checked, PriceFrom: "table"}
		if p.User {
			o.PriceFrom = "your plans file"
		}
		if current != nil && current.ID == p.ID {
			o.Current, o.Fit, o.FitReason = true, FitCurrent, recorded
			if fee > 0 {
				o.MonthlyUSD, o.PriceFrom, o.Source, o.Checked = fee, "your plan", "", ""
			}
		} else {
			o.Fit, o.FitReason = ev.fit(p, current)
		}
		o.TotalUSD = o.MonthlyUSD * n
		out = append(out, o)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if s.CompleteMonths == 0 { // no totals to compare
			return out[i].MonthlyUSD < out[j].MonthlyUSD
		}
		return out[i].TotalUSD < out[j].TotalUSD
	})
	return out
}

// currentPlan is the catalogue entry for the plan the user says they have, or
// nil when they do not say, or name something the table does not hold.
func currentPlan(c Catalogue, u unit) *Plan {
	var found *Plan
	if len(u.plans) > 1 {
		return nil // two fees: no single plan to scale from
	}
	if len(u.plans) == 1 {
		own := u.plans[0]
		found = c.match(u.provider, own.Name)
		// A fee far from the table's means an old or different plan under the
		// same name, which would make its multiple wrong. Tax and currency
		// account for less than this.
		if found == nil || own.Monthly < found.MonthlyUSD*0.7 || own.Monthly > found.MonthlyUSD*1.5 {
			return nil
		}
	}
	for _, a := range u.accounts {
		p := c.match(u.provider, a.Plan)
		if a.Plan == "" {
			// The account's name may be its plan's, but need not be.
			if p = c.match(u.provider, a.Name); p == nil {
				continue
			}
		}
		if p == nil || (found != nil && p.ID != found.ID) {
			return nil
		}
		found = p
	}
	return found
}

// evidence is what the user's own limits and readings say about allowances.
type evidence struct {
	missing  string // why there is none
	unpriced bool   // some calls count as $0, so dollar shares are too low
	windows  map[string]windowEvidence
}

// windowEvidence is the busiest use of one window, as a share of the
// allowance the user has now.
type windowEvidence struct {
	peak    float64 // 1 is the whole allowance
	dollars bool    // the share was worked out in dollars
	basis   string
	missing string
}

// gather measures the busiest 5-hour and weekly windows since from against
// the account's own allowance, where the user's evidence gives one.
func gather(ctx context.Context, st *store.Store, in Inputs, u unit, from time.Time, readings []limits.Reading) (evidence, error) {
	var whole []limits.Account
	for _, a := range u.accounts {
		if len(a.Models) == 0 {
			whole = append(whole, a)
		}
	}
	switch {
	case len(whole) == 0:
		return evidence{missing: "no account in your limits file to judge from"}, nil
	case len(whole) > 1:
		return evidence{missing: "several accounts share this usage"}, nil
	}
	a := whole[0]
	uses, err := st.LimitUses(ctx, a, from)
	if err != nil {
		return evidence{}, err
	}
	uses = slices.DeleteFunc(uses, func(u limits.Use) bool { return u.Time.After(in.Now) })
	ev := evidence{windows: map[string]windowEvidence{}}
	for _, w := range a.Windows {
		if class := windowClass(w); class != "" {
			ev.windows[class] = measure(a, w, uses, readings)
		}
	}
	return ev, nil
}

// windowClass maps a configured window to the one a provider publishes
// multiples for. A window with a provider name of its own, such as a single
// model's weekly limit, is only that.
func windowClass(w limits.Window) string {
	switch {
	case w.ProviderWindow == fiveHour || w.ProviderWindow == sevenDay:
		return w.ProviderWindow
	case w.ProviderWindow != "":
		return ""
	case w.Hours == 5:
		return fiveHour
	case w.Hours == 168:
		return sevenDay
	}
	return ""
}

func measure(a limits.Account, w limits.Window, uses []limits.Use, readings []limits.Reading) windowEvidence {
	limTokens, limUSD := float64(w.LimitTokens), w.LimitUSD
	basis := "the limit you configured"
	if limTokens == 0 && limUSD == 0 {
		// The provider's percentage, against what was recorded in the same
		// window up to that moment, gives the allowance in list-price dollars.
		var st limits.Status
		limits.Attach(a, w, &st, readings)
		r := st.Provider
		switch {
		case r == nil:
			return windowEvidence{missing: "no limit configured and no recent provider reading"}
		case r.Utilization < minReading || r.ResetsAt.IsZero():
			return windowEvidence{missing: "the provider's latest reading is too low or incomplete to work from"}
		}
		start := r.ResetsAt.Add(-time.Duration(w.Hours * float64(time.Hour)))
		var used float64
		for _, u := range uses {
			if !u.Time.Before(start) && !u.Time.After(r.ObservedAt) {
				used += u.Cost
			}
		}
		if used <= 0 {
			return windowEvidence{missing: "no usage recorded in the window the provider reported on"}
		}
		limUSD = used / (r.Utilization / 100)
		basis = fmt.Sprintf("the provider's reading of %.0f%% on %s", r.Utilization, r.ObservedAt.In(time.Local).Format("2 January"))
	}
	ev := windowEvidence{basis: basis, dollars: limUSD > 0}
	for _, p := range limits.Periods(w, uses) {
		if limTokens > 0 {
			ev.peak = math.Max(ev.peak, float64(p.Tokens)/limTokens)
		}
		if limUSD > 0 {
			ev.peak = math.Max(ev.peak, p.Cost/limUSD)
		}
	}
	return ev
}

// fit judges a plan by scaling the current plan's evidence with the
// provider's published multiples.
func (ev evidence) fit(p Plan, current *Plan) (fit, reason string) {
	if len(p.Multiples) == 0 {
		return FitUnknown, "the provider publishes no figure to compare its allowance by"
	}
	if ev.missing != "" {
		return FitUnknown, ev.missing
	}
	if current == nil {
		return FitUnknown, "dashd does not know which plan your limits belong to"
	}
	var yes, unsure []string
	for _, class := range []string{fiveHour, sevenDay} {
		want, ok := p.Multiples[class]
		if !ok {
			continue
		}
		label := windowLabel[class]
		have, ok := current.Multiples[class]
		if !ok {
			unsure = append(unsure, fmt.Sprintf("%s publishes no %s multiple to scale from", current.Name, label))
			continue
		}
		w, ok := ev.windows[class]
		if !ok {
			w.missing = "not in your limits file"
		}
		if w.missing != "" {
			unsure = append(unsure, label+" window: "+w.missing)
			continue
		}
		share := w.peak * have / want
		text := fmt.Sprintf("your busiest %s window would have used about %.0f%% of its allowance (estimated from %s and the published %s× to %s×)",
			label, share*100, w.basis, trim(have), trim(want))
		switch {
		case share >= exceedsFrom:
			// One window over is enough, whatever the other says.
			return FitNo, text
		case share > fitsBelow:
			unsure = append(unsure, "too close to call: "+text)
		case ev.unpriced && w.dollars:
			unsure = append(unsure, label+" window: some calls have no price")
		default:
			yes = append(yes, text)
		}
	}
	if len(unsure) > 0 {
		return FitUnknown, strings.Join(unsure, "; ")
	}
	return FitYes, strings.Join(yes, "; ")
}

// decide names the cheapest option among those known to have been possible,
// and the cheaper ones that may not have been.
func decide(s Subscription, narrowed bool, people int) Verdict {
	plans := len(s.Options) - 1
	switch {
	case plans == 0:
		return Verdict{Status: StatusNoPlans, Headline: "No plan to compare with",
			Detail: "No plan in the table covers this usage. Add your own under Subscription value, or others in a plans file."}
	case narrowed:
		return Verdict{Status: StatusFiltered, Headline: "Clear the filter to compare plans",
			Detail: "The filter leaves out part of the usage a subscription pays for, so its whole fee is not a fair comparison."}
	case people > 1:
		return Verdict{Status: StatusSeveralPeople, Headline: "Several people's usage is combined here",
			Detail: "A subscription is for one person. Filter to one developer to compare plans."}
	case s.CompleteMonths == 0:
		return Verdict{Status: StatusLittleHistory, Headline: "Too little history to say",
			Detail: "There is no complete calendar month to compare yet."}
	}
	span := count(s.CompleteMonths, "month")
	var best *Option
	for i := range s.Options {
		o := &s.Options[i]
		sure := o.Fit == FitYes || o.Fit == FitCurrent || (o.ID == PayPerToken && s.UnpricedCalls == 0)
		if sure && (best == nil || o.TotalUSD < best.TotalUSD) {
			best = o
		}
	}
	var cheaper, names []string
	payTooLow := false
	for _, o := range s.Options {
		if best != nil && o.TotalUSD >= best.TotalUSD {
			continue
		}
		if o.ID == PayPerToken {
			payTooLow = s.UnpricedCalls > 0
			if payTooLow {
				cheaper = append(cheaper, o.ID)
			}
		} else if o.Fit == FitUnknown {
			cheaper = append(cheaper, o.ID)
			names = append(names, fmt.Sprintf("%s (%s)", o.Name, usd(o.TotalUSD)))
		}
	}
	v := Verdict{Status: StatusOK, PossiblyCheaper: cheaper}
	var detail []string
	if best == nil {
		v.Status, v.Headline = StatusUnknown, "Not enough evidence to name the cheapest"
	} else {
		v.Cheapest = best.ID
		v.Headline = fmt.Sprintf("%s would have been cheapest", best.Name)
		if len(cheaper) > 0 {
			v.Headline = fmt.Sprintf("%s is the cheapest option dashd can vouch for", best.Name)
		} else if best.Fit == FitYes {
			v.Headline = fmt.Sprintf("%s would probably have been cheapest", best.Name)
		}
		atLeast := "about "
		if s.UnpricedCalls > 0 {
			atLeast = "at least "
		}
		if best.ID == PayPerToken {
			detail = append(detail, fmt.Sprintf("About %s over %s.", usd(best.TotalUSD), span))
		} else {
			detail = append(detail, fmt.Sprintf("%s over %s, against %s%s paying per token.", usd(best.TotalUSD), span, atLeast, usd(s.PayPerTokenUSD)))
		}
		for _, o := range s.Options {
			if !o.Current {
				continue
			}
			if o.ID == best.ID {
				detail = append(detail, "It is the plan you have.")
			} else {
				detail = append(detail, fmt.Sprintf("Your %s costs %s over the same time.", o.Name, usd(o.TotalUSD)))
			}
		}
	}
	if len(names) > 0 {
		detail = append(detail, "These cost less, but whether your usage would have fitted is unknown: "+strings.Join(names, ", ")+".")
	}
	if payTooLow {
		detail = append(detail, "Paying per token may have cost less, but some calls have no known price.")
	}
	v.Detail = strings.Join(detail, " ")
	return v
}

func count(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return strconv.Itoa(n) + " " + noun + "s"
}

func trim(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }

func usd(v float64) string {
	s := strconv.FormatFloat(v, 'f', 2, 64)
	for i := len(s) - 6; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return "$" + s
}

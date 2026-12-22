package budget

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"github.com/tonym128/dashd/internal/money"
)

// Event kinds.
const (
	EventSoft         = "soft"           // the soft threshold was crossed
	EventHard         = "hard"           // the hard threshold was crossed
	EventBlocked      = "blocked"        // requests are now refused
	EventThrottled    = "throttled"      // requests are now slowed
	EventOverride     = "override"       // an admin lifted the action for a while
	EventOverrideDone = "override_ended" // an override was cleared early
)

// Event is something worth telling a person about: logged, appended to the
// events file and posted to the webhook by the caller's EventSink.
type Event struct {
	Time     time.Time `json:"time"`
	Budget   string    `json:"budget"`
	Kind     string    `json:"kind"`
	SpentUSD float64   `json:"spent_usd"`
	LimitUSD float64   `json:"limit_usd"`
	Percent  float64   `json:"percent"`
	Message  string    `json:"message"`
	// Until and By are set for an override.
	Until  time.Time `json:"until,omitzero"`
	By     string    `json:"by,omitempty"`
	Reason string    `json:"reason,omitempty"`
}

// Row is spend over each requested period start, for one combination of
// attributes; the baseline is read as rows of these.
type Row struct {
	Attrs
	// Since[i] is the spend from starts[i] on.
	Since []float64
}

// BaselineFunc reads stored spend since each start.
type BaselineFunc func(ctx context.Context, starts []time.Time) ([]Row, error)

// Options configures an Engine.
type Options struct {
	Config Config
	Tags   TagMatcher
	// Baseline, when set, is the stored spend the ledger starts from and is
	// refreshed from (local mode). Without it the ledger counts only the
	// proxy's own calls and is kept in StatePath.
	Baseline BaselineFunc
	// StatePath keeps the ledger across restarts when there is no baseline,
	// so restarting the proxy does not reset a spent budget.
	StatePath string
	Events    func(Event)
	Now       func() time.Time
}

// Engine decides, per request, whether a budget lets it through.
type Engine struct {
	opts Options
	now  func() time.Time

	mu        sync.Mutex
	ledgers   map[string]*ledger
	overrides map[string]time.Time // budget name (or "*") -> until
}

type ledger struct {
	start time.Time
	// base is the spend stored at the last refresh; live is what the proxy
	// recorded since.
	base, live float64
	soft, hard bool // events already sent this period
	recent     []time.Time
}

// New builds an engine and loads its saved state, if any.
func New(opts Options) *Engine {
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.Events == nil {
		opts.Events = func(Event) {}
	}
	e := &Engine{opts: opts, now: opts.Now, ledgers: map[string]*ledger{}, overrides: map[string]time.Time{}}
	if opts.Baseline == nil {
		e.loadState()
	}
	return e
}

// Enabled reports whether any budget is configured.
func (e *Engine) Enabled() bool {
	if e == nil {
		return false
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.opts.Config.Budgets) > 0
}

// SetConfig replaces the budgets while the engine runs. A budget that still
// counts the same spend keeps what it has counted. One that is new, or whose
// period, scope or match changed, starts from zero: with a baseline, call
// Refresh next to count what is stored.
func (e *Engine) SetConfig(cfg Config) {
	e.mu.Lock()
	was := map[string]Budget{}
	for _, b := range e.opts.Config.Budgets {
		was[b.Name] = b
	}
	kept := map[string]bool{"*": true}
	for _, b := range cfg.Budgets {
		old, ok := was[b.Name]
		l := e.ledgers[b.Name]
		if !ok || l == nil || old.Period != b.Period || old.Scope != b.Scope || old.Match != b.Match {
			delete(e.ledgers, b.Name)
		} else if old.LimitUSD != b.LimitUSD || old.Soft() != b.Soft() || old.Hard() != b.Hard() || old.Action != b.Action {
			// The thresholds moved, so crossing them is news again.
			l.soft, l.hard = false, false
		}
		kept[b.Name] = ok
	}
	// An override does not outlive its budget: a later one of the same name
	// must not start out lifted.
	for name := range e.overrides {
		if !kept[name] {
			delete(e.overrides, name)
		}
	}
	e.opts.Config = cfg
	e.mu.Unlock()
	if e.opts.Baseline == nil {
		e.saveState()
	}
}

// ledgerFor returns a budget's ledger for the current period, starting a new
// one when the period has rolled over. Callers hold mu.
func (e *Engine) ledgerFor(b Budget, now time.Time) *ledger {
	start := PeriodStart(b.Period, now)
	l, ok := e.ledgers[b.Name]
	if !ok || !l.start.Equal(start) {
		l = &ledger{start: start}
		e.ledgers[b.Name] = l
	}
	return l
}

// Decision is what to do with one request.
type Decision struct {
	// Block refuses the request with a 429.
	Block bool
	// Budget and Message explain a block or delay, for the client.
	Budget  string
	Message string
	// RetryAfter is when trying again could succeed.
	RetryAfter time.Duration
	// Delay is waited before forwarding.
	Delay time.Duration
}

// Check decides whether a request may go ahead. It is called before the
// request is forwarded; a request already in flight when a budget is
// crossed is allowed to finish, and its cost counts toward the next.
func (e *Engine) Check(a Attrs) Decision {
	var d Decision
	if !e.Enabled() {
		return d
	}
	now := e.now()
	var events []Event
	e.mu.Lock()
	for _, b := range e.opts.Config.Budgets {
		if !b.Matches(a, e.opts.Tags) {
			continue
		}
		l := e.ledgerFor(b, now)
		spent := l.base + l.live
		pct := spent / b.LimitUSD * 100
		events = append(events, e.thresholdEvents(b, l, spent, pct, now)...)
		if pct < b.Hard() || b.Action == ActionAlert || e.overridden(b.Name, now) {
			continue
		}
		reset := PeriodEnd(b.Period, l.start)
		switch b.Action {
		case ActionBlock:
			if !d.Block {
				d.Block, d.Budget = true, b.Name
				d.RetryAfter = reset.Sub(now)
				d.Message = fmt.Sprintf("dashd budget %q is spent: %s of %s this %s. It resets %s. An admin can lift it with an override.",
					b.Name, money.Grouped(spent, 2), money.Grouped(b.LimitUSD, 2), b.Period, reset.Format("Mon 2 Jan 15:04 MST"))
			}
		case ActionThrottle:
			if delay := time.Duration(b.Throttle.Delay); delay > d.Delay {
				d.Delay = delay
				if d.Budget == "" {
					d.Budget = b.Name
				}
			}
			if perMin := b.Throttle.MaxPerMinute; perMin > 0 {
				l.recent = pruneBefore(l.recent, now.Add(-time.Minute))
				if len(l.recent) >= perMin {
					if !d.Block {
						d.Block, d.Budget = true, b.Name
						d.RetryAfter = l.recent[0].Add(time.Minute).Sub(now)
						d.Message = fmt.Sprintf("dashd budget %q is over its limit (%s of %s this %s) and allows %d requests a minute. Retry shortly.",
							b.Name, money.Grouped(spent, 2), money.Grouped(b.LimitUSD, 2), b.Period, perMin)
					}
				} else {
					l.recent = append(l.recent, now)
				}
			}
		}
	}
	e.mu.Unlock()
	if d.Block {
		d.Delay = 0
		if d.RetryAfter < time.Second {
			d.RetryAfter = time.Second
		}
	}
	for _, ev := range events {
		e.opts.Events(ev)
	}
	return d
}

// thresholdEvents returns the events crossing a threshold raises, once per
// period each. Callers hold mu.
func (e *Engine) thresholdEvents(b Budget, l *ledger, spent, pct float64, now time.Time) []Event {
	var out []Event
	ev := func(kind, msg string) Event {
		return Event{Time: now, Budget: b.Name, Kind: kind, SpentUSD: spent, LimitUSD: b.LimitUSD, Percent: pct, Message: msg}
	}
	if soft := b.Soft(); soft > 0 && pct >= soft && !l.soft {
		l.soft = true
		if pct < b.Hard() {
			out = append(out, ev(EventSoft, fmt.Sprintf("Budget %q is at %.0f%% (%s of %s this %s).", b.Name, pct, money.Grouped(spent, 2), money.Grouped(b.LimitUSD, 2), b.Period)))
		}
	}
	if pct >= b.Hard() && !l.hard {
		l.hard = true
		kind, verb := EventHard, "is over its limit"
		switch b.Action {
		case ActionBlock:
			kind, verb = EventBlocked, "is over its limit; proxied requests are now refused"
		case ActionThrottle:
			kind, verb = EventThrottled, "is over its limit; proxied requests are now throttled"
		}
		out = append(out, ev(kind, fmt.Sprintf("Budget %q %s (%s of %s this %s).", b.Name, verb, money.Grouped(spent, 2), money.Grouped(b.LimitUSD, 2), b.Period)))
	}
	return out
}

// Record adds a recorded call's cost to every budget it falls under. It is
// called as soon as the proxy has recorded the call, so the next request
// sees it.
func (e *Engine) Record(a Attrs, costUSD float64, at time.Time) {
	if !e.Enabled() || costUSD <= 0 || math.IsNaN(costUSD) || math.IsInf(costUSD, 0) {
		return
	}
	now := e.now()
	var events []Event
	e.mu.Lock()
	for _, b := range e.opts.Config.Budgets {
		if !b.Matches(a, e.opts.Tags) {
			continue
		}
		l := e.ledgerFor(b, now)
		if at.Before(l.start) {
			continue // a call from the last period, finishing after it ended
		}
		l.live += costUSD
		spent := l.base + l.live
		events = append(events, e.thresholdEvents(b, l, spent, spent/b.LimitUSD*100, now)...)
	}
	e.mu.Unlock()
	if e.opts.Baseline == nil {
		e.saveState()
	}
	for _, ev := range events {
		e.opts.Events(ev)
	}
}

// Refresh re-reads the baseline from the database, so spend the proxy did
// not see (scanned agents, other proxies) counts too. Calls recorded while
// the query runs may be counted twice until the next refresh, which errs
// toward stopping, not toward overspending.
func (e *Engine) Refresh(ctx context.Context) error {
	if !e.Enabled() || e.opts.Baseline == nil {
		return nil
	}
	now := e.now()
	periods := []string{PeriodDay, PeriodWeek, PeriodMonth}
	starts := make([]time.Time, len(periods))
	for i, p := range periods {
		starts[i] = PeriodStart(p, now)
	}
	rows, err := e.opts.Baseline(ctx, starts)
	if err != nil {
		return err
	}
	var events []Event
	e.mu.Lock()
	for _, b := range e.opts.Config.Budgets {
		idx := 0
		for i, p := range periods {
			if p == b.Period {
				idx = i
			}
		}
		var spent float64
		for _, r := range rows {
			if idx < len(r.Since) && b.Matches(r.Attrs, e.opts.Tags) {
				spent += r.Since[idx]
			}
		}
		l := e.ledgerFor(b, now)
		l.base, l.live = spent, 0
		events = append(events, e.thresholdEvents(b, l, spent, spent/b.LimitUSD*100, now)...)
	}
	e.mu.Unlock()
	for _, ev := range events {
		e.opts.Events(ev)
	}
	return nil
}

// MaxOverride is the longest an override may last.
const MaxOverride = 7 * 24 * time.Hour

// Override lifts a budget's action (or every budget's, with "*") until
// d from now; d of 0 clears an override. It is logged as an event.
func (e *Engine) Override(name string, d time.Duration, by, reason string) (Event, error) {
	if d < 0 || d > MaxOverride {
		return Event{}, fmt.Errorf("an override lasts between 0 and %s", MaxOverride)
	}
	if name != "*" && !e.has(name) {
		return Event{}, fmt.Errorf("no budget named %q", name)
	}
	now := e.now()
	ev := Event{Time: now, Budget: name, By: by, Reason: reason}
	e.mu.Lock()
	if d == 0 {
		delete(e.overrides, name)
		ev.Kind, ev.Message = EventOverrideDone, fmt.Sprintf("Override of budget %q cleared.", name)
	} else {
		ev.Until = now.Add(d)
		e.overrides[name] = ev.Until
		ev.Kind, ev.Message = EventOverride, fmt.Sprintf("Budget %q lifted until %s.", name, ev.Until.Format("Mon 2 Jan 15:04 MST"))
	}
	e.mu.Unlock()
	if e.opts.Baseline == nil {
		e.saveState()
	}
	e.opts.Events(ev)
	return ev, nil
}

func (e *Engine) has(name string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, b := range e.opts.Config.Budgets {
		if b.Name == name {
			return true
		}
	}
	return false
}

// overridden reports whether an override covers a budget. Callers hold mu.
func (e *Engine) overridden(name string, now time.Time) bool {
	for _, key := range []string{name, "*"} {
		if until, ok := e.overrides[key]; ok {
			if now.Before(until) {
				return true
			}
			delete(e.overrides, key)
		}
	}
	return false
}

// Status is one budget's state now.
type Status struct {
	Name       string    `json:"name"`
	Period     string    `json:"period"`
	Scope      string    `json:"scope"`
	Match      string    `json:"match,omitempty"`
	Action     string    `json:"action"`
	SpentUSD   float64   `json:"spent_usd"`
	LimitUSD   float64   `json:"limit_usd"`
	Percent    float64   `json:"percent"`
	Over       bool      `json:"over"`
	Reset      time.Time `json:"reset"`
	Overridden time.Time `json:"overridden_until,omitzero"`
}

// Statuses lists every budget's state.
func (e *Engine) Statuses() []Status {
	if !e.Enabled() {
		return []Status{}
	}
	now := e.now()
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]Status, 0, len(e.opts.Config.Budgets))
	for _, b := range e.opts.Config.Budgets {
		l := e.ledgerFor(b, now)
		spent := l.base + l.live
		s := Status{Name: b.Name, Period: b.Period, Scope: b.Scope, Match: b.Match, Action: b.Action,
			SpentUSD: spent, LimitUSD: b.LimitUSD, Percent: spent / b.LimitUSD * 100, Reset: PeriodEnd(b.Period, l.start)}
		s.Over = s.Percent >= b.Hard()
		if e.overridden(b.Name, now) {
			s.Overridden = e.overrides[b.Name]
			if s.Overridden.IsZero() {
				s.Overridden = e.overrides["*"]
			}
		}
		out = append(out, s)
	}
	return out
}

func pruneBefore(ts []time.Time, cutoff time.Time) []time.Time {
	i := sort.Search(len(ts), func(i int) bool { return !ts[i].Before(cutoff) })
	return ts[i:]
}

// ---------------------------------------------------------------- state

type savedLedger struct {
	Start time.Time `json:"start"`
	Spent float64   `json:"spent_usd"`
	Soft  bool      `json:"soft,omitempty"`
	Hard  bool      `json:"hard,omitempty"`
}

type savedState struct {
	Ledgers   map[string]savedLedger `json:"ledgers"`
	Overrides map[string]time.Time   `json:"overrides,omitempty"`
}

func (e *Engine) loadState() {
	if e.opts.StatePath == "" {
		return
	}
	raw, err := os.ReadFile(e.opts.StatePath)
	if err != nil {
		return
	}
	var st savedState
	if json.Unmarshal(raw, &st) != nil {
		return
	}
	for name, l := range st.Ledgers {
		if l.Spent < 0 || math.IsNaN(l.Spent) || math.IsInf(l.Spent, 0) {
			continue
		}
		e.ledgers[name] = &ledger{start: l.Start, live: l.Spent, soft: l.Soft, hard: l.Hard}
	}
	for name, until := range st.Overrides {
		e.overrides[name] = until
	}
}

// saveState writes the ledger atomically. A failure is not fatal: the
// ledger in memory is still right, and the next call retries.
func (e *Engine) saveState() {
	if e.opts.StatePath == "" {
		return
	}
	e.mu.Lock()
	st := savedState{Ledgers: map[string]savedLedger{}, Overrides: map[string]time.Time{}}
	for name, l := range e.ledgers {
		st.Ledgers[name] = savedLedger{Start: l.start, Spent: l.base + l.live, Soft: l.soft, Hard: l.hard}
	}
	for name, until := range e.overrides {
		st.Overrides[name] = until
	}
	raw, err := json.Marshal(st)
	e.mu.Unlock()
	if err != nil {
		return
	}
	dir := filepath.Dir(e.opts.StatePath)
	if os.MkdirAll(dir, 0o700) != nil {
		return
	}
	tmp, err := os.CreateTemp(dir, ".budget-state-*")
	if err != nil {
		return
	}
	_, werr := tmp.Write(raw)
	cerr := tmp.Close()
	if werr != nil || cerr != nil || os.Rename(tmp.Name(), e.opts.StatePath) != nil {
		_ = os.Remove(tmp.Name())
	}
}

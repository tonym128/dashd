// Package limits measures subscription usage windows: how much of a plan's
// 5-hour block or weekly allowance has been used, when it resets, and when the
// current pace would reach the limit.
//
// Subscribers (Claude Max and Pro, ChatGPT plans) are not billed per token, so
// the dashboard's list-price cost answers the wrong question for them. What
// they need is the state of the window the provider enforces. Providers do not
// publish those limits in tokens and change them without notice, so nothing
// here is hard-coded: an account's windows and limits come from a config file,
// and the usage is derived from the per-call rows dashd already stores.
//
// Everything in this file is a pure function of its inputs and a clock, so the
// window maths is tested against fixed fixtures.
package limits

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"slices"
	"sort"
	"strings"
	"time"
)

// Window kinds.
const (
	// KindBlock is a session block: it starts at the hour of the first call
	// after the previous block ended, and lasts Hours. Claude's 5-hour limit
	// works this way.
	KindBlock = "block"
	// KindFixed repeats every Hours from Anchor, such as a weekly allowance
	// that resets every Monday at 09:00.
	KindFixed = "fixed"
	// KindRolling is the last Hours up to now.
	KindRolling = "rolling"
)

// Config is the limits file.
type Config struct {
	Accounts []Account `json:"accounts"`
}

// Account is one subscription. Its usage is every call from the listed agents
// on the listed machines (all machines when none are listed), so a person who
// works on several machines sees one combined window.
type Account struct {
	Name     string   `json:"name"`
	Plan     string   `json:"plan,omitempty"`
	Agents   []string `json:"agents"`
	Machines []string `json:"machines,omitempty"`
	// Models, when set, counts only calls to these models. A trailing *
	// matches by prefix ("gemini-*"), for a provider that meters model groups
	// separately, as Antigravity does.
	Models []string `json:"models,omitempty"`
	// ExcludeCacheReads leaves cache-read tokens out of the token count.
	ExcludeCacheReads bool `json:"exclude_cache_reads,omitempty"`
	// Provider names the provider whose usage readings apply to this account
	// ("claude"), when a push agent or scanner runs with -provider-usage.
	Provider string   `json:"provider,omitempty"`
	Windows  []Window `json:"windows"`
}

// Window is one limit an account is held to.
type Window struct {
	Name  string  `json:"name"`
	Kind  string  `json:"kind"`
	Hours float64 `json:"hours"`
	// Anchor is any instant the fixed window starts at; it repeats every
	// Hours before and after it.
	Anchor time.Time `json:"anchor,omitzero"`
	// LimitTokens and LimitUSD are the allowance. Either, both or neither may
	// be set; with neither, usage is reported without a percentage.
	LimitTokens int64   `json:"limit_tokens,omitempty"`
	LimitUSD    float64 `json:"limit_usd,omitempty"`
	// ProviderWindow is the provider's own name for this window ("five_hour",
	// "seven_day"), matching readings to it.
	ProviderWindow string `json:"provider_window,omitempty"`
}

func (w Window) duration() time.Duration {
	return time.Duration(w.Hours * float64(time.Hour))
}

// Load reads a limits file. An empty path means no accounts.
func Load(path string) (Config, error) {
	if path == "" {
		return Config{}, nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return Config{}, fmt.Errorf("limits file: %w", err)
	}
	return Parse(raw)
}

// Parse decodes and validates a limits file's contents.
func Parse(raw []byte) (Config, error) {
	var c Config
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil {
		return Config{}, fmt.Errorf("limits file: %w", err)
	}
	return c, c.Validate()
}

// Validate reports the first thing wrong with the config.
func (c Config) Validate() error {
	seen := map[string]bool{}
	for i, a := range c.Accounts {
		if strings.TrimSpace(a.Name) == "" {
			return fmt.Errorf("limits file: account %d has no name", i+1)
		}
		if seen[a.Name] {
			return fmt.Errorf("limits file: account %q appears twice", a.Name)
		}
		seen[a.Name] = true
		if len(a.Agents) == 0 {
			return fmt.Errorf("limits file: account %q lists no agents", a.Name)
		}
		if len(a.Windows) == 0 {
			return fmt.Errorf("limits file: account %q has no windows", a.Name)
		}
		for _, m := range a.Models {
			if strings.TrimSuffix(m, "*") == "" || strings.Contains(strings.TrimSuffix(m, "*"), "*") {
				return fmt.Errorf("limits file: account %q has model %q; use a name, or a prefix ending in *", a.Name, m)
			}
		}
		names := map[string]bool{}
		for _, w := range a.Windows {
			if w.Name == "" {
				return fmt.Errorf("limits file: account %q has a window with no name", a.Name)
			}
			if names[w.Name] {
				return fmt.Errorf("limits file: account %q has two windows called %q", a.Name, w.Name)
			}
			names[w.Name] = true
			if w.Hours <= 0 || w.Hours > 24*366 {
				return fmt.Errorf("limits file: window %q of %q needs hours between 0 and a year", w.Name, a.Name)
			}
			if w.LimitTokens < 0 || w.LimitUSD < 0 {
				return fmt.Errorf("limits file: window %q of %q has a negative limit", w.Name, a.Name)
			}
			switch w.Kind {
			case KindBlock, KindRolling:
			case KindFixed:
				if w.Anchor.IsZero() {
					return fmt.Errorf("limits file: fixed window %q of %q needs an anchor time", w.Name, a.Name)
				}
			default:
				return fmt.Errorf("limits file: window %q of %q has kind %q; use block, fixed or rolling", w.Name, a.Name, w.Kind)
			}
		}
	}
	return nil
}

// Lookback is how far before now an account's calls must be read to measure
// all its windows. A block's start depends on the chain of calls before it, so
// it reads a day beyond its own length; a chain of back-to-back blocks older
// than that is treated as having started there.
func (a Account) Lookback(now time.Time) time.Time {
	earliest := now
	for _, w := range a.Windows {
		var from time.Time
		switch w.Kind {
		case KindBlock:
			from = now.Add(-w.duration() - 24*time.Hour)
		case KindFixed:
			from, _ = fixedBounds(w, now)
		default:
			from = now.Add(-w.duration())
		}
		if from.Before(earliest) {
			earliest = from
		}
	}
	return earliest
}

// Use is one call's contribution to a window.
type Use struct {
	Time   time.Time
	Tokens int64
	Cost   float64
}

// Reading is a provider's own report of a window, read from its usage
// endpoint. Utilization is a percentage.
type Reading struct {
	Provider    string    `json:"provider"`
	Window      string    `json:"window"`
	Machine     string    `json:"machine,omitempty"`
	Utilization float64   `json:"utilization"`
	ResetsAt    time.Time `json:"resets_at,omitzero"`
	ObservedAt  time.Time `json:"observed_at"`
}

// Status is the state of one window now.
type Status struct {
	Account string `json:"account"`
	Plan    string `json:"plan,omitempty"`
	// Agents are the account's, so a client can pick windows by agent.
	Agents []string `json:"agents,omitempty"`
	Window string   `json:"window"`
	Kind   string   `json:"kind"`
	// Active is false for a block with no calls in it: nothing is counting.
	Active bool      `json:"active"`
	Start  time.Time `json:"start,omitzero"`
	// Reset is when the window's usage returns to zero. For a rolling window
	// it is when the oldest call in it drops out.
	Reset       time.Time `json:"reset,omitzero"`
	Calls       int       `json:"calls"`
	Tokens      int64     `json:"tokens"`
	Cost        float64   `json:"cost_usd"`
	LimitTokens int64     `json:"limit_tokens,omitempty"`
	LimitUSD    float64   `json:"limit_usd,omitempty"`
	// Percent is of the tighter of the two limits; nil with no limit set.
	Percent *float64 `json:"percent,omitempty"`
	// TokensPerMinute and CostPerHour are the pace since the window's first
	// call.
	TokensPerMinute float64 `json:"tokens_per_minute"`
	CostPerHour     float64 `json:"cost_per_hour"`
	// LimitAt is when the limit is reached at the current pace, set only when
	// that is before the reset.
	LimitAt *time.Time `json:"limit_at,omitempty"`
	Over    bool       `json:"over"`
	// Provider is the provider's own reading of this window, when one is
	// known; it is the authority where it disagrees with the derived figures.
	Provider *Reading `json:"provider,omitempty"`
	// StaleProvider is a reading too old to show, set only when there is no
	// newer one and the window it describes has not reset. Usage in such a
	// window has not fallen since, so the derived figure alone is not safe to
	// act on.
	StaleProvider *Reading `json:"stale_provider,omitempty"`
	// DataAt is when the calls behind the derived figures were last known to
	// be complete: the last clean scan or push. Zero when nothing says.
	DataAt time.Time `json:"data_at,omitzero"`
}

// Compute measures one window from an account's calls. uses need not be
// sorted; calls after now are ignored.
func Compute(a Account, w Window, uses []Use, now time.Time) Status {
	st := Status{Account: a.Name, Plan: a.Plan, Agents: a.Agents, Window: w.Name, Kind: w.Kind,
		LimitTokens: w.LimitTokens, LimitUSD: w.LimitUSD}
	sorted := make([]Use, 0, len(uses))
	for _, u := range uses {
		if !u.Time.After(now) {
			sorted = append(sorted, u)
		}
	}
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].Time.Before(sorted[j].Time) })

	var in []Use
	switch w.Kind {
	case KindBlock:
		start, ok := activeBlock(sorted, w.duration(), now)
		if !ok {
			return st
		}
		st.Start, st.Reset = start, start.Add(w.duration())
		in = between(sorted, start, now)
	case KindFixed:
		st.Start, st.Reset = fixedBounds(w, now)
		in = between(sorted, st.Start, now)
	default:
		st.Start = now.Add(-w.duration())
		in = between(sorted, st.Start, now)
		if len(in) > 0 {
			st.Reset = in[0].Time.Add(w.duration())
		}
	}
	st.Active = len(in) > 0 || w.Kind != KindBlock
	for _, u := range in {
		st.Calls++
		st.Tokens += u.Tokens
		st.Cost += u.Cost
	}

	if len(in) > 0 {
		elapsed := now.Sub(in[0].Time)
		if elapsed < time.Minute {
			elapsed = time.Minute
		}
		st.TokensPerMinute = float64(st.Tokens) / elapsed.Minutes()
		st.CostPerHour = st.Cost / elapsed.Hours()
	}

	pct, ok := percentOf(st.Tokens, st.Cost, w)
	if ok {
		st.Percent = &pct
		st.Over = pct >= 100
	}
	if at, ok := projectLimit(st, w, now); ok {
		st.LimitAt = &at
	}
	return st
}

// percentOf is the share of the tighter limit used.
func percentOf(tokens int64, cost float64, w Window) (float64, bool) {
	var pct float64
	var ok bool
	if w.LimitTokens > 0 {
		pct, ok = float64(tokens)/float64(w.LimitTokens)*100, true
	}
	if w.LimitUSD > 0 {
		pct, ok = math.Max(pct, cost/w.LimitUSD*100), true
	}
	return pct, ok
}

// projectLimit is when the current pace reaches the tighter limit, if that is
// before the window resets.
func projectLimit(st Status, w Window, now time.Time) (time.Time, bool) {
	if st.Over || st.Calls == 0 {
		return time.Time{}, false
	}
	best := time.Duration(math.MaxInt64)
	if w.LimitTokens > 0 && st.TokensPerMinute > 0 {
		left := float64(w.LimitTokens - st.Tokens)
		best = min(best, time.Duration(left/st.TokensPerMinute*float64(time.Minute)))
	}
	if w.LimitUSD > 0 && st.CostPerHour > 0 {
		left := w.LimitUSD - st.Cost
		best = min(best, time.Duration(left/st.CostPerHour*float64(time.Hour)))
	}
	if best == time.Duration(math.MaxInt64) {
		return time.Time{}, false
	}
	at := now.Add(best)
	if !st.Reset.IsZero() && !at.Before(st.Reset) {
		return time.Time{}, false
	}
	return at.Round(time.Second), true
}

// activeBlock finds the block containing now. Blocks start at the hour of
// the first call after the previous block ended and run for d; a block with
// no call in it does not exist, so a quiet stretch longer than d starts a new
// chain.
func activeBlock(sorted []Use, d time.Duration, now time.Time) (time.Time, bool) {
	var start time.Time
	started := false
	for _, u := range sorted {
		if !started || !u.Time.Before(start.Add(d)) {
			start = u.Time.Truncate(time.Hour)
			started = true
		}
	}
	if !started || !now.Before(start.Add(d)) {
		return time.Time{}, false
	}
	return start, true
}

// fixedBounds is the period of a repeating window that contains now.
func fixedBounds(w Window, now time.Time) (time.Time, time.Time) {
	d := w.duration()
	n := now.Sub(w.Anchor) / d
	start := w.Anchor.Add(n * d)
	if start.After(now) {
		start = start.Add(-d)
	}
	return start, start.Add(d)
}

// between returns the sorted uses in [from, to].
func between(sorted []Use, from, to time.Time) []Use {
	i := sort.Search(len(sorted), func(i int) bool { return !sorted[i].Time.Before(from) })
	j := sort.Search(len(sorted), func(j int) bool { return sorted[j].Time.After(to) })
	if i >= j {
		return nil
	}
	return sorted[i:j]
}

// Attach matches provider readings to the windows they describe: the newest
// reading of the account's provider and window, from one of its machines.
func Attach(a Account, w Window, st *Status, readings []Reading) {
	if a.Provider == "" || w.ProviderWindow == "" {
		return
	}
	for _, r := range readings {
		if r.Provider != a.Provider || r.Window != w.ProviderWindow {
			continue
		}
		if len(a.Machines) > 0 && !slices.Contains(a.Machines, r.Machine) {
			continue
		}
		if st.Provider == nil || r.ObservedAt.After(st.Provider.ObservedAt) {
			rr := r
			st.Provider = &rr
		}
	}
}

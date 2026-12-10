// Package budget enforces spending budgets on traffic routed through
// `dashd proxy`.
//
// A budget caps spend per day, week or month, over everything or one agent,
// model, machine, project or tag. Crossing its soft threshold (80% unless
// set) raises an alert; crossing its hard threshold (100%) takes its action:
// alert only, throttle (a delay before each request, or a request-rate cap)
// or block (HTTP 429 before the request reaches the provider).
//
// Spend is counted in real time from the calls the proxy records, on top of
// a baseline read from the database (local mode) or kept in a state file
// (remote mode), so a block does not wait for the next scan.
//
// Only requests that pass through the proxy can be stopped. Agents that call
// their vendor directly are counted in the baseline but can only be alerted
// on.
package budget

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"
)

// Periods, scopes and actions.
const (
	PeriodDay   = "day"
	PeriodWeek  = "week"
	PeriodMonth = "month"

	ScopeAll     = "all"
	ScopeAgent   = "agent"
	ScopeModel   = "model"
	ScopeMachine = "machine"
	ScopeProject = "project"
	ScopeTag     = "tag"
	// ScopeDeveloper covers one developer's usage (see the token command).
	ScopeDeveloper = "developer"

	ActionAlert    = "alert"
	ActionThrottle = "throttle"
	ActionBlock    = "block"
)

// DefaultSoftPercent is the soft threshold when a budget sets none.
const DefaultSoftPercent = 80

// Config is the -budgets-file document.
type Config struct {
	Budgets []Budget `json:"budgets"`
}

// Budget is one spending limit.
type Budget struct {
	Name   string `json:"name"`
	Period string `json:"period"`
	Scope  string `json:"scope"`
	// Match is the agent, model, machine, project prefix, tag or developer the budget
	// covers; unused for scope "all". A model ending in "*" matches by
	// prefix.
	Match    string  `json:"match,omitempty"`
	LimitUSD float64 `json:"limit_usd"`
	// SoftPercent alerts; nil means DefaultSoftPercent and 0 turns it off.
	SoftPercent *float64 `json:"soft_percent,omitempty"`
	// HardPercent takes the action; 0 means 100.
	HardPercent float64  `json:"hard_percent,omitempty"`
	Action      string   `json:"action"`
	Throttle    Throttle `json:"throttle,omitzero"`
}

// Throttle is how a throttle budget slows requests once it is over.
type Throttle struct {
	// Delay is waited before each request, e.g. "2s".
	Delay Duration `json:"delay,omitzero"`
	// MaxPerMinute caps the request rate; a request over it gets a 429 with
	// Retry-After.
	MaxPerMinute int `json:"max_per_minute,omitempty"`
}

// Duration is a time.Duration written as text in JSON ("2s", "1m30s").
type Duration time.Duration

// UnmarshalJSON reads a duration string.
func (d *Duration) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return fmt.Errorf("duration: want a string like \"2s\": %w", err)
	}
	v, err := time.ParseDuration(s)
	if err != nil {
		return err
	}
	*d = Duration(v)
	return nil
}

// MarshalJSON writes a duration string.
func (d Duration) MarshalJSON() ([]byte, error) { return json.Marshal(time.Duration(d).String()) }

// Soft is the soft threshold in percent; 0 means none.
func (b Budget) Soft() float64 {
	if b.SoftPercent == nil {
		if DefaultSoftPercent >= b.Hard() {
			return 0 // a hard threshold this low leaves no room for a warning
		}
		return DefaultSoftPercent
	}
	return *b.SoftPercent
}

// Hard is the hard threshold in percent.
func (b Budget) Hard() float64 {
	if b.HardPercent <= 0 {
		return 100
	}
	return b.HardPercent
}

// Load reads a budgets file; an empty path is no budgets.
func Load(path string) (Config, error) {
	if path == "" {
		return Config{}, nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return Config{}, fmt.Errorf("-budgets-file: %w", err)
	}
	cfg, err := Parse(raw)
	if err != nil {
		return Config{}, fmt.Errorf("-budgets-file %s: %w", path, err)
	}
	return cfg, nil
}

// Parse reads and validates a budgets document. Unknown fields are refused:
// a misspelt "action" must not leave a budget that silently only alerts.
func Parse(raw []byte) (Config, error) {
	var cfg Config
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cfg); err != nil {
		return Config{}, err
	}
	return cfg, cfg.Validate()
}

// Validate checks every budget.
func (c Config) Validate() error {
	seen := map[string]bool{}
	var errs []error
	for i, b := range c.Budgets {
		where := fmt.Sprintf("budget %d (%q)", i+1, b.Name)
		switch {
		case b.Name == "" || len(b.Name) > 100 || strings.ContainsAny(b.Name, "\n\r"):
			errs = append(errs, fmt.Errorf("%s: a name of 1-100 characters is required", where))
		case seen[b.Name]:
			errs = append(errs, fmt.Errorf("%s: the name is used twice", where))
		}
		seen[b.Name] = true
		switch b.Period {
		case PeriodDay, PeriodWeek, PeriodMonth:
		default:
			errs = append(errs, fmt.Errorf("%s: period must be day, week or month", where))
		}
		switch b.Scope {
		case ScopeAll:
		case ScopeAgent, ScopeModel, ScopeMachine, ScopeProject, ScopeTag, ScopeDeveloper:
			if b.Match == "" {
				errs = append(errs, fmt.Errorf("%s: scope %s needs a match", where, b.Scope))
			}
		default:
			errs = append(errs, fmt.Errorf("%s: scope must be all, agent, model, machine, project, tag or developer", where))
		}
		if b.LimitUSD <= 0 {
			errs = append(errs, fmt.Errorf("%s: limit_usd must be above 0", where))
		}
		if b.SoftPercent != nil {
			if s := *b.SoftPercent; s < 0 || (s != 0 && s >= b.Hard()) {
				errs = append(errs, fmt.Errorf("%s: soft_percent must be below the hard threshold (0 turns it off)", where))
			}
		}
		if b.HardPercent < 0 {
			errs = append(errs, fmt.Errorf("%s: hard_percent must not be negative", where))
		}
		switch b.Action {
		case ActionAlert, ActionBlock:
		case ActionThrottle:
			if b.Throttle.Delay <= 0 && b.Throttle.MaxPerMinute <= 0 {
				errs = append(errs, fmt.Errorf("%s: a throttle needs a delay or max_per_minute", where))
			}
			if time.Duration(b.Throttle.Delay) > time.Minute {
				errs = append(errs, fmt.Errorf("%s: a throttle delay above a minute would time clients out; use block", where))
			}
		default:
			errs = append(errs, fmt.Errorf("%s: action must be alert, throttle or block", where))
		}
	}
	return errors.Join(errs...)
}

// PeriodStart is when the period containing now began, in now's location:
// midnight, Monday midnight, or midnight on the 1st.
func PeriodStart(period string, now time.Time) time.Time {
	y, m, d := now.Date()
	day := time.Date(y, m, d, 0, 0, 0, 0, now.Location())
	switch period {
	case PeriodWeek:
		back := (int(day.Weekday()) + 6) % 7 // days since Monday
		return day.AddDate(0, 0, -back)
	case PeriodMonth:
		return time.Date(y, m, 1, 0, 0, 0, 0, now.Location())
	}
	return day
}

// PeriodEnd is when the period starting at start ends.
func PeriodEnd(period string, start time.Time) time.Time {
	switch period {
	case PeriodWeek:
		return start.AddDate(0, 0, 7)
	case PeriodMonth:
		return start.AddDate(0, 1, 0)
	}
	return start.AddDate(0, 0, 1)
}

// Attrs are what a request or call is matched on.
type Attrs struct {
	Agent, Model, Machine, Project, Developer string
}

// TagMatcher reports whether a project carries a tag.
type TagMatcher func(tag, project string) bool

// Matches reports whether the budget covers a request or call.
func (b Budget) Matches(a Attrs, tags TagMatcher) bool {
	switch b.Scope {
	case ScopeAll:
		return true
	case ScopeAgent:
		return strings.EqualFold(a.Agent, b.Match)
	case ScopeModel:
		if prefix, ok := strings.CutSuffix(b.Match, "*"); ok {
			return strings.HasPrefix(strings.ToLower(a.Model), strings.ToLower(prefix))
		}
		return strings.EqualFold(a.Model, b.Match)
	case ScopeMachine:
		return strings.EqualFold(a.Machine, b.Match)
	case ScopeProject:
		return a.Project != "" && strings.HasPrefix(a.Project, b.Match)
	case ScopeTag:
		return tags != nil && a.Project != "" && tags(b.Match, a.Project)
	case ScopeDeveloper:
		return a.Developer != "" && strings.EqualFold(a.Developer, b.Match)
	}
	return false
}

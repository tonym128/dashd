// Package line builds the one-line summary `dashd line` prints for status
// lines and prompts: today's cost, the current session's cost and the most
// used plan-limit window.
//
// Status lines run on every refresh, so everything here is a handful of
// aggregate queries; the command caches the result for a few seconds on top.
package line

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"text/template"
	"time"

	"github.com/tonym128/dashd/internal/limits"
	"github.com/tonym128/dashd/internal/store"
)

// Summary is what a status line can show. It is also the JSON served at
// /api/line, so a remote `dashd line` renders the same figures.
type Summary struct {
	Generated time.Time `json:"generated"`
	TodayUSD  float64   `json:"today_usd"`
	// SessionUSD is nil when no session was asked for or none is stored.
	SessionUSD *float64 `json:"session_usd,omitempty"`
	// Limit is the window closest to its limit; nil when none is configured.
	Limit *Window `json:"limit,omitempty"`
}

// Window is one plan-limit window, reduced to what fits on a line.
type Window struct {
	Account string    `json:"account"`
	Window  string    `json:"window"`
	Percent float64   `json:"percent"`
	Reset   time.Time `json:"reset,omitzero"`
	// Provider says the percentage is the provider's own reading.
	Provider bool `json:"provider,omitempty"`
}

// Compute reads the summary from a store. "Today" starts at midnight in
// now's location, which the CLI sets from -tz.
func Compute(ctx context.Context, st *store.Store, cfg limits.Config, session string, now time.Time) (Summary, error) {
	out := Summary{Generated: now.UTC()}
	y, m, d := now.Date()
	dayStart := time.Date(y, m, d, 0, 0, 0, 0, now.Location())
	cost, err := st.CostSince(ctx, dayStart.Unix())
	if err != nil {
		return out, err
	}
	out.TodayUSD = cost
	if session != "" {
		c, ok, err := st.SessionCost(ctx, session)
		if err != nil {
			return out, err
		}
		if ok {
			out.SessionUSD = &c
		}
	}
	if len(cfg.Accounts) > 0 {
		statuses, err := st.LimitStatuses(ctx, cfg, now)
		if err != nil {
			return out, err
		}
		out.Limit = Tightest(statuses)
	}
	return out, nil
}

// Tightest is the window with the highest percentage used, preferring the
// provider's own reading of a window over the derived one.
func Tightest(statuses []limits.Status) *Window {
	var best *Window
	for _, s := range statuses {
		w := Window{Account: s.Account, Window: s.Window, Reset: s.Reset}
		switch {
		case s.Provider != nil:
			w.Percent, w.Provider = s.Provider.Utilization, true
			if !s.Provider.ResetsAt.IsZero() {
				w.Reset = s.Provider.ResetsAt
			}
		case s.Percent != nil:
			w.Percent = *s.Percent
		default:
			continue
		}
		if best == nil || w.Percent > best.Percent {
			best = &w
		}
	}
	return best
}

// Presets are the built-in templates, by name.
var Presets = map[string]string{
	// default suits Claude Code's status line and most prompts.
	"default": `{{.Today}} today{{if .Session}} · {{.Session}} session{{end}}{{if .Limit}} · {{.Limit}} {{.LimitName}}{{end}}`,
	// claude-code is default; named so the install command reads clearly.
	"claude-code": `{{.Today}} today{{if .Session}} · {{.Session}} session{{end}}{{if .Limit}} · {{.Limit}} {{.LimitName}}{{if .Reset}} (resets {{.Reset}}){{end}}{{end}}`,
	// tmux is short, for status-right.
	"tmux": `{{.Today}}{{if .Limit}} {{.Limit}}{{end}}`,
	// prompt is the shortest, for a shell prompt (zsh, starship, PowerShell).
	"prompt": `{{.Today}}{{if .Limit}} {{.Limit}}{{end}}`,
}

// fields are the values a template sees: preformatted text, empty when the
// figure is unknown so `{{if}}` reads naturally, plus the raw numbers.
type fields struct {
	Today, Session, Limit, LimitName, Account, Reset string
	TodayUSD, SessionUSD, LimitPercent               float64
}

// Render formats a summary with a preset name or a Go text/template. The
// result is always one line: newlines are folded into spaces.
func Render(s Summary, format string, now time.Time) (string, error) {
	if format == "" {
		format = "default"
	}
	if format == "json" {
		raw, err := json.Marshal(s)
		return string(raw), err
	}
	text, ok := Presets[format]
	if !ok {
		text = format
	}
	tmpl, err := template.New("line").Option("missingkey=error").Parse(text)
	if err != nil {
		return "", fmt.Errorf("template: %w", err)
	}
	f := fields{Today: Money(s.TodayUSD), TodayUSD: s.TodayUSD}
	if s.SessionUSD != nil {
		f.Session, f.SessionUSD = Money(*s.SessionUSD), *s.SessionUSD
	}
	if s.Limit != nil {
		f.Limit = fmt.Sprintf("%.0f%%", s.Limit.Percent)
		f.LimitName, f.Account, f.LimitPercent = s.Limit.Window, s.Limit.Account, s.Limit.Percent
		if s.Limit.Reset.After(now) {
			f.Reset = Duration(s.Limit.Reset.Sub(now))
		}
	}
	var b bytes.Buffer
	if err := tmpl.Execute(&b, f); err != nil {
		return "", fmt.Errorf("template: %w", err)
	}
	return strings.Join(strings.Fields(b.String()), " "), nil
}

// Money is a compact dollar figure: cents below $100, whole dollars to
// $10k, then thousands.
func Money(v float64) string {
	switch {
	case v < 100:
		return fmt.Sprintf("$%.2f", v)
	case v < 10000:
		return fmt.Sprintf("$%.0f", v)
	}
	return fmt.Sprintf("$%.1fk", v/1000)
}

// Duration is a compact time left: 45m, 3h20m, 2d4h.
func Duration(d time.Duration) string {
	d = d.Round(time.Minute)
	switch {
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 24*time.Hour:
		h := int(d.Hours())
		if m := int(d.Minutes()) - h*60; m > 0 {
			return fmt.Sprintf("%dh%dm", h, m)
		}
		return fmt.Sprintf("%dh", h)
	}
	days := int(d.Hours()) / 24
	if h := int(d.Hours()) - days*24; h > 0 {
		return fmt.Sprintf("%dd%dh", days, h)
	}
	return fmt.Sprintf("%dd", days)
}

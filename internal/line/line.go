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
	"sort"
	"strings"
	"text/template"
	"time"

	"github.com/tonym128/dashd/internal/limits"
	"github.com/tonym128/dashd/internal/money"
	"github.com/tonym128/dashd/internal/store"
)

// Summary is what a status line can show. It is also the JSON served at
// /api/line, so a remote `dashd line` renders the same figures.
type Summary struct {
	Generated time.Time `json:"generated"`
	TodayUSD  float64   `json:"today_usd"`
	// Currency is what the server shows amounts in, for clients with no
	// setting of their own, such as the tray app. Left out for US dollars.
	Currency *money.Currency `json:"currency,omitempty"`
	// SessionUSD is nil when no session was asked for or none is stored.
	SessionUSD *float64 `json:"session_usd,omitempty"`
	// Limit is the window closest to its limit; nil when none is configured.
	Limit *Window `json:"limit,omitempty"`
	// Today, Week (from Monday) and Month (from the 1st) are the periods'
	// usage. An older server leaves them out, and fields that need them are
	// then left off the line.
	Today Period `json:"today,omitzero"`
	Week  Period `json:"week,omitzero"`
	Month Period `json:"month,omitzero"`
}

// Period is one period's usage.
type Period struct {
	USD          float64 `json:"usd"`
	Tokens       int64   `json:"tokens"`
	OutputTokens int64   `json:"output_tokens"`
	Calls        int     `json:"calls"`
	Sessions     int     `json:"sessions"`
	// TPS is output tokens per second of model time, over the calls that
	// recorded how long they took; 0 when none did.
	TPS float64 `json:"tps,omitempty"`
	// TopModel is the model with the most calls.
	TopModel      string `json:"top_model,omitempty"`
	TopModelCalls int    `json:"top_model_calls,omitempty"`
}

func periodFrom(u store.UsageSince) Period {
	p := Period{USD: u.Cost, Tokens: u.Tokens, OutputTokens: u.OutputTokens, Calls: u.Calls,
		Sessions: u.Sessions, TopModel: u.TopModel, TopModelCalls: u.TopModelCalls}
	if u.LLMSeconds > 0 {
		p.TPS = float64(u.TimedOutput) / u.LLMSeconds
	}
	return p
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
	weekStart := dayStart.AddDate(0, 0, -((int(dayStart.Weekday()) + 6) % 7))
	monthStart := time.Date(y, m, 1, 0, 0, 0, 0, now.Location())
	for _, p := range []struct {
		from time.Time
		into *Period
	}{{dayStart, &out.Today}, {weekStart, &out.Week}, {monthStart, &out.Month}} {
		u, err := st.UsageSinceTS(ctx, p.from.Unix())
		if err != nil {
			return out, err
		}
		*p.into = periodFrom(u)
	}
	out.TodayUSD = out.Today.USD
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
	// full shows spend, tokens, speed and the model as well.
	"full": `{{.Today}} today{{if .Week}} · {{.Week}} week{{end}}{{if .Tokens}} · {{.Tokens}} tok{{end}}{{if .TPS}} · {{.TPS}} tok/s{{end}}{{if .Model}} · {{.Model}}{{end}}{{if .Limit}} · {{.Limit}} {{.LimitName}}{{end}}`,
	// tokens is about volume rather than money.
	"tokens": `{{.Tokens}} tok today{{if .Output}} ({{.Output}} out){{end}}{{if .TPS}} · {{.TPS}} tok/s{{end}}{{if .WeekTokens}} · {{.WeekTokens}} week{{end}}`,
}

// fields are the values a template sees: preformatted text, empty when the
// figure is unknown so `{{if}}` reads naturally, plus the raw numbers.
type fields struct {
	Today, Session, Limit, LimitName, Account, Reset string
	TodayUSD, SessionUSD, LimitPercent               float64

	// Week and Month are spend; Tokens, Output, WeekTokens and MonthTokens
	// compact token counts (1.2M); TPS output tokens per second; Model the
	// most-used model today and ModelShare its share of calls; Burn today's
	// spend per hour so far.
	Week, Month, Tokens, Output, WeekTokens, MonthTokens string
	TPS, Model, ModelShare, Calls, Sessions, Burn        string
	WeekUSD, MonthUSD, TPSValue                          float64
	TokensN, OutputN, WeekTokensN, MonthTokensN          int64
	CallsN, SessionsN                                    int
}

func makeFields(s Summary, now time.Time) fields {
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
	// A summary from a server too old to send periods has only today's cost.
	if s.Today.Calls == 0 && s.Week.Calls == 0 && s.Month.Calls == 0 {
		return f
	}
	f.Week, f.WeekUSD = Money(s.Week.USD), s.Week.USD
	f.Month, f.MonthUSD = Money(s.Month.USD), s.Month.USD
	f.TokensN, f.OutputN = s.Today.Tokens, s.Today.OutputTokens
	f.WeekTokensN, f.MonthTokensN = s.Week.Tokens, s.Month.Tokens
	f.Tokens, f.Output = nonzero(Count(s.Today.Tokens), s.Today.Tokens), nonzero(Count(s.Today.OutputTokens), s.Today.OutputTokens)
	f.WeekTokens, f.MonthTokens = nonzero(Count(s.Week.Tokens), s.Week.Tokens), nonzero(Count(s.Month.Tokens), s.Month.Tokens)
	f.CallsN, f.SessionsN = s.Today.Calls, s.Today.Sessions
	if s.Today.Calls > 0 {
		f.Calls, f.Sessions = fmt.Sprint(s.Today.Calls), fmt.Sprint(s.Today.Sessions)
	}
	if s.Today.TPS > 0 {
		f.TPSValue = s.Today.TPS
		f.TPS = fmt.Sprintf("%.0f", s.Today.TPS)
		if s.Today.TPS < 10 {
			f.TPS = fmt.Sprintf("%.1f", s.Today.TPS)
		}
	}
	if s.Today.TopModel != "" {
		f.Model = ShortModel(s.Today.TopModel)
		if s.Today.Calls > 0 {
			f.ModelShare = fmt.Sprintf("%.0f%%", float64(s.Today.TopModelCalls)/float64(s.Today.Calls)*100)
		}
	}
	y, m, d := now.Date()
	if hours := now.Sub(time.Date(y, m, d, 0, 0, 0, 0, now.Location())).Hours(); hours >= 0.25 && s.TodayUSD > 0 {
		f.Burn = Money(s.TodayUSD/hours) + "/h"
	}
	return f
}

func nonzero(text string, n int64) string {
	if n == 0 {
		return ""
	}
	return text
}

// Fields are the named segments -fields picks from, in the order given.
// Each is empty, and left out, when its figure is unknown or zero.
var Fields = map[string]func(f fields) string{
	"today":        func(f fields) string { return f.Today + " today" },
	"session":      func(f fields) string { return join(f.Session, " session") },
	"week":         func(f fields) string { return join(f.Week, " week") },
	"month":        func(f fields) string { return join(f.Month, " month") },
	"tokens":       func(f fields) string { return join(f.Tokens, " tok") },
	"output":       func(f fields) string { return join(f.Output, " out") },
	"week-tokens":  func(f fields) string { return join(f.WeekTokens, " tok week") },
	"month-tokens": func(f fields) string { return join(f.MonthTokens, " tok month") },
	"tps":          func(f fields) string { return join(f.TPS, " tok/s") },
	"model":        func(f fields) string { return f.Model },
	"model-share":  func(f fields) string { return join(f.Model, " "+f.ModelShare) },
	"calls":        func(f fields) string { return join(f.Calls, " calls") },
	"sessions":     func(f fields) string { return join(f.Sessions, " sessions") },
	"burn":         func(f fields) string { return f.Burn },
	"limit":        func(f fields) string { return join(f.Limit, " "+f.LimitName) },
	"reset":        func(f fields) string { return join(f.Reset, "", "resets ") },
}

// join is text with a suffix (and an optional prefix), or "" when text is.
func join(text, suffix string, prefix ...string) string {
	if text == "" {
		return ""
	}
	return strings.Join(prefix, "") + text + suffix
}

// FieldNames lists the segments -fields accepts, sorted.
func FieldNames() []string {
	out := make([]string, 0, len(Fields))
	for k := range Fields {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// ParseFields checks a comma-separated -fields list.
func ParseFields(list string) ([]string, error) {
	var out []string
	for _, n := range strings.Split(list, ",") {
		n = strings.ToLower(strings.TrimSpace(n))
		if n == "" {
			continue
		}
		if _, ok := Fields[n]; !ok {
			return nil, fmt.Errorf("unknown line field %q; known: %s", n, strings.Join(FieldNames(), ", "))
		}
		out = append(out, n)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no line fields given; known: %s", strings.Join(FieldNames(), ", "))
	}
	return out, nil
}

// RenderFields joins the named segments that have a value with sep.
func RenderFields(s Summary, names []string, sep string, now time.Time) string {
	f := makeFields(s, now)
	var parts []string
	for _, n := range names {
		if seg := strings.TrimSpace(Fields[n](f)); seg != "" {
			parts = append(parts, seg)
		}
	}
	return strings.Join(strings.Fields(strings.Join(parts, sep)), " ")
}

// ShortModel drops a vendor prefix and a trailing date from a model name:
// anthropic/claude-sonnet-4-5-20250929 is claude-sonnet-4-5.
func ShortModel(m string) string {
	if i := strings.LastIndex(m, "/"); i >= 0 {
		m = m[i+1:]
	}
	if i := strings.LastIndex(m, "-"); i > 0 && len(m)-i-1 == 8 && strings.Trim(m[i+1:], "0123456789") == "" {
		m = m[:i]
	}
	return m
}

// Count is a compact count: 950, 12.3k, 4.5M, 1.2B.
func Count(n int64) string {
	v := float64(n)
	switch {
	case n < 1000:
		return fmt.Sprint(n)
	case n < 1_000_000:
		return trimZero(fmt.Sprintf("%.1f", v/1e3)) + "k"
	case n < 1_000_000_000:
		return trimZero(fmt.Sprintf("%.1f", v/1e6)) + "M"
	}
	return trimZero(fmt.Sprintf("%.1f", v/1e9)) + "B"
}

func trimZero(s string) string { return strings.TrimSuffix(s, ".0") }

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
	f := makeFields(s, now)
	var b bytes.Buffer
	if err := tmpl.Execute(&b, f); err != nil {
		return "", fmt.Errorf("template: %w", err)
	}
	return strings.Join(strings.Fields(b.String()), " "), nil
}

// Money is a compact amount: cents below 100, whole units to 10k, then
// thousands.
func Money(v float64) string {
	switch shown := money.Display().Convert(v); {
	case shown < 100:
		return money.Text(v, 2)
	case shown < 10000:
		return money.Text(v, 0)
	}
	if money.Display().NoCents {
		return money.Text(v/1000, 3) + "k"
	}
	return money.Text(v/1000, 1) + "k"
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

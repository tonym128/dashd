// Package tui is dashd's full-screen terminal view, `dashd top`.
//
// It reads the same JSON the dashboard and the read API serve, so it shows
// the same figures whether it reads the local database or a server, and it
// needs no terminal library: raw mode is a few system calls per platform, and
// drawing is plain ANSI escape sequences, which every current terminal, the
// Windows console included, understands.
package tui

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Source answers read-API requests: path is such as /api/summary, q its
// query. The local database and a remote server both implement it.
type Source interface {
	Get(ctx context.Context, path string, q url.Values) ([]byte, error)
}

// Period is one of the ranges the view steps through.
type Period struct {
	Key, Label string
}

// Periods are in the order ←/→ steps through them. "all" sends no range.
var Periods = []Period{
	{"today", "Today"},
	{"7d", "Last 7 days"},
	{"30d", "Last 30 days"},
	{"mtd", "This month"},
	{"all", "All time"},
}

// View is one of the tables below the headline.
type View int

const (
	ViewModels View = iota
	ViewProjects
	ViewAgents
	ViewSessions
	ViewTools
	ViewMachines
	viewCount
)

var viewNames = [viewCount]string{"Models", "Projects", "Agents", "Sessions", "Tools", "Machines"}

func (v View) String() string { return viewNames[v] }

// Table is one view's rows, formatted for display. Share is each row's part
// of the period's spend, from 0 to 1, drawn as a bar.
type Table struct {
	Headers []string
	// Right marks the columns aligned right, which are the numbers.
	Right []bool
	Rows  [][]string
	Share []float64
}

// Burn is one headline figure: a label, a value and its change.
type Burn struct {
	Label, Value, Delta string
	// Up is true when spend rose against the period before.
	Up, Down bool
}

// Limit is one plan-limit window, as one line.
type Limit struct {
	Name    string
	Percent float64
	HasPct  bool
	Reset   time.Time
	Over    bool
	Detail  string
}

// Data is everything one frame shows.
type Data struct {
	Burn      []Burn
	Cost      float64
	Calls     int64
	Sessions  int64
	Tokens    int64
	CacheHit  float64
	HasCache  bool
	Unpriced  int64
	Daily     []float64
	DailyFrom string
	DailyTo   string
	Tables    [viewCount]Table
	Limits    []Limit
	FetchedAt time.Time
}

// summary is the part of /api/summary this view reads.
type summary struct {
	Burn []struct {
		Label, Value, Delta, DeltaClass string
	} `json:"burn"`
	TotalCost     float64 `json:"totalCost"`
	TotalMessages int64   `json:"totalMessages"`
	TotalSessions int64   `json:"totalSessions"`
	TotalTokens   int64   `json:"totalTokens"`
	UnpricedCalls int64   `json:"unpricedCalls"`
	Efficiency    *struct {
		CacheHitPct float64 `json:"cache_hit_pct"`
	} `json:"efficiency"`
	DailyStats []struct {
		Day  string  `json:"day"`
		Cost float64 `json:"cost"`
	} `json:"dailyStats"`
	Models []struct {
		Name     string  `json:"name"`
		Cost     float64 `json:"cost"`
		Pct      float64 `json:"pct"`
		Messages int64   `json:"messages"`
		Tokens   int64   `json:"total_tokens"`
		Output   int64   `json:"output_tokens"`
		TPS      float64 `json:"avg_tps"`
		Unpriced int64   `json:"unpriced"`
	} `json:"models"`
	Projects []struct {
		Name     string   `json:"name"`
		Cost     float64  `json:"cost"`
		Sessions int64    `json:"sessions"`
		Messages int64    `json:"messages"`
		Tokens   int64    `json:"tokens"`
		Agents   []string `json:"agents"`
		Last     string   `json:"last_activity_display"`
	} `json:"projects"`
	Tools []struct {
		Name        string  `json:"name"`
		Calls       int64   `json:"calls"`
		Errors      int64   `json:"errors"`
		Cost        float64 `json:"cost"`
		AvgFollowup float64 `json:"avg_followup"`
		Time        string  `json:"time_display"`
	} `json:"tools"`
	Machines []struct {
		Name     string  `json:"name"`
		Cost     float64 `json:"cost"`
		Pct      float64 `json:"pct"`
		Sessions int64   `json:"sessions"`
		Messages int64   `json:"messages"`
		Tokens   int64   `json:"total_tokens"`
		Last     string  `json:"last_display"`
	} `json:"machines"`
}

type sessions struct {
	Sessions []struct {
		UID      string   `json:"uid"`
		Title    string   `json:"title"`
		Agent    string   `json:"agent_cmd"`
		Project  string   `json:"cwd"`
		Cost     float64  `json:"cost"`
		Messages int64    `json:"messages"`
		Tokens   int64    `json:"tokens"`
		Models   []string `json:"models"`
		End      string   `json:"end_display"`
	} `json:"sessions"`
}

type leaderboard struct {
	Entries []struct {
		Key      string  `json:"key"`
		Cost     float64 `json:"cost_usd"`
		Pct      float64 `json:"pct"`
		Calls    int64   `json:"calls"`
		Sessions int64   `json:"sessions"`
		Tokens   int64   `json:"total_tokens"`
		Rank     int     `json:"rank"`
		PrevRank int     `json:"prev_rank"`
	} `json:"entries"`
}

type limitsResp struct {
	Windows []struct {
		Account  string    `json:"account"`
		Window   string    `json:"window"`
		Active   bool      `json:"active"`
		Reset    time.Time `json:"reset"`
		Percent  *float64  `json:"percent"`
		Over     bool      `json:"over"`
		Cost     float64   `json:"cost_usd"`
		Tokens   int64     `json:"tokens"`
		Provider *struct {
			Utilization float64   `json:"utilization"`
			ResetsAt    time.Time `json:"resets_at"`
		} `json:"provider"`
	} `json:"windows"`
}

// periodQuery is base plus the period's range.
func periodQuery(base url.Values, p Period) url.Values {
	q := url.Values{}
	for k, v := range base {
		q[k] = append([]string(nil), v...)
	}
	if p.Key != "all" {
		q.Set("range", p.Key)
	} else {
		q.Del("range")
	}
	return q
}

// Load fetches one frame's data for a period. base carries the filters
// (project, agent, model, machine) the view was started with.
func Load(ctx context.Context, src Source, base url.Values, p Period, now time.Time) (Data, error) {
	q := periodQuery(base, p)
	var d Data
	d.FetchedAt = now

	var s summary
	if err := getJSON(ctx, src, "/api/summary", q, &s); err != nil {
		return d, err
	}
	for _, b := range s.Burn {
		d.Burn = append(d.Burn, Burn{Label: b.Label, Value: b.Value, Delta: b.Delta,
			Up: b.DeltaClass == "burn-up", Down: b.DeltaClass == "burn-down"})
	}
	d.Cost, d.Calls, d.Sessions, d.Tokens, d.Unpriced = s.TotalCost, s.TotalMessages, s.TotalSessions, s.TotalTokens, s.UnpricedCalls
	if s.Efficiency != nil && s.TotalTokens > 0 {
		d.CacheHit, d.HasCache = s.Efficiency.CacheHitPct, true
	}
	for _, day := range s.DailyStats {
		d.Daily = append(d.Daily, day.Cost)
	}
	if n := len(s.DailyStats); n > 0 {
		d.DailyFrom, d.DailyTo = s.DailyStats[0].Day, s.DailyStats[n-1].Day
	}
	share := func(cost float64) float64 {
		if s.TotalCost <= 0 {
			return 0
		}
		return cost / s.TotalCost
	}

	t := Table{Headers: []string{"Model", "Cost", "Share", "Calls", "Tokens", "Tok/s"},
		Right: []bool{false, true, true, true, true, true}}
	for _, m := range s.Models {
		cost := Money(m.Cost)
		if m.Unpriced > 0 && m.Cost == 0 {
			cost = "unpriced"
		}
		t.Rows = append(t.Rows, []string{m.Name, cost, pct(share(m.Cost)), Count(m.Messages), Count(m.Tokens), fmt.Sprintf("%.0f", m.TPS)})
		t.Share = append(t.Share, share(m.Cost))
	}
	d.Tables[ViewModels] = t

	t = Table{Headers: []string{"Project", "Cost", "Share", "Sessions", "Calls", "Agents", "Last active"},
		Right: []bool{false, true, true, true, true, false, false}}
	for _, p := range s.Projects {
		t.Rows = append(t.Rows, []string{p.Name, Money(p.Cost), pct(share(p.Cost)), Count(p.Sessions), Count(p.Messages), strings.Join(p.Agents, ", "), p.Last})
		t.Share = append(t.Share, share(p.Cost))
	}
	d.Tables[ViewProjects] = t

	tools := s.Tools
	sort.SliceStable(tools, func(i, j int) bool { return tools[i].Calls > tools[j].Calls })
	t = Table{Headers: []string{"Tool", "Calls", "Errors", "Time", "Follow-up cost", "Avg follow-up"},
		Right: []bool{false, true, true, true, true, true}}
	var maxCalls int64
	for _, tl := range tools {
		maxCalls = max(maxCalls, tl.Calls)
	}
	for _, tl := range tools {
		errs := Count(tl.Errors)
		if tl.Calls > 0 && tl.Errors > 0 {
			errs += fmt.Sprintf(" (%.0f%%)", 100*float64(tl.Errors)/float64(tl.Calls))
		}
		t.Rows = append(t.Rows, []string{tl.Name, Count(tl.Calls), errs, tl.Time, Money(tl.Cost), Money(tl.AvgFollowup)})
		if maxCalls > 0 {
			t.Share = append(t.Share, float64(tl.Calls)/float64(maxCalls))
		}
	}
	d.Tables[ViewTools] = t

	t = Table{Headers: []string{"Machine", "Cost", "Share", "Sessions", "Calls", "Tokens", "Last seen"},
		Right: []bool{false, true, true, true, true, true, false}}
	for _, m := range s.Machines {
		t.Rows = append(t.Rows, []string{m.Name, Money(m.Cost), pct(share(m.Cost)), Count(m.Sessions), Count(m.Messages), Count(m.Tokens), m.Last})
		t.Share = append(t.Share, share(m.Cost))
	}
	d.Tables[ViewMachines] = t

	var lb leaderboard
	lq := periodQuery(q, p)
	lq.Set("by", "agent")
	lq.Set("metric", "cost")
	lq.Set("limit", "50")
	if err := getJSON(ctx, src, "/api/leaderboard", lq, &lb); err != nil {
		return d, err
	}
	t = Table{Headers: []string{"Agent", "Cost", "Share", "Sessions", "Calls", "Tokens", "Move"},
		Right: []bool{false, true, true, true, true, true, true}}
	for _, e := range lb.Entries {
		t.Rows = append(t.Rows, []string{e.Key, Money(e.Cost), pct(e.Pct / 100), Count(e.Sessions), Count(e.Calls), Count(e.Tokens), move(e.Rank, e.PrevRank, p.Key != "all")})
		t.Share = append(t.Share, e.Pct/100)
	}
	d.Tables[ViewAgents] = t

	var ss sessions
	sq := periodQuery(q, p)
	sq.Set("sort", "cost")
	sq.Set("limit", "100")
	if err := getJSON(ctx, src, "/api/sessions", sq, &ss); err != nil {
		return d, err
	}
	t = Table{Headers: []string{"Session", "Cost", "Calls", "Tokens", "Agent", "Model", "Ended"},
		Right: []bool{false, true, true, true, false, false, false}}
	for _, se := range ss.Sessions {
		title := se.Title
		if title == "" {
			title = se.UID
		}
		t.Rows = append(t.Rows, []string{title, Money(se.Cost), Count(se.Messages), Count(se.Tokens), se.Agent, strings.Join(se.Models, ", "), se.End})
		t.Share = append(t.Share, share(se.Cost))
	}
	d.Tables[ViewSessions] = t

	var lr limitsResp
	if err := getJSON(ctx, src, "/api/limits", nil, &lr); err == nil {
		for _, w := range lr.Windows {
			l := Limit{Name: w.Account + " " + w.Window, Reset: w.Reset, Over: w.Over}
			switch {
			case w.Provider != nil:
				l.Percent, l.HasPct = w.Provider.Utilization, true
				if !w.Provider.ResetsAt.IsZero() {
					l.Reset = w.Provider.ResetsAt
				}
			case w.Percent != nil:
				l.Percent, l.HasPct = *w.Percent, true
			}
			if !l.HasPct {
				l.Detail = Money(w.Cost) + " · " + Count(w.Tokens) + " tokens"
			}
			d.Limits = append(d.Limits, l)
		}
	}
	return d, nil
}

func getJSON(ctx context.Context, src Source, path string, q url.Values, v any) error {
	body, err := src.Get(ctx, path, q)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(body, v); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}

func move(rank, prev int, ranged bool) string {
	switch {
	case !ranged:
		return ""
	case prev == 0:
		return "new"
	case prev > rank:
		return "▲" + strconv.Itoa(prev-rank)
	case prev < rank:
		return "▼" + strconv.Itoa(rank-prev)
	}
	return "="
}

func pct(f float64) string {
	return fmt.Sprintf("%.1f%%", 100*f)
}

// Money formats dollars with thousands separators: $1,234.50, or $0.0042
// for amounts under a cent.
func Money(v float64) string {
	if v != 0 && math.Abs(v) < 0.01 {
		return fmt.Sprintf("$%.4f", v)
	}
	s := strconv.FormatFloat(math.Abs(v), 'f', 2, 64)
	whole, frac, _ := strings.Cut(s, ".")
	sign := ""
	if v < 0 {
		sign = "-"
	}
	return sign + "$" + group(whole) + "." + frac
}

func group(digits string) string {
	if len(digits) <= 3 {
		return digits
	}
	var b strings.Builder
	pre := len(digits) % 3
	if pre > 0 {
		b.WriteString(digits[:pre])
	}
	for i := pre; i < len(digits); i += 3 {
		if b.Len() > 0 {
			b.WriteByte(',')
		}
		b.WriteString(digits[i : i+3])
	}
	return b.String()
}

// Count shortens a count: 950, 12.3K, 4.5M, 1.2B.
func Count(n int64) string {
	f := float64(n)
	switch {
	case n >= 1_000_000_000:
		return fmt.Sprintf("%.1fB", f/1e9)
	case n >= 1_000_000:
		return fmt.Sprintf("%.1fM", f/1e6)
	case n >= 10_000:
		return fmt.Sprintf("%.1fK", f/1e3)
	}
	return group(strconv.FormatInt(n, 10))
}

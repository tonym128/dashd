package web

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"strings"
	"time"

	"github.com/tonym128/dashd/internal/limits"
	"github.com/tonym128/dashd/internal/line"
)

// Plan-limit windows: how much of each subscription window is used, when it
// resets, and when the current pace would reach the limit. The maths is in
// internal/limits; this file shapes it for the page, the JSON API and MCP.

// limitStatuses measures the configured windows now.
func (s *Server) limitStatuses(ctx context.Context, now time.Time) ([]limits.Status, error) {
	return s.store.LimitStatuses(ctx, s.Limits, now)
}

// handleLimitsAPI serves GET /api/limits.
func (s *Server) handleLimitsAPI(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	now := s.Generated()
	statuses, err := s.limitStatuses(r.Context(), now)
	if err != nil {
		s.log.Error("limits api failed", "error", err)
		http.Error(w, "could not measure limits", http.StatusInternalServerError)
		return
	}
	if statuses == nil {
		statuses = []limits.Status{}
	}
	writeJSON(w, map[string]any{
		"generated":  now.UTC(),
		"configured": len(s.Limits.Accounts) > 0,
		"windows":    statuses,
	})
}

// handleLineAPI serves GET /api/line?session=<id>: the figures a remote
// `dashd line` renders. It is a few aggregate queries, cheap enough for a
// status line that polls.
func (s *Server) handleLineAPI(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	session := r.URL.Query().Get("session")
	if len(session) > 256 {
		http.Error(w, "session id too long", http.StatusBadRequest)
		return
	}
	q := r.URL.Query()
	// ?fields= (named segments, joined by ?sep=) or ?format= (a preset)
	// also renders the line; ?output=text returns only that text, for a
	// status line that is a one-line curl.
	var names []string
	if f := q.Get("fields"); f != "" {
		var err error
		if names, err = line.ParseFields(f); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
	}
	format := q.Get("format")
	if _, ok := line.Presets[format]; format != "" && !ok {
		// Templates are for the CLI; the API renders the presets only.
		http.Error(w, "format must be a preset: default, claude-code, tmux, prompt, full or tokens", http.StatusBadRequest)
		return
	}
	sep := q.Get("sep")
	if sep == "" {
		sep = " · "
	}
	if len(sep) > 16 {
		http.Error(w, "sep is too long", http.StatusBadRequest)
		return
	}
	now := s.Generated().In(time.Local)
	sum, err := line.Compute(r.Context(), s.store, s.Limits, session, now)
	if err != nil {
		s.log.Error("line api failed", "error", err)
		http.Error(w, "could not compute the summary", http.StatusInternalServerError)
		return
	}
	sum.Currency = shownCurrency()
	text := ""
	switch {
	case names != nil:
		text = line.RenderFields(sum, names, sep, now)
	case format != "" || q.Get("output") == "text":
		if text, err = line.Render(sum, format, now); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
	}
	if q.Get("output") == "text" {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		fmt.Fprintln(w, text)
		return
	}
	if text == "" {
		writeJSON(w, sum)
		return
	}
	writeJSON(w, struct {
		line.Summary
		Text string `json:"text"`
	}{sum, text})
}

// limitView is one window on the Planning page.
type limitView struct {
	Account, Plan, Window string
	Active                bool
	Used                  string
	Limit                 string
	Pct                   float64 // for the bar, capped at 100
	PctText               string
	State                 string // "ok", "warn", "over"
	Reset                 string
	Pace                  string
	LimitAt               string
	Provider              string
}

func limitViews(statuses []limits.Status, now time.Time) []limitView {
	out := make([]limitView, 0, len(statuses))
	for _, st := range statuses {
		v := limitView{Account: st.Account, Plan: st.Plan, Window: st.Window, Active: st.Active, State: "ok"}
		v.Used = fmt.Sprintf("%s tokens · %s", compactCount(st.Tokens), usd(st.Cost))
		var lim []string
		if st.LimitTokens > 0 {
			lim = append(lim, compactCount(st.LimitTokens)+" tokens")
		}
		if st.LimitUSD > 0 {
			lim = append(lim, usd(st.LimitUSD))
		}
		v.Limit = strings.Join(lim, " · ")
		pct, known := 0.0, false
		if st.Percent != nil {
			pct, known = *st.Percent, true
		}
		if st.Provider != nil {
			// The provider's figure is the one it enforces.
			pct, known = st.Provider.Utilization, true
			// Its reset goes in the Resets column below.
			v.Provider = fmt.Sprintf("%s reports %.0f%%, read %s", st.Provider.Provider, st.Provider.Utilization, agoText(st.Provider.ObservedAt, now))
		}
		if known {
			v.Pct = math.Min(100, pct)
			v.PctText = fmt.Sprintf("%.0f%%", pct)
			switch {
			case pct >= 100:
				v.State = "over"
			case pct >= 80 || st.LimitAt != nil:
				v.State = "warn"
			}
		}
		switch {
		case st.Provider != nil && !st.Provider.ResetsAt.IsZero():
			// The provider's reset is the one it enforces.
			v.Reset = untilText(st.Provider.ResetsAt, now)
		case !st.Active:
			v.Reset = "no block running"
		case !st.Reset.IsZero():
			v.Reset = untilText(st.Reset, now)
		}
		if st.Calls > 0 {
			v.Pace = fmt.Sprintf("%s tokens/min · %s/h", compactCount(int64(st.TokensPerMinute)), usd(st.CostPerHour))
		}
		if st.LimitAt != nil {
			v.LimitAt = untilText(*st.LimitAt, now)
		}
		out = append(out, v)
	}
	return out
}

// limitInsights warns about a window that is over, or on pace to be.
func limitInsights(views []limitView) []Insight {
	var out []Insight
	for _, v := range views {
		if v.State == "ok" {
			continue
		}
		in := Insight{ID: "limit-" + v.State + "-" + v.Account + "-" + v.Window, Category: "Limits", Severity: "warn",
			ActionLabel: "Open Planning", ActionURL: "/?view=planning"}
		switch {
		case v.State == "over":
			in.Headline = fmt.Sprintf("%s has used its %s window", v.Account, v.Window)
			in.Detail = "It resets " + v.Reset + "."
		case v.LimitAt != "":
			in.Headline = fmt.Sprintf("%s will reach its %s limit %s at this pace", v.Account, v.Window, v.LimitAt)
			in.Detail = fmt.Sprintf("%s used; the window resets %s.", v.PctText, v.Reset)
		default:
			in.Headline = fmt.Sprintf("%s has used %s of its %s window", v.Account, v.PctText, v.Window)
			in.Detail = "It resets " + v.Reset + "."
		}
		out = append(out, in)
	}
	return out
}

// compactCount writes 1234567 as 1.2M.
func compactCount(n int64) string {
	f := float64(n)
	switch {
	case f >= 1e9:
		return fmt.Sprintf("%.1fB", f/1e9)
	case f >= 1e6:
		return fmt.Sprintf("%.1fM", f/1e6)
	case f >= 1e3:
		return fmt.Sprintf("%.1fk", f/1e3)
	default:
		return fmt.Sprintf("%d", n)
	}
}

// untilText is "in 2h 13m (17:00)".
func untilText(t, now time.Time) string {
	d := t.Sub(now)
	if d <= 0 {
		return "now"
	}
	at := t.Local().Format("15:04")
	if d >= 24*time.Hour {
		at = t.Local().Format("Mon 15:04")
	}
	return "in " + shortDuration(d) + " (" + at + ")"
}

func agoText(t, now time.Time) string {
	d := now.Sub(t)
	if d < time.Minute {
		return "just now"
	}
	return shortDuration(d) + " ago"
}

func shortDuration(d time.Duration) string {
	d = d.Round(time.Minute)
	days := d / (24 * time.Hour)
	d -= days * 24 * time.Hour
	h := d / time.Hour
	m := (d - h*time.Hour) / time.Minute
	switch {
	case days > 0:
		return fmt.Sprintf("%dd %dh", days, h)
	case h > 0:
		return fmt.Sprintf("%dh %dm", h, m)
	default:
		return fmt.Sprintf("%dm", m)
	}
}

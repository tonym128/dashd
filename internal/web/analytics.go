package web

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"

	"github.com/tonym128/dashd/internal/store"
)

// Session analytics: why a session cost what it did. The split between the
// main agent and its subagents, the tools whose results fed the costliest
// turns, how close each call ran to the model's context window, and how well
// prompt caching worked. Every figure is derived from stored counts and names;
// no prompt or response text is read or kept.

// nearLimitShare is the share of a model's context window at which a call is
// marked as near the limit.
const nearLimitShare = 0.8

// mainAgentLabel names the calls no subagent made.
const mainAgentLabel = "main agent"

// subagentsJSON is the Subagents breakdown.
func subagentsJSON(stats []store.SubagentStat, totalCost float64) []map[string]any {
	out := make([]map[string]any, 0, len(stats))
	for _, st := range stats {
		name := st.Subagent
		if name == "" {
			name = mainAgentLabel
		}
		pct := 0.0
		if totalCost > 0 {
			pct = st.Cost / totalCost * 100
		}
		perCall := 0.0
		if st.Calls > 0 {
			perCall = st.Cost / float64(st.Calls)
		}
		out = append(out, map[string]any{
			"name":         name,
			"main":         st.Subagent == "",
			"sessions":     st.Sessions,
			"calls":        st.Calls,
			"tokens":       st.Tokens,
			"cost":         st.Cost,
			"per_call":     perCall,
			"avg_context":  st.AvgContext,
			"tool_uses":    st.ToolUses,
			"pct":          pct,
			"cost_display": usd(st.Cost),
		})
	}
	return out
}

// efficiency is the Efficiency breakdown.
type efficiency struct {
	// CacheHitPct is the share of prompt tokens served from cache.
	CacheHitPct float64 `json:"cache_hit_pct"`
	// CostPer1KOutput is spend per thousand generated tokens, reasoning
	// included.
	CostPer1KOutput float64 `json:"cost_per_1k_output"`
	// CacheSavings is what cache reads saved against the input rate, and
	// CostWithoutCache what the same work would have cost uncached.
	CacheSavings     float64 `json:"cache_savings_usd"`
	CostWithoutCache float64 `json:"cost_without_cache_usd"`
	// AvgContext is the mean prompt size per call.
	AvgContext  float64 `json:"avg_context_tokens"`
	CostPerCall float64 `json:"cost_per_call"`
}

func efficiencyOf(t store.Totals, savings float64) efficiency {
	e := efficiency{CacheSavings: savings, CostWithoutCache: t.Cost + savings}
	prompt := t.InputTokens + t.CacheReadTokens + t.CacheWriteTokens
	if prompt > 0 {
		e.CacheHitPct = float64(t.CacheReadTokens) / float64(prompt) * 100
	}
	if out := t.OutputTokens + t.ReasoningTokens; out > 0 {
		e.CostPer1KOutput = t.Cost / float64(out) * 1000
	}
	if t.Calls > 0 {
		e.AvgContext = float64(prompt) / float64(t.Calls)
		e.CostPerCall = t.Cost / float64(t.Calls)
	}
	return e
}

// toolFollowupsJSON ranks tools by the cost of the call that followed each of
// their results: the turns a tool's output fed most expensively into.
func toolFollowupsJSON(tools []store.ToolStat) []map[string]any {
	out := make([]map[string]any, 0, len(tools))
	for _, t := range tools {
		out = append(out, map[string]any{
			"tool":          t.Tool,
			"calls":         t.Calls,
			"errors":        t.Errors,
			"followup_cost": t.Cost,
			"avg_followup":  t.AvgCost(),
			"max_followup":  t.MaxCost,
			"tool_seconds":  t.Seconds,
		})
	}
	sort.SliceStable(out, func(i, j int) bool {
		return out[i]["avg_followup"].(float64) > out[j]["avg_followup"].(float64)
	})
	return out
}

// contextPoint is one call's context size.
type contextPoint struct {
	TS        int64   `json:"ts"`
	Model     string  `json:"model"`
	Subagent  string  `json:"subagent,omitempty"`
	Context   int64   `json:"context_tokens"`
	Limit     int     `json:"limit_tokens,omitempty"`
	Share     float64 `json:"limit_share,omitempty"`
	Compacted bool    `json:"compacted,omitempty"`
	ToolUses  int     `json:"tool_uses,omitempty"`
	Cost      float64 `json:"cost_usd"`
}

// contextPressure is a session's context size over its calls.
type contextPressure struct {
	Points      []contextPoint `json:"points"`
	Peak        int64          `json:"peak_tokens"`
	PeakShare   float64        `json:"peak_limit_share,omitempty"`
	Limit       int            `json:"limit_tokens,omitempty"`
	NearLimit   int            `json:"near_limit_calls"`
	Compactions int            `json:"compactions"`

	// The SVG for the session page: a 300x60 box, the context line, the
	// limit line (when known) and a tick per compaction.
	SVGPoints string   `json:"-"`
	LimitY    string   `json:"-"`
	Marks     []string `json:"-"`
	OK        bool     `json:"-"`
}

// sessionContext builds the context-pressure series from a session's calls.
// limit gives a model's context window, 0 when unknown.
func sessionContext(calls []store.CallRow, limit func(string) int) contextPressure {
	var cp contextPressure
	cp.Points = []contextPoint{}
	for _, c := range calls {
		p := contextPoint{TS: c.TS, Model: c.Model, Subagent: c.Subagent,
			Context:   c.InputTokens + c.CacheReadTokens + c.CacheWriteTokens,
			Compacted: c.Compacted, ToolUses: c.ToolUses, Cost: c.Cost}
		if limit != nil {
			if l := limit(c.Model); l > 0 {
				p.Limit = l
				p.Share = float64(p.Context) / float64(l)
				if l > cp.Limit {
					cp.Limit = l
				}
			}
		}
		if p.Share >= nearLimitShare {
			cp.NearLimit++
		}
		if p.Compacted {
			cp.Compactions++
		}
		if p.Context > cp.Peak {
			cp.Peak = p.Context
		}
		if p.Share > cp.PeakShare {
			cp.PeakShare = p.Share
		}
		cp.Points = append(cp.Points, p)
	}
	if len(cp.Points) < 2 || cp.Peak <= 0 {
		return cp
	}
	// Plotted by call order rather than time, so a long idle gap does not
	// squeeze the calls either side of it together.
	top := float64(cp.Peak)
	if cp.Limit > 0 && float64(cp.Limit) > top {
		top = float64(cp.Limit)
	}
	n := len(cp.Points) - 1
	var b strings.Builder
	for i, p := range cp.Points {
		x := float64(i) / float64(n) * 300
		y := 58 - float64(p.Context)/top*56
		if i > 0 {
			b.WriteByte(' ')
		}
		fmt.Fprintf(&b, "%.1f,%.1f", x, y)
		if p.Compacted {
			cp.Marks = append(cp.Marks, fmt.Sprintf("%.1f", x))
		}
	}
	cp.SVGPoints = b.String()
	if cp.Limit > 0 {
		cp.LimitY = fmt.Sprintf("%.1f", 58-float64(cp.Limit)/top*56)
	}
	cp.OK = true
	return cp
}

// childView is one subagent session on its parent's page.
type childView struct {
	URL, Subagent, Calls, Tokens, Cost string
}

func childViews(rows []store.SessionRow) []childView {
	out := make([]childView, 0, len(rows))
	for _, r := range rows {
		name := r.Subagent
		if name == "" {
			name = "subagent"
		}
		out = append(out, childView{URL: "/session?uid=" + url.QueryEscape(r.UID), Subagent: name,
			Calls: fmt.Sprint(r.Calls), Tokens: formatCompact(r.TotalTokens), Cost: usd(r.Cost)})
	}
	return out
}

// handleAnalyticsAPI serves GET /api/analytics: the subagent split, tool
// follow-up costs and efficiency for the usual filters, and with ?session=
// that session's context pressure and subagent sessions.
func (s *Server) handleAnalyticsAPI(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	q := r.URL.Query()
	filter, _, err := parseFilter(q)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	session := q.Get("session")
	if len(session) > 256 {
		http.Error(w, "session id too long", http.StatusBadRequest)
		return
	}
	ctx := r.Context()
	s.applyTagFilter(ctx, &filter, q)
	out, err := s.analytics(ctx, filter, session)
	if err != nil {
		s.log.Error("analytics api failed", "error", err)
		http.Error(w, "could not compute analytics", http.StatusInternalServerError)
		return
	}
	writeJSON(w, out)
}

// analytics assembles the /api/analytics document; the MCP tool serves the
// same one.
func (s *Server) analytics(ctx context.Context, filter store.Filter, session string) (map[string]any, error) {
	out, err := BuildAnalytics(ctx, s.store, filter, session, s.Pricer, s.ContextLimit)
	if err != nil {
		return nil, err
	}
	out["generated"] = s.Generated().UTC()
	return out, nil
}

// BuildAnalytics is the session-analytics document: the subagent split, tool
// follow-up costs and efficiency for filter, and for a non-empty session its
// context pressure and subagent sessions. price values cache savings and
// limit gives context windows; either may be nil.
func BuildAnalytics(ctx context.Context, st *store.Store, filter store.Filter, session string,
	price PriceFunc, limit func(string) int) (map[string]any, error) {
	var totals store.Totals
	var subs []store.SubagentStat
	var tools []store.ToolStat
	var models []store.ModelStat
	if err := st.ReadTx(ctx, func(tx *store.Store) error {
		var err error
		if totals, err = tx.Totals(ctx, filter); err != nil {
			return err
		}
		if subs, err = tx.Subagents(ctx, filter); err != nil {
			return err
		}
		if tools, err = tx.Tools(ctx, filter); err != nil {
			return err
		}
		models, err = tx.Models(ctx, filter)
		return err
	}); err != nil {
		return nil, err
	}
	out := map[string]any{
		"subagents":  subagentsJSON(subs, totals.Cost),
		"tools":      toolFollowupsJSON(tools),
		"efficiency": efficiencyOf(totals, cacheSavings(models, price)),
	}
	if session != "" {
		row, ok, err := st.Session(ctx, session)
		if err != nil {
			return nil, err
		}
		if ok {
			calls, err := st.SessionCalls(ctx, session)
			if err != nil {
				return nil, err
			}
			children, err := st.SessionChildren(ctx, session)
			if err != nil {
				return nil, err
			}
			kids := make([]map[string]any, 0, len(children))
			for _, c := range children {
				kids = append(kids, map[string]any{"uid": c.UID, "subagent": c.Subagent,
					"calls": c.Calls, "total_tokens": c.TotalTokens, "cost_usd": c.Cost})
			}
			out["session"] = map[string]any{
				"uid":        row.UID,
				"parent_uid": row.ParentUID,
				"subagent":   row.Subagent,
				"context":    sessionContext(calls, limit),
				"subagents":  kids,
			}
		} else {
			out["session"] = nil
		}
	}
	return out, nil
}

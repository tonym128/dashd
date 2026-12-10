package web

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"time"

	"github.com/tonym128/dashd/internal/store"
)

// The leaderboard ranks models, agents, projects, repositories, machines or
// developers by cost, tokens, output tokens, calls or speed, and shows how
// each moved since the previous period of the same length.
//
// Developers follow the Team view's rule: those the viewer may not see are
// folded into one unnamed group, and ranks are counted among the entries the
// viewer sees, so a gap in the numbering cannot give a private developer's
// place away.

// leaderMetrics are the orderings a leaderboard offers.
var leaderMetrics = map[string]func(store.LeaderRow) float64{
	"cost":   func(r store.LeaderRow) float64 { return r.Cost },
	"tokens": func(r store.LeaderRow) float64 { return float64(r.Tokens) },
	"output": func(r store.LeaderRow) float64 { return float64(r.OutputTokens) },
	"calls":  func(r store.LeaderRow) float64 { return float64(r.Calls) },
	"tps":    func(r store.LeaderRow) float64 { return r.TPS() },
}

// leaderMinTimed is how much model time an entry needs before it is ranked
// by speed: a single quick call says little about a model's throughput.
const leaderMinTimed = 30.0

type leaderEntry struct {
	Rank     int     `json:"rank"`
	Key      string  `json:"key"`
	You      bool    `json:"you,omitempty"`
	Value    float64 `json:"value"`
	Cost     float64 `json:"cost_usd"`
	Tokens   int64   `json:"total_tokens"`
	Output   int64   `json:"output_tokens"`
	Calls    int     `json:"calls"`
	Sessions int     `json:"sessions"`
	TPS      float64 `json:"tps,omitempty"`
	// Pct is the entry's share of the metric's total; 0 for speed.
	Pct    float64 `json:"pct"`
	LastTS int64   `json:"last_ts"`
	// PrevRank is the entry's place in the previous period; 0 when it was
	// not ranked then, or there is no previous period.
	PrevRank  int     `json:"prev_rank,omitempty"`
	PrevValue float64 `json:"prev_value,omitempty"`
}

type leaderGroup struct {
	Developers int     `json:"developers,omitempty"`
	Cost       float64 `json:"cost_usd"`
	Tokens     int64   `json:"total_tokens"`
	Calls      int     `json:"calls"`
}

type leaderDoc struct {
	By     string `json:"by"`
	Metric string `json:"metric"`
	// From and To bound the period; PrevFrom and PrevTo the one it is
	// compared with. All are empty for all-time.
	From     string        `json:"from,omitempty"`
	To       string        `json:"to,omitempty"`
	PrevFrom string        `json:"prev_from,omitempty"`
	PrevTo   string        `json:"prev_to,omitempty"`
	Total    leaderGroup   `json:"total"`
	Entries  []leaderEntry `json:"entries"`
	// More counts ranked entries past the limit.
	More int `json:"more,omitempty"`
	// Private is the developers this viewer may not see; Unattributed the
	// usage no developer is named on. Both only for by=developer.
	Private      *leaderGroup `json:"private,omitempty"`
	Unattributed *leaderGroup `json:"unattributed,omitempty"`
}

// leaderQuery is a parsed leaderboard request.
type leaderQuery struct {
	by, metric string
	limit      int
}

func parseLeaderQuery(q url.Values) (leaderQuery, error) {
	lq := leaderQuery{by: q.Get("by"), metric: q.Get("metric"), limit: 10}
	if lq.by == "" {
		lq.by = "model"
	}
	if lq.metric == "" {
		lq.metric = "cost"
	}
	if _, ok := store.LeaderDimensions[lq.by]; !ok {
		return lq, fmt.Errorf("by must be model, agent, project, repo, machine or developer")
	}
	if _, ok := leaderMetrics[lq.metric]; !ok {
		return lq, fmt.Errorf("metric must be cost, tokens, output, calls or tps")
	}
	if v := q.Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 100 {
			return lq, fmt.Errorf("limit must be 1-100")
		}
		lq.limit = n
	}
	return lq, nil
}

// previousPeriod is the period of the same length that ends where filter's
// begins; ok is false when filter is not bounded at both ends.
func previousPeriod(f store.Filter) (store.Filter, bool) {
	if f.DateFrom == nil || f.DateTo == nil || !f.DateTo.After(*f.DateFrom) {
		return f, false
	}
	span := f.DateTo.Sub(*f.DateFrom) + time.Second
	from, to := f.DateFrom.Add(-span), f.DateFrom.Add(-time.Second)
	f.DateFrom, f.DateTo = &from, &to
	return f, true
}

func (s *Server) leaderboard(ctx context.Context, filter store.Filter, lq leaderQuery) (leaderDoc, error) {
	doc := leaderDoc{By: lq.by, Metric: lq.metric, Entries: []leaderEntry{}}
	vis, err := s.visibility(ctx)
	if err != nil {
		return doc, err
	}
	prevFilter, hasPrev := previousPeriod(filter)
	var cur, prev []store.LeaderRow
	if err := s.store.ReadTx(ctx, func(st *store.Store) error {
		var err error
		if cur, err = st.Leaderboard(ctx, filter, lq.by); err != nil || !hasPrev {
			return err
		}
		prev, err = st.Leaderboard(ctx, prevFilter, lq.by)
		return err
	}); err != nil {
		return doc, err
	}
	if filter.DateFrom != nil && filter.DateTo != nil {
		doc.From, doc.To = filter.DateFrom.Format("2006-01-02"), filter.DateTo.Format("2006-01-02")
	}
	if hasPrev {
		doc.PrevFrom, doc.PrevTo = prevFilter.DateFrom.Format("2006-01-02"), prevFilter.DateTo.Format("2006-01-02")
	}
	metric := leaderMetrics[lq.metric]

	// rank orders the entries that may be named and ranked, best first.
	rank := func(rows []store.LeaderRow) []store.LeaderRow {
		var out []store.LeaderRow
		for _, r := range rows {
			if lq.by == "developer" && (r.Key == "" || !vis.canSee(r.Key)) {
				continue
			}
			if lq.metric == "tps" && r.LLMSeconds < leaderMinTimed {
				continue
			}
			if metric(r) <= 0 {
				continue
			}
			out = append(out, r)
		}
		sort.SliceStable(out, func(i, j int) bool {
			if a, b := metric(out[i]), metric(out[j]); a != b {
				return a > b
			}
			return out[i].Key < out[j].Key
		})
		return out
	}

	var metricTotal float64
	for _, r := range cur {
		doc.Total.Cost += r.Cost
		doc.Total.Tokens += r.Tokens
		doc.Total.Calls += r.Calls
		metricTotal += metric(r)
		if lq.by != "developer" {
			continue
		}
		var g **leaderGroup
		switch {
		case r.Key == "":
			g = &doc.Unattributed
		case !vis.canSee(r.Key):
			g = &doc.Private
		default:
			continue
		}
		if *g == nil {
			*g = &leaderGroup{}
		}
		(*g).Cost += r.Cost
		(*g).Tokens += r.Tokens
		(*g).Calls += r.Calls
		if r.Key != "" {
			(*g).Developers++
		}
	}

	prevPlace := map[string]int{}
	prevValue := map[string]float64{}
	for i, r := range rank(prev) {
		prevPlace[r.Key], prevValue[r.Key] = i+1, metric(r)
	}
	ranked := rank(cur)
	if len(ranked) > lq.limit {
		doc.More = len(ranked) - lq.limit
		ranked = ranked[:lq.limit]
	}
	for i, r := range ranked {
		e := leaderEntry{Rank: i + 1, Key: r.Key, Value: metric(r), Cost: r.Cost, Tokens: r.Tokens,
			Output: r.OutputTokens, Calls: r.Calls, Sessions: r.Sessions, TPS: r.TPS(), LastTS: r.LastTS,
			PrevRank: prevPlace[r.Key], PrevValue: prevValue[r.Key]}
		e.You = lq.by == "developer" && r.Key == vis.viewer.Developer
		if lq.metric != "tps" && metricTotal > 0 {
			e.Pct = e.Value / metricTotal * 100
		}
		doc.Entries = append(doc.Entries, e)
	}
	return doc, nil
}

// handleLeaderboardAPI serves GET /api/leaderboard?by=&metric=&limit= with
// the dashboard's usual filters (range, date_from, model, ...).
func (s *Server) handleLeaderboardAPI(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	q := r.URL.Query()
	lq, err := parseLeaderQuery(q)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	filter, _, err := parseFilter(q)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	s.applyTagFilter(r.Context(), &filter, q)
	doc, err := s.leaderboard(r.Context(), filter, lq)
	if err != nil {
		s.log.Error("leaderboard api failed", "error", err)
		http.Error(w, "could not compute the leaderboard", http.StatusInternalServerError)
		return
	}
	writeJSON(w, doc)
}

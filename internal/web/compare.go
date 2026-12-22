package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"sort"

	"github.com/tonym128/dashd/internal/store"
)

// The comparison sets machines, projects or developers side by side over the
// page's range and filters: totals, what each spent most on, and spend per day.
//
// Developers follow the Team view's rule: those the viewer may not see are
// never offered, naming one is refused, and their usage is one unnamed group.

const (
	// compareMax is how many entries fit side by side.
	compareMax = 6
	// compareTopN is how many models, projects and agents each entry lists.
	compareTopN = 5
	// compareDefault is how many entries are compared when none are named.
	compareDefault = 2
)

// errPrivateDeveloper is naming a developer the viewer may not see. It is the
// same answer for one who does not exist, so it cannot be used to look.
var errPrivateDeveloper = errors.New("that developer's usage is private")

type compareOption struct {
	Key  string  `json:"key"`
	You  bool    `json:"you,omitempty"`
	Cost float64 `json:"cost_usd"`
}

// compareTop is one line of an entry's top models, projects, agents or
// machines. Pct is its share of the entry's cost.
type compareTop struct {
	Name  string  `json:"name"`
	Cost  float64 `json:"cost_usd"`
	Calls int     `json:"calls"`
	Pct   float64 `json:"pct"`
}

type compareEntry struct {
	Key      string  `json:"key"`
	You      bool    `json:"you,omitempty"`
	Cost     float64 `json:"cost_usd"`
	Calls    int     `json:"calls"`
	Sessions int     `json:"sessions"`
	Tokens   int64   `json:"total_tokens"`
	// CacheHitPct is the share of prompt tokens served from cache.
	CacheHitPct float64 `json:"cache_hit_pct"`
	CostPerCall float64 `json:"cost_per_call"`
	// Unpriced counts calls with no known rate, which Cost leaves out.
	Unpriced int `json:"unpriced,omitempty"`
	// Pct is the entry's share of the whole view's cost.
	Pct float64 `json:"pct"`
	// Top is keyed by the dimensions in compareDoc.Top.
	Top map[string][]compareTop `json:"top"`
	// Daily is the entry's cost on each of compareDoc.Days.
	Daily []float64 `json:"daily"`
}

type compareDoc struct {
	By    string      `json:"by"`
	From  string      `json:"from,omitempty"`
	To    string      `json:"to,omitempty"`
	Max   int         `json:"max"`
	Total leaderGroup `json:"total"`
	// Options is what can be compared in this view, costliest first.
	Options []compareOption `json:"options"`
	// Top names the lists each entry has, in order.
	Top     []string       `json:"top"`
	Days    []string       `json:"days"`
	Entries []compareEntry `json:"entries"`
	// Private and Unattributed are as on the leaderboard; only for
	// by=developer.
	Private      *leaderGroup `json:"private,omitempty"`
	Unattributed *leaderGroup `json:"unattributed,omitempty"`
}

// compareTopBy reads the value of a list's dimension from a row.
var compareTopBy = map[string]func(store.CompareRow) string{
	"model":   func(r store.CompareRow) string { return r.Model },
	"project": func(r store.CompareRow) string { return r.Project },
	"agent":   func(r store.CompareRow) string { return r.Agent },
	"machine": func(r store.CompareRow) string { return r.Machine },
}

// compareQuery is a parsed comparison request.
type compareQuery struct {
	by   string
	keys []string
	// auto is that no selection was given: compare the costliest.
	auto bool
}

// parseCompareQuery reads by= and with=. with is repeated once per entry and
// not split at commas, which a project directory may contain; an empty one
// means nothing is selected.
func parseCompareQuery(q url.Values) (compareQuery, error) {
	cq := compareQuery{by: q.Get("by"), auto: !q.Has("with")}
	if cq.by == "" {
		cq.by = "machine"
	}
	if _, ok := store.CompareDimensions[cq.by]; !ok {
		return cq, fmt.Errorf("by must be machine, project or developer")
	}
	for _, k := range q["with"] {
		if k != "" && !slices.Contains(cq.keys, k) {
			cq.keys = append(cq.keys, k)
		}
	}
	if len(cq.keys) > compareMax {
		return cq, fmt.Errorf("compare at most %d at a time", compareMax)
	}
	return cq, nil
}

func (s *Server) compare(ctx context.Context, filter store.Filter, cq compareQuery) (compareDoc, error) {
	doc := compareDoc{By: cq.by, Max: compareMax, Options: []compareOption{}, Days: []string{}, Entries: []compareEntry{}}
	for _, d := range []string{"model", "project", "agent"} {
		if d == cq.by {
			d = "machine"
		}
		doc.Top = append(doc.Top, d)
	}
	if filter.DateFrom != nil {
		doc.From = filter.DateFrom.Format("2006-01-02")
	}
	if filter.DateTo != nil {
		doc.To = filter.DateTo.Format("2006-01-02")
	}
	byDeveloper := cq.by == "developer"
	vis, err := s.visibility(ctx)
	if err != nil {
		return doc, err
	}
	if byDeveloper {
		for _, k := range cq.keys {
			if !vis.canSee(k) {
				return doc, errPrivateDeveloper
			}
		}
	}

	totals := map[string]store.LeaderRow{}
	var rows []store.CompareRow
	keys := cq.keys
	if err := s.store.ReadTx(ctx, func(st *store.Store) error {
		all, err := st.Leaderboard(ctx, filter, cq.by)
		if err != nil {
			return err
		}
		sort.SliceStable(all, func(i, j int) bool {
			if all[i].Cost != all[j].Cost {
				return all[i].Cost > all[j].Cost
			}
			return all[i].Key < all[j].Key
		})
		for _, r := range all {
			addToGroup(&doc.Total, r)
			switch {
			case r.Key == "":
				if byDeveloper {
					doc.Unattributed = &leaderGroup{}
					addToGroup(doc.Unattributed, r)
				}
			case byDeveloper && !vis.canSee(r.Key):
				if doc.Private == nil {
					doc.Private = &leaderGroup{}
				}
				addToGroup(doc.Private, r)
				doc.Private.Developers++
			default:
				totals[r.Key] = r
				doc.Options = append(doc.Options, compareOption{Key: r.Key, Cost: r.Cost,
					You: byDeveloper && r.Key == vis.viewer.Developer})
			}
		}
		if cq.auto {
			for _, o := range doc.Options[:min(compareDefault, len(doc.Options))] {
				keys = append(keys, o.Key)
			}
		}
		rows, err = st.Compare(ctx, filter, cq.by, keys)
		return err
	}); err != nil {
		return doc, err
	}

	byKey := map[string][]store.CompareRow{}
	dayAt := map[string]int{}
	for _, r := range rows {
		byKey[r.Key] = append(byKey[r.Key], r)
		// A call with no timestamp has no day to be drawn on.
		if _, seen := dayAt[r.Day]; !seen && r.Day != "" {
			dayAt[r.Day] = 0
			doc.Days = append(doc.Days, r.Day)
		}
	}
	sort.Strings(doc.Days)
	for i, d := range doc.Days {
		dayAt[d] = i
	}
	for _, k := range keys {
		t := totals[k]
		e := compareEntry{Key: k, You: byDeveloper && k == vis.viewer.Developer, Cost: t.Cost, Calls: t.Calls,
			Sessions: t.Sessions, Tokens: t.Tokens, Top: map[string][]compareTop{}, Daily: make([]float64, len(doc.Days))}
		sum := store.Totals{Cost: t.Cost, Calls: t.Calls}
		for _, r := range byKey[k] {
			sum.InputTokens += r.InputTokens
			sum.CacheReadTokens += r.CacheReadTokens
			sum.CacheWriteTokens += r.CacheWriteTokens
			e.Unpriced += r.Unpriced
			if i, ok := dayAt[r.Day]; ok {
				e.Daily[i] += r.Cost
			}
		}
		// The Efficiency breakdown's definitions, so the two agree.
		eff := efficiencyOf(sum, 0)
		e.CacheHitPct, e.CostPerCall = eff.CacheHitPct, eff.CostPerCall
		if doc.Total.Cost > 0 {
			e.Pct = e.Cost / doc.Total.Cost * 100
		}
		for _, d := range doc.Top {
			e.Top[d] = topOf(byKey[k], compareTopBy[d], e.Cost)
		}
		doc.Entries = append(doc.Entries, e)
	}
	return doc, nil
}

func addToGroup(g *leaderGroup, r store.LeaderRow) {
	g.Cost += r.Cost
	g.Tokens += r.Tokens
	g.Calls += r.Calls
}

// topOf sums rows by one of their values and keeps the costliest, falling back
// to calls so usage with no price is still listed.
func topOf(rows []store.CompareRow, value func(store.CompareRow) string, total float64) []compareTop {
	at := map[string]int{}
	out := []compareTop{}
	for _, r := range rows {
		name := value(r)
		i, ok := at[name]
		if !ok {
			i = len(out)
			at[name] = i
			out = append(out, compareTop{Name: name})
		}
		out[i].Cost += r.Cost
		out[i].Calls += r.Calls
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Cost != b.Cost {
			return a.Cost > b.Cost
		}
		if a.Calls != b.Calls {
			return a.Calls > b.Calls
		}
		return a.Name < b.Name
	})
	out = out[:min(compareTopN, len(out))]
	for i := range out {
		if total > 0 {
			out[i].Pct = out[i].Cost / total * 100
		}
	}
	return out
}

// handleCompareAPI serves GET /api/compare?by=&with=&with= with the
// dashboard's usual filters.
func (s *Server) handleCompareAPI(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	q := r.URL.Query()
	cq, err := parseCompareQuery(q)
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
	doc, err := s.compare(r.Context(), filter, cq)
	if errors.Is(err, errPrivateDeveloper) {
		http.Error(w, err.Error(), http.StatusForbidden)
		return
	}
	if err != nil {
		s.log.Error("compare api failed", "error", err)
		http.Error(w, "could not compute the comparison", http.StatusInternalServerError)
		return
	}
	writeJSON(w, doc)
}

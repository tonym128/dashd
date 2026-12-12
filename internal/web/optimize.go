package web

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/tonym128/dashd/internal/model"
	"github.com/tonym128/dashd/internal/store"
)

// Cost-saving recommendations: spend that a setting or a habit could have
// avoided, each with what it would have saved and how that figure was got.
//
// Everything here is read from the stored calls, so it works the same on a
// laptop and on a team server. dashd never stores prompts, tool arguments or
// file names, so a finding is about models, cache and context sizes, never
// about which file was read twice.

const (
	// OptimizeDefaultDays is the window when the filter names no dates.
	OptimizeDefaultDays = 30

	// Anthropic's prompt cache lives five minutes unless it was written
	// with the one-hour lifetime.
	cacheTTL   = 5 * time.Minute
	cacheTTL1h = time.Hour
	// A re-cache smaller than this after a break is the system prompt being
	// written again, not a conversation.
	rebuildMinTokens = 20_000
	// contextThreshold is the prompt size above which a call is carrying
	// more context than most tasks need.
	contextThreshold = 100_000
	// A cheaper model is suggested only if the same calls would have cost at
	// most this share of what they did.
	cheaperRatio = 0.7
	// reasoningShare is the share of generated tokens spent reasoning above
	// which a lower effort is suggested.
	reasoningShare = 0.4
	// minSavings keeps pocket change out of the list.
	minSavings = 1.0
	// expensiveSessionMin is the least a session must cost to be named as an
	// outlier, and expensiveSessionX how many times its project's average.
	expensiveSessionMin = 5.0
	expensiveSessionX   = 2.0
)

// Recommendation groups.
const (
	GroupFix   = "fix"   // a setting to change
	GroupHabit = "habit" // how sessions are run
	GroupFYI   = "fyi"   // worth knowing; may be money well spent
)

// Bases say where a savings figure comes from.
const (
	BasisMeasured  = "measured"  // money that was spent on exactly this
	BasisEstimated = "estimated" // a model of what the change would save
)

// Recommendation is one way to spend less.
type Recommendation struct {
	ID    string `json:"id"`
	Group string `json:"group"`
	Title string `json:"title"`
	// Detail says what was found, with the figures behind it.
	Detail string `json:"detail"`
	// Fix says what to change.
	Fix string `json:"fix"`
	// SpendUSD is what the calls the finding is about cost.
	SpendUSD float64 `json:"spend_usd"`
	// SavingsUSD is what the change would have saved over the window, and
	// Basis says how that was worked out.
	SavingsUSD float64 `json:"savings_usd"`
	Basis      string  `json:"basis,omitempty"`
	Model      string  `json:"model,omitempty"`
	Project    string  `json:"project,omitempty"`
	SessionUID string  `json:"session_uid,omitempty"`
}

// OptimizeReport is the recommendations for one window.
type OptimizeReport struct {
	From     string  `json:"from,omitempty"`
	To       string  `json:"to,omitempty"`
	SpendUSD float64 `json:"spend_usd"`
	// SavingsUSD adds up the fix and habit findings. Findings can cover the
	// same calls (a long session can also have been re-cached), so it is a
	// ceiling, not a promise.
	SavingsUSD    float64          `json:"savings_usd"`
	Calls         int              `json:"calls"`
	UnpricedCalls int              `json:"unpriced_calls"`
	Items         []Recommendation `json:"recommendations"`
}

// OptimizeWindow gives f the default window, the last OptimizeDefaultDays
// days, when it names no dates.
func OptimizeWindow(f store.Filter, now time.Time) store.Filter {
	if f.DateFrom != nil || f.DateTo != nil {
		return f
	}
	from := localDay(now).AddDate(0, 0, -(OptimizeDefaultDays - 1))
	to := localDay(now).AddDate(0, 0, 1).Add(-time.Second)
	f.DateFrom, f.DateTo = &from, &to
	return f
}

// modelUse is what one model's calls cost, and what the same calls would have
// cost on each other model of the same provider.
type modelUse struct {
	agents map[string]bool
	sub    tierUse // calls made by subagents
	main   tierUse // the main agent's calls
	// subByName is subagent type -> cost.
	subByName map[string]float64
	// mainByProject is project -> main-agent cost.
	mainByProject map[string]float64

	reasoning, output int64
	reasoningCost     float64
	reasoningCalls    int
}

type tierUse struct {
	calls int
	cost  float64
	// reprice is the calls' cost on this model at the price in force when
	// each was made, worked out the same way as alt, the same on each
	// candidate, so the two compare like for like. altFailed marks
	// candidates that could not price some call.
	reprice   float64
	alt       map[string]float64
	altFailed map[string]bool
}

func (t *tierUse) add(c store.OptimizeCall, price PriceFunc, cands []string) {
	t.calls++
	t.cost += c.Cost
	orig, ok := price(c.Model, c.Input, c.Output, c.CacheRead, c.CacheWrite, c.CacheWrite1h, c.TS)
	if !ok {
		return
	}
	t.reprice += orig
	if t.alt == nil {
		t.alt, t.altFailed = map[string]float64{}, map[string]bool{}
	}
	for _, m := range cands {
		v, ok := price(m, c.Input, c.Output, c.CacheRead, c.CacheWrite, c.CacheWrite1h, c.TS)
		if !ok {
			t.altFailed[m] = true
			continue
		}
		t.alt[m] += v
	}
}

// cheaper picks the candidate a step down rather than the cheapest: of the
// models that would have cost at most cheaperRatio as much, the dearest. It
// returns the candidate and the savings on the calls' actual cost.
func (t tierUse) cheaper() (string, float64) {
	if t.reprice <= 0 || t.cost <= 0 {
		return "", 0
	}
	best, bestRatio := "", 0.0
	for m, v := range t.alt {
		if t.altFailed[m] || v <= 0 {
			continue
		}
		r := v / t.reprice
		if r > cheaperRatio {
			continue
		}
		if r > bestRatio || (r == bestRatio && m < best) {
			best, bestRatio = m, r
		}
	}
	if best == "" {
		return "", 0
	}
	return best, t.cost * (1 - bestRatio)
}

// sessionUse is one session's running state while its calls stream past.
type sessionUse struct {
	uid, project, agent string
	cost                float64
	prevTS              int64
	saw1h               bool
}

// BuildOptimize works out the recommendations for the calls matching f.
// price re-costs tokens on another model; without it, only the findings
// that need no repricing are made.
func BuildOptimize(ctx context.Context, st *store.Store, f store.Filter, price PriceFunc) (OptimizeReport, error) {
	var rep OptimizeReport
	if f.DateFrom != nil {
		rep.From = f.DateFrom.Local().Format("2006-01-02")
	}
	if f.DateTo != nil {
		rep.To = f.DateTo.Local().Format("2006-01-02")
	}
	if price == nil {
		price = func(string, int64, int64, int64, int64, int64, int64) (float64, bool) { return 0, false }
	}

	var known []string
	uses := map[string]*modelUse{}
	candCache := map[string][]string{}
	candidates := func(m string) []string {
		if c, ok := candCache[m]; ok {
			return c
		}
		prov := model.Provider(m)
		var out []string
		for _, k := range known {
			if k == m || k == "" || model.Provider(k) != prov {
				continue
			}
			out = append(out, k)
		}
		candCache[m] = out
		return out
	}

	var (
		cur      *sessionUse
		sessions []sessionUse

		rebuilds, rebuildSessions int
		rebuildPremium            float64
		rebuildTop                = map[string]float64{}

		longCalls  int
		longCost   float64
		longTokens int64
		longTop    = map[string]float64{}
		longSess   = map[string]bool{}
	)
	finish := func() {
		if cur != nil {
			sessions = append(sessions, *cur)
		}
	}

	err := st.ReadTx(ctx, func(tx *store.Store) error {
		var err error
		if known, _, _, _, _, err = tx.Facets(ctx); err != nil {
			return err
		}
		return tx.OptimizeCalls(ctx, f, func(c store.OptimizeCall) error {
			rep.Calls++
			rep.SpendUSD += c.Cost
			if !c.Priced {
				rep.UnpricedCalls++
			}
			if cur == nil || cur.uid != c.SessionUID {
				finish()
				cur = &sessionUse{uid: c.SessionUID, project: c.Project, agent: c.Agent}
			}
			cur.cost += c.Cost

			// Cache rebuilt after a break longer than the cache lives.
			ttl := cacheTTL
			if cur.saw1h || c.CacheWrite1h > 0 {
				ttl = cacheTTL1h
			}
			if c.Priced && cur.prevTS > 0 && c.TS > 0 && time.Duration(c.TS-cur.prevTS)*time.Second > ttl &&
				c.CacheWrite >= rebuildMinTokens && c.CacheWrite > c.CacheRead {
				write, ok1 := price(c.Model, 0, 0, 0, c.CacheWrite, c.CacheWrite1h, c.TS)
				read, ok2 := price(c.Model, 0, 0, c.CacheWrite, 0, 0, c.TS)
				if ok1 && ok2 && write > read {
					if rebuildTop[c.SessionUID] == 0 {
						rebuildSessions++
					}
					rebuilds++
					rebuildPremium += write - read
					rebuildTop[c.SessionUID] += write - read
				}
			}
			if c.TS > 0 {
				cur.prevTS = c.TS
			}
			cur.saw1h = cur.saw1h || c.CacheWrite1h > 0

			if !c.Priced || c.Model == "" {
				return nil
			}

			// Context carried above the threshold, priced at the cheapest
			// rate it could have been: a cache read.
			if prompt := c.Input + c.CacheRead + c.CacheWrite; prompt > contextThreshold {
				if v, ok := price(c.Model, 0, 0, prompt-contextThreshold, 0, 0, c.TS); ok && v > 0 {
					longCalls++
					longCost += v
					longTokens += prompt - contextThreshold
					longTop[c.SessionUID] += v
					longSess[c.SessionUID] = true
				}
			}

			u := uses[c.Model]
			if u == nil {
				u = &modelUse{agents: map[string]bool{}, subByName: map[string]float64{}, mainByProject: map[string]float64{}}
				uses[c.Model] = u
			}
			u.agents[c.Agent] = true
			if c.Subagent != "" {
				u.sub.add(c, price, candidates(c.Model))
				u.subByName[c.Subagent] += c.Cost
			} else {
				u.main.add(c, price, candidates(c.Model))
				u.mainByProject[c.Project] += c.Cost
			}
			if c.Reasoning > 0 {
				u.reasoning += c.Reasoning
				u.output += c.Output
				u.reasoningCalls++
				if v, ok := price(c.Model, 0, c.Reasoning, 0, 0, 0, c.TS); ok {
					u.reasoningCost += v
				}
			}
			return nil
		})
	})
	if err != nil {
		return rep, err
	}
	finish()

	var items []Recommendation

	// Subagents and the main agent on a model a step dearer than one the
	// user already uses.
	modelNames := make([]string, 0, len(uses))
	for m := range uses {
		modelNames = append(modelNames, m)
	}
	sort.Strings(modelNames)
	for _, m := range modelNames {
		u := uses[m]
		if alt, save := u.sub.cheaper(); alt != "" && save >= minSavings {
			fix := fmt.Sprintf("Run these subagents on %s.", alt)
			if u.agents[model.AgentClaude] {
				fix += " In Claude Code, the `model:` field in a subagent's definition (`.claude/agents/<name>.md`) sets its model."
			}
			items = append(items, Recommendation{
				ID:    "subagent-model-" + m,
				Group: GroupFix,
				Title: fmt.Sprintf("Subagents ran on %s", m),
				Detail: fmt.Sprintf("%s by subagents cost %s. On %s, a model you also use, the same tokens would have cost %s.%s",
					countOf(u.sub.calls, "call", "calls"), usd(u.sub.cost), alt, usd(u.sub.cost-save), topList(" By subagent: ", u.subByName, 3)),
				Fix:        fix,
				SpendUSD:   u.sub.cost,
				SavingsUSD: save,
				Basis:      BasisEstimated,
				Model:      m,
			})
		}
		if alt, save := u.main.cheaper(); alt != "" && save >= minSavings && u.main.cost >= 5*minSavings {
			items = append(items, Recommendation{
				ID:    "main-model-" + m,
				Group: GroupFYI,
				Title: fmt.Sprintf("%s costs %s on the main agent", m, usd(u.main.cost)),
				Detail: fmt.Sprintf("On %s, a model you also use, the same %s would have cost %s. That is a ceiling: only routine work, not the hard parts, would move.%s",
					alt, countOf(u.main.calls, "call", "calls"), usd(u.main.cost-save), topList(" By project: ", baseNames(u.mainByProject), 3)),
				Fix:        fmt.Sprintf("Start routine sessions (small edits, questions, reviews) on %s and keep %s for the hard tasks.", alt, m),
				SpendUSD:   u.main.cost,
				SavingsUSD: save,
				Basis:      BasisEstimated,
				Model:      m,
			})
		}
		gen := u.output + u.reasoning
		if gen > 0 && float64(u.reasoning)/float64(gen) >= reasoningShare && u.reasoningCost/2 >= minSavings {
			items = append(items, Recommendation{
				ID:    "reasoning-" + m,
				Group: GroupFix,
				Title: fmt.Sprintf("%.0f%% of %s's generated tokens were reasoning", float64(u.reasoning)/float64(gen)*100, m),
				Detail: fmt.Sprintf("%s reasoning tokens cost about %s at the output rate. Halving them would save about %s.",
					formatCompact(u.reasoning), usd(u.reasoningCost), usd(u.reasoningCost/2)),
				Fix:        "Use a lower reasoning effort or thinking budget for routine tasks (for example `model_reasoning_effort` in Codex's config, or `MAX_THINKING_TOKENS` for Claude Code), and raise it only for hard problems.",
				SpendUSD:   u.reasoningCost,
				SavingsUSD: u.reasoningCost / 2,
				Basis:      BasisEstimated,
				Model:      m,
			})
		}
	}

	if rebuildPremium >= minSavings {
		top, topCost := topKey(rebuildTop)
		items = append(items, Recommendation{
			ID:    "cache-rebuilds",
			Group: GroupHabit,
			Title: "Context was re-cached after " + countOf(rebuilds, "break", "breaks"),
			Detail: fmt.Sprintf("In %s, a call came more than 5 minutes after the one before (an hour, where the one-hour cache was in use), so the prompt cache had expired and the whole context was written to it again. Writing instead of reading it cost %s more. The worst session paid %s.",
				countOf(rebuildSessions, "session", "sessions"), usd(rebuildPremium), usd(topCost)),
			Fix:        "Before stepping away, finish the task or compact the context. After a long break, start a new session with a short summary instead of resuming a large one.",
			SpendUSD:   rebuildPremium,
			SavingsUSD: rebuildPremium,
			Basis:      BasisMeasured,
			SessionUID: top,
		})
	}

	if longCost >= minSavings {
		top, _ := topKey(longTop)
		items = append(items, Recommendation{
			ID:    "long-context",
			Group: GroupHabit,
			Title: countOf(longCalls, "call", "calls") + " carried more than 100K tokens of context",
			Detail: fmt.Sprintf("Across %s, %s tokens of context above 100K were sent again with every call. Even at the cache-read rate, that cost %s.",
				countOf(len(longSess), "session", "sessions"), formatCompact(longTokens), usd(longCost)),
			Fix:        "Compact (`/compact` in Claude Code) or start a new session when the task changes, and keep large files, logs and test output out of the conversation.",
			SpendUSD:   longCost,
			SavingsUSD: longCost,
			Basis:      BasisEstimated,
			SessionUID: top,
		})
	}

	items = append(items, expensiveSessions(sessions)...)

	groupRank := map[string]int{GroupFix: 0, GroupHabit: 1, GroupFYI: 2}
	sort.SliceStable(items, func(i, j int) bool {
		if a, b := groupRank[items[i].Group], groupRank[items[j].Group]; a != b {
			return a < b
		}
		if items[i].SavingsUSD != items[j].SavingsUSD {
			return items[i].SavingsUSD > items[j].SavingsUSD
		}
		return items[i].SpendUSD > items[j].SpendUSD
	})
	for _, it := range items {
		if it.Group != GroupFYI {
			rep.SavingsUSD += it.SavingsUSD
		}
	}
	rep.Items = items
	if rep.Items == nil {
		rep.Items = []Recommendation{}
	}
	return rep, nil
}

// expensiveSessions names up to three sessions that cost more than twice
// their project's average session.
func expensiveSessions(sessions []sessionUse) []Recommendation {
	type agg struct {
		n    int
		cost float64
	}
	byProject := map[string]*agg{}
	for _, s := range sessions {
		a := byProject[s.project]
		if a == nil {
			a = &agg{}
			byProject[s.project] = a
		}
		a.n++
		a.cost += s.cost
	}
	var out []Recommendation
	sorted := append([]sessionUse(nil), sessions...)
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].cost != sorted[j].cost {
			return sorted[i].cost > sorted[j].cost
		}
		return sorted[i].uid < sorted[j].uid
	})
	for _, s := range sorted {
		if len(out) == 3 || s.cost < expensiveSessionMin {
			break
		}
		a := byProject[s.project]
		if a.n < 3 {
			continue
		}
		avg := a.cost / float64(a.n)
		if s.cost < expensiveSessionX*avg {
			continue
		}
		name := projectName(s.project)
		out = append(out, Recommendation{
			ID:    "expensive-session-" + s.uid,
			Group: GroupFYI,
			Title: fmt.Sprintf("A session in %s cost %s", name, usd(s.cost)),
			Detail: fmt.Sprintf("That is %.1f times the %s average across %d sessions in %s.",
				s.cost/avg, usd(avg), a.n, name),
			Fix:        "Open the session to see whether it was hard work or a loop, a re-cached context or an oversized prompt.",
			SpendUSD:   s.cost,
			Project:    s.project,
			SessionUID: s.uid,
		})
	}
	return out
}

func projectName(p string) string {
	n := filepath.Base(p)
	if n == "" || n == "." || n == "/" {
		return p
	}
	return n
}

func baseNames(m map[string]float64) map[string]float64 {
	out := make(map[string]float64, len(m))
	for k, v := range m {
		if k == "" {
			k = "(no project)"
		}
		out[projectName(k)] += v
	}
	return out
}

// topList renders "prefix a ($1.00), b ($0.50)." for the n largest entries,
// or "" when there are none.
func topList(prefix string, m map[string]float64, n int) string {
	type kv struct {
		k string
		v float64
	}
	var all []kv
	for k, v := range m {
		if v > 0 {
			all = append(all, kv{k, v})
		}
	}
	if len(all) == 0 {
		return ""
	}
	sort.Slice(all, func(i, j int) bool {
		if all[i].v != all[j].v {
			return all[i].v > all[j].v
		}
		return all[i].k < all[j].k
	})
	if len(all) > n {
		all = all[:n]
	}
	parts := make([]string, len(all))
	for i, e := range all {
		parts[i] = fmt.Sprintf("%s (%s)", e.k, usd(e.v))
	}
	return prefix + strings.Join(parts, ", ") + "."
}

// countOf is "1 call" or "2,000 calls".
func countOf(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return groupInt64(int64(n)) + " " + many
}

func topKey(m map[string]float64) (string, float64) {
	best, bestV := "", 0.0
	for k, v := range m {
		if v > bestV || (v == bestV && k < best) {
			best, bestV = k, v
		}
	}
	return best, bestV
}

// optimizeFilter applies the default window unless the request asked for
// all time.
func (s *Server) optimizeFilter(f store.Filter, q url.Values) store.Filter {
	if q.Get("range") == "all" {
		return f
	}
	return OptimizeWindow(f, s.Generated())
}

// handleOptimizeAPI serves GET /api/optimize: cost-saving recommendations
// for the filter, over the last 30 days when it names no dates.
func (s *Server) handleOptimizeAPI(w http.ResponseWriter, r *http.Request) {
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
	s.applyTagFilter(r.Context(), &filter, q)
	rep, err := BuildOptimize(r.Context(), s.store, s.optimizeFilter(filter, q), s.Pricer)
	if err != nil {
		s.log.Error("optimize api failed", "error", err)
		http.Error(w, "could not build recommendations", http.StatusInternalServerError)
		return
	}
	writeJSON(w, rep)
}

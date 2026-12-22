package store

import (
	"context"
	"fmt"
	"math/rand"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tonym128/dashd/internal/model"
)

func ptr(v float64) *float64 { return &v }

func openTemp(t *testing.T) *Store {
	t.Helper()
	st, err := Open(filepath.Join(t.TempDir(), "l.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

var latencyAt = time.Date(2026, 11, 10, 12, 0, 0, 0, time.UTC)

func timedCall(uid, key, m string, at time.Time, response, first *float64) model.Call {
	return model.Call{SessionUID: uid, CallKey: key, Agent: "proxy", Project: "/p", Model: m, Time: at,
		InputTokens: 10, OutputTokens: 5, TotalTokens: 15, LLMSeconds: 1, CostUSD: 0.5, Priced: true,
		ResponseSeconds: response, FirstTokenSeconds: first}
}

func appendCalls(t *testing.T, st *Store, uid string, calls ...model.Call) {
	t.Helper()
	if err := st.AppendSession(model.SessionWrite{Session: model.Session{UID: uid, Agent: "proxy", Project: "/p"}, Calls: calls}); err != nil {
		t.Fatal(err)
	}
	if err := st.RecomputeSession(uid); err != nil {
		t.Fatal(err)
	}
}

func latencies(t *testing.T, st *Store, f Filter) map[string]model.Latency {
	t.Helper()
	got, err := st.ModelLatencies(context.Background(), f)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// The percentiles agree with sorting the values, for every small count and a
// larger one, and each covers only the calls that have the figure.
func TestModelLatenciesMatchSortedValues(t *testing.T) {
	st := openTemp(t)
	rng := rand.New(rand.NewSource(1))
	rank := func(v []float64, pct int) float64 { return v[(len(v)*pct+99)/100-1] }
	want := map[string]model.Latency{}
	for _, n := range []int{1, 2, 3, 19, 20, 21, 100, 257} {
		m := fmt.Sprintf("m%d", n)
		var calls []model.Call
		var responses, firsts []float64
		for i := range n {
			r := 0.001 + rng.Float64()*30
			var first *float64
			if i%3 == 0 {
				first = ptr(r / 2)
				firsts = append(firsts, r/2)
			}
			responses = append(responses, r)
			calls = append(calls, timedCall("s-"+m, fmt.Sprint(i), m, latencyAt, ptr(r), first))
		}
		// Calls nobody measured must not pull a percentile toward zero.
		for i := range 2 * n {
			calls = append(calls, timedCall("s-"+m, fmt.Sprint("u", i), m, latencyAt, nil, nil))
		}
		appendCalls(t, st, "s-"+m, calls...)
		slices.Sort(responses)
		slices.Sort(firsts)
		want[m] = model.Latency{ResponseCalls: n, ResponseP50: rank(responses, 50), ResponseP95: rank(responses, 95),
			FirstTokenCalls: len(firsts), FirstTokenP50: rank(firsts, 50), FirstTokenP95: rank(firsts, 95)}
	}
	appendCalls(t, st, "s-log", timedCall("s-log", "1", "scanned", latencyAt, nil, nil))
	appendCalls(t, st, "s-json", timedCall("s-json", "1", "unstreamed", latencyAt, ptr(2), nil))
	want["unstreamed"] = model.Latency{ResponseCalls: 1, ResponseP50: 2, ResponseP95: 2}

	got := latencies(t, st, Filter{})
	if len(got) != len(want) {
		t.Errorf("latencies for %d models, want %d (none for one that was only scanned)", len(got), len(want))
	}
	for m, w := range want {
		if got[m] != w {
			t.Errorf("%s = %+v, want %+v", m, got[m], w)
		}
	}
}

func TestModelLatenciesFollowTheFilter(t *testing.T) {
	st := openTemp(t)
	for i, dev := range []string{"ana", "ben"} {
		uid := "s-" + dev
		c := timedCall(uid, "1", "m", latencyAt.AddDate(0, 0, i), ptr(float64(i+1)), nil)
		if err := st.AppendSession(model.SessionWrite{Session: model.Session{UID: uid, Agent: "proxy", Project: "/" + dev, Developer: dev},
			Calls: []model.Call{func() model.Call { c.Project = "/" + dev; return c }()}}); err != nil {
			t.Fatal(err)
		}
	}
	from := latencyAt.AddDate(0, 0, 1)
	for name, f := range map[string]Filter{
		"developer": {Developers: []string{"ben"}},
		"project":   {Projects: []string{"/ben"}},
		"date":      {DateFrom: &from},
	} {
		if got := latencies(t, st, f)["m"]; got.ResponseCalls != 1 || got.ResponseP50 != 2 {
			t.Errorf("filtered by %s: %+v, want only the 2 s call", name, got)
		}
	}
	if got := latencies(t, st, Filter{Models: []string{"other"}}); len(got) != 0 {
		t.Errorf("another model's filter returned %+v", got)
	}
}

// The percentile query reads the measured rows only, however long the history.
func TestModelLatenciesReadOnlyMeasuredRows(t *testing.T) {
	st := openTemp(t)
	where, args := Filter{}.whereExtra("", "ts", "response_seconds IS NOT NULL")
	plan := strings.Join(planFor(t, st, modelLatenciesSQL(where), args...), " | ")
	reads := 0
	for _, step := range strings.Split(plan, " | ") {
		if strings.Contains(step, " call ") {
			reads++
			if !strings.Contains(step, "call_latency") {
				t.Errorf("reads call without the partial index: %s", step)
			}
		}
	}
	if reads == 0 {
		t.Errorf("no step reads call; the assertion is vacuous: %s", plan)
	}
}

// A client can push anything; what cannot be a measurement is stored as none.
func TestImplausibleLatencyIsStoredAsAbsent(t *testing.T) {
	st := openTemp(t)
	appendCalls(t, st, "s",
		timedCall("s", "zero", "m", latencyAt, ptr(0), ptr(0)),
		timedCall("s", "negative", "m", latencyAt, ptr(-1), nil),
		timedCall("s", "huge", "m", latencyAt, ptr(1e9), ptr(1)),
		timedCall("s", "first only", "m", latencyAt, nil, ptr(1)),
		timedCall("s", "first after end", "m", latencyAt, ptr(2), ptr(3)),
	)
	var stored string
	if err := st.db.QueryRow(`SELECT group_concat(call_key || ':' || COALESCE(response_seconds,'-') || ':' || COALESCE(first_token_seconds,'-'))
		FROM call WHERE response_seconds IS NOT NULL OR first_token_seconds IS NOT NULL`).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if stored != "first after end:2.0:-" {
		t.Errorf("stored %q, want only the plausible response time", stored)
	}
}

// openV18 builds a database with the migrations up to version 18 and one row
// in it, written the way that version's rows look.
func openV18(t *testing.T, path string) {
	t.Helper()
	saved := migrations
	defer func() { migrations = saved }()
	i := slices.IndexFunc(migrations, func(m migration) bool { return m.version == 19 })
	if i < 0 {
		t.Fatal("no version 19 migration")
	}
	migrations = slices.Clone(migrations[:i])
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if v := userVersion(t, st); v != 18 {
		t.Fatalf("fixture is at version %d, want 18", v)
	}
	if columnExists(t, st.db, "call", "response_seconds") {
		t.Fatal("the version 18 fixture already has the new column")
	}
	if _, err := st.db.Exec(`
		INSERT INTO call (session_uid, call_key, agent, project, model, ts, day, input_tokens, output_tokens, total_tokens, llm_seconds, cost_usd, priced, developer)
		VALUES ('old', 'k1', 'proxy', '/p', 'm', ?, '2026-11-10', 10, 5, 15, 7.5, 0.5, 1, 'ana');
		INSERT INTO session (uid, agent, project, calls, total_tokens, cost_usd, llm_seconds, developer) VALUES ('old', 'proxy', '/p', 1, 15, 0.5, 7.5, 'ana');`,
		latencyAt.Unix()); err != nil {
		t.Fatal(err)
	}
}

func TestV19KeepsRowsAndClaimsNoLatencyForThem(t *testing.T) {
	path := filepath.Join(t.TempDir(), "v18.db")
	openV18(t, path)
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if v := userVersion(t, st); v != targetVersion() {
		t.Errorf("version %d after migrating, want %d", v, targetVersion())
	}
	if !indexExists(t, st.db, "call_latency") {
		t.Error("the latency index is missing")
	}
	tot, err := st.Totals(context.Background(), Filter{Developers: []string{"ana"}})
	if err != nil || tot.Calls != 1 || tot.TotalTokens != 15 || tot.LLMSeconds != 7.5 || tot.Cost != 0.5 {
		t.Errorf("existing row changed: %+v, %v", tot, err)
	}
	if got := latencies(t, st, Filter{}); len(got) != 0 {
		t.Errorf("latency claimed for a call from before it was measured: %+v", got)
	}
	// The session goes on receiving calls, now measured.
	appendCalls(t, st, "old", timedCall("old", "k2", "m", latencyAt, ptr(2), ptr(1)))
	if got := latencies(t, st, Filter{})["m"]; got.ResponseCalls != 1 || got.ResponseP50 != 2 || got.FirstTokenP50 != 1 {
		t.Errorf("after a measured call: %+v", got)
	}
	// Applying the step again changes nothing.
	tx, err := st.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if err := v19Latency.apply(tx); err != nil {
		t.Errorf("reapply: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

// Everything that rewrites, copies or removes rows treats the new columns as
// part of the row.
func TestLatencySurvivesMaintenance(t *testing.T) {
	ctx := context.Background()
	st := openTemp(t)
	old := latencyAt.AddDate(-1, 0, 0)
	appendCalls(t, st, "s",
		timedCall("s", "old", "m", old, ptr(100), ptr(50)),
		timedCall("s", "k", "m", latencyAt, ptr(2), ptr(1)))
	want := model.Latency{ResponseCalls: 1, ResponseP50: 2, ResponseP95: 2, FirstTokenCalls: 1, FirstTokenP50: 1, FirstTokenP95: 1}
	check := func(what string, st *Store) {
		t.Helper()
		if got := latencies(t, st, Filter{Models: []string{"m"}})["m"]; got != want {
			t.Errorf("after %s: %+v, want %+v", what, got, want)
		}
	}

	if n, err := st.PruneBefore(ctx, latencyAt.AddDate(0, -1, 0), PruneOptions{Vacuum: true}); err != nil || n != 1 {
		t.Fatalf("prune: %d, %v", n, err)
	}
	check("prune", st)

	if err := st.RecomputeAllSessions(); err != nil {
		t.Fatal(err)
	}
	check("recompute", st)

	// The same call again without a measurement, as an older proxy's queued
	// copy would be, does not erase it; with one, it replaces both figures.
	appendCalls(t, st, "s", timedCall("s", "k", "m", latencyAt, nil, nil))
	check("an unmeasured copy", st)

	// Rescanning an agent's log rewrites its own session only.
	for range 2 {
		c := timedCall("log", "1", "m", latencyAt, nil, nil)
		if err := st.ReplaceSession(model.SessionWrite{Session: model.Session{UID: "log", Agent: "claude", Project: "/p"}, Calls: []model.Call{c}}); err != nil {
			t.Fatal(err)
		}
	}
	check("a rescan", st)

	dest := filepath.Join(t.TempDir(), "backup.db")
	if err := st.Backup(ctx, dest); err != nil {
		t.Fatal(err)
	}
	copied, err := Open(dest)
	if err != nil {
		t.Fatal(err)
	}
	defer copied.Close()
	check("restoring a backup", copied)

	exported := map[string]ExportCall{}
	if err := st.ExportCalls(ctx, Filter{}, func(c ExportCall) error { exported[c.SessionUID] = c; return nil }); err != nil {
		t.Fatal(err)
	}
	if c := exported["s"]; c.ResponseSeconds == nil || *c.ResponseSeconds != 2 || c.FirstTokenSeconds == nil || *c.FirstTokenSeconds != 1 {
		t.Errorf("measured call exported as %+v", c)
	}
	if c := exported["log"]; c.ResponseSeconds != nil || c.FirstTokenSeconds != nil {
		t.Errorf("unmeasured call exported with a latency: %+v", c)
	}

	appendCalls(t, st, "s", timedCall("s", "k", "m", latencyAt, ptr(3), nil))
	if got := latencies(t, st, Filter{})["m"]; got.ResponseP50 != 3 || got.FirstTokenCalls != 0 {
		t.Errorf("a new measurement was mixed with the old one: %+v", got)
	}
}

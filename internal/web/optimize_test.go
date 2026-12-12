package web

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/tonym128/dashd/internal/model"
	"github.com/tonym128/dashd/internal/store"
)

// fakeRates are dollars per million tokens: input, output, cache read, cache
// write. Opus is five times Sonnet, which is three times Haiku.
var fakeRates = map[string][4]float64{
	"claude-opus-4-1":   {15, 75, 1.5, 18.75},
	"claude-sonnet-4-5": {3, 15, 0.3, 3.75},
	"claude-haiku-4-5":  {1, 5, 0.1, 1.25},
}

func fakePrice(m string, in, out, cr, cw, cw1h, _ int64) (float64, bool) {
	r, ok := fakeRates[m]
	if !ok {
		return 0, false
	}
	return (float64(in)*r[0] + float64(out)*r[1] + float64(cr)*r[2] + float64(cw-cw1h)*r[3] + float64(cw1h)*r[0]*2) / 1e6, true
}

// optCall builds a priced call costed with fakePrice.
func optCall(uid, key, m, sub string, ts time.Time, in, out, cr, cw int) model.Call {
	cost, _ := fakePrice(m, int64(in), int64(out), int64(cr), int64(cw), 0, 0)
	return model.Call{SessionUID: uid, CallKey: key, Agent: model.AgentClaude, Model: m, Subagent: sub,
		Time: ts, InputTokens: in, OutputTokens: out, CacheReadTokens: cr, CacheWriteTokens: cw,
		CostUSD: cost, Priced: true}
}

func putSession(t *testing.T, st *store.Store, uid, project string, calls ...model.Call) {
	t.Helper()
	for i := range calls {
		calls[i].Project = project
	}
	if err := st.ReplaceSession(model.SessionWrite{
		Session: model.Session{UID: uid, Agent: model.AgentClaude, Project: project}, Calls: calls}); err != nil {
		t.Fatal(err)
	}
	if err := st.RecomputeSession(uid); err != nil {
		t.Fatal(err)
	}
}

func findRec(rep OptimizeReport, prefix string) (Recommendation, bool) {
	for _, it := range rep.Items {
		if strings.HasPrefix(it.ID, prefix) {
			return it, true
		}
	}
	return Recommendation{}, false
}

func near(a, b float64) bool { return math.Abs(a-b) < 1e-6 }

func TestOptimizeSubagentModel(t *testing.T) {
	srv, st := newTestServer(t)
	at := srv.Generated().Add(-48 * time.Hour)
	// Subagents on Opus; the user also runs Sonnet and Haiku elsewhere.
	putSession(t, st, "sub", "/p",
		optCall("sub", "a", "claude-opus-4-1", "Explore", at, 100_000, 20_000, 0, 0),
		optCall("sub", "b", "claude-opus-4-1", "Explore", at.Add(time.Minute), 100_000, 20_000, 0, 0))
	putSession(t, st, "s2", "/p", optCall("s2", "a", "claude-sonnet-4-5", "", at, 1000, 100, 0, 0))
	putSession(t, st, "s3", "/p", optCall("s3", "a", "claude-haiku-4-5", "", at, 1000, 100, 0, 0))

	rep, err := BuildOptimize(context.Background(), st, OptimizeWindow(store.Filter{}, srv.Generated()), fakePrice)
	if err != nil {
		t.Fatal(err)
	}
	rec, ok := findRec(rep, "subagent-model-claude-opus-4-1")
	if !ok {
		t.Fatalf("no subagent finding in %+v", rep.Items)
	}
	// One step down is Sonnet, not the cheapest model: a fifth of the cost.
	if !strings.Contains(rec.Detail, "claude-sonnet-4-5") || strings.Contains(rec.Detail, "haiku") {
		t.Errorf("detail %q should suggest Sonnet", rec.Detail)
	}
	if want := rec.SpendUSD * 0.8; !near(rec.SavingsUSD, want) {
		t.Errorf("savings %.4f, want %.4f", rec.SavingsUSD, want)
	}
	if rec.Group != GroupFix || rec.Basis != BasisEstimated {
		t.Errorf("group %q basis %q", rec.Group, rec.Basis)
	}
}

func TestOptimizeCacheRebuild(t *testing.T) {
	srv, st := newTestServer(t)
	at := srv.Generated().Add(-48 * time.Hour)
	const m, tokens = "claude-opus-4-1", 200_000
	// Ten minutes apart, the second call writes 200K tokens to the cache again.
	putSession(t, st, "gap", "/p",
		optCall("gap", "a", m, "", at, 1000, 100, 0, tokens),
		optCall("gap", "b", m, "", at.Add(10*time.Minute), 1000, 100, 0, tokens))
	// A minute apart: the cache was still warm, so no finding.
	putSession(t, st, "warm", "/p",
		optCall("warm", "a", m, "", at, 1000, 100, 0, tokens),
		optCall("warm", "b", m, "", at.Add(time.Minute), 1000, 100, 0, tokens))
	// Ten minutes apart on the one-hour cache: still warm.
	c1 := optCall("hour", "a", m, "", at, 1000, 100, 0, tokens)
	c1.CacheWrite1hTokens = tokens
	c2 := optCall("hour", "b", m, "", at.Add(10*time.Minute), 1000, 100, 0, tokens)
	c2.CacheWrite1hTokens = tokens
	putSession(t, st, "hour", "/p", c1, c2)
	// Ten minutes apart, but the second call read the cache: not a rebuild.
	putSession(t, st, "read", "/p",
		optCall("read", "a", m, "", at, 1000, 100, 0, tokens),
		optCall("read", "b", m, "", at.Add(10*time.Minute), 1000, 100, tokens, 30_000))

	rep, err := BuildOptimize(context.Background(), st, OptimizeWindow(store.Filter{}, srv.Generated()), fakePrice)
	if err != nil {
		t.Fatal(err)
	}
	// 200K tokens written at $18.75/M instead of read at $1.50/M.
	want := tokens * (18.75 - 1.5) / 1e6
	rec, ok := findRec(rep, "cache-rebuilds")
	if !ok || !near(rec.SavingsUSD, want) || rec.SessionUID != "gap" || rec.Basis != BasisMeasured ||
		!strings.HasSuffix(rec.Title, "after 1 break") {
		t.Fatalf("rebuild finding %+v, want one rebuild saving %.4f in session gap", rec, want)
	}
}

func TestOptimizeCacheRebuildCounted(t *testing.T) {
	srv, st := newTestServer(t)
	at := srv.Generated().Add(-48 * time.Hour)
	// Opus, so each rebuild is worth more than the threshold: 200K tokens at
	// $18.75/M written instead of $1.50/M read is $3.45.
	var calls []model.Call
	for i := range 3 {
		calls = append(calls, optCall("gap", string(rune('a'+i)), "claude-opus-4-1", "", at.Add(time.Duration(i)*20*time.Minute), 1000, 100, 0, 200_000))
	}
	putSession(t, st, "gap", "/p", calls...)
	rep, err := BuildOptimize(context.Background(), st, OptimizeWindow(store.Filter{}, srv.Generated()), fakePrice)
	if err != nil {
		t.Fatal(err)
	}
	rec, ok := findRec(rep, "cache-rebuilds")
	// The first call has nothing before it; the next two are rebuilds.
	want := 2 * 200_000 * (18.75 - 1.5) / 1e6
	if !ok || !near(rec.SavingsUSD, want) || !strings.HasSuffix(rec.Title, "after 2 breaks") {
		t.Fatalf("rebuild finding %+v, want 2 rebuilds saving %.4f", rec, want)
	}
}

func TestOptimizeLongContext(t *testing.T) {
	srv, st := newTestServer(t)
	at := srv.Generated().Add(-48 * time.Hour)
	// 1.1M tokens of prompt: 1M above the threshold, $1.50 at Opus's
	// cache-read rate.
	putSession(t, st, "big", "/p",
		optCall("big", "a", "claude-opus-4-1", "", at, 0, 100, 1_100_000, 0),
		optCall("big", "b", "claude-opus-4-1", "", at.Add(time.Minute), 0, 100, 90_000, 0))
	rep, err := BuildOptimize(context.Background(), st, OptimizeWindow(store.Filter{}, srv.Generated()), fakePrice)
	if err != nil {
		t.Fatal(err)
	}
	rec, ok := findRec(rep, "long-context")
	if !ok || !near(rec.SavingsUSD, 1.5) || !strings.HasPrefix(rec.Title, "1 call carried") || rec.SessionUID != "big" {
		t.Fatalf("long-context finding %+v", rec)
	}
}

func TestOptimizeExpensiveSession(t *testing.T) {
	srv, st := newTestServer(t)
	at := srv.Generated().Add(-48 * time.Hour)
	// $1 each on Sonnet: 1M output tokens is $15, 66,667 is about $1.
	for i, out := range []int{66_667, 66_667, 66_667, 1_000_000} {
		uid := "p" + string(rune('a'+i))
		putSession(t, st, uid, "/proj", optCall(uid, "a", "claude-sonnet-4-5", "", at, 0, out, 0, 0))
	}
	// A project with two sessions has no meaningful average.
	putSession(t, st, "qa", "/small", optCall("qa", "a", "claude-sonnet-4-5", "", at, 0, 1000, 0, 0))
	putSession(t, st, "qb", "/small", optCall("qb", "a", "claude-sonnet-4-5", "", at, 0, 1_000_000, 0, 0))

	rep, err := BuildOptimize(context.Background(), st, OptimizeWindow(store.Filter{}, srv.Generated()), fakePrice)
	if err != nil {
		t.Fatal(err)
	}
	var named []string
	for _, it := range rep.Items {
		if strings.HasPrefix(it.ID, "expensive-session-") {
			named = append(named, it.SessionUID)
			if it.Group != GroupFYI || it.SavingsUSD != 0 {
				t.Errorf("%+v should be an FYI with no savings", it)
			}
		}
	}
	if len(named) != 1 || named[0] != "pd" {
		t.Fatalf("named %v, want only pd", named)
	}
}

func TestOptimizeTotalsAndWindow(t *testing.T) {
	srv, st := newTestServer(t)
	now := srv.Generated()
	at := now.Add(-48 * time.Hour)
	putSession(t, st, "sub", "/p",
		optCall("sub", "a", "claude-opus-4-1", "Explore", at, 100_000, 20_000, 0, 0))
	putSession(t, st, "s2", "/p", optCall("s2", "a", "claude-sonnet-4-5", "", at, 1000, 100, 0, 0))
	// Forty days ago: outside the default window.
	putSession(t, st, "old", "/p", optCall("old", "a", "claude-opus-4-1", "Explore", now.AddDate(0, 0, -40), 1_000_000, 0, 0, 0))
	unpriced := optCall("u", "a", "mystery-model", "", at, 10, 10, 0, 0)
	unpriced.Priced, unpriced.CostUSD = false, 0
	putSession(t, st, "u", "/p", unpriced)

	rep, err := BuildOptimize(context.Background(), st, OptimizeWindow(store.Filter{}, now), fakePrice)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Calls != 3 || rep.UnpricedCalls != 1 {
		t.Errorf("calls %d unpriced %d, want 3 and 1", rep.Calls, rep.UnpricedCalls)
	}
	var sum, spend float64
	for _, it := range rep.Items {
		if it.Group != GroupFYI {
			sum += it.SavingsUSD
		}
	}
	if !near(sum, rep.SavingsUSD) {
		t.Errorf("savings %.4f, but the fix and habit items add up to %.4f", rep.SavingsUSD, sum)
	}
	spend = 0
	_ = st.ExportCalls(context.Background(), OptimizeWindow(store.Filter{}, now), func(c store.ExportCall) error {
		spend += c.CostUSD
		return nil
	})
	if !near(spend, rep.SpendUSD) {
		t.Errorf("spend %.4f, stored %.4f", rep.SpendUSD, spend)
	}

	// The API defaults to 30 days, and range=all reaches the old session.
	srv.Pricer = fakePrice
	get := func(q string) OptimizeReport {
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/optimize"+q, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status %d %s", q, rec.Code, rec.Body.String())
		}
		var r OptimizeReport
		if err := json.Unmarshal(rec.Body.Bytes(), &r); err != nil {
			t.Fatal(err)
		}
		return r
	}
	if r := get(""); r.Calls != 3 || r.From == "" {
		t.Errorf("default window: %d calls from %q", r.Calls, r.From)
	}
	if r := get("?range=all"); r.Calls != 4 || r.From != "" {
		t.Errorf("range=all: %d calls from %q", r.Calls, r.From)
	}
}

func TestOptimizeWithoutPricerStillWorks(t *testing.T) {
	srv, st := newTestServer(t)
	putSession(t, st, "s", "/p", optCall("s", "a", "claude-opus-4-1", "Explore", srv.Generated().Add(-time.Hour), 1_000_000, 0, 0, 0))
	rep, err := BuildOptimize(context.Background(), st, OptimizeWindow(store.Filter{}, srv.Generated()), nil)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Calls != 1 || rep.SavingsUSD != 0 || rep.Items == nil {
		t.Fatalf("%+v", rep)
	}
}

func TestOptimizeMCPTool(t *testing.T) {
	srv, st := newTestServer(t)
	srv.Pricer = fakePrice
	at := srv.Generated().Add(-48 * time.Hour)
	putSession(t, st, "sub", "/p",
		optCall("sub", "a", "claude-opus-4-1", "Explore", at, 100_000, 20_000, 0, 0))
	putSession(t, st, "s2", "/p", optCall("s2", "a", "claude-sonnet-4-5", "", at, 1000, 100, 0, 0))
	reply, ok := srv.HandleMCPMessage(context.Background(),
		[]byte(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"get_recommendations","arguments":{}}}`))
	if !ok {
		t.Fatal("no reply")
	}
	if !strings.Contains(string(reply), "subagent-model-claude-opus-4-1") {
		t.Fatalf("reply %s", reply)
	}
}

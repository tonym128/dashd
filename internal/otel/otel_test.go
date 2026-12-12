package otel

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tonym128/dashd/internal/model"
	"github.com/tonym128/dashd/internal/store"
)

func TestParseHeaders(t *testing.T) {
	h, err := ParseHeaders(" api-key = abc%20def , x-team=core,, ")
	if err != nil {
		t.Fatal(err)
	}
	if h["api-key"] != "abc def" || h["x-team"] != "core" || len(h) != 2 {
		t.Errorf("headers = %v", h)
	}
	if h, err := ParseHeaders(""); err != nil || len(h) != 0 {
		t.Errorf("empty: %v %v", h, err)
	}
	if _, err := ParseHeaders("novalue"); err == nil {
		t.Error("a pair without = should be refused")
	}
}

// generic decodes a body into maps, to check it as a collector would see it.
func generic(t *testing.T, body []byte) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(body, &m); err != nil {
		t.Fatalf("not JSON: %v", err)
	}
	return m
}

func attr(span map[string]any, k string) (map[string]any, bool) {
	for _, a := range span["attributes"].([]any) {
		a := a.(map[string]any)
		if a["key"] == k {
			return a["value"].(map[string]any), true
		}
	}
	return nil, false
}

func spansOf(t *testing.T, body []byte) []map[string]any {
	rs := generic(t, body)["resourceSpans"].([]any)[0].(map[string]any)
	ss := rs["scopeSpans"].([]any)[0].(map[string]any)
	var out []map[string]any
	for _, s := range ss["spans"].([]any) {
		out = append(out, s.(map[string]any))
	}
	return out
}

var t0 = time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)

func sampleCalls() []store.OTelCall {
	return []store.OTelCall{
		{SessionUID: "s1", CallKey: "a", Agent: "claude", Project: "/p", Model: "claude-sonnet-4-5", Machine: "m1",
			TS: t0.Unix(), LLMSeconds: 2.5, Input: 10, Output: 200, CacheRead: 5000, CacheWrite: 100, Cost: 0.25, Priced: true},
		{SessionUID: "s1", CallKey: "b", Agent: "claude", Project: "/p", Model: "claude-sonnet-4-5", Machine: "m1",
			Subagent: "Explore", TS: t0.Unix() + 60, Input: 20, Output: 30, Cost: 0.5, Priced: true},
		{SessionUID: "s2", CallKey: "a", Agent: "codex", Project: "/q", Model: "gpt-5", Developer: "ana",
			TS: t0.Unix() + 120, Input: 70000, Output: 900, Reasoning: 400, Cost: 1.25, Priced: true},
	}
}

func TestTracesBody(t *testing.T) {
	cfg := Config{ServiceName: "svc", ServiceVersion: "1.2.3"}
	tools := []store.OTelTool{
		{SessionUID: "s1", CallKey: "a-0", Agent: "claude", Tool: "Bash", TS: t0.Unix() + 1, Seconds: 3},
		{SessionUID: "s1", CallKey: "a-1", Agent: "claude", Tool: "Edit", TS: t0.Unix() + 5, IsError: true},
	}
	body, err := cfg.TracesBody(sampleCalls(), tools)
	if err != nil {
		t.Fatal(err)
	}
	spans := spansOf(t, body)
	if len(spans) != 5 {
		t.Fatalf("%d spans, want one per call and tool call", len(spans))
	}
	ids := map[string]bool{}
	for _, sp := range spans {
		id := sp["spanId"].(string)
		if len(id) != 16 || ids[id] {
			t.Errorf("span id %q is not a fresh 8-byte hex id", id)
		}
		ids[id] = true
		if len(sp["traceId"].(string)) != 32 {
			t.Errorf("trace id %q", sp["traceId"])
		}
		st, _ := strconv.ParseInt(sp["startTimeUnixNano"].(string), 10, 64)
		en, _ := strconv.ParseInt(sp["endTimeUnixNano"].(string), 10, 64)
		if st > en || st == 0 {
			t.Errorf("%s: start %d after end %d", sp["name"], st, en)
		}
		conv, ok := attr(sp, "gen_ai.conversation.id")
		if !ok {
			t.Errorf("%s has no conversation id", sp["name"])
		} else if TraceID(conv["stringValue"].(string)) != sp["traceId"] {
			t.Errorf("%s is not in its session's trace", sp["name"])
		}
	}
	// A session's spans share one trace; another session's do not.
	if spans[0]["traceId"] != spans[1]["traceId"] || spans[0]["traceId"] == spans[2]["traceId"] {
		t.Error("trace ids do not follow sessions")
	}
	// The first call: ends at its time, starts its model time earlier,
	// and counts the whole prompt as input.
	first := spans[0]
	if first["name"] != "chat claude-sonnet-4-5" || first["kind"].(float64) != kindClient {
		t.Errorf("first span = %v %v", first["name"], first["kind"])
	}
	if first["endTimeUnixNano"] != strconv.FormatInt(t0.UnixNano(), 10) ||
		first["startTimeUnixNano"] != strconv.FormatInt(t0.Add(-2500*time.Millisecond).UnixNano(), 10) {
		t.Errorf("first span times %v..%v", first["startTimeUnixNano"], first["endTimeUnixNano"])
	}
	if v, _ := attr(first, "gen_ai.usage.input_tokens"); v["intValue"] != "5110" {
		t.Errorf("input tokens = %v, want input plus cache read and write", v)
	}
	if v, _ := attr(first, "dashd.cost.usd"); v["doubleValue"].(float64) != 0.25 {
		t.Errorf("cost = %v", v)
	}
	if v, _ := attr(first, "gen_ai.provider.name"); v["stringValue"] != model.Provider("claude-sonnet-4-5") {
		t.Errorf("provider = %v", v)
	}
	if _, ok := attr(first, "dashd.subagent"); ok {
		t.Error("a main-agent call carries a subagent")
	}
	if v, _ := attr(spans[1], "dashd.subagent"); v["stringValue"] != "Explore" {
		t.Errorf("subagent = %v", v)
	}
	if v, _ := attr(spans[2], "dashd.developer"); v["stringValue"] != "ana" {
		t.Errorf("developer = %v", v)
	}
	// Tools: the failed one is marked, the other is not.
	if spans[3]["status"] != nil {
		t.Errorf("a tool that worked has status %v", spans[3]["status"])
	}
	if st, ok := spans[4]["status"].(map[string]any); !ok || st["code"].(float64) != statusError {
		t.Errorf("a failed tool has status %v", spans[4]["status"])
	}
	if v, _ := attr(spans[3], "gen_ai.tool.name"); v["stringValue"] != "Bash" {
		t.Errorf("tool name = %v", v)
	}
	// The resource names the service.
	res := generic(t, body)["resourceSpans"].([]any)[0].(map[string]any)["resource"].(map[string]any)
	if !strings.Contains(mustJSON(t, res), `"svc"`) || !strings.Contains(mustJSON(t, res), `"1.2.3"`) {
		t.Errorf("resource = %v", res)
	}
	// Spans are stable: the same records give the same ids.
	again, _ := cfg.TracesBody(sampleCalls(), tools)
	if !bytes.Equal(body, again) {
		t.Error("the same records gave a different body")
	}
}

func mustJSON(t *testing.T, v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func metricsOf(t *testing.T, body []byte) map[string]map[string]any {
	rm := generic(t, body)["resourceMetrics"].([]any)[0].(map[string]any)
	sm := rm["scopeMetrics"].([]any)[0].(map[string]any)
	out := map[string]map[string]any{}
	for _, m := range sm["metrics"].([]any) {
		m := m.(map[string]any)
		out[m["name"].(string)] = m
	}
	return out
}

func points(m map[string]any, kind string) []map[string]any {
	var out []map[string]any
	for _, p := range m[kind].(map[string]any)["dataPoints"].([]any) {
		out = append(out, p.(map[string]any))
	}
	return out
}

func TestMetricsBody(t *testing.T) {
	calls := sampleCalls()
	start, end := t0, t0.Add(time.Hour)
	body, err := Config{}.MetricsBody(calls, start, end)
	if err != nil {
		t.Fatal(err)
	}
	ms := metricsOf(t, body)

	// Totals in the points add up to the calls'.
	var wantCost float64
	var wantTokens int64
	for _, c := range calls {
		wantCost += c.Cost
		wantTokens += c.Input + c.Output + c.CacheRead + c.CacheWrite + c.Reasoning
	}
	var cost float64
	for _, p := range points(ms["dashd.cost"], "sum") {
		cost += p["asDouble"].(float64)
		if p["startTimeUnixNano"] != strconv.FormatInt(start.UnixNano(), 10) ||
			p["timeUnixNano"] != strconv.FormatInt(end.UnixNano(), 10) {
			t.Errorf("point interval %v..%v", p["startTimeUnixNano"], p["timeUnixNano"])
		}
	}
	if math.Abs(cost-wantCost) > 1e-9 {
		t.Errorf("cost points add to %v, want %v", cost, wantCost)
	}
	var tokens, nCalls int64
	for _, p := range points(ms["dashd.tokens"], "sum") {
		n, _ := strconv.ParseInt(p["asInt"].(string), 10, 64)
		tokens += n
	}
	for _, p := range points(ms["dashd.calls"], "sum") {
		n, _ := strconv.ParseInt(p["asInt"].(string), 10, 64)
		nCalls += n
	}
	if tokens != wantTokens || nCalls != int64(len(calls)) {
		t.Errorf("tokens %d calls %d, want %d and %d", tokens, nCalls, wantTokens, len(calls))
	}
	for _, name := range []string{"dashd.cost", "dashd.tokens", "dashd.calls"} {
		s := ms[name]["sum"].(map[string]any)
		if s["aggregationTemporality"].(float64) != temporalityDelta || s["isMonotonic"] != true {
			t.Errorf("%s is not a monotonic delta sum: %v", name, s)
		}
	}

	// The histogram counts each call once per token type, and its buckets
	// add up to its count.
	var hcount int64
	for _, p := range points(ms["gen_ai.client.token.usage"], "histogram") {
		n, _ := strconv.ParseInt(p["count"].(string), 10, 64)
		hcount += n
		var inBuckets int64
		for _, b := range p["bucketCounts"].([]any) {
			v, _ := strconv.ParseInt(b.(string), 10, 64)
			inBuckets += v
		}
		if inBuckets != n {
			t.Errorf("buckets hold %d, count is %d", inBuckets, n)
		}
		if len(p["bucketCounts"].([]any)) != len(p["explicitBounds"].([]any))+1 {
			t.Error("a histogram needs one more bucket than bounds")
		}
	}
	if hcount != int64(2*len(calls)) {
		t.Errorf("histogram count %d, want %d", hcount, 2*len(calls))
	}

	if b, err := (Config{}).MetricsBody(nil, start, end); err != nil || b != nil {
		t.Errorf("no calls should send nothing, got %s %v", b, err)
	}
}

// collector records what it is sent, and fails while failing is set.
type collector struct {
	mu      sync.Mutex
	failing bool
	reqs    map[string][][]byte
	auth    []string
}

func (c *collector) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	c.mu.Lock()
	defer c.mu.Unlock()
	body, _ := io.ReadAll(r.Body)
	if c.failing {
		http.Error(w, "down", http.StatusServiceUnavailable)
		return
	}
	if r.Header.Get("Content-Type") != "application/json" {
		http.Error(w, "want json", http.StatusUnsupportedMediaType)
		return
	}
	if c.reqs == nil {
		c.reqs = map[string][][]byte{}
	}
	c.reqs[r.URL.Path] = append(c.reqs[r.URL.Path], body)
	c.auth = append(c.auth, r.Header.Get("Api-Key"))
}

func (c *collector) spanCount(t *testing.T) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := 0
	for _, b := range c.reqs["/v1/traces"] {
		n += len(spansOf(t, b))
	}
	return n
}

func seed(t *testing.T, st *store.Store, uid string, at time.Time, n int) {
	t.Helper()
	var calls []model.Call
	var tools []model.ToolCall
	for i := 0; i < n; i++ {
		ts := at.Add(time.Duration(i) * time.Minute)
		calls = append(calls, model.Call{SessionUID: uid, CallKey: "c" + strconv.Itoa(i), Agent: model.AgentClaude,
			Project: "/p", Model: "claude-sonnet-4-5", Time: ts, InputTokens: 10, OutputTokens: 20, CostUSD: 0.01, Priced: true})
		tools = append(tools, model.ToolCall{SessionUID: uid, CallKey: "t" + strconv.Itoa(i), Agent: model.AgentClaude,
			Project: "/p", Tool: "Read", Time: ts.Add(time.Second), Seconds: 0.5})
	}
	if err := st.ReplaceSession(model.SessionWrite{
		Session: model.Session{UID: uid, Agent: model.AgentClaude, Project: "/p"}, Calls: calls, ToolCalls: tools}); err != nil {
		t.Fatal(err)
	}
	if err := st.RecomputeSession(uid); err != nil {
		t.Fatal(err)
	}
}

func TestExporterSendsEachRecordOnce(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "d.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	seed(t, st, "s1", t0, 5)

	col := &collector{}
	srv := httptest.NewServer(col)
	defer srv.Close()
	clock := t0.Add(24 * time.Hour)
	exp := &Exporter{
		Config: Config{Endpoint: srv.URL + "/", Headers: map[string]string{"Api-Key": "k"}},
		Store:  st, Traces: true, Metrics: true, Batch: 2,
		Now: func() time.Time { clock = clock.Add(time.Minute); return clock },
	}
	ctx := context.Background()

	// A collector that is down: an error, and nothing marked as sent.
	col.failing = true
	if _, err := exp.Run(ctx); err == nil {
		t.Fatal("want an error from a failing collector")
	}
	col.failing = false

	res, err := exp.Run(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if res.Calls != 5 || res.Tools != 5 {
		t.Errorf("sent %+v, want 5 calls and 5 tool calls in batches of 2", res)
	}
	if n := col.spanCount(t); n != 10 {
		t.Errorf("collector got %d spans, want 10", n)
	}
	if col.auth[0] != "k" {
		t.Errorf("header not sent: %v", col.auth)
	}

	// Nothing new: nothing sent.
	if res, err := exp.Run(ctx); err != nil || res.Calls+res.Tools != 0 {
		t.Errorf("second run sent %+v, %v", res, err)
	}

	// A new session, older than what was sent (pushed late): it still goes.
	seed(t, st, "s0", t0.Add(-48*time.Hour), 1)
	if res, err := exp.Run(ctx); err != nil || res.Calls != 1 || res.Tools != 1 {
		t.Errorf("late session: sent %+v, %v", res, err)
	}

	// Re-reading a session rewrites its rows, and must not send them again.
	seed(t, st, "s1", t0, 5)
	if res, err := exp.Run(ctx); err != nil || res.Calls+res.Tools != 0 {
		t.Errorf("a re-read session was sent again: %+v, %v", res, err)
	}

	// Each metrics interval starts where the one before ended.
	col.mu.Lock()
	var prevEnd string
	for i, b := range col.reqs["/v1/metrics"] {
		p := points(metricsOf(t, b)["dashd.cost"], "sum")[0]
		if i > 0 && p["startTimeUnixNano"] != prevEnd {
			t.Errorf("interval %d starts at %v, the one before ended at %v", i, p["startTimeUnixNano"], prevEnd)
		}
		prevEnd = p["timeUnixNano"].(string)
	}
	col.mu.Unlock()

	// After a reset, everything goes again.
	if err := st.ResetOTelSent(); err != nil {
		t.Fatal(err)
	}
	if res, err := exp.Run(ctx); err != nil || res.Calls != 6 {
		t.Errorf("after reset sent %+v, %v", res, err)
	}
}

func TestExporterDryRunAndFilter(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "d.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	seed(t, st, "s1", t0, 3)
	seed(t, st, "s2", t0.Add(72*time.Hour), 2)

	var buf bytes.Buffer
	from := t0.Add(48 * time.Hour)
	exp := &Exporter{Store: st, Traces: true, Metrics: false, DryRun: &buf,
		Filter: store.Filter{DateFrom: &from}}
	res, err := exp.Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if res.Calls != 2 || res.Tools != 2 {
		t.Errorf("dry run covered %+v, want only the filtered session", res)
	}
	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	if len(lines) != 1 || !strings.Contains(lines[0], `"path":"/v1/traces"`) {
		t.Errorf("dry run wrote %q", buf.String())
	}
	// Nothing was marked: a real run sends the same records.
	exp.DryRun = nil
	exp.Endpoint = "http://127.0.0.1:1" // nothing listens
	if _, err := exp.Run(context.Background()); err == nil {
		t.Error("want a connection error")
	}
	if calls, _ := st.UnsentOTelCalls(context.Background(), store.Filter{}, 100); len(calls) != 5 {
		t.Errorf("%d unsent calls after a dry run and a failure, want 5", len(calls))
	}

	exp.Traces, exp.Metrics = false, false
	if _, err := exp.Run(context.Background()); err == nil {
		t.Error("no signals should be an error")
	}
}

func TestPruneDropsLedgerRows(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "d.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	seed(t, st, "s1", t0, 2)
	calls, _ := st.UnsentOTelCalls(context.Background(), store.Filter{}, 10)
	if err := st.MarkOTelSent(calls, nil, t0); err != nil {
		t.Fatal(err)
	}
	if _, err := st.PruneBefore(context.Background(), t0.Add(time.Hour), store.PruneOptions{}); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := st.DB().QueryRow(`SELECT COUNT(*) FROM otel_sent`).Scan(&n); err != nil || n != 0 {
		t.Errorf("%d ledger rows left after pruning their calls (%v)", n, err)
	}
}

func TestLoopKeepsExporting(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "d.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	seed(t, st, "s1", t0, 1)
	col := &collector{}
	srv := httptest.NewServer(col)
	defer srv.Close()
	exp := &Exporter{Config: Config{Endpoint: srv.URL}, Store: st, Traces: true, Metrics: true}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { exp.Loop(ctx, 10*time.Millisecond); close(done) }()

	// The first pass sends the first session; a later one sends the next.
	deadline := time.Now().Add(5 * time.Second)
	for col.spanCount(t) < 2 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	seed(t, st, "s2", t0, 1)
	for col.spanCount(t) < 4 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	<-done
	if n := col.spanCount(t); n != 4 {
		t.Errorf("loop sent %d spans, want 4", n)
	}
}

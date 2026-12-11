package proxy

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tonym128/dashd/internal/budget"
)

// budgetUpstream streams an OpenAI SSE answer whose usage costs whatever the
// test's pricer says, counting the requests that reach it.
func budgetUpstream(t *testing.T, hits *atomic.Int32, between func()) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		fl, _ := w.(http.Flusher)
		send := func(line string) {
			fmt.Fprintf(w, "%s\n\n", line)
			if fl != nil {
				fl.Flush()
			}
		}
		send(`data: {"id":"1","model":"gpt-x","choices":[{"delta":{"content":"Hel"}}]}`)
		if between != nil {
			between()
		}
		send(`data: {"id":"1","model":"gpt-x","choices":[],"usage":{"prompt_tokens":100,"completion_tokens":10,"total_tokens":110}}`)
		send(`data: [DONE]`)
	}))
}

func budgetProxy(t *testing.T, upstream string, e *budget.Engine, sink *memSink, priced bool) *httptest.Server {
	t.Helper()
	price := func(m string, in, out, cr, cw, cw1h int, at time.Time) (float64, bool) { return 6, true }
	cfg := Config{
		Upstream: mustURL(t, upstream), Agent: "openai-proxy", Machine: "dev", Sink: sink, Log: testLog(),
		SkipAgents: []string{"claude-code"},
		Gate:       e, GatePricer: price,
		Control: budget.Handler(e, ControlPrefix, "adm"),
	}
	if priced {
		cfg.Pricer = price
	}
	p, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(p)
	t.Cleanup(srv.Close)
	return srv
}

func post(t *testing.T, url, path, body string, headers map[string]string) *http.Response {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, url+path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	return resp
}

func blockEngine(t *testing.T, doc string) *budget.Engine {
	t.Helper()
	cfg, err := budget.Parse([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	return budget.New(budget.Options{Config: cfg})
}

// TestBudgetCrossedMidStreamFinishesThenBlocks is the acceptance case: the
// request that crosses the budget is in flight and finishes; the next one
// gets a 429 before reaching the provider.
func TestBudgetCrossedMidStreamFinishesThenBlocks(t *testing.T) {
	var hits atomic.Int32
	e := blockEngine(t, `{"budgets":[{"name":"day","period":"day","scope":"all","limit_usd":10,"action":"block"}]}`)
	// While the first stream is open, another call elsewhere spends $5.
	up := budgetUpstream(t, &hits, func() { e.Record(budget.Attrs{}, 5, time.Now()) })
	defer up.Close()
	sink := &memSink{}
	srv := budgetProxy(t, up.URL, e, sink, true)

	body := `{"model":"gpt-x","stream":true,"messages":[]}`
	resp := post(t, srv.URL, "/v1/chat/completions", body, nil)
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), "[DONE]") {
		t.Fatalf("the in-flight stream was cut: %d %q", resp.StatusCode, raw)
	}
	if calls, _ := sink.snapshot(); len(calls) != 1 {
		t.Fatalf("recorded %d calls", len(calls))
	}

	// $5 elsewhere + $6 for the stream: over $10.
	resp = post(t, srv.URL, "/v1/chat/completions", body, nil)
	raw, _ = io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusTooManyRequests || hits.Load() != 1 {
		t.Fatalf("over budget: %d after %d upstream hits", resp.StatusCode, hits.Load())
	}
	var oe struct {
		Error struct{ Message, Code string } `json:"error"`
	}
	if json.Unmarshal(raw, &oe) != nil || oe.Error.Code != "budget_exceeded" || !strings.Contains(oe.Error.Message, `"day" is spent`) {
		t.Errorf("OpenAI error body %s", raw)
	}
	if resp.Header.Get("Retry-After") == "" || resp.Header.Get("X-Dashd-Budget") != "day" {
		t.Errorf("headers %v", resp.Header)
	}

	// Anthropic and Ollama clients get their own error shapes.
	resp = post(t, srv.URL, "/v1/messages", `{"model":"claude-x"}`, nil)
	raw, _ = io.ReadAll(resp.Body)
	if resp.StatusCode != 429 || !strings.Contains(string(raw), `"rate_limit_error"`) {
		t.Errorf("anthropic: %d %s", resp.StatusCode, raw)
	}
	resp = post(t, srv.URL, "/api/chat", `{"model":"llama"}`, nil)
	raw, _ = io.ReadAll(resp.Body)
	if resp.StatusCode != 429 || !strings.HasPrefix(strings.TrimSpace(string(raw)), `{"error":"dashd budget`) {
		t.Errorf("ollama: %d %s", resp.StatusCode, raw)
	}
	if hits.Load() != 1 {
		t.Errorf("%d upstream hits", hits.Load())
	}

	// An admin override, on the proxy's own control path, lets it through.
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/_dashd/budgets/override", strings.NewReader(`{"budget":"day","for":"10m","reason":"demo"}`))
	req.Header.Set("Authorization", "Bearer adm")
	oresp, err := http.DefaultClient.Do(req)
	if err != nil || oresp.StatusCode != http.StatusOK {
		t.Fatalf("override: %v %v", err, oresp)
	}
	oresp.Body.Close()
	if resp := post(t, srv.URL, "/v1/chat/completions", body, nil); resp.StatusCode != http.StatusOK {
		t.Errorf("after an override: %d", resp.StatusCode)
	}
}

// TestBudgetGatesSkippedRequestsWithoutCountingThem keeps the double-count
// guard: a harness request is refused when over budget, but a let-through
// one is neither recorded nor added to the budget (its scanned log is).
func TestBudgetGatesSkippedRequestsWithoutCountingThem(t *testing.T) {
	var hits atomic.Int32
	up := budgetUpstream(t, &hits, nil)
	defer up.Close()
	e := blockEngine(t, `{"budgets":[{"name":"m","period":"month","scope":"model","match":"gpt-x","limit_usd":10,"action":"block"}]}`)
	sink := &memSink{}
	srv := budgetProxy(t, up.URL, e, sink, false)

	body := `{"model":"gpt-x","stream":true}`
	for _, h := range []map[string]string{{"User-Agent": "claude-code/2.0"}, {"X-Dashd-Skip": "1"}} {
		resp := post(t, srv.URL, "/v1/chat/completions", body, h)
		io.Copy(io.Discard, resp.Body)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%v: %d", h, resp.StatusCode)
		}
	}
	if calls, _ := sink.snapshot(); len(calls) != 0 || e.Statuses()[0].SpentUSD != 0 {
		t.Fatalf("skipped requests were counted: %d calls, $%v", len(calls), e.Statuses()[0].SpentUSD)
	}

	// An unpriced recorded call (remote mode) is priced for the budget.
	resp := post(t, srv.URL, "/v1/chat/completions", body, nil)
	io.Copy(io.Discard, resp.Body)
	resp = post(t, srv.URL, "/v1/chat/completions", body, nil)
	io.Copy(io.Discard, resp.Body)
	// The proxy records a call after the client has read the response, so
	// wait for the second one rather than racing it.
	calls := sink.waitCalls(t, 2)
	if len(calls) != 2 || calls[0].Priced {
		t.Fatalf("calls %+v", calls)
	}
	// The budget is charged just after the call is recorded.
	got := e.Statuses()[0].SpentUSD
	for deadline := time.Now().Add(5 * time.Second); got != 12 && time.Now().Before(deadline); got = e.Statuses()[0].SpentUSD {
		time.Sleep(5 * time.Millisecond)
	}
	if got != 12 {
		t.Errorf("budget spent %v, want 12 from the gate's own pricing", got)
	}
	before := hits.Load()
	resp = post(t, srv.URL, "/v1/chat/completions", body, map[string]string{"X-Dashd-Skip": "1"})
	if resp.StatusCode != http.StatusTooManyRequests || hits.Load() != before {
		t.Errorf("X-Dashd-Skip escaped the budget: %d", resp.StatusCode)
	}
	// Other models and non-inference routes are untouched.
	resp = post(t, srv.URL, "/v1/chat/completions", `{"model":"other"}`, nil)
	io.Copy(io.Discard, resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Errorf("another model: %d", resp.StatusCode)
	}
}

func TestBudgetThrottleDelaysAndControlPath(t *testing.T) {
	var hits atomic.Int32
	up := budgetUpstream(t, &hits, nil)
	defer up.Close()
	e := blockEngine(t, `{"budgets":[{"name":"t","period":"day","scope":"all","limit_usd":1,"action":"throttle","throttle":{"delay":"150ms"}}]}`)
	e.Record(budget.Attrs{}, 2, time.Now())
	sink := &memSink{}
	srv := budgetProxy(t, up.URL, e, sink, true)
	start := time.Now()
	resp := post(t, srv.URL, "/v1/chat/completions", `{"model":"gpt-x"}`, nil)
	io.Copy(io.Discard, resp.Body)
	if resp.StatusCode != http.StatusOK || time.Since(start) < 150*time.Millisecond {
		t.Errorf("throttled request: %d after %v", resp.StatusCode, time.Since(start))
	}

	// The control path is answered by the proxy, never forwarded.
	req, _ := http.NewRequest(http.MethodGet, srv.URL+"/_dashd/budgets", nil)
	req.Header.Set("Authorization", "Bearer adm")
	cresp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := io.ReadAll(cresp.Body)
	cresp.Body.Close()
	if cresp.StatusCode != 200 || !strings.Contains(string(raw), `"action": "throttle"`) {
		t.Errorf("status: %d %s", cresp.StatusCode, raw)
	}

	// Without a control handler the path is a 404, still not forwarded.
	p, _ := New(Config{Upstream: mustURL(t, up.URL), Log: testLog()})
	before := hits.Load()
	rec := httptest.NewRecorder()
	p.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/_dashd/budgets", nil))
	if rec.Code != http.StatusNotFound || hits.Load() != before {
		t.Errorf("control path without a handler: %d", rec.Code)
	}
	if s := p.Stats(); s.Blocked != 0 || s.Delayed != 0 {
		t.Errorf("stats %+v", s)
	}
}

func TestBudgetDelayEndsWhenClientLeaves(t *testing.T) {
	var hits atomic.Int32
	up := budgetUpstream(t, &hits, nil)
	defer up.Close()
	e := blockEngine(t, `{"budgets":[{"name":"t","period":"day","scope":"all","limit_usd":1,"action":"throttle","throttle":{"delay":"30s"}}]}`)
	e.Record(budget.Attrs{}, 2, time.Now())
	p, _ := New(Config{Upstream: mustURL(t, up.URL), Gate: e, Log: testLog()})
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"m"}`))
	ctx, cancel := contextWithCancel(req)
	cancel()
	rec := httptest.NewRecorder()
	start := time.Now()
	p.ServeHTTP(rec, req.WithContext(ctx))
	if time.Since(start) > 5*time.Second || hits.Load() != 0 || p.Stats().Delayed != 1 {
		t.Errorf("a gone client still waited or was forwarded: %v, %d hits", time.Since(start), hits.Load())
	}
}

func contextWithCancel(r *http.Request) (context.Context, context.CancelFunc) {
	return context.WithCancel(r.Context())
}

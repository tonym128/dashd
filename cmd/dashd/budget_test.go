package main

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tonym128/dashd/internal/budget"
	"github.com/tonym128/dashd/internal/model"
	"github.com/tonym128/dashd/internal/store"
)

func TestProxyEnforcesBudgetFromStoredSpend(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "d.db")
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	at := earlierToday()
	c := model.Call{SessionUID: "s", Agent: "claude", Model: "opus", CallKey: "k", Time: at, Day: at.Format("2006-01-02"),
		InputTokens: 1, CostUSD: 20, Priced: true}
	if err := st.ReplaceSession(model.SessionWrite{Session: model.Session{UID: "s", Agent: "claude"}, Calls: []model.Call{c}}); err != nil {
		t.Fatal(err)
	}
	budgets := filepath.Join(dir, "budgets.json")
	if err := os.WriteFile(budgets, []byte(`{"budgets":[{"name":"day","period":"day","scope":"all","limit_usd":10,"action":"block"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}

	var hits atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		io.WriteString(w, `{"model":"llama3.3","done":true,"prompt_eval_count":5,"eval_count":2}`)
	}))
	defer upstream.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var buf syncBuffer
	done := make(chan error, 1)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	go func() {
		done <- runProxy(ctx, options{upstream: upstream.URL, listen: "127.0.0.1:0", machine: "m", free: true,
			db: dbPath, budgetsFile: budgets, adminToken: "adm"}, st, log, &buf)
	}()
	var listenURL string
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline) && listenURL == ""; time.Sleep(10 * time.Millisecond) {
		s := buf.String()
		if i := strings.Index(s, "http://127.0.0.1:"); i >= 0 && strings.Contains(s, "budget \"day\"") {
			listenURL = strings.Fields(s[i:])[0]
		}
	}
	if listenURL == "" {
		t.Fatalf("no listen line: %q", buf.String())
	}
	if !strings.Contains(buf.String(), `budget "day": all spend $20.00 of $10.00 this day (200%), then block`) {
		t.Errorf("startup output %q", buf.String())
	}
	resp, err := http.Post(listenURL+"/api/generate", "application/json", strings.NewReader(`{"model":"llama3.3"}`))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusTooManyRequests || hits.Load() != 0 {
		t.Errorf("over budget: %d with %d upstream hits", resp.StatusCode, hits.Load())
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	events, err := os.ReadFile(filepath.Join(dir, "budget-events.jsonl"))
	if err != nil || !strings.Contains(string(events), `"kind":"blocked"`) {
		t.Errorf("events file %q %v", events, err)
	}

	// A broken budgets file stops the proxy from starting.
	if err := os.WriteFile(budgets, []byte(`{"budgets":[{"name":"x"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := runProxy(context.Background(), options{upstream: upstream.URL, listen: "127.0.0.1:0", budgetsFile: budgets}, st, log, io.Discard); err == nil {
		t.Error("an invalid budgets file was accepted")
	}
}

func TestRemoteModeBudgetKeepsState(t *testing.T) {
	dir := t.TempDir()
	cfg, err := budget.Parse([]byte(`{"budgets":[{"name":"b","period":"month","scope":"machine","match":"m","limit_usd":5,"action":"alert"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	var hooks atomic.Int32
	hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hooks.Add(1) }))
	defer hook.Close()
	o := options{stateDB: filepath.Join(dir, "push-state.db"), webhookURL: hook.URL}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	e, err := newBudgetEngine(context.Background(), o, nil, cfg, log)
	if err != nil {
		t.Fatal(err)
	}
	e.Record(budget.Attrs{Machine: "m"}, 6, time.Now())
	if _, err := os.Stat(filepath.Join(dir, "proxy-budgets.json")); err != nil {
		t.Errorf("no state file: %v", err)
	}
	again, _ := newBudgetEngine(context.Background(), o, nil, cfg, log)
	if s := again.Statuses()[0]; s.SpentUSD != 6 || scopeText(s) != "machine m" {
		t.Errorf("after restart %+v", s)
	}
	for deadline := time.Now().Add(5 * time.Second); hooks.Load() == 0 && time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
	}
	if hooks.Load() == 0 {
		t.Error("the webhook was not posted")
	}
	if e, _ := newBudgetEngine(context.Background(), o, nil, budget.Config{}, log); e.Enabled() {
		t.Error("no budgets but enabled")
	}
	if _, err := newBudgetEngine(context.Background(), options{tagsFile: filepath.Join(dir, "missing")}, nil, cfg, log); err == nil {
		t.Error("a missing tags file was ignored")
	}
}

func TestRunningProxyTakesBudgetFileChanges(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "budgets.json")
	write := func(doc string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(doc), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(`{"budgets":[]}`)
	st, err := store.Open(filepath.Join(dir, "d.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	e, err := newBudgetEngine(ctx, options{db: st.Path, budgetsFile: path}, st, budget.Config{}, log)
	if err != nil {
		t.Fatal(err)
	}
	if e.Enabled() {
		t.Fatal("enabled with no budgets")
	}
	at := time.Now()
	call := model.Call{CallKey: "k", SessionUID: "s", Agent: "a", Model: "m", Time: at, Day: at.Format("2006-01-02"), CostUSD: 20, Priced: true}
	if err := st.ReplaceSession(model.SessionWrite{Session: model.Session{UID: "s", Agent: "a"}, Calls: []model.Call{call}}); err != nil {
		t.Fatal(err)
	}
	reload := budgetReloader(path, budget.Config{}, e, log)
	write(`{"budgets":[{"name":"cap","period":"month","scope":"all","limit_usd":10,"action":"block"}]}`)
	reload(ctx)
	if !e.Check(budget.Attrs{}).Block {
		t.Fatal("an added budget does not count stored spend")
	}
	// Neither a broken file nor a missing one lifts a block.
	write(`{"budgets":[{"name":"cap"`)
	reload(ctx)
	if !e.Check(budget.Attrs{}).Block {
		t.Error("a broken file lifted the block")
	}
	_ = os.Remove(path)
	reload(ctx)
	if !e.Check(budget.Attrs{}).Block {
		t.Error("a missing file lifted the block")
	}
	write(`{"budgets":[{"name":"cap","period":"month","scope":"all","limit_usd":100,"action":"block"}]}`)
	reload(ctx)
	if e.Check(budget.Attrs{}).Block {
		t.Error("raising the limit did not lift the block")
	}
}

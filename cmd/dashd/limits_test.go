package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tonym128/dashd/internal/limits"
	"github.com/tonym128/dashd/internal/model"
	"github.com/tonym128/dashd/internal/store"
	"github.com/tonym128/dashd/internal/web"
)

type fakeUsage struct {
	rs  []limits.Reading
	err error
	n   int
	mu  sync.Mutex
}

func (f *fakeUsage) Read(context.Context) ([]limits.Reading, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.n++
	return f.rs, f.err
}

const limitsJSON = `{"accounts":[{"name":"max","agents":["claude"],"windows":[
 {"name":"5-hour","kind":"block","hours":5,"limit_tokens":1000}]}]}`

func writeLimits(t *testing.T) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "limits.json")
	if err := os.WriteFile(p, []byte(limitsJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestStatusShowsLocalLimits(t *testing.T) {
	path := filepath.Join(t.TempDir(), "d.db")
	st, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	at := time.Now().Add(-10 * time.Minute)
	if err := st.ReplaceSession(model.SessionWrite{Session: model.Session{UID: "s", Agent: "claude"}, Calls: []model.Call{{
		SessionUID: "s", Agent: "claude", CallKey: "k", Model: "m", Time: at, Day: at.Format("2006-01-02"), InputTokens: 250, CostUSD: 1, Priced: true,
	}}}); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := runStatus(context.Background(), options{db: path, limitsFile: writeLimits(t)}, st, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "max · 5-hour: 25% (250 tokens, $1.00), resets in") {
		t.Fatalf("status:\n%s", out.String())
	}
	out.Reset()
	if err := runStatus(context.Background(), options{db: path, limitsFile: "/nonexistent.json"}, st, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "limits") || !strings.Contains(out.String(), "limits file") {
		t.Fatalf("bad file not reported:\n%s", out.String())
	}
}

func TestStatusReadsLimitsFromServer(t *testing.T) {
	srvStore, err := store.Open(filepath.Join(t.TempDir(), "server.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer srvStore.Close()
	srv, _ := web.New(srvStore, nil)
	srv.Limits, _ = limits.Parse([]byte(limitsJSON))
	h := web.WithAuthConfig(web.AuthConfig{ReadToken: "read", IngestToken: "ingest"}, srv.Handler())
	ts := httptest.NewServer(h)
	defer ts.Close()

	path := filepath.Join(t.TempDir(), "state.db")
	st, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	run := func(o options) string {
		var out bytes.Buffer
		o.db, o.remote = path, ts.URL
		if err := runStatus(context.Background(), o, st, &out); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	if got := run(options{readToken: "read"}); !strings.Contains(got, "max · 5-hour: no block running") {
		t.Fatalf("with read token:\n%s", got)
	}
	if got := run(options{ingestToken: "ingest"}); !strings.Contains(got, "need -read-token") {
		t.Fatalf("ingest only:\n%s", got)
	}

	// JSON output carries the windows.
	var out bytes.Buffer
	if err := runStatus(context.Background(), options{db: path, remote: ts.URL, readToken: "read", jsonOut: true}, st, &out); err != nil {
		t.Fatal(err)
	}
	var s pushStatus
	if err := json.Unmarshal(out.Bytes(), &s); err != nil || len(s.Limits) != 1 {
		t.Fatalf("json = %s %v", out.String(), err)
	}

	// An older server without /api/limits says nothing.
	old := httptest.NewServer(http.NotFoundHandler())
	defer old.Close()
	if lim, note := statusLimits(context.Background(), options{}, st, old.URL); lim != nil || note != "" {
		t.Fatalf("old server = %v %q", lim, note)
	}
	broken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(500) }))
	defer broken.Close()
	if _, note := statusLimits(context.Background(), options{}, st, broken.URL); !strings.HasPrefix(note, "unavailable") {
		t.Fatalf("broken server note = %q", note)
	}
}

func TestPushSendsProviderUsage(t *testing.T) {
	srvStore, err := store.Open(filepath.Join(t.TempDir(), "server.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer srvStore.Close()
	srv, _ := web.New(srvStore, nil)
	var bodies []string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/ingest" {
			raw, _ := io.ReadAll(r.Body)
			bodies = append(bodies, string(raw))
			r.Body = io.NopCloser(bytes.NewReader(raw))
		}
		srv.Handler().ServeHTTP(w, r)
	}))
	defer ts.Close()

	now := time.Now().UTC()
	usage := &fakeUsage{rs: []limits.Reading{{Provider: "claude", Window: "five_hour", Machine: "x", Utilization: 44, ObservedAt: now}}}
	rsink := newRemoteSink(ts.URL, "", "laptop")
	rsink.usage = usage
	if err := rsink.sendProviderUsage(context.Background()); err != nil {
		t.Fatal(err)
	}
	// Within usageEvery, the provider is not asked again.
	if err := rsink.sendProviderUsage(context.Background()); err != nil || usage.n != 1 {
		t.Fatalf("second send: %v, reads %d", err, usage.n)
	}
	rs, err := srvStore.ProviderReadings(context.Background(), now.Add(-time.Minute))
	if err != nil || len(rs) != 1 || rs[0].Machine != "laptop" || rs[0].Utilization != 44 {
		t.Fatalf("server readings = %+v %v", rs, err)
	}
	if len(bodies) != 1 || strings.Contains(bodies[0], "accessToken") {
		t.Fatalf("bodies = %v", bodies)
	}

	// A read failure is returned, and nothing is posted.
	usage.err, usage.rs = errors.New("no creds"), nil
	rsink.usageAt = time.Time{}
	if err := rsink.sendProviderUsage(context.Background()); err == nil || len(bodies) != 1 {
		t.Fatalf("failed read: %v, posts %d", err, len(bodies))
	}
	// Off by default.
	if err := newRemoteSink(ts.URL, "", "m").sendProviderUsage(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestRunProviderUsageSavesUntilCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	usage := &fakeUsage{rs: []limits.Reading{{Provider: "claude", Window: "w", Utilization: 1, ObservedAt: time.Now()}}}
	saved := make(chan int, 4)
	done := make(chan struct{})
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	go func() {
		runProviderUsage(ctx, usage, func(rs []limits.Reading) error { saved <- len(rs); return errors.New("disk full") }, log)
		close(done)
	}()
	if n := <-saved; n != 1 {
		t.Fatalf("saved %d", n)
	}
	cancel()
	<-done

	// A read error skips the save.
	ctx, cancel = context.WithCancel(context.Background())
	cancel()
	called := false
	runProviderUsage(ctx, &fakeUsage{err: errors.New("x")}, func([]limits.Reading) error { called = true; return nil }, log)
	if called {
		t.Fatal("saved after a failed read")
	}
}

func TestLimitLine(t *testing.T) {
	now := time.Now()
	limitAt := now.Add(30 * time.Minute)
	got := limitLine(limits.Status{Account: "a", Window: "w", Active: true, Tokens: 5, Cost: 1, Reset: now.Add(time.Hour), LimitAt: &limitAt,
		Provider: &limits.Reading{Provider: "claude", Utilization: 70}}, now)
	for _, want := range []string{"a · w: 5 tokens, $1.00", "resets in 1h0m0s", "limit in 30m0s at this pace", "claude reports 70%"} {
		if !strings.Contains(got, want) {
			t.Errorf("line %q missing %q", got, want)
		}
	}
	idle := limitLine(limits.Status{Account: "a", Window: "weekly", Provider: &limits.Reading{Provider: "antigravity", Utilization: 100, ResetsAt: now.Add(2 * time.Hour)}}, now)
	if want := "a · weekly: no block running; antigravity reports 100%, resets in 2h0m0s"; idle != want {
		t.Errorf("idle line = %q, want %q", idle, want)
	}
	busy := limitLine(limits.Status{Account: "a", Window: "weekly", Active: true, Reset: now.Add(161 * time.Hour),
		Provider: &limits.Reading{Provider: "antigravity", Utilization: 100, ResetsAt: now.Add(60 * time.Hour)}}, now)
	if !strings.Contains(busy, "resets in 60h0m0s") || strings.Contains(busy, "161h") {
		t.Errorf("line %q should use the provider's reset", busy)
	}
	m, ok := providerReader(options{home: "/h"}).(limits.MultiReader)
	if !ok || len(m) != 2 {
		t.Fatalf("reader = %+v", m)
	}
	if r, ok := m[0].(limits.ClaudeReader); !ok || r.CredentialsPath != filepath.Join("/h", ".claude", ".credentials.json") {
		t.Fatalf("claude reader = %+v", m[0])
	}
	if r, ok := m[1].(limits.AntigravityReader); !ok || r.Home != "/h" {
		t.Fatalf("antigravity reader = %+v", m[1])
	}
}

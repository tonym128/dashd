package main

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tonym128/dashd/internal/model"
	"github.com/tonym128/dashd/internal/store"
	"github.com/tonym128/dashd/internal/web"
)

func outboxCall(uid, key string, at time.Time) model.SessionWrite {
	return model.SessionWrite{
		Session: model.Session{UID: uid, Agent: model.AgentCodex, Project: "/src/p"},
		Calls: []model.Call{{SessionUID: uid, Agent: model.AgentCodex, Project: "/src/p", Model: "gpt-5.4", CallKey: key,
			Time: at, InputTokens: 100, OutputTokens: 10, TotalTokens: 110, CostUSD: 0.01, Priced: true}},
	}
}

// A laptop offline for two batches: both are kept on disk, Flush reports
// success so the cursors move on, and when the server is back they arrive in
// order and nothing is lost.
func TestOutboxKeepsBatchesWhileServerIsDown(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "remote.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	srv, err := web.New(st, nil)
	if err != nil {
		t.Fatal(err)
	}
	up := httptest.NewServer(web.WithAuth("tok", nil, srv.Handler()))
	defer up.Close()
	down := httptest.NewServer(http.NotFoundHandler())
	down.Close() // connection refused from here on

	dir := filepath.Join(t.TempDir(), "push-outbox")
	sink := newRemoteSink(down.URL, "tok", "laptop").withOutbox(dir)
	at := time.Now().Add(-time.Hour)
	sink.ReplaceSession(outboxCall("s1", "k1", at))
	if err := sink.Flush(); err != nil {
		t.Fatalf("Flush with the server down = %v, want nil (queued)", err)
	}
	sink.AppendSession(outboxCall("s1", "k2", at.Add(time.Minute)))
	if err := sink.Flush(); err != nil {
		t.Fatalf("second Flush = %v", err)
	}
	if n := sink.queued(); n != 2 {
		t.Fatalf("queued = %d, want 2", n)
	}
	if !retryable(sink.outboxErr) {
		t.Errorf("outboxErr = %v, want the connection failure", sink.outboxErr)
	}

	sink.endpoint = up.URL + "/api/ingest"
	if err := sink.drainOutbox(); err != nil {
		t.Fatal(err)
	}
	if n := sink.queued(); n != 0 || sink.outboxErr != nil {
		t.Errorf("after the server is back: queued %d, err %v", n, sink.outboxErr)
	}
	res, err := st.QueryReadOnly(context.Background(), "SELECT COUNT(*) FROM call WHERE session_uid = 's1'", 1)
	if err != nil || len(res.Rows) != 1 || res.Rows[0][0] != int64(2) {
		t.Errorf("server has %+v calls for s1, want 2 (replace then append, in order): %v", res, err)
	}
}

// recorder is an ingest endpoint that answers with status and remembers the
// sessions of each request it receives.
type recorder struct {
	mu     sync.Mutex
	status int
	got    [][]string
}

func (rc *recorder) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	rc.mu.Lock()
	defer rc.mu.Unlock()
	if rc.status != http.StatusOK {
		http.Error(w, "nope", rc.status)
		return
	}
	zr, err := gzip.NewReader(r.Body)
	if err != nil {
		http.Error(w, "bad body", http.StatusBadRequest)
		return
	}
	var req model.IngestRequest
	_ = json.NewDecoder(zr).Decode(&req)
	var uids []string
	for _, s := range req.Sessions {
		uids = append(uids, s.Session.UID)
	}
	rc.got = append(rc.got, uids)
	w.Write([]byte(`{}`))
}

func TestOutboxRefusedBatchIsNotQueued(t *testing.T) {
	rc := &recorder{status: http.StatusBadRequest}
	ts := httptest.NewServer(rc)
	defer ts.Close()
	sink := newRemoteSink(ts.URL, "", "m").withOutbox(t.TempDir())
	sink.ReplaceSession(outboxCall("a", "k", time.Now()))
	err := sink.Flush()
	if err == nil || retryable(err) {
		t.Fatalf("Flush on 400 = %v, want a permanent error so the cursors stay", err)
	}
	if n := sink.queued(); n != 0 {
		t.Errorf("a refused batch was queued (%d)", n)
	}
}

func TestOutboxSendsInOrderAndSetsAsideRejected(t *testing.T) {
	rc := &recorder{status: http.StatusServiceUnavailable}
	ts := httptest.NewServer(rc)
	defer ts.Close()
	dir := t.TempDir()
	sink := newRemoteSink(ts.URL, "", "m").withOutbox(dir)
	for _, uid := range []string{"a", "b", "c"} {
		sink.ReplaceSession(outboxCall(uid, "k", time.Now()))
		if err := sink.Flush(); err != nil {
			t.Fatalf("Flush %s on 503: %v", uid, err)
		}
	}
	// The middle batch turns out to be one the server will never take.
	names, _, _ := sink.outbox.entries()
	poison := filepath.Join(dir, names[1])
	if err := os.WriteFile(poison, []byte("not gzip"), 0o600); err != nil {
		t.Fatal(err)
	}
	rc.mu.Lock()
	rc.status = http.StatusOK
	rc.mu.Unlock()
	if err := sink.drainOutbox(); err != nil {
		t.Fatalf("drain = %v", err)
	}
	if len(rc.got) != 2 || rc.got[0][0] != "a" || rc.got[1][0] != "c" {
		t.Errorf("server received %v, want [a] then [c]", rc.got)
	}
	if _, err := os.Stat(poison + ".rejected"); err != nil {
		t.Errorf("the refused batch was not set aside: %v", err)
	}
	if n := sink.queued(); n != 0 {
		t.Errorf("queued = %d after draining", n)
	}
}

func TestOutboxCap(t *testing.T) {
	o := newOutbox(t.TempDir())
	o.maxFiles = 2
	for i := 0; i < 2; i++ {
		if err := o.put([]byte("x")); err != nil {
			t.Fatal(err)
		}
	}
	if err := o.put([]byte("x")); !errors.Is(err, errOutboxFull) {
		t.Errorf("third put = %v, want errOutboxFull", err)
	}
	o.maxFiles, o.maxBytes = 100, 3
	if err := o.put([]byte("xx")); !errors.Is(err, errOutboxFull) {
		t.Errorf("put past the byte cap = %v, want errOutboxFull", err)
	}
	names, _, _ := o.entries()
	if len(names) != 2 || !strings.HasSuffix(names[0], "1.json.gz") || !strings.HasSuffix(names[1], "2.json.gz") {
		t.Errorf("entries = %v", names)
	}
}

func TestTemporaryStatus(t *testing.T) {
	for code, want := range map[int]bool{500: true, 502: true, 503: true, 429: true, 408: true, 401: true, 403: true, 400: false, 413: false, 404: false} {
		if temporaryStatus(code) != want {
			t.Errorf("temporaryStatus(%d) = %v, want %v", code, !want, want)
		}
	}
}

func proxyCall(key string) model.Call {
	at := time.Now().UTC().Truncate(time.Second)
	return model.Call{SessionUID: "llama-swap:box:" + at.Format("2006-01-02"), CallKey: key, Agent: "llama-swap", Machine: "box",
		Model: "qwen", Time: at, Day: at.Format("2006-01-02"), InputTokens: 10, OutputTokens: 5, TotalTokens: 15, Priced: true}
}

// The proxy's calls outlive the server being down, and the proxy itself
// restarting: a new sink over the same directory sends what the old one
// queued.
func TestProxyOutboxSurvivesRestart(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "remote.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	srv, err := web.New(st, nil)
	if err != nil {
		t.Fatal(err)
	}
	up := httptest.NewServer(web.WithAuth("tok", nil, srv.Handler()))
	defer up.Close()
	down := httptest.NewServer(http.NotFoundHandler())
	down.Close()

	dir := filepath.Join(t.TempDir(), "proxy-outbox")
	ctx := context.Background()
	first := newRemoteProxySink(down.URL, "tok", "box", nil).withOutbox(dir)
	for _, k := range []string{"c1", "c2"} {
		if err := first.RecordCall(proxyCall(k), "llama-swap"); err != nil {
			t.Fatal(err)
		}
		if err := first.Flush(ctx); err != nil {
			t.Fatalf("Flush with the server down = %v, want nil (queued)", err)
		}
	}
	if names, _, _ := first.outbox.entries(); len(names) != 2 {
		t.Fatalf("queued %d batches, want 2", len(names))
	}

	// A restarted proxy: nothing in memory, the queue on disk.
	second := newRemoteProxySink(up.URL, "tok", "box", nil).withOutbox(dir)
	if err := second.Flush(ctx); err != nil {
		t.Fatalf("Flush after restart: %v", err)
	}
	if names, _, _ := second.outbox.entries(); len(names) != 0 {
		t.Errorf("%d batches still queued", len(names))
	}
	tot, err := st.Totals(ctx, store.Filter{})
	if err != nil || tot.Calls != 2 {
		t.Errorf("server has %d calls (%v), want 2", tot.Calls, err)
	}
}

// A batch the server refuses outright is reported and dropped: it is not
// queued, and not kept in memory to block every later flush.
func TestProxyRefusedBatchIsDropped(t *testing.T) {
	rc := &recorder{status: http.StatusBadRequest}
	ts := httptest.NewServer(rc)
	defer ts.Close()
	s := newRemoteProxySink(ts.URL, "", "box", nil).withOutbox(t.TempDir())
	s.RecordCall(proxyCall("c1"), "x")
	if err := s.Flush(context.Background()); err == nil || retryable(err) {
		t.Fatalf("Flush on 400 = %v, want a permanent error", err)
	}
	if names, _, _ := s.outbox.entries(); len(names) != 0 || len(s.pending) != 0 {
		t.Errorf("refused batch kept: %d queued, %d pending", len(names), len(s.pending))
	}
	rc.status = http.StatusOK
	s.RecordCall(proxyCall("c2"), "x")
	if err := s.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(rc.got) != 1 {
		t.Errorf("server received %d batches after recovery, want 1 (only c2)", len(rc.got))
	}
}

// Once the outbox is full the proxy falls back to holding calls in memory.
func TestProxyFullOutboxKeepsCallsInMemory(t *testing.T) {
	down := httptest.NewServer(http.NotFoundHandler())
	down.Close()
	s := newRemoteProxySink(down.URL, "", "box", nil).withOutbox(t.TempDir())
	s.outbox.maxFiles = 1
	s.RecordCall(proxyCall("c1"), "x")
	if err := s.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	s.RecordCall(proxyCall("c2"), "x")
	if err := s.Flush(context.Background()); !errors.Is(err, errOutboxFull) {
		t.Fatalf("Flush with a full outbox = %v, want errOutboxFull", err)
	}
	if len(s.pending) != 1 {
		t.Errorf("pending = %d, want the one call kept in memory", len(s.pending))
	}
}

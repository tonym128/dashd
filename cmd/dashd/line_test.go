package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tonym128/dashd/internal/model"
	"github.com/tonym128/dashd/internal/store"
)

// lineEnv points the cache at a temporary directory and stdin at nothing.
func lineEnv(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	oldDir, oldPipe, oldIn, oldErr := lineCacheDir, lineStdinIsPipe, lineStdin, lineErr
	lineCacheDir = func() (string, error) { return dir, nil }
	lineStdinIsPipe = func() bool { return false }
	lineStdin = strings.NewReader("")
	lineErr = io.Discard
	t.Cleanup(func() { lineCacheDir, lineStdinIsPipe, lineStdin, lineErr = oldDir, oldPipe, oldIn, oldErr })
}

func lineDB(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "d.db")
	st, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	at := earlierToday()
	c := model.Call{SessionUID: "sess-1", Agent: model.AgentClaude, Model: "m", CallKey: "k", Time: at,
		Day: at.Format("2006-01-02"), InputTokens: 10, CostUSD: 1.25, Priced: true}
	if err := st.ReplaceSession(model.SessionWrite{Session: model.Session{UID: "sess-1", Agent: model.AgentClaude}, Calls: []model.Call{c}}); err != nil {
		t.Fatal(err)
	}
	st.Close()
	return path
}

func TestLineLocalWithClaudeCodeStdin(t *testing.T) {
	lineEnv(t)
	lineStdinIsPipe = func() bool { return true }
	lineStdin = strings.NewReader(`{"session_id":"sess-1","model":{"id":"x"}}`)
	var out bytes.Buffer
	o := options{db: lineDB(t), lineTemplate: "claude-code", lineTTL: time.Minute}
	if err := runLine(context.Background(), o, &out); err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(out.String()); got != "$1.25 today · $1.25 session" {
		t.Errorf("line %q", got)
	}
}

func TestLineFailsQuietly(t *testing.T) {
	lineEnv(t)
	for name, o := range map[string]options{
		"no database":  {db: filepath.Join(t.TempDir(), "missing.db"), lineTemplate: "default"},
		"bad template": {db: lineDB(t), lineTemplate: "{{.Nope}}"},
		"dead server":  {remote: "http://127.0.0.1:1", lineTemplate: "default"},
	} {
		var out bytes.Buffer
		if err := runLine(context.Background(), o, &out); err != nil || out.String() != "\n" {
			t.Errorf("%s: %q, %v; want an empty line and no error", name, out.String(), err)
		}
	}
	if _, err := os.Stat(filepath.Join(t.TempDir(), "missing.db")); err == nil {
		t.Error("a status line created a database")
	}
}

func TestLineRemoteCacheAndStaleFallback(t *testing.T) {
	lineEnv(t)
	var hits atomic.Int32
	var up atomic.Bool
	up.Store(true)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !up.Load() {
			http.Error(w, "down", http.StatusBadGateway)
			return
		}
		hits.Add(1)
		if r.URL.Path != "/api/line" || r.URL.Query().Get("session") != "s 1" || r.Header.Get("Authorization") != "Bearer rt" {
			http.Error(w, "bad request "+r.URL.String(), http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"today_usd": 3.5, "session_usd": 1,
			"limit": map[string]any{"account": "a", "window": "weekly", "percent": 80}})
	}))
	defer ts.Close()
	o := options{remote: ts.URL, readToken: "rt", lineTemplate: "default", lineSession: "s 1", lineTTL: time.Minute}
	now := time.Now()
	got, err := lineText(context.Background(), o, now)
	if err != nil || got != "$3.50 today · $1.00 session · 80% weekly" {
		t.Fatalf("line %q, %v", got, err)
	}
	// Within the TTL the cache answers.
	if got2, _ := lineText(context.Background(), o, now.Add(5*time.Second)); got2 != got || hits.Load() != 1 {
		t.Errorf("cached line %q after %d fetches", got2, hits.Load())
	}
	// Past the TTL with the server down, the last line stands in.
	up.Store(false)
	got3, err := lineText(context.Background(), o, now.Add(2*time.Minute))
	if got3 != got || err == nil {
		t.Errorf("stale fallback %q, %v", got3, err)
	}
	// Past the stale limit, nothing.
	if got4, _ := lineText(context.Background(), o, now.Add(time.Hour)); got4 != "" {
		t.Errorf("long-stale line %q", got4)
	}
}

func TestClaudeCodeSessionDoesNotHang(t *testing.T) {
	r, w := io.Pipe()
	defer w.Close()
	start := time.Now()
	if id := claudeCodeSession(r); id != "" || time.Since(start) > 2*time.Second {
		t.Errorf("id %q after %v", id, time.Since(start))
	}
	if id := claudeCodeSession(strings.NewReader("not json")); id != "" {
		t.Errorf("garbage gave %q", id)
	}
}

func TestLineInstallClaudeCode(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, ".claude", "settings.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`{"model":"opus","statusLine":{"type":"command","command":"old"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	o := options{home: home, db: "/data/my db.db", lineInstall: "claude-code", tz: "Australia/Sydney"}

	// Declined: nothing changes.
	var out bytes.Buffer
	if err := runLineInstall(o, strings.NewReader("n\n"), &out); err != nil {
		t.Fatal(err)
	}
	if raw, _ := os.ReadFile(path); !strings.Contains(string(raw), `"old"`) || !strings.Contains(out.String(), "Nothing written") {
		t.Errorf("declined install changed the file or said otherwise:\n%s", out.String())
	}
	if !strings.Contains(out.String(), `current statusLine: {"type":"command","command":"old"}`) {
		t.Errorf("the current entry is not shown:\n%s", out.String())
	}

	// Accepted: the entry is replaced, other settings kept, a backup made.
	out.Reset()
	if err := runLineInstall(o, strings.NewReader("y\n"), &out); err != nil {
		t.Fatal(err)
	}
	var settings map[string]any
	raw, _ := os.ReadFile(path)
	if err := json.Unmarshal(raw, &settings); err != nil {
		t.Fatal(err)
	}
	sl, _ := settings["statusLine"].(map[string]any)
	cmd, _ := sl["command"].(string)
	if settings["model"] != "opus" || sl["type"] != "command" ||
		!strings.Contains(cmd, " line -template claude-code -db '/data/my db.db' -tz Australia/Sydney") {
		t.Errorf("settings %s", raw)
	}
	if b, err := os.ReadFile(path + ".dashd-backup"); err != nil || !strings.Contains(string(b), `"old"`) {
		t.Errorf("backup %q %v", b, err)
	}

	// -yes skips the question; a fresh home gets a new file.
	fresh := t.TempDir()
	o2 := options{home: fresh, remote: "https://dash.example", readToken: "secret", readTokenFile: "/k/read", lineInstall: "claude-code", yes: true}
	out.Reset()
	if err := runLineInstall(o2, strings.NewReader(""), &out); err != nil {
		t.Fatal(err)
	}
	raw, _ = os.ReadFile(filepath.Join(fresh, ".claude", "settings.json"))
	if !strings.Contains(string(raw), "-remote https://dash.example -read-token-file /k/read") || strings.Contains(string(raw), "secret") {
		t.Errorf("remote install wrote %s", raw)
	}

	for name, bad := range map[string]options{
		"token on the command line": {home: fresh, remote: "https://x", readToken: "secret", lineInstall: "claude-code", yes: true},
		"unknown target":            {home: fresh, lineInstall: "tmux", yes: true},
	} {
		if err := runLineInstall(bad, strings.NewReader(""), io.Discard); err == nil {
			t.Errorf("%s: installed", name)
		}
	}
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := runLineInstall(options{home: home, lineInstall: "claude-code", yes: true}, strings.NewReader(""), io.Discard); err == nil {
		t.Error("an invalid settings file was overwritten")
	}
}

func TestShellQuote(t *testing.T) {
	for in, want := range map[string]string{"/usr/bin/dashd": "/usr/bin/dashd", "a b": "'a b'", "it's": `'it'\''s'`, "": "''"} {
		if got := shellQuote(in); got != want {
			t.Errorf("shellQuote(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestLineCommandIsQuietEvenOnSetupErrors(t *testing.T) {
	lineEnv(t)
	var out, errOut bytes.Buffer
	code := runCLI([]string{"line", "-remote", "http://127.0.0.1:1", "-read-token-file", filepath.Join(t.TempDir(), "missing")}, &out, &errOut)
	if code != 0 || out.String() != "\n" || errOut.Len() != 0 {
		t.Errorf("exit %d, stdout %q, stderr %q", code, out.String(), errOut.String())
	}
}

func TestLineFields(t *testing.T) {
	lineEnv(t)
	var out bytes.Buffer
	o := options{db: lineDB(t), lineFields: "today,calls,model", lineSep: " / ", lineTTL: time.Minute}
	if err := runLine(context.Background(), o, &out); err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(out.String()); got != "$1.25 today / 1 calls / m" {
		t.Errorf("line %q", got)
	}
	out.Reset()
	o.lineFields = "today,bogus"
	o.verbose = true
	if err := runLine(context.Background(), o, &out); err != nil || strings.TrimSpace(out.String()) != "" {
		t.Errorf("bad field must print an empty line: %q %v", out.String(), err)
	}
}

// earlierToday is a minute ago, but never before local midnight: a fixture
// meant to count as today's spend must not land in yesterday when the suite
// runs just after midnight.
func earlierToday() time.Time {
	now := time.Now()
	y, m, d := now.Date()
	if at, midnight := now.Add(-time.Minute), time.Date(y, m, d, 0, 0, 0, 0, now.Location()); at.After(midnight) {
		return at
	}
	return now
}

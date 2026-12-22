package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tonym128/dashd/internal/model"
	"github.com/tonym128/dashd/internal/store"
)

func grokHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	dir := filepath.Join(home, ".grok", "sessions", "s1")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	line := `{"params":{"sessionId":"s1","update":{"sessionUpdate":"turn_completed","usage":{"modelUsage":{"grok-4":{"inputTokens":100,"outputTokens":20}}}},"_meta":{"eventId":"e1","agentTimestampMs":1793966410000}}}` + "\n"
	if err := os.WriteFile(filepath.Join(dir, "updates.jsonl"), []byte(line), 0o644); err != nil {
		t.Fatal(err)
	}
	return home
}

func callsIn(t *testing.T, path string) int {
	t.Helper()
	st, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	tot, err := st.Totals(context.Background(), store.Filter{})
	if err != nil {
		t.Fatal(err)
	}
	return tot.Calls
}

// TestUnverifiedAgentsFlagAndEnv drives the flag, the variable and doctor
// through run, as a user does.
func TestUnverifiedAgentsFlagAndEnv(t *testing.T) {
	home := grokHome(t)
	base := options{home: home, machine: "m", models: filepath.Join(home, "models.json"), stateDB: filepath.Join(home, "state.db")}
	scanInto := func(db, flagValue string) (string, error) {
		o := base
		o.db, o.unverified = filepath.Join(home, db), flagValue
		var out bytes.Buffer
		err := run(o, "scan", &out)
		return out.String(), err
	}
	doctor := func(db string) string {
		o := base
		o.db = filepath.Join(home, db)
		var out bytes.Buffer
		if err := run(o, "doctor", &out); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}

	t.Setenv("DASHD_UNVERIFIED_AGENTS", "")
	const hint = "-unverified-agents=grok"
	if out := doctor("off.db"); !strings.Contains(out, hint) {
		t.Errorf("doctor before any scan does not name the flag:\n%s", out)
	}
	out, err := scanInto("off.db", "")
	if err != nil {
		t.Fatal(err)
	}
	if n := callsIn(t, filepath.Join(home, "off.db")); n != 0 || !strings.Contains(out, hint) {
		t.Errorf("without the flag: %d calls, output:\n%s", n, out)
	}
	if out := doctor("off.db"); !strings.Contains(out, hint) {
		t.Errorf("doctor does not name the flag:\n%s", out)
	}

	if _, err := scanInto("flag.db", "grok"); err != nil {
		t.Fatal(err)
	}
	if n := callsIn(t, filepath.Join(home, "flag.db")); n != 1 {
		t.Errorf("with the flag: %d calls, want 1", n)
	}
	if out := doctor("flag.db"); strings.Contains(out, hint) {
		t.Errorf("doctor says grok is skipped, but this database keeps reading it:\n%s", out)
	}

	t.Setenv("DASHD_UNVERIFIED_AGENTS", "all")
	if _, err := scanInto("env.db", ""); err != nil {
		t.Fatal(err)
	}
	if n := callsIn(t, filepath.Join(home, "env.db")); n != 1 {
		t.Errorf("with the variable: %d calls, want 1", n)
	}
	if _, err := scanInto("bad.db", "gork"); err == nil {
		t.Error("a misspelt agent was accepted")
	}
}

// TestPushKeepsReadingAnAgentItAlreadySent: a push agent skips an unverified
// agent, says so in status and doctor, and once it has sent one goes on doing
// so without the flag, even when the first run after the upgrade is -resync.
func TestPushKeepsReadingAnAgentItAlreadySent(t *testing.T) {
	t.Setenv("DASHD_UNVERIFIED_AGENTS", "")
	sent := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/ingest" {
			zr, err := gzip.NewReader(r.Body)
			if err != nil {
				t.Error(err)
				return
			}
			var req model.IngestRequest
			if err := json.NewDecoder(zr).Decode(&req); err != nil {
				t.Error(err)
			}
			sent += len(req.Sessions)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{})
	}))
	defer srv.Close()

	home := grokHome(t)
	base := options{home: home, machine: "m", models: filepath.Join(home, "models.json"), remote: srv.URL, once: true,
		db: filepath.Join(home, "state.db"), stateDB: filepath.Join(home, "state.db"), redactPaths: "none"}
	push := func(flagValue string, resync bool) int {
		t.Helper()
		o := base
		o.unverified, o.resync = flagValue, resync
		sent = 0
		var out bytes.Buffer
		if err := run(o, "push", &out); err != nil {
			t.Fatal(err)
		}
		return sent
	}
	report := func(command string) string {
		t.Helper()
		var out bytes.Buffer
		if err := run(base, command, &out); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}

	if n := push("", false); n != 0 {
		t.Errorf("sent %d sessions without the flag", n)
	}
	for _, command := range []string{"status", "doctor"} {
		if out := report(command); !strings.Contains(out, "-unverified-agents=grok") {
			t.Errorf("%s does not say grok is skipped:\n%s", command, out)
		}
	}
	if n := push("grok", false); n != 1 {
		t.Errorf("sent %d sessions with the flag, want 1", n)
	}
	if n := push("", true); n != 1 {
		t.Errorf("-resync without the flag sent %d sessions, want the one already sent before", n)
	}
}

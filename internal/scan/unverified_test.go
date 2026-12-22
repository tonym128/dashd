package scan

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tonym128/dashd/internal/model"
	"github.com/tonym128/dashd/internal/source"
	"github.com/tonym128/dashd/internal/store"
)

func mustAgents(t *testing.T, s string) AgentSet {
	t.Helper()
	set, err := ParseAgentSet(s)
	if err != nil {
		t.Fatal(err)
	}
	return set
}

func optInScanner(t *testing.T, st *store.Store, home, agents string) *Scanner {
	t.Helper()
	sc := tier1Scanner(t, st, home, time.Now)
	sc.cfg.Unverified = mustAgents(t, agents)
	return sc
}

func pass(t *testing.T, sc *Scanner) {
	t.Helper()
	if err := sc.RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func skippedNow(t *testing.T, st *store.Store) []string {
	t.Helper()
	got, err := SkippedUnverified(st)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestParseAgentSet(t *testing.T) {
	for in, want := range map[string]int{"": 0, " , ": 0, "all": len(source.Unverified), "cursor, Goose": 2, "goose,ALL": len(source.Unverified),
		// Verified agents are accepted, so a list survives a parser being verified.
		"claude": 0} {
		set := mustAgents(t, in)
		n := 0
		for agent := range source.Unverified {
			if set.Has(agent) {
				n++
			}
		}
		if n != want {
			t.Errorf("%q opts in to %d agents, want %d", in, n, want)
		}
	}
	if _, err := ParseAgentSet("cursor,gosse"); err == nil || !strings.Contains(err.Error(), "gosse") || !strings.Contains(err.Error(), "goose") {
		t.Errorf("a misspelt agent: %v, want an error naming it and the choices", err)
	}
}

// TestUnverifiedAgentsAreSkippedAndSaidSo: without the flag nothing is stored,
// every skipped agent is reported, and the log says it once.
func TestUnverifiedAgentsAreSkippedAndSaidSo(t *testing.T) {
	home := tier1Home(t)
	st := newTestStore(t)
	sc := optInScanner(t, st, home, "")
	var logged bytes.Buffer
	sc.log = slog.New(slog.NewTextHandler(&logged, nil))
	pass(t, sc)
	pass(t, sc)

	for agent, n := range agentCalls(t, st) {
		if n != 0 {
			t.Errorf("%s: %d calls stored without the flag", agent, n)
		}
	}
	all := sortedAgents(source.Unverified)
	if got := skippedNow(t, st); !slices.Equal(got, all) {
		t.Errorf("skipped %v, want %v", got, all)
	}
	if n := strings.Count(logged.String(), "found logs of unverified agents"); n != 1 {
		t.Errorf("logged %d times over two passes, want once:\n%s", n, logged.String())
	}
	if !strings.Contains(logged.String(), "-unverified-agents="+strings.Join(all, ",")) {
		t.Errorf("the log does not name the flag:\n%s", logged.String())
	}
	would, err := WouldSkip(home, AgentSet{}, st)
	if err != nil || !slices.Equal(would, all) {
		t.Errorf("WouldSkip = %v %v, want what the scan skipped", would, err)
	}

	// Opting in to one reads it, history included, and only it.
	pass(t, optInScanner(t, st, home, "grok"))
	for agent, n := range agentCalls(t, st) {
		want := 0
		if agent == model.AgentGrok {
			want = wantTier1[agent]
		}
		if n != want {
			t.Errorf("%s: %d calls with -unverified-agents=grok, want %d", agent, n, want)
		}
	}
	if slices.Contains(skippedNow(t, st), model.AgentGrok) {
		t.Error("grok is scanned but still reported as skipped")
	}
}

func TestAbsentUnverifiedAgentsAreNotReported(t *testing.T) {
	st := newTestStore(t)
	pass(t, optInScanner(t, st, t.TempDir(), ""))
	if got := skippedNow(t, st); len(got) != 0 {
		t.Errorf("reported %v as skipped with no logs present", got)
	}
}

// TestAlreadyReadAgentsStayOn is the upgrade: a database an earlier version
// filled goes on reading the same agents without the flag, through everything
// that deletes cursors.
func TestAlreadyReadAgentsStayOn(t *testing.T) {
	grokLog := func(home, id string) string {
		return filepath.Join(home, ".grok", "sessions", id, "updates.jsonl")
	}
	write := func(t *testing.T, path, id string) {
		t.Helper()
		line := `{"params":{"sessionId":"` + id + `","update":{"sessionUpdate":"turn_completed","usage":{"modelUsage":{"grok-4":{"inputTokens":100,"outputTokens":20}}}},"_meta":{"eventId":"e-` + id + `","agentTimestampMs":1793966410000}}}` + "\n"
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(line), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for name, between := range map[string]func(t *testing.T, st *store.Store, home string){
		"plain upgrade": func(*testing.T, *store.Store, string) {},
		"cursors reset, as -resync does": func(t *testing.T, st *store.Store, _ string) {
			if err := st.ResetScanStates(); err != nil {
				t.Fatal(err)
			}
		},
		"logs rotated away": func(t *testing.T, st *store.Store, home string) {
			if err := os.RemoveAll(filepath.Dir(grokLog(home, "one"))); err != nil {
				t.Fatal(err)
			}
			pass(t, optInScanner(t, st, home, ""))
		},
		"killed before a status was recorded": func(t *testing.T, st *store.Store, _ string) {
			if _, err := st.DB().Exec(`DELETE FROM scan_status`); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			home := t.TempDir()
			st := newTestStore(t)
			write(t, grokLog(home, "one"), "one")
			pass(t, optInScanner(t, st, home, "all"))
			between(t, st, home)

			write(t, grokLog(home, "two"), "two")
			placeDB(t, "goose", filepath.Join(home, ".local/share/goose/sessions/sessions.db"))
			pass(t, optInScanner(t, st, home, ""))
			calls := agentCalls(t, st)
			if calls[model.AgentGrok] != 2 {
				t.Errorf("%d grok calls, want the old one and the new one", calls[model.AgentGrok])
			}
			if calls[model.AgentGoose] != 0 || !slices.Equal(skippedNow(t, st), []string{model.AgentGoose}) {
				t.Errorf("goose, never read before: %d calls, skipped %v", calls[model.AgentGoose], skippedNow(t, st))
			}
		})
	}
}

// TestPushedSessionsDoNotOptAServerIn: rows from another machine are not
// evidence that this one reads the agent.
func TestPushedSessionsDoNotOptAServerIn(t *testing.T) {
	home := tier1Home(t)
	st := newTestStore(t)
	if err := st.ReplaceSession(model.SessionWrite{Session: model.Session{UID: "grok:elsewhere", Agent: model.AgentGrok, Machine: "laptop"}}); err != nil {
		t.Fatal(err)
	}
	pass(t, optInScanner(t, st, home, ""))
	if !slices.Contains(skippedNow(t, st), model.AgentGrok) {
		t.Error("a pushed session turned local scanning on")
	}
}

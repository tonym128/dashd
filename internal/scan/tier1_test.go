package scan

import (
	"context"
	"database/sql"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tonym128/dashd/internal/model"
	"github.com/tonym128/dashd/internal/source"
	"github.com/tonym128/dashd/internal/store"
)

const tier1Fixtures = "../source/testdata/tier1"

// placeTree copies a fixture directory to a place under home.
func placeTree(t *testing.T, fixture, dst string) {
	t.Helper()
	src := filepath.Join(tier1Fixtures, fixture)
	err := filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, path)
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(target, raw, 0o644)
	})
	if err != nil {
		t.Fatal(err)
	}
}

// placeDB builds a fixture database at path.
func placeDB(t *testing.T, fixture, path string) {
	t.Helper()
	script, err := os.ReadFile(filepath.Join(tier1Fixtures, fixture+".sql"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, stmt := range strings.Split(string(script), ";\n") {
		if strings.TrimSpace(stmt) != "" {
			if _, err := db.Exec(stmt); err != nil {
				t.Fatalf("%s: %v", fixture, err)
			}
		}
	}
}

// tier1Home lays out every Tier 1 fixture where the agent keeps it.
func tier1Home(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	at := func(p string) string { return filepath.Join(home, p) }
	placeTree(t, "copilot", at(".copilot"))
	placeTree(t, "openclaw", at(".openclaw"))
	placeTree(t, "grok", at(".grok"))
	placeTree(t, "kimi", at(".kimi"))
	placeTree(t, "qwen", at(".qwen"))
	placeTree(t, "dsh", at(".dsh"))
	placeTree(t, "cline/globalStorage", at(".config/Code/User/globalStorage"))
	placeTree(t, "roo/tasks", at("Library/Application Support/Cursor/User/globalStorage/rooveterinaryinc.roo-cline/tasks"))
	placeTree(t, "roo/tasks", at(".vscode-server/data/User/globalStorage/kilocode.kilo-code/tasks"))
	placeTree(t, "droid", at(".factory"))
	placeTree(t, "kiro", at(".kiro"))
	placeDB(t, "goose", at(".local/share/goose/sessions/sessions.db"))
	placeDB(t, "hermes", at(".hermes/state.db"))
	placeDB(t, "zcode", at(".zcode/cli/db/db.sqlite"))
	placeDB(t, "cursor", at("AppData/Roaming/Cursor/User/globalStorage/state.vscdb"))
	return home
}

func tier1Scanner(t *testing.T, st *store.Store, home string, now func() time.Time) *Scanner {
	t.Helper()
	pricer, err := source.NewPricer("", "")
	if err != nil {
		t.Fatal(err)
	}
	sources, _ := DefaultSources(home)
	return New(Config{
		Store: st, Pricer: pricer, Logger: testLogger(), Sources: sources,
		KiloDB: KiloDBPath(home), DBSources: DefaultDBSources(home), Now: now,
		Unverified: AgentSet{all: true},
	})
}

// wantTier1 is calls per agent across every fixture laid out by tier1Home.
var wantTier1 = map[string]int{
	model.AgentCopilot: 3, model.AgentOpenClaw: 1, model.AgentGrok: 2, model.AgentKimi: 3,
	model.AgentQwen: 1, model.AgentDSH: 4, model.AgentCline: 2, model.AgentRoo: 1,
	model.AgentKilo: 1, model.AgentDroid: 1, model.AgentKiro: 2, model.AgentGoose: 1,
	model.AgentHermes: 2, model.AgentZCode: 2, model.AgentCursor: 2,
}

func agentCalls(t *testing.T, st *store.Store) map[string]int {
	t.Helper()
	out := map[string]int{}
	for agent := range wantTier1 {
		tot, err := st.Totals(context.Background(), store.Filter{Agents: []string{agent}})
		if err != nil {
			t.Fatal(err)
		}
		out[agent] = tot.Calls
	}
	return out
}

// TestTier1AgentsScanOnceAndOnlyOnce is PR 2a's acceptance: every new agent
// is ingested, and a second pass adds nothing.
func TestTier1AgentsScanOnceAndOnlyOnce(t *testing.T) {
	home := tier1Home(t)
	st := newTestStore(t)
	clock := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	now := func() time.Time { return clock }
	sc := tier1Scanner(t, st, home, now)
	if err := sc.RunOnce(context.Background()); err != nil {
		t.Fatalf("first pass: %v", err)
	}
	first := agentCalls(t, st)
	for agent, want := range wantTier1 {
		if first[agent] != want {
			t.Errorf("%s: %d calls, want %d", agent, first[agent], want)
		}
	}

	// A second pass, with Cursor's minimum interval passed and every database
	// touched so each is re-read, must add nothing.
	clock = clock.Add(time.Hour)
	later := clock.Add(time.Minute)
	for _, d := range DefaultDBSources(home) {
		for _, p := range d.Paths {
			_ = os.Chtimes(p, later, later)
		}
	}
	if err := sc.RunOnce(context.Background()); err != nil {
		t.Fatalf("second pass: %v", err)
	}
	second := agentCalls(t, st)
	for agent := range wantTier1 {
		if second[agent] != first[agent] {
			t.Errorf("%s: %d calls after a rescan, %d before", agent, second[agent], first[agent])
		}
	}

	statuses, err := st.ScanStatuses()
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]model.ScanStatus{}
	for _, s := range statuses {
		got[s.Agent] = s
	}
	for agent := range wantTier1 {
		if s, ok := got[agent]; !ok || s.Error != "" {
			t.Errorf("%s status %+v", agent, s)
		}
	}
}

// TestDBSourceRewritesOnlyChangedSessions checks a database is not re-stored
// whole when one session in it moves.
func TestDBSourceRewritesOnlyChangedSessions(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, ".hermes/state.db")
	placeDB(t, "hermes", path)
	st := newTestStore(t)
	clock := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	sc := tier1Scanner(t, st, home, func() time.Time { return clock })
	if err := sc.RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}

	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE sessions SET output_tokens = 900 WHERE id = 'herm-2'`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	later := time.Now().Add(time.Minute)
	_ = os.Chtimes(path, later, later)

	sink := &countingSink{SessionSink: st}
	sc.cfg.Sink = sink
	if err := sc.RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(sink.replaced) != 1 || sink.replaced[0] != "hermes:herm-2" {
		t.Errorf("replaced %v, want only the session that changed", sink.replaced)
	}
	tot, _ := st.Totals(context.Background(), store.Filter{Agents: []string{model.AgentHermes}})
	if tot.Calls != 2 {
		t.Errorf("%d hermes calls, want 2", tot.Calls)
	}

	// Unchanged database: not even opened.
	sink.replaced = nil
	if err := sc.RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(sink.replaced) != 0 {
		t.Errorf("an unchanged database rewrote %v", sink.replaced)
	}
}

func TestDBSourceErrorIsReportedOnItsAgent(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, ".zcode/cli/db/db.sqlite")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("this is not a database, but it is long enough to look like a file"), 0o644); err != nil {
		t.Fatal(err)
	}
	st := newTestStore(t)
	sc := tier1Scanner(t, st, home, time.Now)
	if err := sc.RunOnce(context.Background()); err == nil {
		t.Error("a corrupt database passed silently")
	}
	statuses, _ := st.ScanStatuses()
	for _, s := range statuses {
		if s.Agent == model.AgentZCode && s.Error == "" {
			t.Error("the failure is not on zcode's status")
		}
		if s.Agent == model.AgentHermes && s.Error != "" {
			t.Errorf("hermes carries another agent's error: %s", s.Error)
		}
	}
}

func TestProbeReadsWithoutStoring(t *testing.T) {
	home := tier1Home(t)
	pricer, _ := source.NewPricer("", "")
	for agent, want := range wantTier1 {
		res, err := Probe(home, "", agent, pricer)
		if err != nil {
			t.Fatalf("%s: %v", agent, err)
		}
		if res.Calls != want || !res.Unverified || len(res.Locations) == 0 || len(res.Errors) != 0 {
			t.Errorf("%s: %+v, want %d calls", agent, res, want)
		}
	}
	res, err := Probe(home, "", model.AgentOpencode, pricer)
	if err != nil || res.Unverified || len(res.Locations) != 0 {
		t.Errorf("opencode, not installed: %+v %v", res, err)
	}
	if _, err := Probe(home, "", "nonesuch", pricer); err == nil {
		t.Error("an unknown agent probed without error")
	}
}

// countingSink records which sessions were replaced.
type countingSink struct {
	SessionSink
	replaced []string
}

func (c *countingSink) ReplaceSession(s model.SessionWrite) error {
	c.replaced = append(c.replaced, s.UID)
	return c.SessionSink.ReplaceSession(s)
}

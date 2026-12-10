package source

import (
	"database/sql"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/tonym128/dashd/internal/model"
)

// copyTier1 copies testdata/tier1/<dir> into a temporary directory and
// returns the copy's root. Parsers read the copy, never the fixtures.
func copyTier1(t *testing.T, dir string) string {
	t.Helper()
	src := filepath.Join("testdata", "tier1", dir)
	dst := filepath.Join(t.TempDir(), dir)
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
		t.Fatalf("copy %s: %v", dir, err)
	}
	return dst
}

// tier1DB builds a SQLite database from testdata/tier1/<name>.sql.
func tier1DB(t *testing.T, name string) string {
	t.Helper()
	script, err := os.ReadFile(filepath.Join("testdata", "tier1", name+".sql"))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), name+".db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, stmt := range strings.Split(string(script), ";\n") {
		if strings.TrimSpace(stmt) == "" {
			continue
		}
		if _, err := db.Exec(stmt); err != nil {
			t.Fatalf("%s: %v\n%s", name, err, stmt)
		}
	}
	return path
}

// parseTwice parses a file from the start twice and checks the second read
// gives the same calls: the call keys are what make a rescan idempotent.
func parseTwice(t *testing.T, p Parser, path string) model.SessionWrite {
	t.Helper()
	pricer := testPricer(t)
	first, next, err := p.Parse(path, model.ScanState{}, pricer)
	if err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	if next.SessionUID == "" || next.SessionUID != first.UID {
		t.Errorf("state uid %q, session uid %q", next.SessionUID, first.UID)
	}
	second, _, err := p.Parse(path, model.ScanState{}, pricer)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(callKeys(first), callKeys(second)) {
		t.Errorf("call keys changed between reads: %v vs %v", callKeys(first), callKeys(second))
	}
	seen := map[string]bool{}
	for _, k := range callKeys(first) {
		if seen[k] {
			t.Errorf("duplicate call key %q", k)
		}
		seen[k] = true
	}
	if first.Agent != p.Agent() {
		t.Errorf("session agent %q, parser agent %q", first.Agent, p.Agent())
	}
	return first
}

func callKeys(s model.SessionWrite) []string {
	out := make([]string, 0, len(s.Calls))
	for _, c := range s.Calls {
		out = append(out, c.CallKey)
	}
	return out
}

type wantCall struct {
	model                   string
	in, out, cr, cw, reason int
}

func checkCalls(t *testing.T, s model.SessionWrite, want []wantCall) {
	t.Helper()
	if len(s.Calls) != len(want) {
		t.Fatalf("%s: %d calls, want %d: %+v", s.UID, len(s.Calls), len(want), s.Calls)
	}
	for i, w := range want {
		c := s.Calls[i]
		got := wantCall{c.Model, c.InputTokens, c.OutputTokens, c.CacheReadTokens, c.CacheWriteTokens, c.ReasoningTokens}
		if got != w {
			t.Errorf("%s call %d = %+v, want %+v", s.UID, i, got, w)
		}
		if c.Time.IsZero() {
			t.Errorf("%s call %d has no time", s.UID, i)
		}
	}
}

func TestCopilotPerCallRecords(t *testing.T) {
	root := copyTier1(t, "copilot")
	s := parseTwice(t, NewCopilotParser(), filepath.Join(root, "session-state/cop-sess-1/events.jsonl"))
	if s.UID != "copilot:cop-sess-1" || s.Project != "/home/testuser/project" {
		t.Errorf("uid %q project %q", s.UID, s.Project)
	}
	// The shutdown totals repeat the per-call records and must not be added.
	checkCalls(t, s, []wantCall{
		{"claude-sonnet-4.5", 1200, 300, 4000, 0, 50},
		{"gpt-5", 800, 200, 0, 0, 0},
	})
	if k := callKeys(s); k[0] != "req:call-a" || k[1] != "req:call-b" {
		t.Errorf("keys %v", k)
	}
	if s.Calls[0].CostUSD <= 0 {
		t.Error("a known model priced at zero")
	}
}

func TestCopilotShutdownTotalsWhenNoPerCallRecords(t *testing.T) {
	root := copyTier1(t, "copilot")
	s := parseTwice(t, NewCopilotParser(), filepath.Join(root, "session-state/cop-sess-2/events.jsonl"))
	// The checkpoint is a running total and is not counted.
	checkCalls(t, s, []wantCall{{"gpt-5", 3000, 600, 1000, 0, 0}})
}

func TestOpenClawReadsPiFormat(t *testing.T) {
	root := copyTier1(t, "openclaw")
	s := parseTwice(t, NewOpenClawParser(), filepath.Join(root, "agents/main/sessions/claw-sess-1.jsonl"))
	if s.Agent != model.AgentOpenClaw {
		t.Errorf("agent %q", s.Agent)
	}
	if len(s.Calls) != 1 || s.Calls[0].InputTokens != 2000 || s.Calls[0].OutputTokens != 150 {
		t.Errorf("calls %+v", s.Calls)
	}
	if NewPiParser().Agent() != model.AgentPi {
		t.Error("the OpenClaw parser changed pi's own agent")
	}
}

func TestGrokTurnUsage(t *testing.T) {
	root := copyTier1(t, "grok")
	s := parseTwice(t, NewGrokParser(), filepath.Join(root, "sessions/proj/grok-sess-1/updates.jsonl"))
	if s.UID != "grok:grok-sess-1" {
		t.Errorf("uid %q", s.UID)
	}
	// Input includes the cached part, which is split out.
	checkCalls(t, s, []wantCall{
		{"grok-4", 2000, 400, 3000, 0, 100},
		{"grok-4", 1000, 500, 5000, 0, 0},
	})
	if want := time.UnixMilli(1793966410000).UTC(); !s.Calls[0].Time.Equal(want) {
		t.Errorf("time %v, want %v", s.Calls[0].Time, want)
	}
}

func TestKimiNewAndOldFormats(t *testing.T) {
	root := copyTier1(t, "kimi")
	s := parseTwice(t, NewKimiParser(), filepath.Join(root, "sessions/grp1/kimi-sess-1/wire.jsonl"))
	// The session-scope record repeats the turn and is skipped; the model
	// comes from config.json with its provider prefix removed.
	checkCalls(t, s, []wantCall{
		{"kimi-k2", 1500, 250, 2500, 0, 0},
		{"kimi-k2-thinking", 700, 900, 3000, 100, 0},
	})
	old := parseTwice(t, NewKimiParser(), filepath.Join(root, "sessions/grp1/kimi-sess-2/wire.jsonl"))
	checkCalls(t, old, []wantCall{{"kimi-k2", 400, 80, 1200, 0, 0}})
	if got := old.Calls[0].Time; got.Unix() != 1793980003 || got.Nanosecond() != 500_000_000 {
		t.Errorf("fractional epoch seconds read as %v", got)
	}
	if old.UID != "kimi:kimi-sess-2" {
		t.Errorf("uid %q", old.UID)
	}
}

func TestKimiDefaultsAndAgentDirs(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sessions", "g", "s1", "agents", "helper", "wire.jsonl")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`{"type":"usage.record","usageScope":"turn","time":1793970005000,"usage":{"inputOther":10,"output":5}}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	s := parseTwice(t, NewKimiParser(), path)
	if s.UID != "kimi:s1:helper" {
		t.Errorf("uid %q", s.UID)
	}
	if len(s.Calls) != 1 || s.Calls[0].Model != kimiDefaultModel {
		t.Errorf("calls %+v", s.Calls)
	}
}

func TestQwenUsageMetadata(t *testing.T) {
	root := copyTier1(t, "qwen")
	s := parseTwice(t, NewQwenParser(), filepath.Join(root, "projects/-home-testuser-qwenproj/chats/qwen-sess-1.jsonl"))
	if s.UID != "qwen:qwen-sess-1" || s.Project != "/home/testuser/qwenproj" {
		t.Errorf("uid %q project %q", s.UID, s.Project)
	}
	checkCalls(t, s, []wantCall{{"qwen3-coder-plus", 2000, 600, 7000, 0, 200}})
}

func TestDSHRoutesUsageAndGenerations(t *testing.T) {
	root := copyTier1(t, "dsh")
	s := parseTwice(t, NewDSHParser(), filepath.Join(root, "sessions/20261107-abc/session.v2.jsonl"))
	if s.UID != "dsh:dsh-sess-1" || s.Project != "/home/testuser/dshproj" {
		t.Errorf("uid %q project %q", s.UID, s.Project)
	}
	checkCalls(t, s, []wantCall{
		{"deepseek-chat", 3000, 500, 2000, 0, 0},
		{"deepseek-reasoner", 1000, 400, 0, 0, 0}, // output from the total
		{"deepseek-chat", 4000, 300, 0, 0, 0},     // compaction names its model
	})

	seeded := parseTwice(t, NewDSHParser(), filepath.Join(root, "sessions/20261108-seed/session.jsonl"))
	// The parent's usage, replayed before the seed ended, is not this
	// session's.
	checkCalls(t, seeded, []wantCall{{"deepseek-chat", 700, 70, 0, 0, 0}})

	paths := []string{
		"/x/a/session.jsonl", "/x/a/session.v2.jsonl", "/x/a/session.v10.jsonl",
		"/x/b/session.jsonl", "/x/b/notes.jsonl", "/x/c/session.vx.jsonl", "/x/c/session.v.jsonl",
	}
	if got, want := NewestDSHGeneration(paths), []string{"/x/a/session.v10.jsonl", "/x/b/session.jsonl"}; !reflect.DeepEqual(got, want) {
		t.Errorf("newest generations %v, want %v", got, want)
	}
}

func TestDSHResumedReadKeepsTheRoute(t *testing.T) {
	root := copyTier1(t, "dsh")
	path := filepath.Join(root, "sessions/20261107-abc/session.v2.jsonl")
	p := NewDSHParser()
	pricer := testPricer(t)
	raw, _ := os.ReadFile(path)
	lines := strings.SplitAfter(string(raw), "\n")
	// Read the first three lines, then append the rest and resume.
	head := strings.Join(lines[:3], "")
	if err := os.WriteFile(path, []byte(head), 0o644); err != nil {
		t.Fatal(err)
	}
	_, st, err := p.Parse(path, model.ScanState{}, pricer)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	s, _, err := p.Parse(path, st, pricer)
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Calls) == 0 || s.Calls[0].Model != "deepseek-reasoner" {
		t.Errorf("resumed calls %+v, want the route set before the cursor", s.Calls)
	}
}

func TestClineFamilyTasks(t *testing.T) {
	root := copyTier1(t, "cline")
	task := filepath.Join(root, "globalStorage/saoudrizwan.claude-dev/tasks/1794200000000/ui_messages.json")
	s := parseTwice(t, NewClineParser(), task)
	if s.UID != "cline:1794200000000" {
		t.Errorf("uid %q", s.UID)
	}
	// The first request has no model of its own and takes the history's; the
	// second follows the modelInfo seen before it. Unparseable text is skipped.
	checkCalls(t, s, []wantCall{
		{"claude-opus-4-5", 1200, 300, 0, 800, 0},
		{"claude-sonnet-4-5", 200, 150, 2000, 0, 0},
	})

	roo := copyTier1(t, "roo")
	r := parseTwice(t, NewRooParser(), filepath.Join(roo, "tasks/roo-task-1/ui_messages.json"))
	checkCalls(t, r, []wantCall{{"claude-sonnet-4-5", 900, 100, 0, 0, 0}})
	if r.UID != "roo:roo-task-1" || NewKiloCodeParser().Agent() != model.AgentKilo {
		t.Errorf("uid %q", r.UID)
	}
}

func TestWholeFileHalfWrittenIsRetried(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t1", "ui_messages.json")
	_ = os.MkdirAll(filepath.Dir(path), 0o755)
	if err := os.WriteFile(path, []byte(`[{"ts":1,"say":"api_req_started"`), 0o644); err != nil {
		t.Fatal(err)
	}
	prev := model.ScanState{Path: path, Offset: 7}
	s, next, err := NewClineParser().Parse(path, prev, nil)
	if err != nil || len(s.Calls) != 0 || next != prev {
		t.Errorf("half-written: calls %d, state %+v, err %v", len(s.Calls), next, err)
	}
	if _, _, err := NewClineParser().Parse(filepath.Join(t.TempDir(), "missing.json"), prev, nil); err == nil {
		t.Error("a missing file read without error")
	}
}

func TestDroidSessionTotals(t *testing.T) {
	root := copyTier1(t, "droid")
	s := parseTwice(t, NewDroidParser(), filepath.Join(root, "sessions/-home-testuser-droidproj/droid-sess-1.settings.json"))
	if s.UID != "droid:droid-sess-1" || s.Project != "/home/testuser/droidproj" {
		t.Errorf("uid %q project %q", s.UID, s.Project)
	}
	checkCalls(t, s, []wantCall{{"claude-sonnet-4-5", 4000, 800, 20000, 1000, 200}})
}

func TestKiroTurns(t *testing.T) {
	root := copyTier1(t, "kiro")
	s := parseTwice(t, NewKiroParser(), filepath.Join(root, "sessions/cli/kiro-sess-1.json"))
	if s.UID != "kiro:kiro-sess-1" || s.Project != "/home/testuser/kiroproj" {
		t.Errorf("uid %q project %q", s.UID, s.Project)
	}
	// The turn without counts is left out, not estimated.
	checkCalls(t, s, []wantCall{
		{"claude-sonnet-4-5", 3000, 400, 0, 0, 0},
		{"claude-sonnet-4-5", 1000, 50, 0, 0, 0},
	})
}

func readDBTwice(t *testing.T, r DBReader, path string) map[string]model.SessionWrite {
	t.Helper()
	pricer := testPricer(t)
	first, err := r.ReadDB(path, pricer)
	if err != nil {
		t.Fatalf("%s: %v", r.Agent(), err)
	}
	second, err := r.ReadDB(path, pricer)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(first, second) {
		t.Errorf("%s: two reads of one database differ", r.Agent())
	}
	out := map[string]model.SessionWrite{}
	for _, s := range first {
		if s.Agent != r.Agent() {
			t.Errorf("session %s agent %q", s.UID, s.Agent)
		}
		out[s.UID] = s
	}
	return out
}

func TestGooseSessions(t *testing.T) {
	got := readDBTwice(t, NewGooseReader(), tier1DB(t, "goose"))
	s := got["goose:20261111_1"]
	if s.Project != "/home/testuser/gooseproj" {
		t.Errorf("project %q", s.Project)
	}
	checkCalls(t, s, []wantCall{{"claude-sonnet-4-5", 12000, 1500, 0, 0, 0}})
	if len(got["goose:20261111_2"].Calls) != 0 {
		t.Error("a session with no tokens produced a call")
	}
}

func TestHermesSessions(t *testing.T) {
	got := readDBTwice(t, NewHermesReader(), tier1DB(t, "hermes"))
	// Reasoning is inside output for Hermes, so it is split out, not added.
	checkCalls(t, got["hermes:herm-1"], []wantCall{{"claude-sonnet-4-5", 8000, 900, 30000, 2000, 300}})
	h2 := got["hermes:herm-2"]
	checkCalls(t, h2, []wantCall{{"gpt-5", 500, 100, 0, 0, 0}})
	if h2.Calls[0].Time.Unix() != 1794390000 {
		t.Errorf("an open session's time %v, want its start", h2.Calls[0].Time)
	}
}

func TestZCodeUsageRows(t *testing.T) {
	got := readDBTwice(t, NewZCodeReader(), tier1DB(t, "zcode"))
	s := got["zcode:zs-1"]
	if s.Project != "/home/testuser/zproj" {
		t.Errorf("project %q", s.Project)
	}
	// Input includes cache; the failed request is not counted.
	checkCalls(t, s, []wantCall{
		{"glm-4.6", 2000, 400, 3000, 0, 0},
		{"glm-4.6", 500, 100, 1000, 500, 0},
	})
}

func TestCursorBubbles(t *testing.T) {
	got := readDBTwice(t, NewCursorReader(), tier1DB(t, "cursor"))
	s := got["cursor:comp-1"]
	checkCalls(t, s, []wantCall{
		{"claude-4.5-sonnet", 7000, 350, 0, 0, 0},
		{"gpt-5", 2000, 100, 0, 0, 0},
	})
	if k := callKeys(s); k[0] != "bubble:b-ai-1" {
		t.Errorf("keys %v", k)
	}
}

func TestDBReadersToleratesOtherDatabases(t *testing.T) {
	// A database without the agent's tables reads as empty, not as an error:
	// a renamed or unrelated file at the same path should not fail the pass.
	for _, tc := range []struct {
		r     DBReader
		other string
	}{{NewHermesReader(), "cursor"}, {NewZCodeReader(), "goose"}, {NewCursorReader(), "zcode"}, {NewGooseReader(), "zcode"}} {
		r := tc.r
		got, err := r.ReadDB(tier1DB(t, tc.other), nil)
		if err != nil || len(got) != 0 {
			t.Errorf("%s on another agent's database: %d sessions, %v", r.Agent(), len(got), err)
		}
	}
	if _, err := NewGooseReader().ReadDB(filepath.Join(t.TempDir(), "nope", "x.db"), nil); err == nil {
		t.Error("a missing database read without error")
	}
}

func TestKiloCLIUsesOpenCodeLayout(t *testing.T) {
	p := NewKiloCLIParser(buildOpenCodeDB(t))
	if p.Agent() != model.AgentKilo {
		t.Fatalf("agent %q", p.Agent())
	}
	db, err := openReadOnly(p.DBPath)
	if err != nil {
		t.Fatal(err)
	}
	ids, err := OpenCodeSessionIDs(db)
	db.Close()
	if err != nil || len(ids) == 0 {
		t.Fatalf("ids %v, %v", ids, err)
	}
	sessions, states, err := p.ParseAll(ids, nil, testPricer(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range ids {
		if sessions[id].Agent != model.AgentKilo || !strings.HasPrefix(states[id].Path, "kilo:") {
			t.Errorf("%s: agent %q path %q", id, sessions[id].Agent, states[id].Path)
		}
	}
	bad := NewKiloCLIParser(filepath.Join(t.TempDir(), "missing.db"))
	if _, st, err := bad.Parse("s1", model.ScanState{}, nil); err == nil || st.Agent != model.AgentKilo {
		t.Errorf("missing db: state %+v err %v", st, err)
	}
}

func TestAnyTimeForms(t *testing.T) {
	for _, tc := range []struct {
		in   any
		want int64 // unix millis, 0 for zero
	}{
		{1793966410000.0, 1793966410000},
		{1793966410.5, 1793966410500},
		{"2026-11-05T12:00:00Z", time.Date(2026, 11, 5, 12, 0, 0, 0, time.UTC).UnixMilli()},
		{-5.0, 0},
		{nil, 0},
	} {
		got := anyTime(tc.in)
		if (tc.want == 0 && !got.IsZero()) || (tc.want != 0 && got.UnixMilli() != tc.want) {
			t.Errorf("anyTime(%v) = %v", tc.in, got)
		}
	}
	if _, ok := DSHGeneration("/x/session.v-1.jsonl"); ok {
		t.Error("negative generation accepted")
	}
	if !Unverified[model.AgentCursor] || Unverified[model.AgentClaude] {
		t.Error("unverified set is wrong")
	}
}

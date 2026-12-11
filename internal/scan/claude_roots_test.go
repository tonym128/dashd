package scan

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/tonym128/dashd/internal/model"
	"github.com/tonym128/dashd/internal/source"
	"github.com/tonym128/dashd/internal/store"
)

// claudeLog writes a one-call Claude Code session log.
func claudeLog(t *testing.T, path, session, msg string) {
	t.Helper()
	writeJSONL(t, path,
		`{"type":"user","sessionId":"`+session+`","cwd":"/tmp/p","timestamp":"2026-12-01T00:00:00Z","message":{"role":"user","content":"hi"}}`,
		`{"type":"assistant","sessionId":"`+session+`","cwd":"/tmp/p","timestamp":"2026-12-01T00:00:05Z","message":{"id":"`+msg+`","model":"claude-sonnet-4-5","usage":{"input_tokens":100,"output_tokens":50}}}`,
	)
}

func claudeSource(t *testing.T, home, configDir string) Source {
	t.Helper()
	for _, src := range func() []Source {
		t.Setenv("CLAUDE_CONFIG_DIR", configDir)
		s, _ := DefaultSources(home)
		return s
	}() {
		if src.Agent == model.AgentClaude {
			return src
		}
	}
	t.Fatal("no Claude source")
	return Source{}
}

func TestClaudeAltRoots(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("paths are written with forward slashes")
	}
	home := "/h"
	got := ClaudeAltRoots(home, " /a , ~/b,,")
	want := []string{"/a/projects", "/h/b/projects", "/h/.config/claude/projects"}
	if len(got) != len(want) {
		t.Fatalf("roots = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("roots = %v, want %v", got, want)
		}
	}
	if got := ClaudeAltRoots(home, ""); len(got) != 1 || got[0] != "/h/.config/claude/projects" {
		t.Fatalf("no config dir: roots = %v", got)
	}
}

// Logs Claude Code writes under ~/.config/claude or CLAUDE_CONFIG_DIR are
// found, as well as those under ~/.claude.
func TestClaudeLogsFoundInEveryConfigDir(t *testing.T) {
	home := t.TempDir()
	custom := t.TempDir()
	claudeLog(t, filepath.Join(home, ".claude/projects/p/a.jsonl"), "s-a", "m-a")
	claudeLog(t, filepath.Join(home, ".config/claude/projects/p/b.jsonl"), "s-b", "m-b")
	claudeLog(t, filepath.Join(custom, "projects/p/c.jsonl"), "s-c", "m-c")

	paths, err := discover(claudeSource(t, home, custom))
	if err != nil {
		t.Fatal(err)
	}
	if len(paths) != 3 {
		t.Fatalf("found %d logs, want 3: %v", len(paths), paths)
	}
}

// A config directory that is the same tree as another, by a link or by
// CLAUDE_CONFIG_DIR naming ~/.claude, is read once, so no call is counted
// twice.
func TestClaudeSameTreeReadOnce(t *testing.T) {
	home := t.TempDir()
	claudeLog(t, filepath.Join(home, ".claude/projects/p/a.jsonl"), "s-a", "m-a")
	if err := os.MkdirAll(filepath.Join(home, ".config"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(home, ".claude"), filepath.Join(home, ".config", "claude")); err != nil {
		t.Skipf("cannot make a link here: %v", err)
	}
	src := claudeSource(t, home, filepath.Join(home, ".claude"))

	paths, err := discover(src)
	if err != nil {
		t.Fatal(err)
	}
	if len(paths) != 1 || paths[0] != filepath.Join(home, ".claude/projects/p/a.jsonl") {
		t.Fatalf("found %v, want only the ~/.claude path", paths)
	}

	st := newTestStore(t)
	pricer, err := source.NewPricer("", "")
	if err != nil {
		t.Fatal(err)
	}
	sc := New(Config{Store: st, Pricer: pricer, Logger: testLogger(), Sources: []Source{src}})
	for i := 0; i < 2; i++ {
		if err := sc.RunOnce(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	totals, err := st.Totals(context.Background(), store.Filter{})
	if err != nil {
		t.Fatal(err)
	}
	if totals.Calls != 1 || totals.Sessions != 1 {
		t.Fatalf("calls = %d, sessions = %d, want 1 and 1", totals.Calls, totals.Sessions)
	}
}

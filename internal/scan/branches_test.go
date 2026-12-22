package scan

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/tonym128/dashd/internal/model"
	"github.com/tonym128/dashd/internal/source"
)

// Branch names can say what somebody is working on, so without -git they are
// dropped before they reach the database or a server.
func TestBranchesAreKeptOnlyWhenAskedFor(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "s.jsonl")
	writeJSONL(t, path,
		`{"type":"assistant","sessionId":"s","cwd":"/w","gitBranch":"feat/a","timestamp":"2026-05-01T00:00:05Z","message":{"id":"m1","model":"claude-sonnet-4-5","usage":{"input_tokens":1,"output_tokens":5}}}`,
		`{"type":"assistant","sessionId":"s","cwd":"/w","gitBranch":"feat/b","timestamp":"2026-05-01T00:01:05Z","message":{"id":"m2","model":"claude-sonnet-4-5","usage":{"input_tokens":1,"output_tokens":5}}}`,
	)
	for keep, want := range map[bool]string{false: ",", true: "feat/a,feat/b"} {
		st := newTestStore(t)
		sc := newScanner(t, st, root)
		sc.cfg.Branches = keep
		sc.cfg.Sources = []Source{{Agent: model.AgentClaude, Root: root, Ext: ".jsonl", Recurse: true,
			parserFor: func() source.Parser { return source.NewClaudeParser() }}}
		if err := sc.RunOnce(context.Background()); err != nil {
			t.Fatal(err)
		}
		var got string
		if err := st.DB().QueryRow(`SELECT group_concat(branch) FROM (SELECT branch FROM call ORDER BY ts)`).Scan(&got); err != nil || got != want {
			t.Errorf("branches kept %v: stored %q, want %q (%v)", keep, got, want, err)
		}
	}
}

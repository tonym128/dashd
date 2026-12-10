package scan

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/tonym128/dashd/internal/model"
	"github.com/tonym128/dashd/internal/source"
	"github.com/tonym128/dashd/internal/store"
)

// TestClaudeSubagentsCompactionsAndToolUses scans a Claude Code session with a
// subagent beside it, the layout Claude Code writes
// (<session>/subagents/agent-<id>.jsonl plus .meta.json), and checks that the
// subagent's session is linked to its parent with its type, that its calls
// carry the type, that a compaction marks the call after it, and that tool
// uses are counted per response.
func TestClaudeSubagentsCompactionsAndToolUses(t *testing.T) {
	root := t.TempDir()
	sid := "11111111-2222-3333-4444-555555555555"
	usage := `"usage":{"input_tokens":10,"cache_read_tokens":0,"output_tokens":5}`
	writeJSONL(t, filepath.Join(root, "proj", sid+".jsonl"),
		`{"type":"assistant","sessionId":"`+sid+`","cwd":"/p","timestamp":"2026-11-01T00:00:01Z","message":{"id":"m1","model":"claude-sonnet-4-5",`+usage+`,"content":[{"type":"tool_use","id":"t1","name":"Read"},{"type":"tool_use","id":"t2","name":"Grep"}]}}`,
		`{"type":"system","subtype":"compact_boundary","sessionId":"`+sid+`","timestamp":"2026-11-01T00:00:02Z","compactMetadata":{"preTokens":1000}}`,
		`{"type":"assistant","sessionId":"`+sid+`","cwd":"/p","timestamp":"2026-11-01T00:00:03Z","message":{"id":"m2","model":"claude-sonnet-4-5",`+usage+`}}`,
		`{"type":"assistant","sessionId":"`+sid+`","cwd":"/p","timestamp":"2026-11-01T00:00:04Z","message":{"id":"m3","model":"claude-sonnet-4-5",`+usage+`}}`)
	sub := filepath.Join(root, "proj", sid, "subagents", "agent-abc.jsonl")
	writeJSONL(t, sub,
		`{"type":"assistant","isSidechain":true,"agentId":"abc","sessionId":"`+sid+`","cwd":"/p","timestamp":"2026-11-01T00:00:02Z","message":{"id":"s1","model":"claude-sonnet-4-5","usage":{"input_tokens":20,"output_tokens":5}}}`)
	if err := os.WriteFile(filepath.Join(root, "proj", sid, "subagents", "agent-abc.meta.json"),
		[]byte(`{"agentType":"Explore","description":"never stored"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	st := newTestStore(t)
	p, err := source.NewFallbackPricer()
	if err != nil {
		t.Fatal(err)
	}
	sc := New(Config{Store: st, Pricer: p, Logger: testLogger(), Sources: []Source{{
		Agent: model.AgentClaude, Root: root, Ext: ".jsonl", Recurse: true,
		parserFor: func() source.Parser { return source.NewClaudeParser() }}}})
	ctx := context.Background()
	if err := sc.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}

	child, ok, err := st.Session(ctx, "agent-abc")
	if err != nil || !ok {
		t.Fatalf("subagent session: ok=%v err=%v", ok, err)
	}
	if child.ParentUID != sid || child.Subagent != "Explore" {
		t.Errorf("subagent session parent=%q type=%q, want %q and Explore", child.ParentUID, child.Subagent, sid)
	}
	kids, err := st.SessionChildren(ctx, sid)
	if err != nil || len(kids) != 1 || kids[0].UID != "agent-abc" {
		t.Fatalf("children of the parent = %+v, %v", kids, err)
	}

	calls, err := st.SessionCalls(ctx, sid)
	if err != nil || len(calls) != 3 {
		t.Fatalf("parent calls = %d, %v", len(calls), err)
	}
	if calls[0].ToolUses != 2 || calls[0].Compacted {
		t.Errorf("first call: tool uses %d compacted %v, want 2 and false", calls[0].ToolUses, calls[0].Compacted)
	}
	if !calls[1].Compacted || calls[2].Compacted {
		t.Errorf("compaction flags = %v %v, want only the call after the marker", calls[1].Compacted, calls[2].Compacted)
	}
	subCalls, err := st.SessionCalls(ctx, "agent-abc")
	if err != nil || len(subCalls) != 1 || subCalls[0].Subagent != "Explore" {
		t.Fatalf("subagent calls = %+v, %v", subCalls, err)
	}

	stats, err := st.Subagents(ctx, store.Filter{})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]int{}
	for _, s := range stats {
		got[s.Subagent] = s.Calls
	}
	if got[""] != 3 || got["Explore"] != 1 || len(got) != 2 {
		t.Errorf("subagent split = %v, want 3 main calls and 1 Explore", got)
	}

	// A second scan of unchanged logs changes nothing, and the link survives.
	if err := sc.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if child, _, _ = st.Session(ctx, "agent-abc"); child.ParentUID != sid {
		t.Errorf("parent link lost on rescan: %q", child.ParentUID)
	}
	// An appended line keeps the link and the type on the new call.
	appendTo(t, sub, `{"type":"assistant","isSidechain":true,"agentId":"abc","sessionId":"`+sid+`","timestamp":"2026-11-01T00:00:05Z","message":{"id":"s2","model":"claude-sonnet-4-5","usage":{"input_tokens":20,"output_tokens":5}}}`)
	if err := sc.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	subCalls, _ = st.SessionCalls(ctx, "agent-abc")
	if len(subCalls) != 2 || subCalls[1].Subagent != "Explore" {
		t.Errorf("after append: %+v", subCalls)
	}
}

package source

import (
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/tonym128/dashd/internal/model"
)

// GeminiParser reads Gemini CLI logs.
//
// Two things differ from every other agent here. Its "input" figure is inclusive
// of cached tokens, so the input bucket is the net after subtracting cache reads
// rather than a separate figure to add. And its session header and bookkeeping
// records share the file with the turns, so records without a token block must
// be skipped explicitly: treating them as turns aborted the rest of the file and
// silently discarded whole sessions.
func NewGeminiParser() Parser {
	return &jsonlParser{
		agent: model.AgentGemini,
		// Gemini records no working directory in the session log itself, so the
		// project is recovered from the history directory it mirrors the session
		// layout into. Without this every Gemini session files itself under an
		// empty project and the per-project rollups silently lose that agent.
		projectFrom: geminiProjectForPath,
		uidFrom: func(recs []record) string {
			for _, r := range recs {
				if r.Data == nil {
					continue
				}
				if id := str(r.Data, "sessionId"); id != "" {
					return id
				}
			}
			return ""
		},
		consume: consumeGemini,
	}
}

// geminiProjectForPath recovers the working directory for one Gemini session.
//
// The log lives at <root>/<project>/chats/session-*.jsonl and the history
// directory mirrors that as <home>/.gemini/history/<project>/.project_root.
func geminiProjectForPath(path string) string {
	// .../<project>/chats/<file>.jsonl
	dir := filepath.Dir(path)
	if filepath.Base(dir) != "chats" {
		return ""
	}
	project := filepath.Base(filepath.Dir(dir))
	if project == "" || project == "." || project == string(filepath.Separator) {
		return ""
	}
	// os.UserHomeDir rather than os.Getenv("HOME"): HOME is a Unix convention
	// and is normally unset on Windows, so the join produced a CWD-relative
	// ".gemini\history\..." that no installation has — the lookup failed and
	// every Gemini session filed itself under its directory name instead of its
	// working directory. Same call, and the same error handling, as
	// internal/web/sources.go.
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return project
	}
	root := filepath.Join(home, ".gemini", "history", project, ".project_root")
	data, err := os.ReadFile(root)
	if err != nil {
		// No history entry: the project name is the best available label, and is
		// better than grouping every Gemini session under "".
		return project
	}
	if root := strings.TrimSpace(string(data)); root != "" {
		return root
	}
	return project
}

func consumeGemini(b *sessionBuilder, rec record, ctx *parseCtx) error {
	d := rec.Data
	// Gemini uses startTime on the header and timestamp elsewhere.
	ts := parseTime(d["timestamp"])
	if ts.IsZero() {
		ts = parseTime(d["startTime"])
	}
	typ := str(d, "type")

	if typ == "user" {
		b.observeTime(tsStr(ts))
		if !ts.IsZero() {
			ctx.lastRequest = ts
		}
		return nil
	}
	if typ != "gemini" {
		return nil
	}

	tokens, _ := d["tokens"].(map[string]any)
	if len(tokens) == 0 {
		// Header or bookkeeping record, not a turn.
		return nil
	}

	cacheRead := num(tokens, "cached")
	rawInput := num(tokens, "input")
	input := rawInput - cacheRead
	if input < 0 {
		input = 0
	}
	generated := num(tokens, "output")
	cacheWrite := num(tokens, "cacheWrite")
	// Google bills thinking at the output rate and reports it alongside the
	// generated count rather than inside it, so it is itemised out for display
	// and the whole generated count is billed below.
	visible, reasoning := visibleOutput(generated, num(tokens, "thoughtsTokenCount"))

	llmSeconds := 0.0
	if !ts.IsZero() && !ctx.lastRequest.IsZero() {
		if delta := ts.Sub(ctx.lastRequest).Seconds(); delta > 0 && delta < 300 {
			llmSeconds = delta
		}
	}
	ctx.lastRequest = time.Time{}

	for _, tc := range asSlice(d["toolCalls"]) {
		t := asMap(tc)
		name := str(t, "name")
		if name == "" {
			name = "tool"
		}
		b.addTool(model.ToolCall{Tool: name, Time: ts})
	}

	modelName := str(d, "model")
	if modelName == "" {
		modelName = "unknown"
	}
	c := model.Call{
		Model:            modelName,
		Time:             ts,
		InputTokens:      int(input),
		OutputTokens:     int(visible),
		CacheReadTokens:  int(cacheRead),
		CacheWriteTokens: int(cacheWrite),
		ReasoningTokens:  int(reasoning),
		LLMSeconds:       llmSeconds,
	}
	if id := str(d, "id"); id != "" {
		c.CallKey = "msg:" + id
	}
	priceGenerated(ctx.pricer, &c, int(generated))
	b.addCall(c)
	b.observeTime(tsStr(ts))
	return nil
}

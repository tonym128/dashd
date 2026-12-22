package source

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/tonym128/dashd/internal/model"
)

// ClaudeParser reads Claude Code logs.
//
// Usage sits under message.usage. Anthropic's input_tokens excludes the cache
// buckets, so the four components are summed rather than subtracted — which is
// the opposite convention to Gemini's, and the reason each parser is explicit
// about it. Anthropic also reports extended thinking as part of output_tokens
// rather than separately, so the thinking block is split back out here for the
// cost breakdown while the whole generated count is still billed.
func NewClaudeParser() Parser {
	return &jsonlParser{
		agent: model.AgentClaude,
		uidFrom: func(recs []record) string {
			return ""
		},
		consume: consumeClaude,
	}
}

func consumeClaude(b *sessionBuilder, rec record, ctx *parseCtx) error {
	d := rec.Data
	ts := parseTime(d["timestamp"])
	b.observeTime(tsStr(ts))
	if id := str(d, "sessionId"); id != "" && b.uid == "" {
		b.uid = id
	}
	if cwd := str(d, "cwd"); cwd != "" {
		b.setProject(cwd)
	}

	typ := str(d, "type")
	if typ == "user" && !ts.IsZero() {
		ctx.lastRequest = ts
	}
	if typ == "system" && str(d, "subtype") == "compact_boundary" {
		ctx.compacted = true
	}
	// A subagent's log lives beside its parent's, under
	// <session>/subagents/agent-<id>.jsonl, and repeats the parent's
	// sessionId on every line.
	if boolOf(d["isSidechain"]) && str(d, "agentId") != "" && b.parentUID == "" {
		if parent := str(d, "sessionId"); parent != "" && parent != b.uid {
			b.parentUID = parent
			b.subagent = claudeSubagentType(ctx.path)
		}
	}

	// A user record carrying tool results closes a turn.
	//
	// The result completes the row its tool_use opened rather than adding a
	// second one: each tool call was once stored twice, by name and again as
	// an anonymous "tool" row holding the error flag. The row takes the
	// result's time, because the tool rollup charges a tool to the first call
	// at or after it, and that is the call that read the result.
	if typ == "user" {
		msg := asMap(d["message"])
		for _, item := range asSlice(msg["content"]) {
			it := asMap(item)
			if str(it, "type") != "tool_result" {
				continue
			}
			id := str(it, "tool_use_id")
			isErr := boolOf(it["is_error"])
			if i, ok := ctx.claudeTools[id]; ok && id != "" {
				t := &b.toolCalls[i]
				if !t.Time.IsZero() && !ts.IsZero() {
					if secs := ts.Sub(t.Time).Seconds(); secs > 0 {
						t.Seconds = secs
					}
				}
				if !ts.IsZero() {
					t.Time = ts
				}
				t.IsError = isErr
			} else if id != "" {
				// The tool_use was consumed by an earlier pass. The empty name
				// tells the store to keep the one that pass recorded.
				b.addTool(model.ToolCall{CallKey: "tool:" + id, Time: ts, IsError: isErr})
			} else {
				b.addTool(model.ToolCall{Tool: "tool", Time: ts, IsError: isErr})
			}
			ctx.lastRequest = ts
		}
		return nil
	}
	if typ != "assistant" {
		return nil
	}

	msg := asMap(d["message"])
	// Claude Code writes a refused request as a synthetic message.
	if boolOf(d["isApiErrorMessage"]) && str(d, "error") == "rate_limit" && !ts.IsZero() {
		detail := ""
		for _, item := range asSlice(msg["content"]) {
			if text := str(asMap(item), "text"); text != "" {
				detail = text
				break
			}
		}
		if r := []rune(detail); len(r) > 200 {
			detail = string(r[:200])
		}
		b.rateLimits = append(b.rateLimits, model.RateLimit{Time: ts, Detail: detail})
	}
	modelName := str(msg, "model")
	if modelName == "<synthetic>" || modelName == "" {
		return nil
	}
	usage := asMap(msg["usage"])
	if len(usage) == 0 {
		return nil
	}
	content := asSlice(msg["content"])

	for _, item := range content {
		it := asMap(item)
		if str(it, "type") != "tool_use" {
			continue
		}
		t := model.ToolCall{Tool: str(it, "name"), Time: ts}
		if id := str(it, "id"); id != "" {
			t.CallKey = "tool:" + id
			if ctx.claudeTools == nil {
				ctx.claudeTools = map[string]int{}
			}
			ctx.claudeTools[id] = len(b.toolCalls)
		}
		b.addTool(t)
	}

	// A later content block of a response already seen: same usage, so it is
	// the same call. Only its blocks are new, and only a thinking block among
	// them changes anything.
	msgID := str(msg, "id")
	if i, ok := ctx.claudeCalls[msgID]; ok && msgID != "" {
		ctx.claudeContent[msgID] = append(ctx.claudeContent[msgID], content...)
		c := &b.calls[i]
		c.ToolUses = countToolUses(ctx.claudeContent[msgID])
		generated := fillClaudeUsage(c, usage, ctx.claudeContent[msgID])
		c.TotalTokens = c.InputTokens + c.OutputTokens + c.CacheReadTokens +
			c.CacheWriteTokens + c.ReasoningTokens
		priceGenerated(ctx.pricer, c, generated)
		return nil
	}

	llmSeconds := 0.0
	if !ts.IsZero() && !ctx.lastRequest.IsZero() {
		if delta := ts.Sub(ctx.lastRequest).Seconds(); delta > 0 && delta < 600 {
			llmSeconds = delta
		}
	}
	ctx.lastRequest = time.Time{}

	c := model.Call{Model: modelName, Time: ts, LLMSeconds: llmSeconds,
		ToolUses: countToolUses(content), Compacted: ctx.compacted, Branch: str(d, "gitBranch")}
	ctx.compacted = false
	generated := fillClaudeUsage(&c, usage, content)
	// Keyed by the response, not the line: every content block of one response
	// is a line of its own carrying the same usage, and keying by line uuid
	// counted a response once per block. The uuid remains the fallback for a
	// log without message ids.
	if msgID != "" {
		c.CallKey = "msg:" + msgID
	} else if id := str(d, "uuid"); id != "" {
		c.CallKey = "msg:" + id
	}
	// The whole generated count is billed at the output rate, thinking included,
	// so the cost is unchanged by the split in fillClaudeUsage.
	priceGenerated(ctx.pricer, &c, generated)
	n := len(b.calls)
	b.addCall(c)
	if msgID != "" && len(b.calls) > n {
		if ctx.claudeCalls == nil {
			ctx.claudeCalls = map[string]int{}
			ctx.claudeContent = map[string][]any{}
		}
		ctx.claudeCalls[msgID] = n
		ctx.claudeContent[msgID] = append([]any(nil), content...)
	}
	return nil
}

// fillClaudeUsage sets a call's token counts from a usage block and returns the
// whole generated count, which is what is billed at the output rate.
func fillClaudeUsage(c *model.Call, usage map[string]any, content []any) int {
	input := num(usage, "input_tokens")
	generated := num(usage, "output_tokens")
	cacheRead := num(usage, "cache_read_input_tokens")
	// cache_creation_input_tokens is the aggregate; the per-window breakdown
	// underneath it must not also be added, or cache writes double count.
	cacheWrite := num(usage, "cache_creation_input_tokens")
	// The breakdown is still read, for one thing only: how much of the total
	// was written with a one-hour lifetime, which bills at a higher rate.
	// Claude Code writes the one-hour kind.
	cacheWrite1h := num(asMap(usage["cache_creation"]), "ephemeral_1h_input_tokens")

	// Anthropic bills extended thinking at the output rate and folds it into
	// output_tokens rather than reporting it separately, so without this split
	// a thinking-heavy session shows one large output line item and the actual
	// driver of the spend is invisible.
	visible, reasoning := visibleOutput(generated, claudeReasoning(usage, content))

	c.InputTokens = int(input)
	c.OutputTokens = int(visible)
	c.CacheReadTokens = int(cacheRead)
	c.CacheWriteTokens = int(cacheWrite)
	c.CacheWrite1hTokens = int(min(cacheWrite1h, cacheWrite))
	c.ReasoningTokens = int(reasoning)
	return int(generated)
}

// charsPerToken is the usual English-text ratio, used only to size a thinking
// block that arrived as text. It is an estimate and is labelled as one wherever
// it is reported.
const charsPerToken = 4

// claudeReasoning returns how many of a Claude Code call's generated tokens were
// extended thinking.
//
// Anthropic's usage block has no reasoning field — thinking is billed as output
// and appears only as a `thinking` content block — so the count has to come from
// somewhere else, in this order of preference:
//
//   - an explicit usage field, if a version ever adds one (checked under every
//     spelling seen across providers rather than assuming one);
//   - otherwise the size of the thinking text, divided by a standard
//     characters-per-token ratio.
//
// Both paths are best-effort. A record with neither yields 0, which shows as
// "no reasoning" rather than as a fabricated number, and visibleOutput clamps the
// result to the generated count that contains it.
func claudeReasoning(usage map[string]any, content []any) int64 {
	for _, key := range []string{
		"reasoning_tokens", "thinking_tokens", "output_reasoning_tokens",
	} {
		if v := num(usage, key); v > 0 {
			return v
		}
	}
	// Some builds nest the split one level down.
	for _, key := range []string{"output_tokens_details", "output_tokens_detail", "completion_tokens_details"} {
		details := asMap(usage[key])
		for _, sub := range []string{"reasoning_tokens", "thinking_tokens"} {
			if v := num(details, sub); v > 0 {
				return v
			}
		}
	}

	var chars int64
	for _, item := range content {
		it := asMap(item)
		switch str(it, "type") {
		case "thinking", "reasoning":
			chars += int64(len(str(it, "thinking"))) + int64(len(str(it, "reasoning")))
		case "redacted_thinking":
			// The body is withheld by design, so only its shape is known. It is
			// still thinking, so it counts, but the count is a floor.
			chars += int64(len(str(it, "data")))
		}
	}
	return chars / charsPerToken
}

// countToolUses counts the tool_use blocks in a response's content.
func countToolUses(content []any) int {
	n := 0
	for _, item := range content {
		if str(asMap(item), "type") == "tool_use" {
			n++
		}
	}
	return n
}

// claudeSubagentType reads a subagent's type from the agent-<id>.meta.json
// Claude Code writes beside its log. Only the type is read: the description
// and prompt it also holds are never stored. "subagent" when it is missing.
func claudeSubagentType(logPath string) string {
	const fallback = "subagent"
	if logPath == "" {
		return fallback
	}
	raw, err := os.ReadFile(strings.TrimSuffix(logPath, filepath.Ext(logPath)) + ".meta.json")
	if err != nil || len(raw) > 1<<20 {
		return fallback
	}
	var meta struct {
		AgentType string `json:"agentType"`
	}
	if json.Unmarshal(raw, &meta) != nil {
		return fallback
	}
	t := strings.TrimSpace(meta.AgentType)
	if t == "" || len(t) > 64 {
		return fallback
	}
	return t
}

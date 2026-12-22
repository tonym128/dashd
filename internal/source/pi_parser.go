package source

import (
	"time"

	"github.com/tonym128/dashd/internal/model"
)

// PiParser reads pi and omp session logs.
//
// The format is a `session` header record followed by `message` records. Usage
// lives on the assistant message, and the response time for a call is measured
// from the preceding user message or tool result — the same definition the rest
// of the dashboard uses for "how long did a response take".
func NewPiParser() Parser {
	return &jsonlParser{
		agent: model.AgentPi,
		uidFrom: func(recs []record) string {
			for _, r := range recs {
				if r.Data == nil || str(r.Data, "type") != "session" {
					continue
				}
				if id := str(r.Data, "id"); id != "" {
					return id
				}
			}
			return ""
		},
		projectFrom: func(path string) string {
			return projectFromSessionRecord(path)
		},
		consume: consumePi,
	}
}

func consumePi(b *sessionBuilder, rec record, ctx *parseCtx) error {
	d := rec.Data
	ts := parseTime(d["timestamp"])
	switch str(d, "type") {
	case "session":
		b.setProject(str(d, "cwd"))
		b.observeTime(tsStr(ts))
		return nil
	case "message":
	default:
		return nil
	}

	msg := asMap(d["message"])
	role := str(msg, "role")
	content := asSlice(msg["content"])

	// A tool result closes the previous turn and opens a new request window.
	for _, item := range content {
		it := asMap(item)
		switch str(it, "type") {
		case "toolCall", "tool_call":
			id := str(it, "id")
			if id == "" {
				id = str(it, "toolCallId")
			}
			name := str(it, "name")
			if name == "" {
				name = "tool"
			}
			ctx.pendingToolCalls[id] = pendingTool{name: name, ts: ts}
		case "toolResult", "tool_result":
			id := str(it, "toolCallId")
			if id == "" {
				id = str(it, "id")
			}
			pending, ok := ctx.pendingToolCalls[id]
			if !ok {
				pending = pendingTool{name: "tool"}
			}
			isErr := str(it, "isError") == "true" || boolOf(it["isError"])
			b.addTool(model.ToolCall{
				Tool:    pending.name,
				Time:    ts,
				Seconds: span(it, "startTime", "endTime"),
				IsError: isErr,
			})
			ctx.lastRequest = ts
		case "text":
			// User prose: opens a new request window.
			if role == "user" {
				ctx.lastRequest = ts
			}
		}
	}
	if role == "user" && !ts.IsZero() {
		ctx.lastRequest = ts
	}

	usage := asMap(msg["usage"])
	if len(usage) == 0 {
		return nil
	}
	model_ := str(msg, "model")
	if model_ == "" {
		model_ = "unknown"
	}

	// pi reports input and output; some builds add cache and reasoning splits.
	input := num(usage, "input")
	if input == 0 {
		input = num(usage, "inputTokens")
	}
	output := num(usage, "output")
	if output == 0 {
		output = num(usage, "outputTokens")
	}
	cacheRead := num(usage, "cacheRead")
	cacheRead += num(usage, "cacheReadInputTokens")
	cacheWrite := num(usage, "cacheWrite")
	reasoning := num(usage, "reasoning")

	// Reasoning is a slice of the reported output rather than an addition to it,
	// so it is itemised out for display and the whole generated count is billed
	// below. Splitting it out and then billing only the remainder is the bug
	// this replaced: pi's own record with input 1800 / output 1900 / reasoning
	// 640 stored $0.0369 where $0.0465 is correct — 20.6% under.
	visible, reasoningOut := visibleOutput(output, reasoning)

	llmSeconds := 0.0
	if !ts.IsZero() && !ctx.lastRequest.IsZero() {
		if delta := ts.Sub(ctx.lastRequest).Seconds(); delta > 0 && delta < 600 {
			llmSeconds = delta
		}
	}
	ctx.lastRequest = time.Time{}

	c := model.Call{
		Model:            model_,
		Time:             ts,
		InputTokens:      int(input),
		OutputTokens:     int(visible),
		CacheReadTokens:  int(cacheRead),
		CacheWriteTokens: int(cacheWrite),
		ReasoningTokens:  int(reasoningOut),
		LLMSeconds:       llmSeconds,
	}
	if id := str(d, "id"); id != "" {
		c.CallKey = "msg:" + id
	}
	// The whole generated count is billed at the output rate, thinking included,
	// so the split above is a display change and not a billing one.
	priceGenerated(ctx.pricer, &c, int(output))
	b.addCall(c)
	b.observeTime(tsStr(ts))
	return nil
}

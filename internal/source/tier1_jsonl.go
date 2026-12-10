package source

import (
	"bufio"
	"bytes"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/tonym128/dashd/internal/model"
)

// The Tier 1 agents that write JSON lines: GitHub Copilot CLI, OpenClaw, Grok
// Build, Kimi Code, Qwen Code and DeepSeek Harness.
//
// UNVERIFIED: these were written from public documentation and other
// trackers' parsers, not against real installs. Each agent is listed in
// Unverified until a user confirms it with `dashd doctor -probe <agent>`.

// anyTime reads a timestamp written as RFC 3339 text, epoch seconds (integer
// or fractional) or epoch milliseconds.
func anyTime(v any) time.Time {
	switch t := v.(type) {
	case float64:
		if t <= 0 || math.IsNaN(t) || math.IsInf(t, 0) {
			return time.Time{}
		}
		if t < 1e11 {
			sec, frac := math.Modf(t)
			return time.Unix(int64(sec), int64(frac*1e9)).UTC()
		}
		return time.UnixMilli(int64(t)).UTC()
	case json.Number:
		f, err := t.Float64()
		if err != nil {
			return time.Time{}
		}
		return anyTime(f)
	}
	return parseTime(v)
}

// parentDir is the name of the directory a file is in, for agents that write
// every session to a file of the same name inside a directory named after it.
func parentDir(path string) string {
	return filepath.Base(filepath.Dir(path))
}

// ---------------------------------------------------------------- Copilot CLI

// NewCopilotParser reads GitHub Copilot CLI's session state,
// ~/.copilot/session-state/<session>/events.jsonl.
//
// Current builds write a session.usage_record event per model call. Older
// builds wrote only per-model running totals, in session.usage_checkpoint and
// a final session.shutdown; for those the shutdown totals become one call per
// model when the session ends. Checkpoints are not read, because adding them
// up would count the same tokens again at every checkpoint.
func NewCopilotParser() Parser {
	return &jsonlParser{
		agent:       model.AgentCopilot,
		uidFromPath: func(path string) string { return model.AgentCopilot + ":" + parentDir(path) },
		consume:     consumeCopilot,
	}
}

func consumeCopilot(b *sessionBuilder, rec record, ctx *parseCtx) error {
	d := rec.Data
	ts := anyTime(d["timestamp"])
	data := asMap(d["data"])
	switch str(d, "type") {
	case "session.start":
		ctxMap := asMap(data["context"])
		b.setProject(firstNonEmpty(str(ctxMap, "cwd"), str(data, "cwd")))
	case "session.usage_record":
		u := asMap(data["usage"])
		if len(u) == 0 {
			return nil
		}
		c := copilotCall(str(u, "model"), u, ts)
		if id := firstNonEmpty(str(u, "apiCallId"), str(u, "serviceRequestId"), str(d, "id")); id != "" {
			c.CallKey = "req:" + id
		}
		generated := c.OutputTokens + c.ReasoningTokens
		priceGenerated(ctx.pricer, &c, generated)
		b.addCall(c)
	case "session.shutdown":
		if fileContains(ctx.path, "session.usage_record") {
			return nil // per-call records already counted every call
		}
		for name, raw := range asMap(data["modelMetrics"]) {
			u := asMap(asMap(raw)["usage"])
			if len(u) == 0 {
				continue
			}
			c := copilotCall(name, u, ts)
			c.CallKey = "total:" + name
			priceGenerated(ctx.pricer, &c, c.OutputTokens+c.ReasoningTokens)
			b.addCall(c)
		}
	}
	return nil
}

// copilotCall reads Copilot's usage counts. Reasoning is reported beside
// output, not inside it, and is billed as output.
func copilotCall(modelName string, u map[string]any, ts time.Time) model.Call {
	if modelName == "" {
		modelName = "unknown"
	}
	return model.Call{
		Model: modelName, Time: ts,
		InputTokens:      int(num(u, "inputTokens")),
		OutputTokens:     int(num(u, "outputTokens")),
		CacheReadTokens:  int(num(u, "cacheReadTokens")),
		CacheWriteTokens: int(num(u, "cacheWriteTokens")),
		ReasoningTokens:  int(num(u, "reasoningTokens")),
	}
}

// fileContains reports whether a file holds needle anywhere, reading it in
// blocks so a large log is never held in memory whole.
func fileContains(path, needle string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64<<10), maxLineBytes)
	n := []byte(needle)
	for sc.Scan() {
		if bytes.Contains(sc.Bytes(), n) {
			return true
		}
	}
	return false
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

// ---------------------------------------------------------------- OpenClaw

// NewOpenClawParser reads OpenClaw (formerly Clawdbot and Moltbot) sessions,
// ~/.openclaw/agents/<agent>/sessions/<id>.jsonl. OpenClaw is built on the pi
// agent and writes pi's session format, so pi's reader serves it under its
// own name.
func NewOpenClawParser() Parser {
	p := NewPiParser().(*jsonlParser)
	cp := *p
	cp.agent = model.AgentOpenClaw
	return &cp
}

// ---------------------------------------------------------------- Grok Build

// NewGrokParser reads Grok Build's session updates,
// ~/.grok/sessions/<...>/updates.jsonl. A turn_completed update carries the
// turn's usage per model. Input includes cached tokens; reasoning is reported
// beside output and billed as output.
func NewGrokParser() Parser {
	return &jsonlParser{
		agent: model.AgentGrok,
		uidFrom: func(recs []record) string {
			for _, r := range recs {
				if id := str(asMap(r.Data["params"]), "sessionId"); id != "" {
					return model.AgentGrok + ":" + id
				}
			}
			return ""
		},
		uidFromPath: func(path string) string { return model.AgentGrok + ":" + parentDir(path) },
		consume:     consumeGrok,
	}
}

func consumeGrok(b *sessionBuilder, rec record, ctx *parseCtx) error {
	params := asMap(rec.Data["params"])
	update := asMap(params["update"])
	if str(update, "sessionUpdate") != "turn_completed" {
		return nil
	}
	meta := asMap(params["_meta"])
	ts := anyTime(meta["agentTimestampMs"])
	if ts.IsZero() {
		ts = anyTime(rec.Data["timestamp"])
	}
	usage := asMap(update["usage"])
	perModel := asMap(usage["modelUsage"])
	if len(perModel) == 0 && len(usage) > 0 {
		perModel = map[string]any{firstNonEmpty(str(usage, "model"), "unknown"): usage}
	}
	event := firstNonEmpty(str(meta, "eventId"), strconv.FormatInt(rec.Ordinal, 10))
	for name, raw := range perModel {
		u := asMap(raw)
		input := num(u, "inputTokens")
		cacheRead := min(num(u, "cachedReadTokens"), input)
		cacheWrite := min(num(u, "cacheCreationTokens"), input-cacheRead)
		c := model.Call{
			Model: name, Time: ts, CallKey: "turn:" + event + ":" + name,
			InputTokens:      int(input - cacheRead - cacheWrite),
			OutputTokens:     int(num(u, "outputTokens")),
			CacheReadTokens:  int(cacheRead),
			CacheWriteTokens: int(cacheWrite),
			ReasoningTokens:  int(num(u, "reasoningTokens")),
		}
		priceGenerated(ctx.pricer, &c, c.OutputTokens+c.ReasoningTokens)
		b.addCall(c)
	}
	return nil
}

// ---------------------------------------------------------------- Kimi Code

// kimiDefaultModel is what Kimi Code bills when its config names none.
const kimiDefaultModel = "kimi-for-coding"

// NewKimiParser reads Kimi Code and Kimi CLI sessions,
// ~/.kimi/sessions/<group>/<session>/wire.jsonl. Current builds write a
// usage.record per turn; older ones a StatusUpdate message carrying
// token_usage. Input is reported without the cached part.
func NewKimiParser() Parser {
	return &jsonlParser{
		agent: model.AgentKimi,
		uidFromPath: func(path string) string {
			// Kimi Code adds agents/<agent> under the session directory.
			dir := filepath.Dir(path)
			if filepath.Base(filepath.Dir(dir)) == "agents" {
				return model.AgentKimi + ":" + filepath.Base(filepath.Dir(filepath.Dir(dir))) + ":" + filepath.Base(dir)
			}
			return model.AgentKimi + ":" + filepath.Base(dir)
		},
		newState: func() any { return new(string) },
		consume:  consumeKimi,
	}
}

func consumeKimi(b *sessionBuilder, rec record, ctx *parseCtx) error {
	d := rec.Data
	defaultModel := ctx.state.(*string)
	if *defaultModel == "" {
		*defaultModel = kimiConfigModel(ctx.path)
	}
	var u map[string]any
	var ts time.Time
	var key, modelName string
	switch {
	case str(d, "type") == "usage.record":
		if str(d, "usageScope") != "turn" {
			return nil
		}
		u = kimiUsage(asMap(d["usage"]), "inputOther", "output", "inputCacheCreation", "inputCacheRead")
		ts = anyTime(d["time"])
		modelName = str(d, "model")
		key = "rec:" + strconv.FormatInt(rec.Ordinal, 10)
	case str(asMap(d["message"]), "type") == "StatusUpdate":
		payload := asMap(asMap(d["message"])["payload"])
		tu := asMap(payload["token_usage"])
		if len(tu) == 0 {
			return nil
		}
		u = kimiUsage(tu, "input_other", "output", "input_cache_creation", "input_cache_read")
		ts = anyTime(d["timestamp"])
		if id := str(payload, "message_id"); id != "" {
			key = "msg:" + id
		}
	default:
		return nil
	}
	if modelName == "" {
		modelName = *defaultModel
	}
	c := model.Call{
		Model: strings.TrimPrefix(modelName, "kimi-code/"), Time: ts, CallKey: key,
		InputTokens:      int(num(u, "in")),
		OutputTokens:     int(num(u, "out")),
		CacheWriteTokens: int(num(u, "cw")),
		CacheReadTokens:  int(num(u, "cr")),
	}
	price(ctx.pricer, &c)
	b.addCall(c)
	return nil
}

func kimiUsage(m map[string]any, in, out, cw, cr string) map[string]any {
	return map[string]any{"in": m[in], "out": m[out], "cw": m[cw], "cr": m[cr]}
}

// kimiConfigModel reads the model Kimi is configured with, from config.json
// in its home (the directory above sessions/).
func kimiConfigModel(path string) string {
	for dir := filepath.Dir(path); dir != filepath.Dir(dir); dir = filepath.Dir(dir) {
		if filepath.Base(dir) != "sessions" {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(filepath.Dir(dir), "config.json"))
		if err != nil {
			break
		}
		var cfg struct {
			Model string `json:"model"`
		}
		if json.Unmarshal(raw, &cfg) == nil && cfg.Model != "" {
			return cfg.Model
		}
		break
	}
	return kimiDefaultModel
}

// ---------------------------------------------------------------- Qwen Code

// NewQwenParser reads Qwen Code's chat recordings,
// ~/.qwen/projects/<project>/chats/<session>.jsonl. Qwen Code is a Gemini CLI
// fork and records Gemini's usageMetadata: the prompt count includes cached
// tokens, and thinking is reported beside the candidates and billed as
// output.
func NewQwenParser() Parser {
	return &jsonlParser{
		agent: model.AgentQwen,
		uidFrom: func(recs []record) string {
			for _, r := range recs {
				if id := str(r.Data, "sessionId"); id != "" {
					return model.AgentQwen + ":" + id
				}
			}
			return ""
		},
		uidFromPath: func(path string) string { return model.AgentQwen + ":" + stem(path) },
		consume:     consumeQwen,
	}
}

func consumeQwen(b *sessionBuilder, rec record, ctx *parseCtx) error {
	d := rec.Data
	b.setProject(str(d, "cwd"))
	if str(d, "type") != "assistant" {
		return nil
	}
	u := asMap(d["usageMetadata"])
	if len(u) == 0 {
		return nil
	}
	prompt := num(u, "promptTokenCount")
	cached := min(num(u, "cachedContentTokenCount"), prompt)
	candidates := num(u, "candidatesTokenCount")
	thoughts := num(u, "thoughtsTokenCount")
	c := model.Call{
		Model: firstNonEmpty(str(d, "model"), "unknown"), Time: anyTime(d["timestamp"]),
		InputTokens:     int(prompt - cached),
		CacheReadTokens: int(cached),
		OutputTokens:    int(candidates),
		ReasoningTokens: int(thoughts),
	}
	if id := firstNonEmpty(str(d, "uuid"), str(d, "id")); id != "" {
		c.CallKey = "msg:" + id
	}
	priceGenerated(ctx.pricer, &c, int(candidates+thoughts))
	b.addCall(c)
	return nil
}

// ---------------------------------------------------------------- DeepSeek Harness

// dshState is the model route in force, which a request header sets and the
// assistant messages after it inherit.
type dshState struct {
	provider, model string
	// seeded is how many calls had been added when the session header said
	// the session was seeded from another; those are the parent's usage and
	// are dropped when the seed ends.
	seeded    bool
	seedStart int
	// recovered says the route in force at a resumed read's cursor has been
	// looked up; see recoverRoute.
	recovered bool
}

// recoverRoute finds the route set before line `before`, for a read that
// resumed past the request header that chose it.
func (s *dshState) recoverRoute(path string, before int64) {
	s.recovered = true
	recs, _, err := scanLines(path, 0)
	if err != nil {
		return
	}
	for _, r := range recs {
		if r.Ordinal >= before || r.Data == nil {
			break
		}
		data := asMap(r.Data["data"])
		switch str(r.Data, "type") {
		case "request/header":
			cfg := asMap(asMap(data["header"])["config"])
			s.route(str(cfg, "provider"), str(cfg, "model"))
		case "request/context":
			s.route(str(data, "provider"), str(data, "model"))
		}
	}
}

// NewDSHParser reads DeepSeek Harness sessions,
// ~/.dsh/sessions/<dir>/session.jsonl (or session.v<N>.jsonl after a
// migration, of which only the newest is read; see NewestDSHGeneration).
func NewDSHParser() Parser {
	return &jsonlParser{
		agent: model.AgentDSH,
		uidFrom: func(recs []record) string {
			if len(recs) > 0 && recs[0].Data != nil && str(recs[0].Data, "type") == "session" {
				if id := str(recs[0].Data, "id"); id != "" {
					return model.AgentDSH + ":" + id
				}
			}
			return ""
		},
		uidFromPath: func(path string) string { return model.AgentDSH + ":" + parentDir(path) },
		newState:    func() any { return &dshState{} },
		consume:     consumeDSH,
	}
}

func consumeDSH(b *sessionBuilder, rec record, ctx *parseCtx) error {
	d := rec.Data
	st := ctx.state.(*dshState)
	if !ctx.full && !st.recovered {
		st.recoverRoute(ctx.path, rec.Ordinal)
	}
	data := asMap(d["data"])
	switch str(d, "type") {
	case "session":
		b.setProject(str(d, "cwd"))
		if boolOf(d["isSeeded"]) {
			st.seeded, st.seedStart = true, len(b.calls)
		}
		return nil
	case "request/header":
		cfg := asMap(asMap(data["header"])["config"])
		st.route(str(cfg, "provider"), str(cfg, "model"))
		return nil
	case "request/context":
		st.route(str(data, "provider"), str(data, "model"))
		return nil
	case "session/end-seed":
		if boolOf(data["inherited"]) && st.seeded {
			b.calls = b.calls[:st.seedStart]
			st.seeded = false
		}
		return nil
	}
	var u map[string]any
	modelName := st.model
	switch str(d, "type") {
	case "assistant/message", "assistant/attempt":
		u = asMap(data["usage"])
		if len(u) == 0 {
			for i := len(asSlice(data["stream"])) - 1; i >= 0; i-- {
				chunk := asMap(asMap(asSlice(data["stream"])[i])["chunk"])
				if str(chunk, "type") == "usage" {
					u = asMap(chunk["usage"])
					break
				}
			}
		}
	case "compaction/summary":
		u = asMap(data["usage"])
		modelName = firstNonEmpty(str(data, "model"), modelName)
	default:
		return nil
	}
	if len(u) == 0 {
		return nil
	}
	input := num(u, "inputTokens")
	cacheRead, cacheWrite := num(u, "cacheReadTokens"), num(u, "cacheWriteTokens")
	output, ok := u["outputTokens"]
	out := toInt(output)
	if !ok {
		out = max(0, num(u, "totalTokens")-input-cacheRead-cacheWrite)
	}
	ts := anyTime(d["time"])
	c := model.Call{
		Model: firstNonEmpty(modelName, "unknown"), Time: ts,
		InputTokens: int(input), OutputTokens: int(out),
		CacheReadTokens: int(cacheRead), CacheWriteTokens: int(cacheWrite),
	}
	if seq, ok := d["seq"]; ok {
		c.CallKey = "seq:" + strconv.FormatInt(toInt(seq), 10)
	}
	price(ctx.pricer, &c)
	b.addCall(c)
	return nil
}

func (s *dshState) route(provider, modelName string) {
	if provider != "" {
		s.provider = provider
	}
	if modelName != "" {
		s.model = modelName
	}
}

// DSHGeneration is the generation of a DeepSeek Harness session file:
// session.jsonl is 0 and session.v<N>.jsonl is N. ok is false for any other
// file.
func DSHGeneration(path string) (int, bool) {
	name := filepath.Base(path)
	rest, found := strings.CutPrefix(name, "session")
	if !found {
		return 0, false
	}
	rest, found = strings.CutSuffix(rest, ".jsonl")
	if !found {
		return 0, false
	}
	if rest == "" {
		return 0, true
	}
	digits, found := strings.CutPrefix(rest, ".v")
	if !found || digits == "" {
		return 0, false
	}
	n, err := strconv.Atoi(digits)
	if err != nil || n < 0 {
		return 0, false
	}
	return n, true
}

// NewestDSHGeneration keeps only the newest session file in each directory:
// DeepSeek Harness keeps older generations after migrating a session, and
// reading them too would count its calls twice.
func NewestDSHGeneration(paths []string) []string {
	best := map[string]string{}
	gen := map[string]int{}
	var order []string
	for _, p := range paths {
		g, ok := DSHGeneration(p)
		if !ok {
			continue
		}
		dir := filepath.Dir(p)
		cur, seen := gen[dir]
		if !seen {
			order = append(order, dir)
		}
		if !seen || g > cur {
			gen[dir], best[dir] = g, p
		}
	}
	out := make([]string, 0, len(order))
	for _, dir := range order {
		out = append(out, best[dir])
	}
	return out
}

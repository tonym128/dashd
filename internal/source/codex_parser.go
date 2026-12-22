package source

import (
	"bytes"
	"io"
	"os"

	"github.com/tonym128/dashd/internal/model"
)

// CodexParser reads Codex CLI rollout files.
//
// Codex reports usage as a running total in token_count events rather than per
// call, so the deltas between consecutive totals are what a call consumed. The
// first total is a baseline, not a call; only the increments are recorded.
func NewCodexParser() Parser {
	return &jsonlParser{
		agent: model.AgentCodex,
		uidFrom: func(recs []record) string {
			for _, r := range recs {
				if r.Data == nil || str(r.Data, "type") != "session_meta" {
					continue
				}
				if id := str(asMap(r.Data["payload"]), "id"); id != "" {
					return id
				}
			}
			return ""
		},
		projectFrom: func(path string) string {
			return projectFromSessionRecord(path)
		},
		consume: consumeCodex,
		resumeBaseline: func(path string, from int64) map[string]any {
			return lastCodexTotals(path, from)
		},
	}
}

// lastCodexTotals returns the cumulative usage total in force at byte offset
// `from` — the last total_token_usage written before it.
//
// Codex reports usage as a session running total, so an increment is only
// meaningful against its predecessor. On a resumed read that predecessor was
// recorded before the cursor and is not in memory: the total lives in the
// builder, which is constructed fresh per Parse and carries nothing across
// scans. Without recovering it here, the first token_count of every incremental
// read sees an empty baseline and, absent an explicit last_token_usage, is
// discarded as if it were a baseline — but it is not one. Its predecessor was
// billed on the previous pass, so the increment is dropped and a rollout, which
// grows continuously and is polled every 30s, loses one call's usage per scan.
//
// Reading backwards is bounded by the last complete line before the offset; a
// rollout's token_count events are small and frequent, so this is a short read
// rather than a re-scan of the file.
func lastCodexTotals(path string, from int64) map[string]any {
	if from <= 0 {
		return nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()

	// The total must come from a line that ended at or before `from`, so the
	// search never crosses the cursor: a token_count written after it has not
	// been billed yet and is not the baseline for the record being read.
	nl := []byte("\n")
	const chunk = 64 << 10
	end := from
	buf := make([]byte, 0, chunk)
	for end > 0 {
		start := end - chunk
		if start < 0 {
			start = 0
		}
		blk := make([]byte, end-start)
		if _, err := f.ReadAt(blk, start); err != nil && err != io.EOF {
			return nil
		}
		buf = append(blk, buf...)
		// Only whole lines are candidates: a partial first line is a fragment of
		// something longer, and reading a truncated JSON object would yield
		// whatever fields happened to parse.
		lines := bytes.Split(buf, nl)
		if start > 0 {
			lines = lines[1:]
		}
		for i := len(lines) - 1; i >= 0; i-- {
			line := lines[i]
			if len(bytes.TrimSpace(line)) == 0 {
				continue
			}
			rec := decodeObject(string(line))
			if rec == nil {
				continue
			}
			if totals := codexTotalsOf(rec); totals != nil {
				return totals
			}
		}
		if start == 0 {
			return nil
		}
		end = start
	}
	return nil
}

// codexTotalsOf pulls the cumulative usage total out of one rollout record, or
// nil when the record is not a token_count event carrying one.
func codexTotalsOf(rec map[string]any) map[string]any {
	if str(rec, "type") != "event_msg" {
		return nil
	}
	payload := asMap(rec["payload"])
	if str(payload, "type") != "token_count" {
		return nil
	}
	total := asMap(asMap(payload["info"])["total_token_usage"])
	if len(total) == 0 {
		return nil
	}
	return total
}

func consumeCodex(b *sessionBuilder, rec record, ctx *parseCtx) error {
	d := rec.Data
	payload := asMap(d["payload"])
	ts := parseTime(d["timestamp"])

	switch str(d, "type") {
	case "session_meta":
		b.setProject(str(payload, "cwd"))
		b.observeTime(tsStr(ts))
		return nil
	case "turn_context":
		if m := str(payload, "model"); m != "" && b.title == "" {
			b.title = m
		}
		return nil
	case "event_msg":
	default:
		return nil
	}
	if str(payload, "type") != "token_count" {
		return nil
	}

	info := asMap(payload["info"])
	total := asMap(info["total_token_usage"])
	last := asMap(info["last_token_usage"])
	if len(total) == 0 && len(last) == 0 {
		return nil
	}

	// The baseline this event is differenced against, captured before the
	// running total is replaced below. Reading b.prevTotals from inside the
	// closure instead would read the total already stored there and difference
	// it against itself, so every increment came out as zero.
	prevTotals := b.baselineTotals()

	// Prefer the explicit per-call block; otherwise difference the running
	// total against the previous one.
	//
	// Presence, not value, decides which: Codex writes `cached_input_tokens: 0`
	// and `reasoning_output_tokens: 0` explicitly for a call that hit neither,
	// so testing the value fell through to the cumulative figure and billed a
	// whole session's cache reads to a single call. On the reviewer's shape
	// (total 40200/38000, last 200/0) that produced CacheReadTokens=38000,
	// InputTokens=0 and ReasoningTokens=60 — 38,000 cache tokens on a call that
	// read no cache, with the real 200 input tokens clamped away.
	//
	// A decrease means the counter was reset rather than that a call was
	// refunded, so the increment is unknown — not negative, and not zero either.
	// Reporting the new total in full would double count everything before the
	// reset, and reporting a negative figure would be worse than reporting none.
	// So reset records that this happened, and the call is stored unpriced: it
	// demonstrably occurred, and its size is not knowable from this log. That is
	// a different thing from a call that used nothing, which is not a call.
	reset := false
	delta := func(key string) int64 {
		if _, present := last[key]; present {
			return num(last, key)
		}
		d := num(total, key) - num(prevTotals, key)
		if d < 0 {
			reset = true
			return 0
		}
		return d
	}
	if len(prevTotals) == 0 {
		if len(last) == 0 {
			b.prevTotals = total
			return nil
		}
	}
	if len(total) > 0 {
		b.prevTotals = total
	}

	rawInput := delta("input_tokens")
	cacheRead := delta("cached_input_tokens")
	// Codex's input includes the cached part; store the net so input and cache
	// read are not added twice.
	input := rawInput - cacheRead
	if input < 0 {
		input = 0
	}
	output := delta("output_tokens")
	reasoning := delta("reasoning_output_tokens")
	if reasoning > output {
		reasoning = output
	}

	modelName := str(payload, "model")
	if modelName == "" {
		modelName = b.title
	}
	if modelName == "" {
		modelName = "unknown"
	}

	c := model.Call{
		Model:           modelName,
		Time:            ts,
		InputTokens:     int(input),
		OutputTokens:    int(output),
		CacheReadTokens: int(cacheRead),
		ReasoningTokens: int(reasoning),
	}
	if reset {
		// Not priced, and not dropped: this was a real call whose size the log
		// cannot say. Marking it priced at $0.00 would report the unknown as a
		// confident zero.
		b.addUnknownCall(c)
	} else {
		price(ctx.pricer, &c)
		b.addCall(c)
	}
	b.observeTime(tsStr(ts))
	return nil
}

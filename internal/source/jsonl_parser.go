package source

import (
	"fmt"
	"os"
	"time"

	"github.com/tonym128/dashd/internal/model"
)

// jsonlParser is the shared shape of the four agents that write one JSON object
// per line: pi/omp, Claude Code, Codex CLI and Gemini CLI.
//
// What differs between them is the record schema, which each supplies through
// the consume hook. Everything structural — resuming, cursor management, session
// identity, pricing — is identical and lives here.
type jsonlParser struct {
	agent   string
	consume func(b *sessionBuilder, rec record, ctx *parseCtx) error
	// uidFrom lets a parser that reads the id from the log body supply it, by
	// peeking at the first records. Returns "" when the log carries none.
	uidFrom func(recs []record) string
	// projectFrom likewise supplies the working directory from the log body.
	projectFrom func(path string) string
	// resumeBaseline supplies the cumulative figure a parser differences against
	// when an incremental read starts mid-file, read from the log rather than
	// carried in the cursor. Only a parser whose records are running totals needs
	// one; see lastCodexTotals.
	resumeBaseline func(path string, from int64) map[string]any
	// uidFromPath names the session from its path when the file name is not
	// the id, such as agents that write every session to events.jsonl inside a
	// directory named after it. Used where uidFrom finds nothing.
	uidFromPath func(path string) string
	// newState, when set, makes a fresh per-read state for a parser that
	// carries values across records (the model a later record inherits).
	newState func() any
}

// pathUID is the fallback session id for path.
func (p *jsonlParser) pathUID(path string) string {
	if p.uidFromPath != nil {
		if id := p.uidFromPath(path); id != "" {
			return id
		}
	}
	return stem(path)
}

// parseCtx carries what a consume hook needs beyond the record itself.
type parseCtx struct {
	pricer *Pricer
	// pendingToolCalls maps a tool call id to the request that issued it, so a
	// tool result found several lines later can be attributed to the right call.
	pendingToolCalls map[string]pendingTool
	// lastRequest is the timestamp of the most recent user message or tool
	// result, which is the lower bound for how long the next response took.
	lastRequest time.Time
	// claudeCalls maps an API message id to its call's index in the builder.
	// Claude Code writes one line per content block, each repeating the
	// response's usage, so the lines after the first fold into the call the
	// first one made. claudeContent is every block seen for the message so far,
	// which is what the thinking estimate is taken over.
	claudeCalls   map[string]int
	claudeContent map[string][]any
	// claudeTools maps a tool_use id to its row in the builder, so the
	// tool_result that arrives later completes that row instead of adding one.
	claudeTools map[string]int
	// compacted is set by a compaction marker and cleared by the next call,
	// which is the first to run on the compacted context.
	compacted bool

	// path is the file being read, and full says the read started at its
	// beginning rather than resuming past a cursor.
	path string
	full bool
	// state is a parser's own running state across records; see newState.
	state any
}

type pendingTool struct {
	name string
	ts   time.Time
}

// Parse implements Parser.
func (p *jsonlParser) Parse(path string, prev model.ScanState, pricer *Pricer) (model.SessionWrite, model.ScanState, error) {
	from, next := resumePoint(path, prev)
	recs, consumed, err := scanLines(path, from)
	if err != nil {
		return model.SessionWrite{}, prev, fmt.Errorf("read %s: %w", path, err)
	}

	next.Path = path
	next.Agent = p.agent
	next.Offset = consumed
	next.Cursor = model.CursorBytes
	next.PrefixHash, next.PrefixLen = headFingerprint(path)
	next.ModTime = modTime(path)
	if st, err := os.Stat(path); err == nil {
		// Size is half of the "has this file changed" check the scanner runs
		// before deciding to re-read anything.
		next.Size = st.Size()
	}

	// A first pass over the head of the file supplies the session id and working
	// directory when the log body carries them. Only done on a full read: an
	// increment starts past the header, so the values must come from what is
	// already stored.
	uid := ""
	project := ""
	if from == 0 {
		if p.uidFrom != nil {
			uid = p.uidFrom(recs)
		}
		if p.projectFrom != nil {
			project = p.projectFrom(path)
		}
		if uid == "" {
			uid = p.pathUID(path)
		}
		next.SessionUID = uid
	} else {
		uid = prev.SessionUID
		if uid == "" {
			uid = p.pathUID(path)
			next.SessionUID = uid
		}
	}

	b := newSessionBuilder(uid, p.agent, project)
	// Seed the ordinal from the resume point so a fallback call key stays
	// stable across scans. A pass that reads nothing new is the normal case
	// once a log has settled, so the empty case has to be handled rather than
	// indexing into an empty slice.
	if len(recs) > 0 {
		b.ordinal = recs[0].Ordinal
	}
	ctx := &parseCtx{pricer: pricer, pendingToolCalls: map[string]pendingTool{}, path: path, full: from == 0}
	if p.newState != nil {
		ctx.state = p.newState()
	}

	// A parser whose records are cumulative needs the total as it stood at the
	// cursor, which a resumed read starts after. It is recovered from the log
	// itself rather than from the cursor, because the cursor's fields all have
	// another meaning already.
	if from > 0 && p.resumeBaseline != nil {
		b.prevTotalsHook = func() map[string]any { return p.resumeBaseline(path, from) }
	}

	for _, rec := range recs {
		if rec.Data == nil {
			continue
		}
		if err := p.consume(b, rec, ctx); err != nil {
			// A record that cannot be understood is skipped rather than
			// aborting: one malformed line must not cost the rest of the file.
			continue
		}
	}
	return b.build(path), next, nil
}

func (p *jsonlParser) Agent() string { return p.agent }

// SessionUID answers "which session does this file hold" without ingesting it,
// for callers that need the id before a scan (the transcript endpoint).
func (p *jsonlParser) SessionUID(path string) string {
	if p.uidFrom != nil {
		if recs, _, err := scanLines(path, 0); err == nil {
			if id := p.uidFrom(recs); id != "" {
				return id
			}
		}
	}
	return p.pathUID(path)
}

// resumePoint decides where to start reading.
//
// A resume is only valid when the file still begins with what it did before.
// Otherwise the earlier offset refers to different bytes, and appending from it
// would blend two histories together — so the caller gets a full re-read instead.
func resumePoint(path string, prev model.ScanState) (from int64, next model.ScanState) {
	next = prev
	if prev.Offset <= 0 {
		return 0, next
	}
	st, err := os.Stat(path)
	if err != nil {
		return 0, next
	}
	// A file that shrank was rotated or truncated.
	if st.Size() < prev.Offset {
		return 0, next
	}
	if prev.Cursor != "" && prev.Cursor != model.CursorBytes {
		return 0, next
	}
	if !HeadMatches(path, prev.PrefixHash, prev.PrefixLen) {
		return 0, next
	}
	return prev.Offset, next
}

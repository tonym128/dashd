// Package model holds the types that cross package boundaries: what a parser
// emits, what the store persists, and what the web layer serves.
//
// The central type is Call, one row per LLM request. Everything the dashboard
// displays is a rollup of Calls, which is what makes an arbitrary historical
// window answerable from the database alone once the session logs that produced
// it have been rotated away.
package model

import (
	"time"

	"github.com/tonym128/dashd/internal/limits"
)

// Agent identifies which tool wrote a session log. The values match the
// directory names and agent commands the Python implementation used, so an
// existing filter query keeps working.
const (
	AgentPi       = "pi"
	AgentClaude   = "claude"
	AgentCodex    = "codex"
	AgentGemini   = "gemini"
	AgentAgy      = "agy"
	AgentOpencode = "opencode"

	// Tier 1 agents: each supported by three or more competing trackers. Their
	// parsers were written from public documentation and other trackers'
	// source rather than real installs, so each is marked unverified until a
	// user confirms it with `dashd doctor -probe <agent>`.
	AgentCursor   = "cursor"
	AgentCopilot  = "copilot"
	AgentDroid    = "droid"
	AgentKiro     = "kiro"
	AgentGoose    = "goose"
	AgentRoo      = "roo"
	AgentKilo     = "kilo"
	AgentOpenClaw = "openclaw"
	AgentHermes   = "hermes"
	AgentGrok     = "grok"
	AgentKimi     = "kimi"
	AgentQwen     = "qwen"
	AgentDSH      = "dsh"
	AgentCline    = "cline"
	AgentZCode    = "zcode"
)

// Call is a single LLM request extracted from a session log.
//
// CallKey makes ingestion idempotent: re-scanning a log rewrites the same
// (SessionUID, CallKey) rows rather than appending duplicates. It must therefore
// be stable across scans for the same call — the parser's own id when the log
// provides one, otherwise the call's ordinal within the session.
type Call struct {
	SessionUID string
	Agent      string
	Project    string
	Machine    string
	Model      string
	CallKey    string

	// Time is when the call completed. Zero when the log carries no timestamp;
	// such calls still count toward totals but cannot appear in a time window.
	Time time.Time
	// Day is Time formatted as local YYYY-MM-DD, used for cheap grouping.
	Day string

	InputTokens      int
	OutputTokens     int
	CacheReadTokens  int
	CacheWriteTokens int
	// CacheWrite1hTokens is the part of CacheWriteTokens written with a
	// one-hour lifetime, which Anthropic bills at twice the input rate rather
	// than the five-minute write rate. It is stored so a reprice can
	// reproduce that, and is zero for every agent that does not report it.
	CacheWrite1hTokens int
	ReasoningTokens    int
	TotalTokens        int

	// LLMSeconds is wall time attributed to the call, used for response-time
	// and throughput figures. Zero when the log has no usable timing.
	LLMSeconds float64

	// ResponseSeconds and FirstTokenSeconds are wall-clock latency that only
	// `dashd proxy` can measure: from the moment it starts forwarding the
	// request until the last byte of the response, and until the first
	// generated content of a streamed one. Unlike LLMSeconds they never come
	// from a log or from the engine's own timings. nil means not measured,
	// which is every call read from a log, and must never be shown as zero.
	// FirstTokenSeconds is set only alongside ResponseSeconds.
	ResponseSeconds   *float64 `json:",omitempty"`
	FirstTokenSeconds *float64 `json:",omitempty"`

	// CostUSD is priced at scan time. `dashd reprice` recomputes it from the
	// token columns after a pricing refresh, so old calls are not stuck at
	// whatever the rates were when they were first seen.
	CostUSD float64
	// Priced is false when no rate was found for the model. The call is still
	// stored and still counts tokens; it must not be silently reported as free.
	Priced bool

	// Session analytics. Subagent names the subagent that made the call
	// (empty for the main agent); ToolUses counts the tool calls the response
	// asked for; Compacted marks the first call after the agent compacted
	// its context. Counts, names and flags only: never prompt or response
	// text.
	Subagent  string `json:",omitempty"`
	ToolUses  int    `json:",omitempty"`
	Compacted bool   `json:",omitempty"`

	// Branch is the git branch the log says the call was made on, empty when
	// it does not say. It is kept only when dashd runs with -git.
	Branch string `json:",omitempty"`
}

// ToolCall is a single tool invocation.
type ToolCall struct {
	SessionUID string
	Agent      string
	Project    string
	Machine    string
	Tool       string
	CallKey    string
	Time       time.Time
	Seconds    float64
	IsError    bool
}

// Session is the per-session row behind the sessions table. It is derived data:
// every field is a rollup of that session's calls and tool calls, recomputed on
// each scan rather than incrementally maintained, which keeps it correct when a
// log is rewritten rather than only appended to.
type Session struct {
	UID     string
	Agent   string
	Project string
	Machine string
	Path    string
	Title   string

	FirstTS time.Time
	LastTS  time.Time
	// WallSecs is last minus first: how long the session was open, which
	// includes idle gaps and is deliberately distinct from summed LLM time.
	WallSecs float64

	Calls           int
	InputTokens     int
	OutputTokens    int
	CacheReadTokens int
	// CacheWriteTokens is reported separately because several agents bill it
	// at a distinct rate and it is otherwise invisible in the totals.
	CacheWriteTokens int
	ReasoningTokens  int
	TotalTokens      int

	CostUSD     float64
	LLMSeconds  float64
	ToolSeconds float64
	ToolCalls   int
	ToolErrors  int

	// ParentUID is the session that spawned this one, when it is a subagent
	// running in a session of its own; Subagent is its type, such as
	// "general-purpose". Both are empty for a main session.
	ParentUID string `json:",omitempty"`
	Subagent  string `json:",omitempty"`

	// Developer is the person the session's usage belongs to. A server sets it
	// from the ingest token that pushed the session, or from the push agent's
	// -developer when the token names nobody; empty when unattributed.
	Developer string `json:",omitempty"`
}

// SessionWrite is everything a parser produced for one session log: the calls,
// the tool calls, and the identity of the session they belong to.
//
// It is passed whole to the store and committed in one transaction, so a session
// is either fully ingested or not at all.
type SessionWrite struct {
	Session
	Path string
	// FirstTS and LastTS are fallbacks used when no call carried a timestamp,
	// so a session is still ordered sensibly in the list.
	FirstTS   time.Time
	LastTS    time.Time
	Calls     []Call
	ToolCalls []ToolCall
	// RateLimits are the times the agent was refused for a rate or usage limit.
	RateLimits []RateLimit `json:",omitempty"`
}

// RateLimit is one refusal.
type RateLimit struct {
	Time   time.Time
	Detail string
}

// Commit is one git commit made in a project.
type Commit struct {
	Project string `json:"project"`
	Hash    string `json:"hash"`
	// TS is when it was committed; Authored when the change was first made,
	// which a rebase or an amend keeps. 0 when not known.
	TS       int64  `json:"ts"`
	Authored int64  `json:"authored,omitempty"`
	Subject  string `json:"subject,omitempty"`
	// Branch is the branch it was made on and PR its pull request's number,
	// as far as the local repository can tell.
	Branch string `json:"branch,omitempty"`
	PR     int    `json:"pr,omitempty"`
	// Developer is who reported it. A server sets it from the ingest token,
	// so it is never read from a request.
	Developer string `json:"-"`
}

// MainlineBranch reports whether a branch name is one of the usual names of a
// repository's main branch.
func MainlineBranch(name string) bool {
	return name == "main" || name == "master" || name == "trunk"
}

// ScanStatus is what one pass over one source produced. It is recorded so a
// stale dashboard can be explained rather than guessed at.
type ScanStatus struct {
	Agent string
	// LastScanAt is when the pass finished.
	LastScanAt time.Time
	// LastFullAt is when a pass last actually re-read file contents, as opposed
	// to finding everything unchanged.
	LastFullAt time.Time
	LastFull   bool

	FilesSeen     int
	FilesChanged  int
	CallsIngested int
	Error         string
}

// ScanState tracks how much of one source file has already been consumed.
//
// Offset is a resume cursor whose meaning depends on the source: for a JSONL log
// it is a byte position just past the last complete line; for a SQLite source it
// is that source's own change cursor (a row id or a maximum update time).
//
// A half-written final line is normal for a log an agent is still writing, so a
// JSONL offset never advances past one.
type ScanState struct {
	Path    string
	Agent   string
	Size    int64
	ModTime time.Time
	Offset  int64
	// PrefixHash fingerprints the first PrefixLen bytes of the file. Offset alone
	// cannot distinguish "the log grew" from "the log was rewritten in place
	// and happens to be at least as long", and treating the second case as an
	// append would silently keep calls that the file no longer contains.
	//
	// PrefixLen is recorded alongside the hash and is what makes this work for
	// small files: hashing the whole of a file shorter than the window means any
	// append changes the hash, so every growing log would look rewritten.
	PrefixHash string
	PrefixLen  int64
	// Cursor names what Offset means, so a source whose layout changes cannot
	// resume from an offset interpreted the other way.
	Cursor     string
	SessionUID string
	// Complete marks a source known not to change again, so it is never
	// revisited. Several of these logs are immutable once written.
	Complete bool
	Scanned  time.Time
}

// Cursor kinds recorded in ScanState.Cursor.
const (
	CursorBytes   = "bytes"    // JSONL: byte offset into an append-only log
	CursorRowID   = "rowid"    // SQLite: highest row id consumed
	CursorTimeMax = "time_max" // SQLite: highest update timestamp consumed
	// CursorWhole marks a file that is rewritten whole as it grows (a JSON
	// document, not a log), so every change is re-read in full and replaces
	// the session.
	CursorWhole = "whole"
)

// CursorPrefixBytes is how much of a file's head is fingerprinted.
const CursorPrefixBytes = 4096

// IngestSession is one parsed session shipped to a remote dashd server.
type IngestSession struct {
	Mode    string       `json:"mode"` // "replace" or "append"
	Session SessionWrite `json:"session"`
}

// IngestRequest is the payload accepted by POST /api/ingest.
type IngestRequest struct {
	Machine  string          `json:"machine"`
	Sessions []IngestSession `json:"sessions"`
	// Orphaned lists session uids whose log has disappeared on the client, so
	// the server can withdraw their transcript links too.
	Orphaned []string `json:"orphaned,omitempty"`
	// Commits are recent commits in the projects pushed from this machine, sent
	// only when the agent runs with -git.
	Commits []Commit `json:"commits,omitempty"`
	// LastError is the client's most recent push failure, "" when healthy. It
	// rides on heartbeats so the server can tell failing from switched off.
	LastError string `json:"last_error,omitempty"`
	// Version is the client's dashd version.
	Version string `json:"version,omitempty"`
	// ProviderUsage is the latest utilization the client read from a
	// provider's own usage endpoint, sent only with -provider-usage. It holds
	// percentages and reset times, never the credential used to read them.
	ProviderUsage []limits.Reading `json:"provider_usage,omitempty"`
	// Developer is who the pushing agent says it runs for (-developer). A
	// token issued to a developer overrides it, so a token can only ever
	// push as its own developer.
	Developer string `json:"developer,omitempty"`
	// ProjectRepos maps project directories pushed from this machine to the
	// git repository each is a checkout of, sent only with -git.
	ProjectRepos []ProjectRepo `json:"project_repos,omitempty"`
}

// ProjectRepo is one project directory and the repository it checks out,
// such as "github.com/tonym128/dashd".
type ProjectRepo struct {
	Project string `json:"project"`
	Repo    string `json:"repo"`
}

// IngestResponse is what POST /api/ingest answers.
type IngestResponse struct {
	OK       bool `json:"ok"`
	Ingested int  `json:"ingested"`
	// InstanceID identifies the server's database. A client that sees it
	// change resends its history, because the server it was syncing to has
	// been replaced.
	InstanceID    string `json:"instance_id,omitempty"`
	ServerVersion string `json:"server_version,omitempty"`
	ModelsETag    string `json:"models_etag,omitempty"`
}

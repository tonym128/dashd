// Package scan discovers the source files, drives the parsers over them, and
// keeps the store current.
//
// The scanner is incremental by default: a pass stats every known file, skips
// the ones whose size and modification time are unchanged, and for the rest
// reads only what lies beyond the previous pass's cursor. That is what makes a
// periodic background pass cheap enough to run every few seconds, which is in
// turn what makes the dashboard feel live rather than cached.
package scan

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/tonym128/dashd/internal/model"
	"github.com/tonym128/dashd/internal/source"
	"github.com/tonym128/dashd/internal/store"
)

// Source describes where one agent keeps its session logs.
type Source struct {
	Agent string
	// Root is the directory tree searched.
	Root string
	// AltRoots are additional directory trees searched for the same agent.
	AltRoots []string
	// Ext is the file extension to match, including the dot.
	Ext string
	// Recurse walks subdirectories. Set for agents that shard by project.
	Recurse bool
	// SkipDirs are directory names never worth descending into.
	SkipDirs []string
	// Match, when set, must also accept a file for it to be read, for agents
	// whose logs share an extension with files that are not logs.
	Match func(path string) bool
	// Select, when set, narrows the discovered files, such as keeping only
	// the newest generation of a migrated session.
	Select func(paths []string) []string

	// parserFor produces the parser for one discovered unit of work.
	parserFor func() source.Parser
}

// SessionSink receives parsed sessions from a scan pass. *store.Store
// satisfies this interface for local scans; remote push clients implement it
// to ship parsed sessions over HTTP while keeping cursors in a local Store.
type SessionSink interface {
	ReplaceSession(sess model.SessionWrite) error
	AppendSession(sess model.SessionWrite) error
	RecomputeSession(uid string) error
}

// BatchSink is a SessionSink that buffers writes and commits them in Flush,
// such as the push client. The scanner saves a file's cursor only after the
// Flush that carried its data succeeds, so a failed batch is re-read and
// re-sent on the next pass rather than lost.
type BatchSink interface {
	SessionSink
	Flush() error
	// Pending is how much is buffered, in the same unit as BatchSize.
	Pending() int
	BatchSize() int
}

// OrphanSink is told about sessions whose log has disappeared, so a remote
// server can withdraw their transcript links as the local store does.
type OrphanSink interface {
	MarkOrphaned(uids []string) error
}

type deferredState struct {
	state model.ScanState
	uid   string
}

// Config configures a Scanner.
type Config struct {
	Store   *store.Store
	Sink    SessionSink
	Pricer  *source.Pricer
	Logger  *slog.Logger
	Sources []Source
	// Machine names the host these logs come from. When set, every ingested
	// session, call, and tool call is tagged with this machine name.
	Machine string
	// Developer, when set, attributes every ingested session to this person.
	Developer string
	// Branches keeps the git branch each call was made on. Off, branch names
	// are dropped before anything is stored or sent.
	Branches bool

	// OpenCodeDB, when set, adds OpenCode as a source. It is handled separately
	// because every session lives in one shared database: the unit of work is a
	// row, not a file.
	OpenCodeDB string
	// KiloDB, when set, adds Kilo CLI, an OpenCode fork with OpenCode's
	// database layout.
	KiloDB string
	// DBSources are agents that keep every session in one database.
	DBSources []DBSource
	// Unverified is the agents in source.Unverified to scan. Any other is
	// skipped, and reported, unless Store has already read its logs.
	Unverified AgentSet

	// Now is injectable for tests.
	Now func() time.Time
}

// Scanner performs scan passes over a set of sources.
type Scanner struct {
	cfg Config
	log *slog.Logger

	// mu serialises passes. Two concurrent passes would race on the same cursor
	// and could double-append a file that grew between the two stats.
	mu sync.Mutex

	// statusMu guards lastRun and running independently of mu. Holding mu for
	// a whole pass would otherwise stall /healthz behind a long ingest.
	statusMu sync.Mutex
	// lastRun is when a pass last completed, exposed for the status line.
	lastRun time.Time
	running bool
	// lastDuration is how long the most recent pass took, for /metrics.
	lastDuration time.Duration

	// deferred holds cursors waiting on a BatchSink flush.
	deferred []deferredState

	// skipLogged is the skipped unverified agents already logged.
	skipLogged map[string]bool

	// OnStored, when set before the first pass, is called after a pass that
	// wrote session data. An idle pass does not call it. It must not block.
	OnStored func()
	// stored is whether the current pass wrote session data, guarded by mu.
	stored bool
}

// New builds a Scanner.
func New(cfg Config) *Scanner {
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	if cfg.Sink == nil && cfg.Store != nil {
		cfg.Sink = cfg.Store
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &Scanner{cfg: cfg, log: cfg.Logger, skipLogged: map[string]bool{}}
}

// RunOnce performs one full pass and returns what it did.
func (s *Scanner) RunOnce(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.setRunning(true)
	defer s.setRunning(false)

	s.stored = false

	start := s.cfg.Now()
	s.log.Debug("scan starting",
		"sources", len(s.cfg.Sources), "opencode", s.cfg.OpenCodeDB != "")

	states, err := s.cfg.Store.LoadScanStates()
	if err != nil {
		return fmt.Errorf("load scan state: %w", err)
	}
	skip, err := skippedAgents(s.cfg.Unverified, s.cfg.Store, states)
	if err != nil {
		return fmt.Errorf("load scan status: %w", err)
	}

	changedFiles, changedSessions := 0, 0
	var errs []error
	// One status row per agent, summed over every source the agent has: Kilo
	// is read from extension task files and from a CLI database, and the
	// second must not overwrite what the first recorded.
	type agentTally struct {
		seen, changed, ingested int
		errs                    []error
	}
	tallies := map[string]*agentTally{}
	var agentOrder []string
	tally := func(agent string, seen, changed, ingested int, err error) {
		t, ok := tallies[agent]
		if !ok {
			t = &agentTally{}
			tallies[agent] = t
			agentOrder = append(agentOrder, agent)
		}
		t.seen += seen
		t.changed += changed
		t.ingested += ingested
		changedFiles += changed
		changedSessions += ingested
		if err == nil {
			return
		}
		if errors.Is(err, context.Canceled) {
			s.log.Info("source scan canceled", "agent", agent)
		} else {
			// One broken source must not stop the others; the failure is
			// recorded on that source's status and surfaced in the UI, and
			// joined into the returned error so a cron-driven caller's exit
			// code reflects it.
			s.log.Error("source scan failed", "agent", agent, "error", err)
			t.errs = append(t.errs, err)
		}
		errs = append(errs, fmt.Errorf("%s: %w", agent, err))
	}
	// A skipped agent is still looked for: its status says how many files are
	// there, with none read.
	skippedFound := map[string]bool{}
	tallySkipped := func(agent string, seen int, err error) {
		if seen > 0 {
			skippedFound[agent] = true
		}
		tally(agent, seen, 0, 0, err)
	}
	for _, src := range s.cfg.Sources {
		if skip[src.Agent] {
			paths, err := discover(src)
			tallySkipped(src.Agent, len(paths), err)
			continue
		}
		found, ingested, err := s.scanSource(ctx, src, states)
		tally(src.Agent, found.seen, found.changed, ingested, err)
	}
	if s.cfg.OpenCodeDB != "" {
		seen, changed, ingested, err := s.scanOpenCode(ctx, states, source.NewOpenCodeParser(s.cfg.OpenCodeDB))
		tally(model.AgentOpencode, seen, changed, ingested, err)
	}
	if s.cfg.KiloDB != "" && skip[model.AgentKilo] {
		tallySkipped(model.AgentKilo, countFiles(s.cfg.KiloDB), nil)
	} else if s.cfg.KiloDB != "" {
		seen, changed, ingested, err := s.scanOpenCode(ctx, states, source.NewKiloCLIParser(s.cfg.KiloDB))
		tally(model.AgentKilo, seen, changed, ingested, err)
	}
	for _, src := range s.cfg.DBSources {
		if skip[src.Agent] {
			tallySkipped(src.Agent, countFiles(src.Paths...), nil)
			continue
		}
		seen, changed, ingested, err := s.scanDB(ctx, src, states)
		tally(src.Agent, seen, changed, ingested, err)
	}
	for _, agent := range agentOrder {
		t := tallies[agent]
		s.recordStatus(agent, t.seen, t.changed, t.ingested, errors.Join(t.errs...))
	}
	if err := s.noteSkipped(skippedFound); err != nil {
		s.log.Warn("could not record skipped agents", "error", err)
	}

	// Flag sessions whose source file has vanished. The history is kept and only
	// the transcript is withdrawn; see markVanished.
	if vanished, err := s.markVanished(states); err != nil {
		s.log.Warn("could not flag vanished sources", "error", err)
	} else if vanished > 0 {
		s.stored = true
		s.log.Info("source logs no longer present; history kept, transcripts withdrawn",
			"files", vanished)
	}

	// Anything still buffered (vanished-log notices, a source that ended
	// mid-batch after an error) goes out before the pass reports done.
	if err := s.flush(); err != nil {
		errs = append(errs, err)
	}
	s.deferred = nil

	lastRun := s.cfg.Now()
	s.setLastRun(lastRun)
	s.statusMu.Lock()
	s.lastDuration = lastRun.Sub(start)
	s.statusMu.Unlock()
	if s.stored && s.OnStored != nil {
		s.OnStored()
	}
	// Quiet when idle. On a short interval a log line per pass buries anything
	// that matters, and "nothing changed" is the expected case rather than an
	// event worth reporting.
	if changedFiles > 0 || changedSessions > 0 {
		s.log.Info("scan ingested new activity",
			"duration", lastRun.Sub(start).Round(time.Millisecond),
			"files_changed", changedFiles,
			"calls_ingested", changedSessions)
	} else {
		s.log.Debug("scan complete",
			"duration", lastRun.Sub(start).Round(time.Millisecond))
	}
	// Surface per-source failures to the caller (cron/systemd) via the exit
	// code, while the UI still gets the per-source detail through recordStatus.
	return errors.Join(errs...)
}

// Run repeatedly until the context is cancelled. This is the background half of
// the process: it never returns on its own, and it holds no reference to the web
// layer, so a slow pass cannot delay a page load.
func (s *Scanner) Run(ctx context.Context, every time.Duration) {
	if every <= 0 {
		every = 30 * time.Second
	}
	ticker := time.NewTicker(every)
	defer ticker.Stop()

	// A first pass immediately, so the database is populated before the first
	// request rather than after the first tick.
	s.runOnceLogged(ctx)
	for {
		select {
		case <-ctx.Done():
			s.log.Info("scanner stopping")
			return
		case <-ticker.C:
			s.runOnceLogged(ctx)
		}
	}
}

func (s *Scanner) runOnceLogged(ctx context.Context) {
	if err := s.RunOnce(ctx); err != nil && ctx.Err() == nil {
		s.log.Error("scan pass failed", "error", err)
	}
}

// Status reports what the scanner is doing, for the status endpoint.
func (s *Scanner) Status() (lastRun time.Time, running bool) {
	s.statusMu.Lock()
	defer s.statusMu.Unlock()
	return s.lastRun, s.running
}

// LastDuration is how long the most recent completed pass took.
func (s *Scanner) LastDuration() time.Duration {
	s.statusMu.Lock()
	defer s.statusMu.Unlock()
	return s.lastDuration
}

func (s *Scanner) setRunning(v bool) {
	s.statusMu.Lock()
	defer s.statusMu.Unlock()
	s.running = v
}

func (s *Scanner) setLastRun(t time.Time) {
	s.statusMu.Lock()
	defer s.statusMu.Unlock()
	s.lastRun = t
}

// ---------------------------------------------------------------- one source

type fileTally struct{ seen, changed int }

func (s *Scanner) scanSource(ctx context.Context, src Source, states map[string]model.ScanState) (fileTally, int, error) {
	paths, err := discover(src)
	if err != nil {
		return fileTally{}, 0, err
	}
	tally := fileTally{seen: len(paths)}
	ingested := 0
	var failed []error

	// A cap on how many files one pass will fully re-read. A machine that has
	// just come back from months of being off, or a source whose layout changed,
	// can present thousands of changed files at once; draining that in one pass
	// would hold the write lock long enough for the web layer to queue behind it.
	// The remainder is picked up on the next pass, which is why the status line
	// reports "changed" separately from "ingested".
	const maxChangedPerPass = 200

	for _, path := range paths {
		if ctx.Err() != nil {
			return tally, ingested, ctx.Err()
		}
		st := states[path]
		if st.Complete {
			continue
		}
		size, mtime, err := source.StatSource(path)
		if err != nil {
			continue
		}
		// The cheap gate: an unchanged size and mtime means an unchanged file.
		// This is what makes a steady-state pass cost one stat per file (plus WAL if present).
		if st.Offset > 0 && size == st.Size && mtime.Equal(st.ModTime) {
			continue
		}
		if tally.changed >= maxChangedPerPass {
			continue
		}
		tally.changed++

		n, err := s.ingest(path, st, src.parserFor())
		if err != nil {
			// A file that cannot be ingested is skipped and retried next pass
			// rather than being marked done, so a transient read error (a file
			// being rewritten underneath us) is not made permanent. The rest of
			// the source still goes in.
			//
			// It is still a failure of this pass, and is returned as one. This
			// used to end at the log line, so the source's status read "ok"
			// while every one of its files was failing to store — a missing
			// column after a schema change rejected every Claude write, and
			// the scan summary, the status page and the exit code all said
			// nothing was wrong.
			s.log.Warn("could not ingest source", "path", path, "error", err)
			failed = append(failed, err)
			continue
		}
		ingested += n
	}
	if err := s.flush(); err != nil {
		s.log.Warn("could not flush batch", "agent", src.Agent, "error", err)
		failed = append(failed, err)
	}
	if len(failed) > 0 {
		// The first error is kept whole, because it is usually the whole story:
		// the same fault repeated across every file.
		return tally, ingested, fmt.Errorf("%d of %d changed files failed; first: %w",
			len(failed), tally.changed, failed[0])
	}
	return tally, ingested, nil
}

// ingest parses one file and writes the result.
//
// The append-versus-replace decision is made here, from evidence rather than
// assumption: the previous pass tells us how far it read and what the head of
// the file looked like, and only if the file still starts the same way and is
// no shorter may we treat the new bytes as an addition.
func (s *Scanner) ingest(path string, prev model.ScanState, parser source.Parser) (int, error) {
	sess, next, err := parser.Parse(path, prev, s.cfg.Pricer)
	if err != nil {
		return 0, err
	}
	if sess.UID == "" {
		return 0, nil
	}

	// A pass that read nothing new leaves the file byte-identical over the range
	// it has already consumed. Returning early matters: going on to replace the
	// session would delete rows the fresh parse never re-read, because an
	// incremental read returns only the increment. An idle pass would then
	// quietly erase the session it was supposed to leave alone.
	//
	// A document rewritten whole has no increment to append: every change is
	// a replacement, and an unchanged file never got this far.
	whole := next.Cursor == model.CursorWhole
	same := !whole && (prev.Cursor == model.CursorRowID || sameHead(path, prev))
	if prev.Offset > 0 && next.Offset == prev.Offset && same {
		// Still refresh the bookkeeping so the recorded size and mtime stay
		// current; otherwise every future pass re-stats this file in full.
		next.Scanned = s.cfg.Now()
		if err := s.cfg.Store.SaveScanState(next); err != nil {
			return 0, fmt.Errorf("save state %s: %w", path, err)
		}
		return 0, nil
	}

	if s.cfg.Machine != "" && sess.Machine == "" {
		sess.Machine = s.cfg.Machine
	}
	if s.cfg.Developer != "" && sess.Developer == "" {
		sess.Developer = s.cfg.Developer
	}
	s.dropBranches(&sess)
	incremental := next.Offset > prev.Offset && prev.Offset > 0 && same
	if incremental {
		err = s.cfg.Sink.AppendSession(sess)
	} else {
		err = s.cfg.Sink.ReplaceSession(sess)
	}
	if err != nil {
		return 0, fmt.Errorf("store %s: %w", path, err)
	}
	// The summary is rebuilt from the rows either way, which is what keeps an
	// append from leaving a stale total behind.
	if err := s.cfg.Sink.RecomputeSession(sess.UID); err != nil {
		return 0, fmt.Errorf("summarise %s: %w", sess.UID, err)
	}

	next.Scanned = s.cfg.Now()
	if err := s.commitState(next, sess.UID); err != nil {
		return 0, fmt.Errorf("save state %s: %w", path, err)
	}
	return len(sess.Calls), nil
}

// dropBranches clears the branch names a parser read unless they were asked for.
func (s *Scanner) dropBranches(sess *model.SessionWrite) {
	if s.cfg.Branches {
		return
	}
	for i := range sess.Calls {
		sess.Calls[i].Branch = ""
	}
}

// commitState saves a cursor now, or — for a BatchSink — once the batch that
// carries its data has been flushed.
func (s *Scanner) commitState(st model.ScanState, uid string) error {
	s.stored = true
	b, ok := s.cfg.Sink.(BatchSink)
	if !ok {
		if err := s.cfg.Store.SaveScanState(st); err != nil {
			return err
		}
		// The log is present again, so whatever had been withdrawn comes back.
		return s.cfg.Store.ClearOrphaned(uid)
	}
	s.deferred = append(s.deferred, deferredState{state: st, uid: uid})
	if b.Pending() >= b.BatchSize() {
		return s.flush()
	}
	return nil
}

// flush sends a BatchSink's buffer and, only if that succeeded, saves the
// cursors it covered. On failure they are dropped, so the files are re-read.
func (s *Scanner) flush() error {
	b, ok := s.cfg.Sink.(BatchSink)
	if !ok {
		return nil
	}
	deferred := s.deferred
	s.deferred = nil
	if err := b.Flush(); err != nil {
		return fmt.Errorf("flush batch of %d files: %w", len(deferred), err)
	}
	for _, d := range deferred {
		if err := s.cfg.Store.SaveScanState(d.state); err != nil {
			return err
		}
		if err := s.cfg.Store.ClearOrphaned(d.uid); err != nil {
			return err
		}
	}
	return nil
}

// sameHead reports whether a file still begins with what the previous pass saw,
// which is the evidence that it was appended to rather than rewritten.
func sameHead(path string, prev model.ScanState) bool {
	return source.HeadMatches(path, prev.PrefixHash, prev.PrefixLen)
}

// ---------------------------------------------------------------- OpenCode

// scanOpenCode ingests every top-level session in the shared database.
//
// Returns (sessions seen, sessions changed, calls ingested). Unlike the file
// sources the unit here is a session rather than a file, so the counts describe
// sessions and are labelled as such on the status page.
func (s *Scanner) scanOpenCode(ctx context.Context, states map[string]model.ScanState, parser *source.OpenCodeParser) (seen, changed, ingested int, err error) {
	if _, err := os.Stat(parser.DBPath); err != nil {
		return 0, 0, 0, nil // not installed; not an error
	}
	ids, err := openCodeSessionIDs(parser.DBPath)
	if err != nil {
		return 0, 0, 0, err
	}
	seen = len(ids)

	// Keyed by the same "<agent>:<id>" the state rows use.
	prev := make(map[string]model.ScanState, len(ids))
	for _, id := range ids {
		if st, ok := states[parser.Agent()+":"+id]; ok {
			prev[id] = st
		}
	}

	sessions, next, err := parser.ParseAll(ids, prev, s.cfg.Pricer)
	if err != nil {
		return seen, changed, ingested, err
	}

	for _, id := range ids {
		if ctx.Err() != nil {
			return seen, changed, ingested, ctx.Err()
		}
		state := next[id]
		sess := sessions[id]
		if sess.UID == "" {
			continue
		}
		// The cursor is a maximum update time, so a session is either unchanged
		// or has new rows; there is no partial state to reconcile and nothing to
		// gain from rewriting a session that has not moved.
		if p := prev[id]; p.Offset > 0 && state.Offset == p.Offset {
			continue
		}
		changed++
		// The parse above resumed past the stored cursor and returned only the
		// new rows, so a replacement commit would delete every call already
		// stored for this session. Only a first read — the one at a zero
		// cursor, which saw the whole session — may be committed as a
		// replacement. This is the same append-versus-replace rule ingest()
		// applies to the file sources, from the same evidence.
		if s.cfg.Machine != "" && sess.Machine == "" {
			sess.Machine = s.cfg.Machine
		}
		if s.cfg.Developer != "" && sess.Developer == "" {
			sess.Developer = s.cfg.Developer
		}
		s.dropBranches(&sess)
		commit := s.cfg.Sink.AppendSession
		if prev[id].Offset == 0 {
			commit = s.cfg.Sink.ReplaceSession
		}
		if err := commit(sess); err != nil {
			return seen, changed, ingested, err
		}
		if err := s.cfg.Sink.RecomputeSession(sess.UID); err != nil {
			return seen, changed, ingested, err
		}
		state.Scanned = s.cfg.Now()
		if err := s.commitState(state, sess.UID); err != nil {
			return seen, changed, ingested, err
		}
		ingested += len(sess.Calls)
	}
	if err := s.flush(); err != nil {
		return seen, changed, ingested, err
	}
	return seen, changed, ingested, nil
}

// openCodeSessionIDs lists the sessions a pass should consider.
//
// It reads whichever session tables the database holds, because OpenCode 2
// migrated into `session_v2` and copies rather than moves: a session created
// since the upgrade exists only there. Enumerating `session` alone reported a
// clean, plausible, understated set of sessions — every OpenCode 2 session was
// simply absent from the dashboard, with nothing in the status line to say so.
func openCodeSessionIDs(dbPath string) ([]string, error) {
	db, err := source.OpenReadOnly(dbPath)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	return source.OpenCodeSessionIDs(db)
}

// ---------------------------------------------------------------- discovery

// discover lists the source files for one agent.
func discover(src Source) ([]string, error) {
	roots := append([]string{src.Root}, src.AltRoots...)
	skip := map[string]bool{}
	for _, d := range src.SkipDirs {
		skip[d] = true
	}

	var out []string
	seen := map[string]bool{}
	var walked []string // real paths of the roots already walked

	for _, root := range roots {
		if root == "" {
			continue
		}
		if _, err := os.Stat(root); err != nil {
			continue // not installed; not an error
		}
		// Two roots can be one tree: ~/.config/claude can be a link to
		// ~/.claude, and CLAUDE_CONFIG_DIR can name either. Walking both would
		// read every log twice under two paths, so a root that resolves to, or
		// into, one already walked is skipped and the first path stands.
		if real, err := filepath.EvalSymlinks(root); err == nil {
			if within(real, walked) {
				continue
			}
			walked = append(walked, real)
		}

		walk := func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil // an unreadable subtree is skipped, not fatal
			}
			if d.IsDir() {
				// The root's own name is exempt: these sources are rooted at
				// dot-directories like ~/.gemini, and applying the hidden-directory
				// rule to the root skips the entire tree.
				if path == root {
					return nil
				}
				name := d.Name()
				if strings.HasPrefix(name, ".") || skip[name] {
					return filepath.SkipDir
				}
				if !src.Recurse {
					return filepath.SkipDir
				}
				return nil
			}
			if strings.EqualFold(filepath.Ext(path), src.Ext) && (src.Match == nil || src.Match(path)) {
				if !seen[path] {
					seen[path] = true
					out = append(out, path)
				}
			}
			return nil
		}
		if err := filepath.WalkDir(root, walk); err != nil {
			return nil, err
		}
	}
	sort.Strings(out)
	if src.Select != nil {
		out = src.Select(out)
	}
	return out, nil
}

// within reports whether path is one of roots or lies inside one.
func within(path string, roots []string) bool {
	for _, r := range roots {
		if path == r || strings.HasPrefix(path, r+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

// markVanished flags sessions whose source file has disappeared.
//
// The calls stay. A session log that has been rotated or deleted is exactly the
// case the individual call rows exist for: deleting the summary with it would
// mean that asking "what did I spend in March" stops working the moment March's
// logs are cleaned up. What is withdrawn is the transcript, and the flag is what
// tells the page not to offer it.
//
// The scan_state rows do go, so a dead path is not re-stat-ed on every pass.
func (s *Scanner) markVanished(states map[string]model.ScanState) (int, error) {
	var gone []string
	var uids []string
	for path, st := range states {
		if st.Path == "" {
			continue
		}
		if strings.HasPrefix(st.Path, "opencode:") || strings.HasPrefix(st.Path, "kilo:") || strings.HasPrefix(st.Path, dbStatePrefix) {
			continue
		}
		if _, err := os.Stat(path); err != nil {
			gone = append(gone, path)
			if st.SessionUID != "" {
				uids = append(uids, st.SessionUID)
			}
		}
	}
	if len(gone) == 0 {
		return 0, nil
	}
	if err := s.cfg.Store.ForgetScanStates(gone); err != nil {
		return 0, err
	}
	if err := s.cfg.Store.MarkOrphaned(uids); err != nil {
		return 0, err
	}
	if o, ok := s.cfg.Sink.(OrphanSink); ok && len(uids) > 0 {
		if err := o.MarkOrphaned(uids); err != nil {
			return 0, err
		}
	}
	return len(gone), nil
}

func (s *Scanner) recordStatus(agent string, seen, changed, ingested int, err error) {
	msg := ""
	if err != nil {
		msg = err.Error()
	}
	st := model.ScanStatus{
		Agent:         agent,
		LastScanAt:    s.cfg.Now(),
		FilesSeen:     seen,
		FilesChanged:  changed,
		CallsIngested: ingested,
		Error:         msg,
		LastFull:      changed > 0,
	}
	if changed > 0 {
		st.LastFullAt = s.cfg.Now()
	}
	if err := s.cfg.Store.RecordScanStatus(agent, st); err != nil {
		s.log.Warn("could not record scan status", "agent", agent, "error", err)
	}
}

// defaultSkipDirs are directories that never contain session logs but can hold
// thousands of files.
var defaultSkipDirs = []string{"node_modules", ".git", "__pycache__", "target", "dist", "build"}

// HomeRelativeRoots is where each agent keeps its session logs, as a path
// relative to the user's home directory.
//
// It is exported because the same six locations are needed by anything that has
// to tell a reader where to look: the web layer's source panel shows a path for
// every agent so a miss can be acted on, and a hint pointing somewhere the
// scanner never looked is worse than no hint at all. Keeping the list here means
// the hint and the scan cannot disagree — which is the defect this replaced, where
// the two lists were duplicated and nothing checked they agreed.
//
// OpenCode is a file rather than a tree, so it is a path to a database; the
// scanner takes it separately from the tree-shaped sources.
var HomeRelativeRoots = map[string]string{
	model.AgentPi:       ".pi/agent/sessions",
	model.AgentClaude:   ".claude/projects",
	model.AgentCodex:    ".codex/sessions",
	model.AgentGemini:   ".gemini",
	model.AgentAgy:      ".gemini/antigravity/conversations",
	model.AgentOpencode: ".local/share/opencode/opencode.db",

	// Tier 1. Most have more than one location (per OS, per editor, per
	// rename); this is the Linux default shown in the source panel, and
	// tier1Sources and DefaultDBSources list the rest.
	model.AgentCursor:   ".config/Cursor/User/globalStorage/state.vscdb",
	model.AgentCopilot:  ".copilot/session-state",
	model.AgentDroid:    ".factory/sessions",
	model.AgentKiro:     ".kiro/sessions/cli",
	model.AgentGoose:    ".local/share/goose/sessions/sessions.db",
	model.AgentRoo:      ".config/Code/User/globalStorage/rooveterinaryinc.roo-cline/tasks",
	model.AgentKilo:     ".config/Code/User/globalStorage/kilocode.kilo-code/tasks",
	model.AgentOpenClaw: ".openclaw/agents",
	model.AgentHermes:   ".hermes/state.db",
	model.AgentGrok:     ".grok/sessions",
	model.AgentKimi:     ".kimi/sessions",
	model.AgentQwen:     ".qwen/projects",
	model.AgentDSH:      ".dsh/sessions",
	model.AgentCline:    ".config/Code/User/globalStorage/saoudrizwan.claude-dev/tasks",
	model.AgentZCode:    ".zcode/cli/db/db.sqlite",
}

// HomeRelativeRoot returns one agent's log location relative to the home
// directory, and whether this build knows the agent at all.
func HomeRelativeRoot(agent string) (string, bool) {
	rel, ok := HomeRelativeRoots[agent]
	return rel, ok
}

// DefaultSources returns the agents this project knows how to read, located
// under the given home directory.
//
// The roots come from HomeRelativeRoots rather than being spelled out here, so
// the location shown on the page and the location walked are the same value.
func DefaultSources(home string) ([]Source, string) {
	root := func(agent string) string { return filepath.Join(home, HomeRelativeRoots[agent]) }
	sources := []Source{
		{
			Agent: model.AgentPi, Root: root(model.AgentPi),
			Ext: ".jsonl", Recurse: true, SkipDirs: defaultSkipDirs,
			parserFor: func() source.Parser { return source.NewPiParser() },
		},
		{
			Agent: model.AgentClaude, Root: root(model.AgentClaude),
			AltRoots: ClaudeAltRoots(home, os.Getenv("CLAUDE_CONFIG_DIR")),
			Ext:      ".jsonl", Recurse: true, SkipDirs: defaultSkipDirs,
			parserFor: func() source.Parser { return source.NewClaudeParser() },
		},
		{
			Agent: model.AgentCodex, Root: root(model.AgentCodex),
			Ext: ".jsonl", Recurse: true, SkipDirs: defaultSkipDirs,
			parserFor: func() source.Parser { return source.NewCodexParser() },
		},
		{
			Agent: model.AgentGemini, Root: root(model.AgentGemini),
			Ext: ".jsonl", Recurse: true, SkipDirs: defaultSkipDirs,
			parserFor: func() source.Parser { return source.NewGeminiParser() },
		},
		{
			Agent: model.AgentAgy, Root: root(model.AgentAgy),
			AltRoots:  []string{filepath.Join(home, ".gemini/antigravity-cli/conversations")},
			Ext:       ".db",
			Recurse:   false,
			SkipDirs:  defaultSkipDirs,
			parserFor: func() source.Parser { return source.NewAntigravityParser() },
		},
	}
	sources = append(sources, tier1Sources(home)...)
	return sources, root(model.AgentOpencode)
}

// ClaudeAltRoots are the places Claude Code keeps its logs besides
// ~/.claude/projects: under each directory CLAUDE_CONFIG_DIR names (it takes a
// comma-separated list), and under ~/.config/claude, where newer Claude Code
// versions write by default. configDir is the value of CLAUDE_CONFIG_DIR.
//
// Roots that turn out to be the same tree are walked once; discover sees to
// that.
func ClaudeAltRoots(home, configDir string) []string {
	var out []string
	for _, d := range strings.Split(configDir, ",") {
		d = strings.TrimSpace(d)
		if d == "" {
			continue
		}
		if d == "~" || strings.HasPrefix(d, "~/") {
			d = filepath.Join(home, strings.TrimPrefix(d, "~"))
		}
		out = append(out, filepath.Join(d, "projects"))
	}
	return append(out, filepath.Join(home, ".config", "claude", "projects"))
}

// testLogger is referenced by the package tests; declared here so the tests do
// not have to import slog.
func testLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

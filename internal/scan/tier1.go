package scan

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/tonym128/dashd/internal/model"
	"github.com/tonym128/dashd/internal/source"
)

// DBSource is an agent that keeps every session in one SQLite database.
//
// A database is re-read only when it changes, and then in full: these readers
// return whole sessions. Each session is compared with a fingerprint of what
// was stored for it last time, so only the sessions that moved are written —
// and, for a push agent, sent.
type DBSource struct {
	Agent string
	// Paths are the candidate database files; those absent are skipped.
	Paths []string
	// MinInterval is the least time between reads of a database that changes
	// all the time, such as Cursor's, which is written on every keystroke.
	MinInterval time.Duration

	reader func() source.DBReader
}

// dbStatePrefix marks scan_state rows that describe a database or one of its
// sessions rather than a file, so the vanished-file check passes over them.
const dbStatePrefix = "db:"

func dbFileKey(agent, path string) string   { return dbStatePrefix + agent + ":file:" + path }
func dbSessionKey(agent, uid string) string { return dbStatePrefix + agent + ":session:" + uid }

// scanDB reads one database source.
func (s *Scanner) scanDB(ctx context.Context, src DBSource, states map[string]model.ScanState) (seen, changed, ingested int, err error) {
	reader := src.reader()
	for _, path := range src.Paths {
		if ctx.Err() != nil {
			return seen, changed, ingested, ctx.Err()
		}
		size, mtime, statErr := source.StatSource(path)
		if statErr != nil {
			continue // not installed; not an error
		}
		key := dbFileKey(src.Agent, path)
		prev := states[key]
		if prev.Offset > 0 && size == prev.Size && mtime.Equal(prev.ModTime) {
			continue
		}
		if src.MinInterval > 0 && !prev.Scanned.IsZero() && s.cfg.Now().Sub(prev.Scanned) < src.MinInterval {
			continue
		}
		sessions, err := reader.ReadDB(path, s.cfg.Pricer)
		if err != nil {
			return seen, changed, ingested, err
		}
		seen += len(sessions)
		for _, sess := range sessions {
			if sess.UID == "" {
				continue
			}
			skey := dbSessionKey(src.Agent, sess.UID)
			fp := sessionFingerprint(sess)
			if states[skey].PrefixHash == fp {
				continue
			}
			changed++
			if s.cfg.Machine != "" && sess.Machine == "" {
				sess.Machine = s.cfg.Machine
			}
			if s.cfg.Developer != "" && sess.Developer == "" {
				sess.Developer = s.cfg.Developer
			}
			s.dropBranches(&sess)
			if err := s.cfg.Sink.ReplaceSession(sess); err != nil {
				return seen, changed, ingested, fmt.Errorf("store %s: %w", sess.UID, err)
			}
			if err := s.cfg.Sink.RecomputeSession(sess.UID); err != nil {
				return seen, changed, ingested, fmt.Errorf("summarise %s: %w", sess.UID, err)
			}
			st := model.ScanState{Path: skey, Agent: src.Agent, Cursor: model.CursorWhole, Offset: 1,
				SessionUID: sess.UID, PrefixHash: fp, Scanned: s.cfg.Now()}
			if err := s.commitState(st, sess.UID); err != nil {
				return seen, changed, ingested, err
			}
			states[skey] = st
			ingested += len(sess.Calls)
		}
		if err := s.flush(); err != nil {
			return seen, changed, ingested, err
		}
		// The database's own row is saved last, after every session in it has
		// been committed, so a failure part-way re-reads it next pass.
		st := model.ScanState{Path: key, Agent: src.Agent, Cursor: model.CursorWhole, Offset: 1,
			Size: size, ModTime: mtime, Scanned: s.cfg.Now()}
		if err := s.cfg.Store.SaveScanState(st); err != nil {
			return seen, changed, ingested, err
		}
		states[key] = st
	}
	return seen, changed, ingested, nil
}

// sessionFingerprint summarises what a session would store, so an unchanged
// session is not rewritten.
func sessionFingerprint(sess model.SessionWrite) string {
	h := sha256.New()
	fmt.Fprintf(h, "%s|%s|%s|%d\n", sess.UID, sess.Project, sess.Title, len(sess.Calls))
	for _, c := range sess.Calls {
		fmt.Fprintf(h, "%s|%s|%d|%d|%d|%d|%d|%d|%.9f|%t\n", c.CallKey, c.Model, c.Time.UnixNano(),
			c.InputTokens, c.OutputTokens, c.CacheReadTokens, c.CacheWriteTokens, c.ReasoningTokens, c.CostUSD, c.Priced)
	}
	return hex.EncodeToString(h.Sum(nil))[:32]
}

// ---------------------------------------------------------------- locations

// appDataDirs are where desktop apps keep their data under home, on Linux,
// macOS and Windows; the ones that do not exist are skipped by the scan.
func appDataDirs(home string) []string {
	return []string{
		filepath.Join(home, ".config"),
		filepath.Join(home, "Library", "Application Support"),
		filepath.Join(home, "AppData", "Roaming"),
	}
}

// vscodeEditors are the VS Code family editors an extension can be installed
// in; each keeps its own globalStorage.
var vscodeEditors = []string{"Code", "Code - Insiders", "VSCodium", "Cursor", "Windsurf"}

// extensionTaskDirs are the task directories of a VS Code extension, across
// editors, operating systems and the remote VS Code Server.
func extensionTaskDirs(home, extension string) []string {
	var out []string
	for _, base := range appDataDirs(home) {
		for _, editor := range vscodeEditors {
			out = append(out, filepath.Join(base, editor, "User", "globalStorage", extension, "tasks"))
		}
	}
	return append(out, filepath.Join(home, ".vscode-server", "data", "User", "globalStorage", extension, "tasks"))
}

func baseIs(name string) func(string) bool {
	return func(path string) bool { return filepath.Base(path) == name }
}

// tier1Sources are the file-based Tier 1 agents.
func tier1Sources(home string) []Source {
	rel := func(p string) string { return filepath.Join(home, p) }
	taskSource := func(agent, extension string, extra []string, parser func() source.Parser) Source {
		dirs := append(extensionTaskDirs(home, extension), extra...)
		return Source{Agent: agent, Root: dirs[0], AltRoots: dirs[1:], Ext: ".json", Recurse: true,
			SkipDirs: defaultSkipDirs, Match: baseIs("ui_messages.json"), parserFor: parser}
	}
	return []Source{
		taskSource(model.AgentCline, "saoudrizwan.claude-dev",
			[]string{rel(".cline/data/tasks"), rel(".cline/tasks")}, source.NewClineParser),
		taskSource(model.AgentRoo, "rooveterinaryinc.roo-cline", nil, source.NewRooParser),
		taskSource(model.AgentKilo, "kilocode.kilo-code", nil, source.NewKiloCodeParser),
		{Agent: model.AgentCopilot, Root: rel(".copilot/session-state"), Ext: ".jsonl", Recurse: true,
			SkipDirs: defaultSkipDirs, Match: baseIs("events.jsonl"), parserFor: source.NewCopilotParser},
		{Agent: model.AgentDroid, Root: rel(".factory/sessions"), Ext: ".json", Recurse: true, SkipDirs: defaultSkipDirs,
			Match: func(p string) bool { return strings.HasSuffix(p, ".settings.json") }, parserFor: source.NewDroidParser},
		{Agent: model.AgentKiro, Root: rel(".kiro/sessions/cli"), Ext: ".json", Recurse: true, SkipDirs: defaultSkipDirs,
			parserFor: source.NewKiroParser},
		{Agent: model.AgentOpenClaw, Root: rel(".openclaw/agents"),
			AltRoots: []string{rel(".clawdbot/agents"), rel(".moltbot/agents")},
			Ext:      ".jsonl", Recurse: true, SkipDirs: defaultSkipDirs, parserFor: source.NewOpenClawParser},
		{Agent: model.AgentGrok, Root: rel(".grok/sessions"), Ext: ".jsonl", Recurse: true, SkipDirs: defaultSkipDirs,
			Match: baseIs("updates.jsonl"), parserFor: source.NewGrokParser},
		{Agent: model.AgentKimi, Root: rel(".kimi/sessions"), AltRoots: []string{rel(".kimi-code/sessions")},
			Ext: ".jsonl", Recurse: true, SkipDirs: defaultSkipDirs, Match: baseIs("wire.jsonl"), parserFor: source.NewKimiParser},
		{Agent: model.AgentQwen, Root: rel(".qwen/projects"), Ext: ".jsonl", Recurse: true, SkipDirs: defaultSkipDirs,
			Match: func(p string) bool {
				return strings.Contains(filepath.ToSlash(p), "/chats/")
			}, parserFor: source.NewQwenParser},
		{Agent: model.AgentDSH, Root: rel(".dsh/sessions"), Ext: ".jsonl", Recurse: true, SkipDirs: defaultSkipDirs,
			Match:  func(p string) bool { _, ok := source.DSHGeneration(p); return ok },
			Select: source.NewestDSHGeneration, parserFor: source.NewDSHParser},
	}
}

// DefaultDBSources are the database-based Tier 1 agents.
func DefaultDBSources(home string) []DBSource {
	rel := func(p string) string { return filepath.Join(home, p) }
	var cursor []string
	for _, base := range appDataDirs(home) {
		cursor = append(cursor, filepath.Join(base, "Cursor", "User", "globalStorage", "state.vscdb"))
	}
	return []DBSource{
		{Agent: model.AgentCursor, Paths: cursor, MinInterval: 5 * time.Minute, reader: source.NewCursorReader},
		{Agent: model.AgentGoose, Paths: []string{
			rel(".local/share/goose/sessions/sessions.db"),
			rel("Library/Application Support/goose/sessions/sessions.db"),
			rel(".local/share/Block/goose/sessions/sessions.db"),
			rel("AppData/Roaming/Block/goose/data/sessions/sessions.db"),
		}, reader: source.NewGooseReader},
		{Agent: model.AgentHermes, Paths: []string{rel(".hermes/state.db")}, reader: source.NewHermesReader},
		{Agent: model.AgentZCode, Paths: []string{rel(".zcode/cli/db/db.sqlite")}, reader: source.NewZCodeReader},
	}
}

// KiloDBPath is where Kilo CLI keeps its database under home.
func KiloDBPath(home string) string {
	return filepath.Join(home, ".local", "share", "kilo", "kilo.db")
}

// ProbeResult is what one agent's logs hold, read without storing anything.
type ProbeResult struct {
	Agent      string
	Unverified bool
	// Locations are the files or databases found.
	Locations []string
	Sessions  int
	Calls     int
	Input     int64
	Output    int64
	CacheRead int64
	CostUSD   float64
	Models    map[string]int
	// Errors are the files that failed to parse, with why.
	Errors []string
}

// Probe reads one agent's logs under home and reports what it found, writing
// nothing. It is how a user checks an unverified parser against their own
// install before trusting its totals.
func Probe(home, opencodeDB, agent string, pricer *source.Pricer) (ProbeResult, error) {
	res := ProbeResult{Agent: agent, Unverified: source.Unverified[agent], Models: map[string]int{}}
	known := false
	add := func(sess model.SessionWrite) {
		if len(sess.Calls) == 0 {
			return
		}
		res.Sessions++
		for _, c := range sess.Calls {
			res.Calls++
			res.Input += int64(c.InputTokens)
			res.Output += int64(c.OutputTokens + c.ReasoningTokens)
			res.CacheRead += int64(c.CacheReadTokens)
			res.CostUSD += c.CostUSD
			res.Models[c.Model]++
		}
	}
	sources, defaultOpenCode := DefaultSources(home)
	for _, src := range sources {
		if src.Agent != agent {
			continue
		}
		known = true
		paths, err := discover(src)
		if err != nil {
			return res, err
		}
		for _, p := range paths {
			res.Locations = append(res.Locations, p)
			sess, _, err := src.parserFor().Parse(p, model.ScanState{}, pricer)
			if err != nil {
				res.Errors = append(res.Errors, fmt.Sprintf("%s: %v", p, err))
				continue
			}
			add(sess)
		}
	}
	for _, src := range DefaultDBSources(home) {
		if src.Agent != agent {
			continue
		}
		known = true
		for _, p := range src.Paths {
			if _, _, err := source.StatSource(p); err != nil {
				continue
			}
			res.Locations = append(res.Locations, p)
			sessions, err := src.reader().ReadDB(p, pricer)
			if err != nil {
				res.Errors = append(res.Errors, fmt.Sprintf("%s: %v", p, err))
				continue
			}
			for _, sess := range sessions {
				add(sess)
			}
		}
	}
	var parser *source.OpenCodeParser
	switch agent {
	case model.AgentOpencode:
		if opencodeDB == "" {
			opencodeDB = defaultOpenCode
		}
		parser = source.NewOpenCodeParser(opencodeDB)
	case model.AgentKilo:
		parser = source.NewKiloCLIParser(KiloDBPath(home))
	}
	if parser != nil {
		known = true
		if _, _, err := source.StatSource(parser.DBPath); err == nil {
			res.Locations = append(res.Locations, parser.DBPath)
			ids, err := openCodeSessionIDs(parser.DBPath)
			if err != nil {
				res.Errors = append(res.Errors, fmt.Sprintf("%s: %v", parser.DBPath, err))
			} else {
				sessions, _, err := parser.ParseAll(ids, nil, pricer)
				if err != nil {
					res.Errors = append(res.Errors, fmt.Sprintf("%s: %v", parser.DBPath, err))
				}
				for _, id := range ids {
					add(sessions[id])
				}
			}
		}
	}
	if !known {
		return res, fmt.Errorf("unknown agent %q", agent)
	}
	return res, nil
}

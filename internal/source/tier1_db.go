package source

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/tonym128/dashd/internal/model"
)

// The Tier 1 agents that keep every session in one SQLite database: Goose,
// Hermes Agent, ZCode and Cursor. (Kilo CLI does too, but in OpenCode's
// layout, so the OpenCode reader serves it; see NewKiloCLIParser.)
//
// UNVERIFIED: written from public documentation and other trackers' parsers;
// see Unverified.

// Unverified lists the agents whose parsers have not yet been checked against
// a real install. `dashd doctor -probe <agent>` parses a user's own files
// without storing anything, which is how one is confirmed.
var Unverified = map[string]bool{
	model.AgentCursor: true, model.AgentCopilot: true, model.AgentDroid: true, model.AgentKiro: true,
	model.AgentGoose: true, model.AgentRoo: true, model.AgentKilo: true, model.AgentOpenClaw: true,
	model.AgentHermes: true, model.AgentGrok: true, model.AgentKimi: true, model.AgentQwen: true,
	model.AgentDSH: true, model.AgentCline: true, model.AgentZCode: true,
}

// DBReader reads every session in an agent's database. The scanner decides
// which sessions changed by comparing each with what it stored last time, so
// a reader returns whole sessions, never increments.
type DBReader interface {
	Agent() string
	ReadDB(path string, pricer *Pricer) ([]model.SessionWrite, error)
}

type dbReader struct {
	agent string
	read  func(db *sql.DB, path string, pricer *Pricer) ([]model.SessionWrite, error)
}

func (r dbReader) Agent() string { return r.agent }

func (r dbReader) ReadDB(path string, pricer *Pricer) ([]model.SessionWrite, error) {
	db, err := openReadOnly(path)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	defer db.Close()
	out, err := r.read(db, path, pricer)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	return out, nil
}

// columns lists a table's columns; an absent table has none.
func columns(db *sql.DB, table string) (map[string]bool, error) {
	rows, err := db.Query(`SELECT name FROM pragma_table_info(?)`, table)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		out[n] = true
	}
	return out, rows.Err()
}

// col is the first of names the table has, as a SELECT expression, or a
// literal when it has none of them.
func col(cols map[string]bool, prefix, fallback string, names ...string) string {
	for _, n := range names {
		if cols[n] {
			return prefix + `"` + n + `"`
		}
	}
	return fallback
}

// coalesce is the first non-null of the named columns the table has.
func coalesce(cols map[string]bool, names ...string) string {
	var have []string
	for _, n := range names {
		if cols[n] {
			have = append(have, `"`+n+`"`)
		}
	}
	switch len(have) {
	case 0:
		return "NULL"
	case 1:
		return have[0]
	}
	return "COALESCE(" + strings.Join(have, ", ") + ")"
}

// sessionsByUID groups built sessions in first-seen order.
type sessionsByUID struct {
	order []string
	by    map[string]*sessionBuilder
}

func (s *sessionsByUID) get(uid, agent, project string) *sessionBuilder {
	if s.by == nil {
		s.by = map[string]*sessionBuilder{}
	}
	b, ok := s.by[uid]
	if !ok {
		b = newSessionBuilder(uid, agent, project)
		s.by[uid] = b
		s.order = append(s.order, uid)
	}
	b.setProject(project)
	return b
}

func (s *sessionsByUID) build(path string) []model.SessionWrite {
	out := make([]model.SessionWrite, 0, len(s.order))
	for _, uid := range s.order {
		out = append(out, s.by[uid].build(path))
	}
	return out
}

// ---------------------------------------------------------------- Goose

// NewGooseReader reads Goose's sessions.db. Each session row carries its
// running token totals, so a session is one call, replaced as it grows.
func NewGooseReader() DBReader {
	return dbReader{agent: model.AgentGoose, read: readGoose}
}

func readGoose(db *sql.DB, path string, pricer *Pricer) ([]model.SessionWrite, error) {
	cols, err := columns(db, "sessions")
	if err != nil || !cols["id"] {
		return nil, err
	}
	q := `SELECT CAST(id AS TEXT), ` +
		col(cols, "", "''", "model_config_json") + `, ` +
		col(cols, "", "''", "working_dir") + `, ` +
		coalesce(cols, "updated_at", "created_at") + `, ` +
		col(cols, "", "0", "accumulated_input_tokens", "input_tokens") + `, ` +
		col(cols, "", "0", "accumulated_output_tokens", "output_tokens") + ` FROM sessions`
	rows, err := db.Query(q)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var all sessionsByUID
	for rows.Next() {
		var id string
		var config, dir sql.NullString
		var when any
		var in, out sql.NullInt64
		if err := rows.Scan(&id, &config, &dir, &when, &in, &out); err != nil {
			return nil, err
		}
		modelName := "unknown"
		var mc map[string]any
		if jsonUnmarshalString(config.String, &mc) {
			modelName = firstNonEmpty(str(mc, "model_name"), modelName)
		}
		c := model.Call{Model: modelName, Time: anyTime(sqlTime(when)), CallKey: "total",
			InputTokens: int(max(0, in.Int64)), OutputTokens: int(max(0, out.Int64))}
		price(pricer, &c)
		all.get(model.AgentGoose+":"+id, model.AgentGoose, dir.String).addCall(c)
	}
	return all.build(path), rows.Err()
}

// ---------------------------------------------------------------- Hermes

// NewHermesReader reads Hermes Agent's state.db. Each session row carries
// its token totals; reasoning is part of output, as Hermes bills it.
func NewHermesReader() DBReader {
	return dbReader{agent: model.AgentHermes, read: readHermes}
}

func readHermes(db *sql.DB, path string, pricer *Pricer) ([]model.SessionWrite, error) {
	cols, err := columns(db, "sessions")
	if err != nil || !cols["id"] {
		return nil, err
	}
	q := `SELECT CAST(id AS TEXT), ` +
		col(cols, "", "''", "model") + `, ` +
		col(cols, "", "''", "cwd", "working_dir", "directory") + `, ` +
		coalesce(cols, "ended_at", "started_at") + `, ` +
		col(cols, "", "0", "input_tokens") + `, ` + col(cols, "", "0", "output_tokens") + `, ` +
		col(cols, "", "0", "cache_read_tokens") + `, ` + col(cols, "", "0", "cache_write_tokens") + `, ` +
		col(cols, "", "0", "reasoning_tokens") + ` FROM sessions`
	rows, err := db.Query(q)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var all sessionsByUID
	for rows.Next() {
		var id string
		var modelName, dir sql.NullString
		var when any
		var in, out, cr, cw, reasoning sql.NullInt64
		if err := rows.Scan(&id, &modelName, &dir, &when, &in, &out, &cr, &cw, &reasoning); err != nil {
			return nil, err
		}
		visible, r := visibleOutput(max(0, out.Int64), reasoning.Int64)
		c := model.Call{Model: firstNonEmpty(strings.TrimSpace(modelName.String), "unknown"), Time: anyTime(sqlTime(when)), CallKey: "total",
			InputTokens: int(max(0, in.Int64)), OutputTokens: int(visible), ReasoningTokens: int(r),
			CacheReadTokens: int(max(0, cr.Int64)), CacheWriteTokens: int(max(0, cw.Int64))}
		priceGenerated(pricer, &c, int(visible+r))
		all.get(model.AgentHermes+":"+id, model.AgentHermes, dir.String).addCall(c)
	}
	return all.build(path), rows.Err()
}

// ---------------------------------------------------------------- ZCode

// NewZCodeReader reads ZCode's (Z.ai) CLI database, ~/.zcode/cli/db/db.sqlite:
// one model_usage row per completed call. Input includes the cached part.
func NewZCodeReader() DBReader {
	return dbReader{agent: model.AgentZCode, read: readZCode}
}

func readZCode(db *sql.DB, path string, pricer *Pricer) ([]model.SessionWrite, error) {
	m, err := columns(db, "model_usage")
	if err != nil || !m["id"] {
		return nil, err
	}
	s, err := columns(db, "session")
	if err != nil {
		return nil, err
	}
	dir, join := "''", ""
	if s["id"] && s["directory"] {
		dir, join = `s."directory"`, ` LEFT JOIN session s ON s.id = m.session_id`
	}
	where := ""
	if m["status"] {
		where = ` WHERE m.status = 'completed'`
	}
	q := `SELECT CAST(m.id AS TEXT), CAST(m.session_id AS TEXT), ` + col(m, "m.", "NULL", "started_at", "created_at") + `, ` +
		col(m, "m.", "''", "model_id", "model") + `, m.input_tokens, m.output_tokens, ` +
		col(m, "m.", "0", "cache_creation_input_tokens") + `, ` + col(m, "m.", "0", "cache_read_input_tokens") + `, ` +
		dir + ` FROM model_usage m` + join + where + ` ORDER BY m.rowid`
	rows, err := db.Query(q)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var all sessionsByUID
	for rows.Next() {
		var id, sid string
		var when any
		var modelName, project sql.NullString
		var in, out, cc, cr sql.NullInt64
		if err := rows.Scan(&id, &sid, &when, &modelName, &in, &out, &cc, &cr, &project); err != nil {
			return nil, err
		}
		input := max(0, in.Int64)
		cacheRead := min(max(0, cr.Int64), input)
		cacheWrite := min(max(0, cc.Int64), input-cacheRead)
		c := model.Call{Model: firstNonEmpty(modelName.String, "unknown"), Time: anyTime(sqlTime(when)), CallKey: "usage:" + id,
			InputTokens: int(input - cacheRead - cacheWrite), OutputTokens: int(max(0, out.Int64)),
			CacheReadTokens: int(cacheRead), CacheWriteTokens: int(cacheWrite)}
		price(pricer, &c)
		all.get(model.AgentZCode+":"+sid, model.AgentZCode, project.String).addCall(c)
	}
	return all.build(path), rows.Err()
}

// ---------------------------------------------------------------- Cursor

// NewCursorReader reads Cursor's chat history from its global state.vscdb.
// Each AI message ("bubble", type 2) that Cursor recorded token counts for is
// a call, filed under its composer (the chat). Cursor does not record counts
// for every message, so the figures can understate its use.
func NewCursorReader() DBReader {
	return dbReader{agent: model.AgentCursor, read: readCursor}
}

func readCursor(db *sql.DB, path string, pricer *Pricer) ([]model.SessionWrite, error) {
	if cols, err := columns(db, "cursorDiskKV"); err != nil || !cols["key"] {
		return nil, err
	}
	composers := map[string]struct {
		model string
		when  any
	}{}
	// A value that is not JSON reads as an empty object: json_extract on it
	// would fail the whole query, and SQLite does not promise to test
	// json_valid first when both sit in a WHERE.
	rows, err := db.Query(`SELECT substr(key, 14), json_extract(v, '$.modelConfig.modelName'), json_extract(v, '$.createdAt')
		FROM (SELECT key, CASE WHEN json_valid(CAST(value AS TEXT)) THEN CAST(value AS TEXT) ELSE '{}' END AS v
		      FROM cursorDiskKV WHERE key LIKE 'composerData:%')`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id string
		var m sql.NullString
		var when any
		if err := rows.Scan(&id, &m, &when); err != nil {
			rows.Close()
			return nil, err
		}
		composers[id] = struct {
			model string
			when  any
		}{m.String, when}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	rows, err = db.Query(`SELECT key, json_extract(v, '$.tokenCount.inputTokens'), json_extract(v, '$.tokenCount.outputTokens'),
		COALESCE(json_extract(v, '$.modelInfo.modelName'), json_extract(v, '$.model')), json_extract(v, '$.createdAt')
		FROM (SELECT key, rowid AS r, CASE WHEN json_valid(CAST(value AS TEXT)) THEN CAST(value AS TEXT) ELSE '{}' END AS v
		      FROM cursorDiskKV WHERE key LIKE 'bubbleId:%')
		WHERE json_extract(v, '$.type') = 2
		  AND COALESCE(json_extract(v, '$.tokenCount.inputTokens'), 0) + COALESCE(json_extract(v, '$.tokenCount.outputTokens'), 0) > 0
		ORDER BY r`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var all sessionsByUID
	for rows.Next() {
		var key string
		var in, out sql.NullInt64
		var m sql.NullString
		var when any
		if err := rows.Scan(&key, &in, &out, &m, &when); err != nil {
			return nil, err
		}
		parts := strings.SplitN(strings.TrimPrefix(key, "bubbleId:"), ":", 2)
		if len(parts) != 2 {
			continue
		}
		comp := composers[parts[0]]
		ts := anyTime(sqlTime(when))
		if ts.IsZero() {
			ts = anyTime(sqlTime(comp.when))
		}
		c := model.Call{Model: firstNonEmpty(m.String, comp.model, "unknown"), Time: ts, CallKey: "bubble:" + parts[1],
			InputTokens: int(max(0, in.Int64)), OutputTokens: int(max(0, out.Int64))}
		price(pricer, &c)
		all.get(model.AgentCursor+":"+parts[0], model.AgentCursor, "").addCall(c)
	}
	return all.build(path), rows.Err()
}

// sqlTime turns a scanned SQLite value into something anyTime reads.
func sqlTime(v any) any {
	switch t := v.(type) {
	case int64:
		return float64(t)
	case []byte:
		return string(t)
	}
	return v
}

func jsonUnmarshalString(s string, v any) bool {
	if s == "" {
		return false
	}
	return json.Unmarshal([]byte(s), v) == nil
}

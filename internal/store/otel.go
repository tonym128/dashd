package store

import (
	"context"
	"database/sql"
	"fmt"
	"time"
)

// OTelCall is one stored call as the OpenTelemetry exporter needs it.
type OTelCall struct {
	SessionUID, CallKey string
	Agent, Project      string
	Model, Machine      string
	Developer, Subagent string
	// TS is when the call completed, in Unix seconds.
	TS         int64
	LLMSeconds float64
	Input      int64
	Output     int64
	CacheRead  int64
	CacheWrite int64
	Reasoning  int64
	Cost       float64
	Priced     bool
}

// OTelTool is one stored tool call as the exporter needs it.
type OTelTool struct {
	SessionUID, CallKey string
	Agent, Project      string
	Machine, Developer  string
	Tool                string
	TS                  int64
	Seconds             float64
	IsError             bool
}

// otelUnsent is the clause that keeps records already in the ledger out.
// Undated records are left out too: a span needs a time, and inventing one
// would put the record in 1970 or in the wrong hour.
const (
	otelUnsentCall = `c.ts > 0 AND NOT EXISTS (SELECT 1 FROM otel_sent o
		WHERE o.kind = 'call' AND o.session_uid = c.session_uid AND o.call_key = c.call_key)`
	otelUnsentTool = `t.ts > 0 AND NOT EXISTS (SELECT 1 FROM otel_sent o
		WHERE o.kind = 'tool' AND o.session_uid = t.session_uid AND o.call_key = t.call_key)`
)

// UnsentOTelCalls returns up to limit calls matching f that have not been
// exported yet, oldest first.
func (s *Store) UnsentOTelCalls(ctx context.Context, f Filter, limit int) ([]OTelCall, error) {
	where, args := f.whereExtra("c", "ts", otelUnsentCall)
	rows, err := s.q.QueryContext(ctx, `
		SELECT c.session_uid, c.call_key, c.agent, c.project, c.model, c.machine,
		       c.developer, c.subagent, c.ts, c.llm_seconds, c.input_tokens,
		       c.output_tokens, c.cache_read_tokens, c.cache_write_tokens,
		       c.reasoning_tokens, c.cost_usd, c.priced
		FROM call c`+where+` ORDER BY c.ts, c.session_uid, c.call_key LIMIT ?`,
		append(args, limit)...)
	if err != nil {
		return nil, fmt.Errorf("unsent calls: %w", err)
	}
	defer rows.Close()
	var out []OTelCall
	for rows.Next() {
		var c OTelCall
		var priced int
		if err := rows.Scan(&c.SessionUID, &c.CallKey, &c.Agent, &c.Project, &c.Model, &c.Machine,
			&c.Developer, &c.Subagent, &c.TS, &c.LLMSeconds, &c.Input, &c.Output, &c.CacheRead,
			&c.CacheWrite, &c.Reasoning, &c.Cost, &priced); err != nil {
			return nil, err
		}
		c.Priced = priced != 0
		out = append(out, c)
	}
	return out, rows.Err()
}

// UnsentOTelTools returns up to limit tool calls matching f that have not been
// exported yet, oldest first. A tool call's developer is its session's.
func (s *Store) UnsentOTelTools(ctx context.Context, f Filter, limit int) ([]OTelTool, error) {
	where, args := f.whereToolCall("t")
	if where == "" {
		where = " WHERE " + otelUnsentTool
	} else {
		where += " AND " + otelUnsentTool
	}
	rows, err := s.q.QueryContext(ctx, `
		SELECT t.session_uid, t.call_key, t.agent, t.project, t.machine,
		       COALESCE(se.developer, ''), t.tool, t.ts, t.seconds, t.is_error
		FROM tool_call t LEFT JOIN session se ON se.uid = t.session_uid`+where+`
		ORDER BY t.ts, t.session_uid, t.call_key LIMIT ?`, append(args, limit)...)
	if err != nil {
		return nil, fmt.Errorf("unsent tool calls: %w", err)
	}
	defer rows.Close()
	var out []OTelTool
	for rows.Next() {
		var t OTelTool
		var isErr int
		if err := rows.Scan(&t.SessionUID, &t.CallKey, &t.Agent, &t.Project, &t.Machine,
			&t.Developer, &t.Tool, &t.TS, &t.Seconds, &isErr); err != nil {
			return nil, err
		}
		t.IsError = isErr != 0
		out = append(out, t)
	}
	return out, rows.Err()
}

// MarkOTelSent records calls and tool calls as exported, so they are not sent
// again. Call it only once the collector has accepted them.
func (s *Store) MarkOTelSent(calls []OTelCall, tools []OTelTool, at time.Time) error {
	return s.InTx(func(tx *sql.Tx) error {
		stmt, err := tx.Prepare(`INSERT OR IGNORE INTO otel_sent (kind, session_uid, call_key, ts, sent_at)
			VALUES (?, ?, ?, ?, ?)`)
		if err != nil {
			return err
		}
		defer stmt.Close()
		for _, c := range calls {
			if _, err := stmt.Exec("call", c.SessionUID, c.CallKey, c.TS, at.Unix()); err != nil {
				return fmt.Errorf("mark call sent: %w", err)
			}
		}
		for _, t := range tools {
			if _, err := stmt.Exec("tool", t.SessionUID, t.CallKey, t.TS, at.Unix()); err != nil {
				return fmt.Errorf("mark tool call sent: %w", err)
			}
		}
		return nil
	})
}

// ResetOTelSent forgets every export, so the next one sends all history again.
func (s *Store) ResetOTelSent() error {
	_, err := s.q.Exec(`DELETE FROM otel_sent`)
	return err
}

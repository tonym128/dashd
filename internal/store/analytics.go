package store

import (
	"context"
	"fmt"
)

// SubagentStat is the main agent's or one subagent type's share of the spend.
// Subagent is "" for the main agent.
type SubagentStat struct {
	Subagent string  `json:"subagent"`
	Sessions int     `json:"sessions"`
	Calls    int     `json:"calls"`
	Tokens   int64   `json:"total_tokens"`
	Cost     float64 `json:"cost_usd"`
	// AvgContext is the mean prompt size (input plus cache read and write)
	// per call: how much context each call carried.
	AvgContext float64 `json:"avg_context_tokens"`
	ToolUses   int     `json:"tool_uses"`
}

// Subagents splits calls between the main agent and each subagent type.
//
// Only agents that record which subagent made a call (Claude Code today) can
// fill the split; every other call counts as the main agent's.
func (s *Store) Subagents(ctx context.Context, f Filter) ([]SubagentStat, error) {
	where, args := f.where("", "ts")
	rows, err := s.q.QueryContext(ctx, `
		SELECT subagent, COUNT(DISTINCT session_uid), COUNT(*),
		       COALESCE(SUM(total_tokens),0), COALESCE(SUM(cost_usd),0),
		       COALESCE(AVG(input_tokens + cache_read_tokens + cache_write_tokens),0),
		       COALESCE(SUM(tool_uses),0)
		FROM call`+where+`
		GROUP BY subagent ORDER BY SUM(cost_usd) DESC, subagent`, args...)
	if err != nil {
		return nil, fmt.Errorf("subagents: %w", err)
	}
	defer rows.Close()
	var out []SubagentStat
	for rows.Next() {
		var r SubagentStat
		if err := rows.Scan(&r.Subagent, &r.Sessions, &r.Calls, &r.Tokens, &r.Cost,
			&r.AvgContext, &r.ToolUses); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// SessionChildren returns the subagent sessions a session spawned, costliest
// first.
func (s *Store) SessionChildren(ctx context.Context, uid string) ([]SessionRow, error) {
	rows, err := s.q.QueryContext(ctx,
		`SELECT `+sessionColumns+` FROM session WHERE parent_uid = ? ORDER BY cost_usd DESC, uid`, uid)
	if err != nil {
		return nil, fmt.Errorf("session children %s: %w", uid, err)
	}
	defer rows.Close()
	var out []SessionRow
	for rows.Next() {
		r, err := scanSessionRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

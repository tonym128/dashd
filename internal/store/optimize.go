package store

import (
	"context"
	"fmt"
)

// OptimizeCall is one call as the cost-saving recommendations read it: who
// made it, where, on which model, and its token counts. Tokens and flags
// only, like every other rollup.
type OptimizeCall struct {
	SessionUID   string
	Agent        string
	Project      string
	Model        string
	Subagent     string
	TS           int64
	Input        int64
	Output       int64
	CacheRead    int64
	CacheWrite   int64
	CacheWrite1h int64
	Reasoning    int64
	Cost         float64
	Priced       bool
}

// OptimizeCalls streams every call matching f to fn, grouped by session and
// in time order within a session, so a reader can compare each call with the
// one before it.
func (s *Store) OptimizeCalls(ctx context.Context, f Filter, fn func(OptimizeCall) error) error {
	where, args := f.where("", "ts")
	rows, err := s.q.QueryContext(ctx, `
		SELECT session_uid, agent, project, model, subagent, ts,
		       input_tokens, output_tokens, cache_read_tokens, cache_write_tokens,
		       cache_write_1h_tokens, reasoning_tokens, cost_usd, priced
		FROM call`+where+` ORDER BY session_uid, ts, call_key`, args...)
	if err != nil {
		return fmt.Errorf("optimize calls: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var c OptimizeCall
		var priced int
		if err := rows.Scan(&c.SessionUID, &c.Agent, &c.Project, &c.Model, &c.Subagent, &c.TS,
			&c.Input, &c.Output, &c.CacheRead, &c.CacheWrite, &c.CacheWrite1h, &c.Reasoning,
			&c.Cost, &priced); err != nil {
			return err
		}
		c.Priced = priced != 0
		if err := fn(c); err != nil {
			return err
		}
	}
	return rows.Err()
}

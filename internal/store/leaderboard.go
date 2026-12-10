package store

import (
	"context"
	"fmt"
)

// LeaderDimensions are what a leaderboard can rank, and the SQL each one
// groups by. repo combines a project's checkouts by git remote, as the Team
// view does.
var LeaderDimensions = map[string]string{
	"model":     "c.model",
	"agent":     "c.agent",
	"project":   "c.project",
	"repo":      "COALESCE(pr.repo, c.project)",
	"machine":   "c.machine",
	"developer": "c.developer",
}

// LeaderRow is one entry's usage.
type LeaderRow struct {
	Key          string
	Cost         float64
	Tokens       int64
	OutputTokens int64
	Calls        int
	Sessions     int
	// TimedOutput and LLMSeconds cover the calls that recorded how long the
	// model took, for tokens per second.
	TimedOutput int64
	LLMSeconds  float64
	LastTS      int64
}

// TPS is output tokens per second of model time, 0 when nothing was timed.
func (r LeaderRow) TPS() float64 {
	if r.LLMSeconds <= 0 {
		return 0
	}
	return float64(r.TimedOutput) / r.LLMSeconds
}

// Leaderboard sums the filtered calls by one dimension, every entry
// included; the caller ranks, folds private entries and trims.
func (s *Store) Leaderboard(ctx context.Context, f Filter, dim string) ([]LeaderRow, error) {
	expr, ok := LeaderDimensions[dim]
	if !ok {
		return nil, fmt.Errorf("leaderboard by %q is not supported", dim)
	}
	where, args := f.where("c", "ts")
	rows, err := s.q.QueryContext(ctx, `
		SELECT `+expr+` AS k, COALESCE(SUM(c.cost_usd), 0), COALESCE(SUM(c.total_tokens), 0),
		       COALESCE(SUM(c.output_tokens), 0), COUNT(*), COUNT(DISTINCT c.session_uid),
		       COALESCE(SUM(CASE WHEN c.llm_seconds > 0 THEN c.output_tokens ELSE 0 END), 0),
		       COALESCE(SUM(CASE WHEN c.llm_seconds > 0 THEN c.llm_seconds ELSE 0 END), 0),
		       COALESCE(MAX(c.ts), 0)
		FROM call c LEFT JOIN project_repo pr ON pr.machine = c.machine AND pr.project = c.project`+where+`
		GROUP BY k`, args...)
	if err != nil {
		return nil, fmt.Errorf("leaderboard: %w", err)
	}
	defer rows.Close()
	var out []LeaderRow
	for rows.Next() {
		var r LeaderRow
		if err := rows.Scan(&r.Key, &r.Cost, &r.Tokens, &r.OutputTokens, &r.Calls, &r.Sessions,
			&r.TimedOutput, &r.LLMSeconds, &r.LastTS); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

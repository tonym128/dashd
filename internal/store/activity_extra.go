package store

import (
	"context"
	"fmt"
)

// RateLimitRow is one time an agent was refused for its rate or usage limit.
type RateLimitRow struct {
	SessionUID, Agent, Machine, Detail string
	TS                                 int64
}

// RateLimits lists rate-limit refusals in the filter's agents, machines and
// dates, newest first.
func (s *Store) RateLimits(ctx context.Context, f Filter, limit int) ([]RateLimitRow, int, error) {
	// The table has no model or project column; those axes do not apply.
	f.Models, f.Projects, f.UnpricedOnly = nil, nil, false
	// Nor a developer: that is its session's.
	devs := f.Developers
	f.Developers = nil
	where, args := f.where("", "ts")
	if len(devs) > 0 {
		clause := "EXISTS (SELECT 1 FROM session ds WHERE ds.uid = rate_limit.session_uid AND ds.developer IN (" +
			inPlaceholders(len(devs)) + "))"
		if where == "" {
			where = " WHERE " + clause
		} else {
			where += " AND " + clause
		}
		for _, d := range devs {
			args = append(args, d)
		}
	}
	var total int
	if err := s.q.QueryRowContext(ctx, `SELECT COUNT(*) FROM rate_limit`+where, args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("rate limits: %w", err)
	}
	rows, err := s.q.QueryContext(ctx, `SELECT session_uid, ts, agent, machine, detail FROM rate_limit`+where+` ORDER BY ts DESC LIMIT ?`,
		append(args, limit)...)
	if err != nil {
		return nil, 0, fmt.Errorf("rate limits: %w", err)
	}
	defer rows.Close()
	var out []RateLimitRow
	for rows.Next() {
		var r RateLimitRow
		if err := rows.Scan(&r.SessionUID, &r.TS, &r.Agent, &r.Machine, &r.Detail); err != nil {
			return nil, 0, err
		}
		out = append(out, r)
	}
	return out, total, rows.Err()
}

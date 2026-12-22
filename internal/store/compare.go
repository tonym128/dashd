package store

import (
	"context"
	"fmt"
)

// CompareDimensions are what can be set side by side, and the call column each
// one is.
var CompareDimensions = map[string]string{
	"machine":   "machine",
	"project":   "project",
	"developer": "developer",
}

// CompareRow is one compared entry's usage of one model in one project by one
// agent on one machine on one day: the finest grain a comparison shows, so
// every list and series in it is a sum of these and cannot disagree with
// another.
type CompareRow struct {
	Key, Day, Model, Project, Agent, Machine string

	Cost             float64
	Calls            int
	InputTokens      int64
	CacheReadTokens  int64
	CacheWriteTokens int64
	Unpriced         int
}

// Compare returns the filtered calls of the named entries of one dimension.
// The names narrow the filter rather than replace it: a machine the filter
// leaves out has no rows here.
func (s *Store) Compare(ctx context.Context, f Filter, dim string, keys []string) ([]CompareRow, error) {
	col, ok := CompareDimensions[dim]
	if !ok {
		return nil, fmt.Errorf("compare by %q is not supported", dim)
	}
	if len(keys) == 0 {
		return nil, nil
	}
	args := make([]any, 0, len(keys))
	for _, k := range keys {
		args = append(args, k)
	}
	where, fargs := f.whereExtra("", "ts", col+" IN ("+inPlaceholders(len(keys))+")")
	rows, err := s.q.QueryContext(ctx, `
		SELECT `+col+`, day, model, project, agent, machine,
		       COALESCE(SUM(cost_usd),0), COUNT(*), COALESCE(SUM(input_tokens),0),
		       COALESCE(SUM(cache_read_tokens),0), COALESCE(SUM(cache_write_tokens),0),
		       COALESCE(SUM(CASE WHEN priced = 0 THEN 1 ELSE 0 END),0)
		FROM call`+where+`
		GROUP BY `+col+`, day, model, project, agent, machine`, append(args, fargs...)...)
	if err != nil {
		return nil, fmt.Errorf("compare: %w", err)
	}
	defer rows.Close()
	var out []CompareRow
	for rows.Next() {
		var r CompareRow
		if err := rows.Scan(&r.Key, &r.Day, &r.Model, &r.Project, &r.Agent, &r.Machine, &r.Cost, &r.Calls,
			&r.InputTokens, &r.CacheReadTokens, &r.CacheWriteTokens, &r.Unpriced); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

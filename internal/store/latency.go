package store

import (
	"context"
	"fmt"

	"github.com/tonym128/dashd/internal/model"
)

// maxLatencySeconds is the longest latency stored. A pushed value beyond it is
// a client's mistake, and one such row would own the 95th percentile.
const maxLatencySeconds = 24 * 60 * 60

// storedLatency returns the latency columns for a call, nil for what was not
// measured. Zero, negative and implausible values are treated as not measured,
// since a client can push anything.
func storedLatency(c model.Call) (response, firstToken any) {
	if c.ResponseSeconds == nil || !(*c.ResponseSeconds > 0 && *c.ResponseSeconds <= maxLatencySeconds) {
		return nil, nil
	}
	if c.FirstTokenSeconds != nil && *c.FirstTokenSeconds > 0 && *c.FirstTokenSeconds <= *c.ResponseSeconds {
		firstToken = *c.FirstTokenSeconds
	}
	return *c.ResponseSeconds, firstToken
}

// modelLatenciesSQL ranks each model's measured calls and picks the median and
// 95th percentile by nearest rank, so every figure is one a call really took.
func modelLatenciesSQL(where string) string {
	return `
		WITH ranked AS (
			SELECT model, response_seconds AS response, first_token_seconds AS first_token,
			       ROW_NUMBER() OVER (PARTITION BY model ORDER BY response_seconds) AS response_rank,
			       COUNT(*) OVER (PARTITION BY model) AS response_calls,
			       ROW_NUMBER() OVER (PARTITION BY model ORDER BY first_token_seconds IS NULL, first_token_seconds) AS first_token_rank,
			       COUNT(first_token_seconds) OVER (PARTITION BY model) AS first_token_calls
			FROM call` + where + `
		)
		SELECT model, MAX(response_calls),
		       MIN(CASE WHEN response_rank * 100 >= response_calls * 50 THEN response END),
		       MIN(CASE WHEN response_rank * 100 >= response_calls * 95 THEN response END),
		       MAX(first_token_calls),
		       COALESCE(MIN(CASE WHEN first_token_rank * 100 >= first_token_calls * 50 THEN first_token END), 0),
		       COALESCE(MIN(CASE WHEN first_token_rank * 100 >= first_token_calls * 95 THEN first_token END), 0)
		FROM ranked GROUP BY model`
}

// ModelLatencies returns the latency of each model that has measured calls. A
// model missing from the map has none.
func (s *Store) ModelLatencies(ctx context.Context, f Filter) (map[string]model.Latency, error) {
	where, args := f.whereExtra("", "ts", "response_seconds IS NOT NULL")
	rows, err := s.q.QueryContext(ctx, modelLatenciesSQL(where), args...)
	if err != nil {
		return nil, fmt.Errorf("model latencies: %w", err)
	}
	defer rows.Close()
	out := map[string]model.Latency{}
	for rows.Next() {
		var name string
		var l model.Latency
		if err := rows.Scan(&name, &l.ResponseCalls, &l.ResponseP50, &l.ResponseP95,
			&l.FirstTokenCalls, &l.FirstTokenP50, &l.FirstTokenP95); err != nil {
			return nil, err
		}
		out[name] = l
	}
	return out, rows.Err()
}

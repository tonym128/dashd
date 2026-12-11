package store

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"github.com/tonym128/dashd/internal/limits"
)

// LimitUses returns the calls an account's windows are measured from: every
// call by its agents, on its machines and to its models (all when none are
// listed), at or after since. Calls with no timestamp cannot be placed in a window and are skipped.
func (s *Store) LimitUses(ctx context.Context, a limits.Account, since time.Time) ([]limits.Use, error) {
	tokens := "input_tokens + output_tokens + reasoning_tokens + cache_write_tokens + cache_read_tokens"
	if a.ExcludeCacheReads {
		tokens = "input_tokens + output_tokens + reasoning_tokens + cache_write_tokens"
	}
	clauses := []string{"ts >= ?", "ts > 0"}
	args := []any{since.Unix()}
	in := func(col string, vals []string) {
		if len(vals) == 0 {
			return
		}
		clauses = append(clauses, col+" IN ("+strings.TrimSuffix(strings.Repeat("?,", len(vals)), ",")+")")
		for _, v := range vals {
			args = append(args, v)
		}
	}
	in("agent", a.Agents)
	in("machine", a.Machines)
	if len(a.Models) > 0 {
		var ors []string
		for _, m := range a.Models {
			if p, ok := strings.CutSuffix(m, "*"); ok {
				ors = append(ors, `model LIKE ? ESCAPE '\'`)
				args = append(args, escapeLike(p)+"%")
			} else {
				ors = append(ors, "model = ?")
				args = append(args, m)
			}
		}
		clauses = append(clauses, "("+strings.Join(ors, " OR ")+")")
	}
	rows, err := s.q.QueryContext(ctx, `SELECT ts, `+tokens+`, cost_usd FROM call WHERE `+
		strings.Join(clauses, " AND ")+` ORDER BY ts`, args...)
	if err != nil {
		return nil, fmt.Errorf("limit uses: %w", err)
	}
	defer rows.Close()
	var out []limits.Use
	for rows.Next() {
		var ts, tok int64
		var cost float64
		if err := rows.Scan(&ts, &tok, &cost); err != nil {
			return nil, err
		}
		out = append(out, limits.Use{Time: time.Unix(ts, 0), Tokens: tok, Cost: cost})
	}
	return out, rows.Err()
}

// SaveProviderReadings stores the latest reading of each provider window from
// a machine, replacing the one before it.
func (s *Store) SaveProviderReadings(machine string, readings []limits.Reading) error {
	if len(readings) == 0 {
		return nil
	}
	return s.InTx(func(tx *sql.Tx) error {
		for _, r := range readings {
			var resets int64
			if !r.ResetsAt.IsZero() {
				resets = r.ResetsAt.Unix()
			}
			if _, err := tx.Exec(`INSERT OR REPLACE INTO provider_usage
				(provider, window_name, machine, utilization, resets_at, observed_at) VALUES (?,?,?,?,?,?)`,
				r.Provider, r.Window, machine, r.Utilization, resets, r.ObservedAt.Unix()); err != nil {
				return fmt.Errorf("save provider usage: %w", err)
			}
		}
		return nil
	})
}

// ProviderReadings lists the stored readings observed at or after since.
func (s *Store) ProviderReadings(ctx context.Context, since time.Time) ([]limits.Reading, error) {
	rows, err := s.q.QueryContext(ctx, `SELECT provider, window_name, machine, utilization, resets_at, observed_at
		FROM provider_usage WHERE observed_at >= ? ORDER BY provider, window_name, machine`, since.Unix())
	if err != nil {
		return nil, fmt.Errorf("provider usage: %w", err)
	}
	defer rows.Close()
	var out []limits.Reading
	for rows.Next() {
		var r limits.Reading
		var resets, observed int64
		if err := rows.Scan(&r.Provider, &r.Window, &r.Machine, &r.Utilization, &resets, &observed); err != nil {
			return nil, err
		}
		if resets > 0 {
			r.ResetsAt = time.Unix(resets, 0).UTC()
		}
		r.ObservedAt = time.Unix(observed, 0).UTC()
		out = append(out, r)
	}
	return out, rows.Err()
}

// LimitStatuses measures every window of every account now, attaching
// provider readings observed in the last day.
func (s *Store) LimitStatuses(ctx context.Context, cfg limits.Config, now time.Time) ([]limits.Status, error) {
	if len(cfg.Accounts) == 0 {
		return nil, nil
	}
	readings, err := s.ProviderReadings(ctx, now.Add(-24*time.Hour))
	if err != nil {
		return nil, err
	}
	var out []limits.Status
	for _, a := range cfg.Accounts {
		uses, err := s.LimitUses(ctx, a, a.Lookback(now))
		if err != nil {
			return nil, err
		}
		for _, w := range a.Windows {
			st := limits.Compute(a, w, uses, now)
			limits.Attach(a, w, &st, readings)
			out = append(out, st)
		}
	}
	return out, nil
}

// SessionCost is one session's cost, found by the id the agent knows it by.
// On a server fed by several machines the stored uid carries a
// "<machine>::" prefix, so that form matches too. ok is false when no call
// is stored for the session.
func (s *Store) SessionCost(ctx context.Context, id string) (cost float64, ok bool, err error) {
	if id == "" {
		return 0, false, nil
	}
	var n int
	err = s.q.QueryRowContext(ctx,
		`SELECT COALESCE(SUM(cost_usd),0), COUNT(*) FROM call
		 WHERE session_uid = ? OR session_uid LIKE ? ESCAPE '\'`,
		id, "%::"+escapeLike(id)).Scan(&cost, &n)
	if err != nil {
		return 0, false, fmt.Errorf("session cost: %w", err)
	}
	return cost, n > 0, nil
}

package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Budget is a monthly soft limit on one project, tag, model, machine or agent.
type Budget struct {
	Scope   string
	Name    string
	Monthly float64
}

// BudgetScopes are the axes a budget can be set on.
var BudgetScopes = []string{"project", "tag", "model", "machine", "agent"}

// Plan is a flat-fee subscription covering one agent.
type Plan struct {
	Name    string
	Agent   string
	Monthly float64
}

// Budgets lists the budgets.
func (s *Store) Budgets(ctx context.Context) ([]Budget, error) {
	rows, err := s.q.QueryContext(ctx, `SELECT scope, name, monthly FROM budget ORDER BY scope, name`)
	if err != nil {
		return nil, fmt.Errorf("budgets: %w", err)
	}
	defer rows.Close()
	var out []Budget
	for rows.Next() {
		var b Budget
		if err := rows.Scan(&b.Scope, &b.Name, &b.Monthly); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// SetBudget sets a budget, or removes it when the amount is 0.
func (s *Store) SetBudget(b Budget) error {
	return s.InTx(func(tx *sql.Tx) error {
		if b.Monthly <= 0 {
			_, err := tx.Exec(`DELETE FROM budget WHERE scope = ? AND name = ?`, b.Scope, b.Name)
			return err
		}
		_, err := tx.Exec(`INSERT OR REPLACE INTO budget (scope, name, monthly) VALUES (?,?,?)`, b.Scope, b.Name, b.Monthly)
		return err
	})
}

// Soft budget periods.
const (
	SoftDay   = "day"
	SoftMonth = "month"
)

// softMarks are the notifier's "already alerted" marks for each period. Its
// other channels keep them as notify@<channel>.<rest of the mark>.
var softMarks = map[string][]string{
	SoftDay:   {"notify.daily_budget"},
	SoftMonth: {"notify.monthly_budget", "notify.monthly_forecast"},
}

// SoftBudget is the budget over all spend set in the dashboard for a period,
// or 0 when there is none.
func (s *Store) SoftBudget(period string) (float64, error) {
	v, err := s.Meta("soft_budget." + period)
	if err != nil || v == "" {
		return 0, err
	}
	n, err := strconv.ParseFloat(v, 64)
	if err != nil {
		return 0, fmt.Errorf("soft %s budget: %w", period, err)
	}
	return n, nil
}

// SetSoftBudget changes a period's budget from was to limit, 0 removing it.
// It reports false, and changes nothing, when the budget is no longer was. The
// new amount may alert again in a period the old one already alerted in.
func (s *Store) SetSoftBudget(period string, was, limit float64) (bool, error) {
	marks, ok := softMarks[period]
	if !ok {
		return false, fmt.Errorf("no soft budget for period %q", period)
	}
	key, changed := "soft_budget."+period, false
	err := s.InTx(func(tx *sql.Tx) error {
		var v string
		if err := tx.QueryRow(`SELECT value FROM meta WHERE key = ?`, key).Scan(&v); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		// An unreadable value counts as none, so it can be replaced.
		if now, _ := strconv.ParseFloat(v, 64); now != was {
			return nil
		}
		if _, err := tx.Exec(`INSERT INTO meta (key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`,
			key, strconv.FormatFloat(limit, 'g', -1, 64)); err != nil {
			return err
		}
		changed = true
		for _, mark := range marks {
			if _, err := tx.Exec(`DELETE FROM meta WHERE key = ?1
				OR (substr(key, 1, 7) = 'notify@' AND substr(key, -length(?2)) = ?2)`,
				mark, strings.TrimPrefix(mark, "notify")); err != nil {
				return err
			}
		}
		return nil
	})
	return changed && err == nil, err
}

// Plans lists the subscriptions.
func (s *Store) Plans(ctx context.Context) ([]Plan, error) {
	rows, err := s.q.QueryContext(ctx, `SELECT name, agent, monthly FROM plan ORDER BY name`)
	if err != nil {
		return nil, fmt.Errorf("plans: %w", err)
	}
	defer rows.Close()
	var out []Plan
	for rows.Next() {
		var p Plan
		if err := rows.Scan(&p.Name, &p.Agent, &p.Monthly); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// SetPlan sets a subscription, or removes it when the fee is 0.
func (s *Store) SetPlan(p Plan) error {
	return s.InTx(func(tx *sql.Tx) error {
		if p.Monthly <= 0 {
			_, err := tx.Exec(`DELETE FROM plan WHERE name = ?`, p.Name)
			return err
		}
		_, err := tx.Exec(`INSERT OR REPLACE INTO plan (name, agent, monthly) VALUES (?,?,?)`, p.Name, p.Agent, p.Monthly)
		return err
	})
}

// DimDay is one day's spend of one project, model and machine combination.
type DimDay struct {
	Day, Project, Model, Machine string
	Cost                         float64
}

// DimDays returns spend by day, project, model and machine since a day.
func (s *Store) DimDays(ctx context.Context, f Filter, since time.Time) ([]DimDay, error) {
	f.DateFrom, f.DateTo = &since, nil
	where, args := f.where("", "ts")
	rows, err := s.q.QueryContext(ctx, `
		SELECT day, project, model, machine, SUM(cost_usd) FROM call`+where+`
		GROUP BY day, project, model, machine`, args...)
	if err != nil {
		return nil, fmt.Errorf("dim days: %w", err)
	}
	defer rows.Close()
	var out []DimDay
	for rows.Next() {
		var d DimDay
		if err := rows.Scan(&d.Day, &d.Project, &d.Model, &d.Machine, &d.Cost); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// EachCallTokens calls fn with the billable tokens of every call in the filter.
// out includes reasoning.
func (s *Store) EachCallTokens(ctx context.Context, f Filter, fn func(model string, in, out, cacheRead, cacheWrite, cacheWrite1h int64, cost float64, priced bool)) error {
	where, args := f.where("", "ts")
	rows, err := s.q.QueryContext(ctx, `
		SELECT model, input_tokens, output_tokens + reasoning_tokens, cache_read_tokens,
		       cache_write_tokens, cache_write_1h_tokens, cost_usd, priced FROM call`+where, args...)
	if err != nil {
		return fmt.Errorf("call tokens: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var m string
		var in, out, cr, cw, cw1h int64
		var cost float64
		var priced int
		if err := rows.Scan(&m, &in, &out, &cr, &cw, &cw1h, &cost, &priced); err != nil {
			return err
		}
		fn(m, in, out, cr, cw, cw1h, cost, priced != 0)
	}
	return rows.Err()
}

// SpendRow is spend for one project, agent, model and machine since each of
// several start times.
type SpendRow struct {
	Project, Agent, Model, Machine, Developer string
	// Since[i] is the spend from starts[i] on.
	Since []float64
}

// SpendSince totals spend since each start in one pass, grouped finely
// enough for a budget on any one of those attributes, or a project tag, to
// be summed from the rows. It is the baseline the proxy's budgets start
// from.
func (s *Store) SpendSince(ctx context.Context, starts []time.Time) ([]SpendRow, error) {
	if len(starts) == 0 {
		return nil, nil
	}
	earliest := starts[0]
	var cols []string
	var args []any
	for _, st := range starts {
		cols = append(cols, "COALESCE(SUM(CASE WHEN ts >= ? THEN cost_usd ELSE 0 END),0)")
		args = append(args, st.Unix())
		if st.Before(earliest) {
			earliest = st
		}
	}
	args = append(args, earliest.Unix())
	q := `SELECT COALESCE(project,''), COALESCE(agent,''), COALESCE(model,''), COALESCE(machine,''), COALESCE(developer,''), ` +
		strings.Join(cols, ", ") + ` FROM call WHERE ts >= ? AND ts > 0 GROUP BY 1, 2, 3, 4, 5`
	rows, err := s.q.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("spend since: %w", err)
	}
	defer rows.Close()
	var out []SpendRow
	for rows.Next() {
		r := SpendRow{Since: make([]float64, len(starts))}
		dest := []any{&r.Project, &r.Agent, &r.Model, &r.Machine, &r.Developer}
		for i := range r.Since {
			dest = append(dest, &r.Since[i])
		}
		if err := rows.Scan(dest...); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// MonthUse is one month's usage by one agent, machine and developer.
type MonthUse struct {
	// Month is YYYY-MM in the timezone days are bucketed in; empty for calls
	// with no timestamp.
	Month                     string
	Agent, Machine, Developer string
	Calls, Unpriced           int
	Cost                      float64
	FirstTS                   int64
}

// MonthUses returns usage by month over all history, whatever dates the
// filter names: the caller needs to know where history starts.
func (s *Store) MonthUses(ctx context.Context, f Filter) ([]MonthUse, error) {
	f.DateFrom, f.DateTo = nil, nil
	where, args := f.where("", "ts")
	rows, err := s.q.QueryContext(ctx, `
		SELECT CASE WHEN ts > 0 THEN substr(day,1,7) ELSE '' END, agent, machine, developer, COUNT(*),
		       COALESCE(SUM(CASE WHEN priced = 0 THEN 1 ELSE 0 END),0), COALESCE(SUM(cost_usd),0), COALESCE(MIN(NULLIF(ts,0)),0)
		FROM call`+where+` GROUP BY 1, 2, 3, 4 ORDER BY 1, 2, 3, 4`, args...)
	if err != nil {
		return nil, fmt.Errorf("month uses: %w", err)
	}
	defer rows.Close()
	var out []MonthUse
	for rows.Next() {
		var m MonthUse
		if err := rows.Scan(&m.Month, &m.Agent, &m.Machine, &m.Developer, &m.Calls, &m.Unpriced, &m.Cost, &m.FirstTS); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

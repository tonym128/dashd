package store

import (
	"context"
	"database/sql"
	"fmt"
	"time"
)

// HeatCell is one hour of one weekday, summed over every such hour in a range.
type HeatCell struct {
	Calls    int
	Tokens   int64
	Cost     float64
	Unpriced int
	// Occurrences is how many days of the range had this hour on this weekday,
	// used or not: the divisor for an average. ActiveDays is how many of them
	// had a call.
	Occurrences int
	ActiveDays  int
}

// Heatmap is usage by weekday (Monday first) and hour of day.
type Heatmap struct {
	Cells [7][24]HeatCell
	// Days is how many of each weekday the range holds.
	Days [7]int
	// From and To bound the hours counted in Occurrences; zero when no dated
	// call is stored or the range lies wholly outside what is.
	From, To time.Time
	// Undated counts calls with no timestamp, which belong to no hour.
	Undated int
}

// heatSlotSeconds is the width of the groups SQL sums. Every UTC offset in use
// is a whole number of quarter hours, so each group falls in exactly one local
// hour, whichever side of a clock change it is on.
const heatSlotSeconds = 900

// heatmapSQL assembles the quarter-hour rollup behind the heatmap. It is a
// named function so the index-usage test can EXPLAIN the text the page runs.
func heatmapSQL(where string) string {
	return fmt.Sprintf(`
		SELECT ts / %d AS slot, COUNT(*), COALESCE(SUM(total_tokens),0),
		       COALESCE(SUM(cost_usd),0),
		       COALESCE(SUM(CASE WHEN priced = 0 THEN 1 ELSE 0 END),0)
		FROM call`, heatSlotSeconds) + where + `
		GROUP BY slot ORDER BY slot`
}

// Heatmap sums the filtered calls by weekday and hour in loc.
//
// SQLite knows no timezone rules, so it groups on instants and the few groups
// that come back (at most 96 a day) are placed in local hours here. Doing it
// with a fixed offset in SQL would shift half the year by an hour.
//
// Occurrences are counted from the filter's first day, or the day of the first
// stored call when that is later: days before anything was recorded are not
// quiet days. They stop at now, so the rest of today is not counted either.
func (s *Store) Heatmap(ctx context.Context, f Filter, now time.Time, loc *time.Location) (Heatmap, error) {
	var h Heatmap
	where, args := f.where("", "ts")
	rows, err := s.q.QueryContext(ctx, heatmapSQL(where), args...)
	if err != nil {
		return h, fmt.Errorf("heatmap: %w", err)
	}
	defer rows.Close()
	var lastDay [7][24]string
	for rows.Next() {
		var slot, tokens int64
		var calls, unpriced int
		var cost float64
		if err := rows.Scan(&slot, &calls, &tokens, &cost, &unpriced); err != nil {
			return h, err
		}
		if slot <= 0 {
			h.Undated += calls
			continue
		}
		at := time.Unix(slot*heatSlotSeconds, 0).In(loc)
		wd, hour := mondayFirst(at.Weekday()), at.Hour()
		c := &h.Cells[wd][hour]
		c.Calls += calls
		c.Tokens += tokens
		c.Cost += cost
		c.Unpriced += unpriced
		// Slots arrive in time order, so a new date is a new day.
		if day := at.Format(time.DateOnly); day != lastDay[wd][hour] {
			lastDay[wd][hour] = day
			c.ActiveDays++
		}
	}
	if err := rows.Err(); err != nil {
		return h, err
	}

	var first sql.NullInt64
	if err := s.q.QueryRowContext(ctx, `SELECT MIN(ts) FROM call WHERE ts > 0`).Scan(&first); err != nil {
		return h, fmt.Errorf("heatmap start: %w", err)
	}
	if !first.Valid {
		return h, nil
	}
	from, to := startOfDay(time.Unix(first.Int64, 0).In(loc)), now.In(loc)
	if f.DateFrom != nil && f.DateFrom.After(from) {
		from = f.DateFrom.In(loc)
	}
	if f.DateTo != nil && f.DateTo.Before(to) {
		to = f.DateTo.In(loc)
	}
	if !from.After(to) {
		h.From, h.To = from, to
		h.countHours()
	}
	for wd := range h.Cells {
		for hour := range h.Cells[wd] {
			c := &h.Cells[wd][hour]
			// A call stamped ahead of now, by a machine whose clock is fast, is
			// still summed: its day has to count, or the average has no divisor.
			c.Occurrences = max(c.Occurrences, c.ActiveDays)
			h.Days[wd] = max(h.Days[wd], c.Occurrences)
		}
	}
	return h, nil
}

// countHours fills Occurrences and Days with the local hours between From and
// To.
//
// It walks stretches of constant UTC offset, numbering local hours from the
// epoch. An hour the clocks skip is in no stretch, so it is not counted; an
// hour they repeat ends one stretch and starts the next, and is counted once,
// because it is still one such hour in that day.
func (h *Heatmap) countHours() {
	next, day := int64(-1), int64(-1)
	for t := h.From; !t.After(h.To); {
		_, offset := t.Zone()
		_, change := t.ZoneBounds()
		last := h.To.Unix()
		if !change.IsZero() && change.Unix() <= last {
			last = change.Unix() - 1
		}
		// The epoch was a Thursday, day 3 of a week that starts on Monday.
		shift := int64(offset) + 3*86400
		for n := max(next, (t.Unix()+shift)/3600); n <= (last+shift)/3600; n++ {
			wd := n / 24 % 7
			h.Cells[wd][n%24].Occurrences++
			if n/24 != day {
				day = n / 24
				h.Days[wd]++
			}
			next = n + 1
		}
		if change.IsZero() {
			return
		}
		t = change
	}
}

// startOfDay is the first instant of t's day, which is not midnight where the
// clocks go forward at midnight.
func startOfDay(t time.Time) time.Time {
	y, m, d := t.Date()
	start := time.Date(y, m, d, 0, 0, 0, 0, t.Location())
	if start.Day() != d {
		_, start = start.ZoneBounds()
	}
	return start
}

func mondayFirst(d time.Weekday) int { return (int(d) + 6) % 7 }

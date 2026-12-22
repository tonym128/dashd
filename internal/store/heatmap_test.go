package store

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"math/rand/v2"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tonym128/dashd/internal/model"
)

func heatStore(t *testing.T, calls ...model.Call) *Store {
	t.Helper()
	st, err := Open(filepath.Join(t.TempDir(), "heat.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	for i := range calls {
		calls[i].SessionUID, calls[i].Agent, calls[i].CallKey = "s", "pi", fmt.Sprint(i)
	}
	if err := st.ReplaceSession(model.SessionWrite{UID: "s", Agent: "pi", Project: "/p", Calls: calls}); err != nil {
		t.Fatal(err)
	}
	return st
}

func heatmapOf(t *testing.T, st *Store, f Filter, now time.Time, loc *time.Location) Heatmap {
	t.Helper()
	h, err := st.Heatmap(context.Background(), f, now, loc)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

// The grid must agree with asking the clock directly, one instant at a time,
// in zones that change by an hour, by half an hour, at midnight, in the south,
// at a fractional offset and never.
func TestHeatmapAgreesWithTheClock(t *testing.T) {
	for _, tc := range []struct{ zone, from, to string }{
		{"America/New_York", "2026-02-20", "2026-11-20"},
		{"Australia/Lord_Howe", "2026-03-20", "2026-10-20"},
		{"America/Sao_Paulo", "2017-10-01", "2018-03-10"},
		{"Australia/Melbourne", "2026-03-20", "2026-10-20"},
		{"Asia/Kathmandu", "2026-03-01", "2026-04-01"},
		{"UTC", "2026-03-01", "2026-03-10"},
	} {
		t.Run(tc.zone, func(t *testing.T) {
			loc, err := time.LoadLocation(tc.zone)
			if err != nil {
				t.Skip("tzdata unavailable")
			}
			from, _ := time.ParseInLocation(time.DateOnly, tc.from, loc)
			now, _ := time.ParseInLocation(time.DateOnly, tc.to, loc)
			now = now.Add(10*time.Hour + 20*time.Minute)

			type cell struct{ wd, hour int }
			type slot struct {
				cell
				day string
			}
			at := func(ts time.Time) slot {
				l := ts.In(loc)
				return slot{cell{(int(l.Weekday()) + 6) % 7, l.Hour()}, l.Format(time.DateOnly)}
			}
			hours, days := map[cell]int{}, map[int]int{}
			seenHour, seenDay := map[slot]bool{}, map[string]bool{}
			for ts := from; !ts.After(now); ts = ts.Add(5 * time.Minute) {
				s := at(ts)
				if !seenHour[s] {
					seenHour[s] = true
					hours[s.cell]++
				}
				if !seenDay[s.day] {
					seenDay[s.day] = true
					days[s.wd]++
				}
			}

			rng := rand.New(rand.NewPCG(1, 2))
			// The first call is mid-morning, so the range must reach back to
			// that day's start.
			calls := []model.Call{{Time: from.Add(9 * time.Hour), CostUSD: 1, TotalTokens: 7, Priced: true}}
			for range 3000 {
				ts := from.Add(9*time.Hour + time.Duration(rng.Int64N(int64(now.Sub(from)-9*time.Hour))))
				calls = append(calls, model.Call{Time: ts, CostUSD: float64(rng.IntN(100)) / 4, TotalTokens: rng.IntN(1000), Priced: rng.IntN(9) > 0})
			}
			cost, count, active := map[cell]float64{}, map[cell]int{}, map[slot]bool{}
			for _, c := range calls {
				s := at(c.Time)
				cost[s.cell] += c.CostUSD
				count[s.cell]++
				active[s] = true
			}
			activeDays := map[cell]int{}
			for s := range active {
				activeDays[s.cell]++
			}

			h := heatmapOf(t, heatStore(t, calls...), Filter{}, now, loc)
			for wd := range h.Cells {
				if h.Days[wd] != days[wd] {
					t.Errorf("weekday %d occurs %d times, want %d", wd, h.Days[wd], days[wd])
				}
				for hour, c := range h.Cells[wd] {
					k := cell{wd, hour}
					if c.Calls != count[k] || math.Abs(c.Cost-cost[k]) > 1e-6 || c.ActiveDays != activeDays[k] {
						t.Errorf("weekday %d hour %d = %+v, want %d calls, $%v, %d active days", wd, hour, c, count[k], cost[k], activeDays[k])
					}
					if c.Occurrences != hours[k] {
						t.Errorf("weekday %d hour %d occurs %d times, want %d", wd, hour, c.Occurrences, hours[k])
					}
				}
			}
		})
	}
}

// Whatever the filter, the grid plus the undated calls is the same set of
// calls the headline totals count.
func TestHeatmapAddsUpToTotals(t *testing.T) {
	now := time.Date(2026, 6, 20, 12, 0, 0, 0, time.UTC)
	var calls []model.Call
	for i := range 300 {
		c := model.Call{Model: fmt.Sprint("m", i%3), Project: "/p", CostUSD: 0.5, TotalTokens: 10 + i, Priced: i%5 != 0}
		if i%20 != 0 {
			c.Time = now.Add(-time.Duration(i) * 5 * time.Hour)
		}
		calls = append(calls, c)
	}
	st := heatStore(t, calls...)
	from, to := now.AddDate(0, 0, -20), now.AddDate(0, 0, -5)
	for name, f := range map[string]Filter{
		"none": {}, "model": {Models: []string{"m1"}}, "unpriced": {UnpricedOnly: true},
		"dates": {DateFrom: &from, DateTo: &to}, "nothing": {Projects: []string{"/absent"}},
	} {
		want, err := st.Totals(context.Background(), f)
		if err != nil {
			t.Fatal(err)
		}
		h := heatmapOf(t, st, f, now, time.UTC)
		got := HeatCell{Calls: h.Undated}
		for _, day := range h.Cells {
			for _, c := range day {
				got.Calls += c.Calls
				got.Tokens += c.Tokens
				got.Cost += c.Cost
				got.Unpriced += c.Unpriced
			}
		}
		if got.Calls != want.Calls {
			t.Errorf("%s: %d calls, totals say %d", name, got.Calls, want.Calls)
		}
		if name == "dates" && (got.Tokens != want.TotalTokens || got.Unpriced != want.UnpricedCalls || math.Abs(got.Cost-want.Cost) > 1e-6 || h.Undated != 0) {
			t.Errorf("%s: %+v, totals say %+v", name, got, want)
		}
	}
}

// The divisor: a range starts no earlier than the records do, ends now, and
// never leaves a cell with calls but nothing to divide by.
func TestHeatmapOccurrencesFollowTheRange(t *testing.T) {
	now := time.Date(2026, 6, 17, 10, 30, 0, 0, time.UTC) // a Wednesday
	st := heatStore(t,
		model.Call{Time: now.AddDate(0, 0, -7), CostUSD: 1, Priced: true},   // Wednesday the 10th
		model.Call{Time: now.Add(26 * time.Hour), CostUSD: 1, Priced: true}, // a fast clock
	)
	sum := func(h Heatmap) (n int) {
		for _, d := range h.Days {
			n += d
		}
		return n
	}
	year := now.AddDate(-1, 0, 0)
	h := heatmapOf(t, st, Filter{DateFrom: &year}, now, time.UTC)
	if h.Days[2] != 2 || h.Days[0] != 1 {
		t.Errorf("days = %v, want two Wednesdays and one Monday", h.Days)
	}
	if h.Cells[2][10].Occurrences != 2 || h.Cells[2][11].Occurrences != 1 {
		t.Errorf("Wednesday 10:00 and 11:00 occur %d and %d times, want 2 and 1: today's 11:00 is still to come",
			h.Cells[2][10].Occurrences, h.Cells[2][11].Occurrences)
	}
	if c := h.Cells[3][12]; c.Calls != 1 || c.Occurrences < 1 {
		t.Errorf("a call stamped ahead of now: %+v, want it counted with a divisor", c)
	}
	today := time.Date(2026, 6, 17, 0, 0, 0, 0, time.UTC)
	if h := heatmapOf(t, st, Filter{DateFrom: &today, DateTo: &now}, now, time.UTC); sum(h) != 1 || h.Days[2] != 1 {
		t.Errorf("today alone holds %v days", h.Days)
	}
	if h := heatmapOf(t, heatStore(t), Filter{}, now, time.UTC); sum(h) != 0 || !h.From.IsZero() {
		t.Errorf("an empty database holds %v days from %v", h.Days, h.From)
	}
}

// Unfiltered, the rollup reads the widest set of rows, so it has to come from
// a covering index rather than a descent into the table for every call.
func TestHeatmapReadsACoveringIndex(t *testing.T) {
	plan := strings.Join(planFor(t, heatStore(t), heatmapSQL("")), " | ")
	if !strings.Contains(plan, "COVERING INDEX") {
		t.Errorf("the heatmap rollup does not use a covering index: %s", plan)
	}
}

// BenchmarkHeatmap sets the heatmap beside the rollups the page already runs,
// on half a million calls over two years.
func BenchmarkHeatmap(b *testing.B) {
	st, err := Open(filepath.Join(b.TempDir(), "bench.db"))
	if err != nil {
		b.Fatal(err)
	}
	defer st.Close()
	now := time.Date(2026, 6, 20, 12, 0, 0, 0, time.UTC)
	if err := st.InTx(func(tx *sql.Tx) error {
		_, err := tx.Exec(`WITH RECURSIVE n(i) AS (SELECT 0 UNION ALL SELECT i+1 FROM n WHERE i < 499999)
			INSERT INTO call (session_uid, call_key, agent, project, model, ts, day, total_tokens, cost_usd)
			SELECT 's' || (i/100), 'c' || i, 'pi', '/p' || (i%20), 'm' || (i%8), ? - i*126, date(? - i*126, 'unixepoch'), 6000, 0.0125 FROM n`,
			now.Unix(), now.Unix())
		return err
	}); err != nil {
		b.Fatal(err)
	}
	ctx := context.Background()
	month := now.AddDate(0, 0, -30)
	for _, r := range []struct {
		name string
		run  func(Filter) error
	}{
		{"heatmap", func(f Filter) error { _, err := st.Heatmap(ctx, f, now, time.UTC); return err }},
		{"daily", func(f Filter) error { _, err := st.Daily(ctx, f); return err }},
		{"models", func(f Filter) error { _, err := st.Models(ctx, f); return err }},
		{"totals", func(f Filter) error { _, err := st.Totals(ctx, f); return err }},
	} {
		for span, f := range map[string]Filter{"all": {}, "30d": {DateFrom: &month, DateTo: &now}} {
			b.Run(r.name+"/"+span, func(b *testing.B) {
				for b.Loop() {
					if err := r.run(f); err != nil {
						b.Fatal(err)
					}
				}
			})
		}
	}
}

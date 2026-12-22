package limits

import (
	"sort"
	"time"
)

// Period is one past run of a window, with the usage in it.
type Period struct {
	Start  time.Time
	Tokens int64
	Cost   float64
}

// Periods splits past calls into the runs of a window: each block that was
// opened, or each repeat of a fixed window that has calls in it. A rolling
// window has no separate runs, so it yields the usage in the window ending at
// each call. uses need not be sorted.
func Periods(w Window, uses []Use) []Period {
	sorted := append([]Use(nil), uses...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].Time.Before(sorted[j].Time) })
	d := w.duration()
	var out []Period
	if w.Kind == KindRolling {
		var sum Period
		first := 0
		for _, u := range sorted {
			sum.Tokens += u.Tokens
			sum.Cost += u.Cost
			for !sorted[first].Time.After(u.Time.Add(-d)) {
				sum.Tokens -= sorted[first].Tokens
				sum.Cost -= sorted[first].Cost
				first++
			}
			sum.Start = sorted[first].Time
			out = append(out, sum)
		}
		return out
	}
	for _, u := range sorted {
		if len(out) == 0 || !u.Time.Before(out[len(out)-1].Start.Add(d)) {
			start := u.Time.Truncate(time.Hour)
			if w.Kind == KindFixed {
				start, _ = fixedBounds(w, u.Time)
			}
			out = append(out, Period{Start: start})
		}
		p := &out[len(out)-1]
		p.Tokens += u.Tokens
		p.Cost += u.Cost
	}
	return out
}

package limits

import (
	"math"
	"testing"
	"time"
)

func TestPeriodsKeepEveryCall(t *testing.T) {
	start := time.Date(2026, 11, 2, 9, 20, 0, 0, time.UTC)
	var uses []Use
	for i := range 40 {
		uses = append(uses, Use{Time: start.Add(time.Duration(i*i) * 7 * time.Minute), Tokens: 10, Cost: 0.5})
	}
	for _, w := range []Window{{Kind: KindBlock, Hours: 5}, {Kind: KindFixed, Hours: 24, Anchor: start.Add(1000 * time.Hour)}} {
		var tokens int64
		var cost float64
		ps := Periods(w, uses)
		for i, p := range ps {
			tokens += p.Tokens
			cost += p.Cost
			if i > 0 && p.Start.Before(ps[i-1].Start.Add(w.duration())) {
				t.Errorf("%s: period %d overlaps the one before", w.Kind, i)
			}
		}
		if tokens != 400 || math.Abs(cost-20) > 1e-9 {
			t.Errorf("%s: %d tokens and $%v in all periods, want 400 and $20", w.Kind, tokens, cost)
		}
	}
	// The block now running is the last period.
	w := Window{Kind: KindBlock, Hours: 5}
	now := uses[len(uses)-1].Time
	st, ps := Compute(Account{}, w, uses, now), Periods(w, uses)
	if last := ps[len(ps)-1]; !last.Start.Equal(st.Start) || last.Tokens != st.Tokens {
		t.Errorf("last period %+v, current block from %v with %d", last, st.Start, st.Tokens)
	}
	// So is the rolling window ending at the last call.
	w.Kind = KindRolling
	ps = Periods(w, uses)
	if got, want := ps[len(ps)-1].Tokens, Compute(Account{}, w, uses, now).Tokens; got != want && got != want-10 {
		t.Errorf("rolling %d, want %d", got, want)
	}
}

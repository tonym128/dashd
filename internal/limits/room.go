package limits

import (
	"fmt"
	"math"
	"strconv"
	"time"
)

// Whether a window has room left is a different question from how full it
// looks. A gauge may show its best guess; something that starts work on the
// answer must not, so here a figure counts only when it is known and current.

// Room states.
const (
	// StateRoom is a current figure at or below the level asked for.
	StateRoom = "room"
	// StateOver is a current figure above it.
	StateOver = "over"
	// StateUnknown is no figure, or one too old to go by. It is never room.
	StateUnknown = "unknown"
)

// Where a Room's percentage came from.
const (
	SourceProvider = "provider"
	SourceDerived  = "derived"
)

// clockSkew is how far ahead of now a timestamp from another machine may be
// and still count as current. Past it, one of the clocks is wrong and the
// age means nothing.
const clockSkew = 5 * time.Minute

// Room is one window judged against a percentage.
type Room struct {
	Account string `json:"account"`
	Window  string `json:"window"`
	State   string `json:"state"`
	// Percent is nil when the state is unknown.
	Percent *float64 `json:"percent,omitempty"`
	// Source is SourceProvider or SourceDerived.
	Source string `json:"source,omitempty"`
	// Reset is when the window's usage is next expected to fall.
	Reset time.Time `json:"reset,omitzero"`
	// Reason says why the state is unknown.
	Reason string `json:"reason,omitempty"`
	// Gradual is true for a rolling window, whose usage can fall at any time
	// rather than only at Reset.
	Gradual bool `json:"gradual,omitempty"`
}

// Room judges the window: is it at or below until percent, going only by
// figures no older than maxAge?
//
// The provider's reading decides while the window it describes is running,
// and an old one makes the window unknown rather than handing over to the
// derived figure, which cannot see usage outside dashd. Once that window has
// reset the reading describes nothing current, and the derived figure is used
// as it is for a window with no reading.
func (s Status) Room(until float64, now time.Time, maxAge time.Duration) Room {
	r := Room{Account: s.Account, Window: s.Window}
	unknown := func(format string, args ...any) Room {
		r.State, r.Reason = StateUnknown, fmt.Sprintf(format, args...)
		return r
	}
	known := func(pct float64, source string) Room {
		r.Percent, r.Source, r.State = &pct, source, StateOver
		if pct <= until {
			r.State = StateRoom
		}
		return r
	}

	p := s.Provider
	if p == nil {
		p = s.StaleProvider
	}
	if p != nil && (p.ResetsAt.IsZero() || p.ResetsAt.After(now)) {
		r.Reset = p.ResetsAt
		if !current(p.ObservedAt, now, maxAge) {
			return unknown("the %s reading is from %s", p.Provider, ageText(p.ObservedAt, now))
		}
		return known(p.Utilization, SourceProvider)
	}

	if s.LimitTokens <= 0 && s.LimitUSD <= 0 {
		if p != nil {
			return unknown("the window has reset since the last %s reading", p.Provider)
		}
		return unknown("no limit is set for it and there is no provider reading")
	}
	r.Reset, r.Gradual = s.Reset, s.Kind == KindRolling
	switch {
	case s.DataAt.IsZero():
		return unknown("nothing says how recent its usage data is")
	case !current(s.DataAt, now, maxAge):
		return unknown("its usage data is from %s", ageText(s.DataAt, now))
	case s.Percent != nil:
		return known(*s.Percent, SourceDerived)
	default:
		// Compute leaves the percentage out for a block that is not running:
		// nothing has been used.
		return known(0, SourceDerived)
	}
}

func current(at, now time.Time, maxAge time.Duration) bool {
	age := now.Sub(at)
	return age <= maxAge && age >= -clockSkew
}

func ageText(at, now time.Time) string {
	age := now.Sub(at)
	if age < 0 {
		return (-age).Round(time.Minute).String() + " in the future; check the clocks"
	}
	return age.Round(time.Minute).String() + " ago"
}

// PercentText writes a percentage with at most one decimal, rounded up, so a
// figure just above a level never reads as equal to it.
func PercentText(p float64) string {
	return strconv.FormatFloat(math.Ceil(max(0, p*10-1e-6))/10, 'f', -1, 64) + "%"
}

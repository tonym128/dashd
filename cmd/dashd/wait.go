package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/tonym128/dashd/internal/limits"
	"github.com/tonym128/dashd/internal/store"
)

// `dashd wait` holds a script back until there is room in a plan's limits.
// Its one promise is that exit 0 means a current figure said so: anything it
// cannot read, or that is too old, keeps it waiting (see limits.Status.Room).

// Exit codes beyond 0 (room), 1 (cannot run) and 2 (bad command line). 3 is
// exitRestart.
const (
	exitWaitTimeout     = 4
	exitWaitOver        = 5
	exitWaitUnknown     = 6
	exitWaitInterrupted = 130 // what a shell reports for Ctrl-C
)

// exitError ends the process with a particular code. An empty msg prints
// nothing, for an outcome already reported.
type exitError struct {
	code int
	msg  string
}

func (e exitError) Error() string {
	if e.msg == "" {
		return fmt.Sprintf("exit status %d", e.code)
	}
	return e.msg
}

const (
	// waitPoll is how often the windows are looked at when they could change
	// at any time, and how soon a failed look is retried.
	waitPoll = time.Minute
	// waitLongest bounds the sleep towards a known reset: limits get raised
	// and providers reset early.
	waitLongest = 15 * time.Minute
	// waitGrace is how far past a reset to look, so it has happened.
	waitGrace = 5 * time.Second
	// waitSlice is how often a sleep checks the wall clock.
	waitSlice = 30 * time.Second
	// waitReadTimeout bounds one look, so a server that accepts and never
	// answers is an outage rather than a hang.
	waitReadTimeout = 20 * time.Second
)

// waitStderr is where progress goes; a variable so tests can supply it.
var waitStderr io.Writer = os.Stderr

// waitClock is time as the wait sees it. Wall time and elapsed time are
// separate because they part ways when the clock is set or the machine
// sleeps.
type waitClock struct {
	wall    func() time.Time
	elapsed func() time.Duration
	sleep   func(context.Context, time.Duration) error
}

func realWaitClock() waitClock {
	start := time.Now()
	return waitClock{
		// Round(0) drops the monotonic reading, leaving wall time.
		wall:    func() time.Time { return time.Now().Round(0) },
		elapsed: func() time.Duration { return time.Since(start) },
		sleep: func(ctx context.Context, d time.Duration) error {
			t := time.NewTimer(d)
			defer t.Stop()
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-t.C:
				return nil
			}
		},
	}
}

// pause sleeps for d by whichever clock gets there first. Timers stop while a
// laptop is suspended, so the wall clock ends a sleep whose reset passed in
// the meantime; elapsed time ends one whose wall clock was set back.
func (c waitClock) pause(ctx context.Context, d time.Duration) error {
	wake, end := c.wall().Add(d), c.elapsed()+d
	for {
		left := min(wake.Sub(c.wall()), end-c.elapsed())
		if left <= 0 {
			return ctx.Err()
		}
		if err := c.sleep(ctx, min(left, waitSlice)); err != nil {
			return err
		}
	}
}

// setupError is a failure that waiting will not fix, such as a missing
// database. It ends the wait only on the first look: once a look has worked,
// the same failure is an outage (a restart, a restore) and is retried.
type setupError struct{ err error }

func (e setupError) Error() string { return e.err.Error() }
func (e setupError) Unwrap() error { return e.err }

// authError is the server refusing the token, which ends the wait whenever it
// happens.
type authError struct{ err error }

func (e authError) Error() string { return e.err.Error() }
func (e authError) Unwrap() error { return e.err }

// waitReading is one look at the windows. now is the clock of whoever
// measured them, so a client whose own clock is off still judges ages and
// resets correctly.
type waitReading struct {
	now     time.Time
	windows []limits.Status
}

type waiter struct {
	o     options
	clock waitClock
	read  func(context.Context) (waitReading, error)
	// note prints a line of progress.
	note func(string)
}

// waitOutcome is the -json result.
type waitOutcome struct {
	// Result is room, timeout, over, unknown or interrupted.
	Result        string        `json:"result"`
	UntilPercent  float64       `json:"until_percent"`
	WaitedSeconds int64         `json:"waited_seconds"`
	Windows       []limits.Room `json:"windows"`
	// Error is why the last look failed, if it did.
	Error string `json:"error,omitempty"`

	now time.Time
}

func (w waitOutcome) exitCode() int {
	switch w.Result {
	case "room":
		return 0
	case "timeout":
		return exitWaitTimeout
	case "over":
		return exitWaitOver
	case "interrupted":
		return exitWaitInterrupted
	default:
		return exitWaitUnknown
	}
}

func runWait(ctx context.Context, o options, stdout io.Writer) error {
	if err := checkWaitOptions(o); err != nil {
		return exitError{2, err.Error()}
	}
	w := waiter{o: o, clock: realWaitClock(), read: localLimits(o), note: func(string) {}}
	if o.remote != "" {
		w.read = remoteLimits(o)
	}
	if !o.quiet {
		w.note = func(s string) { fmt.Fprintln(waitStderr, "dashd wait:", s) }
	}
	out, err := w.run(ctx)
	if err != nil {
		return err
	}
	if o.jsonOut {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(out); err != nil {
			return err
		}
	} else if !o.quiet {
		fmt.Fprintln(stdout, out.text())
	}
	if code := out.exitCode(); code != 0 {
		return exitError{code: code}
	}
	return nil
}

func checkWaitOptions(o options) error {
	switch {
	case !(o.untilLimit >= 0 && o.untilLimit < 100):
		return fmt.Errorf("-until-limit %v: want a percentage from 0 up to, not including, 100", o.untilLimit)
	case o.maxWait < 0:
		return fmt.Errorf("-max-wait %s: want a positive duration, or 0 for no limit", o.maxWait)
	case o.maxAge <= 0:
		return fmt.Errorf("-max-age %s: want a positive duration", o.maxAge)
	case o.check && o.maxWait > 0:
		return errors.New("-check looks once and exits, so it takes no -max-wait")
	}
	if o.remote != "" {
		if u, err := url.Parse(o.remote); err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
			return fmt.Errorf("-remote %q: want an http or https URL", o.remote)
		}
	}
	return nil
}

// run looks, and sleeps, until there is room or a reason to stop. An error
// means the wait could not be done at all; every other ending is an outcome.
func (w waiter) run(ctx context.Context) (waitOutcome, error) {
	out := waitOutcome{UntilPercent: w.o.untilLimit, Windows: []limits.Room{}}
	start := w.clock.elapsed()
	finish := func(result string) (waitOutcome, error) {
		out.Result = result
		out.WaitedSeconds = int64((w.clock.elapsed() - start) / time.Second)
		return out, nil
	}
	worked, said := false, ""
	for {
		rooms, now, err := w.look(ctx)
		if ctx.Err() != nil {
			// Even with room: the user has asked for the work not to start.
			return finish("interrupted")
		}
		var auth authError
		var setup setupError
		if errors.As(err, &auth) || errors.As(err, &setup) && !worked {
			return out, err
		}

		// Progress is printed when the situation changes, not on every look.
		var state string
		next := waitPoll
		if err != nil {
			out.Error, state = err.Error(), "failed"
		} else {
			worked = true
			out.Error, out.Windows, out.now = "", rooms, now
			state = roomStates(rooms)
			if worst(rooms) == limits.StateRoom {
				return finish("room")
			}
			next = waitDelay(rooms, now)
		}
		if w.o.check {
			if err != nil {
				return finish(limits.StateUnknown)
			}
			return finish(worst(rooms))
		}
		if state != said {
			said = state
			if err != nil {
				w.note("could not read the limits, will keep trying: " + err.Error())
			} else {
				w.note("waiting: " + describeRooms(rooms, w.o.untilLimit, now))
			}
		}

		if w.o.maxWait > 0 {
			left := w.o.maxWait - (w.clock.elapsed() - start)
			if left <= 0 {
				return finish("timeout")
			}
			next = min(next, left)
		}
		if w.clock.pause(ctx, next) != nil {
			return finish("interrupted")
		}
	}
}

// look reads the windows once and judges the chosen ones.
func (w waiter) look(ctx context.Context) ([]limits.Room, time.Time, error) {
	rctx, cancel := context.WithTimeout(ctx, waitReadTimeout)
	defer cancel()
	r, err := w.read(rctx)
	if err != nil {
		return nil, time.Time{}, err
	}
	chosen, err := chooseWindows(r.windows, w.o)
	if err != nil {
		return nil, time.Time{}, setupError{err}
	}
	rooms := make([]limits.Room, len(chosen))
	for i, s := range chosen {
		rooms[i] = s.Room(w.o.untilLimit, r.now, w.o.maxAge)
	}
	return rooms, r.now, nil
}

// chooseWindows narrows to the accounts, agents and windows asked for. Each
// name given must pick something: a misspelt window that was quietly dropped
// would report room without ever being looked at.
func chooseWindows(all []limits.Status, o options) ([]limits.Status, error) {
	accounts, agents, windows := splitNames(o.account), splitNames(o.agent), splitNames(o.window)
	is := func(want, have string) bool { return strings.EqualFold(want, have) }
	hasAgent := func(s limits.Status, want string) bool {
		return slices.ContainsFunc(s.Agents, func(a string) bool { return is(want, a) })
	}
	match := func(names []string, f func(string) bool) bool {
		return len(names) == 0 || slices.ContainsFunc(names, f)
	}
	var out []limits.Status
	for _, s := range all {
		if match(accounts, func(n string) bool { return is(n, s.Account) }) &&
			match(windows, func(n string) bool { return is(n, s.Window) }) &&
			match(agents, func(n string) bool { return hasAgent(s, n) }) {
			out = append(out, s)
		}
	}
	for _, sel := range []struct {
		flag  string
		names []string
		has   func(limits.Status, string) bool
	}{
		{"-account", accounts, func(s limits.Status, n string) bool { return is(n, s.Account) }},
		{"-window", windows, func(s limits.Status, n string) bool { return is(n, s.Window) }},
		{"-agent", agents, hasAgent},
	} {
		for _, n := range sel.names {
			if !slices.ContainsFunc(out, func(s limits.Status) bool { return sel.has(s, n) }) {
				var have []string
				for _, s := range all {
					have = append(have, windowLabel(s.Account, s.Window, s.Agents))
				}
				return nil, fmt.Errorf("%s %q picks no window; the limits file has: %s", sel.flag, n, strings.Join(have, ", "))
			}
		}
	}
	if len(out) == 0 {
		return nil, errors.New("no plan-limit windows to wait for")
	}
	return out, nil
}

func splitNames(v string) []string {
	var out []string
	for _, n := range strings.Split(v, ",") {
		if n = strings.TrimSpace(n); n != "" {
			out = append(out, n)
		}
	}
	return out
}

func windowLabel(account, window string, agents []string) string {
	s := account + " · " + window
	if len(agents) > 0 {
		s += " (" + strings.Join(agents, ", ") + ")"
	}
	return s
}

// worst is the state of the windows together: room only if every one has it,
// and over ahead of unknown, since that much is certain.
func worst(rooms []limits.Room) string {
	state := limits.StateRoom
	for _, r := range rooms {
		switch r.State {
		case limits.StateRoom:
		case limits.StateOver:
			return limits.StateOver
		default:
			state = limits.StateUnknown
		}
	}
	return state
}

func roomStates(rooms []limits.Room) string {
	var b strings.Builder
	for _, r := range rooms {
		fmt.Fprintf(&b, "%s\x00%s\x00%s\n", r.Account, r.Window, r.State)
	}
	return b.String()
}

// waitDelay is how long until another look could say something new. When
// every window in the way only empties at a known reset, that is the last of
// those resets; otherwise it is the usual poll.
func waitDelay(rooms []limits.Room, now time.Time) time.Duration {
	var last time.Time
	for _, r := range rooms {
		if r.State == limits.StateRoom {
			continue
		}
		if r.State != limits.StateOver || r.Gradual || !r.Reset.After(now) {
			return waitPoll
		}
		if r.Reset.After(last) {
			last = r.Reset
		}
	}
	return min(last.Sub(now)+waitGrace, waitLongest)
}

// describeRooms says what is in the way.
func describeRooms(rooms []limits.Room, until float64, now time.Time) string {
	var parts []string
	for _, r := range rooms {
		name := windowLabel(r.Account, r.Window, nil)
		switch r.State {
		case limits.StateOver:
			s := fmt.Sprintf("%s is at %s, above %s", name, limits.PercentText(*r.Percent), limits.PercentText(until))
			if r.Reset.After(now) {
				verb := "resets"
				if r.Gradual {
					verb = "starts to free up"
				}
				s += fmt.Sprintf(" (%s in %s)", verb, r.Reset.Sub(now).Round(time.Minute))
			}
			parts = append(parts, s)
		case limits.StateUnknown:
			parts = append(parts, name+" is unknown: "+r.Reason)
		}
	}
	return strings.Join(parts, "; ")
}

func (w waitOutcome) text() string {
	detail := describeRooms(w.Windows, w.UntilPercent, w.now)
	if w.Error != "" {
		detail = "could not read the limits: " + w.Error
	}
	switch w.Result {
	case "room":
		var parts []string
		for _, r := range w.Windows {
			parts = append(parts, windowLabel(r.Account, r.Window, nil)+" "+limits.PercentText(*r.Percent))
		}
		return "room: " + strings.Join(parts, ", ")
	case "timeout":
		return "gave up after " + (time.Duration(w.WaitedSeconds) * time.Second).String() + ": " + detail
	case "interrupted":
		return "interrupted"
	case "over":
		return "no room: " + detail
	default:
		return "unknown: " + detail
	}
}

// localLimits measures the windows from the local database and -limits-file.
func localLimits(o options) func(context.Context) (waitReading, error) {
	return func(ctx context.Context) (waitReading, error) {
		cfg, err := limits.Load(o.limitsFile)
		if err != nil {
			return waitReading{}, setupError{err}
		}
		if len(cfg.Accounts) == 0 {
			return waitReading{}, setupError{errors.New("wait needs plan limits: pass -limits-file, or -remote for a server that has them")}
		}
		// Opening would create it, and an empty database looks like room.
		if _, err := os.Stat(o.db); err != nil {
			return waitReading{}, setupError{fmt.Errorf("no database at %s", o.db)}
		}
		st, err := store.Open(o.db)
		if err != nil {
			return waitReading{}, setupError{err}
		}
		defer st.Close()
		now := time.Now()
		windows, err := st.LimitStatuses(ctx, cfg, now)
		return waitReading{now: now, windows: windows}, err
	}
}

// remoteLimits reads the windows from a server's GET /api/limits.
func remoteLimits(o options) func(context.Context) (waitReading, error) {
	c := newRemoteClient(o.remote, readTokenForRemote(o))
	return func(ctx context.Context) (waitReading, error) {
		data, err := c.do(ctx, http.MethodGet, "/api/limits", nil)
		if err != nil {
			switch msg := err.Error(); {
			case strings.Contains(msg, "/api/limits: 401 "), strings.Contains(msg, "/api/limits: 403 "):
				return waitReading{}, authError{fmt.Errorf("the server refused the token; wait needs a read token (-read-token-file): %w", err)}
			case strings.Contains(msg, "/api/limits: 404 "):
				return waitReading{}, setupError{fmt.Errorf("no plan limits at this address, or a server too old for them: %w", err)}
			}
			return waitReading{}, err
		}
		var resp struct {
			Generated  time.Time       `json:"generated"`
			Configured *bool           `json:"configured"`
			Windows    []limits.Status `json:"windows"`
		}
		// A proxy's error or sign-in page can come back as 200.
		if err := json.Unmarshal(data, &resp); err != nil || resp.Configured == nil || resp.Generated.IsZero() {
			return waitReading{}, errors.New("the answer from /api/limits is not dashd's")
		}
		if !*resp.Configured {
			return waitReading{}, setupError{errors.New("the server has no plan limits; start it with -limits-file")}
		}
		return waitReading{now: resp.Generated, windows: resp.Windows}, nil
	}
}

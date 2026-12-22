package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tonym128/dashd/internal/limits"
	"github.com/tonym128/dashd/internal/model"
	"github.com/tonym128/dashd/internal/store"
	"github.com/tonym128/dashd/internal/web"
)

// fakeWait is a clock that moves only when slept on, and a script of looks.
type fakeWait struct {
	wall  time.Time
	mono  time.Duration
	looks []time.Duration // elapsed time at each look
	notes []string
	// onSleep, when set, runs after each slice of sleep.
	onSleep func(*fakeWait)
}

func newFakeWait() *fakeWait {
	return &fakeWait{wall: time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)}
}

func (f *fakeWait) waiter(o options, look func(now time.Time) ([]limits.Status, error)) waiter {
	if o.maxAge == 0 {
		o.maxAge = 15 * time.Minute
	}
	return waiter{o: o,
		clock: waitClock{
			wall:    func() time.Time { return f.wall },
			elapsed: func() time.Duration { return f.mono },
			sleep: func(ctx context.Context, d time.Duration) error {
				f.wall, f.mono = f.wall.Add(d), f.mono+d
				if f.onSleep != nil {
					f.onSleep(f)
				}
				return ctx.Err()
			},
		},
		read: func(context.Context) (waitReading, error) {
			f.looks = append(f.looks, f.mono)
			if len(f.looks) > 10000 {
				return waitReading{}, authError{errors.New("the wait never ended")}
			}
			s, err := look(f.wall)
			return waitReading{now: f.wall, windows: s}, err
		},
		note: func(s string) { f.notes = append(f.notes, s) },
	}
}

// provided is a window with a provider reading taken a minute before now.
func provided(account, window string, pct float64, now, reset time.Time) limits.Status {
	return limits.Status{Account: account, Window: window, Agents: []string{"claude"}, Kind: limits.KindFixed,
		Provider: &limits.Reading{Provider: "claude", Utilization: pct, ObservedAt: now.Add(-time.Minute), ResetsAt: reset}}
}

func TestWaitSleepsToTheReset(t *testing.T) {
	f := newFakeWait()
	reset := f.wall.Add(2 * time.Hour)
	out, err := f.waiter(options{untilLimit: 50}, func(now time.Time) ([]limits.Status, error) {
		if now.Before(reset) {
			return []limits.Status{provided("max", "5-hour", 82, now, reset)}, nil
		}
		return []limits.Status{provided("max", "5-hour", 0, now, reset.Add(5*time.Hour))}, nil
	}).run(context.Background())
	if err != nil || out.Result != "room" {
		t.Fatalf("outcome = %+v %v", out, err)
	}
	if over := f.mono - 2*time.Hour; over < 0 || over > time.Minute {
		t.Errorf("finished %s after the reset", over)
	}
	if len(f.looks) > 12 {
		t.Errorf("%d looks in two hours; the reset was known", len(f.looks))
	}
	for i := 1; i < len(f.looks); i++ {
		if gap := f.looks[i] - f.looks[i-1]; gap > waitLongest {
			t.Errorf("slept %s, more than %s", gap, waitLongest)
		}
	}
	if len(f.notes) != 1 || !strings.Contains(f.notes[0], "82%, above 50% (resets in 2h0m0s)") {
		t.Errorf("notes = %q", f.notes)
	}
}

func TestWaitDelay(t *testing.T) {
	now := time.Now()
	over := func(in time.Duration) limits.Room {
		return limits.Room{State: limits.StateOver, Reset: now.Add(in)}
	}
	gradual := over(5 * time.Minute)
	gradual.Gradual = true
	for name, c := range map[string]struct {
		rooms []limits.Room
		want  time.Duration
	}{
		"the last of the resets":         {[]limits.Room{over(2 * time.Minute), over(5 * time.Minute)}, 5*time.Minute + waitGrace},
		"windows with room do not count": {[]limits.Room{{State: limits.StateRoom, Reset: now.Add(9 * time.Minute)}, over(time.Minute)}, time.Minute + waitGrace},
		"a far reset is checked on":      {[]limits.Room{over(100 * time.Hour)}, waitLongest},
		"a rolling window drains":        {[]limits.Room{gradual}, waitPoll},
		"unknown may resolve any time":   {[]limits.Room{over(5 * time.Minute), {State: limits.StateUnknown}}, waitPoll},
		"no reset known":                 {[]limits.Room{{State: limits.StateOver}}, waitPoll},
		"a reset already past":           {[]limits.Room{over(-time.Minute)}, waitPoll},
	} {
		if got := waitDelay(c.rooms, now); got != c.want {
			t.Errorf("%s: %s, want %s", name, got, c.want)
		}
	}
}

// Room is only ever reported from a look that worked, however the failures
// before it are arranged.
func TestWaitRidesOutOutages(t *testing.T) {
	f := newFakeWait()
	n := 0
	out, err := f.waiter(options{untilLimit: 50}, func(now time.Time) ([]limits.Status, error) {
		n++
		switch {
		case n == 1, n == 3, n == 4:
			return nil, errors.New("connection refused")
		case n == 2:
			return []limits.Status{provided("max", "5-hour", 82, now, time.Time{})}, nil
		case n == 5:
			return nil, setupError{errors.New("404 while restarting")}
		case n == 6:
			return nil, nil // up, but its limits are not loaded
		}
		return []limits.Status{provided("max", "5-hour", 10, now, time.Time{})}, nil
	}).run(context.Background())
	if err != nil || out.Result != "room" || n != 7 || out.Error != "" {
		t.Fatalf("after %d looks: %+v %v", n, out, err)
	}
	if len(f.notes) != 3 {
		t.Errorf("want one note per change, got %q", f.notes)
	}
}

func TestWaitStopsWhenWaitingCannotHelp(t *testing.T) {
	f := newFakeWait()
	_, err := f.waiter(options{untilLimit: 50}, func(time.Time) ([]limits.Status, error) {
		return nil, setupError{errors.New("no database")}
	}).run(context.Background())
	if err == nil || len(f.looks) != 1 {
		t.Errorf("setup failure: %v after %d looks", err, len(f.looks))
	}
	// A revoked token ends it even after a look has worked.
	f = newFakeWait()
	_, err = f.waiter(options{untilLimit: 50}, func(now time.Time) ([]limits.Status, error) {
		if len(f.looks) == 1 {
			return []limits.Status{provided("max", "5-hour", 82, now, time.Time{})}, nil
		}
		return nil, authError{errors.New("401")}
	}).run(context.Background())
	if err == nil || len(f.looks) != 2 {
		t.Errorf("revoked token: %v after %d looks", err, len(f.looks))
	}
}

func TestWaitGivesUp(t *testing.T) {
	for name, look := range map[string]func(time.Time) ([]limits.Status, error){
		"over": func(now time.Time) ([]limits.Status, error) {
			return []limits.Status{provided("max", "5-hour", 82, now, now.Add(40*time.Hour))}, nil
		},
		"unknown": func(time.Time) ([]limits.Status, error) {
			return []limits.Status{{Account: "max", Window: "5-hour"}}, nil
		},
		"outage": func(time.Time) ([]limits.Status, error) { return nil, errors.New("connection refused") },
	} {
		f := newFakeWait()
		out, err := f.waiter(options{untilLimit: 50, maxWait: 100 * time.Second}, look).run(context.Background())
		if err != nil || out.Result != "timeout" || out.exitCode() != exitWaitTimeout {
			t.Errorf("%s: %+v %v", name, out, err)
		}
		// It looks a last time at the deadline and not after it.
		if f.mono != 100*time.Second || f.looks[len(f.looks)-1] != 100*time.Second {
			t.Errorf("%s: ended at %s, looks %v", name, f.mono, f.looks)
		}
		if !strings.Contains(out.text(), "gave up after 1m40s: ") || strings.HasSuffix(out.text(), ": ") {
			t.Errorf("%s: text %q", name, out.text())
		}
	}
}

func TestWaitClockChanges(t *testing.T) {
	stuck := func(now time.Time) ([]limits.Status, error) {
		return []limits.Status{provided("max", "5-hour", 82, now, now.Add(40*time.Hour))}, nil
	}
	// Set back a day: the sleep still ends on time.
	f := newFakeWait()
	f.onSleep = func(f *fakeWait) {
		if f.mono == waitSlice {
			f.wall = f.wall.Add(-24 * time.Hour)
		}
	}
	_, _ = f.waiter(options{untilLimit: 50, maxWait: time.Hour}, stuck).run(context.Background())
	if f.mono != time.Hour || f.looks[1] != waitLongest {
		t.Errorf("clock set back: ended at %s, looks %v", f.mono, f.looks)
	}
	// Forward, or resumed from suspend: it looks again at once, and the
	// maximum wait is not used up by the jump.
	f = newFakeWait()
	f.onSleep = func(f *fakeWait) {
		if f.mono == waitSlice {
			f.wall = f.wall.Add(8 * time.Hour)
		}
	}
	out, _ := f.waiter(options{untilLimit: 50, maxWait: time.Hour}, stuck).run(context.Background())
	if f.looks[1] != waitSlice || f.mono != time.Hour || out.WaitedSeconds != 3600 {
		t.Errorf("clock set forward: ended at %s, looks %v, %+v", f.mono, f.looks, out)
	}
}

func TestWaitInterrupted(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	f := newFakeWait()
	f.onSleep = func(*fakeWait) { cancel() }
	out, err := f.waiter(options{untilLimit: 50}, func(now time.Time) ([]limits.Status, error) {
		return []limits.Status{provided("max", "5-hour", 82, now, time.Time{})}, nil
	}).run(ctx)
	if err != nil || out.exitCode() != exitWaitInterrupted || len(f.looks) != 1 {
		t.Fatalf("interrupted asleep: %+v %v", out, err)
	}
	// Room found as the signal arrives must not start the work.
	f = newFakeWait()
	out, _ = f.waiter(options{untilLimit: 50}, func(now time.Time) ([]limits.Status, error) {
		return []limits.Status{provided("max", "5-hour", 1, now, time.Time{})}, nil
	}).run(ctx)
	if out.exitCode() != exitWaitInterrupted {
		t.Fatalf("interrupted looking: %+v", out)
	}
	// The real clock's sleep ends with the context.
	if realWaitClock().pause(ctx, time.Hour) == nil {
		t.Fatal("a cancelled pause reported success")
	}
	if err := realWaitClock().pause(context.Background(), time.Millisecond); err != nil {
		t.Fatal(err)
	}
}

func TestChooseWindows(t *testing.T) {
	all := []limits.Status{
		{Account: "Claude Max", Window: "5-hour", Agents: []string{"claude"}},
		{Account: "Claude Max", Window: "weekly", Agents: []string{"claude"}},
		{Account: "Google", Window: "weekly", Agents: []string{"agy", "gemini"}},
	}
	for _, c := range []struct {
		o    options
		want int // 0 is an error
	}{
		{options{}, 3},
		{options{window: "WEEKLY"}, 2},
		{options{account: "claude max", window: "5-hour"}, 1},
		{options{agent: "gemini"}, 1},
		{options{agent: "claude,agy", window: "weekly"}, 2},
		{options{window: "weekly,5-huor"}, 0},
		{options{account: "Google", window: "5-hour"}, 0},
		// Google has no 5-hour window, so half of this would go unchecked.
		{options{account: "Claude Max,Google", window: "5-hour"}, 0},
		{options{agent: "codex"}, 0},
	} {
		got, err := chooseWindows(all, c.o)
		if len(got) != c.want || (err != nil) != (c.want == 0) {
			t.Errorf("%+v: %d windows, %v", c.o, len(got), err)
		}
		if err != nil && !strings.Contains(err.Error(), "Google · weekly (agy, gemini)") {
			t.Errorf("error does not list the choices: %v", err)
		}
	}
	if _, err := chooseWindows(nil, options{}); err == nil {
		t.Error("no windows at all is not room")
	}
}

func TestCheckWaitOptions(t *testing.T) {
	ok := options{untilLimit: 50, maxAge: time.Minute}
	if err := checkWaitOptions(ok); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*options){
		"negative":      func(o *options) { o.untilLimit = -1 },
		"full":          func(o *options) { o.untilLimit = 100 },
		"nan":           func(o *options) { o.untilLimit = math.NaN() },
		"max-wait":      func(o *options) { o.maxWait = -1 },
		"max-age":       func(o *options) { o.maxAge = 0 },
		"check and max": func(o *options) { o.check, o.maxWait = true, time.Minute },
		"remote":        func(o *options) { o.remote = "dashd.example.com" },
	} {
		o := ok
		change(&o)
		if checkWaitOptions(o) == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

// waitDB is a database with 250 tokens used 40 minutes ago, last scanned at
// scanned.
func waitDB(t *testing.T, scanned time.Time) (string, *store.Store) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "d.db")
	st, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	at := time.Now().Add(-40 * time.Minute)
	if err := st.ReplaceSession(model.SessionWrite{Session: model.Session{UID: "s", Agent: "claude"}, Calls: []model.Call{{
		SessionUID: "s", Agent: "claude", CallKey: "k", Model: "m", Time: at, Day: at.Format("2006-01-02"), InputTokens: 250, Priced: true,
	}}}); err != nil {
		t.Fatal(err)
	}
	if err := st.RecordScanStatus("claude", model.ScanStatus{LastScanAt: scanned}); err != nil {
		t.Fatal(err)
	}
	return path, st
}

func quietWaitStderr(t *testing.T) {
	old := waitStderr
	waitStderr = io.Discard
	t.Cleanup(func() { waitStderr = old })
}

func TestWaitCommandLocal(t *testing.T) {
	t.Setenv("DASHD_REMOTE", "")
	quietWaitStderr(t)
	db, _ := waitDB(t, time.Now())
	file := writeLimits(t)
	run := func(want int, args ...string) string {
		t.Helper()
		out, code := cli(t, append([]string{"wait", "-db", db, "-limits-file", file}, args...)...)
		if code != want {
			t.Errorf("%v = %d, want %d\n%s", args, code, want, out)
		}
		return out
	}
	if out := run(0, "-until-limit", "50"); !strings.Contains(out, "room: max · 5-hour 25%") {
		t.Errorf("room: %s", out)
	}
	if out := run(exitWaitOver, "-check", "-until-limit", "20"); !strings.Contains(out, "no room: max · 5-hour is at 25%, above 20%") {
		t.Errorf("over: %s", out)
	}
	if out := run(exitWaitTimeout, "-max-wait", "10ms", "-until-limit", "20", "-quiet"); out != "" {
		t.Errorf("-quiet printed %q", out)
	}
	var res waitOutcome
	if out := run(exitWaitOver, "-check", "-until-limit", "20", "-json", "-quiet"); json.Unmarshal([]byte(out), &res) != nil ||
		res.Result != "over" || len(res.Windows) != 1 || *res.Windows[0].Percent != 25 || res.Windows[0].Source != "derived" {
		t.Errorf("json: %s", out)
	}
	run(2, "-until-limit", "150")
	run(1, "-window", "weekly")

	missing := filepath.Join(t.TempDir(), "none.db")
	if out, code := cli(t, "wait", "-db", missing, "-limits-file", file); code != 1 || !strings.Contains(out, "no database") {
		t.Errorf("missing database = %d %s", code, out)
	}
	if out, code := cli(t, "wait", "-db", db); code != 1 || !strings.Contains(out, "-limits-file") {
		t.Errorf("no limits = %d %s", code, out)
	}

	// Collection stopped an hour ago: the same figures no longer count.
	db, _ = waitDB(t, time.Now().Add(-time.Hour))
	if out := run(exitWaitUnknown, "-check"); !strings.Contains(out, "usage data is from 40m0s ago") {
		t.Errorf("stale: %s", out)
	}
	run(0, "-check", "-max-age", "2h")
}

func TestWaitCommandRemote(t *testing.T) {
	quietWaitStderr(t)
	_, st := waitDB(t, time.Now())
	srv, err := web.New(st, nil)
	if err != nil {
		t.Fatal(err)
	}
	srv.Limits, _ = limits.Parse([]byte(limitsJSON))
	ts := httptest.NewServer(web.WithAuthConfig(web.AuthConfig{ReadToken: "read", IngestToken: "ingest"}, srv.Handler()))
	defer ts.Close()
	run := func(url string, args ...string) (string, int) {
		return cli(t, append([]string{"wait", "-check", "-remote", url}, args...)...)
	}
	if out, code := run(ts.URL, "-read-token", "read", "-agent", "claude"); code != 0 || !strings.Contains(out, "25%") {
		t.Errorf("room = %d %s", code, out)
	}
	if out, code := run(ts.URL, "-read-token", "read", "-until-limit", "10"); code != exitWaitOver {
		t.Errorf("over = %d %s", code, out)
	}
	if out, code := run(ts.URL, "-read-token", "ingest"); code != 1 || !strings.Contains(out, "read token") {
		t.Errorf("ingest token = %d %s", code, out)
	}
	srv.Limits = limits.Config{}
	if out, code := run(ts.URL, "-read-token", "read"); code != 1 || !strings.Contains(out, "no plan limits") {
		t.Errorf("not configured = %d %s", code, out)
	}

	for name, h := range map[string]http.HandlerFunc{
		"error":        func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "bad gateway", http.StatusBadGateway) },
		"sign-in page": func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "<html>Sign in</html>") },
		"other json":   func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "{}") },
	} {
		bad := httptest.NewServer(h)
		if out, code := run(bad.URL); code != exitWaitUnknown || !strings.Contains(out, "could not read the limits") {
			t.Errorf("%s = %d %s", name, code, out)
		}
		bad.Close()
	}

	// Ages are judged by the server's clock, not this machine's.
	then := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	old := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"generated": then, "configured": true,
			"windows": []limits.Status{provided("max", "5-hour", 10, then, then.Add(time.Hour))}})
	}))
	defer old.Close()
	if out, code := run(old.URL); code != 0 {
		t.Errorf("server with another clock = %d %s", code, out)
	}
}

func TestWaitProgressGoesToStderr(t *testing.T) {
	t.Setenv("DASHD_REMOTE", "")
	var progress bytes.Buffer
	old := waitStderr
	waitStderr = &progress
	defer func() { waitStderr = old }()
	db, _ := waitDB(t, time.Now())
	var out bytes.Buffer
	err := runWait(context.Background(), options{db: db, limitsFile: writeLimits(t), untilLimit: 20,
		maxAge: time.Hour, maxWait: time.Millisecond, jsonOut: true}, &out)
	var exit exitError
	if !errors.As(err, &exit) || exit.code != exitWaitTimeout || !json.Valid(out.Bytes()) {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if !strings.Contains(progress.String(), "waiting: max · 5-hour is at 25%") {
		t.Errorf("progress = %q", progress.String())
	}
}

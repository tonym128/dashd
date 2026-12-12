package tui

import (
	"bytes"
	"context"
	"errors"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"
)

// fake serves canned JSON by path and records the queries it was sent.
type fake struct {
	bodies  map[string]string
	fail    map[string]error
	queries map[string]url.Values
}

func (f *fake) Get(_ context.Context, path string, q url.Values) ([]byte, error) {
	if f.queries == nil {
		f.queries = map[string]url.Values{}
	}
	f.queries[path] = q
	if err := f.fail[path]; err != nil {
		return nil, err
	}
	b, ok := f.bodies[path]
	if !ok {
		return nil, errors.New("not found")
	}
	return []byte(b), nil
}

const (
	summaryJSON = `{
 "burn":[{"label":"Today","value":"$1.00","delta":"+10%","deltaClass":"burn-up"},
         {"label":"Last 7 days","value":"$9.00","delta":"-5%","deltaClass":"burn-down"},
         {"label":"Last 30 days","value":"$30.00","delta":"no prior spend","deltaClass":""}],
 "totalCost":10,"totalMessages":12345,"totalSessions":3,"totalTokens":4500000,"unpricedCalls":2,
 "efficiency":{"cache_hit_pct":91.4},
 "dailyStats":[{"day":"2026-12-10","cost":2},{"day":"2026-12-11","cost":0},{"day":"2026-12-12","cost":8}],
 "models":[{"name":"opus","cost":7.5,"messages":10,"total_tokens":2000,"avg_tps":55.2},
           {"name":"local-model","cost":0,"messages":3,"total_tokens":100,"unpriced":3}],
 "projects":[{"name":"/src/app","cost":10,"sessions":3,"messages":13,"tokens":2100,"agents":["claude","codex"],"last_activity_display":"2h ago"}],
 "tools":[{"name":"Read","calls":5,"errors":0,"cost":1,"avg_followup":0.2,"time_display":"3s"},
          {"name":"Bash","calls":20,"errors":4,"cost":3,"avg_followup":0.15,"time_display":"1m"}],
 "machines":[{"name":"laptop","cost":10,"sessions":3,"messages":13,"total_tokens":2100,"last_display":"now"}]
}`
	leaderboardJSON = `{"entries":[
 {"key":"claude","cost_usd":8,"pct":80,"calls":10,"sessions":2,"total_tokens":2000,"rank":1,"prev_rank":2},
 {"key":"codex","cost_usd":2,"pct":20,"calls":3,"sessions":1,"total_tokens":100,"rank":2,"prev_rank":0}]}`
	sessionsJSON = `{"sessions":[
 {"uid":"abc","title":"","agent_cmd":"claude","cost":6,"messages":8,"tokens":1500,"models":["opus"],"end_display":"1h ago"},
 {"uid":"def","title":"Fix the build","agent_cmd":"codex","cost":4,"messages":5,"tokens":600,"models":["gpt","opus"],"end_display":"2h ago"}]}`
	limitsJSON = `{"configured":true,"windows":[
 {"account":"max","window":"5h","reset":"2026-12-12T05:00:00Z","percent":85,"cost_usd":4,"tokens":100},
 {"account":"pro","window":"week","provider":{"utilization":104,"resets_at":"2026-12-14T00:00:00Z"},"over":true},
 {"account":"team","window":"month","cost_usd":12.5,"tokens":250000}]}`
)

func newFake() *fake {
	return &fake{bodies: map[string]string{
		"/api/summary":     summaryJSON,
		"/api/leaderboard": leaderboardJSON,
		"/api/sessions":    sessionsJSON,
		"/api/limits":      limitsJSON,
	}}
}

var now = time.Date(2026, 12, 12, 3, 0, 0, 0, time.UTC)

func load(t *testing.T, f *fake, period string) Data {
	t.Helper()
	i, ok := PeriodIndex(period)
	if !ok {
		t.Fatalf("no period %q", period)
	}
	d, err := Load(context.Background(), f, url.Values{"project": {"/src/app"}}, Periods[i], now)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestLoad(t *testing.T) {
	f := newFake()
	d := load(t, f, "30d")

	if got := f.queries["/api/summary"]; got.Get("range") != "30d" || got.Get("project") != "/src/app" {
		t.Errorf("summary query = %v", got)
	}
	if got := f.queries["/api/leaderboard"]; got.Get("by") != "agent" || got.Get("range") != "30d" || got.Get("project") != "/src/app" {
		t.Errorf("leaderboard query = %v", got)
	}
	if got := f.queries["/api/sessions"]; got.Get("sort") != "cost" {
		t.Errorf("sessions query = %v", got)
	}
	if len(d.Burn) != 3 || !d.Burn[0].Up || !d.Burn[1].Down || d.Burn[2].Up || d.Burn[2].Down {
		t.Errorf("burn = %+v", d.Burn)
	}
	if d.Cost != 10 || d.Calls != 12345 || !d.HasCache || d.CacheHit != 91.4 || d.Unpriced != 2 {
		t.Errorf("totals = %+v", d)
	}
	if len(d.Daily) != 3 || d.DailyFrom != "2026-12-10" || d.DailyTo != "2026-12-12" {
		t.Errorf("daily = %v %s %s", d.Daily, d.DailyFrom, d.DailyTo)
	}
	m := d.Tables[ViewModels]
	if len(m.Rows) != 2 || m.Rows[0][1] != "$7.50" || m.Rows[0][2] != "75.0%" || m.Rows[1][1] != "unpriced" || m.Share[0] != 0.75 {
		t.Errorf("models = %+v", m)
	}
	if p := d.Tables[ViewProjects].Rows[0]; p[5] != "claude, codex" || p[6] != "2h ago" {
		t.Errorf("projects = %v", p)
	}
	tools := d.Tables[ViewTools]
	if tools.Rows[0][0] != "Bash" || tools.Rows[0][2] != "4 (20%)" || tools.Share[0] != 1 || tools.Share[1] != 0.25 {
		t.Errorf("tools are not sorted by calls with error share: %+v", tools)
	}
	if a := d.Tables[ViewAgents].Rows; a[0][6] != "▲1" || a[1][6] != "new" || a[0][2] != "80.0%" {
		t.Errorf("agents = %v", a)
	}
	if s := d.Tables[ViewSessions].Rows; s[0][0] != "abc" || s[1][0] != "Fix the build" || s[1][5] != "gpt, opus" {
		t.Errorf("sessions = %v", s)
	}
	if mc := d.Tables[ViewMachines].Rows; mc[0][0] != "laptop" || mc[0][2] != "100.0%" {
		t.Errorf("machines = %v", mc)
	}
	if len(d.Limits) != 3 {
		t.Fatalf("limits = %+v", d.Limits)
	}
	if l := d.Limits[0]; !l.HasPct || l.Percent != 85 || l.Reset.IsZero() {
		t.Errorf("percent limit = %+v", l)
	}
	if l := d.Limits[1]; !l.HasPct || l.Percent != 104 || !l.Over || l.Reset.Day() != 14 {
		t.Errorf("provider limit = %+v", l)
	}
	if l := d.Limits[2]; l.HasPct || l.Detail != "$12.50 · 250.0K tokens" {
		t.Errorf("spend limit = %+v", l)
	}

	// "all" sends no range and moves no ranks.
	d = load(t, f, "all")
	if f.queries["/api/summary"].Has("range") {
		t.Errorf("all sent a range: %v", f.queries["/api/summary"])
	}
	if a := d.Tables[ViewAgents].Rows; a[0][6] != "" {
		t.Errorf("all-time move = %q", a[0][6])
	}
}

func TestLoadErrors(t *testing.T) {
	for _, path := range []string{"/api/summary", "/api/leaderboard", "/api/sessions"} {
		f := newFake()
		f.fail = map[string]error{path: errors.New("boom")}
		if _, err := Load(context.Background(), f, nil, Periods[0], now); err == nil {
			t.Errorf("%s failing did not fail Load", path)
		}
	}
	f := newFake()
	f.bodies["/api/summary"] = "not json"
	if _, err := Load(context.Background(), f, nil, Periods[0], now); err == nil || !strings.Contains(err.Error(), "/api/summary") {
		t.Errorf("bad JSON error = %v", err)
	}
	// Limits are optional: a server without them still draws.
	f = newFake()
	f.fail = map[string]error{"/api/limits": errors.New("404")}
	d, err := Load(context.Background(), f, nil, Periods[0], now)
	if err != nil || len(d.Limits) != 0 {
		t.Errorf("missing limits: %v %+v", err, d.Limits)
	}
}

func TestRender(t *testing.T) {
	d := load(t, newFake(), "7d")
	for _, color := range []bool{false, true} {
		for _, size := range [][2]int{{120, 40}, {80, 24}, {40, 14}, {10, 5}} {
			for v := View(0); v < viewCount; v++ {
				w, h := size[0], size[1]
				st := State{Period: 1, View: v, Source: "local", Color: color}
				lines := Render(st, d, w, h)
				if len(lines) < h {
					t.Errorf("%v %dx%d: %d lines, want at least %d", v, w, h, len(lines), h)
				}
				for _, l := range lines {
					if !strings.HasSuffix(l, clearEOL) {
						t.Errorf("line does not clear to end: %q", l)
					}
					if n := visibleLen(l); n > max(w, 20) {
						t.Errorf("%v %dx%d color=%v: line is %d wide: %q", v, w, h, color, n, l)
					}
				}
				if !color && strings.Contains(strings.Join(lines, ""), "\x1b[1m") {
					t.Errorf("styles drawn with colour off")
				}
			}
		}
	}

	plain := strings.Join(Render(State{Period: 1, Source: "box"}, d, 120, 40), "\n")
	for _, want := range []string{"dashd top · Last 7 days · box", "updated 03:00:00", "$10.00 spend", "12.3K calls",
		"cache hit 91%", "2 unpriced", "▃▁█", "2026-12-10 to 2026-12-12", "Limit max 5h", "85%", "resets in 2h00m",
		"Limit pro week", "104%", "Limit team month $12.50", "1 Models", "opus", "q quit"} {
		if !strings.Contains(plain, want) {
			t.Errorf("frame lacks %q:\n%s", want, plain)
		}
	}

	empty := Data{}
	empty.Tables[ViewModels] = Table{Headers: []string{"Model", "Cost"}, Right: []bool{false, true}}
	if s := strings.Join(Render(State{Loading: true}, empty, 80, 24), "\n"); !strings.Contains(s, "loading…") || !strings.Contains(s, "no spend in this period") || !strings.Contains(s, "nothing in this period") {
		t.Errorf("empty frame:\n%s", s)
	}
	if s := Render(State{Err: "connection refused"}, Data{}, 80, 24)[0]; !strings.Contains(s, "error: connection refused") {
		t.Errorf("error status = %q", s)
	}

	// A table taller than the screen says which rows show.
	long := d
	long.Tables[ViewSessions] = Table{Headers: []string{"Session", "Cost"}, Right: []bool{false, true}}
	for i := 0; i < 50; i++ {
		long.Tables[ViewSessions].Rows = append(long.Tables[ViewSessions].Rows, []string{"s", "$1.00"})
	}
	st := State{View: ViewSessions, Scroll: 5}
	lines := Render(st, long, 80, 24)
	if help := lines[len(lines)-1]; !strings.Contains(help, "rows 6-") || !strings.Contains(help, "of 50") {
		t.Errorf("help line = %q", help)
	}
}

func TestParseKeys(t *testing.T) {
	cases := map[string][]Key{
		"\x1b[A\x1b[B\x1b[C\x1b[D": {KeyUp, KeyDown, KeyRight, KeyLeft},
		"\x1bOH\x1bOF":             {KeyHome, KeyEnd},
		"\x1b[5~\x1b[6~":           {KeyPageUp, KeyPageDown},
		"\x1b[1~\x1b[4~":           {KeyHome, KeyEnd},
		"\x1b[Z\t":                 {KeyBackTab, KeyTab},
		"hjklrR":                   {KeyLeft, KeyDown, KeyUp, KeyRight, KeyRefresh, KeyRefresh},
		"16":                       {KeyView1, KeyView1 + 5},
		"7x":                       nil,
		"q":                        {KeyQuit},
		"\x03":                     {KeyQuit},
		"\x1b":                     {KeyQuit},
		"j\x1b[99;5ujj":            {KeyDown, KeyDown, KeyDown},
		"\x1b[1;5C":                {KeyRight},
		"\x1b[2~k":                 {KeyUp},
		"j\x1b[1":                  {KeyDown},
	}
	for in, want := range cases {
		got := ParseKeys([]byte(in))
		if len(got) != len(want) {
			t.Errorf("ParseKeys(%q) = %v, want %v", in, got, want)
			continue
		}
		for i := range got {
			if got[i] != want[i] {
				t.Errorf("ParseKeys(%q) = %v, want %v", in, got, want)
				break
			}
		}
	}
}

func TestApply(t *testing.T) {
	d := Data{}
	for i := 0; i < 40; i++ {
		d.Tables[ViewModels].Rows = append(d.Tables[ViewModels].Rows, []string{"m"})
	}
	const h = 24
	rows := visibleRows(d, h)
	st := State{Period: 0}

	if reload, quit := st.Apply(KeyLeft, d, h); !reload || quit || st.Period != len(Periods)-1 {
		t.Errorf("left from first period: %v %v %d", reload, quit, st.Period)
	}
	if reload, _ := st.Apply(KeyRight, d, h); !reload || st.Period != 0 {
		t.Errorf("right wraps: %d", st.Period)
	}
	if reload, _ := st.Apply(KeyRefresh, d, h); !reload {
		t.Error("refresh does not reload")
	}
	if _, quit := st.Apply(KeyQuit, d, h); !quit {
		t.Error("q does not quit")
	}

	st.Apply(KeyDown, d, h)
	st.Apply(KeyDown, d, h)
	if st.Scroll != 2 {
		t.Errorf("scroll = %d", st.Scroll)
	}
	st.Apply(KeyUp, d, h)
	st.Apply(KeyUp, d, h)
	st.Apply(KeyUp, d, h)
	if st.Scroll != 0 {
		t.Errorf("scroll above the top = %d", st.Scroll)
	}
	st.Apply(KeyPageDown, d, h)
	if st.Scroll != rows {
		t.Errorf("page down = %d, want %d", st.Scroll, rows)
	}
	st.Apply(KeyEnd, d, h)
	if st.Scroll != 40-rows {
		t.Errorf("end = %d, want %d", st.Scroll, 40-rows)
	}
	st.Apply(KeyPageUp, d, h)
	st.Apply(KeyHome, d, h)
	if st.Scroll != 0 {
		t.Errorf("home = %d", st.Scroll)
	}

	st.Scroll = 5
	if reload, _ := st.Apply(KeyTab, d, h); reload || st.View != ViewProjects || st.Scroll != 0 {
		t.Errorf("tab: %+v", st)
	}
	st.Apply(KeyBackTab, d, h)
	st.Apply(KeyBackTab, d, h)
	if st.View != ViewMachines {
		t.Errorf("back tab wraps to %v", st.View)
	}
	st.Apply(KeyView1+2, d, h)
	if st.View != ViewAgents {
		t.Errorf("3 = %v", st.View)
	}
	// Scrolling a short table stays at the top.
	st.Apply(KeyDown, d, h)
	if st.Scroll != 0 {
		t.Errorf("scrolled an empty table to %d", st.Scroll)
	}
}

func TestOnce(t *testing.T) {
	var out bytes.Buffer
	o := Options{Source: newFake(), Period: 2, Label: "remote"}
	if err := Once(context.Background(), o, &out, 100, 60); err != nil {
		t.Fatal(err)
	}
	s := out.String()
	if strings.Contains(s, "\x1b") || !strings.Contains(s, "Last 30 days · remote") {
		t.Errorf("once output:\n%q", s)
	}
	// Only as tall as it needs: no padding before the help line.
	if strings.Contains(s, "\n\n\n") {
		t.Errorf("once output is padded:\n%s", s)
	}
	f := newFake()
	f.fail = map[string]error{"/api/summary": errors.New("down")}
	if err := Once(context.Background(), Options{Source: f}, &out, 80, 24); err == nil {
		t.Error("Once with a failing source succeeded")
	}
}

func TestRunNeedsATerminal(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	if IsTerminal(r) {
		t.Fatal("a pipe is a terminal")
	}
	if err := Run(context.Background(), Options{Source: newFake()}, r, w); err == nil {
		t.Error("Run on a pipe succeeded")
	}
}

func TestFormatting(t *testing.T) {
	for v, want := range map[float64]string{0: "$0.00", 0.004: "$0.0040", 12.5: "$12.50", 1234567.891: "$1,234,567.89", -1500: "-$1,500.00"} {
		if got := Money(v); got != want {
			t.Errorf("Money(%v) = %q, want %q", v, got, want)
		}
	}
	for n, want := range map[int64]string{950: "950", 9999: "9,999", 12345: "12.3K", 4_500_000: "4.5M", 1_200_000_000: "1.2B"} {
		if got := Count(n); got != want {
			t.Errorf("Count(%d) = %q, want %q", n, got, want)
		}
	}
	if got := Sparkline([]float64{0, 1, 2, 4, 8}, 3); got != "▃▅█" {
		t.Errorf("Sparkline keeps the latest: %q", got)
	}
	if got := Sparkline([]float64{0, 0}, 5); got != "▁▁" {
		t.Errorf("Sparkline of nothing = %q", got)
	}
	if got := bar(0.5, 4); got != "██" {
		t.Errorf("bar = %q", got)
	}
	if got := bar(0.3, 4); got != "█▎" {
		t.Errorf("bar part = %q", got)
	}
	if bar(1, 0) != "" || bar(2, 2) != "██" {
		t.Error("bar edges")
	}
	if got := move(3, 1, true); got != "▼2" {
		t.Errorf("move down = %q", got)
	}
	if got := move(2, 2, true); got != "=" {
		t.Errorf("move same = %q", got)
	}
	for d, want := range map[time.Duration]string{-time.Minute: "now", 30 * time.Minute: "in 30m", 3*time.Hour + 5*time.Minute: "in 3h05m"} {
		if got := until(now.Add(d), now); got != want {
			t.Errorf("until(%v) = %q, want %q", d, got, want)
		}
	}
	if got := until(now.Add(72*time.Hour), now); !strings.Contains(got, ":") {
		t.Errorf("until far off = %q", got)
	}
	if got := fit("abcdef", 4, false); got != "abc…" {
		t.Errorf("fit cut = %q", got)
	}
	if got := fit("ab", 4, true); got != "  ab" {
		t.Errorf("fit right = %q", got)
	}
	if got := fit("abc", 1, false); got != "a" {
		t.Errorf("fit narrow = %q", got)
	}
	styled := "\x1b[1mhello world\x1b[0m"
	if got := cutVisible(styled, 5); visibleLen(got) != 5 || !strings.HasSuffix(got, reset) {
		t.Errorf("cutVisible = %q", got)
	}
	if got := spread("left", "right", 5); got != "left right" {
		t.Errorf("spread with no room = %q", got)
	}
	if _, ok := PeriodIndex("week"); ok {
		t.Error("PeriodIndex found week")
	}
	if ViewTools.String() != "Tools" {
		t.Error("view name")
	}
}

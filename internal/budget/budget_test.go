package budget

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func mustParse(t *testing.T, doc string) Config {
	t.Helper()
	cfg, err := Parse([]byte(doc))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	return cfg
}

func TestParseAndValidate(t *testing.T) {
	cfg := mustParse(t, `{"budgets":[
		{"name":"day","period":"day","scope":"all","limit_usd":10,"action":"block"},
		{"name":"gpt","period":"week","scope":"model","match":"gpt-5*","limit_usd":5,"action":"throttle",
		 "throttle":{"delay":"1500ms","max_per_minute":3},"soft_percent":50,"hard_percent":90}]}`)
	if got := time.Duration(cfg.Budgets[1].Throttle.Delay); got != 1500*time.Millisecond {
		t.Errorf("delay %v", got)
	}
	if cfg.Budgets[0].Soft() != 80 || cfg.Budgets[0].Hard() != 100 || cfg.Budgets[1].Soft() != 50 || cfg.Budgets[1].Hard() != 90 {
		t.Error("thresholds")
	}
	if (Budget{HardPercent: 70}).Soft() != 0 {
		t.Error("a default soft threshold above the hard one should be off")
	}
	if raw, _ := json.Marshal(cfg.Budgets[1].Throttle); !strings.Contains(string(raw), `"1.5s"`) {
		t.Errorf("duration marshals as %s", raw)
	}

	for doc, want := range map[string]string{
		`{"budgets":[{"name":"a","period":"year","scope":"all","limit_usd":1,"action":"block"}]}`:                                                                         "period",
		`{"budgets":[{"name":"a","period":"day","scope":"team","limit_usd":1,"action":"block"}]}`:                                                                         "scope",
		`{"budgets":[{"name":"a","period":"day","scope":"model","limit_usd":1,"action":"block"}]}`:                                                                        "needs a match",
		`{"budgets":[{"name":"a","period":"day","scope":"all","limit_usd":0,"action":"block"}]}`:                                                                          "limit_usd",
		`{"budgets":[{"name":"a","period":"day","scope":"all","limit_usd":1,"action":"stop"}]}`:                                                                           "action",
		`{"budgets":[{"name":"a","period":"day","scope":"all","limit_usd":1,"action":"throttle"}]}`:                                                                       "delay or max_per_minute",
		`{"budgets":[{"name":"a","period":"day","scope":"all","limit_usd":1,"action":"throttle","throttle":{"delay":"2m"}}]}`:                                             "above a minute",
		`{"budgets":[{"name":"a","period":"day","scope":"all","limit_usd":1,"action":"block","soft_percent":120}]}`:                                                       "soft_percent",
		`{"budgets":[{"name":"a","period":"day","scope":"all","limit_usd":1,"action":"block","hard_percent":-1}]}`:                                                        "hard_percent",
		`{"budgets":[{"name":"","period":"day","scope":"all","limit_usd":1,"action":"block"}]}`:                                                                           "name",
		`{"budgets":[{"name":"a","period":"day","scope":"all","limit_usd":1,"action":"block"},{"name":"a","period":"day","scope":"all","limit_usd":1,"action":"block"}]}`: "twice",
		`{"budgets":[{"name":"a","period":"day","scope":"all","limit_usd":1,"acton":"block"}]}`:                                                                           "unknown field",
		`{"budgets":[{"name":"a","period":"day","scope":"all","limit_usd":1,"action":"throttle","throttle":{"delay":5}}]}`:                                                "duration",
	} {
		if _, err := Parse([]byte(doc)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: error %v, want it to mention %q", doc, err, want)
		}
	}
	if cfg, err := Load(""); err != nil || len(cfg.Budgets) != 0 {
		t.Error("an empty path should be no budgets")
	}
	if _, err := Load(filepath.Join(t.TempDir(), "missing.json")); err == nil {
		t.Error("a missing file loaded")
	}
}

func TestPeriods(t *testing.T) {
	loc := time.FixedZone("x", 10*3600)
	wed := time.Date(2026, 12, 9, 15, 30, 0, 0, loc) // a Wednesday
	if got := PeriodStart(PeriodDay, wed); !got.Equal(time.Date(2026, 12, 9, 0, 0, 0, 0, loc)) {
		t.Errorf("day %v", got)
	}
	if got := PeriodStart(PeriodWeek, wed); !got.Equal(time.Date(2026, 12, 7, 0, 0, 0, 0, loc)) {
		t.Errorf("week %v, want Monday", got)
	}
	sun := time.Date(2026, 12, 13, 23, 0, 0, 0, loc)
	if got := PeriodStart(PeriodWeek, sun); !got.Equal(time.Date(2026, 12, 7, 0, 0, 0, 0, loc)) {
		t.Errorf("Sunday's week %v", got)
	}
	if got := PeriodStart(PeriodMonth, wed); !got.Equal(time.Date(2026, 12, 1, 0, 0, 0, 0, loc)) {
		t.Errorf("month %v", got)
	}
	if got := PeriodEnd(PeriodMonth, time.Date(2026, 12, 1, 0, 0, 0, 0, loc)); got.Month() != time.January || got.Year() != 2027 {
		t.Errorf("month end %v", got)
	}
	if got := PeriodEnd(PeriodWeek, PeriodStart(PeriodWeek, wed)); got.Weekday() != time.Monday {
		t.Errorf("week end %v", got)
	}
}

func TestMatches(t *testing.T) {
	a := Attrs{Agent: "ollama", Model: "GPT-5-mini", Machine: "desk", Project: "/w/client-a/app", Developer: "alice"}
	tags := func(tag, project string) bool { return tag == "clientA" && strings.HasPrefix(project, "/w/client-a") }
	for _, tc := range []struct {
		b    Budget
		want bool
	}{
		{Budget{Scope: ScopeAll}, true},
		{Budget{Scope: ScopeAgent, Match: "Ollama"}, true},
		{Budget{Scope: ScopeAgent, Match: "codex"}, false},
		{Budget{Scope: ScopeModel, Match: "gpt-5*"}, true},
		{Budget{Scope: ScopeModel, Match: "gpt-5"}, false},
		{Budget{Scope: ScopeModel, Match: "gpt-5-mini"}, true},
		{Budget{Scope: ScopeMachine, Match: "desk"}, true},
		{Budget{Scope: ScopeDeveloper, Match: "Alice"}, true},
		{Budget{Scope: ScopeDeveloper, Match: "bob"}, false},
		{Budget{Scope: ScopeProject, Match: "/w/client-a"}, true},
		{Budget{Scope: ScopeProject, Match: "/w/client-b"}, false},
		{Budget{Scope: ScopeTag, Match: "clientA"}, true},
		{Budget{Scope: ScopeTag, Match: "clientB"}, false},
		{Budget{Scope: "other"}, false},
	} {
		if got := tc.b.Matches(a, tags); got != tc.want {
			t.Errorf("%s %q: %v, want %v", tc.b.Scope, tc.b.Match, got, tc.want)
		}
	}
	if (Budget{Scope: ScopeTag, Match: "clientA"}).Matches(a, nil) {
		t.Error("a tag matched with no tags configured")
	}
}

type clock struct{ t time.Time }

func (c *clock) now() time.Time { return c.t }

func newEngine(t *testing.T, doc string, c *clock) (*Engine, *[]Event) {
	t.Helper()
	var events []Event
	e := New(Options{Config: mustParse(t, doc), Now: c.now, Events: func(ev Event) { events = append(events, ev) }})
	return e, &events
}

func kinds(events []Event) string {
	var out []string
	for _, e := range events {
		out = append(out, e.Budget+":"+e.Kind)
	}
	return strings.Join(out, ",")
}

func TestBlockSoftAlertAndPeriodRollover(t *testing.T) {
	c := &clock{time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)}
	e, events := newEngine(t, `{"budgets":[{"name":"day","period":"day","scope":"all","limit_usd":10,"action":"block"},
		{"name":"note","period":"month","scope":"agent","match":"ollama","limit_usd":1,"action":"alert"}]}`, c)
	a := Attrs{Agent: "proxy", Model: "m"}
	if d := e.Check(a); d.Block || d.Delay != 0 {
		t.Fatalf("fresh budget blocked: %+v", d)
	}
	e.Record(a, 8.5, c.t)
	if kinds(*events) != "day:soft" {
		t.Errorf("events %q", kinds(*events))
	}
	e.Record(a, 2, c.t)
	d := e.Check(a)
	if !d.Block || d.Budget != "day" || !strings.Contains(d.Message, "$10.50 of $10.00") || d.RetryAfter != 14*time.Hour {
		t.Errorf("decision %+v", d)
	}
	if kinds(*events) != "day:soft,day:blocked" {
		t.Errorf("events %q: each threshold is told once", kinds(*events))
	}
	e.Check(a)
	if len(*events) != 2 {
		t.Error("a repeat check repeated an event")
	}

	// An alert-only budget never blocks.
	o := Attrs{Agent: "ollama"}
	e.Record(o, 5, c.t)
	if d := e.Check(Attrs{Agent: "ollama", Model: "x"}); !d.Block || d.Budget != "day" {
		t.Errorf("ollama decision %+v: only the day budget blocks", d)
	}
	if !strings.Contains(kinds(*events), "note:hard") {
		t.Errorf("events %q", kinds(*events))
	}

	// A call from yesterday finishing today is not today's.
	c.t = c.t.Add(14 * time.Hour)
	e.Record(a, 100, c.t.Add(-time.Hour))
	if d := e.Check(a); d.Block {
		t.Errorf("a new day is still blocked: %+v", d)
	}
	for _, s := range e.Statuses() {
		if s.Name == "day" && (s.SpentUSD != 0 || s.Over) {
			t.Errorf("status %+v", s)
		}
	}

	// Non-finite and zero costs are ignored.
	e.Record(a, 0, c.t)
	e.Record(a, -1, c.t)
	if s := e.Statuses()[0]; s.SpentUSD != 0 {
		t.Errorf("spent %v", s.SpentUSD)
	}
}

func TestThrottleDelayAndRateCap(t *testing.T) {
	c := &clock{time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)}
	e, events := newEngine(t, `{"budgets":[{"name":"t","period":"week","scope":"model","match":"m","limit_usd":1,
		"action":"throttle","throttle":{"delay":"2s","max_per_minute":2}}]}`, c)
	a := Attrs{Model: "m"}
	e.Record(a, 1, c.t)
	if kinds(*events) != "t:throttled" {
		t.Errorf("events %q", kinds(*events))
	}
	for i := range 2 {
		if d := e.Check(a); d.Block || d.Delay != 2*time.Second {
			t.Fatalf("request %d: %+v", i, d)
		}
		c.t = c.t.Add(10 * time.Second)
	}
	d := e.Check(a)
	if !d.Block || d.Delay != 0 || d.RetryAfter != 40*time.Second || !strings.Contains(d.Message, "2 requests a minute") {
		t.Errorf("third request in a minute: %+v", d)
	}
	c.t = c.t.Add(41 * time.Second)
	if d := e.Check(a); d.Block {
		t.Errorf("after the minute: %+v", d)
	}
	if d := e.Check(Attrs{Model: "other"}); d.Delay != 0 || d.Block {
		t.Errorf("an unmatched model was throttled: %+v", d)
	}
}

func TestOverrides(t *testing.T) {
	c := &clock{time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)}
	e, events := newEngine(t, `{"budgets":[{"name":"b","period":"day","scope":"all","limit_usd":1,"action":"block"}]}`, c)
	e.Record(Attrs{}, 2, c.t)
	if !e.Check(Attrs{}).Block {
		t.Fatal("not blocked")
	}
	ev, err := e.Override("b", time.Hour, "127.0.0.1", "release day")
	if err != nil || ev.Kind != EventOverride || !ev.Until.Equal(c.t.Add(time.Hour)) {
		t.Fatalf("override %+v %v", ev, err)
	}
	if e.Check(Attrs{}).Block {
		t.Error("blocked during an override")
	}
	if s := e.Statuses()[0]; s.Overridden.IsZero() {
		t.Error("status does not show the override")
	}
	c.t = c.t.Add(61 * time.Minute)
	if !e.Check(Attrs{}).Block {
		t.Error("the override did not expire")
	}
	if _, err := e.Override("*", time.Hour, "x", ""); err != nil || e.Check(Attrs{}).Block {
		t.Errorf("wildcard override: %v", err)
	}
	if s := e.Statuses()[0]; s.Overridden.IsZero() {
		t.Error("status does not show the wildcard override")
	}
	if ev, err := e.Override("*", 0, "x", ""); err != nil || ev.Kind != EventOverrideDone || !e.Check(Attrs{}).Block {
		t.Errorf("clearing: %+v %v", ev, err)
	}
	if _, err := e.Override("nope", time.Hour, "x", ""); err == nil {
		t.Error("an unknown budget was overridden")
	}
	if _, err := e.Override("b", 8*24*time.Hour, "x", ""); err == nil {
		t.Error("an override past the maximum was accepted")
	}
	if !strings.Contains(kinds(*events), "b:override,b:override_ended") && !strings.Contains(kinds(*events), "*:override_ended") {
		t.Errorf("events %q", kinds(*events))
	}
}

func TestRefreshFromBaseline(t *testing.T) {
	c := &clock{time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)}
	var gotStarts []time.Time
	fail := false
	base := func(_ context.Context, starts []time.Time) ([]Row, error) {
		gotStarts = starts
		if fail {
			return nil, errors.New("db gone")
		}
		return []Row{
			{Attrs: Attrs{Agent: "claude", Model: "opus"}, Since: []float64{3, 10, 40}},
			{Attrs: Attrs{Agent: "ollama", Model: "llama"}, Since: []float64{0, 1, 2}},
		}, nil
	}
	cfg := mustParse(t, `{"budgets":[{"name":"d","period":"day","scope":"all","limit_usd":10,"action":"block"},
		{"name":"w","period":"week","scope":"agent","match":"claude","limit_usd":10,"action":"block"},
		{"name":"m","period":"month","scope":"all","limit_usd":100,"action":"block"}]}`)
	var events []Event
	e := New(Options{Config: cfg, Baseline: base, Now: c.now, Events: func(ev Event) { events = append(events, ev) }})
	if err := e.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(gotStarts) != 3 || !gotStarts[1].Equal(time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("starts %v", gotStarts)
	}
	got := map[string]float64{}
	for _, s := range e.Statuses() {
		got[s.Name] = s.SpentUSD
	}
	if got["d"] != 3 || got["w"] != 10 || got["m"] != 42 {
		t.Errorf("spent %v", got)
	}
	if !e.Check(Attrs{Agent: "claude"}).Block || e.Check(Attrs{Agent: "ollama"}).Block {
		t.Error("the week budget should block claude only")
	}
	if kinds(events) != "w:blocked" {
		t.Errorf("events %q", kinds(events))
	}
	// Live spend since a refresh counts until the next refresh replaces it.
	e.Record(Attrs{Agent: "ollama"}, 7.5, c.t)
	if !e.Check(Attrs{Agent: "ollama"}).Block {
		t.Error("live spend did not count")
	}
	fail = true
	if err := e.Refresh(context.Background()); err == nil {
		t.Error("a baseline error was swallowed")
	}
	if New(Options{}).Refresh(context.Background()) != nil || New(Options{}).Enabled() {
		t.Error("an empty engine")
	}
	if d := New(Options{}).Check(Attrs{}); d.Block {
		t.Error("an empty engine blocked")
	}
}

func TestStatePersistsWithoutBaseline(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state", "budgets.json")
	c := &clock{time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)}
	cfg := mustParse(t, `{"budgets":[{"name":"b","period":"day","scope":"all","limit_usd":5,"action":"block"}]}`)
	e := New(Options{Config: cfg, StatePath: path, Now: c.now})
	e.Record(Attrs{}, 6, c.t)
	if _, err := e.Override("b", time.Hour, "x", ""); err != nil {
		t.Fatal(err)
	}

	again := New(Options{Config: cfg, StatePath: path, Now: c.now})
	s := again.Statuses()[0]
	if s.SpentUSD != 6 || s.Overridden.IsZero() {
		t.Errorf("after a restart: %+v", s)
	}
	c.t = c.t.Add(2 * time.Hour)
	if !again.Check(Attrs{}).Block {
		t.Error("a restart reset a spent budget")
	}
}

func TestHandler(t *testing.T) {
	c := &clock{time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)}
	e, _ := newEngine(t, `{"budgets":[{"name":"b","period":"day","scope":"all","limit_usd":5,"action":"block"}]}`, c)
	do := func(h http.Handler, method, path, token, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.RemoteAddr = "10.0.0.7:5555"
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	if rec := do(Handler(e, "/_dashd/", ""), "GET", "/_dashd/budgets", "x", ""); rec.Code != http.StatusForbidden {
		t.Errorf("no admin token configured: %d", rec.Code)
	}
	h := Handler(e, "/_dashd/", "adm")
	if rec := do(h, "GET", "/_dashd/budgets", "wrong", ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("wrong token: %d", rec.Code)
	}
	rec := do(h, "GET", "/_dashd/budgets", "adm", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"name": "b"`) {
		t.Errorf("status: %d %s", rec.Code, rec.Body.String())
	}
	rec = do(h, "POST", "/_dashd/budgets/override", "adm", `{"budget":"b","for":"30m","reason":"demo"}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"by": "10.0.0.7"`) {
		t.Errorf("override: %d %s", rec.Code, rec.Body.String())
	}
	if rec := do(h, "POST", "/_dashd/budgets/override", "adm", `{"budget":"b","for":"0"}`); rec.Code != http.StatusOK {
		t.Errorf("clear: %d", rec.Code)
	}
	for _, tc := range []struct {
		method, path, body string
		code               int
	}{
		{"POST", "/_dashd/budgets/override", `{"budget":"b","for":"soon"}`, http.StatusBadRequest},
		{"POST", "/_dashd/budgets/override", `{"budget":"zz","for":"1h"}`, http.StatusBadRequest},
		{"POST", "/_dashd/budgets/override", `{"budget":"b","for":"1h","extra":1}`, http.StatusBadRequest},
		{"GET", "/_dashd/budgets/override", "", http.StatusMethodNotAllowed},
		{"POST", "/_dashd/budgets", "", http.StatusMethodNotAllowed},
		{"GET", "/_dashd/nope", "", http.StatusNotFound},
	} {
		if rec := do(h, tc.method, tc.path, "adm", tc.body); rec.Code != tc.code {
			t.Errorf("%s %s %s: %d, want %d", tc.method, tc.path, tc.body, rec.Code, tc.code)
		}
	}
}

package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/tonym128/dashd/internal/model"
)

func TestLeaderboardRanksAndMovement(t *testing.T) {
	srv, st := newTestServer(t)
	add := func(uid, mdl, day string, cost float64, tokens, out int, secs float64) {
		at, err := time.ParseInLocation("2006-01-02 15:04", day+" 12:00", time.Local)
		if err != nil {
			t.Fatal(err)
		}
		c := model.Call{SessionUID: uid, Agent: model.AgentClaude, Model: mdl, CallKey: uid + mdl + day, Time: at,
			Day: day, InputTokens: tokens - out, OutputTokens: out, TotalTokens: tokens, LLMSeconds: secs, CostUSD: cost, Priced: true}
		if err := st.AppendSession(model.SessionWrite{Session: model.Session{UID: uid, Agent: model.AgentClaude, Project: "/w/p"}, Calls: []model.Call{c}}); err != nil {
			t.Fatal(err)
		}
	}
	// This week: a leads on cost, b on tokens; c is new.
	add("s1", "a", "2026-11-10", 5, 100, 400, 40)
	add("s2", "b", "2026-11-11", 3, 1000, 50, 10)
	add("s3", "c", "2026-11-12", 1, 10, 0, 0)
	// The week before: b led.
	add("s4", "b", "2026-11-03", 9, 10, 0, 0)
	add("s5", "a", "2026-11-04", 1, 10, 0, 0)

	get := func(q string) (leaderDoc, int) {
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/leaderboard?"+q, nil))
		var doc leaderDoc
		if rec.Code == http.StatusOK {
			if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
				t.Fatal(err)
			}
		}
		return doc, rec.Code
	}
	week := "date_from=2026-11-08&date_to=2026-11-14"
	doc, code := get(week)
	if code != http.StatusOK || doc.By != "model" || doc.Metric != "cost" || len(doc.Entries) != 3 {
		t.Fatalf("%d %+v", code, doc)
	}
	if doc.PrevFrom != "2026-11-01" || doc.PrevTo != "2026-11-07" || doc.Total.Cost != 9 {
		t.Errorf("period %s..%s total %+v", doc.PrevFrom, doc.PrevTo, doc.Total)
	}
	want := []struct {
		key       string
		prev      int
		pct       float64
		prevValue float64
	}{{"a", 2, 5.0 / 9 * 100, 1}, {"b", 1, 3.0 / 9 * 100, 9}, {"c", 0, 1.0 / 9 * 100, 0}}
	for i, w := range want {
		e := doc.Entries[i]
		if e.Rank != i+1 || e.Key != w.key || e.PrevRank != w.prev || e.PrevValue != w.prevValue || e.Pct < w.pct-0.01 || e.Pct > w.pct+0.01 {
			t.Errorf("entry %d: %+v, want %+v", i, e, w)
		}
	}

	doc, _ = get(week + "&metric=tokens&limit=1")
	if len(doc.Entries) != 1 || doc.Entries[0].Key != "b" || doc.More != 2 {
		t.Errorf("tokens: %+v", doc)
	}
	// Speed ranks only entries with enough timed calls: a's 400 tokens in 40s.
	doc, _ = get(week + "&metric=tps")
	if len(doc.Entries) != 1 || doc.Entries[0].Key != "a" || doc.Entries[0].Value != 10 || doc.Entries[0].Pct != 0 {
		t.Errorf("tps: %+v", doc.Entries)
	}
	// All time has no previous period.
	doc, _ = get("by=project")
	if len(doc.Entries) != 1 || doc.Entries[0].Key != "/w/p" || doc.PrevFrom != "" || doc.Entries[0].PrevRank != 0 || doc.From != "" {
		t.Errorf("all time by project: %+v", doc)
	}
	for _, q := range []string{"by=nope", "metric=nope", "limit=0", "limit=101", "limit=x", "date_from=bad"} {
		if _, code := get(q); code != http.StatusBadRequest {
			t.Errorf("%s: %d", q, code)
		}
	}
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/leaderboard", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST: %d", rec.Code)
	}
}

func TestLeaderboardKeepsPrivateDevelopersPrivate(t *testing.T) {
	f := newTeamFixture(t)
	for _, p := range []struct{ token, uid string }{{"alice-push", "sa"}, {"bob-push", "sb"}, {"carol-push", "sc"}} {
		if rec := f.push(t, p.token, "box-"+p.uid, p.uid, "/w/"+p.uid, ""); rec.Code != http.StatusOK {
			t.Fatalf("push %s: %d %s", p.token, rec.Code, rec.Body)
		}
	}
	read := func(token string) leaderDoc {
		rec := f.do(t, token, http.MethodGet, "/api/leaderboard?by=developer&metric=calls", "")
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", token, rec.Code, rec.Body)
		}
		var doc leaderDoc
		if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
			t.Fatal(err)
		}
		return doc
	}
	names := func(doc leaderDoc) (out []string) {
		for i, e := range doc.Entries {
			if e.Rank != i+1 {
				t.Errorf("ranks must be contiguous among visible entries: %+v", doc.Entries)
			}
			out = append(out, e.Key)
		}
		return out
	}
	// alice sees herself and bob, who shares; carol is one private developer.
	doc := read("alice")
	if got := names(doc); len(got) != 2 || doc.Private == nil || doc.Private.Developers != 1 || doc.Total.Calls != 3 {
		t.Errorf("alice: %v %+v", got, doc.Private)
	}
	for _, e := range doc.Entries {
		if e.Key == "carol" || (e.Key == "alice") != e.You {
			t.Errorf("alice's view: %+v", e)
		}
	}
	// A reader with no developer sees only bob.
	if doc := read("nobody"); len(doc.Entries) != 1 || doc.Entries[0].Key != "bob" || doc.Private.Developers != 2 {
		t.Errorf("nobody: %+v", doc)
	}
	// An admin sees everyone, and nothing is folded away.
	if doc := read("admin"); len(doc.Entries) != 3 || doc.Private != nil {
		t.Errorf("admin: %+v", doc)
	}
	// Other dimensions still count private usage.
	rec := f.do(t, "nobody", http.MethodGet, "/api/leaderboard?by=machine&metric=calls", "")
	var byMachine leaderDoc
	if json.Unmarshal(rec.Body.Bytes(), &byMachine) != nil || len(byMachine.Entries) != 3 {
		t.Errorf("by machine: %s", rec.Body)
	}
	// Filtering to a private developer is refused, as everywhere.
	if rec := f.do(t, "nobody", http.MethodGet, "/api/leaderboard?developer=carol", ""); rec.Code != http.StatusForbidden {
		t.Errorf("filter to carol: %d", rec.Code)
	}
	if rec := f.do(t, "", http.MethodGet, "/api/leaderboard", ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("no token: %d", rec.Code)
	}
	if rec := f.do(t, "alice-push", http.MethodGet, "/api/leaderboard", ""); rec.Code != http.StatusForbidden && rec.Code != http.StatusUnauthorized {
		t.Errorf("ingest token: %d", rec.Code)
	}
}

func TestBrowserLeaderboardView(t *testing.T) {
	srv, st := newTestServer(t)
	srv.Generated = time.Now
	now := time.Now()
	spend(t, st, "a", "/w/a", now.Add(-time.Hour), 2)
	spend(t, st, "b", "/w/b", now.Add(-2*time.Hour), 7)
	var got struct {
		Rows      []string
		Head      string
		ByProject []string
		Pressed   string
		Sortable  bool
		Persisted string
	}
	probe(t, srv.Handler(), 1280, "/?range=7d#leaderboard", `
		await sleep(600);
		const names = () => [...doc.querySelectorAll('#leaderboard-tbody tr')].map(r => r.cells[2].textContent.trim());
		const by = doc.getElementById('leaderboard-by');
		by.value = 'project'; by.dispatchEvent(new win.Event('change')); await sleep(600);
		const out = { ByProject: names() };
		doc.querySelector('[data-leader-metric="calls"]').click(); await sleep(600);
		out.Rows = [...doc.querySelectorAll('#leaderboard-tbody tr')].map(r => r.cells[3].textContent.trim());
		out.Head = doc.getElementById('leaderboard-value-head').textContent;
		out.Pressed = doc.querySelector('[aria-pressed="true"][data-leader-metric]').dataset.leaderMetric;
		out.Sortable = !!doc.querySelector('#leaderboard-table th button.sort-btn #leaderboard-name-head');
		out.Persisted = win.localStorage.getItem('dashd:leaderboard');
		return out;`, &got)
	if len(got.ByProject) != 2 || got.ByProject[0] != "/w/b" || got.Head != "Calls" || got.Pressed != "calls" ||
		len(got.Rows) != 2 || got.Rows[0] != "1" || !got.Sortable || got.Persisted != `{"by":"project","metric":"calls"}` {
		t.Errorf("%+v", got)
	}
}

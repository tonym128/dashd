package web

import (
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tonym128/dashd/internal/model"
	"github.com/tonym128/dashd/internal/store"
)

// compareCall stores one session of one call.
func compareCall(t *testing.T, st *store.Store, c model.Call) {
	t.Helper()
	at, err := time.ParseInLocation("2006-01-02 15:04", c.Day+" 12:00", time.Local)
	if err != nil {
		t.Fatal(err)
	}
	c.SessionUID, c.CallKey, c.Time = strings.Join([]string{c.Machine, c.Project, c.Agent, c.Model, c.Day}, "|"), "k", at
	c.TotalTokens = c.InputTokens + c.CacheReadTokens
	if err := st.AppendSession(model.SessionWrite{Session: model.Session{UID: c.SessionUID, Agent: c.Agent, Project: c.Project,
		Machine: c.Machine}, Calls: []model.Call{c}}); err != nil {
		t.Fatal(err)
	}
}

func seedCompare(t *testing.T, st *store.Store) {
	t.Helper()
	for _, c := range []model.Call{
		{Machine: "desk", Project: "/w/a", Agent: "claude", Model: "big", Day: "2026-11-10", InputTokens: 100, CacheReadTokens: 300, CostUSD: 6, Priced: true},
		{Machine: "desk", Project: "/w/b", Agent: "codex", Model: "small", Day: "2026-11-12", InputTokens: 100, CostUSD: 2, Priced: true},
		{Machine: "lap", Project: "/w/a", Agent: "claude", Model: "small", Day: "2026-11-11", InputTokens: 50, CostUSD: 3, Priced: true},
		{Machine: "lap", Project: "/w/c,d", Agent: "claude", Model: "odd", Day: "2026-11-12", InputTokens: 50},
		{Machine: "ci", Project: "/w/a", Agent: "claude", Model: "small", Day: "2026-10-01", InputTokens: 10, CostUSD: 1, Priced: true},
	} {
		compareCall(t, st, c)
	}
}

func getCompare(t *testing.T, h http.Handler, q string) (compareDoc, int) {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/compare?"+q, nil))
	var doc compareDoc
	if rec.Code == http.StatusOK {
		if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
			t.Fatal(err)
		}
	}
	return doc, rec.Code
}

func compareKeys(doc compareDoc) (out []string) {
	for _, e := range doc.Entries {
		out = append(out, e.Key)
	}
	return out
}

func TestCompareSideBySide(t *testing.T) {
	srv, st := newTestServer(t)
	seedCompare(t, st)
	h := srv.Handler()

	// The order asked for is the order shown.
	doc, code := getCompare(t, h, "with=lap&with=desk&with=lap")
	if code != http.StatusOK || !slices.Equal(compareKeys(doc), []string{"lap", "desk"}) || len(doc.Options) != 3 {
		t.Fatalf("%d %+v", code, doc)
	}
	lap, desk := doc.Entries[0], doc.Entries[1]
	if desk.Cost != 8 || desk.Calls != 2 || desk.Sessions != 2 || desk.Tokens != 500 || desk.CostPerCall != 4 ||
		desk.CacheHitPct != 60 || math.Abs(desk.Pct-8.0/12*100) > 0.01 {
		t.Errorf("desk: %+v", desk)
	}
	if lap.Unpriced != 1 || lap.Cost != 3 {
		t.Errorf("lap: %+v", lap)
	}
	if top := desk.Top["model"]; len(top) != 2 || top[0].Name != "big" || top[0].Pct != 75 {
		t.Errorf("desk's models: %+v", top)
	}
	// Unpriced usage is still listed.
	if top := lap.Top["project"]; len(top) != 2 || top[1].Name != "/w/c,d" {
		t.Errorf("lap's projects: %+v", top)
	}

	// Whatever the filters, an entry's series and shares add up to its total,
	// and its total is the Machines table's.
	for _, f := range []string{"", "model=small", "project=/w/a", "agent=claude&date_from=2026-11-01", "machine=lap", "unpriced=1"} {
		doc, _ := getCompare(t, h, f+"&with=lap&with=desk&with=ci")
		q, _ := url.ParseQuery(f)
		filter, _, _ := parseFilter(q)
		want := map[string]store.LeaderRow{}
		rows, err := st.Leaderboard(t.Context(), filter, "machine")
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range rows {
			want[r.Key] = r
		}
		for _, e := range doc.Entries {
			var daily, agents float64
			for _, c := range e.Daily {
				daily += c
			}
			for _, a := range e.Top["agent"] {
				agents += a.Cost
			}
			if e.Cost != want[e.Key].Cost || e.Calls != want[e.Key].Calls || daily != e.Cost || agents != e.Cost || len(e.Daily) != len(doc.Days) {
				t.Errorf("%q: %+v, want %+v", f, e, want[e.Key])
			}
		}
	}

	// None named: the costliest two. An empty name: none at all.
	if doc, _ := getCompare(t, h, ""); !slices.Equal(compareKeys(doc), []string{"desk", "lap"}) {
		t.Errorf("default: %v", compareKeys(doc))
	}
	if doc, _ := getCompare(t, h, "with="); len(doc.Entries) != 0 || len(doc.Options) != 3 {
		t.Errorf("none chosen: %+v", doc)
	}
	// Projects compare the same way, a comma in the name included, and list
	// machines instead of themselves.
	doc, _ = getCompare(t, h, "by=project&with=/w/a&with="+url.QueryEscape("/w/c,d"))
	if !slices.Equal(compareKeys(doc), []string{"/w/a", "/w/c,d"}) || !slices.Equal(doc.Top, []string{"model", "machine", "agent"}) ||
		len(doc.Entries[0].Top["machine"]) != 3 || doc.Entries[1].Calls != 1 {
		t.Errorf("projects: %+v", doc)
	}
	for _, q := range []string{"by=model", "by=nope", "date_from=bad", "with=1&with=2&with=3&with=4&with=5&with=6&with=7"} {
		if _, code := getCompare(t, h, q); code != http.StatusBadRequest {
			t.Errorf("%s: %d", q, code)
		}
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/compare", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST: %d", rec.Code)
	}
}

func TestCompareWithOneMachineOrNone(t *testing.T) {
	srv, st := newTestServer(t)
	h := srv.Handler()
	if doc, code := getCompare(t, h, ""); code != http.StatusOK || doc.Entries == nil || len(doc.Entries) != 0 || doc.Options == nil {
		t.Errorf("empty database: %d %+v", code, doc)
	}
	compareCall(t, st, model.Call{Machine: "solo", Project: "/w/a", Agent: "claude", Model: "m", Day: "2026-11-10", CostUSD: 1, Priced: true})
	doc, _ := getCompare(t, h, "with=solo&with=gone")
	if len(doc.Entries) != 2 || doc.Entries[0].Cost != 1 || doc.Entries[1].Calls != 0 || len(doc.Entries[1].Daily) != 1 {
		t.Errorf("a machine with no usage: %+v", doc)
	}
}

func TestCompareKeepsPrivateDevelopersPrivate(t *testing.T) {
	f := newTeamFixture(t)
	for _, p := range []struct{ token, uid string }{{"alice-push", "sa"}, {"bob-push", "sb"}, {"carol-push", "sc"}} {
		if rec := f.push(t, p.token, "box-"+p.uid, p.uid, "/w/"+p.uid, ""); rec.Code != http.StatusOK {
			t.Fatalf("push %s: %d %s", p.token, rec.Code, rec.Body)
		}
	}
	get := func(token, q string) (compareDoc, string, int) {
		rec := f.do(t, token, http.MethodGet, "/api/compare?by=developer"+q, "")
		var doc compareDoc
		if rec.Code == http.StatusOK {
			if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
				t.Fatal(err)
			}
		}
		return doc, rec.Body.String(), rec.Code
	}
	// alice sees herself and bob, who shares; carol is counted, never named.
	doc, body, _ := get("alice", "")
	if len(doc.Entries) != 2 || len(doc.Options) != 2 || doc.Private == nil || doc.Private.Developers != 1 || doc.Total.Calls != 3 || strings.Contains(body, "carol") {
		t.Errorf("alice: %s", body)
	}
	for _, e := range doc.Entries {
		if e.You != (e.Key == "alice") {
			t.Errorf("you: %+v", e)
		}
	}
	// A reader with no developer sees only bob.
	if doc, body, _ := get("nobody", ""); len(doc.Entries) != 1 || doc.Entries[0].Key != "bob" || doc.Private.Developers != 2 ||
		strings.Contains(body, "alice") || strings.Contains(body, "carol") {
		t.Errorf("nobody: %s", body)
	}
	// Naming a private developer is refused, in the same words as one who does
	// not exist.
	_, real, code := get("alice", "&with=bob&with=carol")
	_, made, code2 := get("alice", "&with=bob&with=zed")
	if code != http.StatusForbidden || code2 != http.StatusForbidden || real != made {
		t.Errorf("private %d %q, unknown %d %q", code, real, code2, made)
	}
	if _, _, code := get("alice", "&developer=carol"); code != http.StatusForbidden {
		t.Errorf("filter to carol: %d", code)
	}
	// An admin compares anyone.
	if doc, body, _ := get("admin", "&with=alice&with=carol"); len(doc.Entries) != 2 || doc.Entries[1].Calls != 1 || doc.Private != nil {
		t.Errorf("admin: %s", body)
	}
	for _, token := range []string{"", "alice-push"} {
		if _, _, code := get(token, ""); code != http.StatusUnauthorized {
			t.Errorf("token %q: %d", token, code)
		}
	}
	// Sharing takes effect at once.
	if err := f.st.SetSharing("carol", true); err != nil {
		t.Fatal(err)
	}
	if _, _, code := get("alice", "&with=carol"); code != http.StatusOK {
		t.Errorf("carol after sharing: %d", code)
	}
}

func TestBrowserCompareView(t *testing.T) {
	srv, st := newTestServer(t)
	seedCompare(t, st)
	hostile := `<img src=x onerror="window.pwned=1">`
	compareCall(t, st, model.Call{Machine: hostile, Project: "/w/x", Agent: "claude", Model: "m", Day: "2026-11-12", CostUSD: 0.5, Priced: true})
	h := srv.Handler()
	var got struct {
		Linked, FromTable, AfterFilter, AfterRemove []string
		Url, UrlFiltered, UrlRemoved, Hash          string
		RowHeads, Tab, Safe, Focus                  bool
		Rows                                        []string
		ByProject                                   string
	}
	probe(t, h, 1280, "/?range=all&compare=machine&with=lap&with=desk#compare", `
		await sleep(500);
		const names = () => [...doc.querySelectorAll('#compare-table .compare-name')].map(e => e.textContent);
		const out = { Linked: names() };
		out.Tab = doc.getElementById('tab-compare').getAttribute('aria-selected') === 'true';
		out.Rows = [...doc.querySelectorAll('#compare-table tbody:nth-of-type(1) tr')].map(r => r.cells[0].textContent);
		out.RowHeads = [...doc.querySelectorAll('#compare-table tbody tr')].every(r => r.cells[0].tagName === 'TH' && r.cells[0].scope);
		// Tick a third by keyboard-operable checkbox; it stays focused.
		doc.getElementById('compare-picker').open = true;
		const box = [...doc.querySelectorAll('#compare-options input')].find(i => i.value.startsWith('<img'));
		box.focus(); box.click(); await sleep(500);
		out.Focus = doc.activeElement === box && box.checked;
		out.Safe = !win.pwned && !doc.querySelector('#compare-section img');
		out.Url = win.location.search;
		// A filter keeps the comparison.
		doc.querySelector('[data-date-preset="all"]').click(); await sleep(900);
		out.AfterFilter = names(); out.UrlFiltered = win.location.search; out.Hash = win.location.hash;
		doc.querySelector('[data-compare-remove="desk"]').click(); await sleep(500);
		out.AfterRemove = names(); out.UrlRemoved = win.location.search;
		// The Projects table leads here with its own dimension.
		win.dashdSetView('breakdown');
		doc.querySelector('[data-breakdown-panel="projects"] [data-compare-by]').click(); await sleep(500);
		out.FromTable = names(); out.ByProject = doc.getElementById('compare-by').value;
		return out;`, &got)
	if !slices.Equal(got.Linked, []string{"lap", "desk"}) || !got.Tab || !got.RowHeads || len(got.Rows) < 8 || !got.Focus || !got.Safe {
		t.Errorf("linked: %+v", got)
	}
	if !strings.Contains(got.Url, "with=lap&with=desk&with=%3Cimg") || !slices.Equal(got.AfterFilter, []string{"lap", "desk", hostile}) ||
		!strings.Contains(got.UrlFiltered, "with=desk") || got.Hash != "#compare" {
		t.Errorf("after a filter: %+v", got)
	}
	if !slices.Equal(got.AfterRemove, []string{"lap", hostile}) || strings.Contains(got.UrlRemoved, "with=desk") {
		t.Errorf("after a removal: %+v", got)
	}
	if got.ByProject != "project" || len(got.FromTable) != 2 || got.FromTable[0] != "a" {
		t.Errorf("from the Projects table: %+v", got)
	}

	// On a phone the page itself never scrolls sideways; the table does.
	var overflow int
	probe(t, h, 390, "/?range=all&compare=machine&with=lap&with=desk&with=ci#compare", `
		await sleep(500);
		return doc.documentElement.scrollWidth - win.innerWidth;`, &overflow)
	if overflow > 0 {
		t.Errorf("phone: the page scrolls %dpx sideways", overflow)
	}
	// Two, the usual comparison, fit without scrolling at all.
	probe(t, h, 390, "/?range=all&compare=machine&with=lap&with=desk#compare", `
		await sleep(500);
		const s = doc.getElementById('compare-section');
		return s.scrollWidth - s.clientWidth;`, &overflow)
	if overflow > 0 {
		t.Errorf("phone: two columns overflow the card by %dpx", overflow)
	}
}

// A link to a private developer falls back to those the reader may see, rather
// than an error with nothing on screen to undo.
func TestBrowserComparePrivateLink(t *testing.T) {
	f := newTeamFixture(t)
	for _, p := range []struct{ token, uid string }{{"alice-push", "sa"}, {"bob-push", "sb"}, {"carol-push", "sc"}} {
		if rec := f.push(t, p.token, "box-"+p.uid, p.uid, "/w/"+p.uid, ""); rec.Code != http.StatusOK {
			t.Fatalf("push %s: %d", p.token, rec.Code)
		}
	}
	asAlice := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Header.Set("Authorization", "Bearer "+f.tokens["alice"])
		f.h.ServeHTTP(w, r)
	})
	var got struct {
		Names     []string
		Note, Url string
	}
	probe(t, asAlice, 1280, "/?range=all&compare=developer&with=carol&with=bob#compare", `
		await sleep(900);
		return { Names: [...doc.querySelectorAll('#compare-table .compare-name')].map(e => e.textContent).sort(),
		  Note: doc.getElementById('compare-note').textContent, Url: win.location.search };`, &got)
	if !slices.Equal(got.Names, []string{"alice", "bob"}) || !strings.Contains(got.Note, "private usage") || strings.Contains(got.Url, "carol") {
		t.Errorf("%+v", got)
	}
}

func TestBrowserCompareWithOneMachineOrNone(t *testing.T) {
	srv, st := newTestServer(t)
	js := `await sleep(500);
		return doc.getElementById('compare-note').textContent + '|' + doc.querySelectorAll('#compare-table thead .compare-name').length;`
	var got string
	probe(t, srv.Handler(), 1280, "/?range=all#compare", js, &got)
	if !strings.HasPrefix(got, "No machine usage") || !strings.HasSuffix(got, "|0") {
		t.Errorf("no machine: %q", got)
	}
	compareCall(t, st, model.Call{Machine: "solo", Project: "/w/a", Agent: "claude", Model: "m", Day: "2026-11-10", CostUSD: 1, Priced: true})
	probe(t, srv.Handler(), 1280, "/?range=all#compare", js, &got)
	if !strings.HasPrefix(got, "Only one machine") || !strings.HasSuffix(got, "|1") {
		t.Errorf("one machine: %q", got)
	}
}

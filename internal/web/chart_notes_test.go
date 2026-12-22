package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/tonym128/dashd/internal/store"
)

func addNote(t *testing.T, st *store.Store, day time.Time, text, scope, name string) store.ChartNote {
	t.Helper()
	n, err := st.SaveChartNote(store.ChartNote{Day: day.Format("2006-01-02"), Text: text, Scope: scope, Name: name}, day)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func (f *teamFixture) notes(t *testing.T, token, query string) (chartNotesDoc, string) {
	t.Helper()
	rec := f.do(t, token, http.MethodGet, "/api/notes"+query, "")
	var doc chartNotesDoc
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &doc) != nil {
		t.Fatalf("%s: %d %s", token, rec.Code, rec.Body)
	}
	var texts []string
	for _, n := range doc.Notes {
		texts = append(texts, n.Text)
	}
	return doc, strings.Join(texts, ",")
}

func TestNotesAboutPrivateDevelopersAreHidden(t *testing.T) {
	f := newTeamFixture(t)
	day := f.srv.Generated()
	addNote(t, f.st, day, "all", "", "")
	addNote(t, f.st, day, "a", "developer", "alice")
	addNote(t, f.st, day, "b", "developer", "bob")
	addNote(t, f.st, day, "c", "developer", "carol")
	for token, want := range map[string]string{"admin": "all,a,b,c", "alice": "all,a,b", "nobody": "all,b"} {
		doc, got := f.notes(t, token, "")
		if len(doc.Notes) != len(strings.Split(want, ",")) {
			t.Errorf("%s sees %q, want %q", token, got, want)
		}
		for _, text := range strings.Split(want, ",") {
			if !strings.Contains(","+got+",", ","+text+",") {
				t.Errorf("%s sees %q, want %q", token, got, want)
			}
		}
		if doc.CanEdit != (token == "admin") || (len(doc.Developers) > 0) != (token == "admin") {
			t.Errorf("%s: can_edit %v, developers %v", token, doc.CanEdit, doc.Developers)
		}
		if rec := f.do(t, token, http.MethodGet, "/api/notes", ""); token != "admin" && strings.Contains(rec.Body.String(), "carol") {
			t.Errorf("%s is told of carol: %s", token, rec.Body)
		}
	}
	// Sharing is what decides, at the time of reading.
	if err := f.st.SetSharing("bob", false); err != nil {
		t.Fatal(err)
	}
	if _, got := f.notes(t, "nobody", ""); got != "all" {
		t.Errorf("once bob is private, nobody sees %q", got)
	}
	if rec := f.do(t, "nobody", http.MethodGet, "/api/notes?developer=carol", ""); rec.Code != http.StatusForbidden {
		t.Errorf("filter on a private developer: %d", rec.Code)
	}
	for _, token := range []string{"", "alice-push"} {
		if rec := f.do(t, token, http.MethodGet, "/api/notes", ""); rec.Code != http.StatusUnauthorized {
			t.Errorf("%q reads notes: %d", token, rec.Code)
		}
	}
}

func TestDigestNotes(t *testing.T) {
	f := newTeamFixture(t)
	now := f.srv.Generated()
	addNote(t, f.st, now, "everyone's", "", "")
	addNote(t, f.st, now, "about carol", "developer", "carol")
	addNote(t, f.st, now.AddDate(0, 0, -7), "before the period", "", "")
	digest := func(flt store.Filter) string {
		md, err := BuildDigest(context.Background(), f.st, DigestOptions{Days: 7, Now: now, Filter: flt})
		if err != nil {
			t.Fatal(err)
		}
		return md
	}
	md := digest(store.Filter{})
	if !strings.Contains(md, "everyone's") || strings.Contains(md, "carol") || strings.Contains(md, "before the period") {
		t.Errorf("digest:\n%s", md)
	}
	if md := digest(store.Filter{Developers: []string{"carol"}}); !strings.Contains(md, "about carol") {
		t.Errorf("carol's own digest:\n%s", md)
	}
	for i := 0; i < maxDigestNotes; i++ {
		addNote(t, f.st, now, "more", "", "")
	}
	if md := digest(store.Filter{}); !strings.Contains(md, "(1 earlier not shown)") || strings.Count(md, "\n- "+now.Format("2006-01-02")) != maxDigestNotes {
		t.Errorf("crowded digest:\n%s", md)
	}
}

func TestOnlyAdminsChangeNotes(t *testing.T) {
	f := newTeamFixture(t)
	day := f.srv.Generated().Format("2006-01-02")
	create := `{"action":"create","day":"` + day + `","text":"<b>hi</b>"}`
	for _, token := range []string{"", "alice", "nobody", "alice-push"} {
		if rec := f.do(t, token, http.MethodPost, "/api/admin/notes", create); rec.Code != http.StatusUnauthorized {
			t.Errorf("%q created a note: %d", token, rec.Code)
		}
	}
	send := func(edit func(*http.Request)) int {
		req := httptest.NewRequest(http.MethodPost, "/api/admin/notes", strings.NewReader(create))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+f.tokens["admin"])
		edit(req)
		rec := httptest.NewRecorder()
		f.h.ServeHTTP(rec, req)
		return rec.Code
	}
	if c := send(func(r *http.Request) { r.Header.Set("Origin", "https://evil.example") }); c != http.StatusForbidden {
		t.Errorf("cross-site: %d", c)
	}
	if c := send(func(r *http.Request) { r.Header.Set("Content-Type", "text/plain") }); c != http.StatusUnsupportedMediaType {
		t.Errorf("text/plain: %d", c)
	}
	cookie := &http.Cookie{Name: cookieName, Value: issuedCookieValue(f.tokenID["admin"], store.HashToken(f.tokens["admin"]))}
	asCookie := func(r *http.Request) { r.Header.Del("Authorization"); r.AddCookie(cookie) }
	if c := send(asCookie); c != http.StatusForbidden {
		t.Errorf("cookie without X-Dashd-Request: %d", c)
	}
	if notes, _ := f.st.ChartNotes(context.Background()); len(notes) != 0 {
		t.Fatalf("refused requests stored %+v", notes)
	}
	if c := send(func(r *http.Request) { asCookie(r); r.Header.Set("X-Dashd-Request", "1") }); c != http.StatusOK {
		t.Errorf("cookie with the header: %d", c)
	}
	notes, _ := f.st.ChartNotes(context.Background())
	if len(notes) != 1 {
		t.Fatalf("stored %+v", notes)
	}
	id := notes[0].ID
	for _, c := range []struct {
		body string
		want int
	}{
		{`{"action":"update","id":"` + id + `","day":"` + day + `","text":"edited"}`, http.StatusOK},
		{`{"action":"update","id":"note_x","day":"` + day + `","text":"edited"}`, http.StatusNotFound},
		{`{"action":"update","day":"` + day + `","text":"edited"}`, http.StatusBadRequest},
		{`{"action":"create","day":"` + day + `","text":""}`, http.StatusBadRequest},
		{`{"action":"nope"}`, http.StatusBadRequest},
		{`{"action":"delete","id":"` + id + `"}`, http.StatusOK},
		{`{"action":"delete","id":"` + id + `"}`, http.StatusNotFound},
	} {
		if rec := f.do(t, "admin", http.MethodPost, "/api/admin/notes", c.body); rec.Code != c.want {
			t.Errorf("%s: %d %s, want %d", c.body, rec.Code, rec.Body, c.want)
		}
	}
}

// A server with no tokens lets only its own machine write, and shows the form
// only there.
func TestOpenServerNotes(t *testing.T) {
	srv, _ := newTestServer(t)
	for remote, want := range map[string]int{"192.0.2.1:5": http.StatusForbidden, "127.0.0.1:5": http.StatusOK} {
		req := httptest.NewRequest(http.MethodPost, "/api/admin/notes",
			strings.NewReader(`{"action":"create","day":"`+srv.Generated().Format("2006-01-02")+`","text":"x"}`))
		req.Header.Set("Content-Type", "application/json")
		req.RemoteAddr = remote
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		if rec.Code != want {
			t.Errorf("%s: %d, want %d", remote, rec.Code, want)
		}
		req = httptest.NewRequest(http.MethodGet, "/?range=all", nil)
		req.RemoteAddr = remote
		rec = httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		if has := strings.Contains(rec.Body.String(), `id="chart-note-form"`); has != (want == http.StatusOK) {
			t.Errorf("%s: form shown = %v", remote, has)
		}
	}
}

// Every note lands once in each rollup, in the bucket its day belongs to, and
// adding a row for a day without spend pushes no day with spend off the chart.
func TestJSNotesLandInTheirBuckets(t *testing.T) {
	var daily []any
	for d := 1; d <= 20; d++ {
		if d != 18 {
			daily = append(daily, map[string]any{"day": fmt.Sprintf("2026-03-%02d", d), "cost": 1.0, "models": map[string]any{"m": 1.0}})
		}
	}
	data := sentinelPayload()
	data["dailyStats"] = daily
	const body = `async function () {
        const note = (id, day, text) => ({ id, day, text, scope: '', name: '' });
        chartNotes = [
            note('n0', '2026-02-10', 'old'),       // a month with no spend at all
            note('n1', '2026-03-08', 'sunday'),    // the last day of a week
            note('n2', '2026-03-09', 'monday'),    // the first day of the next
            note('n3', '2026-03-18', 'no spend'),
            note('n4', '2026-03-20', '"><img src=x onerror=alert(1)>'),
            note('n5', '2026-03-20', 'second'),
        ];
        const chart = document.getElementById('daily-chart-content');
        const rows = () => {
            const out = {};
            chart.innerHTML.split('<div class="daily-bar">').slice(1).forEach(r => {
                const label = /<span class="date">(?:<a[^>]*>)?([^<]*)/.exec(r)[1];
                const ids = /data-note-ids="([^"]*)"/.exec(r);
                out[label] = ids ? ids[1] : '';
            });
            return out;
        };
        const pick = mode => {
            const btn = { dataset: { dailyRollup: mode } };
            listenersOf('daily-rollup-tabs', 'click').forEach(fn => fn({ target: { closest: () => btn } }));
            return rows();
        };
        noteListeners.forEach(fn => fn());
        const daily = rows();
        const html = chart.innerHTML;
        listenersOf('daily-chart-content', 'click').forEach(fn => fn({ target: { closest: s => s.includes('toggle') ? {} : null } }));
        return { daily, all: rows(), weekly: pick('weekly'), monthly: pick('monthly'), html };
        function listenersOf(id, type) { return document.getElementById(id).__listeners.get(type) || []; }
    }`
	var got struct {
		Daily, All, Weekly, Monthly map[string]string
		HTML                        string
	}
	runDashboardJS(t, jsConfig{Ids: templateIDs(t), Data: data}, body, &got)

	if len(got.Daily) != 15 || got.Daily["2026-03-06"] != "" || got.Daily["2026-03-18"] != "n3" || got.Daily["2026-03-20"] != "n4 n5" {
		t.Errorf("recent days: %v", got.Daily)
	}
	if _, ok := got.Daily["2026-03-06"]; !ok {
		t.Error("the noted day without spend pushed a day with spend off the chart")
	}
	if len(got.All) != 21 || got.All["2026-02-10"] != "n0" {
		t.Errorf("all days: %v", got.All)
	}
	for name, c := range map[string]struct{ got, want map[string]string }{
		"weekly": {got.Weekly, map[string]string{"Wk 2026-02-09": "n0", "Wk 2026-02-23": "", "Wk 2026-03-02": "n1",
			"Wk 2026-03-09": "n2", "Wk 2026-03-16": "n3 n4 n5"}},
		"monthly": {got.Monthly, map[string]string{"2026-02": "n0", "2026-03": "n1 n2 n3 n4 n5"}},
	} {
		if fmt.Sprint(c.got) != fmt.Sprint(c.want) {
			t.Errorf("%s: %v, want %v", name, c.got, c.want)
		}
	}
	if strings.Contains(got.HTML, "<img") || !strings.Contains(got.HTML, "&lt;img") {
		t.Error("a note's text is not escaped in its marker's label")
	}
}

func TestBrowserNotes(t *testing.T) {
	srv, st := newTestServer(t)
	srv.Generated = time.Now
	now := time.Now()
	for d := 0; d < 6; d++ {
		spend(t, st, fmt.Sprint("s", d), "/w/a", now.AddDate(0, 0, -d).Add(-time.Minute), 5)
	}
	const evil = `"><img src=x onerror="window.top.pwned=1">`
	for i := 0; i < 7; i++ {
		addNote(t, st, now, fmt.Sprintf("note %d %s", i, evil), "", "")
	}
	addNote(t, st, now.AddDate(0, 0, -5), strings.Repeat("W", store.MaxChartNoteText), "project", "/w/a")
	h := srv.Handler()
	for _, width := range []int{390, 1440} {
		var got struct {
			Markers, Items, Images, After, Final int
			Label, Tip, Focused, Added, Edited   string
			InView, Below, Escaped, NameHidden   bool
			FormFocus, BackFocus                 string
			Overflow                             int
		}
		probe(t, h, width, "/?view=overview&range=30d", `
			const $ = id => doc.getElementById(id);
			const out = {}, tip = $('chart-note-tip');
			const markers = () => [...doc.querySelectorAll('.note-marker')];
			out.Markers = markers().length;
			out.Items = doc.querySelectorAll('#chart-notes-list li').length;
			out.Label = markers()[1].getAttribute('aria-label');
			markers()[0].focus(); await sleep(50);
			const r = tip.getBoundingClientRect();
			out.InView = !tip.hidden && r.left >= 0 && r.right <= win.innerWidth && r.top >= 0 && r.bottom <= win.innerHeight;
			markers()[1].focus(); await sleep(50);
			out.Tip = tip.textContent;
			doc.dispatchEvent(new win.KeyboardEvent('keydown', { key: 'Escape', bubbles: true }));
			out.Escaped = tip.hidden;
			markers()[1].click();
			out.Focused = doc.activeElement.tagName;
			out.Below = $('chart-notes-details').open;
			out.Images = doc.querySelectorAll('.section img').length;
			out.Overflow = doc.documentElement.scrollWidth - win.innerWidth;
			$('chart-note-add').click();
			out.FormFocus = doc.activeElement.id;
			out.NameHidden = $('chart-note-name-field').offsetParent === null;
			$('chart-note-text').value = 'added here';
			$('chart-note-form').requestSubmit(); await sleep(600);
			out.BackFocus = doc.activeElement.id;
			out.Added = $('chart-notes-list').querySelector('.note-text').textContent;
			out.After = doc.querySelectorAll('#chart-notes-list li').length;
			doc.querySelector('[data-edit-note]').click();
			$('chart-note-text').value = 'edited here';
			$('chart-note-form').requestSubmit(); await sleep(600);
			out.Edited = $('chart-notes-list').querySelector('.note-text').textContent;
			win.confirm = () => true;
			doc.querySelector('[data-delete-note]').click(); await sleep(600);
			out.Final = doc.querySelectorAll('#chart-notes-list li').length;
			return out;`, &got)
		if got.Markers != 2 || got.Items != 8 || got.Images != 0 || got.Overflow > 0 {
			t.Errorf("%d: %+v", width, got)
		}
		if !strings.HasPrefix(got.Label, "7 notes on ") || strings.Count(got.Tip, "\n") != 5 || !strings.Contains(got.Tip, "and 2 more") {
			t.Errorf("%d: label %q, tip %q", width, got.Label, got.Tip)
		}
		if !got.InView || !got.Escaped || got.Focused != "LI" || !got.Below {
			t.Errorf("%d: bubble or keyboard: %+v", width, got)
		}
		if got.FormFocus != "chart-note-text" || !got.NameHidden || got.BackFocus != "chart-note-add" || got.Added != "added here" ||
			got.After != 9 || got.Edited != "edited here" || got.Final != 8 {
			t.Errorf("%d: editing: %+v", width, got)
		}
	}
}

package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tonym128/dashd/internal/budget"
	"github.com/tonym128/dashd/internal/store"
)

const localClient = "127.0.0.1:1"

func budgetsDocOf(t *testing.T, srv *Server) adminBudgetsDoc {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/admin/budgets", nil)
	req.RemoteAddr = localClient
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	var doc adminBudgetsDoc
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &doc) != nil {
		t.Fatalf("budgets: %d %s", rec.Code, rec.Body)
	}
	return doc
}

func TestSoftBudgetsAreSetInTheDashboardUnlessAFlagIs(t *testing.T) {
	srv, st := newTestServer(t)
	srv.Generated = time.Now
	spend(t, st, "a", "/w/a", time.Now(), 30)
	set := func(body string) int {
		return adminPost(srv, "/api/admin/budgets", body, localClient).Code
	}
	if code := set(`{"action":"soft","period":"day","limit_usd":20,"was_usd":0}`); code != 200 {
		t.Fatalf("set: %d", code)
	}
	doc := budgetsDocOf(t, srv)
	if d := doc.Soft[0]; d.LimitUSD != 20 || d.SpentUSD != 30 || d.Flag != "" {
		t.Errorf("%+v", d)
	}
	// It is what the insights go by.
	if body := get(t, srv, "/?range=all").Body.String(); !strings.Contains(body, "$20.00 daily budget") {
		t.Error("the page does not flag the stored budget")
	}
	// Based on an amount that is no longer the one saved.
	if code := set(`{"action":"soft","period":"day","limit_usd":99,"was_usd":0}`); code != http.StatusConflict {
		t.Errorf("stale change: %d", code)
	}
	for _, body := range []string{`{"action":"soft","period":"week","limit_usd":1,"was_usd":0}`,
		`{"action":"soft","period":"day","limit_usd":-1,"was_usd":20}`, `{"action":"soft","period":"day","limit_usd":1}`, `{"action":"x"}`} {
		if code := set(body); code != http.StatusBadRequest {
			t.Errorf("%s: %d", body, code)
		}
	}
	// A flag wins, is named, and cannot be edited away here.
	srv.DailyBudget = 500
	if d := budgetsDocOf(t, srv).Soft[0]; d.LimitUSD != 500 || d.StoredUSD != 20 || d.Flag != "-daily-budget" {
		t.Errorf("with a flag: %+v", d)
	}
	if code := set(`{"action":"soft","period":"day","limit_usd":0,"was_usd":20}`); code != http.StatusConflict {
		t.Errorf("change under a flag: %d", code)
	}
	srv.DailyBudget = 0
	if code := set(`{"action":"soft","period":"day","limit_usd":0,"was_usd":20}`); code != 200 {
		t.Errorf("remove: %d", code)
	}
	if d := budgetsDocOf(t, srv).Soft[0]; d.LimitUSD != 0 {
		t.Errorf("after remove: %+v", d)
	}
}

func TestNotifierUsesTheDashboardsBudget(t *testing.T) {
	_, st := newTestServer(t)
	now := time.Now()
	spend(t, st, "a", "/w/a", now, 30)
	var posts int
	hook := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { posts++ }))
	defer hook.Close()
	pass := func() int {
		posts = 0
		if err := NotifyOnce(context.Background(), st, NotifierConfig{WebhookURL: hook.URL, Now: func() time.Time { return now }}); err != nil {
			t.Fatal(err)
		}
		return posts
	}
	if n := pass(); n != 0 {
		t.Fatalf("%d alerts without a budget", n)
	}
	if ok, err := st.SetSoftBudget(store.SoftDay, 0, 10); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if a, b := pass(), pass(); a != 1 || b != 0 {
		t.Errorf("alerts %d then %d, want 1 then 0", a, b)
	}
	// A new amount that is also over is news.
	if ok, _ := st.SetSoftBudget(store.SoftDay, 10, 20); !ok {
		t.Fatal("not changed")
	}
	if n := pass(); n != 1 {
		t.Errorf("%d alerts after the budget changed", n)
	}
}

func TestProxyBudgetsAreEditedInTheirFile(t *testing.T) {
	srv, st := newTestServer(t)
	srv.Generated = time.Now
	spend(t, st, "a", "/w/a", time.Now(), 30)
	post := func(body string) *httptest.ResponseRecorder {
		return adminPost(srv, "/api/admin/budgets", body, localClient)
	}
	const add = `{"action":"save","original":"","revision":"none","budget":{"name":"cap","period":"day","scope":"all","limit_usd":20,"action":"block"}}`
	if p := budgetsDocOf(t, srv).Proxy; p.Configured {
		t.Errorf("no file, but %+v", p)
	}
	if rec := post(add); rec.Code != http.StatusConflict {
		t.Errorf("save without a file: %d", rec.Code)
	}
	path := filepath.Join(t.TempDir(), "budgets.json")
	srv.BudgetsFile = path
	if rec := post(add); rec.Code != 200 {
		t.Fatalf("add: %d %s", rec.Code, rec.Body)
	}
	if cfg, err := budget.Load(path); err != nil || len(cfg.Budgets) != 1 {
		t.Fatalf("the proxy reads %+v %v", cfg, err)
	}
	p := budgetsDocOf(t, srv).Proxy
	if len(p.Budgets) != 1 || p.Budgets[0].SpentUSD != 30 || p.Budgets[0].Percent != 150 || p.Budgets[0].Soft != 80 || p.Path != path {
		t.Fatalf("%+v", p)
	}
	save := func(rev, original, b string) *httptest.ResponseRecorder {
		return post(`{"action":"save","original":"` + original + `","revision":"` + rev + `","budget":` + b + `}`)
	}
	const good = `{"name":"cap2","period":"day","scope":"all","limit_usd":40,"action":"alert"}`
	for _, tc := range []struct {
		name string
		rec  *httptest.ResponseRecorder
		want int
	}{
		{"stale", save("none", "cap", good), http.StatusConflict},
		{"engine validation", save(p.Revision, "cap", `{"name":"cap","period":"day","scope":"all","limit_usd":40,"action":"throttle"}`), http.StatusBadRequest},
		{"misspelt field", save(p.Revision, "cap", `{"name":"cap","period":"day","scope":"all","limit":40,"action":"alert"}`), http.StatusBadRequest},
		{"no budget", save(p.Revision, "cap", `null`), http.StatusBadRequest},
		{"missing", save(p.Revision, "nope", good), http.StatusNotFound},
	} {
		if tc.rec.Code != tc.want {
			t.Errorf("%s: %d %s, want %d", tc.name, tc.rec.Code, tc.rec.Body, tc.want)
		}
	}
	if now := budgetsDocOf(t, srv).Proxy; now.Revision != p.Revision {
		t.Error("a refused change wrote the file")
	}
	if rec := save(p.Revision, "cap", good); rec.Code != 200 {
		t.Errorf("edit: %d %s", rec.Code, rec.Body)
	}
	p = budgetsDocOf(t, srv).Proxy
	if rec := post(`{"action":"delete","original":"cap2","revision":"` + p.Revision + `"}`); rec.Code != 200 {
		t.Errorf("delete: %d %s", rec.Code, rec.Body)
	}
	if cfg, err := budget.Load(path); err != nil || len(cfg.Budgets) != 0 {
		t.Errorf("after delete %+v %v", cfg, err)
	}
	// A file the proxy would refuse is reported, and never rewritten.
	const broken = `{"budgets":[{"name":"x"}]}`
	if err := os.WriteFile(path, []byte(broken), 0o600); err != nil {
		t.Fatal(err)
	}
	p = budgetsDocOf(t, srv).Proxy
	if p.Error == "" {
		t.Error("a broken file is not reported")
	}
	if rec := save(p.Revision, "", good); rec.Code != http.StatusConflict {
		t.Errorf("edit a broken file: %d", rec.Code)
	}
	if raw, _ := os.ReadFile(path); string(raw) != broken {
		t.Errorf("rewritten: %s", raw)
	}
}

func TestBudgetsAreForAdminsOnly(t *testing.T) {
	f := newTeamFixture(t)
	f.srv.BudgetsFile = filepath.Join(t.TempDir(), "budgets.json")
	const body = `{"action":"soft","period":"day","limit_usd":20,"was_usd":0}`
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		if rec := f.do(t, "alice", method, "/api/admin/budgets", body); rec.Code < 400 {
			t.Errorf("%s as a reader: %d", method, rec.Code)
		}
		if rec := f.do(t, "admin", method, "/api/admin/budgets", body); rec.Code != http.StatusOK {
			t.Errorf("%s as an admin: %d %s", method, rec.Code, rec.Body)
		}
	}
	srv, st := newTestServer(t)
	req := httptest.NewRequest(http.MethodGet, "/api/admin/budgets", nil)
	req.RemoteAddr = "203.0.113.9:1"
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden || adminPost(srv, "/api/admin/budgets", body, "203.0.113.9:1").Code != http.StatusForbidden {
		t.Error("an open server showed or changed budgets for another machine")
	}
	req = httptest.NewRequest(http.MethodPost, "/api/admin/budgets", strings.NewReader(body))
	req.RemoteAddr = localClient
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "https://evil.example")
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Errorf("cross-site change: %d", rec.Code)
	}
	if v, _ := st.SoftBudget(store.SoftDay); v != 0 {
		t.Errorf("a refused change was saved: %v", v)
	}
}

// TestBrowserBudgetForms drives the real page: add, edit, a refused change and
// delete, at a phone's width.
func TestBrowserBudgetForms(t *testing.T) {
	srv, st := newTestServer(t)
	srv.Generated = time.Now
	spend(t, st, "a", "/w/a", time.Now(), 30)
	path := filepath.Join(t.TempDir(), "budgets.json")
	srv.BudgetsFile = path
	var got struct {
		Throttle, Match []bool
		Refused         string
		Kept            string
		Row             string
		Editing         []string
		Rate            string
		Soft, Injected  string
		Unlabelled      []string
		Wide            []string
		Left            int
	}
	probe(t, srv.Handler(), 390, "/?view=admin", `
		const $ = id => doc.getElementById(id);
		const shown = e => e.offsetParent !== null;
		const pick = (id, v) => { $(id).value = v; $(id).dispatchEvent(new win.Event('change')); };
		const press = async e => { e.click(); await sleep(400); };
		win.confirm = () => true;
		const out = { Throttle: [], Match: [] };
		await sleep(400);
		out.Throttle.push(shown($('proxy-budget-throttle'))); out.Match.push(shown($('proxy-budget-match-field')));
		pick('proxy-budget-action', 'throttle'); pick('proxy-budget-scope', 'agent');
		out.Throttle.push(shown($('proxy-budget-throttle'))); out.Match.push(shown($('proxy-budget-match-field')));
		$('proxy-budget-name').value = '<img src=x onerror=1>"cap';
		$('proxy-budget-limit').value = '20';
		$('proxy-budget-match').value = 'claude';
		await press($('proxy-budget-submit'));
		out.Refused = $('proxy-budget-error').textContent; out.Kept = $('proxy-budget-limit').value;
		$('proxy-budget-delay').value = '1.5'; $('proxy-budget-rate').value = '6';
		await press($('proxy-budget-submit'));
		out.Row = $('proxy-budgets-tbody').textContent.replace(/\s+/g, ' ');
		out.Injected = String($('proxy-budgets-tbody').querySelectorAll('img').length);
		await press(doc.querySelector('[data-edit-budget]'));
		out.Editing = [$('proxy-budget-delay').value, $('proxy-budget-submit').textContent, doc.activeElement.id];
		$('proxy-budget-rate').value = '9';
		await press($('proxy-budget-submit'));
		out.Rate = $('proxy-budgets-tbody').textContent;
		$('soft-day-limit').value = '12';
		await press(doc.querySelector('#soft-day-form button[type=submit]'));
		out.Soft = $('soft-day-use').textContent;
		const sections = [$('soft-budgets-section'), $('proxy-budgets-section')];
		out.Unlabelled = sections.flatMap(s => [...s.querySelectorAll('input, select')]).filter(e => !e.labels.length).map(e => e.id);
		out.Wide = sections.flatMap(s => [...s.querySelectorAll('form input, form select, form fieldset, .admin-card')])
		  .filter(e => shown(e) && e.getBoundingClientRect().right > doc.documentElement.clientWidth).map(e => e.id || e.className);
		await press(doc.querySelector('[data-delete-budget]'));
		out.Left = doc.querySelectorAll('[data-delete-budget]').length;
		return out;`, &got)
	if len(got.Throttle) != 2 || got.Throttle[0] || !got.Throttle[1] || got.Match[0] || !got.Match[1] {
		t.Errorf("conditional fields: throttle %v match %v", got.Throttle, got.Match)
	}
	if !strings.Contains(got.Refused, "a throttle needs") || got.Kept != "20" {
		t.Errorf("refusal %q kept %q", got.Refused, got.Kept)
	}
	if !strings.Contains(got.Row, `<img src=x onerror=1>"cap`) || !strings.Contains(got.Row, "wait 1.5s, 6 a minute") || got.Injected != "0" {
		t.Errorf("row %q (%s images)", got.Row, got.Injected)
	}
	if strings.Join(got.Editing, "|") != "1.5|Save changes|proxy-budget-title" || !strings.Contains(got.Rate, "9 a minute") {
		t.Errorf("editing %q then %q", got.Editing, got.Rate)
	}
	if !strings.Contains(got.Soft, "250%") {
		t.Errorf("soft budget %q", got.Soft)
	}
	if len(got.Unlabelled)+len(got.Wide)+got.Left != 0 {
		t.Errorf("unlabelled %v, too wide %v, left after delete %d", got.Unlabelled, got.Wide, got.Left)
	}
	if cfg, err := budget.Load(path); err != nil || len(cfg.Budgets) != 0 {
		t.Errorf("file %+v %v", cfg, err)
	}
}

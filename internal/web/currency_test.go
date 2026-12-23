package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/tonym128/dashd/internal/model"
	"github.com/tonym128/dashd/internal/money"
)

// showIn sets the display currency for one test. It is one setting for the
// whole process, so tests that use it cannot run in parallel.
func showIn(t *testing.T, code string, rate float64) {
	t.Helper()
	c, err := money.Parse(code, rate)
	if err != nil {
		t.Fatal(err)
	}
	money.SetDisplay(c)
	t.Cleanup(func() { money.SetDisplay(money.USD) })
}

func TestDisplayCurrencyChangesOnlyWhatIsShown(t *testing.T) {
	srv, st := newTestServer(t)
	// Midday, so that "today" holds the call whenever the test runs.
	noon := time.Date(2026, 12, 16, 12, 0, 0, 0, time.Local)
	srv.Generated = func() time.Time { return noon }
	ts := noon.Add(-time.Hour)
	if err := st.ReplaceSession(model.SessionWrite{
		Session: model.Session{UID: "s", Agent: "claude", Project: "/w", Machine: "box", Title: "t"},
		Calls: []model.Call{{CallKey: "1", SessionUID: "s", Agent: "claude", Model: "m", Time: ts, Day: ts.Format("2006-01-02"),
			InputTokens: 10, TotalTokens: 10, CostUSD: 2469, Priced: true}},
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.RecomputeSession("s"); err != nil {
		t.Fatal(err)
	}
	h := srv.Handler()
	get := func(path string) string {
		t.Helper()
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", path, rec.Code, rec.Body.String())
		}
		return rec.Body.String()
	}
	if page := get("/"); strings.Contains(page, "data-currency") {
		t.Error("a US dollar page names a currency")
	}
	if doc := get("/api/line"); strings.Contains(doc, `"currency"`) {
		t.Errorf("a US dollar line names a currency: %s", doc)
	}
	data := []string{"/api/sessions", "/api/leaderboard", "/api/export?kind=sessions", "/metrics"}
	before := map[string]string{}
	for _, path := range data {
		before[path] = get(path)
	}
	showIn(t, "AUD", 2)
	for _, path := range []string{"/", "/limits"} {
		if page := get(path); !strings.Contains(page, `<html lang="en" data-currency="A$" data-currency-rate="2">`) {
			t.Errorf("%s does not tell its scripts the currency:\n%.300s", path, page)
		}
	}
	if doc := get("/api/line?fields=today"); !strings.Contains(doc, `"currency":{"code":"AUD","symbol":"A$","rate":2}`) ||
		!strings.Contains(doc, `"today_usd":2469`) || !strings.Contains(doc, `A$4938`) {
		t.Errorf("line = %s", doc)
	}
	for _, path := range data {
		if got := get(path); got != before[path] {
			t.Errorf("%s changed with the display currency", path)
		}
	}
	showIn(t, "JPY", 150)
	if page := get("/"); !strings.Contains(page, `data-currency-cents="none"`) {
		t.Error("the page does not say the yen has no cents")
	}
}

// Every amount on every view is in the display currency, and long counts carry
// separators, in the tooltips too.
func TestBrowserDisplayCurrency(t *testing.T) {
	showIn(t, "AUD", 2)
	h := browserServer(t)
	var got struct {
		Dollars, Bare []string
		Amounts       int
	}
	probe(t, h, 1440, "/?view=all", `
		await new Promise(r => setTimeout(r, 1500));
		const out = { Dollars: [], Bare: [], Amounts: 0 };
		const look = (text, where) => {
		  out.Amounts += (text.match(/A\$[\d,.]+/g) || []).length;
		  if (/(^|[^A])\$\s?\d/.test(text)) out.Dollars.push(where + ': ' + text.trim().slice(0, 120));
		  if (/(^|[^\w.,:\-\/#])\d{5,}($|[^\w.\-])/.test(text)) out.Bare.push(where + ': ' + text.trim().slice(0, 120));
		};
		const walk = doc.createTreeWalker(doc.body, 4);
		for (let n = walk.nextNode(); n; n = walk.nextNode()) {
		  if (n.parentElement.closest('script, style')) continue;
		  // What a provider grants is in US dollars whatever the page shows.
		  if (n.data.includes('of API credits')) continue;
		  look(n.data, n.parentElement.tagName + '.' + n.parentElement.className);
		}
		for (const e of doc.querySelectorAll('[title], [aria-label]')) {
		  look(e.getAttribute('title') || '', 'title');
		  look(e.getAttribute('aria-label') || '', 'aria-label');
		}
		return out;`, &got)
	if len(got.Dollars) > 0 {
		t.Errorf("amounts still in US dollars:\n%s", strings.Join(got.Dollars, "\n"))
	}
	if len(got.Bare) > 0 {
		t.Errorf("counts without separators:\n%s", strings.Join(got.Bare, "\n"))
	}
	if got.Amounts < 50 {
		t.Errorf("only %d amounts found, so the check above proves little", got.Amounts)
	}
}

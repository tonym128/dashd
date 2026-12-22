package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/tonym128/dashd/internal/plans"
	"github.com/tonym128/dashd/internal/store"
)

func TestPlanAdviceAPI(t *testing.T) {
	srv, st := newTestServer(t)
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.Local)
	srv.Generated = func() time.Time { return now }
	for m := time.September; m <= time.December; m++ {
		spend(t, st, "s"+m.String(), "/w/a", time.Date(2026, m, 1, 9, 0, 0, 0, time.Local), 150)
	}
	if err := st.SetPlan(store.Plan{Name: "Claude Max", Agent: "claude", Monthly: 100}); err != nil {
		t.Fatal(err)
	}
	ask := func(query string) (plans.Advice, int) {
		t.Helper()
		rec := get(t, srv, "/api/plan-advice"+query)
		var adv plans.Advice
		if rec.Code == http.StatusOK {
			if err := json.Unmarshal(rec.Body.Bytes(), &adv); err != nil {
				t.Fatal(err)
			}
		}
		return adv, rec.Code
	}
	adv, code := ask("")
	if code != 200 || len(adv.Subscriptions) != 1 || adv.Subscriptions[0].PayPerTokenUSD != 450 || adv.Subscriptions[0].Verdict.Cheapest != "claude-max" {
		t.Fatalf("%d %+v", code, adv)
	}
	// A date filter does not change which months are compared.
	if adv, _ = ask("?range=7d&months=2"); adv.Subscriptions[0].PayPerTokenUSD != 300 {
		t.Errorf("%+v", adv.Subscriptions[0])
	}
	if adv, _ = ask("?project=/w/a"); adv.Subscriptions[0].Verdict.Status != plans.StatusFiltered {
		t.Errorf("%+v", adv.Subscriptions[0].Verdict)
	}
	for _, q := range []string{"?months=0", "?months=13", "?months=x", "?date_from=nonsense"} {
		if _, code := ask(q); code != http.StatusBadRequest {
			t.Errorf("%s = %d", q, code)
		}
	}
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/plan-advice", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST = %d", rec.Code)
	}
}

// Everything the server sends is escaped, and a source that is not a web
// address does not become a link.
func TestPlanAdviceIsEscaped(t *testing.T) {
	const evil = `<img src=x onerror=alert(1)>"`
	doc, err := json.Marshal(plans.Advice{Notes: []string{evil}, Subscriptions: []plans.Subscription{{Name: evil, Agents: []string{evil},
		CompleteMonths: 1, UnpricedCalls: 1, Months: []plans.Month{{Month: "2026-11", Partial: evil}}, Notes: []string{evil},
		Options: []plans.Option{{ID: plans.PayPerToken, Name: "Pay per token", TotalUSD: 10, Fit: plans.FitNone},
			{ID: "x", Name: evil, Fit: evil, FitReason: evil, Note: evil, Source: "javascript:alert(1)", Checked: evil, PriceFrom: evil}},
		Verdict: plans.Verdict{Headline: evil, Detail: evil}}}})
	if err != nil {
		t.Fatal(err)
	}
	var html string
	runDashboardJS(t, jsConfig{}, `async () => planAdviceHtml(`+string(doc)+`)`, &html)
	if strings.Contains(html, "<img") || strings.Contains(html, "javascript:") || strings.Contains(html, `)>"`) {
		t.Errorf("unescaped: %s", html)
	}
	if !strings.Contains(html, "at least $10.00") {
		t.Errorf("a total missing unpriced calls is shown as exact: %s", html)
	}
}

func TestBrowserPlanAdvisor(t *testing.T) {
	srv, st := newTestServer(t)
	srv.Generated = time.Now
	now := time.Now()
	first := time.Date(now.Year(), now.Month(), 1, 9, 0, 0, 0, time.Local)
	for i := 1; i <= 4; i++ {
		spend(t, st, "s"+first.AddDate(0, -i, 0).String(), "/w/a", first.AddDate(0, -i, 0), 30)
	}
	var got struct {
		Three, One, Verdict, Link string
		Error                     string
	}
	probe(t, srv.Handler(), 1280, "/?range=7d#planning", `
		await sleep(600);
		const body = doc.getElementById('plan-advice-body');
		const total = () => [...body.querySelectorAll('tbody tr')].find(r => r.cells[0].textContent.startsWith('Pay per token')).cells[2].textContent;
		const out = { Three: total(), Verdict: body.querySelector('.plan-verdict').textContent, Link: body.querySelector('td a').href };
		const months = doc.getElementById('plan-advice-months');
		months.value = '1'; months.dispatchEvent(new win.Event('change')); await sleep(600);
		out.One = total();
		return out;`, &got)
	if got.Three != "$90.00" || got.One != "$30.00" || got.Verdict == "" || !strings.HasPrefix(got.Link, "https://") {
		t.Errorf("%+v", got)
	}
}

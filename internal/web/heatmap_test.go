package web

import (
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"testing"
	"time"
)

func getHeatmap(t *testing.T, srv *Server, query string) heatmapDoc {
	t.Helper()
	rec := get(t, srv, "/api/heatmap?"+query)
	if rec.Code != http.StatusOK {
		t.Fatalf("/api/heatmap?%s: %d %s", query, rec.Code, rec.Body)
	}
	var doc heatmapDoc
	if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	return doc
}

func TestHeatmapAPI(t *testing.T) {
	srv, st := newTestServer(t)
	now := srv.Generated().Local()
	// Two of this weekday are in range; only one of them has the $6 call.
	spend(t, st, "a", "/w/a", now.AddDate(0, 0, -7), 6)
	spend(t, st, "b", "/w/b", now.Add(-2*time.Hour), 1)

	doc := getHeatmap(t, srv, "range=all")
	if len(doc.Weekdays) != 7 || doc.Weekdays[0].Weekday != "Monday" || doc.Weekdays[6].Weekday != "Sunday" {
		t.Fatalf("weekdays = %+v, want seven from Monday", doc.Weekdays)
	}
	var cost float64
	for _, d := range doc.Weekdays {
		if len(d.Hours) != 24 {
			t.Fatalf("%s has %d hours", d.Weekday, len(d.Hours))
		}
		for _, h := range d.Hours {
			cost += h.Total.Cost
			if (h.Average == nil) != (h.Occurrences == 0) {
				t.Errorf("%s %d: average %v over %d occurrences", d.Weekday, h.Hour, h.Average, h.Occurrences)
			}
		}
	}
	if cost != 7 {
		t.Errorf("the grid adds up to $%v, want $7", cost)
	}
	c := doc.Weekdays[(int(now.Weekday())+6)%7].Hours[now.Hour()]
	if c.Total.Cost != 6 || c.Occurrences != 2 || c.ActiveDays != 1 || c.Average == nil || c.Average.Cost != 3 {
		t.Errorf("the busy hour = %+v, want $6 over two occurrences, one of them active", c)
	}
	only := getHeatmap(t, srv, "range=all&project=/w/b")
	cost = 0
	for _, d := range only.Weekdays {
		cost += d.Total.Cost
	}
	if cost != 1 {
		t.Errorf("filtered to one project the grid holds $%v, want $1", cost)
	}

	if rec := get(t, srv, "/api/heatmap?date_from=soon"); rec.Code != http.StatusBadRequest {
		t.Errorf("a bad date answers %d, want 400", rec.Code)
	}
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/heatmap", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST answers %d, want 405", rec.Code)
	}
}

// The heatmap says when somebody works, so a private developer's is theirs.
func TestHeatmapKeepsPrivateDevelopersPrivate(t *testing.T) {
	f := newTeamFixture(t)
	for _, who := range []string{"alice", "bob", "carol"} {
		if rec := f.push(t, who+"-push", who+"-box", who+"-s", "/w/"+who, ""); rec.Code != http.StatusOK {
			t.Fatalf("%s push: %d", who, rec.Code)
		}
	}
	for _, tc := range []struct {
		token, developer string
		want             int
	}{
		{"alice", "carol", http.StatusForbidden},
		{"nobody", "alice", http.StatusForbidden},
		{"alice", "alice", http.StatusOK},
		{"alice", "bob", http.StatusOK},
		{"admin", "carol", http.StatusOK},
		{"", "bob", http.StatusUnauthorized},
	} {
		if rec := f.do(t, tc.token, http.MethodGet, "/api/heatmap?range=all&developer="+tc.developer, ""); rec.Code != tc.want {
			t.Errorf("%q reading %s's heatmap: %d, want %d", tc.token, tc.developer, rec.Code, tc.want)
		}
	}
	if rec := f.do(t, "alice-push", http.MethodGet, "/api/heatmap", ""); rec.Code == http.StatusOK {
		t.Error("an ingest token read the heatmap")
	}
}

// luminance is a #rrggbb colour's relative luminance, as WCAG defines it.
func luminance(t *testing.T, hex string) float64 {
	t.Helper()
	n, err := strconv.ParseUint(hex[1:], 16, 32)
	if err != nil {
		t.Fatal(err)
	}
	ch := func(shift uint) float64 {
		v := float64(n>>shift&255) / 255
		if v <= 0.04045 {
			return v / 12.92
		}
		return math.Pow((v+0.055)/1.055, 2.4)
	}
	return 0.2126*ch(16) + 0.7152*ch(8) + 0.0722*ch(0)
}

// Every step of the scale carries readable figures, and the steps run one way,
// away from the page, in both themes.
func TestHeatmapScaleIsReadable(t *testing.T) {
	css := readAsset(t, assets, "assets/dashboard.css")
	steps := regexp.MustCompile(`--heat-(\d): (#[0-9a-f]{6}); --heat-ink-\d: (#[0-9a-f]{6});`).FindAllStringSubmatch(css, -1)
	if len(steps) != 10 {
		t.Fatalf("found %d steps, want five for each theme", len(steps))
	}
	for i, s := range steps {
		bg, ink := luminance(t, s[2]), luminance(t, s[3])
		if ratio := (max(bg, ink) + 0.05) / (min(bg, ink) + 0.05); ratio < 4.5 {
			t.Errorf("step %s: %s on %s is %.2f:1, want 4.5:1", s[1], s[3], s[2], ratio)
		}
		if i%5 == 0 {
			continue
		}
		if before := luminance(t, steps[i-1][2]); (i < 5) != (bg > before) {
			t.Errorf("step %s (%s) does not follow %s", s[1], s[2], steps[i-1][2])
		}
	}
}

func TestHeatmapCellsSayWhatTheyMean(t *testing.T) {
	var got []string
	runDashboardJS(t, jsConfig{Ids: templateIDs(t)}, `async () => {
		const fig = (c, n, k) => ({ cost_usd: c, calls: n, total_tokens: k });
		return [
			heatLabel('Monday 09:00–10:00', 'Monday', 0, { total: fig(0, 0, 0), average: null }),
			heatLabel('Monday 09:00–10:00', 'Monday', 1, { total: fig(0, 0, 0), average: fig(0, 0, 0) }),
			heatLabel('Monday 09:00–10:00', 'Monday', 4, { total: fig(6, 2, 4000), average: fig(1.5, 0.5, 1000) }),
			heatMoney(0.004), heatMoney(0), heatMoney(9.999), heatMoney(999.7), heatMoney(12345), heatMoney(999999),
			heatCount(0.01), heatCount(2), heatCount(9.97), heatCount(1234), heatCount(645.3e6),
		];
	}`, &got)
	want := []string{
		"Monday 09:00–10:00: not in this range",
		"Monday 09:00–10:00: no calls on 1 Monday",
		"Monday 09:00–10:00: $6.00, 2 calls, 4k tokens in total; $1.50, 0.5 calls, 1k tokens on average over 4 Mondays",
		"<1¢", "0.00", "10", "1k", "12k", "1M",
		"<0.1", "2", "10", "1.2k", "645M",
	}
	assertStringSlice(t, "cells", got, want)
}

// showHeatmap brings the grid on screen, which loads it. Headless Chrome does
// not always draw the frame that reports it visible, so a press of a control,
// which loads a grid that is not there, makes sure.
const showHeatmap = `doc.getElementById('heatmap-section').scrollIntoView(); await sleep(300);
	if (!doc.querySelector('.heat-table')) doc.querySelector('[data-heat-per="total"]').click();
	await sleep(900);`

func TestBrowserHeatmap(t *testing.T) {
	h := browserServer(t)
	var wide struct {
		Rows, Cols, Tabs int
		Before, After    string
		Detail, Focus    string
		Busy, Averaged   string
		Filtered         string
		Sorts            int
	}
	probe(t, h, 1440, "/?view=overview&range=30d", `
		`+showHeatmap+`
		const table = () => doc.querySelector('.heat-table');
		const cell = () => doc.querySelector('[data-heat][tabindex="0"]');
		const out = { Rows: table().rows.length, Cols: table().rows[0].cells.length };
		const key = k => { const e = new win.KeyboardEvent('keydown', { key: k, bubbles: true, cancelable: true }); doc.activeElement.dispatchEvent(e); };
		cell().focus(); out.Before = cell().dataset.heat;
		key('ArrowLeft'); key('ArrowRight'); key('ArrowDown'); key('End'); key('ArrowRight');
		out.After = cell().dataset.heat;
		out.Focus = doc.activeElement.dataset.heat;
		cell().dispatchEvent(new win.MouseEvent('mouseover', { bubbles: true }));
		out.Detail = doc.getElementById('heatmap-detail').textContent === cell().getAttribute('aria-label') ? 'ok' : 'differs';
		const busy = () => doc.querySelector('.heat-5').textContent;
		out.Busy = busy();
		doc.querySelector('[data-heat-per="average"]').click(); out.Averaged = busy();
		out.Tabs = doc.querySelectorAll('[data-heat][tabindex="0"]').length;
		out.Sorts = table().querySelectorAll('button').length;
		doc.querySelector('[data-heat-per="total"]').click();
		win.dashdNavigate('/?range=30d&agent=claude'); await sleep(900);
		doc.querySelector('[data-heat-per="total"]').click(); await sleep(600);
		out.Filtered = busy();
		return out;`, &wide)
	if wide.Rows != 8 || wide.Cols != 26 || wide.Tabs != 1 || wide.Sorts != 0 {
		t.Errorf("grid: %+v, want 8 rows of 26 with one tab stop and no sort buttons", wide)
	}
	if wide.Before != "1,1" || wide.After != "2,25" || wide.Focus != wide.After || wide.Detail != "ok" {
		t.Errorf("arrow keys: %+v", wide)
	}
	if wide.Busy == wide.Averaged || wide.Busy == wide.Filtered {
		t.Errorf("the busiest cell reads %q, averaged %q, filtered %q: want three different figures", wide.Busy, wide.Averaged, wide.Filtered)
	}
	// Fonts differ from one device to the next, so the figures have to fit with
	// room to spare: a wide font with
	// its letters set apart stands in for the widest.
	for _, tc := range []struct{ width, rows, cols int }{{320, 26, 8}, {360, 26, 8}, {375, 26, 8}, {1160, 26, 8}, {1161, 8, 26}} {
		var bad []string
		probe(t, h, tc.width, "/?view=overview&range=30d", `
		`+showHeatmap+`
		const out = [];
		for (const font of ['default', 'DejaVu Sans, Verdana, sans-serif', 'wide']) {
		  // Through the CSSOM: the CSP ignores an added <style>.
		  const clipped = (table, at) => out.push(...[...table.querySelectorAll('td, th')].filter(e => e.scrollWidth > e.clientWidth)
		    .map(e => at + 'clips ' + e.textContent + ' ' + e.scrollWidth + '>' + e.clientWidth).slice(0, 3));
		  const sheet = doc.styleSheets[0], at0 = sheet.cssRules.length;
		  const plain = win.getComputedStyle(doc.body);
		  if (font === 'wide') sheet.insertRule('body, body * { letter-spacing: 0.12em !important; font-family: DejaVu Sans, Verdana, sans-serif !important; }', at0);
		  else if (font !== 'default') sheet.insertRule('body, body * { font-family: ' + font + ' !important; }', at0);
		  if (font === 'wide' ? plain.letterSpacing === 'normal' : font !== 'default' && !plain.fontFamily.includes('Verdana')) out.push(font + ' was not applied');
		  for (const metric of ['cost', 'calls', 'tokens']) for (const per of ['total', 'average']) {
		    doc.querySelector('[data-heat-metric="' + metric + '"]').click();
		    doc.querySelector('[data-heat-per="' + per + '"]').click();
		    const table = doc.querySelector('.heat-table'), box = table.parentNode, at = [win.innerWidth, font, metric, per].join(' ') + ': ';
		    clipped(table, at);
		    if (box.scrollWidth > box.clientWidth) out.push(at + 'spills');
		    out.push(...(table.rows.length === `+strconv.Itoa(tc.rows)+` && table.rows[0].cells.length === `+strconv.Itoa(tc.cols)+` ? [] : [at + 'wrong shape']));
		  }
		  // The widest figures the cells are ever given.
		  for (const text of ['888M', '8.8M', '8.88', '<0.1', '<1¢']) {
		    doc.querySelectorAll('.heat-table td').forEach(e => { e.textContent = text; });
		    clipped(doc.querySelector('.heat-table'), win.innerWidth + ' ' + font + ' widest: ');
		  }
		  if (sheet.cssRules.length > at0) sheet.deleteRule(at0);
		}
		return out;`, &bad)
		if len(bad) > 0 {
			t.Errorf("at %dpx: %q", tc.width, bad)
		}
	}
}

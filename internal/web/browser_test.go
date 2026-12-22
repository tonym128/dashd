package web

import (
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/tonym128/dashd/internal/model"
	"github.com/tonym128/dashd/internal/store"
)

// Browser tests: the real page, laid out by a real browser.
//
// The node harness runs the scripts without layout, so it cannot see a section
// that CSS leaves visible, overlapping controls, or a hidden attribute a
// display rule overrides. These load the dashboard in an iframe of a probe page
// and read back what the browser computed, via headless Chrome's --dump-dom, so
// no driver or dependency is needed. Set DASHD_REQUIRE_BROWSER=1 (CI does) to
// fail rather than skip when no browser is installed.

func findBrowser(t *testing.T) string {
	t.Helper()
	for _, n := range []string{os.Getenv("DASHD_BROWSER"), "chromium", "google-chrome", "chrome", "chromium-browser"} {
		if n == "" {
			continue
		}
		if p, err := exec.LookPath(n); err == nil {
			return p
		}
	}
	if os.Getenv("DASHD_REQUIRE_BROWSER") != "" {
		t.Fatal("no Chrome or Chromium found")
	}
	t.Skip("no Chrome or Chromium found")
	return ""
}

var probeRe = regexp.MustCompile(`(?s)<pre id="probe">(.*?)</pre>`)

// probe loads path at a width and returns the JSON value of body, the body of
// an async JavaScript function given doc, win and sleep(ms).
func probe(t *testing.T, h http.Handler, width int, path, body string, out any) {
	t.Helper()
	browser := findBrowser(t)
	page := fmt.Sprintf(`<!doctype html><iframe id="f" width="%d" height="900" src="%s"></iframe><pre id="probe"></pre>
<script>
const f = document.getElementById('f');
const sleep = ms => new Promise(r => setTimeout(r, ms));
// When the host's addresses change (a lease renewed, a container started),
// Chrome aborts every request in flight, loopback included, and a page that lost
// a module that way runs none of them. That is not the page's doing, so load it
// again. An aborted request has status 0; a missing file is a 404 and still fails.
const aborted = () => f.contentWindow.performance.getEntriesByType('resource')
  .some(e => e.name.includes('/assets/') && e.responseStatus === 0);
let reloads = 0;
f.onload = async () => {
  if (aborted() && reloads++ < 5) { f.contentWindow.location.reload(); return; }
  f.onload = null;
  let v;
  try { await sleep(400); v = await (async (win, sleep) => { const doc = win.document; %s })(f.contentWindow, sleep); }
  catch (e) { v = { error: String(e && e.stack || e) }; }
  document.getElementById('probe').textContent = JSON.stringify(v === undefined ? null : v);
};
</script>`, width, html.EscapeString(path), body)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/__probe" {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			fmt.Fprint(w, page)
			return
		}
		if r.URL.Path == eventsPath {
			// Virtual time stands still while a request is open, and this one
			// never ends. The page falls back to polling; see live_browser_test.go
			// for the stream.
			http.Error(w, "no streams in a probe", http.StatusServiceUnavailable)
			return
		}
		h.ServeHTTP(&framable{ResponseWriter: w}, r)
	}))
	defer srv.Close()
	profile := t.TempDir()
	cmd := exec.Command(browser, "--headless", "--disable-gpu", "--no-sandbox", "--no-first-run",
		"--disable-dev-shm-usage", "--user-data-dir="+filepath.Join(profile, "p"), "--window-size=1600,1000",
		"--virtual-time-budget=15000", "--dump-dom", srv.URL+"/__probe")
	timer := time.AfterFunc(90*time.Second, func() { _ = cmd.Process.Kill() })
	defer timer.Stop()
	dom, err := cmd.Output()
	if err != nil {
		t.Fatalf("browser: %v", err)
	}
	m := probeRe.FindSubmatch(dom)
	if m == nil || len(m[1]) == 0 {
		t.Fatalf("the probe never finished:\n%.2000s", dom)
	}
	raw := html.UnescapeString(string(m[1]))
	if strings.HasPrefix(raw, `{"error"`) {
		t.Fatal(raw)
	}
	if err := json.Unmarshal([]byte(raw), out); err != nil {
		t.Fatalf("probe returned %s: %v", raw, err)
	}
}

// framable drops the headers that (rightly) forbid framing the dashboard.
type framable struct {
	http.ResponseWriter
	wrote bool
}

func (f *framable) WriteHeader(code int) {
	if !f.wrote {
		f.wrote = true
		f.Header().Del("X-Frame-Options")
		csp := f.Header().Get("Content-Security-Policy")
		f.Header().Set("Content-Security-Policy", strings.Replace(csp, "frame-ancestors 'none'", "frame-ancestors *", 1))
	}
	f.ResponseWriter.WriteHeader(code)
}

func (f *framable) Write(b []byte) (int, error) {
	if !f.wrote {
		f.WriteHeader(http.StatusOK)
	}
	return f.ResponseWriter.Write(b)
}

// Flush and Unwrap let the event stream send at once and set its deadlines.
func (f *framable) Flush() { _ = http.NewResponseController(f.ResponseWriter).Flush() }

func (f *framable) Unwrap() http.ResponseWriter { return f.ResponseWriter }

func browserServer(t *testing.T) http.Handler {
	t.Helper()
	srv, st := newTestServer(t)
	srv.Generated = time.Now
	now := time.Now()
	for i, agent := range []string{"claude", "codex"} {
		var calls []model.Call
		for d := 0; d < 20; d++ {
			ts := now.AddDate(0, 0, -d).Add(-time.Minute)
			calls = append(calls, model.Call{CallKey: fmt.Sprint(d), Agent: agent, Model: agent + "-GGUF-some-very-long-local-model-file-name-30B-kquant-17gb.gguf", Time: ts,
				Day: ts.Format("2006-01-02"), InputTokens: 766_100_000, OutputTokens: 24_100_000,
				CacheReadTokens: 811_500_000, CacheWriteTokens: 29_700_000, ReasoningTokens: 13_900_000, TotalTokens: 1_645_300_000,
				LLMSeconds: 2, CostUSD: 1234.5, Priced: true})
		}
		uid := fmt.Sprint("s", i)
		for j := range calls {
			calls[j].SessionUID = uid
		}
		if err := st.ReplaceSession(model.SessionWrite{Session: model.Session{UID: uid, Agent: agent, Project: "/w/" + agent, Machine: "box", Title: "title " + agent}, Calls: calls}); err != nil {
			t.Fatal(err)
		}
		if err := st.RecomputeSession(uid); err != nil {
			t.Fatal(err)
		}
	}
	return srv.Handler()
}

func TestBrowserTabsShowOnlyTheirOwnSections(t *testing.T) {
	h := browserServer(t)
	for _, view := range []string{"overview", "insights", "sessions", "breakdown", "planning", "system"} {
		var stray []string
		probe(t, h, 1440, "/?view="+view, `
			return [...doc.querySelectorAll('[data-view-section]')]
			  .filter(e => e.offsetParent && !e.dataset.viewSection.split(' ').includes('`+view+`'))
			  .map(e => e.dataset.viewSection + ':' + e.textContent.trim().slice(0, 30));`, &stray)
		if len(stray) > 0 {
			t.Errorf("%s also shows %q", view, stray)
		}
	}
}

func TestBrowserFilterBar(t *testing.T) {
	h := browserServer(t)
	var got struct {
		Program  string
		Checked  int
		Hidden   []string
		ApplyBg  string
		Overflow int
	}
	js := `
		const shown = e => e && e.offsetParent !== null;
		return {
		  Program: doc.querySelector('#agent + details summary').textContent,
		  Checked: doc.querySelectorAll('#agent + details input:checked').length,
		  Hidden: [...doc.querySelectorAll('[hidden]')].filter(shown).map(e => e.id),
		  ApplyBg: win.getComputedStyle(doc.querySelector('#filter-form [type=submit]')).backgroundColor,
		  Overflow: doc.documentElement.scrollWidth - win.innerWidth,
		};`
	probe(t, h, 1440, "/?agent=claude", js, &got)
	if got.Program != "1 selected" || got.Checked != 1 {
		t.Errorf("picker says %q with %d checked while a filter is active", got.Program, got.Checked)
	}
	if len(got.Hidden) > 0 {
		t.Errorf("hidden elements are visible: %q", got.Hidden)
	}
	if got.ApplyBg != "rgb(88, 166, 255)" && got.ApplyBg != "rgb(9, 105, 218)" {
		t.Errorf("Apply is not a primary button: %s", got.ApplyBg)
	}
	var overlaps []string
	probe(t, h, 390, "/?agent=claude", `
		const boxes = [...doc.querySelectorAll('#filter-form .filter-group')].map(e => e.getBoundingClientRect());
		const out = [];
		boxes.forEach((a, i) => boxes.forEach((b, j) => {
		  if (i < j && a.left < b.right - 1 && b.left < a.right - 1 && a.top < b.bottom - 1 && b.top < a.bottom - 1) out.push(i + '/' + j);
		}));
		if (doc.documentElement.scrollWidth > win.innerWidth) out.push('page scrolls sideways: ' + [...doc.querySelectorAll('body *')].filter(e => e.getBoundingClientRect().right > win.innerWidth + 1 && !e.closest('.section, .view-tabs, .sub-tabs')).map(e => e.tagName + '.' + e.className).slice(0, 4));
		if (boxes.some(b => b.width < 200)) out.push('squashed');
		return out;`, &overlaps)
	if len(overlaps) > 0 {
		t.Errorf("phone filter bar: %q", overlaps)
	}
}

func TestBrowserDailyChartShowAll(t *testing.T) {
	var n []int
	probe(t, browserServer(t), 1440, "/?view=overview", `
		const bars = () => doc.querySelectorAll('.daily-bar').length;
		const before = bars();
		doc.querySelector('[data-toggle-daily-chart]').click();
		return [before, bars()];`, &n)
	if len(n) != 2 || n[0] != 14 || n[1] != 20 {
		t.Errorf("bars before/after Show all = %v, want 14, 20", n)
	}
}

func TestBrowserTablesFitAndNumbersAlign(t *testing.T) {
	h := browserServer(t)
	for _, font := range []string{"default", "wide"} {
		var bad []string
		probe(t, h, 1440, "/?view=breakdown", `
		const FONT = "`+font+`";
		if (FONT === "wide") {
		  const st = doc.createElement("style"); st.textContent = "body, body * { letter-spacing: 0.12em; }"; doc.head.appendChild(st);
		  win.dispatchEvent(new win.Event("resize")); await sleep(200);
		}
		const out = [];
		doc.querySelectorAll('.section table').forEach(t => {
		  if (!t.offsetParent) return;
		  const box = t.closest('.section');
		  if (t.scrollWidth > box.clientWidth + 1) {
		    const ox = win.getComputedStyle(box).overflowX;
		    if (ox !== 'auto' && ox !== 'scroll') out.push(t.id + ' spills out of its card');
		    if (FONT === 'default') out.push(t.id + ' does not fit: ' + t.scrollWidth + ' > ' + box.clientWidth);
		  }
		  const wrapped = [...t.querySelectorAll('tbody .model-tag')].some(e => e.getClientRects().length > 1 || e.offsetHeight > 30);
		  if (wrapped) out.push(t.id + ' wraps its names');
		  const heads = [...t.querySelectorAll('thead th')];
		  const row = t.querySelector('tbody tr');
		  if (row && row.cells.length > 1) [...row.cells].forEach((c, i) => {
		    if (heads[i] && win.getComputedStyle(heads[i]).textAlign !== win.getComputedStyle(c).textAlign) out.push(t.id + ' column ' + i + ' misaligned');
		  });
		});
		return out;`, &bad)
		if len(bad) > 0 {
			t.Errorf("%s font: %q", font, bad)
		}
	}
}

func TestBrowserSessionsGroupAndSnooze(t *testing.T) {
	var got struct {
		Titles, Groups, Opened, Closed int
		Snoozed                        bool
	}
	probe(t, browserServer(t), 1440, "/?view=sessions&range=all", `
		const out = { Titles: doc.querySelectorAll('.session-name').length };
		doc.getElementById('sessions-group').click();
		const row = doc.querySelector('[data-group-project]');
		out.Groups = doc.querySelectorAll('[data-group-project]').length;
		row.click(); await sleep(500);
		out.Opened = doc.querySelectorAll('.session-name').length;
		row.click();
		out.Closed = doc.querySelectorAll('.session-name').length;
		const warn = doc.querySelector('[data-snooze-insight]');
		if (warn) { warn.click(); out.Snoozed = warn.closest('[data-insight-id]').classList.contains('is-hidden'); } else out.Snoozed = true;
		return out;`, &got)
	if got.Titles != 2 || got.Groups != 2 || got.Opened != 1 || got.Closed != 0 || !got.Snoozed {
		t.Errorf("%+v", got)
	}
}

// Filtering must not reload: a value planted on window survives it.
func TestBrowserFiltersInPlace(t *testing.T) {
	var got struct {
		Kept         bool
		Before       int
		After        int
		Url          string
		Chip         string
		Picker       string
		Cost         string
		Back         int
		RangeRemoved bool
		Daily        int
	}
	probe(t, browserServer(t), 1440, "/?view=breakdown&range=all", `
		win.planted = 1;
		const rows = () => doc.querySelectorAll('#projects-tbody tr.expandable-row').length;
		const out = { Before: rows() };
		doc.querySelector('#agent + details input[type=checkbox]').click();
		doc.querySelector('#filter-form [type=submit]').click();
		await sleep(900);
		out.After = rows(); out.Url = win.location.search;
		out.Chip = doc.getElementById('active-filter-chips').textContent;
		out.Picker = doc.querySelector('#agent + details summary').textContent;
		out.Cost = doc.querySelector('.stats-grid .value').textContent;
		win.history.back(); await sleep(900);
		out.Back = rows();
		doc.querySelector('[data-date-preset="7d"]').click(); await sleep(900);
		out.RangeRemoved = win.location.search.includes('range=7d');
		out.Daily = doc.querySelectorAll('.daily-bar').length;
		out.Kept = win.planted === 1;
		return out;`, &got)
	if !got.Kept || got.Before != 2 || got.After != 1 || got.Back != 2 || got.Picker != "1 selected" ||
		!strings.Contains(got.Chip, "claude") || got.Cost != "$24,690.00" || !got.RangeRemoved || got.Daily != 7 {
		t.Errorf("%+v", got)
	}
}

func TestBrowserEveryColumnSorts(t *testing.T) {
	srv, st := newTestServer(t)
	srv.Generated = time.Now
	now := time.Now()
	var commits []model.Commit
	for i, cost := range []float64{2, 1000, 30} {
		at := now.Add(time.Duration(i-5) * time.Hour)
		spend(t, st, "a", "/w/a", at, cost)
		commits = append(commits, model.Commit{Project: "/w/a", Hash: fmt.Sprintf("abcdef0%d", i), TS: at.Unix() + 1, Subject: "c" + fmt.Sprint(i)})
	}
	if err := st.SaveCommits("box", commits); err != nil {
		t.Fatal(err)
	}
	h := srv.Handler()
	var got struct {
		Dead             []string
		Desc, Asc, After []string
	}
	probe(t, h, 1440, "/?view=all&range=all", `
		const out = {};
		out.Dead = [...doc.querySelectorAll('table thead th')].filter(th => {
		  const s = th.textContent.trim();
		  return s && s !== 'Actions' && !th.querySelector('button.sort-btn');
		}).map(th => th.closest('table').id + ': ' + th.textContent.trim());
		const costs = () => [...doc.querySelectorAll('#commits-table tbody tr')].map(r => r.cells[4].textContent);
		const head = () => doc.querySelectorAll('#commits-table th')[4].querySelector('button');
		head().click(); out.Desc = costs();
		head().click(); out.Asc = costs();
		doc.querySelector('[data-date-preset="7d"]').click(); await sleep(900);
		out.After = costs();
		return out;`, &got)
	if len(got.Dead) > 0 {
		t.Errorf("columns that do not sort: %q", got.Dead)
	}
	desc, asc := "$1,000.00 $30.00 $2.00", "$2.00 $30.00 $1,000.00"
	if strings.Join(got.Desc, " ") != desc || strings.Join(got.Asc, " ") != asc || strings.Join(got.After, " ") != asc {
		t.Errorf("%+v", got)
	}
	var dead []string
	probe(t, h, 1440, "/session?uid=a", `return [...doc.querySelectorAll('table thead th')].filter(th => th.textContent.trim() && !th.querySelector('button.sort-btn')).map(th => th.textContent);`, &dead)
	if len(dead) > 0 {
		t.Errorf("session page: %q", dead)
	}
}

func TestTopCommitsKeepsDearestAndNewest(t *testing.T) {
	in := make([]store.CommitCost, 2000)
	for i := range in {
		in[i].Cost = float64(i) // the oldest are the dearest
	}
	out := topCommits(in)
	if len(out) != maxCommitRows || out[0].Cost != 0 || out[len(out)-1].Cost != 1999 {
		t.Errorf("%d rows, %v..%v", len(out), out[0].Cost, out[len(out)-1].Cost)
	}
}

package web

import (
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/tonym128/dashd/internal/limits"
)

// app.js runs in the same harness as dashboard.js, loaded after it, so its
// renderers are executed rather than grepped.
func TestAppJSRendersComparisonAndTagsEscaped(t *testing.T) {
	payload := sentinelPayload()
	payload["timezone"] = "Australia/Sydney (AEDT)"
	payload["comparison"] = map[string]any{
		"label": "Last 7 days", "currentFrom": "2026-11-12", "currentTo": "2026-11-18",
		"priorFrom": "2026-11-05", "priorTo": "2026-11-11",
		"current": map[string]any{"cost": 20.0, "calls": 10, "sessions": 2, "tokens": 100, "per_call": 2.0},
		"prior":   map[string]any{"cost": 10.0, "calls": 5, "sessions": 1, "tokens": 50, "per_call": 2.0},
		"models":  []any{map[string]any{"name": `<img src=x onerror=alert(1)>`, "current": 20.0, "prior": 10.0, "delta": 10.0}},
	}
	payload["tags"] = []any{map[string]any{"tag": `"><script>`, "projects": 1, "sessions": 2, "calls": 3,
		"cost": 4.5, "per_session": 2.25, "pct": 100.0}}

	const body = `async function () {
        return {
            cmp: document.getElementById('comparison-content').innerHTML,
            tags: document.getElementById('tags-tbody') ? document.getElementById('tags-tbody').innerHTML : null,
            tz: document.getElementById('tz-badge').textContent,
        };
    }`
	ids := append(templateIDs(t), "tags-tbody")
	var got struct {
		Cmp  string `json:"cmp"`
		Tags string `json:"tags"`
		TZ   string `json:"tz"`
	}
	runDashboardJS(t, jsConfig{Ids: ids, Data: payload, Activity: sentinelActivity(),
		Sessions: sentinelSessions(), Extra: []string{"app.js"}}, body, &got)

	if !strings.Contains(got.Cmp, "+100%") || !strings.Contains(got.Cmp, "$20.00") {
		t.Errorf("comparison did not render the change: %s", got.Cmp)
	}
	if strings.Contains(got.Cmp, "<img") || !strings.Contains(got.Cmp, "&lt;img") {
		t.Errorf("comparison rendered a model name raw: %s", got.Cmp)
	}
	if strings.Contains(got.Tags, "<script>") || !strings.Contains(got.Tags, "&lt;script&gt;") {
		t.Errorf("tags table rendered a tag raw: %s", got.Tags)
	}
	if got.TZ != "Australia/Sydney (AEDT)" {
		t.Errorf("timezone badge = %q", got.TZ)
	}
}

func TestNewScriptsHaveNoInlineHandlersAndAreServed(t *testing.T) {
	srv, _ := newTestServer(t)
	for _, name := range scriptNames(t) {
		script := stripLineComments(readAsset(t, assets, "assets/"+name))
		for _, h := range []string{" onclick=", " onerror=", " onload=", "javascript:"} {
			if strings.Contains(script, h) {
				t.Errorf("%s contains %q; the CSP forbids inline handlers", name, h)
			}
		}
		rec := get(t, srv, "/assets/"+name)
		if rec.Code != 200 || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/javascript") {
			t.Errorf("/assets/%s = %d %q", name, rec.Code, rec.Header().Get("Content-Type"))
		}
		if rec.Header().Get("Cache-Control") != "no-cache" || rec.Header().Get("ETag") == "" {
			t.Errorf("/assets/%s is not revalidated: %v", name, rec.Header())
		}
	}
}

func TestAssetsServeOnlyEmbeddedFiles(t *testing.T) {
	srv, _ := newTestServer(t)
	for _, path := range []string{"/assets/", "/assets/nope.js", "/assets/nope"} {
		if rec := get(t, srv, path); rec.Code != 404 {
			t.Errorf("%s = %d, want 404", path, rec.Code)
		}
	}
}

// The reader's clock is set through TZ, which node honours.
func TestTimezoneWarning(t *testing.T) {
	for _, tc := range []struct {
		name, browserTZ, serverTZ string
		offset                    int
		want                      []string // empty: no warning
	}{
		{"server behind", "Australia/Melbourne", "UTC", 0,
			[]string{"start at 11:00 your time", "UTC (UTC+00:00)", "Australia/Melbourne (UTC+11:00)", "DASHD_TZ=Australia/Melbourne"}},
		{"server ahead", "America/New_York", "UTC", 0,
			[]string{"start at 19:00 your time", "America/New_York (UTC-05:00)"}},
		{"half hour", "Asia/Kolkata", "UTC", 0, []string{"start at 05:30 your time"}},
		{"same zone", "Australia/Melbourne", "Australia/Melbourne (AEDT)", 660, nil},
		{"same offset, other name", "Australia/Melbourne", "Australia/Sydney (AEDT)", 660, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("TZ", tc.browserTZ)
			payload := sentinelPayload()
			payload["timezone"] = tc.serverTZ
			payload["utcOffset"] = tc.offset
			payload["generatedEpoch"] = 1797388152 // 2026-12-16 UTC
			var got struct {
				Text  string `json:"text"`
				Shown bool   `json:"shown"`
			}
			runDashboardJS(t, jsConfig{Ids: templateIDs(t), Data: payload, Activity: sentinelActivity(),
				Sessions: sentinelSessions(), Extra: []string{"app.js"}}, `async function () {
                return {
                    text: document.getElementById('tz-warning-text').textContent,
                    shown: document.getElementById('tz-warning').hidden === false,
                };
            }`, &got)
			if got.Shown != (len(tc.want) > 0) {
				t.Fatalf("shown = %v, text %q", got.Shown, got.Text)
			}
			for _, w := range tc.want {
				if !strings.Contains(got.Text, w) {
					t.Errorf("warning %q lacks %q", got.Text, w)
				}
			}
		})
	}
}

// In a real browser: the warning takes space, and stays gone once dismissed.
func TestBrowserTimezoneWarningDismisses(t *testing.T) {
	local := time.Local
	time.Local = time.UTC
	t.Cleanup(func() { time.Local = local })
	t.Setenv("TZ", "Asia/Tokyo")
	var got struct {
		Before, After, Reloaded int
		Text                    string
	}
	probe(t, browserServer(t), 1280, "/?range=all", `
		const box = () => doc.getElementById('tz-warning');
		const r = { Before: box().offsetHeight, Text: box().textContent };
		doc.getElementById('tz-warning-dismiss').click();
		r.After = box().offsetHeight;
		const f = win.frameElement;
		await new Promise(ok => { f.addEventListener('load', ok, { once: true }); win.location.reload(); });
		await sleep(300);
		r.Reloaded = f.contentDocument.getElementById('tz-warning').offsetHeight;
		return r;`, &got)
	if got.Before == 0 || !strings.Contains(got.Text, "start at 09:00 your time") {
		t.Errorf("warning not shown: height %d, text %q", got.Before, got.Text)
	}
	if got.After != 0 || got.Reloaded != 0 {
		t.Errorf("dismissed warning still shown: %d, after reload %d", got.After, got.Reloaded)
	}
}

func TestAppJSUsageIcon(t *testing.T) {
	for _, tc := range []struct {
		level, color, title string
		fill                float64
	}{
		{"ok", "#2FBF71", "Claude Pro 5-hour: 45%", 0.45},
		{"warn", "#F5A524", "Claude Pro 5-hour: 85%", 0.85},
		{"over", "#F0524A", "Claude Pro 5-hour: 100%", 1.0},
		{"unknown", "#8A8F99", "dashd", 0.85},
	} {
		t.Run(tc.level, func(t *testing.T) {
			payload := sentinelPayload()
			payload["icon"] = map[string]any{
				"level": tc.level, "hasPct": tc.level != "unknown",
				"percent": tc.fill * 100, "fill": tc.fill, "color": tc.color, "title": tc.title,
			}
			var got struct {
				SVG   string `json:"svg"`
				Title string `json:"title"`
			}
			runDashboardJS(t, jsConfig{Ids: templateIDs(t), Data: payload, Activity: sentinelActivity(),
				Sessions: sentinelSessions(), Extra: []string{"app.js"}}, `async function () {
				return {
					svg: document.getElementById('brand-icon').innerHTML,
					title: document.getElementById('brand-link').title,
				};
			}`, &got)
			if !strings.Contains(got.SVG, `stroke="`+tc.color+`"`) {
				t.Errorf("brand icon SVG lacks %s: %s", tc.color, got.SVG)
			}
			if got.Title != tc.title {
				t.Errorf("brand link title = %q, want %q", got.Title, tc.title)
			}
		})
	}
}

func TestBrowserUsageIconUpdatesFaviconAndBrand(t *testing.T) {
	srv, st := newTestServer(t)
	now := srv.Generated()
	srv.Limits = limits.Config{Accounts: []limits.Account{{
		Name: "Claude Max", Agents: []string{"claude"}, Provider: "claude",
		Windows: []limits.Window{
			{Name: "5-hour", Kind: limits.KindBlock, Hours: 5, ProviderWindow: "five_hour"},
		},
	}}}
	if err := st.SaveProviderReadings("box", []limits.Reading{
		{Provider: "claude", Window: "five_hour", Utilization: 88, ResetsAt: now.Add(2 * time.Hour), ObservedAt: now},
	}); err != nil {
		t.Fatal(err)
	}
	var got struct {
		Href   string  `json:"href"`
		Stroke string  `json:"stroke"`
		Title  string  `json:"title"`
		Width  float64 `json:"width"`
	}
	probe(t, srv.Handler(), 1280, "/?range=all", `
		const link = doc.querySelector('link[rel="icon"]');
		const arc = doc.querySelector('#brand-icon svg path');
		const icon = doc.getElementById('brand-icon');
		return {
			href: link ? link.getAttribute('href') : '',
			stroke: arc ? arc.getAttribute('stroke') : '',
			title: doc.getElementById('brand-link').title,
			width: icon ? icon.getBoundingClientRect().width : 0,
		};`, &got)
	if !strings.HasPrefix(got.Href, "data:image/svg+xml,") {
		t.Fatalf("favicon href not updated to data URI: %q", got.Href)
	}
	decoded, err := url.QueryUnescape(strings.TrimPrefix(got.Href, "data:image/svg+xml,"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(decoded, `stroke="#F5A524"`) || !strings.Contains(decoded, `aria-label="dashd"`) {
		t.Errorf("favicon SVG unexpected: %s", decoded)
	}
	if got.Stroke != "#F5A524" || got.Width <= 0 || !strings.Contains(got.Title, "Claude Max 5-hour: 88%") {
		t.Errorf("brand icon unexpected: %+v", got)
	}
}

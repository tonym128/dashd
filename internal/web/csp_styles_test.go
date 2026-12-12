package web

import (
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
)

// The policy no longer allows inline styles, so a computed width or colour
// only reaches the page through util.js. This loads the real page in a real
// browser, under the real policy, and checks that every data- style landed.
func TestBrowserStylesApplyUnderStrictCSP(t *testing.T) {
	h := browserServer(t)
	var got struct {
		Styled   int      `json:"styled"`
		Wrong    []string `json:"wrong"`
		BarWidth float64  `json:"barWidth"`
	}
	probe(t, h, 1400, "/?view=overview", `
		const els = [...doc.querySelectorAll('[data-w],[data-h],[data-bg],[data-bottom],[data-opacity]')];
		const map = {'data-w': 'width', 'data-h': 'height', 'data-bg': 'background', 'data-bottom': 'bottom', 'data-opacity': 'opacity'};
		const wrong = [];
		for (const el of els) {
			for (const a in map) {
				const v = el.getAttribute(a);
				if (v !== null && !el.style.getPropertyValue(map[a])) wrong.push(el.className + ' ' + a + '=' + v);
			}
		}
		const seg = doc.querySelector('.bar-segment[data-w]');
		return {
			styled: els.length,
			wrong: wrong.slice(0, 5),
			barWidth: seg ? seg.getBoundingClientRect().width : -1,
		};`, &got)
	if got.Styled == 0 {
		t.Fatal("no element carries a data- style; the probe is not looking at the chart")
	}
	if len(got.Wrong) > 0 {
		t.Errorf("data- styles not applied: %v", got.Wrong)
	}
	if got.BarWidth <= 0 {
		t.Errorf("a daily chart segment is %vpx wide: its width did not apply", got.BarWidth)
	}
}

func TestCSPAllowsNoInlineStyles(t *testing.T) {
	srv, _ := newTestServer(t)
	rec := get(t, srv, "/")
	csp := rec.Header().Get("Content-Security-Policy")
	if !strings.Contains(csp, "style-src 'self';") || strings.Contains(csp, "unsafe-inline") {
		t.Errorf("CSP = %q, want style-src 'self' and no 'unsafe-inline'", csp)
	}
	for _, name := range []string{"dashboard.js", "app.js", "tables.js", "admin.js", "session.js"} {
		if strings.Contains(readAsset(t, assets, "assets/"+name), `style="`) {
			t.Errorf("%s writes a style=\"\" attribute, which the CSP ignores; use a data- style (util.js)", name)
		}
	}
	if strings.Contains(readAsset(t, templateFS, "templates/index.html"), `style="`) {
		t.Error("index.html has a style=\"\" attribute, which the CSP ignores")
	}
}

var styleBlockRe = regexp.MustCompile(`(?s)<style>(.*?)</style>`)

// The sign-in page's stylesheet is allowed by its hash, so the hash in the
// header must be the hash of the block the page actually sends.
func TestLoginPageStyleHashMatches(t *testing.T) {
	h := WithAuthConfig(AuthConfig{UIToken: "secret", Log: discardLog()}, http.NotFoundHandler())
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/login", nil))
	m := styleBlockRe.FindStringSubmatch(rec.Body.String())
	if m == nil {
		t.Fatal("the sign-in page has no <style> block")
	}
	sum := sha256.Sum256([]byte(m[1]))
	want := "style-src 'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "';"
	if csp := rec.Header().Get("Content-Security-Policy"); !strings.Contains(csp, want) || strings.Contains(csp, "unsafe-inline") {
		t.Errorf("CSP = %q, want %q", csp, want)
	}
}

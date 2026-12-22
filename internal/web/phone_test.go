package web

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"image"
	"image/color"
	"image/png"
	"io"
	"math"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tonym128/dashd/internal/limits"
)

// phoneLimits configures four windows, listed loosest first: one with no limit,
// one at 42%, one at 85% and one spent.
func phoneLimits(t *testing.T, f *teamFixture) {
	t.Helper()
	now := f.srv.Generated()
	f.srv.Limits = limits.Config{Accounts: []limits.Account{{
		Name: "Claude <Pro>", Agents: []string{"claude"}, Provider: "claude",
		Windows: []limits.Window{
			{Name: "unlimited", Kind: limits.KindBlock, Hours: 5},
			{Name: "5-hour", Kind: limits.KindBlock, Hours: 5, ProviderWindow: "five_hour"},
			{Name: "weekly", Kind: limits.KindRolling, Hours: 168, ProviderWindow: "seven_day"},
			{Name: "opus", Kind: limits.KindRolling, Hours: 168, ProviderWindow: "seven_day_opus"},
		},
	}}}
	if err := f.st.SaveProviderReadings("laptop", []limits.Reading{
		{Provider: "claude", Window: "five_hour", Utilization: 42, ResetsAt: now.Add(3 * time.Hour), ObservedAt: now},
		{Provider: "claude", Window: "seven_day", Utilization: 85, ResetsAt: now.Add(30 * time.Hour), ObservedAt: now},
		{Provider: "claude", Window: "seven_day_opus", Utilization: 100, ResetsAt: now.Add(60 * time.Hour), ObservedAt: now},
	}); err != nil {
		t.Fatal(err)
	}
}

// The manifest and its icons are fetched without cookies, so they must be
// public, and being public they must be the same bytes whatever the usage is.
func TestAppFilesArePublicAndSayNothingAboutUsage(t *testing.T) {
	f := newTeamFixture(t)
	before := map[string]string{}
	for path := range appFiles {
		rec := f.do(t, "", http.MethodGet, path, "")
		if rec.Code != http.StatusOK || rec.Body.Len() == 0 {
			t.Fatalf("%s without a token: %d", path, rec.Code)
		}
		before[path] = rec.Body.String()
	}
	phoneLimits(t, f)
	for path := range appFiles {
		for _, token := range []string{"", "admin"} {
			if got := f.do(t, token, http.MethodGet, path, "").Body.String(); got != before[path] {
				t.Errorf("%s changes with usage (token %q)", path, token)
			}
		}
	}
}

func TestManifestIsInstallable(t *testing.T) {
	f := newTeamFixture(t)
	rec := f.do(t, "", http.MethodGet, "/manifest.webmanifest", "")
	if ct := rec.Header().Get("Content-Type"); ct != "application/manifest+json" {
		t.Errorf("content type %q", ct)
	}
	var m struct {
		Name      string
		StartURL  string `json:"start_url"`
		Scope     string
		Display   string
		Icons     []struct{ Src, Sizes, Type, Purpose string }
		Shortcuts []struct{ Name, URL string }
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
		t.Fatal(err)
	}
	if m.Name == "" || m.Scope != "/" || m.Display != "standalone" {
		t.Errorf("manifest %+v", m)
	}
	urls := []string{m.StartURL}
	for _, s := range m.Shortcuts {
		urls = append(urls, s.URL)
	}
	for _, u := range urls {
		if rec := f.do(t, "admin", http.MethodGet, u, ""); rec.Code >= 400 {
			t.Errorf("%s: %d", u, rec.Code)
		}
	}
	// Chrome needs a 192 and a 512 icon to install; Android a maskable one.
	have := map[string]bool{}
	for _, ic := range m.Icons {
		img, err := png.DecodeConfig(f.do(t, "", http.MethodGet, ic.Src, "").Body)
		if err != nil {
			t.Fatalf("%s: %v", ic.Src, err)
		}
		if size := strconv.Itoa(img.Width) + "x" + strconv.Itoa(img.Height); size != ic.Sizes || ic.Type != "image/png" {
			t.Errorf("%s is a %s image, declared %s %s", ic.Src, size, ic.Sizes, ic.Type)
		}
		have[ic.Purpose+" "+ic.Sizes] = true
	}
	for _, want := range []string{"any 192x192", "any 512x512", "maskable 512x512"} {
		if !have[want] {
			t.Errorf("no %s icon", want)
		}
	}
}

// Every page links the manifest and is allowed by its own policy to load it,
// the sign-in page included.
func TestPagesLinkTheManifest(t *testing.T) {
	f := newTeamFixture(t)
	for path, token := range map[string]string{"/login": "", "/?range=all": "admin", "/limits": "admin", "/session?uid=none": "admin"} {
		rec := f.do(t, token, http.MethodGet, path, "")
		body := rec.Body.String()
		for _, want := range []string{`rel="manifest" href="/manifest.webmanifest"`, `rel="apple-touch-icon" href="/apple-touch-icon.png"`, `name="theme-color"`} {
			if !strings.Contains(body, want) {
				t.Errorf("%s has no %s", path, want)
			}
		}
		if csp := rec.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "manifest-src 'self'") {
			t.Errorf("%s: CSP %q blocks the manifest", path, csp)
		}
	}
}

// The browser's bars must match the page in both themes.
func TestThemeColorsMatchTheStylesheet(t *testing.T) {
	css := readAsset(t, assets, "assets/dashboard.css")
	js := readAsset(t, assets, "assets/theme.js")
	found := regexp.MustCompile(`--bg-primary: (#[0-9a-f]{6});`).FindAllStringSubmatch(css, -1)
	if len(found) != 2 {
		t.Fatalf("%d --bg-primary definitions, want dark and light", len(found))
	}
	for i, theme := range []string{"dark", "light"} {
		if want := theme + ": '" + found[i][1] + "'"; !strings.Contains(js, want) {
			t.Errorf("theme.js has no %q", want)
		}
	}
	for _, name := range []string{"assets/manifest.webmanifest"} {
		if !strings.Contains(readAsset(t, assets, name), `"theme_color": "`+found[0][1]+`"`) {
			t.Errorf("%s: theme_color is not the default theme's background", name)
		}
	}
}

func TestLimitsPageShowsTightestFirst(t *testing.T) {
	f := newTeamFixture(t)
	phoneLimits(t, f)
	body := f.do(t, "alice", http.MethodGet, "/limits", "").Body.String()
	at := -1
	for _, want := range []string{"100%", "85%", "42%", "unlimited"} {
		i := strings.Index(body, want)
		if i <= at {
			t.Fatalf("%q at %d, after %d: not tightest first", want, i, at)
		}
		at = i
	}
	if !strings.Contains(body, "Claude &lt;Pro&gt;") || strings.Contains(body, "<Pro>") {
		t.Error("account name is not escaped")
	}
	if !strings.Contains(body, "Resets in 1d 6h") {
		t.Error("no reset time")
	}
}

// The page's spend is the dashboard's Today card, not a second calculation.
func TestLimitsPageSpendMatchesTheDashboard(t *testing.T) {
	srv, st := newTestServer(t)
	now := srv.Generated()
	spend(t, st, "today", "/w/a", now.Add(-time.Minute), 1234.5)
	spend(t, st, "yesterday", "/w/a", now.AddDate(0, 0, -1).Add(-time.Minute), 1000)
	card := regexp.MustCompile(`(?s)burn-label">Today</div>\s*<div class="burn-value">([^<]+)</div>\s*<div class="burn-delta ([^"]+)">([^<]+)<`).
		FindStringSubmatch(get(t, srv, "/?range=30d").Body.String())
	if card == nil {
		t.Fatal("no Today card on the dashboard")
	}
	body := get(t, srv, "/limits").Body.String()
	if card[1] != "$1,234.50" || !strings.Contains(body, `phone-spend">`+card[1]+"<") || !strings.Contains(body, `burn-delta `+card[2]+`">`+card[3]+"<") {
		t.Errorf("dashboard says %q, the limits page:\n%s", card[1:], body)
	}
}

func TestLimitsPageNeedsAReader(t *testing.T) {
	f := newTeamFixture(t)
	phoneLimits(t, f)
	for _, token := range []string{"", "alice-push"} {
		rec := f.do(t, token, http.MethodGet, "/limits", "")
		if rec.Code != http.StatusUnauthorized || strings.Contains(rec.Body.String(), "85%") {
			t.Errorf("token %q: %d", token, rec.Code)
		}
	}
	rec := f.do(t, "alice", http.MethodGet, "/limits", "")
	if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("reader: %d, Cache-Control %q", rec.Code, rec.Header().Get("Cache-Control"))
	}
	if rec := f.do(t, "alice", http.MethodGet, "/limits?developer=carol", ""); rec.Code != http.StatusForbidden {
		t.Errorf("a private developer's filter: %d, want 403", rec.Code)
	}
}

func TestBrowserPhoneWidths(t *testing.T) {
	f := newTeamFixture(t)
	phoneLimits(t, f)
	small := WithAuthConfig(AuthConfig{}, f.srv.Handler())
	dash := browserServer(t)
	for _, width := range []int{360, 400} {
		for _, path := range []string{"/limits", "/?view=overview", "/?view=sessions", "/?view=planning", "/?view=system"} {
			h := dash
			if path == "/limits" {
				h = small
			}
			var got struct {
				Over   int
				Search float64
				Meta   string
				Bg     string
			}
			probe(t, h, width, path, `
				win.document.getElementById('theme-toggle').click();
				const s = doc.querySelector('.table-search');
				return {
				  Over: doc.documentElement.scrollWidth - doc.documentElement.clientWidth,
				  Search: s ? s.getBoundingClientRect().height : 0,
				  Meta: doc.querySelector('meta[name="theme-color"]').content,
				  Bg: win.getComputedStyle(doc.body).backgroundColor,
				};`, &got)
			if got.Over > 0 {
				t.Errorf("%s scrolls sideways by %dpx at %dpx", path, got.Over, width)
			}
			if got.Search > 60 {
				t.Errorf("%s: the search box is %.0fpx tall at %dpx", path, got.Search, width)
			}
			if got.Meta != "#f6f8fa" || got.Bg != "rgb(246, 248, 250)" {
				t.Errorf("%s light theme: bar %s, page %s", path, got.Meta, got.Bg)
			}
		}
	}
}

// A dropped connection keeps the figures and says how old they are; it must not
// replace them with an error page.
func TestBrowserLimitsPageOffline(t *testing.T) {
	f := newTeamFixture(t)
	phoneLimits(t, f)
	var got struct {
		Fresh, Offline, Back bool
		Note                 string
		Rows                 int
	}
	probe(t, f.srv.Handler(), 390, "/limits", `
		const note = doc.getElementById('phone-stale'), btn = doc.getElementById('phone-refresh');
		const real = win.fetch, out = {};
		btn.click(); await sleep(500);
		out.Fresh = note.hidden;
		win.fetch = () => Promise.reject(new Error('offline'));
		btn.click(); await sleep(50);
		out.Offline = !note.hidden; out.Note = note.textContent;
		out.Rows = doc.querySelectorAll('.phone-limit').length;
		win.fetch = real;
		btn.click(); await sleep(500);
		out.Back = note.hidden;
		return out;`, &got)
	if !got.Fresh || !got.Offline || !got.Back || got.Rows != 4 || !strings.Contains(got.Note, f.srv.Generated().Local().Format("15:04")) {
		t.Errorf("%+v", got)
	}
}

// ---------------------------------------------------------------- icons

// brandIcons are the PNG icons, drawn from docs/brand. "any" is the app icon as
// it is. The others fill the square, because the phone cuts its own shape: iOS
// rounds the corners, and Android may cut a circle of 80% of the width, so the
// maskable mark is smaller.
var brandIcons = []struct {
	asset string
	size  int
	svg   string
	scale float64 // of the mark, on a full square; 0 draws the file as it is
}{
	{"icon-192.png", 192, "dashd-icon.svg", 0},
	{"icon-512.png", 512, "dashd-icon.svg", 0},
	{"icon-maskable-512.png", 512, "dashd-icon.svg", 0.8},
	{"apple-touch-icon.png", 180, "dashd-icon.svg", 1},
}

// The committed PNGs must be what the brand mark draws. After changing the mark:
//
//	DASHD_UPDATE_ICONS=1 go test ./internal/web -run TestIconsMatchTheBrandMark
//
// Pixels are compared, not bytes, with room for an edge sample or two:
// compression differs between Go versions and floating point between processors.
func TestIconsMatchTheBrandMark(t *testing.T) {
	for _, ic := range brandIcons {
		svg, err := os.ReadFile("../../docs/brand/" + ic.svg)
		if err != nil {
			t.Fatal(err)
		}
		shapes := parseBrandSVG(t, svg)
		if ic.scale > 0 {
			tile := shapes[0]
			tile.rx = 0
			// The rest is the mark; shrink it about the centre.
			rest := append([]brandShape(nil), shapes[1:]...)
			for i := range rest {
				rest[i].k *= ic.scale
				rest[i].tx = 32 + (rest[i].tx-32)*ic.scale
				rest[i].ty = 32 + (rest[i].ty-32)*ic.scale
			}
			shapes = append([]brandShape{tile}, rest...)
		}
		want := drawBrand(shapes, ic.size)
		path := "assets/" + ic.asset
		if os.Getenv("DASHD_UPDATE_ICONS") != "" {
			var buf bytes.Buffer
			if err := (&png.Encoder{CompressionLevel: png.BestCompression}).Encode(&buf, want); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
				t.Fatal(err)
			}
			continue
		}
		data, err := assets.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if len(data) > 40<<10 {
			t.Errorf("%s is %d bytes", path, len(data))
		}
		got, err := png.Decode(bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		if got.Bounds() != want.Bounds() {
			t.Fatalf("%s is %v, want %v", path, got.Bounds(), want.Bounds())
		}
		off := 0
		for y := 0; y < ic.size; y++ {
			for x := 0; x < ic.size; x++ {
				a := color.NRGBAModel.Convert(got.At(x, y)).(color.NRGBA)
				b := want.NRGBAAt(x, y)
				for _, d := range []int{int(a.R) - int(b.R), int(a.G) - int(b.G), int(a.B) - int(b.B), int(a.A) - int(b.A)} {
					if d > 40 || d < -40 {
						off++
						break
					}
				}
			}
		}
		if off > 0 {
			t.Errorf("%s differs from docs/brand/%s in %d pixels; see this test's comment to redraw it", path, ic.svg, off)
		}
	}
}

// brandShape is one shape of the mark, and the transform it is drawn under:
// a point p is drawn at (tx, ty) + k*p.
type brandShape struct {
	kind         string // rect, circle, arc, line
	x, y, w, h   float64
	rx           float64
	r            float64 // circle and arc radius
	x2, y2       float64
	start, sweep float64 // arc, radians
	stroke       float64 // 0 fills
	c            color.NRGBA
	tx, ty, k    float64
}

var (
	brandTransformRe = regexp.MustCompile(`^translate\(([\d.]+) ([\d.]+)\) scale\(([\d.]+)\)$`)
	brandArcRe       = regexp.MustCompile(`^M([\d.]+) ([\d.]+) A([\d.]+) ([\d.]+) 0 ([01]) 1 ([\d.]+) ([\d.]+)$`)
)

// parseBrandSVG reads the few SVG elements the mark is made of, and fails on
// any other rather than leaving it out of the icons.
func parseBrandSVG(t *testing.T, data []byte) []brandShape {
	t.Helper()
	num := func(s string) float64 {
		if s == "" {
			return 0
		}
		v, err := strconv.ParseFloat(s, 64)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	var out []brandShape
	tx, ty, k := 0.0, 0.0, 1.0
	dec := xml.NewDecoder(bytes.NewReader(data))
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			return out
		}
		if err != nil {
			t.Fatal(err)
		}
		if end, ok := tok.(xml.EndElement); ok && end.Name.Local == "g" {
			tx, ty, k = 0, 0, 1
		}
		el, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		a := map[string]string{}
		for _, at := range el.Attr {
			a[at.Name.Local] = at.Value
		}
		s := brandShape{kind: el.Name.Local, tx: tx, ty: ty, k: k, stroke: num(a["stroke-width"])}
		paint := a["fill"]
		if s.stroke > 0 {
			paint = a["stroke"]
		}
		switch s.kind {
		case "svg":
			if a["viewBox"] != "0 0 64 64" {
				t.Fatalf("viewBox %q", a["viewBox"])
			}
			continue
		case "g":
			m := brandTransformRe.FindStringSubmatch(a["transform"])
			if m == nil {
				t.Fatalf("transform %q", a["transform"])
			}
			tx, ty, k = num(m[1]), num(m[2]), num(m[3])
			continue
		case "rect":
			s.x, s.y, s.w, s.h, s.rx = num(a["x"]), num(a["y"]), num(a["width"]), num(a["height"]), num(a["rx"])
		case "circle":
			s.x, s.y, s.r = num(a["cx"]), num(a["cy"]), num(a["r"])
		case "line":
			s.x, s.y, s.x2, s.y2 = num(a["x1"]), num(a["y1"]), num(a["x2"]), num(a["y2"])
		case "path":
			m := brandArcRe.FindStringSubmatch(a["d"])
			if m == nil || m[3] != m[4] {
				t.Fatalf("path %q", a["d"])
			}
			// The centre is on the chord's perpendicular bisector: to the right
			// of the chord for a small clockwise arc, to the left for a large one.
			x1, y1, x2, y2 := num(m[1]), num(m[2]), num(m[6]), num(m[7])
			s.kind, s.r = "arc", num(m[3])
			half := math.Hypot(x2-x1, y2-y1) / 2
			off := math.Sqrt(math.Max(0, s.r*s.r-half*half)) / (2 * half)
			if m[5] == "1" {
				off = -off
			}
			s.x = (x1+x2)/2 - (y2-y1)*off
			s.y = (y1+y2)/2 + (x2-x1)*off
			s.start = math.Atan2(y1-s.y, x1-s.x)
			s.sweep = math.Mod(math.Atan2(y2-s.y, x2-s.x)-s.start+4*math.Pi, 2*math.Pi)
		default:
			t.Fatalf("the mark has a <%s>, which the icons cannot draw", s.kind)
		}
		rgb, err := strconv.ParseUint(strings.TrimPrefix(paint, "#"), 16, 32)
		if err != nil || len(paint) != 7 {
			t.Fatalf("<%s> colour %q", s.kind, paint)
		}
		s.c = color.NRGBA{uint8(rgb >> 16), uint8(rgb >> 8), uint8(rgb), 255}
		if o := a["stroke-opacity"]; o != "" {
			s.c.A = uint8(math.Round(num(o) * 255))
		}
		out = append(out, s)
	}
}

// contains reports whether a point in the 64-unit space is inside the shape.
func (s brandShape) contains(px, py float64) bool {
	x, y := (px-s.tx)/s.k, (py-s.ty)/s.k
	switch s.kind {
	case "rect":
		dx := math.Max(math.Max(s.x+s.rx-x, x-(s.x+s.w-s.rx)), 0)
		dy := math.Max(math.Max(s.y+s.rx-y, y-(s.y+s.h-s.rx)), 0)
		return math.Hypot(dx, dy) <= s.rx
	case "circle":
		d := math.Hypot(x-s.x, y-s.y)
		if s.stroke > 0 {
			return math.Abs(d-s.r) <= s.stroke/2
		}
		return d <= s.r
	case "arc": // round caps
		ang := math.Mod(math.Atan2(y-s.y, x-s.x)-s.start+4*math.Pi, 2*math.Pi)
		if ang <= s.sweep {
			return math.Abs(math.Hypot(x-s.x, y-s.y)-s.r) <= s.stroke/2
		}
		for _, end := range []float64{s.start, s.start + s.sweep} {
			if math.Hypot(x-s.x-s.r*math.Cos(end), y-s.y-s.r*math.Sin(end)) <= s.stroke/2 {
				return true
			}
		}
		return false
	default: // line, round caps
		dx, dy := s.x2-s.x, s.y2-s.y
		f := math.Max(0, math.Min(1, ((x-s.x)*dx+(y-s.y)*dy)/(dx*dx+dy*dy)))
		return math.Hypot(x-s.x-f*dx, y-s.y-f*dy) <= s.stroke/2
	}
}

// drawBrand draws the shapes, averaging 16 samples a pixel for smooth edges.
func drawBrand(shapes []brandShape, size int) *image.NRGBA {
	const n = 4
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	unit := 64 / float64(size)
	for py := 0; py < size; py++ {
		for px := 0; px < size; px++ {
			var r, g, b, a float64 // premultiplied
			for i := 0; i < n*n; i++ {
				x := (float64(px) + (float64(i%n)+0.5)/n) * unit
				y := (float64(py) + (float64(i/n)+0.5)/n) * unit
				var sr, sg, sb, sa float64
				for _, s := range shapes {
					if !s.contains(x, y) {
						continue
					}
					o := float64(s.c.A) / 255
					sr = float64(s.c.R)*o + sr*(1-o)
					sg = float64(s.c.G)*o + sg*(1-o)
					sb = float64(s.c.B)*o + sb*(1-o)
					sa = o + sa*(1-o)
				}
				r, g, b, a = r+sr, g+sg, b+sb, a+sa
			}
			if a == 0 {
				continue
			}
			img.SetNRGBA(px, py, color.NRGBA{uint8(math.Round(r / a)), uint8(math.Round(g / a)),
				uint8(math.Round(b / a)), uint8(math.Round(a / (n * n) * 255))})
		}
	}
	return img
}

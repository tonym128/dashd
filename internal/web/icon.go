package web

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"html/template"
	"math"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/tonym128/dashd/internal/limits"
)

// The website icon matches the tray app's mark (tray/icon.go, tray/status.go):
// dashd's lowercase d whose bowl is a gauge. The arc fills to the tightest
// active limit window's percentage and takes its level colour: green below
// 80%, amber from 80%, red from 100%, and grey when status cannot be read.

type iconLevel string

const (
	iconLevelUnknown iconLevel = "unknown"
	iconLevelOK      iconLevel = "ok"
	iconLevelWarn    iconLevel = "warn"
	iconLevelOver    iconLevel = "over"
)

var iconLevelColors = map[iconLevel]string{
	iconLevelUnknown: "#8A8F99",
	iconLevelOK:      "#2FBF71",
	iconLevelWarn:    "#F5A524",
	iconLevelOver:    "#F0524A",
}

const (
	// iconSpentFor matches tray/status.go: a spent window that takes longer
	// than a day to reset leaves the icon to the remaining windows so a used-up
	// weekly quota does not keep the icon red for days.
	iconSpentFor  = 24 * time.Hour
	iconBrandFill = 0.85

	iconGaugeX     = 27.0
	iconGaugeY     = 38.0
	iconGaugeR     = 15.0
	iconNeedleLen  = 7.5
	iconMeterStart = 135.0
	iconMeterSweep = 270.0
)

// iconState describes the usage gauge shown in the favicon and topbar brand.
type iconState struct {
	Level   iconLevel `json:"level"`
	HasPct  bool      `json:"hasPct"`
	Percent float64   `json:"percent"`
	Fill    float64   `json:"fill"`
	Color   string    `json:"color"`
	Title   string    `json:"title"`
}

func iconStateUnknown() iconState {
	return iconState{
		Level: iconLevelUnknown,
		Fill:  iconBrandFill,
		Color: iconLevelColors[iconLevelUnknown],
		Title: "dashd",
	}
}

type iconWindow struct {
	name  string
	pct   float64
	reset time.Time
}

func (w iconWindow) countsForIcon(now time.Time) bool {
	return w.pct < 100 || w.reset.IsZero() || w.reset.Sub(now) <= iconSpentFor
}

// iconStateFromLimits selects the tightest counting limit window using the same
// rules as the taskbar tray icon.
func iconStateFromLimits(statuses []limits.Status, now time.Time) iconState {
	var windows []iconWindow
	for _, st := range statuses {
		pct, reset, _, ok := limitReading(st)
		if !ok {
			continue
		}
		windows = append(windows, iconWindow{
			name:  st.Account + " " + st.Window,
			pct:   pct,
			reset: reset,
		})
	}
	sort.SliceStable(windows, func(i, j int) bool { return windows[i].pct > windows[j].pct })
	for _, w := range windows {
		if !w.countsForIcon(now) {
			continue
		}
		lvl := iconLevelOK
		switch {
		case w.pct >= 100:
			lvl = iconLevelOver
		case w.pct >= 80:
			lvl = iconLevelWarn
		}
		title := fmt.Sprintf("%s: %.0f%%", w.name, w.pct)
		if !w.reset.IsZero() {
			title += ", resets " + untilText(w.reset, now)
		}
		return iconState{
			Level:   lvl,
			HasPct:  true,
			Percent: w.pct,
			Fill:    math.Max(0, math.Min(1, w.pct/100)),
			Color:   iconLevelColors[lvl],
			Title:   title,
		}
	}
	return iconState{
		Level: iconLevelOK,
		Fill:  iconBrandFill,
		Color: iconLevelColors[iconLevelOK],
		Title: "dashd",
	}
}

func iconGaugeParts(fill float64, color string) (arc string, nx, ny float64) {
	fill = math.Max(0, math.Min(1, fill))
	startRad := iconMeterStart * math.Pi / 180
	sweep := iconMeterSweep * fill
	endRad := (iconMeterStart + sweep) * math.Pi / 180

	x1 := iconGaugeX + iconGaugeR*math.Cos(startRad)
	y1 := iconGaugeY + iconGaugeR*math.Sin(startRad)
	x2 := iconGaugeX + iconGaugeR*math.Cos(endRad)
	y2 := iconGaugeY + iconGaugeR*math.Sin(endRad)
	nx = iconGaugeX + iconNeedleLen*math.Cos(endRad)
	ny = iconGaugeY + iconNeedleLen*math.Sin(endRad)

	if fill > 0 {
		if sweep < 0.5 {
			arc = fmt.Sprintf(`<circle cx="%.2f" cy="%.2f" r="4" fill="%s"/>`, x1, y1, color)
		} else {
			large := 0
			if sweep > 180 {
				large = 1
			}
			arc = fmt.Sprintf(`<path d="M%.2f %.2f A15 15 0 %d 1 %.2f %.2f" fill="none" stroke="%s" stroke-width="8" stroke-linecap="round"/>`,
				x1, y1, large, x2, y2, color)
		}
	}
	return arc, nx, ny
}

// renderFaviconSVG returns the dark rounded-tile icon SVG used as the browser
// tab favicon, matching tray/icon.go and docs/brand/dashd-icon.svg.
func renderFaviconSVG(st iconState) []byte {
	color := st.Color
	if color == "" {
		color = iconLevelColors[iconLevelOK]
	}
	arc, nx, ny := iconGaugeParts(st.Fill, color)
	return []byte(fmt.Sprintf(
		`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 64 64" width="64" height="64" role="img" aria-label="dashd">`+"\n"+
			`<rect width="64" height="64" rx="14" fill="#111318"/>`+"\n"+
			`<g transform="translate(6.4 6.4) scale(0.8)">`+
			`<rect x="44" y="6" width="10" height="52" rx="5" fill="#ECEFF4"/>`+
			`<circle cx="27" cy="38" r="15" fill="none" stroke="#ECEFF4" stroke-opacity="0.22" stroke-width="8"/>`+
			`%s`+
			`<line x1="27" y1="38" x2="%.2f" y2="%.2f" stroke="#ECEFF4" stroke-width="4" stroke-linecap="round"/>`+
			`<circle cx="27" cy="38" r="3.5" fill="#ECEFF4"/>`+
			`</g>`+"\n"+
			`</svg>`,
		arc, nx, ny,
	))
}

// renderBrandMarkSVG returns the inline mark SVG for the dashboard topbar,
// using currentColor for the ink so it works in both light and dark themes.
func renderBrandMarkSVG(st iconState) template.HTML {
	color := st.Color
	if color == "" {
		color = iconLevelColors[iconLevelOK]
	}
	arc, nx, ny := iconGaugeParts(st.Fill, color)
	return template.HTML(fmt.Sprintf(
		`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 64 64" aria-hidden="true">`+
			`<rect x="44" y="6" width="10" height="52" rx="5" fill="currentColor"/>`+
			`<circle cx="27" cy="38" r="15" fill="none" stroke="currentColor" stroke-opacity="0.22" stroke-width="8"/>`+
			`%s`+
			`<line x1="27" y1="38" x2="%.2f" y2="%.2f" stroke="currentColor" stroke-width="4" stroke-linecap="round"/>`+
			`<circle cx="27" cy="38" r="3.5" fill="currentColor"/>`+
			`</svg>`,
		arc, nx, ny,
	))
}

func serveFaviconBytes(w http.ResponseWriter, r *http.Request, data []byte, private bool) {
	sum := sha256.Sum256(data)
	tag := `"` + hex.EncodeToString(sum[:12]) + `"`
	w.Header().Set("Content-Type", "image/svg+xml")
	if private {
		w.Header().Set("Cache-Control", "private, no-cache")
	} else {
		w.Header().Set("Cache-Control", "no-cache")
	}
	w.Header().Set("Vary", "Cookie, Authorization")
	w.Header().Set("ETag", tag)
	if strings.Contains(r.Header.Get("If-None-Match"), tag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.Write(data)
}

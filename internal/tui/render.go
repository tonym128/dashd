package tui

import (
	"fmt"
	"math"
	"strings"
	"time"
	"unicode/utf8"
)

// State is what the person has chosen: the period, the table and how far
// down it they have scrolled.
type State struct {
	Period int
	View   View
	Scroll int
	// Source names where the data comes from, for the title line.
	Source string
	// Loading is set while a fetch is under way; Err is the last failure.
	Loading bool
	Err     string
	Color   bool
}

const (
	esc      = "\x1b["
	bold     = esc + "1m"
	dim      = esc + "2m"
	reverse  = esc + "7m"
	red      = esc + "31m"
	green    = esc + "32m"
	yellow   = esc + "33m"
	cyan     = esc + "36m"
	reset    = esc + "0m"
	clearEOL = esc + "K"
)

// style wraps s in an escape sequence when colour is on.
func (st State) style(code, s string) string {
	if !st.Color || s == "" {
		return s
	}
	return code + s + reset
}

// fit pads or cuts s to exactly w columns. Every rune counts as one
// column, which is right for the names and figures shown here.
func fit(s string, w int, right bool) string {
	n := utf8.RuneCountInString(s)
	if n > w {
		if w <= 1 {
			return string([]rune(s)[:max(w, 0)])
		}
		return string([]rune(s)[:w-1]) + "…"
	}
	pad := strings.Repeat(" ", w-n)
	if right {
		return pad + s
	}
	return s + pad
}

// cut shortens s to at most w columns without padding.
func cut(s string, w int) string {
	if utf8.RuneCountInString(s) <= w {
		return s
	}
	return fit(s, w, false)
}

var sparks = []rune("▁▂▃▄▅▆▇█")

// Sparkline draws values as block characters, at most w of them; with more
// values than room, it keeps the latest.
func Sparkline(values []float64, w int) string {
	if len(values) > w {
		values = values[len(values)-w:]
	}
	var top float64
	for _, v := range values {
		top = math.Max(top, v)
	}
	var b strings.Builder
	for _, v := range values {
		i := 0
		if top > 0 {
			i = int(math.Round(v / top * float64(len(sparks)-1)))
		}
		b.WriteRune(sparks[i])
	}
	return b.String()
}

// bar draws share (0 to 1) as a bar w columns wide.
func bar(share float64, w int) string {
	if w <= 0 {
		return ""
	}
	eighths := int(math.Round(math.Max(0, math.Min(1, share)) * float64(w*8)))
	full, part := eighths/8, eighths%8
	s := strings.Repeat("█", full)
	if part > 0 {
		s += string([]rune("▏▎▍▌▋▊▉")[part-1])
	}
	return s
}

// visibleRows is how many table rows fit in a screen h lines tall, given
// the lines Render puts around the table.
func visibleRows(d Data, h int) int {
	return max(h-chromeLines(d), 1)
}

func chromeLines(d Data) int {
	n := 7 // title, burn, totals, daily, blank, tabs, header
	n += len(d.Limits)
	n += 2 // blank and help
	return n
}

// Render draws one frame, w columns by h lines, as lines without a final
// newline. It is a pure function of its arguments, so it can be tested
// without a terminal.
func Render(st State, d Data, w, h int) []string {
	w = max(w, 20)
	var lines []string
	add := func(s string) { lines = append(lines, s) }

	period := Periods[st.Period]
	title := st.style(bold, "dashd top") + " · " + st.style(cyan, period.Label)
	if st.Source != "" {
		title += " · " + st.Source
	}
	status := ""
	switch {
	case st.Loading:
		status = "loading…"
	case st.Err != "":
		status = st.style(red, "error: "+cut(st.Err, w/2))
	case !d.FetchedAt.IsZero():
		status = "updated " + d.FetchedAt.Format("15:04:05")
	}
	add(spread(title, status, w))

	// The burn line: each figure with its change, as many as fit.
	var parts []string
	for _, b := range d.Burn {
		delta := b.Delta
		switch {
		case b.Up:
			delta = st.style(red, delta)
		case b.Down:
			delta = st.style(green, delta)
		default:
			delta = st.style(dim, delta)
		}
		parts = append(parts, b.Label+" "+st.style(bold, b.Value)+" "+delta)
	}
	add(joinFit(parts, "   ", w))

	totals := fmt.Sprintf("%s spend · %s calls · %s sessions · %s tokens",
		st.style(bold, Money(d.Cost)), Count(d.Calls), Count(d.Sessions), Count(d.Tokens))
	if d.HasCache {
		totals += fmt.Sprintf(" · cache hit %.0f%%", d.CacheHit)
	}
	if d.Unpriced > 0 {
		totals += " · " + st.style(yellow, Count(d.Unpriced)+" unpriced")
	}
	add(totals)

	daily := "Daily "
	if len(d.Daily) > 0 {
		room := max(w-len(daily)-26, 5)
		daily += st.style(cyan, Sparkline(d.Daily, room))
		if d.DailyFrom != "" {
			daily += st.style(dim, "  "+d.DailyFrom+" to "+d.DailyTo)
		}
	} else {
		daily += st.style(dim, "no spend in this period")
	}
	add(daily)

	for _, l := range d.Limits {
		line := "Limit " + l.Name + " "
		if l.HasPct {
			col := green
			switch {
			case l.Over || l.Percent >= 100:
				col = red
			case l.Percent >= 80:
				col = yellow
			}
			line += st.style(col, bar(l.Percent/100, 20)+fmt.Sprintf(" %.0f%%", l.Percent))
		} else {
			line += l.Detail
		}
		if !l.Reset.IsZero() {
			line += st.style(dim, " · resets "+until(l.Reset, d.FetchedAt))
		}
		add(line)
	}
	add("")

	var tabs []string
	for v := View(0); v < viewCount; v++ {
		label := fmt.Sprintf(" %d %s ", v+1, v)
		if v == st.View {
			label = st.style(reverse+bold, label)
		}
		tabs = append(tabs, label)
	}
	add(strings.Join(tabs, ""))

	t := d.Tables[st.View]
	rows := visibleRows(d, h)
	lines = append(lines, renderTable(st, t, w, rows)...)
	for len(lines) < h-2 {
		add("")
	}
	add("")
	help := "←/→ period · tab or 1-6 table · ↑/↓ scroll · r refresh · q quit"
	if n := len(t.Rows); n > rows {
		help = fmt.Sprintf("rows %d-%d of %d · ", st.Scroll+1, min(st.Scroll+rows, n), n) + help
	}
	add(st.style(dim, cut(help, w)))
	for i, l := range lines {
		lines[i] = cutVisible(l, w) + clearEOL
	}
	return lines
}

// cutVisible shortens s to w visible columns, keeping its escape sequences
// and closing any style it cut through, so a long line never wraps and
// pushes the frame down.
func cutVisible(s string, w int) string {
	if visibleLen(s) <= w {
		return s
	}
	var b strings.Builder
	n, inEsc, styled := 0, false, false
	for _, r := range s {
		switch {
		case inEsc:
			b.WriteRune(r)
			if r >= '@' && r <= '~' && r != '[' {
				inEsc = false
			}
			continue
		case r == '\x1b':
			inEsc, styled = true, true
			b.WriteRune(r)
			continue
		}
		if n == w {
			break
		}
		b.WriteRune(r)
		n++
	}
	if styled {
		b.WriteString(reset)
	}
	return b.String()
}

// renderTable lays a table out in w columns: the first column takes what
// the others leave, and a bar of each row's share fills any room after.
func renderTable(st State, t Table, w, rows int) []string {
	if len(t.Headers) == 0 {
		return []string{""}
	}
	n := len(t.Headers)
	widths := make([]int, n)
	for i, hd := range t.Headers {
		widths[i] = utf8.RuneCountInString(hd)
	}
	for _, r := range t.Rows {
		for i := 1; i < n && i < len(r); i++ {
			widths[i] = max(widths[i], utf8.RuneCountInString(r[i]))
		}
	}
	// Columns after the first are capped, so a long model list cannot push
	// the figures off the screen.
	for i := 1; i < n; i++ {
		widths[i] = min(widths[i], 24)
	}
	const gap = 2
	rest := 0
	for i := 1; i < n; i++ {
		rest += widths[i] + gap
	}
	// Drop columns from the right until the first has at least 16.
	for n > 2 && w-rest < 16 {
		n--
		rest -= widths[n] + gap
	}
	first := 0
	for _, r := range t.Rows {
		first = max(first, utf8.RuneCountInString(r[0]))
	}
	first = min(max(first, utf8.RuneCountInString(t.Headers[0])), max(w-rest, 8))
	barW := 0
	if len(t.Share) > 0 {
		barW = min(w-rest-first-gap, 20)
	}

	line := func(cells []string, share float64, header bool) string {
		var b strings.Builder
		b.WriteString(fit(cells[0], first, false))
		for i := 1; i < n; i++ {
			b.WriteString(strings.Repeat(" ", gap))
			c := ""
			if i < len(cells) {
				c = cells[i]
			}
			b.WriteString(fit(c, widths[i], t.Right[i]))
		}
		s := b.String()
		if header {
			return st.style(bold, s)
		}
		if barW > 0 {
			s += strings.Repeat(" ", gap) + st.style(cyan, bar(share, barW))
		}
		return s
	}

	out := []string{line(t.Headers, 0, true)}
	if len(t.Rows) == 0 {
		return append(out, st.style(dim, "nothing in this period"))
	}
	start := min(st.Scroll, max(len(t.Rows)-rows, 0))
	for i := start; i < len(t.Rows) && i < start+rows; i++ {
		share := 0.0
		if i < len(t.Share) {
			share = t.Share[i]
		}
		out = append(out, line(t.Rows[i], share, false))
	}
	return out
}

// spread puts left at the start of a w-wide line and right at its end.
func spread(left, right string, w int) string {
	gap := w - visibleLen(left) - visibleLen(right)
	if gap < 1 {
		return left + " " + right
	}
	return left + strings.Repeat(" ", gap) + right
}

// joinFit joins as many parts as fit in w visible columns.
func joinFit(parts []string, sep string, w int) string {
	var out string
	for i, p := range parts {
		next := p
		if i > 0 {
			next = out + sep + p
		}
		if visibleLen(next) > w && i > 0 {
			break
		}
		out = next
	}
	return out
}

// visibleLen counts the runes of s that are not part of an escape sequence.
func visibleLen(s string) int {
	n, inEsc := 0, false
	for _, r := range s {
		switch {
		case inEsc:
			if r >= '@' && r <= '~' && r != '[' {
				inEsc = false
			}
		case r == '\x1b':
			inEsc = true
		default:
			n++
		}
	}
	return n
}

func until(t, now time.Time) string {
	d := t.Sub(now)
	switch {
	case d <= 0:
		return "now"
	case d < time.Hour:
		return fmt.Sprintf("in %dm", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("in %dh%02dm", int(d.Hours()), int(d.Minutes())%60)
	}
	return t.Local().Format("Jan 2 15:04")
}

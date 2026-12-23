package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Client reads a dashd server's JSON API with a read token.
type Client struct {
	Base  string
	Token string
	HTTP  *http.Client
}

// line is GET /api/line.
type line struct {
	TodayUSD float64 `json:"today_usd"`
	// Currency is what the server shows amounts in; nil for US dollars.
	Currency *currency `json:"currency"`
	Limit    *struct {
		Account  string    `json:"account"`
		Window   string    `json:"window"`
		Percent  float64   `json:"percent"`
		Reset    time.Time `json:"reset"`
		Provider bool      `json:"provider"`
	} `json:"limit"`
}

// currency is how the server writes amounts, which it sends in US dollars.
type currency struct {
	Symbol  string  `json:"symbol"`
	Rate    float64 `json:"rate"`
	NoCents bool    `json:"no_cents"`
}

// limitsResponse is GET /api/limits.
type limitsResponse struct {
	Windows []struct {
		Account  string    `json:"account"`
		Window   string    `json:"window"`
		Percent  *float64  `json:"percent"`
		Reset    time.Time `json:"reset"`
		Provider *struct {
			Utilization float64   `json:"utilization"`
			ResetsAt    time.Time `json:"resets_at"`
		} `json:"provider"`
	} `json:"windows"`
}

// Limit is one plan-limit window with a known percentage.
type Limit struct {
	Name    string // "Claude Pro 5-hour"
	Percent float64
	Reset   time.Time
}

// spentFor is how long a spent window may take to reset and still count
// toward the icon. A spent 5-hour window should turn it red; a weekly quota
// spent with days to go would keep it red long after the news is useful, so
// it stays in the menu (and was notified) but leaves the icon to the rest.
const spentFor = 24 * time.Hour

// countsForIcon reports whether a window takes part in the icon's colour.
func (l Limit) countsForIcon(now time.Time) bool {
	return l.Percent < 100 || l.Reset.IsZero() || l.Reset.Sub(now) <= spentFor
}

func (l Limit) level() Level {
	switch {
	case l.Percent >= 100:
		return LevelOver
	case l.Percent >= 80:
		return LevelWarn
	}
	return LevelOK
}

func (l Limit) text(now time.Time) string {
	t := fmt.Sprintf("%s: %.0f%%", l.Name, l.Percent)
	if !l.Reset.IsZero() {
		t += ", resets " + resetText(l.Reset, now)
	}
	return t
}

// burnCard is one of GET /api/summary's cost cards.
type burnCard struct {
	Label  string `json:"Label"`
	Value  string `json:"Value"`
	Detail string `json:"Detail"`
	Delta  string `json:"Delta"`
}

// Status is everything the tray shows.
type Status struct {
	Today float64
	// Currency is the server's display currency; the zero value is US dollars.
	Currency currency
	// Periods are the server's cost cards: today, 7 and 30 days, the month.
	Periods []burnCard
	// Limits are every window with a known percentage, tightest first.
	Limits []Limit
	// Limit describes the window the icon shows, or "".
	Limit   string
	Percent float64
	HasPct  bool
	At      time.Time
	Err     error
}

// Level is the icon colour.
type Level int

const (
	LevelUnknown Level = iota
	LevelOK
	LevelWarn
	LevelOver
)

// Level is how close the tightest limit is: amber from 80%, red from 100%.
func (s Status) Level() Level {
	switch {
	case s.Err != nil:
		return LevelUnknown
	case s.HasPct && s.Percent >= 100:
		return LevelOver
	case s.HasPct && s.Percent >= 80:
		return LevelWarn
	}
	return LevelOK
}

func (c *Client) get(ctx context.Context, path string, into any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimSuffix(c.Base, "/")+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "dashd-tray/"+version)
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			return fmt.Errorf("cannot reach %s", c.Base)
		}
		return err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusUnauthorized, http.StatusForbidden:
		return errors.New("the server refused the token: give -read-token-file a read token")
	default:
		return fmt.Errorf("the server answered %s", resp.Status)
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(into)
}

// Fetch reads the current status. A failure is reported in Status.Err.
func (c *Client) Fetch(ctx context.Context, now time.Time) Status {
	st := Status{At: now}
	var l line
	if err := c.get(ctx, "/api/line", &l); err != nil {
		st.Err = err
		return st
	}
	st.Today = l.TodayUSD
	if l.Currency != nil && l.Currency.Rate > 0 {
		st.Currency = *l.Currency
	}
	var lr limitsResponse
	if err := c.get(ctx, "/api/limits", &lr); err == nil {
		for _, w := range lr.Windows {
			lim := Limit{Name: w.Account + " " + w.Window, Reset: w.Reset}
			switch {
			case w.Provider != nil:
				// The provider's figure is the one it enforces.
				lim.Percent = w.Provider.Utilization
				if !w.Provider.ResetsAt.IsZero() {
					lim.Reset = w.Provider.ResetsAt
				}
			case w.Percent != nil:
				lim.Percent = *w.Percent
			default:
				continue
			}
			st.Limits = append(st.Limits, lim)
		}
		sort.SliceStable(st.Limits, func(i, j int) bool { return st.Limits[i].Percent > st.Limits[j].Percent })
		for _, lim := range st.Limits {
			if lim.countsForIcon(now) {
				st.Percent, st.HasPct, st.Limit = lim.Percent, true, lim.text(now)
				break
			}
		}
	} else if l.Limit != nil {
		// An older server, or one that refuses /api/limits: the tightest
		// window from /api/line.
		lim := Limit{Name: l.Limit.Account + " " + l.Limit.Window, Percent: l.Limit.Percent, Reset: l.Limit.Reset}
		st.Limits = []Limit{lim}
		st.Percent, st.HasPct, st.Limit = lim.Percent, true, lim.text(now)
	}
	// The cost cards are a nicety: without them the tray still works.
	var sum struct {
		Burn []burnCard `json:"burn"`
	}
	if err := c.get(ctx, "/api/summary?range=1d", &sum); err == nil {
		st.Periods = sum.Burn
	}
	return st
}

func resetText(t, now time.Time) string {
	t = t.In(now.Location())
	d := t.Sub(now)
	switch {
	case d <= 0:
		return "now"
	case d < time.Hour:
		return fmt.Sprintf("in %dm", int(math.Ceil(d.Minutes())))
	case t.YearDay() == now.YearDay() && t.Year() == now.Year():
		return t.Format("15:04")
	case d < 7*24*time.Hour:
		return t.Format("Mon 15:04")
	}
	return t.Format("Jan 2 15:04")
}

// text writes US dollars in c.
func (c currency) text(usd float64) string {
	if c.Rate <= 0 {
		c = currency{Symbol: "$", Rate: 1}
	}
	v := usd * c.Rate
	digits := 2
	switch {
	case c.NoCents || v >= 1000:
		digits = 0
	case v >= 100:
		digits = 1
	}
	s := strconv.FormatFloat(v, 'f', digits, 64)
	whole, frac, dot := strings.Cut(s, ".")
	for i := len(whole) - 3; i > 0; i -= 3 {
		whole = whole[:i] + "," + whole[i:]
	}
	if dot {
		whole += "." + frac
	}
	return c.Symbol + whole
}

// Title is the short text beside the icon (shown in the macOS menu bar and
// by Linux desktops that support it).
func (s Status) Title() string {
	if s.Err != nil {
		return "dashd ?"
	}
	t := s.Currency.text(s.Today)
	if s.HasPct {
		t += fmt.Sprintf(" · %.0f%%", s.Percent)
	}
	return t
}

// Tooltip is the hover text, the only text Windows shows.
func (s Status) Tooltip() string {
	if s.Err != nil {
		return "dashd: " + s.Err.Error()
	}
	t := "dashd: today " + s.Currency.text(s.Today)
	for _, l := range s.Limits {
		t += "\n" + l.text(s.At)
	}
	return t
}

// Lines are the informational menu entries.
func (s Status) Lines() []string {
	if s.Err != nil {
		return []string{"Not updated: " + s.Err.Error()}
	}
	var out []string
	if len(s.Periods) == 0 {
		out = append(out, "Today: "+s.Currency.text(s.Today))
	}
	for _, p := range s.Periods {
		e := p.Label + ": " + p.Value
		if p.Delta != "" && !strings.HasPrefix(p.Delta, "no ") {
			e += " (" + p.Delta + ")"
		}
		out = append(out, e)
	}
	for _, l := range s.Limits {
		out = append(out, levelDot[l.level()]+" "+l.text(s.At))
	}
	return append(out, "Updated "+s.At.Format("15:04"))
}

// levelDot marks a window's state in the menu, where text has no colour.
var levelDot = map[Level]string{LevelOK: "🟢", LevelWarn: "🟡", LevelOver: "🔴"}

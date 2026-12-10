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
	Limit    *struct {
		Account  string    `json:"account"`
		Window   string    `json:"window"`
		Percent  float64   `json:"percent"`
		Reset    time.Time `json:"reset"`
		Provider bool      `json:"provider"`
	} `json:"limit"`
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
	// Periods are the server's cost cards: today, 7 and 30 days, the month.
	Periods []burnCard
	// Limit describes the window closest to its limit, or "".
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
	if l.Limit != nil {
		st.Percent, st.HasPct = l.Limit.Percent, true
		st.Limit = fmt.Sprintf("%s %s: %.0f%%", l.Limit.Account, l.Limit.Window, l.Limit.Percent)
		if !l.Limit.Reset.IsZero() {
			st.Limit += ", resets " + resetText(l.Limit.Reset, now)
		}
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

func money(v float64) string {
	switch {
	case v >= 1000:
		return fmt.Sprintf("$%.0f", v)
	case v >= 100:
		return fmt.Sprintf("$%.1f", v)
	}
	return fmt.Sprintf("$%.2f", v)
}

// Title is the short text beside the icon (shown in the macOS menu bar and
// by Linux desktops that support it).
func (s Status) Title() string {
	if s.Err != nil {
		return "dashd ?"
	}
	t := money(s.Today)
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
	t := "dashd: today " + money(s.Today)
	if s.Limit != "" {
		t += "\n" + s.Limit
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
		out = append(out, "Today: "+money(s.Today))
	}
	for _, p := range s.Periods {
		e := p.Label + ": " + p.Value
		if p.Delta != "" && !strings.HasPrefix(p.Delta, "no ") {
			e += " (" + p.Delta + ")"
		}
		out = append(out, e)
	}
	if s.Limit != "" {
		out = append(out, "Limit: "+s.Limit)
	}
	return append(out, "Updated "+s.At.Format("15:04"))
}

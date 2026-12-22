package web

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/tonym128/dashd/internal/limits"
	"github.com/tonym128/dashd/internal/line"
	"github.com/tonym128/dashd/internal/notify"
	"github.com/tonym128/dashd/internal/store"
)

// Plan-limit alerts: each window alerts once at each threshold it crosses,
// using the provider's own reading where there is one. A window re-arms when
// its usage falls back below the first threshold by limitRearmGap points,
// which a reset does; the gap keeps a rolling window that hovers around a
// threshold from alerting on every pass.

// DefaultLimitThresholds are the percentages that alert unless configured.
var DefaultLimitThresholds = []float64{80, 95, 100}

const limitRearmGap = 10

// ParseLimitThresholds reads a -limit-alerts value: comma-separated
// percentages, or "off".
func ParseLimitThresholds(v string) ([]float64, error) {
	v = strings.TrimSpace(v)
	if v == "" || v == "off" {
		return nil, nil
	}
	var out []float64
	for _, part := range strings.Split(v, ",") {
		f, err := strconv.ParseFloat(strings.TrimSpace(part), 64)
		if err != nil || f <= 0 || f > 1000 {
			return nil, fmt.Errorf("limit alert threshold %q: want a percentage such as 80", part)
		}
		if len(out) > 0 && f <= out[len(out)-1] {
			return nil, fmt.Errorf("limit alert thresholds must ascend: %s", v)
		}
		out = append(out, f)
	}
	return out, nil
}

// limitReading is the figure an alert is about: the provider's where known.
func limitReading(s limits.Status) (pct float64, reset time.Time, provider, ok bool) {
	if s.Provider != nil {
		reset = s.Reset
		if !s.Provider.ResetsAt.IsZero() {
			reset = s.Provider.ResetsAt
		}
		return s.Provider.Utilization, reset, true, true
	}
	if s.Percent != nil {
		return *s.Percent, s.Reset, false, true
	}
	return 0, time.Time{}, false, false
}

// limitAlerts returns an alert for each window past a threshold, and the keys
// of the windows that have re-armed. Which of the alerts are news depends on
// what each channel last sent, so that is left to the sender.
func limitAlerts(ctx context.Context, st *store.Store, cfg NotifierConfig, now time.Time) (out []alert, rearmed []string, err error) {
	if len(cfg.LimitThresholds) == 0 || len(cfg.Limits.Accounts) == 0 {
		return nil, nil, nil
	}
	statuses, err := st.LimitStatuses(ctx, cfg.Limits, now)
	if err != nil {
		return nil, nil, err
	}
	for _, s := range statuses {
		pct, reset, provider, ok := limitReading(s)
		if !ok {
			continue
		}
		key := "notify.limit." + s.Account + "." + s.Window
		if pct < cfg.LimitThresholds[0]-limitRearmGap {
			// Back well under the first threshold, such as after a reset:
			// the next crossing is news again.
			rearmed = append(rearmed, key)
			continue
		}
		crossed := 0.0
		for _, t := range cfg.LimitThresholds {
			if pct >= t {
				crossed = t
			}
		}
		if crossed == 0 {
			continue
		}
		msg := notify.Message{Severity: notify.Warning, Text: limitAlertText(s, pct, reset, provider, now),
			Title: fmt.Sprintf("dashd: %s %s window is at %.0f%%", s.Account, s.Window, pct)}
		if pct >= 100 {
			msg.Severity = notify.Critical
			msg.Title = fmt.Sprintf("dashd: %s %s window has reached its limit", s.Account, s.Window)
		}
		out = append(out, alert{key: key, mark: strconv.FormatFloat(crossed, 'f', -1, 64), msg: msg,
			heard: func(prev string) bool {
				t, _ := strconv.ParseFloat(prev, 64)
				return crossed <= t
			}})
	}
	return out, rearmed, nil
}

func limitAlertText(s limits.Status, pct float64, reset time.Time, provider bool, now time.Time) string {
	icon, what := "⚠️", fmt.Sprintf("is at %.0f%%", pct)
	if pct >= 100 {
		icon, what = "🛑", fmt.Sprintf("has reached its limit (%.0f%%)", pct)
	}
	text := fmt.Sprintf("%s dashd: %s %s window %s", icon, s.Account, s.Window, what)
	if provider {
		text += " by the provider's own reading"
	}
	if reset.After(now) {
		text += ", resets in " + line.Duration(reset.Sub(now))
	}
	if s.LimitAt != nil && pct < 100 && s.LimitAt.After(now) {
		text += "; at this pace it reaches the limit in " + line.Duration(s.LimitAt.Sub(now))
	}
	return text + "."
}

package main

import (
	"encoding/json"
	"fmt"
	"io"
	"text/tabwriter"

	"github.com/tonym128/dashd/internal/money"
)

// printAnalytics writes the session-analytics document as indented JSON with
// -json, or as short tables. It reads the document generically so a local
// build and one fetched from a server print the same way.
func printAnalytics(o options, doc map[string]any, out io.Writer) error {
	// Round-trip through JSON so the local document (typed values) and a
	// remote one (decoded maps) have the same shape.
	raw, err := json.Marshal(doc)
	if err != nil {
		return err
	}
	if o.jsonOut {
		var v any
		_ = json.Unmarshal(raw, &v)
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(v)
	}
	var d struct {
		Subagents []struct {
			Name     string  `json:"name"`
			Sessions int     `json:"sessions"`
			Calls    int     `json:"calls"`
			Cost     float64 `json:"cost"`
			Pct      float64 `json:"pct"`
		} `json:"subagents"`
		Tools []struct {
			Tool  string  `json:"tool"`
			Calls int     `json:"calls"`
			Avg   float64 `json:"avg_followup"`
			Max   float64 `json:"max_followup"`
		} `json:"tools"`
		Efficiency struct {
			CacheHit   float64 `json:"cache_hit_pct"`
			Savings    float64 `json:"cache_savings_usd"`
			Per1K      float64 `json:"cost_per_1k_output"`
			AvgContext float64 `json:"avg_context_tokens"`
		} `json:"efficiency"`
		Session *struct {
			UID     string `json:"uid"`
			Context struct {
				Peak        int64   `json:"peak_tokens"`
				Limit       int     `json:"limit_tokens"`
				PeakShare   float64 `json:"peak_limit_share"`
				NearLimit   int     `json:"near_limit_calls"`
				Compactions int     `json:"compactions"`
			} `json:"context"`
			Subagents []struct {
				UID      string  `json:"uid"`
				Subagent string  `json:"subagent"`
				Cost     float64 `json:"cost_usd"`
			} `json:"subagents"`
		} `json:"session"`
	}
	if err := json.Unmarshal(raw, &d); err != nil {
		return err
	}
	e := d.Efficiency
	fmt.Fprintf(out, "Efficiency: %.1f%% cache hit rate, %s saved by caching, %s per 1K output tokens, %.0f context tokens per call\n\n",
		e.CacheHit, money.Grouped(e.Savings, 2), money.Grouped(e.Per1K, 4), e.AvgContext)

	tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', tabwriter.AlignRight)
	fmt.Fprintln(tw, "Agent\tSessions\tCalls\tCost\tShare\t")
	for _, s := range d.Subagents {
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%.1f%%\t\n", s.Name, money.Count(s.Sessions), money.Count(s.Calls), money.Grouped(s.Cost, 2), s.Pct)
	}
	_ = tw.Flush()

	fmt.Fprintln(out)
	tw = tabwriter.NewWriter(out, 0, 0, 2, ' ', tabwriter.AlignRight)
	fmt.Fprintln(tw, "Tool\tCalls\tAvg follow-up\tCostliest\t")
	for i, t := range d.Tools {
		if i == 10 {
			break
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t\n", t.Tool, money.Count(t.Calls), money.Grouped(t.Avg, 4), money.Grouped(t.Max, 4))
	}
	_ = tw.Flush()

	if s := d.Session; s != nil {
		c := s.Context
		fmt.Fprintf(out, "\nSession %s: context peaked at %s tokens", s.UID, money.Count(c.Peak))
		if c.Limit > 0 {
			fmt.Fprintf(out, " (%.0f%% of %s)", c.PeakShare*100, money.Count(c.Limit))
		}
		fmt.Fprintf(out, ", %d calls near the limit, %d compactions, %d subagent sessions\n",
			c.NearLimit, c.Compactions, len(s.Subagents))
		for _, k := range s.Subagents {
			fmt.Fprintf(out, "  %-24s %s  %s\n", k.Subagent, money.Grouped(k.Cost, 2), k.UID)
		}
	}
	return nil
}

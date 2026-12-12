package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/tonym128/dashd/internal/source"
	"github.com/tonym128/dashd/internal/store"
	"github.com/tonym128/dashd/internal/web"
)

// runOptimize prints cost-saving recommendations from the local database.
func runOptimize(ctx context.Context, o options, st *store.Store, out io.Writer) error {
	f, err := filterFromOptions(o)
	if err != nil {
		return err
	}
	pricer, err := source.NewPricer(o.models, "")
	if err != nil {
		if pricer, err = source.NewFallbackPricer(); err != nil {
			return err
		}
	}
	rep, err := web.BuildOptimize(ctx, st, web.OptimizeWindow(f, time.Now()), priceAt(pricer))
	if err != nil {
		return err
	}
	return printOptimize(o, rep, out)
}

// runRemoteOptimize asks a server for its recommendations.
func runRemoteOptimize(ctx context.Context, o options, out io.Writer) error {
	c := newRemoteClient(o.remote, readTokenForRemote(o))
	data, err := c.do(ctx, http.MethodGet, withQueryString("/api/optimize", filterQueryParams(o)), nil)
	if err != nil {
		return err
	}
	if o.jsonOut {
		_, err = out.Write(data)
		return err
	}
	var rep web.OptimizeReport
	if err := json.Unmarshal(data, &rep); err != nil {
		return err
	}
	return printOptimize(o, rep, out)
}

func printOptimize(o options, rep web.OptimizeReport, out io.Writer) error {
	if o.jsonOut {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(rep)
	}
	window := "all time"
	switch {
	case rep.From != "" && rep.To != "":
		window = rep.From + " to " + rep.To
	case rep.From != "":
		window = "since " + rep.From
	case rep.To != "":
		window = "until " + rep.To
	}
	fmt.Fprintf(out, "Cost-saving recommendations, %s\n", window)
	fmt.Fprintf(out, "Spend %s over %s.", money(rep.SpendUSD), callsOf(rep.Calls))
	if rep.SavingsUSD > 0 {
		fmt.Fprintf(out, " Potential savings: up to %s (findings can overlap).", money(rep.SavingsUSD))
	}
	fmt.Fprintln(out)
	if rep.UnpricedCalls > 0 {
		if rep.UnpricedCalls == 1 {
			fmt.Fprintln(out, "1 call has no price, so it counts for nothing here.")
		} else {
			fmt.Fprintf(out, "%s calls have no price, so they count for nothing here.\n", grouped(rep.UnpricedCalls))
		}
	}
	if len(rep.Items) == 0 {
		fmt.Fprintln(out, "\nNothing to recommend for this window.")
		return nil
	}
	headings := map[string]string{web.GroupFix: "Fix now", web.GroupHabit: "Habits", web.GroupFYI: "Worth knowing"}
	group := ""
	for _, it := range rep.Items {
		if it.Group != group {
			group = it.Group
			h := headings[group]
			if h == "" {
				h = group
			}
			fmt.Fprintf(out, "\n%s\n", h)
		}
		line := "  " + it.Title
		if it.SavingsUSD > 0 {
			save := "save " + money(it.SavingsUSD)
			if it.Basis != "" {
				save += " (" + it.Basis + ")"
			}
			line += " · " + save
		}
		fmt.Fprintln(out, line)
		for _, l := range wrapText(it.Detail, 76) {
			fmt.Fprintln(out, "    "+l)
		}
		for i, l := range wrapText("Fix: "+it.Fix, 76) {
			if i > 0 {
				l = "     " + l
			}
			fmt.Fprintln(out, "    "+l)
		}
		if it.SessionUID != "" {
			fmt.Fprintf(out, "    Session: %s\n", it.SessionUID)
		}
	}
	return nil
}

// money formats dollars with thousands separators.
func money(v float64) string {
	s := fmt.Sprintf("%.2f", v)
	whole, frac, _ := strings.Cut(s, ".")
	neg := strings.HasPrefix(whole, "-")
	whole = strings.TrimPrefix(whole, "-")
	var b strings.Builder
	for i, r := range whole {
		if i > 0 && (len(whole)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(r)
	}
	if neg {
		return "-$" + b.String() + "." + frac
	}
	return "$" + b.String() + "." + frac
}

func grouped(n int) string {
	s := money(float64(n))
	return strings.TrimSuffix(strings.TrimPrefix(s, "$"), ".00")
}

func callsOf(n int) string {
	if n == 1 {
		return "1 call"
	}
	return grouped(n) + " calls"
}

// wrapText breaks s into lines of at most width runes, at spaces.
func wrapText(s string, width int) []string {
	var lines []string
	var cur strings.Builder
	for _, w := range strings.Fields(s) {
		if cur.Len() > 0 && len([]rune(cur.String()))+1+len([]rune(w)) > width {
			lines = append(lines, cur.String())
			cur.Reset()
		}
		if cur.Len() > 0 {
			cur.WriteByte(' ')
		}
		cur.WriteString(w)
	}
	if cur.Len() > 0 {
		lines = append(lines, cur.String())
	}
	return lines
}

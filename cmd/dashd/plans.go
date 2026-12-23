package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"text/tabwriter"
	"time"

	"github.com/tonym128/dashd/internal/limits"
	"github.com/tonym128/dashd/internal/money"
	"github.com/tonym128/dashd/internal/plans"
	"github.com/tonym128/dashd/internal/store"
)

// runPlans compares recent usage with subscription fees, from the local
// database or, with -remote, a server (whose own limits and plans files
// apply).
func runPlans(ctx context.Context, o options, st *store.Store, out io.Writer) error {
	if o.planMonths < 1 || o.planMonths > plans.MaxMonths {
		return fmt.Errorf("-months must be between 1 and %d", plans.MaxMonths)
	}
	if o.since != "" || o.until != "" {
		return errors.New("plans compares whole calendar months; use -months instead of -since and -until")
	}
	var adv plans.Advice
	if o.remote != "" {
		q := filterQueryParams(o)
		q.Set("months", strconv.Itoa(o.planMonths))
		data, err := newRemoteClient(o.remote, readTokenForRemote(o)).do(ctx, http.MethodGet, withQueryString("/api/plan-advice", q), nil)
		if err != nil {
			return err
		}
		if err := json.Unmarshal(data, &adv); err != nil {
			return err
		}
	} else {
		f, err := filterFromOptions(o)
		if err != nil {
			return err
		}
		in := plans.Inputs{Filter: f, Months: o.planMonths, Now: time.Now()}
		if in.Limits, err = limits.Load(o.limitsFile); err != nil {
			return err
		}
		if in.Catalogue, err = plans.Load(o.plansFile); err != nil {
			return err
		}
		if adv, err = plans.Advise(ctx, st, in); err != nil {
			return err
		}
	}
	if o.jsonOut {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(adv)
	}
	return printPlans(adv, out)
}

func printPlans(adv plans.Advice, out io.Writer) error {
	fmt.Fprintf(out, "Plan advisor (estimates), %s to %s\n", adv.From, adv.To)
	if len(adv.Subscriptions) == 0 {
		fmt.Fprintln(out, "\nNo usage recorded in these months.")
		return nil
	}
	fits := map[string]string{plans.FitYes: "probably", plans.FitNo: "no", plans.FitUnknown: "unknown",
		plans.FitCurrent: "as recorded", plans.FitNone: "no limit"}
	for _, s := range adv.Subscriptions {
		fmt.Fprintf(out, "\n%s: %s\n", s.Name, s.Verdict.Headline)
		for _, l := range wrapText(s.Verdict.Detail, 76) {
			fmt.Fprintln(out, "  "+l)
		}
		for _, m := range s.Months {
			line := fmt.Sprintf("  %s  %s, %s", m.Month, money.Grouped(m.CostUSD, 2), callsOf(m.Calls))
			if m.UnpricedCalls > 0 {
				line += fmt.Sprintf(" (%s with no price)", grouped(m.UnpricedCalls))
			}
			if m.Partial != "" {
				line += " · " + m.Partial + ", not compared"
			}
			fmt.Fprintln(out, line)
		}
		if len(s.Options) > 1 {
			fmt.Fprintln(out)
			tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
			fmt.Fprintln(tw, "  Option\tPer month\tTotal\tWould it fit?\tPrice from")
			for _, p := range s.Options {
				name, total, from := p.Name, "-", p.PriceFrom
				if p.Current {
					name += " (yours)"
				}
				if s.CompleteMonths > 0 {
					total = money.Grouped(p.TotalUSD, 2)
				}
				monthly := money.Grouped(p.MonthlyUSD, 2)
				if p.ID == plans.PayPerToken {
					from = "list prices"
					if s.CompleteMonths == 0 {
						monthly = "-"
					}
				}
				if p.Source != "" {
					from = p.Source
				}
				if p.Checked != "" {
					from += ", " + p.Checked
				}
				fmt.Fprintf(tw, "  %s\t%s\t%s\t%s\t%s\n", name, monthly, total, fits[p.Fit], from)
			}
			if err := tw.Flush(); err != nil {
				return err
			}
			fmt.Fprintln(out)
			for _, p := range s.Options {
				if p.ID != plans.PayPerToken {
					printNote(out, p.Name+": "+p.FitReason+".")
				}
				if p.Note != "" {
					printNote(out, p.Name+": "+p.Note)
				}
			}
		}
		for _, n := range s.Notes {
			printNote(out, n)
		}
	}
	fmt.Fprintln(out)
	if adv.UndatedCalls > 0 {
		printNote(out, callsOf(adv.UndatedCalls)+" with no timestamp left out.")
	}
	for _, n := range adv.Notes {
		printNote(out, n)
	}
	return nil
}

func printNote(out io.Writer, s string) {
	for i, l := range wrapText(s, 76) {
		if i == 0 {
			fmt.Fprintln(out, "  - "+l)
		} else {
			fmt.Fprintln(out, "    "+l)
		}
	}
}

package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/tonym128/dashd/internal/money"
	"github.com/tonym128/dashd/internal/scan"
	"github.com/tonym128/dashd/internal/source"
	"github.com/tonym128/dashd/internal/store"
)

func runDoctor(ctx context.Context, o options, out io.Writer) error {
	if o.probe != "" {
		return runProbe(o, out)
	}
	fmt.Fprintf(out, "dashd doctor (%s)\n", version)
	fmt.Fprintf(out, "machine:  %s\n", o.machine)
	fmt.Fprintf(out, "home:     %s\n", o.home)
	fmt.Fprintf(out, "db:       %s\n", o.db)

	if st, err := store.Open(o.db); err != nil {
		fmt.Fprintf(out, "db check: FAIL (%v)\n", err)
	} else {
		defer st.Close()
		tot, err := st.Totals(ctx, store.Filter{})
		if err != nil {
			fmt.Fprintf(out, "db check: FAIL (%v)\n", err)
		} else {
			fmt.Fprintf(out, "db check: ok (%s sessions, %s calls)\n", money.Count(tot.Sessions), money.Count(tot.Calls))
		}
	}

	if info, err := os.Stat(o.models); err != nil {
		updated := "-"
		if p, err := source.NewFallbackPricer(); err == nil {
			updated = dash(p.FallbackUpdated())
		}
		fmt.Fprintf(out, "models:   missing at %s (fallback table only, rates from %s)\n", o.models, updated)
	} else {
		fmt.Fprintf(out, "models:   %s (%d bytes, updated %s)\n",
			o.models, info.Size(), info.ModTime().Format("2006-01-02 15:04"))
	}

	sources, openCodeDB := scan.DefaultSources(o.home)
	if o.opencode != "" {
		openCodeDB = o.opencode
	}
	fmt.Fprintln(out, "sources:")
	for _, src := range sources {
		printSourceLine(out, src.Agent, append([]string{src.Root}, src.AltRoots...))
	}
	printSourceLine(out, "opencode", []string{openCodeDB})
	printSourceLine(out, "kilo", []string{scan.KiloDBPath(o.home)})
	for _, src := range scan.DefaultDBSources(o.home) {
		printSourceLine(out, src.Agent, src.Paths)
	}
	if err := printSkipped(o, out); err != nil {
		return err
	}

	if o.remote != "" {
		base := strings.TrimRight(o.remote, "/")
		client := &http.Client{Timeout: 10 * time.Second}
		resp, err := client.Get(base + "/healthz")
		if err != nil {
			fmt.Fprintf(out, "remote:   FAIL %s/healthz (%v)\n", base, err)
		} else {
			body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
			resp.Body.Close()
			fmt.Fprintf(out, "remote:   %s/healthz -> %d %s\n", base, resp.StatusCode, strings.TrimSpace(string(body)))
		}

		req, _ := http.NewRequestWithContext(ctx, http.MethodHead, base+"/api/models", nil)
		tok := o.ingestToken
		if tok == "" {
			tok = o.authToken
		}
		if tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
		if mresp, err := client.Do(req); err != nil {
			fmt.Fprintf(out, "auth:     FAIL %s/api/models (%v)\n", base, err)
		} else {
			mresp.Body.Close()
			fmt.Fprintf(out, "auth:     %s/api/models -> %d\n", base, mresp.StatusCode)
		}
	}

	if p, err := source.NewPricer(o.models, ""); err == nil {
		_ = p
	}
	return nil
}

// printSkipped names the unverified agents whose logs are here but would not
// be scanned, for the dashboard's database and the push agent's, whichever
// have been scanned into. With neither, it is what a first scan would skip.
func printSkipped(o options, out io.Writer) error {
	opted, err := scan.ParseAgentSet(o.unverified)
	if err != nil {
		return err
	}
	paths := []string{o.db}
	if o.stateDB != o.db {
		paths = append(paths, o.stateDB)
	}
	report := func(path string, skipped []string) {
		if len(skipped) == 0 {
			return
		}
		fmt.Fprintf(out, "  not scanned into %s: %s\n", path, strings.Join(skipped, ", "))
		fmt.Fprintf(out, "    unverified parsers; to include them, run dashd with %s\n", scan.EnableUnverified(skipped...))
	}
	anyScanned := false
	var first []string
	for i, path := range paths {
		if _, err := os.Stat(path); err != nil {
			continue
		}
		scanned, skipped, err := wouldSkip(o.home, opted, path)
		if err != nil {
			fmt.Fprintf(out, "  could not check for skipped agents in %s: %v\n", path, err)
			continue
		}
		if i == 0 {
			first = skipped
		}
		if scanned {
			anyScanned = true
			report(path, skipped)
		}
	}
	if !anyScanned {
		report(o.db, first)
	}
	return nil
}

// wouldSkip is what a scan into the database at path would skip, and whether
// one has ever run.
func wouldSkip(home string, opted scan.AgentSet, path string) (scanned bool, skipped []string, err error) {
	st, err := store.Open(path)
	if err != nil {
		return false, nil, err
	}
	defer st.Close()
	statuses, err := st.ScanStatuses()
	if err != nil {
		return false, nil, err
	}
	skipped, err = scan.WouldSkip(home, opted, st)
	return len(statuses) > 0, skipped, err
}

// printSourceLine reports the first of an agent's locations that exists, or
// the first location when none does. Agents marked unverified say so, with
// how to check one.
func printSourceLine(out io.Writer, agent string, paths []string) {
	tag := ""
	if source.Unverified[agent] {
		tag = " [unverified]"
	}
	for _, p := range paths {
		if _, err := os.Stat(p); err == nil {
			fmt.Fprintf(out, "  %-10s found (%s)%s\n", agent, p, tag)
			if tag != "" {
				fmt.Fprintf(out, "  %-10s check it with: dashd doctor -probe %s\n", "", agent)
			}
			return
		}
	}
	if len(paths) > 0 {
		fmt.Fprintf(out, "  %-10s not found (%s)%s\n", agent, paths[0], tag)
	}
}

// runProbe parses one agent's logs and reports what dashd would ingest,
// writing nothing.
func runProbe(o options, out io.Writer) error {
	pricer, err := source.NewPricer(o.models, "")
	if err != nil {
		if pricer, err = source.NewFallbackPricer(); err != nil {
			return err
		}
	}
	res, err := scan.Probe(o.home, o.opencode, o.probe, pricer)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "probe:     %s", res.Agent)
	if res.Unverified {
		fmt.Fprint(out, " (unverified parser)")
	}
	fmt.Fprintln(out)
	if len(res.Locations) == 0 {
		fmt.Fprintln(out, "found:     nothing; the agent is not installed here, or keeps its logs elsewhere")
		return nil
	}
	fmt.Fprintf(out, "found:     %d file(s)\n", len(res.Locations))
	fmt.Fprintf(out, "sessions:  %s with usage\n", money.Count(res.Sessions))
	fmt.Fprintf(out, "calls:     %s\n", money.Count(res.Calls))
	fmt.Fprintf(out, "tokens:    %s in, %s out, %s cache read\n", money.Count(res.Input), money.Count(res.Output), money.Count(res.CacheRead))
	fmt.Fprintf(out, "cost:      %s\n", money.Grouped(res.CostUSD, 2))
	models := make([]string, 0, len(res.Models))
	for m := range res.Models {
		models = append(models, m)
	}
	sort.Strings(models)
	for _, m := range models {
		fmt.Fprintf(out, "model:     %s (%s calls)\n", m, money.Count(res.Models[m]))
	}
	for i, e := range res.Errors {
		if i == 10 {
			fmt.Fprintf(out, "errors:    ... and %d more\n", len(res.Errors)-10)
			break
		}
		fmt.Fprintf(out, "error:     %s\n", e)
	}
	if res.Unverified && res.Calls > 0 {
		fmt.Fprintln(out, "Compare these totals with the agent's own usage view. If they disagree, please open an issue with this output.")
	}
	return nil
}

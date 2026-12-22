package web

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tonym128/dashd/internal/model"
	"github.com/tonym128/dashd/internal/scan"
)

// The source panel's whole purpose is to be acted on: a user whose pi logs dashd
// cannot read is told where pi keeps them, so they can go and look. That only
// works if the hint is the place the scanner actually looked.

// TestSourceHintsMatchTheScannerRoots is the check that was missing.
//
// knownSources and scan.DefaultSources used to hold the same six paths,
// independently, and nothing compared them. A reader could be pointed at a
// directory the scanner never walked and have no way to tell: the panel says
// "no logs found under ~/.pi/agent/sessions" whether or not that is where the
// scanner spent its pass.
//
// Both sides are now compared against scan.HomeRelativeRoots, so this fails if
// either list drifts. It passes today because the two lists do currently agree —
// which is the point: the reviewer made them disagree deliberately and nothing
// noticed.
func TestSourceHintsMatchTheScannerRoots(t *testing.T) {
	if len(knownSources) != len(scan.HomeRelativeRoots) {
		t.Errorf("the panel lists %d agents and the scanner knows %d: an agent "+
			"missing from either list is one whose logs are never read, or one whose "+
			"miss cannot be acted on",
			len(knownSources), len(scan.HomeRelativeRoots))
	}

	seen := map[string]bool{}
	for _, k := range knownSources {
		rel, ok := scan.HomeRelativeRoot(k.Agent)
		if !ok {
			t.Errorf("the panel lists %s, which the scanner does not know: its hint "+
				"points somewhere nothing is ever looked for", k.Agent)
			continue
		}
		seen[k.Agent] = true

		// The hint is written `~/`-prefixed for the reader; the scanner's is
		// relative to a home directory the user may have overridden with -home.
		// Comparing them means stripping the prefix, not comparing whole strings.
		want := "~/" + filepath.ToSlash(rel)
		got := strings.TrimSuffix(k.Hint, "/")
		if got != want {
			t.Errorf("%s: the panel points at %q but the scanner walks %q. A reader "+
				"sent to the wrong directory concludes dashd cannot read their logs "+
				"when it simply looked somewhere else.",
				k.Agent, k.Hint, want)
		}
		// And it must actually resolve to an absolute path on this machine, since
		// that is the form the page renders for pasting into a shell.
		if resolved := homePath(k.Hint); strings.HasPrefix(resolved, "~") {
			t.Errorf("%s: the hint %q does not resolve to an absolute path (%q), so "+
				"the page shows a tilde the reader has to expand themselves",
				k.Agent, k.Hint, resolved)
		}
	}
	for agent := range scan.HomeRelativeRoots {
		if !seen[agent] {
			t.Errorf("the scanner knows %s but the panel does not list it: its state "+
				"is invisible, so a user cannot tell whether it was scanned", agent)
		}
	}
}

// TestSourceHintsCoverTheAgentsTheParsersRead keeps the panel and the parser set
// in step, which is a third list and the one most likely to drift: adding a
// parser without adding a panel row means that agent is scanned and never
// reported.
func TestSourceHintsCoverTheAgentsTheParsersRead(t *testing.T) {
	// The agents the scanner actually reads, from its own source lists.
	home := t.TempDir()
	parsers := map[string]bool{model.AgentOpencode: true, model.AgentKilo: true}
	sources, _ := scan.DefaultSources(home)
	for _, src := range sources {
		parsers[src.Agent] = true
	}
	for _, src := range scan.DefaultDBSources(home) {
		parsers[src.Agent] = true
	}
	// Every agent the panel knows must have a parser, so a row cannot promise a
	// location nothing reads.
	for _, k := range knownSources {
		if _, ok := parsers[k.Agent]; !ok {
			t.Errorf("the panel lists %s, which no parser reads", k.Agent)
		}
	}
	if len(knownSources) != len(parsers) {
		t.Errorf("the panel lists %d agents and there are %d parsers", len(knownSources), len(parsers))
	}
}

// TestEverySourceViewIsProducedForAKnownAgent checks the panel has a row per
// agent whether or not a scan has run, which is what makes a miss visible rather
// than inferred from an absent row.
//
// A reader with no scan_status rows sees "not scanned" for all six; a reader with
// rows for three sees those three plus "not part of the last scan" for the rest.
// Either way every agent appears.
func TestEverySourceViewIsProducedForAKnownAgent(t *testing.T) {
	for _, tc := range []struct {
		name     string
		statuses []scanStatusView
	}{
		{"nothing scanned", nil},
		{"one source scanned", []scanStatusView{{Agent: model.AgentClaude, FilesSeen: 3}}},
		{"every source scanned", func() []scanStatusView {
			var out []scanStatusView
			for _, k := range knownSources {
				out = append(out, scanStatusView{Agent: k.Agent, FilesSeen: 1, CallsAdded: 2})
			}
			return out
		}()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			views := sourceViews(tc.statuses)
			if len(views) != len(knownSources) {
				t.Fatalf("sourceViews produced %d rows, want one per known agent (%d)",
					len(views), len(knownSources))
			}
			for i, v := range views {
				if v.Agent != knownSources[i].Agent {
					t.Errorf("row %d is %s, want %s: the panel's order is the one the "+
						"template and the test above both read", i, v.Agent, knownSources[i].Agent)
				}
				if v.Status == "" || v.Detail == "" {
					t.Errorf("%s has status %q and detail %q; an agent with nothing to "+
						"say is indistinguishable from one that was not scanned",
						v.Agent, v.Status, v.Detail)
				}
				if v.Hint == "" {
					t.Errorf("%s has no hint: the point of the row is the path", v.Agent)
				}
				if strings.ContainsAny(v.State, " \t") {
					t.Errorf("%s's state %q is not a single CSS class token", v.Agent, v.State)
				}
			}
		})
	}
}

// TestSourceSummaryCountsWhatItSaysItCounts covers the one-line verdict above the
// table, which is what a reader actually reads first.
func TestSourceSummaryCountsWhatItSaysItCounts(t *testing.T) {
	all := func() []scanStatusView {
		var out []scanStatusView
		for _, k := range knownSources {
			out = append(out, scanStatusView{Agent: k.Agent, FilesSeen: 1, CallsAdded: 1})
		}
		return out
	}
	mixed := all()
	// Two found, two walked with nothing there, one failing, one never walked:
	// every state the summary counts, in one view.
	mixed[2] = scanStatusView{Agent: mixed[2].Agent, FilesSeen: 0}
	mixed[3] = scanStatusView{Agent: mixed[3].Agent, FilesSeen: 0, Error: "permission denied"}
	mixed[4] = scanStatusView{Agent: mixed[4].Agent, FilesSeen: 0}
	mixed = mixed[:5] // the sixth agent has no row at all: not scanned

	for _, tc := range []struct {
		name     string
		statuses []scanStatusView
		want     []string
	}{
		{"nothing at all", nil, []string{fmt.Sprintf("0 of %d", len(knownSources)), fmt.Sprintf("%d not scanned", len(knownSources))}},
		{"everything found", all(), []string{fmt.Sprintf("%d of %d", len(knownSources), len(knownSources)), "sources found"}},
		{
			"some of each", mixed,
			[]string{fmt.Sprintf("2 of %d", len(knownSources)), "2 with no logs", "1 failing", fmt.Sprintf("%d not scanned", len(knownSources)-5)},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := sourceSummary(sourceViews(tc.statuses))
			for _, want := range tc.want {
				if !strings.Contains(got, want) {
					t.Errorf("summary %q does not contain %q", got, want)
				}
			}
			// The counts in the summary have to be the counts in the rows, or the
			// headline disagrees with the table beneath it.
			views := sourceViews(tc.statuses)
			var found, empty, failed, unscanned int
			for _, v := range views {
				switch v.State {
				case "found":
					found++
				case "empty":
					empty++
				case "error":
					failed++
				case "not-scanned":
					unscanned++
				}
			}
			if found+empty+failed+unscanned != len(views) {
				t.Errorf("%d of %d rows have a state the summary does not count",
					len(views)-(found+empty+failed+unscanned), len(views))
			}
			if anyNeedsAttention(views) != (empty+failed > 0) {
				t.Errorf("anyNeedsAttention is %v with %d empty and %d failing rows",
					anyNeedsAttention(views), empty, failed)
			}
		})
	}
}

// TestHomePathResolvesTheTilde checks the helper that makes the hint pasteable,
// including the case where it cannot be resolved — where the fallback must be the
// hint itself rather than a half-joined path.
func TestHomePathResolvesTheTilde(t *testing.T) {
	if got := homePath("/absolute/path"); got != "/absolute/path" {
		t.Errorf("homePath on an absolute path = %q, want it unchanged", got)
	}
	// A bare tilde with nothing after it is not a prefix this handles.
	if got := homePath("~"); got != "~" {
		t.Errorf("homePath(\"~\") = %q, want it unchanged: there is nothing to join", got)
	}
	resolved := homePath("~/.pi/agent/sessions")
	if strings.HasPrefix(resolved, "~") {
		t.Errorf("homePath did not expand a tilde-prefixed hint: %q", resolved)
	}
	if !strings.HasSuffix(resolved, filepath.Join(".pi", "agent", "sessions")) {
		t.Errorf("homePath = %q, want it to end in the hint's own path", resolved)
	}
}

// TestSkippedUnverifiedAgentSaysHowToEnableIt checks logs that were found and
// not read are not presented as found, and that the row names the flag.
func TestSkippedUnverifiedAgentSaysHowToEnableIt(t *testing.T) {
	srv, st := newTestServer(t)
	home := t.TempDir()
	dir := filepath.Join(home, ".grok", "sessions", "s1")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "updates.jsonl"), []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	sources, _ := scan.DefaultSources(home)
	if err := scan.New(scan.Config{Store: st, Sources: sources}).RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	views, err := srv.scanViews(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	rows := sourceViews(views)
	for _, v := range rows {
		if v.Agent == model.AgentGrok && (v.State != "skipped" || !v.Attention || !strings.Contains(v.Detail, "-unverified-agents=grok")) {
			t.Errorf("grok's row does not explain the skip: %+v", v)
		}
		if v.Agent == model.AgentKiro && v.State != "empty" {
			t.Errorf("kiro has no logs but its state is %q", v.State)
		}
	}
	if got := sourceSummary(rows); !strings.Contains(got, "0 of") || !strings.Contains(got, "1 skipped as unverified") {
		t.Errorf("summary %q", got)
	}
	body := get(t, srv, "/").Body.String()
	for _, want := range []string{"source-skipped", "-unverified-agents=grok", "not scanned (unverified)"} {
		if !strings.Contains(body, want) {
			t.Errorf("the page lacks %q", want)
		}
	}
}

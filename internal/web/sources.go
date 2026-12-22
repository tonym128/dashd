package web

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/tonym128/dashd/internal/model"
	"github.com/tonym128/dashd/internal/scan"
)

// Source detection.
//
// The value proposition is that dashd reads six agents' private log formats. On
// a machine where it cannot, the page used to look exactly like a machine with
// no usage: seven cards at $0.00 and four empty tables. That is the one state
// where being wrong is most expensive, because the reader concludes the tool does
// not work rather than that the logs were not found.
//
// The panel is built from scan_status, which records a row per agent per pass
// whether or not anything was found. `files_seen` is therefore the honest test
// for "found": a row with zero files means the agent's log directory was walked
// and was empty or absent, which is a different fact from "never scanned".

// sourceNote is why a miss in one agent's log location is usually not a dashd
// bug. It is the only thing the panel knows that the scanner does not.
var sourceNote = map[string]string{
	model.AgentPi:     "pi writes one JSONL file per session.",
	model.AgentClaude: "One directory per project, one JSONL file per session.",
	model.AgentCodex:  "JSONL, sharded by date.",
	model.AgentGemini: "JSONL under the agent's own directory.",
	model.AgentAgy:    "SQLite conversations under ~/.gemini/antigravity or ~/.gemini/antigravity-cli.",
	model.AgentOpencode: "One SQLite database holds every session, across both the " +
		"1.x and the 2.x tables.",

	model.AgentCursor:   "Unverified. Chat history in Cursor's state.vscdb; Cursor records token counts for only some messages.",
	model.AgentCopilot:  "Unverified. One events.jsonl per session directory.",
	model.AgentDroid:    "Unverified. Session totals in <session>.settings.json.",
	model.AgentKiro:     "Unverified. One JSON file per Kiro CLI session.",
	model.AgentGoose:    "Unverified. Session totals in Goose's sessions.db.",
	model.AgentRoo:      "Unverified. ui_messages.json per task, in any VS Code family editor's globalStorage.",
	model.AgentKilo:     "Unverified. Kilo Code extension tasks in globalStorage, and Kilo CLI's ~/.local/share/kilo/kilo.db.",
	model.AgentOpenClaw: "Unverified. JSONL per session; ~/.clawdbot and ~/.moltbot are read too.",
	model.AgentHermes:   "Unverified. Session totals in Hermes' state.db.",
	model.AgentGrok:     "Unverified. One updates.jsonl per session.",
	model.AgentKimi:     "Unverified. wire.jsonl per session, under ~/.kimi or ~/.kimi-code.",
	model.AgentQwen:     "Unverified. JSONL chats per project, archived ones included.",
	model.AgentDSH:      "Unverified. Newest session.jsonl generation per session directory.",
	model.AgentCline:    "Unverified. ui_messages.json per task, in any VS Code family editor's globalStorage or ~/.cline.",
	model.AgentZCode:    "Unverified. One model_usage row per call in db.sqlite.",
}

// knownSources is the set of agents this build can read, with the log location
// each is looked for in.
//
// The locations are scan.HomeRelativeRoots, not a second copy of it. They are
// shown so a miss can be acted on, and they are the first thing to check when an
// agent reports nothing — which only helps if they are the directories the
// scanner actually walked. The hint is written `~/`-prefixed because the scanner
// resolves its roots against a configurable -home that the web layer does not
// know, so the default location is what is useful here; the scanner section of
// the page reports what was really walked.
//
// Built from the map rather than listed, so an agent the scanner can read cannot
// be missing from the panel: the loop is over the scanner's own keys, and a note
// is only the prose beside them.
var knownSources = buildKnownSources()

func buildKnownSources() []struct {
	Agent string
	// Hint is where this agent keeps its session logs, relative to $HOME.
	Hint string
	// Note is why a miss here is usually not a dashd bug.
	Note string
} {
	agents := make([]string, 0, len(scan.HomeRelativeRoots))
	for agent := range scan.HomeRelativeRoots {
		agents = append(agents, agent)
	}
	// Sorted, because a map's iteration order is not stable and the panel's row
	// order must not shuffle between page loads.
	slices.Sort(agents)

	out := make([]struct {
		Agent string
		Hint  string
		Note  string
	}, 0, len(agents))
	for _, agent := range agents {
		note, ok := sourceNote[agent]
		if !ok {
			// An agent the scanner reads and the panel cannot describe would
			// render an empty cell. Say so rather than rendering nothing.
			note = "Logs read by the scanner."
		}
		out = append(out, struct {
			Agent string
			Hint  string
			Note  string
		}{
			Agent: agent,
			Hint:  "~/" + filepath.ToSlash(scan.HomeRelativeRoots[agent]),
			Note:  note,
		})
	}
	return out
}

// sourceView is one agent's detection result.
type sourceView struct {
	Agent string
	// Hint is the default log location, resolved to an absolute path so it can
	// be pasted into a shell.
	Hint string
	// State is a slug used for the row's CSS class: found, empty, error,
	// skipped or not-scanned. It is a slug rather than a phrase because the
	// template puts it straight into a class attribute, where "not scanned" is
	// two classes and one that matches nothing.
	State string
	// Status is the same thing written out for the reader.
	Status string
	// Detail explains the state in a sentence.
	Detail string
	// LastScanAgo is how long ago the source was walked; empty if never.
	LastScanAgo string
	// FilesSeen and CallsAdded are the scan's own counters, which is what makes
	// "walked and found nothing" distinguishable from "found nothing because it
	// failed".
	FilesSeen  int
	CallsAdded int
	Error      string
	// Attention marks a source the reader can act on: it failed, it was
	// walked and nothing was there, or its logs are there and not read. It
	// is a field rather than a method because the template reads it.
	Attention bool
}

// sourceViews pairs the known agent list against what the last scan recorded.
//
// A known agent with no scan_status row has never been walked, which is only
// true before the first scan or if the scanner was not given that source; the
// page says so rather than implying its logs are missing.
func sourceViews(statuses []scanStatusView) []sourceView {
	byAgent := map[string]scanStatusView{}
	for _, st := range statuses {
		byAgent[st.Agent] = st
	}
	anyScan := len(statuses) > 0

	out := make([]sourceView, 0, len(knownSources))
	for _, k := range knownSources {
		v := sourceView{Agent: k.Agent, Hint: homePath(k.Hint)}
		st, ok := byAgent[k.Agent]
		if !ok {
			v.State = "not-scanned"
			v.Status = "not scanned"
			if anyScan {
				v.Detail = "Not part of the last scan."
			} else {
				v.Detail = "No scan has run yet, so nothing has been looked for."
			}
			out = append(out, v)
			continue
		}
		v.FilesSeen = st.FilesSeen
		v.CallsAdded = st.CallsAdded
		v.Error = st.Error
		v.LastScanAgo = st.LastScanAgo
		switch {
		case st.Error != "":
			v.State = "error"
			v.Status = "error"
			v.Detail = "The scan failed: " + st.Error
		case st.Skipped:
			v.State = "skipped"
			v.Status = "not scanned"
			v.Detail = "Logs found but not read, because this agent's parser is unverified. To include its usage, " +
				"start dashd with " + scan.EnableUnverified(k.Agent) + " (or all). To check the figures first, run dashd doctor -probe " + k.Agent + "."
		case st.FilesSeen > 0:
			v.State = "found"
			v.Status = "found"
			v.Detail = fmt.Sprintf("%s log files seen, %s calls added by the last scan.",
				groupInt64(int64(st.FilesSeen)), groupInt64(int64(st.CallsAdded)))
		default:
			v.State = "empty"
			v.Status = "no logs"
			v.Detail = "No log files found under " + k.Hint + ". " + k.Note
		}
		v.Attention = v.State == "error" || v.State == "empty" || v.State == "skipped"
		out = append(out, v)
	}
	return out
}

// sourceSummary is the one-line verdict above the table.
func sourceSummary(views []sourceView) string {
	if len(views) == 0 {
		return "No sources are configured."
	}
	var found, empty, failed, skipped, unscanned int
	for _, v := range views {
		switch v.State {
		case "found":
			found++
		case "empty":
			empty++
		case "error":
			failed++
		case "skipped":
			skipped++
		case "not-scanned":
			unscanned++
		}
	}
	parts := []string{fmt.Sprintf("%d of %d sources found", found, len(views))}
	if empty > 0 {
		parts = append(parts, fmt.Sprintf("%d with no logs", empty))
	}
	if failed > 0 {
		parts = append(parts, fmt.Sprintf("%d failing", failed))
	}
	if skipped > 0 {
		parts = append(parts, fmt.Sprintf("%d skipped as unverified", skipped))
	}
	if unscanned > 0 {
		parts = append(parts, fmt.Sprintf("%d not scanned", unscanned))
	}
	return strings.Join(parts, " · ")
}

// anyNeedsAttention reports whether the panel has anything actionable in it,
// which is what decides whether the panel is worth showing at all.
func anyNeedsAttention(views []sourceView) bool {
	for _, v := range views {
		if v.Attention {
			return true
		}
	}
	return false
}

// homePath renders a `~`-prefixed hint as an absolute path so it can be pasted
// into a shell. A home directory that cannot be resolved falls back to the hint,
// which is not worth failing a page render over.
func homePath(hint string) string {
	if !strings.HasPrefix(hint, "~/") {
		return hint
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return hint
	}
	return filepath.Join(home, strings.TrimPrefix(hint, "~/"))
}

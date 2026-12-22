package scan

import (
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/tonym128/dashd/internal/model"
	"github.com/tonym128/dashd/internal/source"
	"github.com/tonym128/dashd/internal/store"
)

// The agents in source.Unverified are scanned only when asked for, because a
// parser nobody has checked can store plausible wrong figures. Two things
// keep that from hiding usage: an agent this database has already read stays
// on (see alreadyRead), and one whose logs are found but skipped is reported
// in the log, `dashd doctor`, `dashd status` and the Sources panel.

// unverifiedFlag is the flag that opts in, named in every such report.
const unverifiedFlag = "-unverified-agents"

// metaSkipped holds the agents the last pass skipped, comma-separated.
const metaSkipped = "scan.skipped_unverified"

// AgentSet is the unverified agents opted in to. The zero value is none.
type AgentSet struct {
	all   bool
	names map[string]bool
}

// ParseAgentSet reads "all" or a comma-separated list of agents. Naming an
// agent that is not unverified is allowed, so a configuration keeps working
// when a parser is verified; an unknown name is an error.
func ParseAgentSet(s string) (AgentSet, error) {
	set := AgentSet{names: map[string]bool{}}
	for _, name := range strings.Split(s, ",") {
		name = strings.ToLower(strings.TrimSpace(name))
		switch _, known := HomeRelativeRoots[name]; {
		case name == "":
		case name == "all":
			set.all = true
		case known:
			set.names[name] = true
		default:
			return AgentSet{}, fmt.Errorf("%s: unknown agent %q (want all, or any of: %s)",
				unverifiedFlag, name, strings.Join(sortedAgents(source.Unverified), ", "))
		}
	}
	return set, nil
}

// Has reports whether agent was opted in to.
func (a AgentSet) Has(agent string) bool { return a.all || a.names[agent] }

// EnableUnverified is the flag that would scan the given agents.
func EnableUnverified(agents ...string) string {
	return unverifiedFlag + "=" + strings.Join(agents, ",")
}

// alreadyRead is the agents a database has read sessions from on this machine,
// which go on being scanned without the flag so an upgrade loses nothing.
//
// The cursors alone would not do: `push -resync`, a replaced server and
// rotated logs all delete them. scan_status outlives those, and its last_full
// is set for good once a pass has found a session to store. The cursors cover
// a first pass that was killed before it could record a status. Neither is
// written for sessions pushed from other machines, so a server does not start
// reading its own logs because someone else opted in.
func alreadyRead(statuses []model.ScanStatus, states map[string]model.ScanState) map[string]bool {
	read := map[string]bool{}
	for _, st := range statuses {
		if !st.LastFullAt.IsZero() {
			read[st.Agent] = true
		}
	}
	for _, st := range states {
		if st.SessionUID != "" {
			read[st.Agent] = true
		}
	}
	return read
}

// skippedAgents is every unverified agent that is neither opted in to nor
// already read, whether or not it has logs here.
func skippedAgents(opted AgentSet, st *store.Store, states map[string]model.ScanState) (map[string]bool, error) {
	statuses, err := st.ScanStatuses()
	if err != nil {
		return nil, err
	}
	read := alreadyRead(statuses, states)
	skip := map[string]bool{}
	for agent := range source.Unverified {
		if !opted.Has(agent) && !read[agent] {
			skip[agent] = true
		}
	}
	return skip, nil
}

// noteSkipped records which agents had logs that this pass did not read, and
// logs each once per process.
func (s *Scanner) noteSkipped(found map[string]bool) error {
	var fresh []string
	for _, agent := range sortedAgents(found) {
		if !s.skipLogged[agent] {
			s.skipLogged[agent] = true
			fresh = append(fresh, agent)
		}
	}
	if len(fresh) > 0 {
		s.log.Warn("found logs of unverified agents; not scanning them",
			"agents", strings.Join(fresh, ","),
			"enable", EnableUnverified(fresh...),
			"check", "dashd doctor -probe "+fresh[0])
	}
	now := strings.Join(sortedAgents(found), ",")
	prev, err := s.cfg.Store.Meta(metaSkipped)
	if err != nil || prev == now {
		return err
	}
	return s.cfg.Store.SetMeta(metaSkipped, now)
}

// SkippedUnverified is the unverified agents whose logs the last pass found
// and did not read, sorted.
func SkippedUnverified(st *store.Store) ([]string, error) {
	v, err := st.Meta(metaSkipped)
	if err != nil || v == "" {
		return nil, err
	}
	return strings.Split(v, ","), nil
}

// WouldSkip is the unverified agents with logs under home that a pass into st
// would skip, sorted.
func WouldSkip(home string, opted AgentSet, st *store.Store) ([]string, error) {
	states, err := st.LoadScanStates()
	if err != nil {
		return nil, err
	}
	skip, err := skippedAgents(opted, st, states)
	if err != nil {
		return nil, err
	}
	found := map[string]bool{}
	sources, _ := DefaultSources(home)
	for _, src := range sources {
		if !skip[src.Agent] {
			continue
		}
		paths, err := discover(src)
		if err != nil {
			return nil, err
		}
		if len(paths) > 0 {
			found[src.Agent] = true
		}
	}
	if skip[model.AgentKilo] && countFiles(KiloDBPath(home)) > 0 {
		found[model.AgentKilo] = true
	}
	for _, src := range DefaultDBSources(home) {
		if skip[src.Agent] && countFiles(src.Paths...) > 0 {
			found[src.Agent] = true
		}
	}
	return sortedAgents(found), nil
}

// countFiles is how many of paths exist.
func countFiles(paths ...string) int {
	n := 0
	for _, p := range paths {
		if _, err := os.Stat(p); err == nil {
			n++
		}
	}
	return n
}

func sortedAgents(set map[string]bool) []string {
	out := make([]string, 0, len(set))
	for agent := range set {
		out = append(out, agent)
	}
	slices.Sort(out)
	return out
}

package web

import (
	"context"
	"encoding/json"
	"net/http"
	"sort"
	"strings"

	"github.com/tonym128/dashd/internal/store"
)

// Team features: usage per developer and per repository, with each
// developer's figures private until they choose to share them.
//
// The rule is applied here, once, and every view that names a developer goes
// through it: an admin sees everyone; anyone else sees themselves (when their
// token names them) and the developers who share. A private developer's usage
// still counts toward every total, project and repository figure, folded into
// one unnamed "private" row, so the team's numbers add up without saying who
// spent what.

// visibility is what one viewer may see of the developers.
type visibility struct {
	viewer Viewer
	// shared is every developer who opted in.
	shared map[string]bool
	// hidden counts the developers this viewer may not see.
	hidden int
	// sharing is whether the viewer themselves shares.
	sharing bool
}

func (s *Server) visibility(ctx context.Context) (visibility, error) {
	vis := visibility{viewer: ViewerFrom(ctx), shared: map[string]bool{}}
	devs, err := s.store.Developers(ctx)
	if err != nil {
		return vis, err
	}
	for _, d := range devs {
		if d.Share {
			vis.shared[d.Name] = true
		}
		if d.Name == vis.viewer.Developer {
			vis.sharing = d.Share
		}
		if !vis.canSee(d.Name) {
			vis.hidden++
		}
	}
	return vis, nil
}

// canSee reports whether the viewer may see a developer's name and figures.
// Unattributed usage ("") names nobody.
func (v visibility) canSee(name string) bool {
	return name == "" || v.viewer.Admin || name == v.viewer.Developer || v.shared[name]
}

// sqlAllowed reports whether the viewer may run raw SQL or read the schema.
// SQL reaches every row, so it is only offered when nothing in the database
// is private from this viewer.
func (v visibility) sqlAllowed() bool { return v.viewer.Admin || v.hidden == 0 }

const privateSQLMessage = "SQL queries need an admin token while some developers keep their usage private"

// guardDeveloperFilter refuses a ?developer= filter naming someone the
// viewer may not see: filtering to one person is reading their figures.
func (s *Server) guardDeveloperFilter(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		names := r.URL.Query()["developer"]
		if len(names) == 0 {
			next.ServeHTTP(w, r)
			return
		}
		vis, err := s.visibility(r.Context())
		if err != nil {
			s.log.Error("developer visibility failed", "error", err)
			http.Error(w, "could not check access", http.StatusInternalServerError)
			return
		}
		for _, n := range splitValues(names) {
			if !vis.canSee(n) {
				http.Error(w, "that developer's usage is private", http.StatusForbidden)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// teamDeveloper is one row of the developer leaderboard.
type teamDeveloper struct {
	Name     string  `json:"name"`
	You      bool    `json:"you,omitempty"`
	Shared   bool    `json:"shared"`
	Sessions int     `json:"sessions"`
	Calls    int     `json:"calls"`
	Tokens   int64   `json:"total_tokens"`
	Cost     float64 `json:"cost_usd"`
	Projects int     `json:"projects"`
	LastTS   int64   `json:"last_ts"`
	Pct      float64 `json:"pct"`
}

// teamGroup is usage counted but not named: the private developers, or the
// usage no developer is attributed to.
type teamGroup struct {
	Developers int     `json:"developers,omitempty"`
	Sessions   int     `json:"sessions"`
	Calls      int     `json:"calls"`
	Cost       float64 `json:"cost_usd"`
	Pct        float64 `json:"pct"`
}

// teamRepo is one row of the repository leaderboard.
type teamRepo struct {
	Repo       string         `json:"repo"`
	FromGit    bool           `json:"from_git"`
	Sessions   int            `json:"sessions"`
	Calls      int            `json:"calls"`
	Tokens     int64          `json:"total_tokens"`
	Cost       float64        `json:"cost_usd"`
	Developers int            `json:"developers"`
	Top        []teamRepoUser `json:"top_developers"`
	Pct        float64        `json:"pct"`
}

type teamRepoUser struct {
	Name string  `json:"name"`
	Cost float64 `json:"cost_usd"`
}

// teamDoc is the Team view and GET /api/team.
type teamDoc struct {
	Viewer struct {
		Developer string `json:"developer,omitempty"`
		Admin     bool   `json:"admin"`
		Sharing   bool   `json:"sharing"`
	} `json:"viewer"`
	Enabled      bool            `json:"enabled"`
	TotalCost    float64         `json:"total_cost_usd"`
	Developers   []teamDeveloper `json:"developers"`
	Private      teamGroup       `json:"private"`
	Unattributed teamGroup       `json:"unattributed"`
	Repos        []teamRepo      `json:"repos"`
}

func (s *Server) team(ctx context.Context, filter store.Filter) (teamDoc, error) {
	var doc teamDoc
	doc.Developers, doc.Repos = []teamDeveloper{}, []teamRepo{}
	vis, err := s.visibility(ctx)
	if err != nil {
		return doc, err
	}
	doc.Viewer.Developer, doc.Viewer.Admin, doc.Viewer.Sharing = vis.viewer.Developer, vis.viewer.Admin, vis.sharing
	var devs []store.DeveloperStat
	var repos []store.RepoStat
	if err := s.store.ReadTx(ctx, func(st *store.Store) error {
		var err error
		if devs, err = st.DeveloperStats(ctx, filter); err != nil {
			return err
		}
		repos, err = st.RepoStats(ctx, filter, 50)
		return err
	}); err != nil {
		return doc, err
	}
	for _, d := range devs {
		doc.TotalCost += d.Cost
	}
	pct := func(c float64) float64 {
		if doc.TotalCost <= 0 {
			return 0
		}
		return c / doc.TotalCost * 100
	}
	for _, d := range devs {
		switch {
		case d.Developer == "":
			doc.Unattributed = teamGroup{Sessions: d.Sessions, Calls: d.Calls, Cost: d.Cost, Pct: pct(d.Cost)}
		case vis.canSee(d.Developer):
			doc.Developers = append(doc.Developers, teamDeveloper{Name: d.Developer, You: d.Developer == vis.viewer.Developer,
				Shared: vis.shared[d.Developer], Sessions: d.Sessions, Calls: d.Calls, Tokens: d.Tokens, Cost: d.Cost,
				Projects: d.Projects, LastTS: d.LastTS, Pct: pct(d.Cost)})
		default:
			doc.Private.Developers++
			doc.Private.Sessions += d.Sessions
			doc.Private.Calls += d.Calls
			doc.Private.Cost += d.Cost
		}
	}
	doc.Private.Pct = pct(doc.Private.Cost)
	doc.Enabled = len(devs) > 1 || len(devs) == 1 && devs[0].Developer != "" || vis.hidden > 0 || vis.viewer.Developer != ""
	for _, r := range repos {
		tr := teamRepo{Repo: r.Repo, FromGit: r.Known, Sessions: r.Sessions, Calls: r.Calls, Tokens: r.Tokens,
			Cost: r.Cost, Developers: r.Developers, Pct: pct(r.Cost), Top: []teamRepoUser{}}
		for name, c := range r.ByDeveloper {
			if name != "" && vis.canSee(name) {
				tr.Top = append(tr.Top, teamRepoUser{Name: name, Cost: c})
			}
		}
		sort.Slice(tr.Top, func(i, j int) bool {
			if tr.Top[i].Cost != tr.Top[j].Cost {
				return tr.Top[i].Cost > tr.Top[j].Cost
			}
			return tr.Top[i].Name < tr.Top[j].Name
		})
		if len(tr.Top) > 3 {
			tr.Top = tr.Top[:3]
		}
		doc.Repos = append(doc.Repos, tr)
	}
	return doc, nil
}

// handleTeamAPI serves GET /api/team: the developer and repository
// leaderboards, as the viewer may see them.
func (s *Server) handleTeamAPI(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	q := r.URL.Query()
	filter, _, err := parseFilter(q)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	s.applyTagFilter(r.Context(), &filter, q)
	doc, err := s.team(r.Context(), filter)
	if err != nil {
		s.log.Error("team api failed", "error", err)
		http.Error(w, "could not compute team usage", http.StatusInternalServerError)
		return
	}
	writeJSON(w, doc)
}

// handleSharingAPI serves POST /api/me/sharing {"share": true|false}: a
// developer choosing whether the team sees their name and figures. Only the
// developer's own token can change it here; an admin uses
// `dashd developer share`.
func (s *Server) handleSharingAPI(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	dev := ViewerFrom(r.Context()).Developer
	if dev == "" {
		http.Error(w, "your token is not issued to a developer", http.StatusBadRequest)
		return
	}
	var body struct {
		Share *bool `json:"share"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&body); err != nil || body.Share == nil {
		http.Error(w, `want {"share": true} or {"share": false}`, http.StatusBadRequest)
		return
	}
	if err := s.store.SetSharing(dev, *body.Share); err != nil {
		s.log.Error("set sharing failed", "developer", dev, "error", err)
		http.Error(w, "could not save", http.StatusInternalServerError)
		return
	}
	s.log.Info("developer changed sharing", "developer", dev, "share", *body.Share)
	s.bumpGeneration()
	writeJSON(w, map[string]any{"developer": dev, "share": *body.Share})
}

// splitValues flattens repeated and comma-separated query values, as
// parseFilter reads them.
func splitValues(vs []string) []string {
	var out []string
	for _, v := range vs {
		for _, part := range strings.Split(v, ",") {
			if part = strings.TrimSpace(part); part != "" {
				out = append(out, part)
			}
		}
	}
	return out
}

// sqlAllowedFor answers 403 and reports false when the viewer may not run
// SQL; see visibility.sqlAllowed.
func (s *Server) sqlAllowedFor(w http.ResponseWriter, ctx context.Context) bool {
	vis, err := s.visibility(ctx)
	if err != nil {
		s.log.Error("developer visibility failed", "error", err)
		http.Error(w, "could not check access", http.StatusInternalServerError)
		return false
	}
	if !vis.sqlAllowed() {
		http.Error(w, privateSQLMessage, http.StatusForbidden)
		return false
	}
	return true
}

// mcpSQLAllowed is sqlAllowedFor for the MCP tools.
func (s *Server) mcpSQLAllowed(ctx context.Context) (mcpToolResult, bool) {
	vis, err := s.visibility(ctx)
	if err != nil {
		return mcpErrorResult(err.Error()), false
	}
	if !vis.sqlAllowed() {
		return mcpErrorResult(privateSQLMessage), false
	}
	return mcpToolResult{}, true
}

// teamEnabled decides whether the dashboard offers the Team view.
func (s *Server) teamEnabled(ctx context.Context) bool {
	if ViewerFrom(ctx).Developer != "" {
		return true
	}
	devs, err := s.store.Developers(ctx)
	return err == nil && len(devs) > 0
}

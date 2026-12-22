package web

import (
	"cmp"
	"context"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/tonym128/dashd/internal/model"
	"github.com/tonym128/dashd/internal/store"
)

// Spend by commit, branch or pull request.
//
// How a call is matched is store.AttributeSpend's business. This ranks the
// result and accounts for the rest: every call in the view is in exactly one
// of the entries, "more" (entries past the limit), "unattributed" or
// "private", so they add up to the total the rest of the dashboard shows.
//
// Commit subjects and branch names say what somebody is working on, so the
// Team view's rule covers them too: a developer the viewer may not see has
// their calls counted under "private" and none of their commits named.

const commitMethod = "Estimated: no log says which commit a call led to. " +
	"A call is charged to the next commit on the branch its log names, or where no branch is recorded, " +
	"to the project's next commit within 3 days."

// spendOrders are the orderings the ranking offers.
var spendOrders = map[string]func(a, b *spendEntry) int{
	"cost":   func(a, b *spendEntry) int { return cmp.Compare(b.Cost, a.Cost) },
	"tokens": func(a, b *spendEntry) int { return cmp.Compare(b.Tokens, a.Tokens) },
	"calls":  func(a, b *spendEntry) int { return cmp.Compare(b.Calls, a.Calls) },
	"recent": func(a, b *spendEntry) int { return cmp.Compare(b.TS, a.TS) },
}

// spendSum is usage added up.
type spendSum struct {
	Cost   float64 `json:"cost_usd"`
	Tokens int64   `json:"total_tokens"`
	Calls  int     `json:"calls"`
	Pct    float64 `json:"pct"`
}

func (s *spendSum) add(c store.Charge) {
	s.Cost += c.Cost
	s.Tokens += c.Tokens
	s.Calls++
}

// spendEntry is one commit, branch or pull request.
type spendEntry struct {
	Rank int `json:"rank"`
	// Hash and Subject are a commit's; a pull request has the subject of the
	// commit it landed as, when there is one.
	Hash    string `json:"hash,omitempty"`
	Subject string `json:"subject,omitempty"`
	Branch  string `json:"branch,omitempty"`
	PR      int    `json:"pr,omitempty"`
	Repo    string `json:"repo"`
	FromGit bool   `json:"from_git"`
	// TS is when the commit was made, or the last call on the branch or for
	// the pull request.
	TS int64 `json:"ts"`
	spendSum
	Sessions int `json:"sessions"`
	// ByBranchPct is how much of the cost was matched by a recorded branch,
	// rather than by project and time alone.
	ByBranchPct float64 `json:"by_branch_pct"`
	// URL and PRURL are set for repositories on hosts dashd knows.
	URL   string `json:"url,omitempty"`
	PRURL string `json:"pr_url,omitempty"`

	sessions map[string]bool
	byBranch float64
}

type spendMore struct {
	Entries int `json:"entries"`
	spendSum
}

type spendDoc struct {
	By       string `json:"by"`
	Sort     string `json:"sort"`
	Estimate bool   `json:"estimate"`
	Method   string `json:"method"`
	// Total is all spend in the view: Entries, More, Unattributed and
	// Private add up to it.
	Total        spendSum      `json:"total"`
	Entries      []*spendEntry `json:"entries"`
	More         *spendMore    `json:"more,omitempty"`
	Unattributed spendSum      `json:"unattributed"`
	Private      *spendSum     `json:"private,omitempty"`
	// CommitsKnown is how many commits the viewer may see were made in the
	// view's dates and projects (and by its developers, if it names any), and CommitsUnused how many of them had
	// nothing charged to them. Both only for by=commit.
	CommitsKnown  int `json:"commits_known,omitempty"`
	CommitsUnused int `json:"commits_without_usage,omitempty"`
}

type spendQuery struct {
	by, sort string
	limit    int
}

func parseSpendQuery(q url.Values) (spendQuery, error) {
	sq := spendQuery{by: q.Get("by"), sort: q.Get("sort"), limit: 100}
	if sq.by == "" {
		sq.by = "commit"
	}
	if sq.sort == "" {
		sq.sort = "cost"
	}
	if sq.by != "commit" && sq.by != "branch" && sq.by != "pr" {
		return sq, fmt.Errorf("by must be commit, branch or pr")
	}
	if spendOrders[sq.sort] == nil {
		return sq, fmt.Errorf("sort must be cost, tokens, calls or recent")
	}
	if v := q.Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 1000 {
			return sq, fmt.Errorf("limit must be 1-1000")
		}
		sq.limit = n
	}
	return sq, nil
}

func (s *Server) commitSpend(ctx context.Context, filter store.Filter, sq spendQuery) (spendDoc, error) {
	doc := spendDoc{By: sq.by, Sort: sq.sort, Estimate: true, Method: commitMethod, Entries: []*spendEntry{}}
	vis, err := s.visibility(ctx)
	if err != nil {
		return doc, err
	}
	hidden := func(c *store.CommitInfo) bool {
		return c != nil && slices.ContainsFunc(c.Owners, func(o string) bool { return !vis.canSee(o) })
	}
	type key struct {
		repo, name string
		pr         int
	}
	entries := map[key]*spendEntry{}
	used := map[*store.CommitInfo]bool{}
	var private spendSum
	// The visibility check needs no transaction; the attribution's reads must
	// agree with each other.
	var commits []*store.CommitInfo
	if err := s.store.ReadTx(ctx, func(st *store.Store) error {
		var err error
		commits, err = st.AttributeSpend(ctx, filter, func(c store.Charge) {
			doc.Total.add(c)
			if !vis.canSee(c.Developer) || hidden(c.Commit) {
				private.add(c)
				return
			}
			k, e := key{repo: c.Repo}, spendEntry{Repo: c.Repo, FromGit: c.FromGit, TS: c.TS}
			switch {
			case sq.by == "commit" && c.Commit != nil:
				k.name = c.Commit.Hash
				e.Hash, e.Subject, e.Branch, e.PR, e.TS = c.Commit.Hash, c.Commit.Subject, c.Commit.Branch, c.Commit.PR, c.Commit.TS
				used[c.Commit] = true
			case sq.by == "branch" && c.Branch != "":
				k.name, e.Branch = c.Branch, c.Branch
			case sq.by == "pr" && c.PR > 0:
				k.pr, e.PR = c.PR, c.PR
			default:
				doc.Unattributed.add(c)
				return
			}
			have := entries[k]
			if have == nil {
				have = &e
				have.sessions = map[string]bool{}
				entries[k] = have
			}
			have.add(c)
			have.sessions[c.SessionUID] = true
			if sq.by != "commit" {
				have.TS = max(have.TS, c.TS)
			}
			if c.ByBranch || sq.by == "branch" && c.Recorded {
				have.byBranch += c.Cost
			}
		})
		return err
	}); err != nil {
		return doc, err
	}

	for _, c := range commits {
		if hidden(c) {
			continue
		}
		if sq.by == "pr" && c.PR > 0 {
			// The commit it landed as carries the pull request's title.
			if e := entries[key{repo: c.Repo, pr: c.PR}]; e != nil {
				if e.Subject == "" || model.MainlineBranch(c.Branch) {
					e.Subject = c.Subject
				}
				if c.Branch != "" && !model.MainlineBranch(c.Branch) {
					e.Branch = c.Branch
				}
			}
		}
		if sq.by == "commit" && commitInView(c, filter) {
			doc.CommitsKnown++
			if !used[c] {
				doc.CommitsUnused++
			}
		}
	}

	for _, e := range entries {
		e.Sessions = len(e.sessions)
		if e.Cost > 0 {
			e.ByBranchPct = e.byBranch / e.Cost * 100
		}
		if e.FromGit {
			e.URL, e.PRURL = commitURL(e.Repo, e.Hash), pullURL(e.Repo, e.PR)
		}
		doc.Entries = append(doc.Entries, e)
	}
	order := spendOrders[sq.sort]
	slices.SortFunc(doc.Entries, func(a, b *spendEntry) int {
		return cmp.Or(order(a, b), cmp.Compare(b.Cost, a.Cost), cmp.Compare(b.TS, a.TS),
			cmp.Compare(a.Repo, b.Repo), cmp.Compare(a.Hash, b.Hash), cmp.Compare(a.Branch, b.Branch), cmp.Compare(a.PR, b.PR))
	})
	pct := func(s *spendSum) {
		if doc.Total.Cost > 0 {
			s.Pct = s.Cost / doc.Total.Cost * 100
		}
	}
	if len(doc.Entries) > sq.limit {
		more := &spendMore{Entries: len(doc.Entries) - sq.limit}
		for _, e := range doc.Entries[sq.limit:] {
			more.Cost += e.Cost
			more.Tokens += e.Tokens
			more.Calls += e.Calls
		}
		pct(&more.spendSum)
		doc.More, doc.Entries = more, doc.Entries[:sq.limit]
	}
	for i, e := range doc.Entries {
		e.Rank = i + 1
		pct(&e.spendSum)
	}
	pct(&doc.Total)
	pct(&doc.Unattributed)
	if private.Calls > 0 {
		pct(&private)
		doc.Private = &private
	}
	return doc, nil
}

// commitInView reports whether a commit was made in the filter's dates and
// projects.
func commitInView(c *store.CommitInfo, f store.Filter) bool {
	return (f.DateFrom == nil || c.TS >= f.DateFrom.Unix()) && (f.DateTo == nil || c.TS <= f.DateTo.Unix()) &&
		(len(f.Projects) == 0 || slices.Contains(f.Projects, c.Project)) &&
		(len(f.Developers) == 0 || slices.ContainsFunc(c.Owners, func(o string) bool { return slices.Contains(f.Developers, o) }))
}

// handleCommitsAPI serves GET /api/commits?by=&sort=&limit= with the
// dashboard's usual filters.
func (s *Server) handleCommitsAPI(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	q := r.URL.Query()
	sq, err := parseSpendQuery(q)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	filter, _, err := parseFilter(q)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	s.applyTagFilter(r.Context(), &filter, q)
	doc, err := s.commitSpend(r.Context(), filter, sq)
	if err != nil {
		s.log.Error("commits api failed", "error", err)
		http.Error(w, "could not compute spend by "+sq.by, http.StatusInternalServerError)
		return
	}
	writeJSON(w, doc)
}

// ---------------------------------------------------------------- links

// gitHosts are the hosts whose page addresses are known, as the path of a
// commit and of a pull request under the repository's. A repository's name
// comes from whoever pushed it, so any other host gets no link rather than a
// guess that could lead anywhere.
var gitHosts = map[string]struct{ commit, pull string }{
	"github.com":    {"/commit/", "/pull/"},
	"gitlab.com":    {"/-/commit/", "/-/merge_requests/"},
	"bitbucket.org": {"/commits/", "/pull-requests/"},
	"codeberg.org":  {"/commit/", "/pulls/"},
}

var (
	repoSegment = regexp.MustCompile(`^[A-Za-z0-9_.~-]{1,200}$`)
	commitHash  = regexp.MustCompile(`^[0-9a-f]{7,64}$`)
)

// repoURL is the https address of a repository on a known host, "" for any
// other or for a name that is not plainly an owner and a repository.
func repoURL(repo string) string {
	parts := strings.Split(repo, "/")
	if _, ok := gitHosts[parts[0]]; !ok || len(parts) < 3 || len(parts) > 3 && parts[0] != "gitlab.com" {
		return ""
	}
	for _, p := range parts[1:] {
		if !repoSegment.MatchString(p) || strings.Trim(p, ".") == "" {
			return ""
		}
	}
	return "https://" + repo
}

func commitURL(repo, hash string) string {
	base := repoURL(repo)
	if base == "" || !commitHash.MatchString(hash) {
		return ""
	}
	return base + gitHosts[strings.Split(repo, "/")[0]].commit + hash
}

func pullURL(repo string, pr int) string {
	base := repoURL(repo)
	if base == "" || pr <= 0 {
		return ""
	}
	return base + gitHosts[strings.Split(repo, "/")[0]].pull + strconv.Itoa(pr)
}

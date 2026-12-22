package store

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"time"

	"github.com/tonym128/dashd/internal/model"
)

// Spend by commit, branch and pull request.
//
// No log says which commit a call led to, so this is an estimate, made from
// what is known: where and when the call was made, the branch the agent's log
// names (Claude Code records one per call), and the commits the machine's own
// repositories hold. Each call is charged to at most one commit, whole, and a
// call nothing can be said about is reported as such, so the parts always add
// up to the total of the same filter.

// SaveCommits records commits. One already known is updated, except that
// the branch it was first seen on stays: once merged, or its branch deleted,
// a commit looks as if it had been made on the main branch. A commit one
// developer reported cannot be changed by another.
func (s *Store) SaveCommits(machine string, commits []model.Commit) error {
	if len(commits) == 0 {
		return nil
	}
	return s.InTx(func(tx *sql.Tx) error {
		for _, c := range commits {
			// "h:" is a redacted branch name (dashd push -redact-titles). It
			// replaces a name sent before redaction was turned on.
			if _, err := tx.Exec(`
				INSERT INTO commit_log (project, hash, ts, subject, machine, authored, branch, pr, developer)
				VALUES (?,?,?,?,?,?,?,?,?)
				ON CONFLICT(project, hash) DO UPDATE SET
					ts = excluded.ts, subject = excluded.subject, machine = excluded.machine,
					authored = CASE WHEN excluded.authored > 0 THEN excluded.authored ELSE commit_log.authored END,
					branch = CASE WHEN commit_log.branch = '' OR (excluded.branch LIKE 'h:%' AND commit_log.branch NOT LIKE 'h:%')
					              THEN excluded.branch ELSE commit_log.branch END,
					pr = CASE WHEN excluded.pr > 0 THEN excluded.pr ELSE commit_log.pr END,
					developer = excluded.developer
				WHERE commit_log.developer IN ('', excluded.developer)`,
				c.Project, c.Hash, c.TS, c.Subject, machine, c.Authored, c.Branch, c.PR, c.Developer); err != nil {
				return err
			}
		}
		return nil
	})
}

// How long after a call a commit may still be taken for its result. With the
// branch known the link is strong, and work on a branch can rest for days.
// With only the project and the time to go by, a commit days later is more
// likely to be about something else.
const (
	branchWindow = 14 * 24 * time.Hour
	timeWindow   = 3 * 24 * time.Hour
)

// CommitInfo is one change. Copies of it, in several checkouts or left behind
// by a rebase, are one CommitInfo.
type CommitInfo struct {
	model.Commit
	// Repo is the repository, or the project directory where none is known;
	// FromGit says which.
	Repo    string
	FromGit bool
	// Owners are the developers it may belong to: the one who reported it,
	// or for a commit recorded before that was kept, everyone who has used
	// the machine. Empty when nobody is named.
	Owners []string
}

// at is when the work the commit holds was done.
func (c *CommitInfo) at() int64 {
	if c.Authored > 0 {
		return c.Authored
	}
	return c.TS
}

// Charge is one call and what it is taken to have been spent on.
type Charge struct {
	SessionUID, Project, Developer string
	Repo                           string
	FromGit                        bool
	TS                             int64
	Cost                           float64
	Tokens                         int64
	// Commit is nil when no commit could be matched.
	Commit *CommitInfo
	// ByBranch says the commit and pull request were matched by the branch
	// the log recorded, rather than by the project and the time alone.
	ByBranch bool
	// Branch is the branch the log recorded, or failing that the commit's;
	// Recorded says which.
	Branch   string
	Recorded bool
	PR       int
}

// commitRow is one stored commit: a change as one project reported it.
type commitRow struct {
	model.Commit
	machine string
	info    *CommitInfo
}

// commitIndex answers "which commit came next" for a branch or a project.
type commitIndex struct {
	commits   []*CommitInfo
	byBranch  map[[2]string][]*commitRow // repo, branch
	byProject map[string][]*commitRow
	landed    map[string]map[int]*CommitInfo // repo, PR: its commit on the main branch
	repoOf    map[[2]string]string           // machine, project
}

func (ix *commitIndex) group(machine, project string) (repo string, fromGit bool) {
	if r, ok := ix.repoOf[[2]string{machine, project}]; ok {
		return r, true
	}
	return project, false
}

// loadCommits reads the commits made from a time on, and indexes them.
func (s *Store) loadCommits(ctx context.Context, from *time.Time) (*commitIndex, error) {
	ix := &commitIndex{byBranch: map[[2]string][]*commitRow{}, byProject: map[string][]*commitRow{},
		landed: map[string]map[int]*CommitInfo{}, repoOf: map[[2]string]string{}}
	if err := eachRow(ctx, s.q, `SELECT machine, project, repo FROM project_repo`, nil, func(r *sql.Rows) error {
		var m, p, repo string
		err := r.Scan(&m, &p, &repo)
		ix.repoOf[[2]string{m, p}] = repo
		return err
	}); err != nil {
		return nil, fmt.Errorf("project repositories: %w", err)
	}
	users := map[string][]string{}
	if err := eachRow(ctx, s.q, `SELECT DISTINCT machine, developer FROM session WHERE developer != ''`, nil, func(r *sql.Rows) error {
		var m, d string
		err := r.Scan(&m, &d)
		users[m] = append(users[m], d)
		return err
	}); err != nil {
		return nil, fmt.Errorf("machine developers: %w", err)
	}

	q, args := `SELECT project, hash, ts, subject, machine, authored, branch, pr, developer FROM commit_log`, []any{}
	if from != nil {
		// Earlier ones still say which pull request a branch belongs to.
		q += ` WHERE ts >= ?`
		args = append(args, from.Add(-branchWindow).Unix())
	}
	// Oldest first, so of several copies the newest is met last.
	var rows []*commitRow
	if err := eachRow(ctx, s.q, q+` ORDER BY ts, hash, project`, args, func(r *sql.Rows) error {
		c := &commitRow{}
		rows = append(rows, c)
		return r.Scan(&c.Project, &c.Hash, &c.TS, &c.Subject, &c.machine, &c.Authored, &c.Branch, &c.PR, &c.Developer)
	}); err != nil {
		return nil, fmt.Errorf("commits: %w", err)
	}

	type change struct {
		repo, developer, subject string
		authored                 int64
	}
	byHash, byChange := map[[2]string]*CommitInfo{}, map[change]*CommitInfo{}
	for _, c := range rows {
		repo, fromGit := ix.group(c.machine, c.Project)
		hash := [2]string{repo, c.Hash}
		info := byHash[hash]
		// A rebase or an amend makes a new commit of the same change, and
		// keeps when it was authored.
		key := change{repo, c.Developer, c.Subject, c.Authored}
		if info == nil && c.Authored > 0 {
			info = byChange[key]
		}
		if info == nil {
			info = &CommitInfo{Commit: c.Commit, Repo: repo, FromGit: fromGit}
			if c.Developer != "" {
				info.Owners = []string{c.Developer}
			} else {
				info.Owners = users[c.machine]
			}
			ix.commits = append(ix.commits, info)
		} else {
			// The newest copy is the one still in the history; the first
			// feature branch it was on is where the work was done.
			info.Hash, info.TS = c.Hash, c.TS
			if c.Subject != "" {
				info.Subject = c.Subject
			}
			if c.PR > 0 {
				info.PR = c.PR
			}
			if c.Branch != "" && (info.Branch == "" || model.MainlineBranch(info.Branch)) {
				info.Branch = c.Branch
			}
		}
		byHash[hash] = info
		if c.Authored > 0 {
			byChange[key] = info
		}
		c.info = info
		ix.byProject[c.Project] = append(ix.byProject[c.Project], c)
		if c.Branch != "" {
			k := [2]string{repo, c.Branch}
			ix.byBranch[k] = append(ix.byBranch[k], c)
		}
		if c.PR > 0 && model.MainlineBranch(c.Branch) {
			if ix.landed[repo] == nil {
				ix.landed[repo] = map[int]*CommitInfo{}
			}
			ix.landed[repo][c.PR] = info
		}
	}
	for _, list := range ix.byProject {
		sortCommitRows(list)
	}
	for _, list := range ix.byBranch {
		sortCommitRows(list)
	}
	return ix, nil
}

func sortCommitRows(list []*commitRow) {
	sort.SliceStable(list, func(i, j int) bool { return list[i].info.at() < list[j].info.at() })
}

// spentCall is a call as the attribution reads it.
type spentCall struct {
	Charge
	machine string
}

// mine reports whether a commit can be a call's: the same developer's, or
// where either names nobody, one reported by the same machine or for the same
// directory.
func (c *spentCall) mine(k *commitRow) bool {
	if c.Developer != "" && k.Developer != "" {
		return c.Developer == k.Developer
	}
	return c.machine == k.machine || c.Project == k.Project
}

// next is the first commit in list made at or after a call. Failing that, it
// is the last one made before the call but committed again after it: work that
// was amended into it. mainOnly leaves out commits that brought in a pull
// request or another branch, whose work was not done on the main one.
func (c *spentCall) next(list []*commitRow, window time.Duration, mainOnly bool) *CommitInfo {
	i := sort.Search(len(list), func(i int) bool { return list[i].info.at() >= c.TS })
	for _, k := range list[i:] {
		if k.info.at() > c.TS+int64(window.Seconds()) {
			break
		}
		if c.mine(k) && !(mainOnly && (k.info.PR > 0 || !model.MainlineBranch(k.info.Branch))) {
			return k.info
		}
	}
	for ; i > 0; i-- {
		k := list[i-1]
		if k.info.at() < c.TS-int64(window.Seconds()) {
			break
		}
		if c.mine(k) && k.info.TS >= c.TS && k.info.Authored > 0 && !(mainOnly && (k.info.PR > 0 || !model.MainlineBranch(k.info.Branch))) {
			return k.info
		}
	}
	return nil
}

// onBranch charges a call to a feature branch's next commit. After its last
// commit, the work is the pull request's until that is merged.
func (ix *commitIndex) onBranch(c *spentCall, branch string) bool {
	list := ix.byBranch[[2]string{c.Repo, branch}]
	if k := c.next(list, branchWindow, false); k != nil {
		c.Commit, c.PR, c.ByBranch = k, k.PR, true
		return true
	}
	for i := len(list) - 1; i >= 0; i-- {
		k := list[i]
		if !c.mine(k) || k.info.at() > c.TS {
			continue
		}
		if k.info.PR == 0 || k.info.at() < c.TS-int64(branchWindow.Seconds()) {
			return false
		}
		landed := ix.landed[c.Repo][k.info.PR]
		if landed == nil {
			c.PR, c.ByBranch = k.info.PR, true
			return true
		}
		if landed.TS < c.TS {
			return false
		}
		c.Commit, c.PR, c.ByBranch = landed, k.info.PR, true
		return true
	}
	return false
}

// laterBranch is a feature branch a session moved to.
type laterBranch struct {
	name  string
	first int64
}

// AttributeSpend calls fn with every call in the filter and what it was most
// likely spent on, and returns the commits it knows, whether or not anything
// was charged to them. The filter narrows the calls, never the commits, so
// spend inside a date range may be charged to a commit made after it.
//
// A call's commit is, in order:
//
//   - with a feature branch recorded, the next commit on that branch, or once
//     there are none, the pull request's merge;
//   - with the main branch recorded, the next commit on the branch the session
//     went on to create, since work often starts before its branch does, or
//     else the next commit made on the main branch itself;
//   - with no branch recorded, the next commit in the project.
func (s *Store) AttributeSpend(ctx context.Context, f Filter, fn func(Charge)) ([]*CommitInfo, error) {
	ix, err := s.loadCommits(ctx, f.DateFrom)
	if err != nil {
		return nil, err
	}
	moved := map[string][]laterBranch{}
	q, args := `SELECT session_uid, branch, MIN(ts) FROM call
		WHERE branch NOT IN ('', 'HEAD', 'main', 'master', 'trunk') AND ts > 0`, []any{}
	if f.DateFrom != nil {
		q += ` AND ts >= ?`
		args = append(args, f.DateFrom.Unix())
	}
	if err := eachRow(ctx, s.q, q+` GROUP BY session_uid, branch ORDER BY MIN(ts)`, args, func(r *sql.Rows) error {
		var uid string
		var b laterBranch
		err := r.Scan(&uid, &b.name, &b.first)
		moved[uid] = append(moved[uid], b)
		return err
	}); err != nil {
		return nil, fmt.Errorf("session branches: %w", err)
	}

	where, args := f.where("", "ts")
	err = eachRow(ctx, s.q, `SELECT session_uid, ts, project, machine, developer, branch, cost_usd, total_tokens FROM call`+where, args, func(r *sql.Rows) error {
		var c spentCall
		if err := r.Scan(&c.SessionUID, &c.TS, &c.Project, &c.machine, &c.Developer, &c.Branch, &c.Cost, &c.Tokens); err != nil {
			return err
		}
		if c.Branch == "HEAD" { // a detached checkout is on no branch
			c.Branch = ""
		}
		c.Recorded = c.Branch != ""
		c.Repo, c.FromGit = ix.group(c.machine, c.Project)
		if c.TS > 0 {
			ix.charge(&c, moved[c.SessionUID])
		}
		if c.Branch == "" && c.Commit != nil {
			c.Branch = c.Commit.Branch
		}
		fn(c.Charge)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("attribute spend: %w", err)
	}
	return ix.commits, nil
}

func (ix *commitIndex) charge(c *spentCall, moved []laterBranch) {
	switch {
	case c.Branch == "":
		if k := c.next(ix.byProject[c.Project], timeWindow, false); k != nil {
			c.Commit, c.PR = k, k.PR
		}
	case model.MainlineBranch(c.Branch):
		for _, b := range moved {
			if b.first < c.TS {
				continue
			}
			if b.first-c.TS <= int64(timeWindow.Seconds()) && ix.onBranch(c, b.name) {
				return
			}
			break
		}
		if k := c.next(ix.byBranch[[2]string{c.Repo, c.Branch}], timeWindow, true); k != nil {
			c.Commit, c.PR, c.ByBranch = k, k.PR, true
		}
	default:
		ix.onBranch(c, c.Branch)
	}
}

// eachRow runs a query and calls fn on each row.
func eachRow(ctx context.Context, q queryer, query string, args []any, fn func(*sql.Rows) error) error {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if err := fn(rows); err != nil {
			return err
		}
	}
	return rows.Err()
}

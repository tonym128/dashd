// Package gitlog reads recent commits of the projects agents worked in, so a
// commit can be shown with what it cost. It is off unless asked for.
package gitlog

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/tonym128/dashd/internal/model"
)

const maxSubject = 200

// maxOwn bounds the commits reported for one project, and maxHistory the ones
// read to work out their branches and pull requests.
const (
	maxOwn     = 2000
	maxHistory = 20000
)

// Collect returns the user's own commits made since a time in each project
// directory that is a git repository, with the branch and pull request each
// belongs to as far as the local repository can tell. A directory that is
// gone, or is not one, is skipped. Nothing is fetched and nothing is written.
//
// Checkouts of one repository made with git worktree share its history. A
// commit is reported for the checkout it was made in, or for the main one when
// no checkout remembers making it, so that parallel work is not mixed up.
func Collect(ctx context.Context, projects []string, since time.Time) []model.Commit {
	type checkout struct{ project, gitDir, repo string }
	var checkouts []checkout
	repos := map[string][]model.Commit{}
	made := map[string]map[string]bool{} // git directory → commits made there
	hasMain := map[string]bool{}
	for _, p := range projects {
		if !filepath.IsAbs(p) {
			continue
		}
		if fi, err := os.Stat(p); err != nil || !fi.IsDir() {
			continue
		}
		func() {
			ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
			defer cancel()
			g := repoAt{ctx, p}
			c := checkout{project: p}
			if c.gitDir, c.repo = g.dirs(); c.gitDir == "" {
				return
			}
			checkouts = append(checkouts, c)
			hasMain[c.repo] = hasMain[c.repo] || c.gitDir == c.repo
			if _, ok := repos[c.repo]; !ok {
				repos[c.repo] = g.commits(since)
			}
			if made[c.gitDir] == nil {
				made[c.gitDir] = g.madeHere(since)
			}
		}()
	}
	madeSomewhere := map[string]bool{}
	for _, m := range made {
		for h := range m {
			madeSomewhere[h] = true
		}
	}
	var out []model.Commit
	for _, c := range checkouts {
		for _, k := range repos[c.repo] {
			here := made[c.gitDir][k.Hash]
			if !madeSomewhere[k.Hash] {
				here = c.gitDir == c.repo || !hasMain[c.repo]
			}
			if here {
				k.Project = c.project
				out = append(out, k)
			}
		}
	}
	return out
}

// repoAt runs git in a directory.
type repoAt struct {
	ctx context.Context
	dir string
}

// git runs a command that only reads. The directory comes from an agent's log,
// so its repository config is not trusted: the settings that would run a
// program during a log are off, and so is fetching what a partial clone lacks.
func (g repoAt) git(args ...string) (string, error) {
	base := []string{"-C", g.dir, "-c", "core.fsmonitor=false", "-c", "log.showSignature=false", "-c", "core.hooksPath=/dev/null", "--no-pager"}
	cmd := exec.CommandContext(g.ctx, "git", append(base, args...)...)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_OPTIONAL_LOCKS=0", "GIT_NO_LAZY_FETCH=1")
	b, err := cmd.Output()
	return string(b), err
}

// dirs returns the checkout's own git directory and the repository's, which
// differ in a linked worktree.
func (g repoAt) dirs() (gitDir, repo string) {
	text, err := g.git("rev-parse", "--absolute-git-dir", "--git-common-dir")
	if err != nil {
		return "", ""
	}
	a, b, ok := strings.Cut(strings.TrimRight(text, "\r\n"), "\n")
	if !ok {
		return "", ""
	}
	clean := func(p string) string {
		p = strings.TrimSpace(p)
		if !filepath.IsAbs(p) {
			p = filepath.Join(g.dir, p)
		}
		if real, err := filepath.EvalSymlinks(p); err == nil {
			p = real
		}
		return filepath.Clean(p)
	}
	return clean(a), clean(b)
}

// madeHere is the commits this checkout's reflog says were made in it, rather
// than pulled, merged or checked out.
func (g repoAt) madeHere(since time.Time) map[string]bool {
	out := map[string]bool{}
	text, err := g.git("log", "-g", "--since="+since.UTC().Format(time.RFC3339),
		"--max-count="+strconv.Itoa(maxHistory), "--format=%H%x1f%gs", "HEAD", "--")
	if err != nil {
		return out
	}
	for _, line := range strings.Split(text, "\n") {
		if hash, what, ok := strings.Cut(line, "\x1f"); ok && madeBy(what) {
			out[hash] = true
		}
	}
	return out
}

func madeBy(reflog string) bool {
	for _, p := range []string{"commit", "cherry-pick", "revert", "am:"} {
		if strings.HasPrefix(reflog, p) {
			return true
		}
	}
	action, _, _ := strings.Cut(reflog, ":")
	for _, step := range []string{"(pick)", "(reword)", "(edit)", "(squash)", "(fixup)", "(continue)"} {
		if strings.HasSuffix(action, step) {
			return true
		}
	}
	return false
}

// commits returns the user's own commits. The author filter keeps a pulled
// history from being charged to local sessions.
func (g repoAt) commits(since time.Time) []model.Commit {
	refs := g.refs()
	args := []string{"log", "--no-ext-diff", "--no-textconv", "--since=" + since.UTC().Format(time.RFC3339),
		"--max-count=" + strconv.Itoa(maxHistory), "--format=" + logFormat, "--branches"}
	// A squash merge exists only on the remote's main branch until it is
	// pulled.
	if refs.remoteMain.hash != "" {
		args = append(args, refs.remoteMain.hash)
	}
	text, err := g.git(append(args, "--")...)
	if err != nil {
		return nil
	}
	h := parseHistory(text)
	h.place(refs)
	email, _ := g.git("config", "user.email")
	email = strings.TrimSpace(email)
	var out []model.Commit
	for _, c := range h.order {
		if len(c.parents) > 1 || email != "" && !strings.EqualFold(c.email, email) && !strings.EqualFold(c.mapped, email) {
			continue
		}
		if out = append(out, c.Commit); len(out) == maxOwn {
			break
		}
	}
	return out
}

// ref is a branch or a pull request's head.
type ref struct {
	name, hash, tree string
	pr               int
}

type refSet struct {
	branches []ref
	// main and remoteMain are the main branch here and on origin.
	main, remoteMain ref
	pulls            []ref
}

// refs lists the branches and the pull request heads already in the
// repository.
func (g repoAt) refs() refSet {
	var out refSet
	text, err := g.git("for-each-ref", "--format=%(refname)%1f%(objectname)%1f%(tree)%1f%(symref)",
		"refs/heads", "refs/remotes/origin", "refs/pull", "refs/merge-requests")
	if err != nil {
		return out
	}
	remotes := map[string]ref{}
	mainName := ""
	for _, line := range strings.Split(text, "\n") {
		f := strings.Split(strings.TrimRight(line, "\r"), "\x1f")
		if len(f) != 4 {
			continue
		}
		r := ref{hash: f[1], tree: f[2]}
		if name, ok := strings.CutPrefix(f[0], "refs/heads/"); ok {
			r.name = name
			out.branches = append(out.branches, r)
			continue
		}
		if f[0] == "refs/remotes/origin/HEAD" {
			mainName = strings.TrimPrefix(f[3], "refs/remotes/origin/")
			continue
		}
		if m := pullRef.FindStringSubmatch(f[0]); m != nil {
			r.pr = prNumber(m[1])
			out.pulls = append(out.pulls, r)
			continue
		}
		r.name = strings.TrimPrefix(f[0], "refs/remotes/origin/")
		remotes[r.name] = r
	}
	pick := func(name string) bool {
		for _, b := range out.branches {
			if b.name == name {
				out.main = b
			}
		}
		out.remoteMain = remotes[name]
		return out.main.hash != "" || out.remoteMain.hash != ""
	}
	if mainName == "" || !pick(mainName) {
		for _, name := range []string{"main", "master", "trunk"} {
			if pick(name) {
				break
			}
		}
	}
	return out
}

// The forms in which hosts name pull requests: refs a user has chosen to
// fetch, the subjects of merges and those of squash merges.
var (
	pullRef      = regexp.MustCompile(`^refs/(?:pull|merge-requests|remotes/origin/pr|remotes/origin/pull)/(\d+)(?:/head)?$`)
	mergeGitHub  = regexp.MustCompile(`^Merge pull request #(\d+) from [^/\s]+/(\S+)$`)
	mergeForgejo = regexp.MustCompile(`^Merge pull request '.*' \(#(\d+)\) from (\S+) into \S+$`)
	mergeBucket  = regexp.MustCompile(`^Merged in (\S+) \(pull request #(\d+)\)$`)
	mergeBranch  = regexp.MustCompile(`^Merge (?:remote-tracking )?branch '([^']+)'`)
	squashed     = regexp.MustCompile(`^(.*?)\s*\((?:pull request )?#(\d+)\)$`)
)

func prNumber(s string) int {
	n, err := strconv.Atoi(s)
	if err != nil || n <= 0 || n > 1e9 {
		return 0
	}
	return n
}

// mergeOf reads a merge commit's subject: the branch merged and its pull
// request, either of which may be unknown.
func mergeOf(subject string) (branch string, pr int) {
	for _, re := range []*regexp.Regexp{mergeGitHub, mergeForgejo} {
		if m := re.FindStringSubmatch(subject); m != nil {
			return m[2], prNumber(m[1])
		}
	}
	if m := mergeBucket.FindStringSubmatch(subject); m != nil {
		return m[1], prNumber(m[2])
	}
	if m := mergeBranch.FindStringSubmatch(subject); m != nil {
		return strings.TrimPrefix(m[1], "origin/"), 0
	}
	return "", 0
}

const logFormat = "%H%x1f%P%x1f%T%x1f%at%x1f%ct%x1f%ae%x1f%aE%x1f%s"

type entry struct {
	model.Commit
	parents             []string
	tree, email, mapped string
	placed              bool
}

type history struct {
	order  []*entry // newest first
	byHash map[string]*entry
}

func parseHistory(text string) history {
	h := history{byHash: map[string]*entry{}}
	for _, line := range strings.Split(text, "\n") {
		f := strings.SplitN(line, "\x1f", 8)
		if len(f) != 8 {
			continue
		}
		ts, err := strconv.ParseInt(f[4], 10, 64)
		if err != nil || ts <= 0 {
			continue
		}
		authored, err := strconv.ParseInt(f[3], 10, 64)
		if err != nil || authored <= 0 || authored > ts {
			authored = ts
		}
		subject := strings.ToValidUTF8(f[7], "")
		e := &entry{Commit: model.Commit{Hash: f[0], TS: ts, Authored: authored, Subject: subject},
			parents: strings.Fields(f[1]), tree: f[2], email: f[5], mapped: f[6]}
		h.order = append(h.order, e)
		h.byHash[e.Hash] = e
	}
	return h
}

// place works out the branch and pull request of every commit.
func (h history) place(refs refSet) {
	defer func() {
		for _, e := range h.order {
			for len(e.Subject) > maxSubject {
				_, n := utf8.DecodeLastRuneInString(e.Subject)
				e.Subject = e.Subject[:len(e.Subject)-n]
			}
		}
	}()
	mainName := refs.main.name
	if mainName == "" {
		mainName = refs.remoteMain.name
	}
	// The main branch's own line: commits made on it, squash merges among
	// them, and merges, each of which brought in a side branch.
	var merges, squashes []*entry
	for _, tip := range []string{refs.remoteMain.hash, refs.main.hash} {
		for e := h.byHash[tip]; e != nil && !e.placed; {
			e.placed, e.Branch = true, mainName
			if len(e.parents) > 1 {
				merges = append(merges, e)
			} else if m := squashed.FindStringSubmatch(e.Subject); m != nil {
				e.PR = prNumber(m[2])
				squashes = append(squashes, e)
			}
			if len(e.parents) == 0 {
				break
			}
			e = h.byHash[e.parents[0]]
		}
	}
	// Oldest first, so a merge claims only what no earlier one brought in.
	sort.SliceStable(merges, func(i, j int) bool { return merges[i].TS < merges[j].TS })
	for _, m := range merges {
		branch, pr := mergeOf(m.Subject)
		for _, p := range m.parents[1:] {
			h.walk(p, func(e *entry, _ int) {
				e.placed, e.Branch, e.PR = true, branch, pr
			})
		}
	}

	// What is left is on unmerged branches. A commit several of them hold
	// belongs to the one it is nearest the tip of: a branch started from
	// another one carries its commits too.
	nearest := map[*entry]int{}
	owner := map[*entry]*ref{}
	for i := range refs.branches {
		b := &refs.branches[i]
		if b.name == mainName {
			continue
		}
		h.walk(b.hash, func(e *entry, depth int) {
			if d, ok := nearest[e]; !ok || depth < d {
				nearest[e], owner[e] = depth, b
			}
		})
	}
	own := map[*ref][]*entry{}
	for _, e := range h.order {
		if b := owner[e]; b != nil {
			e.placed, e.Branch = true, b.name
			own[b] = append(own[b], e)
		}
	}
	for b, commits := range own {
		pr, until := pullOf(*b, commits, refs.pulls, squashes)
		for _, e := range commits {
			if pr > 0 && (until == 0 || e.Authored <= until) {
				e.PR = pr
			}
		}
	}
}

// pullOf finds a branch's pull request: a fetched pull request head at its
// tip, or the squash merge that left the main branch with the branch's exact
// files or took one of its commits' subject. until is when it was merged.
func pullOf(b ref, commits []*entry, pulls []ref, squashes []*entry) (pr int, until int64) {
	for _, p := range pulls {
		if p.hash == b.hash {
			return p.pr, 0
		}
	}
	subjects := map[string]int64{}
	for _, e := range commits {
		subjects[e.Subject] = e.Authored
	}
	for _, s := range squashes {
		if s.tree == b.tree && s.TS >= commits[0].Authored {
			return s.PR, s.TS
		}
	}
	for _, s := range squashes {
		title := squashed.FindStringSubmatch(s.Subject)[1]
		if at, ok := subjects[title]; ok && title != "" && s.TS >= at {
			return s.PR, s.TS
		}
	}
	return 0, 0
}

// walk visits the unplaced commits reachable from one, nearest first.
func (h history) walk(from string, visit func(e *entry, depth int)) {
	type step struct {
		e     *entry
		depth int
	}
	seen := map[*entry]bool{}
	var queue []step
	push := func(hash string, depth int) {
		if e := h.byHash[hash]; e != nil && !e.placed && !seen[e] {
			seen[e] = true
			queue = append(queue, step{e, depth})
		}
	}
	push(from, 0)
	for i := 0; i < len(queue); i++ {
		s := queue[i]
		for _, p := range s.e.parents {
			push(p, s.depth+1)
		}
		visit(s.e, s.depth)
	}
}

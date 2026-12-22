package gitlog

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/tonym128/dashd/internal/model"
)

// testRepo is a repository whose commits are a minute apart, starting an hour
// ago.
type testRepo struct {
	t    *testing.T
	dir  string
	tick *int
}

func newTestRepo(t *testing.T) testRepo {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	r := testRepo{t, filepath.Join(t.TempDir(), "repo"), new(int)}
	if err := os.MkdirAll(r.dir, 0o755); err != nil {
		t.Fatal(err)
	}
	r.run("init", "-q", "-b", "main")
	r.run("config", "user.email", "me@example.com")
	r.run("config", "user.name", "me")
	r.run("config", "commit.gpgsign", "false")
	r.commit("first")
	return r
}

func (r testRepo) run(args ...string) {
	r.t.Helper()
	*r.tick++
	at := time.Now().Add(time.Duration(*r.tick)*time.Minute - 2*time.Hour).Format(time.RFC3339)
	cmd := exec.Command("git", append([]string{"-C", r.dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_SYSTEM="+os.DevNull,
		"GIT_AUTHOR_DATE="+at, "GIT_COMMITTER_DATE="+at)
	if out, err := cmd.CombinedOutput(); err != nil {
		r.t.Fatalf("git %v: %v %s", args, err, out)
	}
}

func (r testRepo) commit(subject string) {
	r.t.Helper()
	file := filepath.Join(r.dir, fmt.Sprintf("f%d", *r.tick))
	if err := os.WriteFile(file, []byte(subject), 0o644); err != nil {
		r.t.Fatal(err)
	}
	r.run("add", "-A")
	r.run("commit", "-q", "-m", subject)
}

func (r testRepo) collect(dirs ...string) map[string]model.Commit {
	out := map[string]model.Commit{}
	for _, c := range Collect(context.Background(), append([]string{r.dir}, dirs...), time.Now().Add(-24*time.Hour)) {
		out[filepath.Base(c.Project)+": "+c.Subject] = c
	}
	return out
}

func TestCollectNamesBranchesAndPullRequests(t *testing.T) {
	r := newTestRepo(t)
	// Merged with a merge commit, and its branch deleted.
	r.run("switch", "-q", "-c", "merged")
	r.commit("m1")
	r.commit("m2")
	r.run("switch", "-q", "main")
	r.run("merge", "-q", "--no-ff", "-m", "Merge pull request #7 from someone/feat/merged", "merged")
	r.run("branch", "-D", "merged")
	// Squash merged: the main branch ends with the branch's exact files.
	r.run("switch", "-q", "-c", "squashed")
	r.commit("s1")
	r.commit("s2")
	r.run("switch", "-q", "main")
	r.run("merge", "-q", "--squash", "squashed")
	r.run("commit", "-q", "-m", "All of it (#8)")
	// Squash merged behind other work, so only the subject tells.
	r.run("switch", "-q", "-c", "single", "HEAD~1")
	r.commit("One change")
	r.run("switch", "-q", "main")
	r.run("cherry-pick", "single")
	r.run("commit", "-q", "--amend", "-m", "One change (#9)")
	// Two open branches, one started from the other.
	r.run("switch", "-q", "-c", "base")
	r.commit("b1")
	r.run("switch", "-q", "-c", "stacked")
	r.commit("t1")
	// An issue number inside a subject is not a pull request.
	r.run("switch", "-q", "main")
	r.commit("Fix #12 properly")

	got := r.collect()
	for subject, want := range map[string]struct {
		branch string
		pr     int
	}{
		"first": {"main", 0}, "m1": {"feat/merged", 7}, "m2": {"feat/merged", 7},
		"s1": {"squashed", 8}, "s2": {"squashed", 8}, "All of it (#8)": {"main", 8},
		"One change": {"single", 9}, "One change (#9)": {"main", 9},
		"b1": {"base", 0}, "t1": {"stacked", 0}, "Fix #12 properly": {"main", 0},
	} {
		c, ok := got["repo: "+subject]
		if !ok || c.Branch != want.branch || c.PR != want.pr {
			t.Errorf("%q: on %q for #%d (found %v), want %q #%d", subject, c.Branch, c.PR, ok, want.branch, want.pr)
		}
	}
	if len(got) != 11 {
		t.Errorf("%d commits, want 11 and no merges", len(got))
	}
}

func TestCollectKeepsAuthoredTimeThroughARebase(t *testing.T) {
	r := newTestRepo(t)
	r.run("switch", "-q", "-c", "work")
	r.commit("w1")
	r.commit("w2")
	before := r.collect()
	r.run("switch", "-q", "main")
	r.commit("moved on")
	r.run("switch", "-q", "work")
	r.run("rebase", "-q", "main")
	after := r.collect()
	for _, s := range []string{"repo: w1", "repo: w2"} {
		b, a := before[s], after[s]
		if a.Hash == b.Hash || a.Authored != b.Authored || a.TS <= b.TS || a.Branch != "work" {
			t.Errorf("%s: %+v then %+v", s, b, a)
		}
	}
}

func TestCollectReportsAWorktreesCommitsOnce(t *testing.T) {
	r := newTestRepo(t)
	other := filepath.Join(filepath.Dir(r.dir), "other")
	r.run("worktree", "add", "-q", "-b", "side", other)
	in := r
	in.dir = other
	in.commit("made in other")
	r.commit("made in repo")
	got := r.collect(other)
	if len(got) != 3 || got["other: made in other"].Branch != "side" || got["repo: made in repo"].Branch != "main" || got["repo: first"].Hash == "" {
		t.Errorf("%+v", got)
	}
}

func TestCollectSeesTheRemotesMainBranch(t *testing.T) {
	r := newTestRepo(t)
	r.commit("Squashed on the host (#3)")
	r.run("update-ref", "refs/remotes/origin/main", "HEAD")
	r.run("symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/main")
	r.run("reset", "-q", "--hard", "HEAD~1")
	if c := r.collect()["repo: Squashed on the host (#3)"]; c.PR != 3 || c.Branch != "main" {
		t.Errorf("%+v", c)
	}
}

func TestMergeOf(t *testing.T) {
	for subject, want := range map[string]struct {
		branch string
		pr     int
	}{
		"Merge pull request #12 from o/fix/a":              {"fix/a", 12},
		"Merge pull request 'T (x)' (#4) from b into main": {"b", 4},
		"Merged in topic (pull request #5)":                {"topic", 5},
		"Merge branch 'x' into main":                       {"x", 0},
		"Merge remote-tracking branch 'origin/y'":          {"y", 0},
		"Merge pull request #99999999999 from o/b":         {"b", 0},
		"Merge everything":                                 {"", 0},
	} {
		if b, pr := mergeOf(subject); b != want.branch || pr != want.pr {
			t.Errorf("%q: %q #%d", subject, b, pr)
		}
	}
}

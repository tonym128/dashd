package store

import (
	"context"
	"fmt"
	"math"
	"path/filepath"
	"testing"
	"time"

	"github.com/tonym128/dashd/internal/model"
)

// attribution is a store whose times are minutes from a fixed start.
type attribution struct {
	t     *testing.T
	st    *Store
	start time.Time
	n     int
}

func newAttribution(t *testing.T) *attribution {
	t.Helper()
	st, err := Open(filepath.Join(t.TempDir(), "c.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return &attribution{t: t, st: st, start: time.Now().Add(-20 * 24 * time.Hour).Truncate(time.Second)}
}

func (a *attribution) at(min int) time.Time { return a.start.Add(time.Duration(min) * time.Minute) }

// call spends a dollar in a session, and returns its uid.
func (a *attribution) call(uid, machine, project, developer, branch string, min int) {
	a.t.Helper()
	a.n++
	c := model.Call{SessionUID: uid, CallKey: fmt.Sprint(a.n), Agent: "claude", Project: project, Machine: machine,
		Model: "m", TotalTokens: 10, CostUSD: 1, Priced: true, Branch: branch}
	if min >= 0 {
		c.Time = a.at(min)
	}
	if err := a.st.AppendSession(model.SessionWrite{Session: model.Session{UID: uid, Agent: "claude", Project: project,
		Machine: machine, Developer: developer}, Calls: []model.Call{c}}); err != nil {
		a.t.Fatal(err)
	}
}

func (a *attribution) commit(machine string, c model.Commit, min int) {
	a.t.Helper()
	c.TS = a.at(min).Unix()
	if c.Authored == 0 {
		c.Authored = c.TS
	}
	if err := a.st.SaveCommits(machine, []model.Commit{c}); err != nil {
		a.t.Fatal(err)
	}
}

func (a *attribution) repo(machine, project, repo string) {
	a.t.Helper()
	if err := a.st.SaveProjectRepos(machine, []model.ProjectRepo{{Project: project, Repo: repo}}); err != nil {
		a.t.Fatal(err)
	}
}

// spend is dollars per commit hash, "" for none, and per pull request. Every
// call must be charged exactly once.
func (a *attribution) spend(f Filter) (commits map[string]float64, prs map[int]float64, branches map[string]float64) {
	a.t.Helper()
	commits, prs, branches = map[string]float64{}, map[int]float64{}, map[string]float64{}
	sum, calls := 0.0, 0
	if _, err := a.st.AttributeSpend(context.Background(), f, func(c Charge) {
		h := ""
		if c.Commit != nil {
			h = c.Commit.Hash
		}
		commits[h] += c.Cost
		prs[c.PR] += c.Cost
		branches[c.Branch] += c.Cost
		sum += c.Cost
		calls++
	}); err != nil {
		a.t.Fatal(err)
	}
	total, err := a.st.Totals(context.Background(), f)
	if err != nil {
		a.t.Fatal(err)
	}
	if math.Abs(total.Cost-sum) > 1e-9 || total.Calls != calls {
		a.t.Errorf("attributed %v in %d calls, the total is %v in %d", sum, calls, total.Cost, total.Calls)
	}
	return commits, prs, branches
}

func TestSpendFollowsTheRecordedBranch(t *testing.T) {
	a := newAttribution(t)
	// Two sessions side by side in one checkout, on different branches.
	for i := range 4 {
		a.call("one", "box", "/w", "", "feat/a", 10+i)
		a.call("two", "box", "/w", "", "feat/b", 10+i)
	}
	a.commit("box", model.Commit{Project: "/w", Hash: "bbbbbbb1", Branch: "feat/b"}, 20)
	a.commit("box", model.Commit{Project: "/w", Hash: "aaaaaaa1", Branch: "feat/a"}, 30)
	// More work on feat/b, then its squash merge and work after that.
	a.commit("box", model.Commit{Project: "/w", Hash: "bbbbbbb1", Branch: "feat/b", PR: 5}, 20)
	a.call("two", "box", "/w", "", "feat/b", 40)
	a.commit("box", model.Commit{Project: "/w", Hash: "5555555", Branch: "main", PR: 5}, 50)
	a.call("two", "box", "/w", "", "feat/b", 60)

	commits, prs, branches := a.spend(Filter{})
	if commits["aaaaaaa1"] != 4 || commits["bbbbbbb1"] != 4 || commits["5555555"] != 1 || commits[""] != 1 {
		t.Errorf("commits %v", commits)
	}
	if prs[5] != 5 || prs[0] != 5 {
		t.Errorf("pull requests %v", prs)
	}
	if branches["feat/a"] != 4 || branches["feat/b"] != 6 {
		t.Errorf("branches %v", branches)
	}
	// Narrowed, the parts still make the narrowed total.
	from, to := a.at(35), a.at(45)
	if commits, _, _ := a.spend(Filter{DateFrom: &from, DateTo: &to}); len(commits) != 1 || commits["5555555"] != 1 {
		t.Errorf("a commit after the range lost its spend: %v", commits)
	}
}

func TestSpendOnTheMainBranch(t *testing.T) {
	a := newAttribution(t)
	// Started on main, then branched: the work was for the branch.
	a.call("s", "box", "/w", "", "main", 1)
	a.call("s", "box", "/w", "", "feat", 5)
	a.commit("box", model.Commit{Project: "/w", Hash: "fffffff", Branch: "feat"}, 10)
	// Stayed on main while somebody's pull request landed.
	a.call("m", "box", "/w", "", "main", 2)
	a.commit("box", model.Commit{Project: "/w", Hash: "9999999", Branch: "main", PR: 9}, 3)
	a.commit("box", model.Commit{Project: "/w", Hash: "eeeeeee", Branch: "main"}, 20)
	commits, _, branches := a.spend(Filter{})
	if commits["fffffff"] != 2 || commits["eeeeeee"] != 1 || len(commits) != 2 {
		t.Errorf("commits %v", commits)
	}
	// The branch view reports what was recorded.
	if branches["main"] != 2 || branches["feat"] != 1 {
		t.Errorf("branches %v", branches)
	}
}

func TestSpendWithoutARecordedBranch(t *testing.T) {
	a := newAttribution(t)
	day := 24 * 60
	a.call("s", "box", "/w", "", "", 1)
	a.call("s", "box", "/w", "", "HEAD", 2)
	a.commit("box", model.Commit{Project: "/w", Hash: "1111111", Branch: "topic", PR: 3}, 10)
	a.call("s", "box", "/w", "", "", 11)        // too long before the next one
	a.call("s", "box", "/elsewhere", "", "", 1) // no commits known there
	a.call("undated", "box", "/w", "", "", -1)
	a.commit("box", model.Commit{Project: "/w", Hash: "2222222", Branch: "main"}, 6*day)
	a.call("s", "box", "/w", "", "", 6*day+5) // never committed
	commits, prs, branches := a.spend(Filter{})
	if commits["1111111"] != 2 || commits[""] != 4 || len(commits) != 2 || prs[3] != 2 || branches["topic"] != 2 {
		t.Errorf("commits %v pull requests %v branches %v", commits, prs, branches)
	}
}

func TestRebasedAndAmendedCommitsAreOneChange(t *testing.T) {
	a := newAttribution(t)
	a.call("s", "box", "/w", "", "feat", 1)
	a.commit("box", model.Commit{Project: "/w", Hash: "0000001", Subject: "one", Branch: "feat"}, 5)
	a.call("s", "box", "/w", "", "feat", 6)
	a.commit("box", model.Commit{Project: "/w", Hash: "0000002", Subject: "two", Branch: "feat"}, 10)
	a.call("s", "box", "/w", "", "feat", 15) // amended into the second
	// Rebased onto main and merged: new hashes, committed together.
	a.commit("box", model.Commit{Project: "/w", Hash: "000000a", Subject: "one", Branch: "main", Authored: a.at(5).Unix()}, 20)
	a.commit("box", model.Commit{Project: "/w", Hash: "000000b", Subject: "two", Branch: "main", Authored: a.at(10).Unix()}, 20)
	infos, err := a.st.AttributeSpend(context.Background(), Filter{}, func(Charge) {})
	if err != nil || len(infos) != 2 || infos[0].Branch != "feat" {
		t.Fatalf("%d changes (%v)", len(infos), err)
	}
	if commits, _, _ := a.spend(Filter{}); commits["000000a"] != 1 || commits["000000b"] != 2 {
		t.Errorf("%v", commits)
	}
}

func TestSpendAcrossCheckoutsAndDevelopers(t *testing.T) {
	a := newAttribution(t)
	for _, p := range [][2]string{{"a1", "/w/r"}, {"a1", "/w/r-tree"}, {"b1", "/home/b/r"}} {
		a.repo(p[0], p[1], "github.com/o/r")
	}
	// alice works in a worktree that is gone, and commits from the main one.
	a.call("a", "a1", "/w/r-tree", "alice", "feat", 1)
	a.call("b", "b1", "/home/b/r", "bob", "feat", 1)
	a.commit("a1", model.Commit{Project: "/w/r", Hash: "aaaaaaa", Branch: "feat", Developer: "alice"}, 5)
	a.commit("a1", model.Commit{Project: "/w/r-tree", Hash: "aaaaaaa", Branch: "feat", Developer: "alice"}, 5)
	commits, _, branches := a.spend(Filter{})
	if commits["aaaaaaa"] != 1 || commits[""] != 1 || branches["feat"] != 2 {
		t.Errorf("commits %v branches %v", commits, branches)
	}
	infos, _ := a.st.AttributeSpend(context.Background(), Filter{}, func(Charge) {})
	if len(infos) != 1 || len(infos[0].Owners) != 1 || infos[0].Owners[0] != "alice" {
		t.Errorf("%+v", infos)
	}
}

func TestSaveCommitsKeepsWhatWasKnown(t *testing.T) {
	a := newAttribution(t)
	stored := func() (branch, subject string, pr int) {
		if err := a.st.db.QueryRow(`SELECT branch, subject, pr FROM commit_log WHERE hash = 'abcdef1'`).Scan(&branch, &subject, &pr); err != nil {
			t.Fatal(err)
		}
		return
	}
	c := model.Commit{Project: "/w", Hash: "abcdef1", Subject: "s", Branch: "feat", PR: 4, Developer: "alice"}
	a.commit("box", c, 1)
	// Merged, its branch gone.
	c.Branch, c.PR = "main", 0
	a.commit("box", c, 1)
	if b, _, pr := stored(); b != "feat" || pr != 4 {
		t.Errorf("branch %q pull request %d", b, pr)
	}
	// Somebody else cannot rewrite it.
	c.Developer, c.Subject = "mallory", "mine now"
	a.commit("box", c, 1)
	if _, s, _ := stored(); s != "s" {
		t.Errorf("subject %q", s)
	}
	// Redaction turned on later takes the names back.
	c.Developer, c.Subject, c.Branch = "alice", "", "h:0011"
	a.commit("box", c, 1)
	if b, s, _ := stored(); b != "h:0011" || s != "" {
		t.Errorf("kept %q %q", b, s)
	}
}

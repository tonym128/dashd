package web

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/tonym128/dashd/internal/model"
)

// pushWork sends one $-priced call on a branch and a commit that follows it.
func pushWork(t *testing.T, f *teamFixture, token, machine, uid, branch, hash string) {
	t.Helper()
	at := f.srv.Generated().Add(-time.Hour)
	body := fmt.Sprintf(`{"machine":%q,"sessions":[{"mode":"replace","session":{"UID":%q,"Agent":"claude","Project":"/w/r",
		"Calls":[{"CallKey":"k","Model":"m","Time":%q,"TotalTokens":10,"CostUSD":2,"Priced":true,"Branch":%q}]}}],
		"project_repos":[{"project":"/w/r","repo":"github.com/o/r"}],
		"commits":[{"project":"/w/r","hash":%q,"ts":%d,"subject":%q,"branch":%q,"pr":7,"developer":"mallory"}]}`,
		machine, uid, at.Format(time.RFC3339), branch, hash, at.Unix()+60, "secret of "+uid, branch)
	if rec := f.do(t, token, http.MethodPost, "/api/ingest", body); rec.Code != http.StatusOK {
		t.Fatalf("push %s: %d %s", uid, rec.Code, rec.Body)
	}
}

// reconcile checks that a ranking's parts make its total.
func reconcile(t *testing.T, doc spendDoc) {
	t.Helper()
	sum, calls := doc.Unattributed.Cost, doc.Unattributed.Calls
	for _, e := range doc.Entries {
		sum, calls = sum+e.Cost, calls+e.Calls
	}
	if doc.More != nil {
		sum, calls = sum+doc.More.Cost, calls+doc.More.Calls
	}
	if doc.Private != nil {
		sum, calls = sum+doc.Private.Cost, calls+doc.Private.Calls
	}
	if math.Abs(sum-doc.Total.Cost) > 1e-9 || calls != doc.Total.Calls {
		t.Errorf("by %s: the parts make %v in %d calls, the total is %v in %d", doc.By, sum, calls, doc.Total.Cost, doc.Total.Calls)
	}
}

func TestCommitsKeepPrivateDevelopersPrivate(t *testing.T) {
	f := newTeamFixture(t)
	pushWork(t, f, "alice-push", "a-box", "sa", "alice-branch", "aaaaaaaaaa")
	pushWork(t, f, "bob-push", "b-box", "sb", "bob-branch", "bbbbbbbbbb")
	pushWork(t, f, "carol-push", "c-box", "sc", "carol-branch", "cccccccccc")
	for _, c := range []struct {
		token   string
		sees    []string
		private int
	}{
		{"alice", []string{"sa", "sb"}, 1}, {"nobody", []string{"sb"}, 2}, {"admin", []string{"sa", "sb", "sc"}, 0},
	} {
		for _, by := range []string{"commit", "branch", "pr"} {
			rec := f.do(t, c.token, http.MethodGet, "/api/commits?by="+by, "")
			var doc spendDoc
			if err := json.Unmarshal(rec.Body.Bytes(), &doc); rec.Code != http.StatusOK || err != nil {
				t.Fatalf("%s by %s: %d %v", c.token, by, rec.Code, err)
			}
			reconcile(t, doc)
			for _, e := range doc.Entries {
				if e.ByBranchPct != 100 {
					t.Errorf("%s by %s: %v%% by branch, though every call recorded one", c.token, by, e.ByBranchPct)
				}
			}
			hidden := 0
			if doc.Private != nil {
				hidden = doc.Private.Calls
			}
			if doc.Total.Calls != 3 || hidden != c.private {
				t.Errorf("%s by %s: %d private of %d", c.token, by, hidden, doc.Total.Calls)
			}
			seen := map[string]bool{}
			for _, uid := range c.sees {
				seen[uid] = true
			}
			for uid, name := range map[string]string{"sa": "alice", "sb": "bob", "sc": "carol"} {
				named := strings.Contains(rec.Body.String(), name+"-branch") || strings.Contains(rec.Body.String(), "secret of "+uid)
				if named && !seen[uid] {
					t.Errorf("%s by %s sees %s's work: %s", c.token, by, name, rec.Body)
				}
				if by != "pr" && !named && seen[uid] {
					t.Errorf("%s by %s does not see %s's work", c.token, by, name)
				}
			}
			if by == "commit" && doc.CommitsKnown != len(c.sees) {
				t.Errorf("%s is told of %d commits", c.token, doc.CommitsKnown)
			}
		}
		// The page itself is cached for everyone, so it names nothing.
		if body := f.do(t, c.token, http.MethodGet, "/?view=planning", "").Body.String(); strings.Contains(body, "secret of") {
			t.Errorf("%s's page carries commit subjects", c.token)
		}
	}
	if rec := f.do(t, "alice-push", http.MethodGet, "/api/commits", ""); rec.Code == http.StatusOK {
		t.Error("an ingest token can read commits")
	}
	if rec := f.do(t, "nobody", http.MethodGet, "/api/commits?developer=carol", ""); rec.Code != http.StatusForbidden {
		t.Errorf("filtering to a private developer: %d", rec.Code)
	}
}

func TestCommitsAPIRanksAndReconciles(t *testing.T) {
	srv, st := newTestServer(t)
	now := time.Now()
	if err := st.SaveProjectRepos("box", []model.ProjectRepo{{Project: "/w/a", Repo: "github.com/o/r"}}); err != nil {
		t.Fatal(err)
	}
	var commits []model.Commit
	for i, cost := range []float64{2, 9, 5} {
		at := now.Add(time.Duration(i-5) * time.Hour)
		spend(t, st, "a", "/w/a", at, cost)
		commits = append(commits, model.Commit{Project: "/w/a", Hash: fmt.Sprintf("abcdef0%d", i), TS: at.Unix() + 1, Subject: fmt.Sprintf("c%d", i), PR: i, Branch: "b"})
	}
	spend(t, st, "a", "/w/a", now, 1) // not committed yet
	commits = append(commits, model.Commit{Project: "/w/quiet", Hash: "0123456", TS: now.Unix(), Subject: "by hand"})
	if err := st.SaveCommits("box", commits); err != nil {
		t.Fatal(err)
	}
	get := func(q string) (spendDoc, int) {
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/commits?"+q, nil))
		var doc spendDoc
		if rec.Code == http.StatusOK {
			if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
				t.Fatal(err)
			}
			reconcile(t, doc)
		}
		return doc, rec.Code
	}
	hashes := func(doc spendDoc) string {
		var out []string
		for _, e := range doc.Entries {
			out = append(out, e.Hash)
		}
		return strings.Join(out, " ")
	}
	doc, _ := get("")
	if hashes(doc) != "abcdef01 abcdef02 abcdef00" || !doc.Estimate || doc.Unattributed.Cost != 1 || doc.Total.Cost != 17 ||
		doc.CommitsKnown != 4 || doc.CommitsUnused != 1 {
		t.Errorf("%s %+v", hashes(doc), doc)
	}
	if e := doc.Entries[0]; e.URL != "https://github.com/o/r/commit/abcdef01" || e.PRURL != "https://github.com/o/r/pull/1" || e.ByBranchPct != 0 {
		t.Errorf("%+v", e)
	}
	if doc, _ := get("sort=recent&limit=1"); hashes(doc) != "abcdef02" || doc.More == nil || doc.More.Entries != 2 {
		t.Errorf("newest first: %+v", doc)
	}
	if doc, _ := get("by=pr"); len(doc.Entries) != 2 || doc.Entries[0].PR != 1 || doc.Entries[0].Subject != "c1" || doc.Unattributed.Cost != 3 {
		t.Errorf("pull requests: %+v", doc)
	}
	if doc, _ := get("by=branch"); len(doc.Entries) != 1 || doc.Entries[0].Cost != 16 {
		t.Errorf("branches: %+v", doc)
	}
	for _, q := range []string{"by=author", "sort=name", "limit=0", "limit=x", "date_from=bad"} {
		if _, code := get(q); code != http.StatusBadRequest {
			t.Errorf("%s: %d", q, code)
		}
	}
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/commits", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST: %d", rec.Code)
	}
}

func TestRepositoryLinksOnlyToKnownHosts(t *testing.T) {
	for repo, want := range map[string][2]string{
		"github.com/o/r":       {"https://github.com/o/r/commit/abcdef1", "https://github.com/o/r/pull/4"},
		"gitlab.com/g/sub/r":   {"https://gitlab.com/g/sub/r/-/commit/abcdef1", "https://gitlab.com/g/sub/r/-/merge_requests/4"},
		"bitbucket.org/o/r":    {"https://bitbucket.org/o/r/commits/abcdef1", "https://bitbucket.org/o/r/pull-requests/4"},
		"codeberg.org/o/r":     {"https://codeberg.org/o/r/commit/abcdef1", "https://codeberg.org/o/r/pulls/4"},
		"git.example.com/o/r":  {},
		"github.com.evil/o/r":  {},
		"evil@github.com/o/r":  {},
		"github.com:80/o/r":    {},
		"github.com/o":         {},
		"github.com/o/r/x":     {},
		"github.com/../r":      {},
		"github.com/o/r?x=":    {},
		"github.com/o/r#x":     {},
		`github.com/o/"><b>`:   {},
		"github.com//r":        {},
		"javascript:alert(1)/": {},
		"":                     {},
	} {
		if c, p := commitURL(repo, "abcdef1"), pullURL(repo, 4); c != want[0] || p != want[1] {
			t.Errorf("%q: %q %q", repo, c, p)
		}
	}
	for _, hash := range []string{"", "abc", "../../../x", "ABCDEF1", "abcdef1?x"} {
		if got := commitURL("github.com/o/r", hash); got != "" {
			t.Errorf("%q: %q", hash, got)
		}
	}
	if got := pullURL("github.com/o/r", 0); got != "" {
		t.Error(got)
	}
}

func TestIngestBoundsBranchesAndPullRequests(t *testing.T) {
	if got := cleanBranch("a\x00b\n" + strings.Repeat("é", 300)); len(got) > maxBranchName || !strings.HasPrefix(got, "abé") {
		t.Errorf("%q", got)
	}
	srv, st := newTestServer(t)
	now := time.Now().Unix()
	body := fmt.Sprintf(`{"machine":"box","commits":[{"project":"/w","hash":"abcdef1","ts":%d,"authored":%d,"pr":-3}]}`, now, now+500)
	if rec := adminPost(srv, "/api/ingest", body, "127.0.0.1:1"); rec.Code != http.StatusOK {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	var authored int64
	var pr int
	if err := st.DB().QueryRow(`SELECT authored, pr FROM commit_log`).Scan(&authored, &pr); err != nil || authored != now || pr != 0 {
		t.Errorf("authored %d, want %d; pull request %d; %v", authored, now, pr, err)
	}
}

func TestCommitRowsAreEscapedAndLinked(t *testing.T) {
	var got struct{ Body, Foot, Note, Bad string }
	runDashboardJS(t, jsConfig{Ids: []string{"commits-tbody", "commits-tfoot", "commits-note", "commits-name-head"}}, `async () => {
		const sum = { cost_usd: 1, calls: 1, total_tokens: 1, pct: 50 };
		const entry = { ...sum, hash: 'abcdef123456', subject: '<b>"fix"', branch: '"><i>', repo: 'github.com/o/r', ts: 1,
			pr: 4, url: 'https://github.com/o/r/commit/abcdef123456', pr_url: 'https://github.com/o/r/pull/4' };
		const doc = { by: 'commit', entries: [entry], total: sum, unattributed: sum, private: sum };
		renderCommits(doc);
		const out = { Body: elements.get('commits-tbody').innerHTML, Foot: elements.get('commits-tfoot').innerHTML,
			Note: elements.get('commits-note').textContent };
		renderCommits({ ...doc, entries: [{ ...entry, url: 'javascript:alert(1)', pr_url: 'http://github.com/' }] });
		out.Bad = elements.get('commits-tbody').innerHTML;
		return out;
	}`, &got)
	if strings.Contains(got.Body, "<b>") || strings.Contains(got.Body, "<i>") ||
		!strings.Contains(got.Body, `href="https://github.com/o/r/commit/abcdef123456"`) || !strings.Contains(got.Body, `href="https://github.com/o/r/pull/4"`) {
		t.Errorf("%s", got.Body)
	}
	for _, want := range []string{"Unattributed", "Private developers", "Total"} {
		if !strings.Contains(got.Foot, want) {
			t.Errorf("the footer lacks %q", want)
		}
	}
	if !strings.Contains(got.Note, "$1.00 of $1.00 (50.0%) is unattributed") {
		t.Errorf("note %q", got.Note)
	}
	if strings.Contains(got.Bad, "href") {
		t.Errorf("linked to an address that is not https: %s", got.Bad)
	}
}

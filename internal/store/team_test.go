package store

import (
	"context"
	"testing"
	"time"

	"github.com/tonym128/dashd/internal/model"
)

func TestTokensStoreOnlyHashes(t *testing.T) {
	st := openTeamStore(t)
	ctx := context.Background()
	tok, secret, err := st.CreateToken(TokenRoleIngest, "alice", "laptop", "l")
	if err != nil {
		t.Fatal(err)
	}
	res, err := st.QueryReadOnly(ctx, "SELECT hash FROM api_token", 5)
	if err != nil || len(res.Rows) != 1 || res.Rows[0][0] == secret || res.Rows[0][0] != HashToken(secret) {
		t.Fatalf("stored %+v, %v", res, err)
	}
	got, ok, err := st.LookupToken(ctx, HashToken(secret))
	if err != nil || !ok || got.ID != tok.ID || got.Developer != "alice" || got.Machine != "laptop" {
		t.Fatalf("lookup = %+v %v %v", got, ok, err)
	}
	if _, _, found, _ := st.TokenHash(ctx, tok.ID); !found {
		t.Error("TokenHash missed")
	}
	if c, _ := st.TokenCounts(ctx); c[TokenRoleIngest] != 1 {
		t.Errorf("counts = %v", c)
	}
	if ok, _ := st.RevokeToken(tok.ID); !ok {
		t.Fatal("revoke failed")
	}
	if _, ok, _ := st.LookupToken(ctx, HashToken(secret)); ok {
		t.Error("revoked token still looks up")
	}
	if c, _ := st.TokenCounts(ctx); c[TokenRoleIngest] != 0 {
		t.Errorf("counts after revoke = %v", c)
	}
	// Only ingest tokens bind a machine; roles and names are checked.
	for _, bad := range [][3]string{{TokenRoleRead, "", "laptop"}, {"root", "", ""}, {TokenRoleRead, "-x", ""}} {
		if _, _, err := st.CreateToken(bad[0], bad[1], bad[2], ""); err == nil {
			t.Errorf("CreateToken%v accepted", bad)
		}
	}
	for name, want := range map[string]bool{"alice": true, "a.b@c-d_e": true, "": false, "-a": false, "a b": false} {
		if ValidDeveloper(name) != want {
			t.Errorf("ValidDeveloper(%q) != %v", name, want)
		}
	}
}

func TestResolveIngestOwnerByDeveloper(t *testing.T) {
	st := openTeamStore(t)
	write := func(uid, machine, dev string) {
		t.Helper()
		if err := st.ReplaceSession(model.SessionWrite{Session: model.Session{UID: uid, Agent: "claude", Machine: machine, Developer: dev}}); err != nil {
			t.Fatal(err)
		}
	}
	write("u", "laptop", "alice")
	for _, c := range []struct{ machine, dev, want string }{
		{"laptop", "alice", "u"},
		{"laptop", "", "u"},
		{"laptop", "bob", "laptop::bob::u"},
		{"desk", "alice", "desk::alice::u"},
		{"desk", "", "desk::u"},
	} {
		got, err := st.ResolveIngestOwner("u", c.machine, c.dev)
		if err != nil || got != c.want {
			t.Errorf("ResolveIngestOwner(u, %q, %q) = %q, %v; want %q", c.machine, c.dev, got, err, c.want)
		}
	}
}

func TestDeveloperAndRepoStats(t *testing.T) {
	st := openTeamStore(t)
	ctx := context.Background()
	at := time.Now().Add(-time.Hour)
	add := func(uid, machine, project, dev string, cost float64) {
		t.Helper()
		if err := st.ReplaceSession(model.SessionWrite{
			Session: model.Session{UID: uid, Agent: "claude", Machine: machine, Project: project, Developer: dev},
			Calls:   []model.Call{{SessionUID: uid, CallKey: "1", Model: "m", Time: at, InputTokens: 10, TotalTokens: 10, CostUSD: cost, Priced: true}},
		}); err != nil {
			t.Fatal(err)
		}
	}
	add("a", "laptop", "/home/a/r", "alice", 1)
	add("b", "desk", "/src/r", "bob", 2)
	add("c", "desk", "/src/other", "", 4)
	if err := st.SaveProjectRepos("laptop", []model.ProjectRepo{{Project: "/home/a/r", Repo: "github.com/o/r"}}); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveProjectRepos("desk", []model.ProjectRepo{{Project: "/src/r", Repo: "github.com/o/r"}, {Project: "", Repo: "x"}}); err != nil {
		t.Fatal(err)
	}
	devs, err := st.DeveloperStats(ctx, Filter{})
	if err != nil || len(devs) != 3 {
		t.Fatalf("developers = %+v %v", devs, err)
	}
	repos, err := st.RepoStats(ctx, Filter{}, 10)
	if err != nil {
		t.Fatal(err)
	}
	var shared *RepoStat
	for i := range repos {
		if repos[i].Repo == "github.com/o/r" {
			shared = &repos[i]
		}
	}
	if shared == nil || !shared.Known || shared.Calls != 2 || shared.Developers != 2 || shared.ByDeveloper["bob"] != 2 {
		t.Fatalf("repos = %+v", repos)
	}
	only, err := st.DeveloperStats(ctx, Filter{Developers: []string{"bob"}})
	if err != nil || len(only) != 1 || only[0].Cost != 2 {
		t.Errorf("filtered = %+v %v", only, err)
	}
	if err := st.SetSharing("bob", true); err != nil {
		t.Fatal(err)
	}
	list, _ := st.Developers(ctx)
	shares := map[string]bool{}
	for _, d := range list {
		shares[d.Name] = d.Share
	}
	if !shares["bob"] || shares["alice"] {
		t.Errorf("developers = %+v", list)
	}
	// The session filter and spend rows see the developer too.
	spend, err := st.SpendSince(ctx, []time.Time{at.Add(-time.Minute)})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, r := range spend {
		found = found || r.Developer == "alice"
	}
	if !found {
		t.Errorf("spend rows = %+v", spend)
	}
}

func openTeamStore(t *testing.T) *Store {
	t.Helper()
	st, err := Open(t.TempDir() + "/t.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

package store

import (
	"context"
	"strings"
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

func TestUsersAndSessions(t *testing.T) {
	st := openTeamStore(t)
	ctx := context.Background()
	if err := st.SaveUser(User{Email: " Alice@Example.com ", Role: UserRoleAdmin, Developer: "alice", Name: "A"}); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []User{
		{Email: "nope", Role: UserRoleRead},
		{Email: "Name <x@y.z>", Role: UserRoleRead},
		{Email: "b@example.com", Role: "root"},
		{Email: "b@example.com", Role: UserRoleRead, Developer: "bad name"},
		{Email: "b@example.com", Role: UserRoleRead, Name: strings.Repeat("x", 201)},
	} {
		if err := st.SaveUser(bad); err == nil {
			t.Errorf("SaveUser(%+v) accepted", bad)
		}
	}
	u, ok, err := st.User(ctx, "ALICE@example.com")
	if err != nil || !ok || u.Role != UserRoleAdmin || u.Developer != "alice" {
		t.Fatalf("user = %+v %v %v", u, ok, err)
	}
	if devs, _ := st.Developers(ctx); len(devs) != 1 {
		t.Errorf("developer not recorded: %+v", devs)
	}
	if n, _ := st.AdminUsers(ctx); n != 1 {
		t.Errorf("admins = %d", n)
	}
	secret, err := st.CreateSession("alice@example.com", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if got, ok, _ := st.LookupSession(ctx, secret); !ok || got.Email != "alice@example.com" {
		t.Errorf("lookup = %+v %v", got, ok)
	}
	for _, bad := range []string{"", "dashd_x", secret + "x", sessionPrefix + strings.Repeat("a", 120)} {
		if _, ok, _ := st.LookupSession(ctx, bad); ok {
			t.Errorf("LookupSession(%q) found", bad)
		}
	}
	res, _ := st.QueryReadOnly(ctx, "SELECT hash FROM web_session", 5)
	if len(res.Rows) != 1 || res.Rows[0][0] == secret {
		t.Errorf("session stored in the clear: %+v", res)
	}
	if users, _ := st.Users(ctx); len(users) != 1 || users[0].Sessions != 1 {
		t.Errorf("users = %+v", users)
	}
	// Sign-ins record the subject once, and the name each time.
	_ = st.RecordLogin("alice@example.com", "s1", "Alice")
	_ = st.RecordLogin("alice@example.com", "s2", "")
	u, _, _ = st.User(ctx, "alice@example.com")
	if u.Subject != "s1" || u.Name != "Alice" || u.LastLogin == 0 {
		t.Errorf("after logins = %+v", u)
	}
	_ = st.ResetSubject("alice@example.com")
	if u, _, _ = st.User(ctx, "alice@example.com"); u.Subject != "" {
		t.Error("subject not reset")
	}
	// Expired and ended sessions do not look up.
	short, _ := st.CreateSession("alice@example.com", -time.Second)
	if _, ok, _ := st.LookupSession(ctx, short); ok {
		t.Error("expired session found")
	}
	if err := st.EndSession(secret); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := st.LookupSession(ctx, secret); ok {
		t.Error("ended session found")
	}
	// Disabling signs out; deleting removes.
	again, _ := st.CreateSession("alice@example.com", time.Hour)
	if err := st.SaveUser(User{Email: "alice@example.com", Role: UserRoleAdmin, Disabled: true}); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := st.LookupSession(ctx, again); ok {
		t.Error("disabled user's session found")
	}
	if n, _ := st.AdminUsers(ctx); n != 0 {
		t.Errorf("disabled admin counted: %d", n)
	}
	if n, err := st.EndSessions("alice@example.com"); err != nil || n != 0 {
		t.Errorf("EndSessions = %d %v", n, err)
	}
	if ok, _ := st.DeleteUser("alice@example.com"); !ok {
		t.Error("delete failed")
	}
	if ok, _ := st.DeleteUser("alice@example.com"); ok {
		t.Error("deleted twice")
	}
	if DeveloperForEmail(strings.Repeat("a", 70)+"@x.io") != "" || DeveloperForEmail("bo@x.io") != "bo@x.io" {
		t.Error("DeveloperForEmail")
	}
	if v, err := st.SchemaVersion(); err != nil || v < 17 {
		t.Errorf("schema = %d %v", v, err)
	}
}

func TestAssignDeveloper(t *testing.T) {
	st := openTeamStore(t)
	ctx := context.Background()
	at := time.Now().Add(-time.Hour)
	write := func(uid, dev string) {
		t.Helper()
		if err := st.ReplaceSession(model.SessionWrite{Session: model.Session{UID: uid, Agent: "claude", Machine: "box", Developer: dev},
			Calls: []model.Call{{CallKey: uid + "-1", Model: "m", Time: at}, {CallKey: uid + "-2", Model: "m", Time: at}}}); err != nil {
			t.Fatal(err)
		}
	}
	write("nobody", "")
	write("alices", "alice")
	calls, sessions, err := st.AssignDeveloper("admin")
	if err != nil || calls != 2 || sessions != 1 {
		t.Fatalf("AssignDeveloper = %d calls, %d sessions, %v; want 2, 1", calls, sessions, err)
	}
	res, err := st.QueryReadOnly(ctx, "SELECT developer, COUNT(*) FROM call GROUP BY developer ORDER BY developer", 10)
	if err != nil || len(res.Rows) != 2 || res.Rows[0][0] != "admin" || res.Rows[1][0] != "alice" {
		t.Errorf("calls by developer: %+v %v", res, err)
	}
	devs, _ := st.Developers(ctx)
	if len(devs) != 2 || devs[0].Name != "admin" || devs[0].Share {
		t.Errorf("developers = %+v; want admin added, private", devs)
	}
	if calls, _, _ := st.AssignDeveloper("admin"); calls != 0 {
		t.Errorf("second assign changed %d calls", calls)
	}
	if _, _, err := st.AssignDeveloper("bad name!"); err == nil {
		t.Error("bad name accepted")
	}
	if err := st.EnsureDeveloper("admin"); err != nil {
		t.Error(err)
	}
}

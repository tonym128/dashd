package main

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tonym128/dashd/internal/store"
)

func TestUserCommands(t *testing.T) {
	db := filepath.Join(t.TempDir(), "u.db")
	cli := func(args ...string) (string, int) {
		var out bytes.Buffer
		code := runCLI(append(args, "-db", db), &out, &out)
		return out.String(), code
	}
	if out, _ := cli("user", "list"); !strings.Contains(out, "No single sign-on users") {
		t.Errorf("empty list: %s", out)
	}
	if out, code := cli("user", "add", "-email", "Alice@Example.com"); code != 0 || !strings.Contains(out, "alice@example.com may sign in as read, developer alice@example.com") {
		t.Errorf("add: %d %s", code, out)
	}
	if out, code := cli("user", "add", "-email", "alice@example.com", "-role", "admin"); code != 0 || !strings.Contains(out, "as admin, developer alice@example.com") {
		t.Errorf("promote keeps developer: %d %s", code, out)
	}
	if out, code := cli("user", "add", "-email", "bob@example.com", "-developer", "bob", "-disabled"); code != 0 || !strings.Contains(out, "(disabled)") {
		t.Errorf("add disabled: %d %s", code, out)
	}
	out, _ := cli("user", "list")
	if !strings.Contains(out, "alice@example.com") || !strings.Contains(out, "disabled") || !strings.Contains(out, "never") {
		t.Errorf("list: %s", out)
	}
	st, err := store.Open(db)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = st.CreateSession("alice@example.com", time.Hour)
	_ = st.RecordLogin("alice@example.com", "s", "Alice")
	st.Close()
	if out, _ := cli("user", "list"); !strings.Contains(out, "active") {
		t.Errorf("list after login: %s", out)
	}
	if out, code := cli("user", "signout", "-email", "alice@example.com"); code != 0 || !strings.Contains(out, "1 browser") {
		t.Errorf("signout: %d %s", code, out)
	}
	if out, code := cli("user", "remove", "-email", "alice@example.com"); code != 0 || !strings.Contains(out, "Removed") {
		t.Errorf("remove: %d %s", code, out)
	}
	for _, args := range [][]string{
		{"user", "remove", "-email", "alice@example.com"},
		{"user", "add"},
		{"user", "add", "-email", "x@example.com", "-role", "ingest"},
		{"user", "signout"},
		{"user"},
	} {
		if out, code := cli(args...); code == 0 {
			t.Errorf("%v succeeded: %s", args, out)
		}
	}
}

func TestSSOConfigFromFlags(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "s.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if c, err := ssoConfig(options{}, st); c != nil || err != nil {
		t.Errorf("off: %v %v", c, err)
	}
	good := options{oidcIssuer: "https://idp.example", oidcClientID: "c", oidcAdmins: "Boss@Example.com",
		oidcAllowedDomains: "@Corp.example", oidcName: "Corp", oidcSessionTTL: time.Hour, publicURL: "https://dashd.example",
		adminToken: "a", ingestToken: "i", machineTokensFile: "m"}
	c, err := ssoConfig(good, st)
	if err != nil || c.Admins[0] != "boss@example.com" || c.AllowedDomains[0] != "corp.example" || c.Name != "Corp" {
		t.Fatalf("good: %+v %v", c, err)
	}
	sum := authSummary(good, c)
	if !sum.StaticAdmin || sum.SSO == nil || len(sum.StaticTokens) != 3 || sum.SSO.SessionTTL != "1h0m0s" {
		t.Errorf("summary = %+v", sum)
	}
	if s := authSummary(options{}, nil); s.StaticAdmin || s.SSO != nil || len(s.StaticTokens) != 0 {
		t.Errorf("empty summary = %+v", s)
	}
	for name, mut := range map[string]func(*options){
		"client without issuer": func(o *options) { *o = options{oidcClientID: "c"} },
		"no client id":          func(o *options) { o.oidcClientID = "" },
		"http issuer":           func(o *options) { o.oidcIssuer = "http://idp.example" },
		"bad admin":             func(o *options) { o.oidcAdmins = "boss" },
		"bad domain":            func(o *options) { o.oidcAllowedDomains = "corp" },
		"bad public url":        func(o *options) { o.publicURL = "dashd.example" },
		"short ttl":             func(o *options) { o.oidcSessionTTL = time.Minute },
	} {
		o := good
		mut(&o)
		if _, err := ssoConfig(o, st); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	// Single sign-on counts as protecting a dashboard on the network.
	if err := checkExposure(options{addr: "0.0.0.0:8080", oidcIssuer: "https://idp.example"}); err != nil {
		t.Errorf("exposure with SSO: %v", err)
	}
}

package main

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tonym128/dashd/internal/store"
)

func TestTokenAndDeveloperCommands(t *testing.T) {
	db := filepath.Join(t.TempDir(), "t.db")
	cli := func(args ...string) (string, int) {
		var out, errOut bytes.Buffer
		code := runCLI(append(args, "-db", db), &out, &errOut)
		return out.String() + errOut.String(), code
	}
	out, code := cli("token", "create", "-role", "ingest", "-developer", "alice", "-machine", "laptop", "-label", "alice's laptop")
	if code != 0 || !strings.HasPrefix(out, "dashd_") || !strings.Contains(out, "developer alice") || !strings.Contains(out, "machine laptop") {
		t.Fatalf("create: %d %s", code, out)
	}
	secret := strings.SplitN(out, "\n", 2)[0]
	out, code = cli("token", "create", "-role", "read")
	if code != 0 || !strings.Contains(out, "Issue an admin token") {
		t.Errorf("read token without admin should warn: %s", out)
	}
	if out, code = cli("token", "create", "-role", "root"); code == 0 {
		t.Errorf("bad role accepted: %s", out)
	}
	if out, code = cli("token", "create", "-role", "read", "-developer", "bad name!"); code == 0 {
		t.Errorf("bad developer accepted: %s", out)
	}

	out, code = cli("token", "list")
	if code != 0 || !strings.Contains(out, "alice") || strings.Contains(out, secret) {
		t.Fatalf("list: %d %s", code, out)
	}
	st, err := store.Open(db)
	if err != nil {
		t.Fatal(err)
	}
	toks, _ := st.Tokens(context.Background())
	st.Close()
	if len(toks) != 2 {
		t.Fatalf("tokens = %+v", toks)
	}
	var id string
	for _, tok := range toks {
		if tok.Developer == "alice" {
			id = tok.ID
		}
	}
	if out, code = cli("token", "revoke", "-id", id); code != 0 || !strings.Contains(out, "Revoked") {
		t.Errorf("revoke: %d %s", code, out)
	}
	if _, code = cli("token", "revoke", "-id", id); code == 0 {
		t.Error("revoking twice succeeded")
	}
	if _, code = cli("token", "revoke"); code == 0 {
		t.Error("revoke without -id succeeded")
	}
	if out, _ = cli("token", "list"); !strings.Contains(out, "revoked") {
		t.Errorf("list after revoke: %s", out)
	}
	if out, code = cli("token"); code == 0 || !strings.Contains(out, "create, list, revoke") {
		t.Errorf("bare token: %d %s", code, out)
	}
	if _, code = cli("token", "frob"); code == 0 {
		t.Error("unknown subcommand accepted")
	}

	if out, _ = cli("developer", "list"); !strings.Contains(out, "alice") || !strings.Contains(out, "private") {
		t.Errorf("developer list: %s", out)
	}
	if out, code = cli("developer", "share", "-developer", "alice"); code != 0 || !strings.Contains(out, "shared") {
		t.Errorf("share: %d %s", code, out)
	}
	if out, _ = cli("developer", "list"); !strings.Contains(out, "shared with the team") {
		t.Errorf("list after share: %s", out)
	}
	if out, code = cli("developer", "unshare", "-developer", "alice"); code != 0 || !strings.Contains(out, "private") {
		t.Errorf("unshare: %d %s", code, out)
	}
	if _, code = cli("developer", "share"); code == 0 {
		t.Error("share without -developer succeeded")
	}
	if out, code = cli("developer", "assign", "-developer", "admin"); code != 0 || !strings.Contains(out, "Assigned 0 calls") {
		t.Errorf("assign: %d %s", code, out)
	}
	if _, code = cli("developer", "assign"); code == 0 {
		t.Error("assign without -developer succeeded")
	}
}

func TestTokenListEmpty(t *testing.T) {
	db := filepath.Join(t.TempDir(), "t.db")
	var out bytes.Buffer
	if code := runCLI([]string{"token", "list", "-db", db}, &out, &out); code != 0 || !strings.Contains(out.String(), "No tokens") {
		t.Errorf("%s", out.String())
	}
	out.Reset()
	if code := runCLI([]string{"developer", "list", "-db", db}, &out, &out); code != 0 || !strings.Contains(out.String(), "No developers") {
		t.Errorf("%s", out.String())
	}
}

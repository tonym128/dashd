package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tonym128/dashd/internal/store"
)

// restoreFixture is a database with 2 calls, 1 of them pruned since the backup.
func restoreFixture(t *testing.T) (db, bak string) {
	t.Helper()
	db = seededDB(t)
	bak = filepath.Join(filepath.Dir(db), "d.db.20260101-000000.bak")
	if out, code := cli(t, "backup", "-db", db, "-out", bak); code != 0 {
		t.Fatal(out)
	}
	st, err := store.Open(db)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.ForgetSession("sb"); err != nil {
		t.Fatal(err)
	}
	return db, bak
}

func dbCalls(t *testing.T, path string) int64 {
	t.Helper()
	i, err := store.InspectFile(context.Background(), path, false)
	if err != nil {
		t.Fatal(err)
	}
	return i.Calls
}

func TestRestoreAsksFirst(t *testing.T) {
	db, bak := restoreFixture(t)
	o := options{db: db, restoreFrom: bak}
	ctx := context.Background()
	run := func(ctx context.Context, answer string, tty bool) (string, error) {
		var out bytes.Buffer
		err := runRestore(ctx, o, strings.NewReader(answer), tty, &out)
		return out.String(), err
	}

	// A "y" that did not come from a terminal is not a confirmation.
	if _, err := run(ctx, "y\n", false); err == nil || !strings.Contains(err.Error(), "-yes") {
		t.Errorf("not a terminal: %v", err)
	}
	for _, answer := range []string{"", "\n", "n\n", "maybe\n"} {
		if out, err := run(ctx, answer, true); err != nil || !strings.Contains(out, "Nothing changed") {
			t.Errorf("answer %q: %v\n%s", answer, err, out)
		}
	}
	o.validateOnly = true
	if out, err := run(ctx, "", false); err != nil || !strings.Contains(out, "passes the integrity check") {
		t.Errorf("-validate: %v\n%s", err, out)
	}
	o.validateOnly = false
	if n := dbCalls(t, db); n != 1 {
		t.Fatalf("%d calls before anything was confirmed, want 1", n)
	}

	out, err := run(ctx, "y\n", true)
	if err != nil {
		t.Fatal(err)
	}
	if n := dbCalls(t, db); n != 2 {
		t.Errorf("%d calls after the restore, want 2", n)
	}
	_, rest, _ := strings.Cut(out, "Saved the previous database to ")
	saved, _, _ := strings.Cut(rest, "\n")
	if n := dbCalls(t, saved); n != 1 {
		t.Errorf("saved copy has %d calls, want 1", n)
	}
}

func TestRestorePromptEndsOnInterrupt(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if ok, err := confirm(ctx, r); ok || err == nil {
		t.Errorf("confirm = %v, %v", ok, err)
	}
}

func TestRestoreCLI(t *testing.T) {
	db, bak := restoreFixture(t)

	st, err := store.Open(db)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.CreateToken("read", "", "", ""); err != nil {
		t.Fatal(err)
	}
	if out, code := cli(t, "restore", bak, "-db", db, "-yes"); code == 0 || !strings.Contains(out, "is in use") {
		t.Errorf("with the database open: %d %s", code, out)
	}
	if out, code := cli(t, "restore", "-validate", bak, "-db", db); code != 0 {
		t.Errorf("-validate with the database open: %d %s", code, out)
	}
	st.Close()

	if out, code := cli(t, "restore", "-db", db, "-yes"); code == 0 || !strings.Contains(out, "restore FILE") {
		t.Errorf("no file: %d %s", code, out)
	}
	if out, code := cli(t, "restore", db+".nope", "-db", db, "-yes"); code == 0 {
		t.Errorf("missing file: %d %s", code, out)
	}
	if out, code := cli(t, "restore", bak, "-db", db, "-yes"); code != 0 || !strings.Contains(out, "Restored "+db) {
		t.Fatalf("restore: %d %s", code, out)
	}
	if n := dbCalls(t, db); n != 2 {
		t.Errorf("%d calls, want 2", n)
	}
	// Going back to the saved copy brings its token back, and says so.
	saved, _ := filepath.Glob(db + ".before-restore-*.bak")
	if len(saved) != 1 {
		t.Fatalf("saved copies: %v", saved)
	}
	if out, code := cli(t, "restore", saved[0], "-db", db, "-yes"); code != 0 || !strings.Contains(out, "1 working tokens") {
		t.Errorf("restore the saved copy: %d %s", code, out)
	}
}

func TestRestoreList(t *testing.T) {
	db, bak := restoreFixture(t)
	dir := t.TempDir()
	if out, code := cli(t, "restore", "-list", "-db", filepath.Join(dir, "none", "d.db")); code != 0 || !strings.Contains(out, "No backups") {
		t.Errorf("empty: %d %s", code, out)
	}
	auto := filepath.Join(dir, "d.db.auto-20260102-000000.bak")
	junk := filepath.Join(dir, "junk.bak")
	if out, code := cli(t, "backup", "-db", db, "-out", auto); code != 0 {
		t.Fatal(out)
	}
	for _, p := range []string{junk, filepath.Join(dir, "notes.txt"), db + ".x.bak-wal", db + ".restoring-1.tmp"} {
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	old := time.Now().Add(-time.Hour)
	_ = os.Chtimes(bak, old, old)

	out, code := cli(t, "restore", "-list", "-db", db, "-backup-dir", dir)
	if code != 0 {
		t.Fatal(out)
	}
	if a, b := strings.Index(out, auto), strings.Index(out, bak); a < 0 || b < 0 || a > b {
		t.Errorf("want both backups, newest first:\n%s", out)
	}
	if !strings.Contains(out, junk+" (not usable") {
		t.Errorf("an unreadable backup is not marked:\n%s", out)
	}
	if lines := strings.Count(out, "\n"); lines != 4 {
		t.Errorf("%d lines, want a header and 3 files:\n%s", lines, out)
	}
}

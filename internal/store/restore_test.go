package store

import (
	"bufio"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/tonym128/dashd/internal/model"
)

// addCalls stores n one-call sessions named prefix0, prefix1, ...
func addCalls(t *testing.T, st *Store, prefix string, n int) {
	t.Helper()
	for i := range n {
		uid := fmt.Sprintf("%s%d", prefix, i)
		if err := st.ReplaceSession(model.SessionWrite{
			Session: model.Session{UID: uid, Agent: "claude", Project: "/p"},
			Calls: []model.Call{{SessionUID: uid, Agent: "claude", Model: "m", CallKey: "1",
				Time: time.Date(2026, 5, 1+i, 12, 0, 0, 0, time.UTC), TotalTokens: 10, CostUSD: 1, Priced: true}},
		}); err != nil {
			t.Fatal(err)
		}
	}
}

// backupAndCurrent makes a database whose backup holds 2 calls and which has
// 5 by now, closed, and returns both paths.
func backupAndCurrent(t *testing.T) (bak, db string) {
	t.Helper()
	dir := t.TempDir()
	db, bak = filepath.Join(dir, "d.db"), filepath.Join(dir, "d.db.test.bak")
	st, err := Open(db)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, err := st.InstanceID(); err != nil {
		t.Fatal(err)
	}
	addCalls(t, st, "old", 2)
	if err := st.Backup(context.Background(), bak); err != nil {
		t.Fatal(err)
	}
	addCalls(t, st, "new", 3)
	return bak, db
}

func callsIn(t *testing.T, path string) int64 {
	t.Helper()
	info, err := InspectFile(context.Background(), path, true)
	if err != nil {
		t.Fatalf("inspect %s: %v", path, err)
	}
	return info.Calls
}

// onlyFiles asserts that dir holds exactly the named files, so nothing
// temporary is left and no sidecar survives to be replayed.
func onlyFiles(t *testing.T, dir string, want ...string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, e := range entries {
		got[e.Name()] = true
	}
	for _, w := range want {
		if !got[filepath.Base(w)] {
			t.Errorf("%s is missing", w)
		}
		delete(got, filepath.Base(w))
	}
	for name := range got {
		t.Errorf("unexpected file %s", name)
	}
}

func TestRestoreSwapsAndSavesTheCurrentDatabase(t *testing.T) {
	bak, db := backupAndCurrent(t)
	if runtime.GOOS != "windows" {
		if err := os.Chmod(db, 0o640); err != nil {
			t.Fatal(err)
		}
	}
	st, _ := Open(db)
	oldID, _ := st.InstanceID()
	st.Close()

	now := time.Date(2026, 6, 1, 10, 0, 0, 0, time.Local)
	saved, err := Restore(context.Background(), bak, db, now)
	if err != nil {
		t.Fatal(err)
	}
	if a, b, c := callsIn(t, db), callsIn(t, saved), callsIn(t, bak); a != 2 || b != 5 || c != 2 {
		t.Fatalf("calls: restored %d, saved %d, backup %d; want 2, 5, 2", a, b, c)
	}
	if !strings.Contains(filepath.Base(saved), "d.db.before-restore-20260601-100000") {
		t.Errorf("saved as %s", saved)
	}
	onlyFiles(t, filepath.Dir(db), db, bak, saved)
	if fi, _ := os.Stat(db); runtime.GOOS != "windows" && fi.Mode().Perm() != 0o640 {
		t.Errorf("mode %o, want the previous database's 640", fi.Mode().Perm())
	}

	// Push clients recognise a replaced server database by its instance id.
	st, err = Open(db)
	if err != nil {
		t.Fatal(err)
	}
	newID, err := st.InstanceID()
	st.Close()
	if err != nil || newID == "" || newID == oldID {
		t.Errorf("instance id %q after restore, was %q; push clients would not resend", newID, oldID)
	}

	// Changes to the restored database do not reach the saved copy, and a
	// second restore in the same second does not overwrite it.
	st, _ = Open(db)
	addCalls(t, st, "later", 1)
	st.Close()
	if n := callsIn(t, saved); n != 5 {
		t.Errorf("saved copy now has %d calls", n)
	}
	saved2, err := Restore(context.Background(), saved, db, now)
	if err != nil {
		t.Fatal(err)
	}
	if saved2 == saved || callsIn(t, saved) != 5 || callsIn(t, saved2) != 3 || callsIn(t, db) != 5 {
		t.Errorf("restoring the saved copy: %s then %s", saved, saved2)
	}
}

func TestRestoreWithoutACurrentDatabase(t *testing.T) {
	bak, _ := backupAndCurrent(t)
	db := filepath.Join(t.TempDir(), "sub", "d.db")
	saved, err := Restore(context.Background(), bak, db, time.Now())
	if err != nil || saved != "" {
		t.Fatalf("saved %q, %v", saved, err)
	}
	if n := callsIn(t, db); n != 2 {
		t.Errorf("%d calls", n)
	}
	onlyFiles(t, filepath.Dir(db), db)
}

// A process that was killed leaves its last commits in the WAL only. They must
// be in the saved copy, and must not be replayed into the restored database.
func TestRestoreSavesCommitsStillInTheWAL(t *testing.T) {
	bak, db := backupAndCurrent(t)
	st, err := Open(db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.db.Exec("PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
		t.Fatal(err)
	}
	addCalls(t, st, "wal", 4)
	dir := t.TempDir()
	crashed := filepath.Join(dir, "d.db")
	for _, s := range []string{"", "-wal", "-shm"} {
		b, err := os.ReadFile(db + s)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(crashed+s, b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	st.Close()

	saved, err := Restore(context.Background(), bak, crashed, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if a, b := callsIn(t, crashed), callsIn(t, saved); a != 2 || b != 9 {
		t.Errorf("restored %d, saved %d; want 2 and 9", a, b)
	}
	onlyFiles(t, dir, crashed, saved)
}

// A damaged database is the main reason to restore. It is kept byte for byte,
// with its WAL, and the WAL does not reach the restored one.
func TestRestoreOverADamagedDatabase(t *testing.T) {
	bak, db := backupAndCurrent(t)
	junk := []byte(strings.Repeat("not a database ", 1000))
	for _, s := range []string{"", "-wal"} {
		if err := os.WriteFile(db+s, junk, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	saved, err := Restore(context.Background(), bak, db, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if n := callsIn(t, db); n != 2 {
		t.Errorf("%d calls", n)
	}
	for _, s := range []string{"", "-wal"} {
		if b, err := os.ReadFile(saved + s); err != nil || string(b) != string(junk) {
			t.Errorf("saved%s is not the damaged file: %v", s, err)
		}
	}
	onlyFiles(t, filepath.Dir(db), db, bak, saved, saved+"-wal")
}

func TestRestoreFailureLeavesEverythingInPlace(t *testing.T) {
	boom := errors.New("boom")
	defer func() { renameFile = os.Rename }()
	renameFile = func(string, string) error { return boom }

	bak, db := backupAndCurrent(t)
	if _, err := Restore(context.Background(), bak, db, time.Now()); !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
	if n := callsIn(t, db); n != 5 {
		t.Errorf("%d calls after a failed restore, want 5", n)
	}
	onlyFiles(t, filepath.Dir(db), db, bak)

	// Sidecars moved aside come back too.
	junk := "still here"
	_ = os.WriteFile(db, []byte(strings.Repeat(junk, 1000)), 0o600)
	_ = os.WriteFile(db+"-wal", []byte(junk), 0o600)
	if _, err := Restore(context.Background(), bak, db, time.Now()); !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
	if b, _ := os.ReadFile(db + "-wal"); string(b) != junk {
		t.Errorf("wal = %q", b)
	}
	onlyFiles(t, filepath.Dir(db), db, db+"-wal", bak)
}

func TestRestoreRejectsUnusableBackups(t *testing.T) {
	bak, db := backupAndCurrent(t)
	dir := t.TempDir()
	make := func(name string, edit func(path string)) string {
		p := filepath.Join(dir, name)
		b, err := os.ReadFile(bak)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, b, 0o600); err != nil {
			t.Fatal(err)
		}
		edit(p)
		return p
	}
	exec := func(p, q string) {
		h, err := sql.Open("sqlite", p)
		if err != nil {
			t.Fatal(err)
		}
		defer h.Close()
		if _, err := h.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	for want, path := range map[string]string{
		"not a SQLite database": make("text", func(p string) { _ = os.WriteFile(p, []byte(strings.Repeat("x", 5000)), 0o600) }),
		"is empty":              make("empty", func(p string) { _ = os.Truncate(p, 0) }),
		"not a dashd database":  make("other", func(p string) { exec(p, "DROP TABLE scan_state") }),
		"upgrade dashd":         make("newer", func(p string) { exec(p, fmt.Sprintf("PRAGMA user_version = %d", targetVersion()+1)) }),
		"is damaged": make("damaged", func(p string) {
			b, _ := os.ReadFile(p)
			// Every page but the first few, which hold the schema.
			for i := len(b) / 2; i < len(b); i++ {
				b[i] = 0xA5
			}
			_ = os.WriteFile(p, b, 0o600)
		}),
		"is the current database": db,
		"is not a file":           dir,
	} {
		_, err := Restore(context.Background(), path, db, time.Now())
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: err = %v, want %q", path, err, want)
		}
	}
	if _, err := Restore(context.Background(), filepath.Join(dir, "missing"), db, time.Now()); !os.IsNotExist(err) {
		t.Errorf("missing backup: %v", err)
	}
	if n := callsIn(t, db); n != 5 {
		t.Errorf("current database has %d calls, want 5", n)
	}
	onlyFiles(t, filepath.Dir(db), db, bak)
}

// An older backup keeps its schema version, so it can be used to go back to an
// older dashd, and is migrated by the next Open like any other database.
func TestRestoreDoesNotMigrate(t *testing.T) {
	bak, db := backupAndCurrent(t)
	h, _ := sql.Open("sqlite", bak)
	if _, err := h.Exec("PRAGMA user_version = 17"); err != nil {
		t.Fatal(err)
	}
	h.Close()
	if _, err := Restore(context.Background(), bak, db, time.Now()); err != nil {
		t.Fatal(err)
	}
	if info, err := InspectFile(context.Background(), db, false); err != nil || info.SchemaVersion != 17 {
		t.Fatalf("version %d, %v", info.SchemaVersion, err)
	}
	st, err := Open(db)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if v, _ := st.schemaVersion(); v != targetVersion() {
		t.Errorf("version %d after open", v)
	}
}

// TestHelperHoldDatabase is not a test: it is the other process of
// TestRestoreRefusesWhileAnotherProcessHasItOpen.
func TestHelperHoldDatabase(t *testing.T) {
	path := os.Getenv("DASHD_TEST_HOLD_DB")
	if path == "" {
		t.Skip("run by TestRestoreRefusesWhileAnotherProcessHasItOpen")
	}
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	fmt.Println("holding")
	_, _ = bufio.NewReader(os.Stdin).ReadString('\n')
}

// An idle server holds no transaction, only an open connection. That has to be
// enough to refuse, and across processes, where SQLite uses real file locks.
func TestRestoreRefusesWhileAnotherProcessHasItOpen(t *testing.T) {
	bak, db := backupAndCurrent(t)
	cmd := exec.Command(os.Args[0], "-test.run=^TestHelperHoldDatabase$", "-test.v")
	cmd.Env = append(os.Environ(), "DASHD_TEST_HOLD_DB="+db)
	stdin, _ := cmd.StdinPipe()
	stdout, _ := cmd.StdoutPipe()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	stopped := false
	stop := func() {
		if !stopped {
			stopped = true
			stdin.Close()
			_ = cmd.Wait()
		}
	}
	defer stop()
	lines := bufio.NewScanner(stdout)
	for lines.Scan() && !strings.Contains(lines.Text(), "holding") {
	}

	if err := CheckNotInUse(context.Background(), db); !errors.Is(err, ErrInUse) {
		t.Errorf("CheckNotInUse = %v", err)
	}
	if _, err := Restore(context.Background(), bak, db, time.Now()); !errors.Is(err, ErrInUse) {
		t.Errorf("Restore = %v, want ErrInUse", err)
	}
	// The check used when the database is too damaged for SQLite to lock.
	if locked, err := lockedByOther(db); err != nil || !locked && runtime.GOOS != "windows" {
		t.Errorf("lockedByOther = %v, %v", locked, err)
	}
	if info, err := InspectFile(context.Background(), db, false); err != nil || info.Calls != 5 {
		t.Errorf("current database: %d calls, %v", info.Calls, err)
	}
	stop()
	onlyFiles(t, filepath.Dir(db), db, bak)
	if _, err := Restore(context.Background(), bak, db, time.Now()); err != nil {
		t.Errorf("after the other process closed it: %v", err)
	}
}

// A dashd that starts while a restore holds the lock may have the old file
// open. It must fail or end up on the restored one, and never write to a file
// nobody sees again.
func TestOpenDuringARestoreCannotWriteToTheOldDatabase(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows does not rename over an open file, so the restore fails instead")
	}
	bak, db := backupAndCurrent(t)
	defer func() { renameFile = os.Rename }()
	type opened struct {
		st  *Store
		err error
	}
	got := make(chan opened, 1)
	renameFile = func(from, to string) error {
		go func() {
			st, err := Open(db)
			got <- opened{st, err}
		}()
		time.Sleep(300 * time.Millisecond) // let it reach the lock
		return os.Rename(from, to)
	}
	saved, err := Restore(context.Background(), bak, db, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	want := int64(2)
	if o := <-got; o.err == nil {
		addCalls(t, o.st, "after", 1)
		o.st.Close()
		want++
	}
	if a, b := callsIn(t, db), callsIn(t, saved); a != want || b != 5 {
		t.Errorf("restored %d, saved %d; want %d and 5", a, b, want)
	}
}

// Without hard links (FAT, some network mounts) the old database is copied.
func TestRestoreWithoutHardLinks(t *testing.T) {
	defer func() { linkFile = os.Link }()
	linkFile = func(string, string) error { return errors.New("not supported") }
	bak, db := backupAndCurrent(t)
	saved, err := Restore(context.Background(), bak, db, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if a, b := callsIn(t, db), callsIn(t, saved); a != 2 || b != 5 {
		t.Errorf("restored %d, saved %d; want 2 and 5", a, b)
	}
	onlyFiles(t, filepath.Dir(db), db, bak, saved)

	if _, err := linkOrCopy(db, saved); err == nil || callsIn(t, saved) != 5 {
		t.Errorf("copied over an existing file: %v", err)
	}
}

// A linked database is replaced where it really is, and the link is kept.
func TestRestoreFollowsALink(t *testing.T) {
	bak, db := backupAndCurrent(t)
	link := filepath.Join(t.TempDir(), "link.db")
	if err := os.Symlink(db, link); err != nil {
		t.Skipf("cannot make a link here: %v", err)
	}
	if _, err := Restore(context.Background(), bak, link, time.Now()); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Lstat(link); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Errorf("the link was replaced: %v", err)
	}
	if n := callsIn(t, db); n != 2 {
		t.Errorf("%d calls, want 2", n)
	}
}

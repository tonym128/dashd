package scan

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/tonym128/dashd/internal/store"
)

// After a restore, the next scan brings back everything the logs still hold
// that the backup lacks, reading only that, and duplicates nothing.
func TestScanAfterRestoreReadsOnlyWhatTheBackupLacks(t *testing.T) {
	ctx := context.Background()
	root, dir := t.TempDir(), t.TempDir()
	db, bak := filepath.Join(dir, "d.db"), filepath.Join(dir, "d.bak")
	msg := func(id string) string {
		return `{"type":"message","timestamp":"2026-05-01T00:00:0` + id + `Z","id":"m` + id +
			`","message":{"role":"assistant","model":"gemini-2.5-pro","usage":{"input":100,"output":50}}}`
	}
	head := func(id string) string { return `{"type":"session","id":"` + id + `","cwd":"/tmp/p"}` }
	grown, idle := filepath.Join(root, "grown.jsonl"), filepath.Join(root, "idle.jsonl")
	rewritten := filepath.Join(root, "rewritten.jsonl")
	writeJSONL(t, grown, head("grown"), msg("1"), msg("2"))
	writeJSONL(t, idle, head("idle"), msg("1"))
	writeJSONL(t, rewritten, head("rewritten"), msg("1"), msg("2"), msg("3"))

	var st *store.Store
	open := func() {
		t.Helper()
		var err error
		if st, err = store.Open(db); err != nil {
			t.Fatal(err)
		}
	}
	// scan runs a pass and returns how many calls it stored and the totals.
	scan := func() (ingested, calls, sessions, tokens int) {
		t.Helper()
		if err := newScanner(t, st, root).RunOnce(ctx); err != nil {
			t.Fatal(err)
		}
		statuses, err := st.ScanStatuses()
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range statuses {
			ingested += s.CallsIngested
		}
		tot, err := st.Totals(ctx, store.Filter{})
		if err != nil {
			t.Fatal(err)
		}
		return ingested, int(tot.Calls), int(tot.Sessions), int(tot.TotalTokens)
	}

	open()
	scan()
	if err := st.Backup(ctx, bak); err != nil {
		t.Fatal(err)
	}
	appendTo(t, grown, msg("3"))
	appendTo(t, grown, msg("4"))
	writeJSONL(t, filepath.Join(root, "new.jsonl"), head("new"), msg("1"))
	writeJSONL(t, rewritten, head("rewritten-x"), msg("5"))
	_, calls, sessions, tokens := scan()
	st.Close()

	if _, err := store.Restore(ctx, bak, db, time.Now()); err != nil {
		t.Fatal(err)
	}
	open()
	defer func() { st.Close() }()
	ingested, c, s, tok := scan()
	if c != calls || s != sessions || tok != tokens {
		t.Errorf("after restore and scan: %d calls, %d sessions, %d tokens; before the restore: %d, %d, %d",
			c, s, tok, calls, sessions, tokens)
	}
	// Two appended, one in the new log, one in the rewritten one.
	if ingested != 4 {
		t.Errorf("the scan after the restore stored %d calls, want only the 4 the backup lacks", ingested)
	}
	if again, c, _, _ := scan(); again != 0 || c != calls {
		t.Errorf("an idle scan stored %d calls, total %d", again, c)
	}
}

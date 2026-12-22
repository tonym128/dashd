package store

import (
	"path/filepath"
	"testing"
)

// Versions 19 and 20 are not needed for 21: a database at 18 goes straight to
// it and keeps its commits.
func TestV21KeepsCommitsFromVersion18(t *testing.T) {
	path := filepath.Join(t.TempDir(), "p.db")
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`ALTER TABLE call DROP COLUMN branch`, `ALTER TABLE commit_log DROP COLUMN authored`,
		`ALTER TABLE commit_log DROP COLUMN branch`, `ALTER TABLE commit_log DROP COLUMN pr`,
		`ALTER TABLE commit_log DROP COLUMN developer`, `PRAGMA user_version = 18`,
		`INSERT INTO commit_log (project, hash, ts, subject, machine) VALUES ('/w', 'abcdef1', 5, 's', 'box')`,
	} {
		if _, err := st.DB().Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	st.Close()
	for range 2 { // and again, when there is nothing left to do
		if st, err = Open(path); err != nil {
			t.Fatal(err)
		}
		var subject, branch string
		var pr, authored int
		if err := st.DB().QueryRow(`SELECT subject, branch, pr, authored FROM commit_log`).Scan(&subject, &branch, &pr, &authored); err != nil ||
			subject != "s" || branch != "" || pr != 0 || authored != 0 {
			t.Errorf("%q %q %d %d %v", subject, branch, pr, authored, err)
		}
		if v, _ := st.schemaVersion(); v != targetVersion() {
			t.Errorf("version %d", v)
		}
		st.Close()
	}
}

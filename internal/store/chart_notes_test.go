package store

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

var noteNow = time.Date(2026, 3, 15, 12, 0, 0, 0, time.Local)

func openNotes(t *testing.T) *Store {
	t.Helper()
	st, err := Open(filepath.Join(t.TempDir(), "notes.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

func TestChartNoteValidation(t *testing.T) {
	st := openNotes(t)
	if err := st.EnsureDeveloper("alice"); err != nil {
		t.Fatal(err)
	}
	long := strings.Repeat("é", MaxChartNoteText)
	for name, c := range map[string]struct {
		note ChartNote
		ok   bool
	}{
		"plain":               {ChartNote{Day: "2026-03-15", Text: " new machine "}, true},
		"longest":             {ChartNote{Day: "2026-03-15", Text: long}, true},
		"known developer":     {ChartNote{Day: "2026-03-15", Text: "x", Scope: "developer", Name: "alice"}, true},
		"too long":            {ChartNote{Day: "2026-03-15", Text: long + "é"}, false},
		"blank":               {ChartNote{Day: "2026-03-15", Text: "  "}, false},
		"two lines":           {ChartNote{Day: "2026-03-15", Text: "a\nb"}, false},
		"reordering text":     {ChartNote{Day: "2026-03-15", Text: "a\u202eb"}, false},
		"not UTF-8":           {ChartNote{Day: "2026-03-15", Text: "a\xff"}, false},
		"tomorrow":            {ChartNote{Day: "2026-03-16", Text: "x"}, false},
		"no such day":         {ChartNote{Day: "2026-02-30", Text: "x"}, false},
		"unpadded day":        {ChartNote{Day: "2026-3-1", Text: "x"}, false},
		"unknown scope":       {ChartNote{Day: "2026-03-15", Text: "x", Scope: "model", Name: "m"}, false},
		"scope without name":  {ChartNote{Day: "2026-03-15", Text: "x", Scope: "project"}, false},
		"name without scope":  {ChartNote{Day: "2026-03-15", Text: "x", Name: "p"}, false},
		"a developer unknown": {ChartNote{Day: "2026-03-15", Text: "x", Scope: "developer", Name: "nobody"}, false},
	} {
		got, err := st.SaveChartNote(c.note, noteNow)
		var invalid InvalidChartNote
		if c.ok && (err != nil || got.ID == "" || got.Text != strings.TrimSpace(c.note.Text)) {
			t.Errorf("%s: %+v, %v", name, got, err)
		}
		if !c.ok && !errors.As(err, &invalid) {
			t.Errorf("%s: accepted, or refused without a reason: %v", name, err)
		}
	}
	if notes, err := st.ChartNotes(context.Background()); err != nil || len(notes) != 3 {
		t.Errorf("%d notes stored, want the 3 valid ones (%v)", len(notes), err)
	}
}

func TestChartNoteEditDeleteAndLimit(t *testing.T) {
	st := openNotes(t)
	n, err := st.SaveChartNote(ChartNote{Day: "2026-03-01", Text: "a", Scope: "machine", Name: "old"}, noteNow)
	if err != nil {
		t.Fatal(err)
	}
	// A renamed machine keeps its notes.
	if _, err := st.RenameMachine("old", "new"); err != nil {
		t.Fatal(err)
	}
	if notes, _ := st.ChartNotes(context.Background()); len(notes) != 1 || notes[0].Name != "new" {
		t.Errorf("after the rename: %+v", notes)
	}
	later := noteNow.Add(time.Hour)
	got, err := st.SaveChartNote(ChartNote{ID: n.ID, Day: "2026-03-02", Text: "b"}, later)
	if err != nil || got.CreatedAt != n.CreatedAt || got.UpdatedAt != later.Unix() {
		t.Errorf("edit: %+v, %v", got, err)
	}
	if notes, _ := st.ChartNotes(context.Background()); len(notes) != 1 || notes[0] != got {
		t.Errorf("an edit stored %+v, want only %+v", notes, got)
	}
	if _, err := st.SaveChartNote(ChartNote{ID: "note_gone", Day: "2026-03-02", Text: "b"}, noteNow); !errors.Is(err, ErrChartNoteNotFound) {
		t.Errorf("editing a missing note: %v", err)
	}

	for i := 1; i < MaxChartNotes; i++ {
		if _, err := st.SaveChartNote(ChartNote{Day: "2026-03-01", Text: "x"}, noteNow); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.SaveChartNote(ChartNote{Day: "2026-03-01", Text: "x"}, noteNow); !errors.Is(err, ErrChartNotesFull) {
		t.Errorf("one note too many: %v", err)
	}
	if _, err := st.SaveChartNote(got, noteNow); err != nil {
		t.Errorf("a full store refuses an edit: %v", err)
	}
	if ok, err := st.DeleteChartNote(n.ID); !ok || err != nil {
		t.Errorf("delete: %v %v", ok, err)
	}
	if ok, _ := st.DeleteChartNote(n.ID); ok {
		t.Error("deleted the same note twice")
	}
}

// Notes added in the same second list in the order they were added.
func TestChartNotesKeepTheirOrder(t *testing.T) {
	st := openNotes(t)
	var want, got []string
	for i := 0; i < 10; i++ {
		n, err := st.SaveChartNote(ChartNote{Day: "2026-03-01", Text: "x"}, noteNow)
		if err != nil {
			t.Fatal(err)
		}
		want = append(want, n.ID)
		time.Sleep(2 * time.Millisecond) // longer than a coarse clock's tick
	}
	notes, err := st.ChartNotes(context.Background())
	for _, n := range notes {
		got = append(got, n.ID)
	}
	if err != nil || !slices.Equal(got, want) {
		t.Errorf("listed %v, added %v (%v)", got, want, err)
	}
}

func TestChartNoteInFilter(t *testing.T) {
	from := time.Date(2026, 3, 1, 0, 0, 0, 0, time.Local)
	to := time.Date(2026, 3, 8, 0, 0, 0, 0, time.Local).Add(-time.Second)
	for name, c := range map[string]struct {
		note ChartNote
		f    Filter
		want bool
	}{
		"no filter":                {ChartNote{Day: "2026-03-01", Scope: "project", Name: "/a"}, Filter{}, true},
		"first day":                {ChartNote{Day: "2026-03-01"}, Filter{DateFrom: &from, DateTo: &to}, true},
		"last day":                 {ChartNote{Day: "2026-03-07"}, Filter{DateFrom: &from, DateTo: &to}, true},
		"day before":               {ChartNote{Day: "2026-02-28"}, Filter{DateFrom: &from, DateTo: &to}, false},
		"day after":                {ChartNote{Day: "2026-03-08"}, Filter{DateFrom: &from, DateTo: &to}, false},
		"its project":              {ChartNote{Day: "2026-03-01", Scope: "project", Name: "/a"}, Filter{Projects: []string{"/b", "/a"}}, true},
		"another project":          {ChartNote{Day: "2026-03-01", Scope: "project", Name: "/a"}, Filter{Projects: []string{"/b"}}, false},
		"another machine":          {ChartNote{Day: "2026-03-01", Scope: "machine", Name: "a"}, Filter{Machines: []string{"b"}}, false},
		"another developer":        {ChartNote{Day: "2026-03-01", Scope: "developer", Name: "a"}, Filter{Developers: []string{"b"}}, false},
		"everything, any filter":   {ChartNote{Day: "2026-03-01"}, Filter{Projects: []string{"/b"}, Machines: []string{"b"}}, true},
		"filter on something else": {ChartNote{Day: "2026-03-01", Scope: "project", Name: "/a"}, Filter{Machines: []string{"b"}}, true},
	} {
		if got := c.note.InFilter(c.f); got != c.want {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
}

// The notes table claims no schema version, so a step numbered after today's
// last one still runs on a database that already holds notes, and a database
// that step has already changed still gets the table.
func TestChartNotesDoNotSkipALaterMigration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "order.db")
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := userVersion(t, st); got != targetVersion() {
		t.Fatalf("version %d, want %d", got, targetVersion())
	}
	if _, err := st.SaveChartNote(ChartNote{Day: "2026-03-01", Text: "kept"}, noteNow); err != nil {
		t.Fatal(err)
	}
	st.Close()

	appendMigration(t, migration{version: targetVersion() + 1, name: "next", apply: func(tx *sql.Tx) error {
		return addColumn(tx, "call", "next_step", "INTEGER NOT NULL DEFAULT 0")
	}})
	if st, err = Open(path); err != nil {
		t.Fatal(err)
	}
	notes, err := st.ChartNotes(context.Background())
	if err != nil || len(notes) != 1 || !columnExists(t, st.db, "call", "next_step") || userVersion(t, st) != targetVersion() {
		t.Errorf("notes %+v (%v), version %d: the next migration was skipped or lost them", notes, err, userVersion(t, st))
	}

	// The other order: that step ran before this build's table existed.
	if _, err := st.db.Exec(`DROP TABLE chart_note`); err != nil {
		t.Fatal(err)
	}
	st.Close()
	if st, err = Open(path); err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, err := st.SaveChartNote(ChartNote{Day: "2026-03-01", Text: "x"}, noteNow); err != nil {
		t.Errorf("no notes table on a database already at the next version: %v", err)
	}
}

func TestBackupHoldsChartNotes(t *testing.T) {
	st := openNotes(t)
	want, err := st.SaveChartNote(ChartNote{Day: "2026-03-01", Text: "kept"}, noteNow)
	if err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "backup.db")
	if err := st.Backup(context.Background(), out); err != nil {
		t.Fatal(err)
	}
	copied, err := Open(out)
	if err != nil {
		t.Fatal(err)
	}
	defer copied.Close()
	if notes, err := copied.ChartNotes(context.Background()); err != nil || !slices.Contains(notes, want) {
		t.Errorf("backup holds %+v (%v)", notes, err)
	}
}

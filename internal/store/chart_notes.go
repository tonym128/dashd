package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// chartNoteTable holds the dated notes shown beside the spending chart.
//
// It is part of `schema`, which every open applies, and has no entry in
// migrations. A new table needs none: CREATE TABLE IF NOT EXISTS gives it to an
// existing database as well as a fresh one, at whatever version that database
// is. Claiming a version for it would mean a database that ran it before a
// lower-numbered step landed never ran that step. A later change to this
// table's columns does need a migration, like any other.
//
// day is a YYYY-MM-DD in the server's timezone, the same string call.day holds.
// scope is one of ChartNoteScopes and name the project, machine or developer;
// both are empty for a note about everything.
const chartNoteTable = `
CREATE TABLE IF NOT EXISTS chart_note (
	id         TEXT    PRIMARY KEY,
	day        TEXT    NOT NULL,
	text       TEXT    NOT NULL,
	scope      TEXT    NOT NULL DEFAULT '',
	name       TEXT    NOT NULL DEFAULT '',
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
) WITHOUT ROWID;
`

const (
	// MaxChartNotes bounds how many notes are kept.
	MaxChartNotes = 500
	// MaxChartNoteText is the longest note, in characters.
	MaxChartNoteText = 200
	// maxChartNoteName is the longest scope name, as for a budget.
	maxChartNoteName = 500
)

// ChartNoteScopes are what a note can be limited to; "" is everything.
var ChartNoteScopes = []string{"project", "machine", "developer"}

var (
	// ErrChartNoteNotFound is an edit of a note that is not stored.
	ErrChartNoteNotFound = errors.New("no such note")
	// ErrChartNotesFull is a new note when MaxChartNotes are stored.
	ErrChartNotesFull = fmt.Errorf("there are already %d notes: delete one first", MaxChartNotes)
)

// InvalidChartNote says what is wrong with a note, in words for its author.
type InvalidChartNote string

func (e InvalidChartNote) Error() string { return string(e) }

// ChartNote is a dated note explaining a change in spend.
type ChartNote struct {
	ID        string `json:"id"`
	Day       string `json:"day"`
	Text      string `json:"text"`
	Scope     string `json:"scope"`
	Name      string `json:"name"`
	CreatedAt int64  `json:"created_at"`
	UpdatedAt int64  `json:"updated_at"`
}

// InFilter reports whether a note belongs beside figures filtered by f: its day
// is in the date range, and what it is about is not filtered out. A filter on
// something the note does not name leaves it in, since the figures may still
// include what the note explains.
func (n ChartNote) InFilter(f Filter) bool {
	if f.DateFrom != nil && n.Day < f.DateFrom.Local().Format(time.DateOnly) ||
		f.DateTo != nil && n.Day > f.DateTo.Local().Format(time.DateOnly) {
		return false
	}
	var names []string
	switch n.Scope {
	case "project":
		names = f.Projects
	case "machine":
		names = f.Machines
	case "developer":
		names = f.Developers
	}
	return len(names) == 0 || slices.Contains(names, n.Name)
}

// cleanChartNote trims a note and checks it. now decides what "today" is.
func cleanChartNote(n ChartNote, now time.Time) (ChartNote, error) {
	n.Day, n.Text, n.Name = strings.TrimSpace(n.Day), strings.TrimSpace(n.Text), strings.TrimSpace(n.Name)
	day, err := time.ParseInLocation(time.DateOnly, n.Day, time.Local)
	if err != nil || day.Year() < 2000 {
		return n, InvalidChartNote("day must be a date, YYYY-MM-DD")
	}
	if today := now.Local().Format(time.DateOnly); n.Day > today {
		return n, InvalidChartNote("day is in the future: it is " + today + " on the server")
	}
	switch {
	case n.Text == "":
		return n, InvalidChartNote("a note needs some text")
	case utf8.RuneCountInString(n.Text) > MaxChartNoteText:
		return n, InvalidChartNote(fmt.Sprintf("a note can be at most %d characters", MaxChartNoteText))
	case !printable(n.Text) || !printable(n.Name):
		return n, InvalidChartNote("a note is one line, without control characters")
	}
	if n.Scope == "" {
		if n.Name != "" {
			return n, InvalidChartNote("a name needs a scope: project, machine or developer")
		}
		return n, nil
	}
	if !slices.Contains(ChartNoteScopes, n.Scope) {
		return n, InvalidChartNote("scope must be project, machine or developer, or empty")
	}
	if n.Name == "" || len(n.Name) > maxChartNoteName {
		return n, InvalidChartNote("name the " + n.Scope + " the note is about")
	}
	return n, nil
}

// printable reports whether s is valid text with no control characters, line
// breaks, or characters that reorder the text around them.
func printable(s string) bool {
	return utf8.ValidString(s) && !strings.ContainsFunc(s, func(r rune) bool {
		return unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) || r == '\u2028' || r == '\u2029'
	})
}

// ChartNotes lists every note, oldest day first. It applies no privacy rule:
// a note about a developer is only for those who may see that developer.
func (s *Store) ChartNotes(ctx context.Context) ([]ChartNote, error) {
	rows, err := s.q.QueryContext(ctx, `SELECT id, day, text, scope, name, created_at, updated_at
		FROM chart_note ORDER BY day, created_at, id`)
	if err != nil {
		return nil, fmt.Errorf("chart notes: %w", err)
	}
	defer rows.Close()
	var out []ChartNote
	for rows.Next() {
		var n ChartNote
		if err := rows.Scan(&n.ID, &n.Day, &n.Text, &n.Scope, &n.Name, &n.CreatedAt, &n.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

// SaveChartNote adds a note, or replaces the one n.ID names, and returns it as
// stored. A developer must already be known, so that the rules hiding private
// developers cover every name a note can hold.
func (s *Store) SaveChartNote(n ChartNote, now time.Time) (ChartNote, error) {
	n, err := cleanChartNote(n, now)
	if err != nil {
		return n, err
	}
	n.UpdatedAt = now.Unix()
	err = s.InTx(func(tx *sql.Tx) error {
		if n.Scope == "developer" {
			var known int
			if err := tx.QueryRow(`SELECT COUNT(*) FROM developer WHERE name = ?`, n.Name).Scan(&known); err != nil {
				return err
			}
			if known == 0 {
				return InvalidChartNote("no developer has that name")
			}
		}
		if n.ID != "" {
			err := tx.QueryRow(`UPDATE chart_note SET day = ?, text = ?, scope = ?, name = ?, updated_at = ?
				WHERE id = ? RETURNING created_at`, n.Day, n.Text, n.Scope, n.Name, n.UpdatedAt, n.ID).Scan(&n.CreatedAt)
			if errors.Is(err, sql.ErrNoRows) {
				return ErrChartNoteNotFound
			}
			return err
		}
		// The time leads the id, so notes added within one second still list in
		// the order they were added.
		tail := make([]byte, 4)
		if _, err := rand.Read(tail); err != nil {
			return err
		}
		n.ID, n.CreatedAt = fmt.Sprintf("note_%016x%x", time.Now().UnixNano(), tail), n.UpdatedAt
		// One statement counts and inserts, so two notes added at once cannot
		// both take the last place.
		res, err := tx.Exec(`INSERT INTO chart_note (id, day, text, scope, name, created_at, updated_at)
			SELECT ?,?,?,?,?,?,? WHERE (SELECT COUNT(*) FROM chart_note) < ?`,
			n.ID, n.Day, n.Text, n.Scope, n.Name, n.CreatedAt, n.UpdatedAt, MaxChartNotes)
		if err != nil {
			return err
		}
		if added, err := res.RowsAffected(); err != nil || added == 0 {
			return errors.Join(err, ErrChartNotesFull)
		}
		return nil
	})
	return n, err
}

// DeleteChartNote removes a note. It reports false when there is none.
func (s *Store) DeleteChartNote(id string) (bool, error) {
	res, err := s.q.Exec(`DELETE FROM chart_note WHERE id = ?`, id)
	if err != nil {
		return false, fmt.Errorf("delete note: %w", err)
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

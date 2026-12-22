package source

import (
	"database/sql"
	"net/url"
	"os"
	"time"

	_ "modernc.org/sqlite"
)

// openReadOnly opens a source database read-only.
//
// The URI is percent-encoded rather than interpolated raw: a path containing "?"
// or "#" would otherwise silently change the URI's meaning and open, or fail to
// open, something else.
// OpenReadOnly opens a source database read-only, for callers outside this
// package that need to enumerate what it contains.
func OpenReadOnly(path string) (*sql.DB, error) { return openReadOnly(path) }

func openReadOnly(path string) (*sql.DB, error) {
	dsn := "file:" + url.PathEscape(path) + "?mode=ro"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	return db, nil
}

// StatSource returns the file size and latest modification time for path.
// If a SQLite write-ahead log (path + "-wal") exists, its size is added to the
// database size and its modification time is considered, ensuring active
// transactions in WAL mode are detected by scanners.
func StatSource(path string) (int64, time.Time, error) {
	st, err := os.Stat(path)
	if err != nil {
		return 0, time.Time{}, err
	}
	size := st.Size()
	mtime := st.ModTime()
	if wal, err := os.Stat(path + "-wal"); err == nil {
		size += wal.Size()
		if wal.ModTime().After(mtime) {
			mtime = wal.ModTime()
		}
	}
	return size, mtime, nil
}

func modTime(path string) time.Time {
	if st, err := os.Stat(path); err == nil {
		return st.ModTime()
	}
	return time.Time{}
}

// projectFromSessionRecord reads the working directory out of the header record
// of the log at path.
//
// Header-derived rather than layout-derived: pi and codex both record a cwd
// explicitly, and reading it costs a few lines of JSON already being parsed.
func projectFromSessionRecord(path string) string {
	recs, _, err := scanLines(path, 0)
	if err != nil {
		return ""
	}
	for _, r := range recs {
		if r.Data == nil {
			continue
		}
		switch str(r.Data, "type") {
		case "session":
			if cwd := str(r.Data, "cwd"); cwd != "" {
				return cwd
			}
		case "session_meta":
			if cwd := str(asMap(r.Data["payload"]), "cwd"); cwd != "" {
				return cwd
			}
		}
	}
	return ""
}

func tsStr(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339Nano)
}

func boolOf(v any) bool {
	b, _ := v.(bool)
	return b
}

// span reads a duration from a pair of timestamp fields, in either direction.
func span(obj map[string]any, startKey, endKey string) float64 {
	start := parseTime(obj[startKey])
	end := parseTime(obj[endKey])
	if start.IsZero() || end.IsZero() || !end.After(start) {
		return 0
	}
	return end.Sub(start).Seconds()
}

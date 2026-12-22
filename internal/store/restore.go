package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

// ErrInUse means another process has the database open.
var ErrInUse = errors.New("the database is in use by another process")

// sidecars are the files SQLite keeps beside a database. Left next to a
// different database of the same name, a -wal or -journal would be replayed
// into it, so a restore must move all of them out of the way.
var sidecars = []string{"-wal", "-journal", "-shm"}

// renameFile and linkFile are replaceable so a test can make them fail.
var (
	renameFile = os.Rename
	linkFile   = os.Link
)

// FileInfo is what a database file holds, read without migrating or otherwise
// changing it.
type FileInfo struct {
	Path          string
	Size          int64
	ModTime       time.Time
	SchemaVersion int
	Calls         int64
	Sessions      int64
	// First and Last are the times of the oldest and newest dated calls, zero
	// when there are none.
	First, Last time.Time
	// LiveTokens and Users count issued tokens not revoked and single sign-on
	// users. Restoring puts them back too.
	LiveTokens, Users int
}

// InspectFile reports what the dashd database at path holds. It fails when the
// file is not one, or has a schema newer than this build supports; what was
// learned before the failure is returned with the error. With integrity it
// also runs SQLite's integrity check, which reads the whole file.
func InspectFile(ctx context.Context, path string, integrity bool) (FileInfo, error) {
	info := FileInfo{Path: path}
	fi, err := os.Stat(path)
	if err != nil {
		return info, err
	}
	if !fi.Mode().IsRegular() {
		return info, fmt.Errorf("%s is not a file", path)
	}
	info.Size, info.ModTime = fi.Size(), fi.ModTime()
	if info.Size == 0 {
		return info, fmt.Errorf("%s is empty", path)
	}
	if ok, err := hasSQLiteHeader(path); err != nil {
		return info, err
	} else if !ok {
		return info, fmt.Errorf("%s is not a SQLite database", path)
	}
	db, err := openFileReadOnly(path)
	if err != nil {
		return info, err
	}
	defer db.Close()
	readErr := func(err error) error {
		if sqliteCode(err) == sqlite3.SQLITE_CORRUPT {
			return fmt.Errorf("%s is damaged: %w", path, err)
		}
		return fmt.Errorf("read %s: %w", path, err)
	}

	if err := db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&info.SchemaVersion); err != nil {
		return info, readErr(err)
	}
	// Databases that predate schema versions say 0, and so does nearly every
	// SQLite file that has nothing to do with dashd, so the tables decide.
	for _, t := range []string{"call", "tool_call", "session", "scan_state"} {
		ok, err := hasTable(ctx, db, t)
		if err != nil {
			return info, readErr(err)
		}
		if !ok {
			return info, fmt.Errorf("%s is not a dashd database (it has no %s table)", path, t)
		}
	}
	if v := targetVersion(); info.SchemaVersion > v {
		return info, fmt.Errorf("%s has schema version %d, newer than this build understands (%d): upgrade dashd",
			path, info.SchemaVersion, v)
	}
	if integrity {
		if err := checkIntegrity(ctx, db); err != nil {
			return info, fmt.Errorf("%s is damaged: %w", path, err)
		}
	}
	var first, last int64
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(MIN(NULLIF(ts, 0)), 0), COALESCE(MAX(ts), 0) FROM call`).
		Scan(&info.Calls, &first, &last); err != nil {
		return info, readErr(err)
	}
	if first > 0 {
		info.First, info.Last = time.Unix(first, 0), time.Unix(last, 0)
	}
	for _, q := range []struct {
		table, where string
		into         any
	}{
		{"session", "", &info.Sessions},
		{"api_token", " WHERE revoked_at = 0", &info.LiveTokens},
		{"sso_user", "", &info.Users},
	} {
		// The last two came with later schema versions.
		ok, err := hasTable(ctx, db, q.table)
		if err == nil && ok {
			err = db.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+q.table+q.where).Scan(q.into)
		}
		if err != nil {
			return info, readErr(err)
		}
	}
	return info, nil
}

// hasSQLiteHeader reports whether the file starts as every SQLite database
// does. Asked before SQLite is let near a file that may be damaged: it deletes
// a WAL it finds beside a database it cannot read, and that WAL may be what a
// recovery needs.
func hasSQLiteHeader(path string) (bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer f.Close()
	const magic = "SQLite format 3\x00"
	head := make([]byte, len(magic))
	n, err := io.ReadFull(f, head)
	if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
		return false, err
	}
	return string(head[:n]) == magic, nil
}

// openFileReadOnly opens a database without writing to it. A file with no WAL
// or journal beside it is complete in itself and is opened as immutable, so a
// backup in a read-only directory works and gains no files next to it.
func openFileReadOnly(path string) (*sql.DB, error) {
	dsn := "file:" + url.PathEscape(path) + "?mode=ro&_pragma=busy_timeout(5000)"
	alone := true
	for _, s := range []string{"-wal", "-journal"} {
		if _, err := os.Lstat(path + s); err == nil {
			alone = false
		}
	}
	if alone {
		dsn += "&immutable=1"
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	db.SetMaxOpenConns(1)
	return db, nil
}

func hasTable(ctx context.Context, db *sql.DB, name string) (bool, error) {
	var n int
	err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = ?`, name).Scan(&n)
	return n > 0, err
}

func checkIntegrity(ctx context.Context, db *sql.DB) error {
	rows, err := db.QueryContext(ctx, "PRAGMA integrity_check(5)")
	if err != nil {
		return fmt.Errorf("integrity check failed: %w", err)
	}
	defer rows.Close()
	var bad []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return fmt.Errorf("integrity check failed: %w", err)
		}
		if s != "ok" {
			bad = append(bad, s)
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("integrity check failed: %w", err)
	}
	if len(bad) > 0 {
		return fmt.Errorf("integrity check failed: %s", strings.Join(bad, "; "))
	}
	return nil
}

// sqliteCode is err's primary SQLite result code, or 0.
func sqliteCode(err error) int {
	if se, ok := errors.AsType[*sqlite.Error](err); ok {
		return se.Code() & 0xff
	}
	return 0
}

// CheckNotInUse returns ErrInUse when another process has the database open.
// A missing database is not in use.
//
// dashd keeps its database in WAL mode, where every connection that has read
// the file holds a shared lock on it until it closes. Leaving WAL mode needs
// the exclusive lock, so it fails while any dashd is running, however idle.
// The limits are SQLite's own: locks do not reach across machines on most
// network filesystems, or between a container and its host when they do not
// share a kernel (Docker Desktop).
func CheckNotInUse(ctx context.Context, path string) error {
	if _, err := os.Stat(path); os.IsNotExist(err) {
		return nil
	}
	release, err := lockWhole(ctx, path)
	if err != nil {
		return err
	}
	release()
	return nil
}

// lockWhole moves any WAL content into the database file and takes SQLite's
// exclusive lock on it, until the returned function is called. A dashd that
// starts meanwhile waits for the lock on the old file, and once that has been
// replaced SQLite notices and fails its first write, so it exits with an error
// instead of writing where nobody will look.
//
// A file too damaged for SQLite to open cannot be locked that way. Replacing a
// damaged database is what a restore is for, so then only the locks other
// processes hold are looked at, where the system can report them.
func lockWhole(ctx context.Context, path string) (release func(), err error) {
	valid, err := hasSQLiteHeader(path)
	if err != nil {
		return nil, err
	}
	if !valid {
		return func() {}, checkNoLocks(path)
	}
	db, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(500)")
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	db.SetMaxOpenConns(1)
	// Retried for a moment: a status line or `dashd stats` is gone in less.
	for try := 0; ; try++ {
		err = lockOnce(ctx, db)
		if err == nil {
			return func() {
				_, _ = db.Exec("ROLLBACK")
				db.Close()
			}, nil
		}
		if !errors.Is(err, ErrInUse) || try == 9 {
			break
		}
		select {
		case <-ctx.Done():
			db.Close()
			return nil, ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
	db.Close()
	if code := sqliteCode(err); code != sqlite3.SQLITE_NOTADB && code != sqlite3.SQLITE_CORRUPT {
		return nil, err
	}
	return func() {}, checkNoLocks(path)
}

func checkNoLocks(path string) error {
	locked, err := lockedByOther(path)
	if err != nil {
		return fmt.Errorf("check whether %s is in use: %w", path, err)
	}
	if locked {
		return ErrInUse
	}
	return nil
}

func lockOnce(ctx context.Context, db *sql.DB) error {
	busy := func(err error) error {
		if c := sqliteCode(err); c == sqlite3.SQLITE_BUSY || c == sqlite3.SQLITE_LOCKED {
			return ErrInUse
		}
		return fmt.Errorf("lock the database: %w", err)
	}
	var mode string
	if err := db.QueryRowContext(ctx, "PRAGMA journal_mode=DELETE").Scan(&mode); err != nil {
		return busy(err)
	}
	if mode != "delete" {
		return ErrInUse
	}
	// Not BeginTx: its transaction would roll back when ctx is cancelled, and
	// the lock has to last until it is released.
	if _, err := db.ExecContext(ctx, "BEGIN EXCLUSIVE"); err != nil {
		return busy(err)
	}
	// A dashd that started between the two statements has switched the file
	// back to WAL, where BEGIN EXCLUSIVE does not keep others out.
	err := db.QueryRowContext(ctx, "PRAGMA journal_mode").Scan(&mode)
	if err == nil && mode == "delete" {
		return nil
	}
	_, _ = db.Exec("ROLLBACK")
	if err != nil {
		return busy(err)
	}
	return ErrInUse
}

// Restore replaces the database at dst with the backup at src and returns the
// path the previous database was saved to, "" when there was none.
//
// Everything slow or likely to fail happens first, on a copy beside dst: the
// backup is copied, checked and flushed to disk. Only then is dst locked, its
// WAL folded in, the old file saved under a new name, and the copy renamed
// over it. A failure at any point leaves dst as it was.
//
// The backup's scan cursors come back with its rows. They were written
// together, so the next scan resumes every log where the backup stopped: it
// reads what the backup lacks and nothing twice. Push clients keep their
// cursors on their own machines, where they still describe the database being
// replaced, so the restored one gets a new instance id, which makes them
// resend (see InstanceID).
//
// The schema is not migrated here: a backup is also how one goes back to an
// older dashd, and the next Open migrates it anyway.
func Restore(ctx context.Context, src, dst string, now time.Time) (saved string, err error) {
	// The link stays a link; what it points at is replaced.
	if real, err := filepath.EvalSymlinks(dst); err == nil {
		dst = real
	} else if !os.IsNotExist(err) {
		return "", err
	} else if _, lerr := os.Lstat(dst); lerr == nil {
		return "", fmt.Errorf("%s is a link to a file that does not exist", dst)
	}
	srcInfo, err := os.Stat(src)
	if err != nil {
		return "", err
	}
	if cur, err := os.Stat(dst); err == nil && os.SameFile(srcInfo, cur) {
		return "", fmt.Errorf("%s is the current database, not a backup of it", src)
	}
	dir := filepath.Dir(dst)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}

	tmp, err := prepareRestore(ctx, src, dst)
	if err != nil {
		return "", err
	}
	defer os.Remove(tmp) // gone already once renamed

	release := func() {}
	defer func() { release() }()
	cur, err := os.Stat(dst)
	switch {
	case err == nil:
		if release, err = lockWhole(ctx, dst); err != nil {
			release = func() {}
			return "", err
		}
		if err := os.Chmod(tmp, cur.Mode().Perm()); err != nil {
			return "", err
		}
		if err := keepOwner(tmp, cur); err != nil {
			return "", err
		}
	case !os.IsNotExist(err):
		return "", err
	}
	if runtime.GOOS == "windows" {
		// Windows will not rename over an open file, ours included. That also
		// makes it safe to let go: the rename fails if anyone opens it now.
		release()
		release = func() {}
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}

	saved, undo, done, err := setAside(dst, now)
	if err != nil {
		return "", err
	}
	if err := renameFile(tmp, dst); err != nil {
		return "", errors.Join(fmt.Errorf("replace %s: %w", dst, err), undo())
	}
	done()
	syncDir(dir)
	return saved, nil
}

// prepareRestore writes a checked copy of the backup beside dst, on the same
// filesystem so it can be renamed into place.
func prepareRestore(ctx context.Context, src, dst string) (tmp string, err error) {
	if _, err := InspectFile(ctx, src, true); err != nil {
		return "", err
	}
	// VACUUM INTO accepts an existing file only if it is empty. CreateTemp
	// makes one that is, with mode 0600.
	f, err := os.CreateTemp(filepath.Dir(dst), filepath.Base(dst)+".restoring-*.tmp")
	if err != nil {
		return "", err
	}
	tmp = f.Name()
	f.Close()
	defer func() {
		if err != nil {
			os.Remove(tmp)
		}
	}()

	from, err := openFileReadOnly(src)
	if err != nil {
		return "", err
	}
	_, err = from.ExecContext(ctx, "VACUUM INTO ?", tmp)
	from.Close()
	if err != nil {
		return "", fmt.Errorf("copy %s: %w", src, err)
	}

	to, err := sql.Open("sqlite", tmp)
	if err != nil {
		return "", err
	}
	to.SetMaxOpenConns(1)
	hasMeta, err := hasTable(ctx, to, "meta")
	if err == nil && hasMeta {
		_, err = to.ExecContext(ctx, "DELETE FROM meta WHERE key = 'instance_id'")
	}
	if cerr := to.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return "", fmt.Errorf("prepare the restored copy: %w", err)
	}
	if _, err = InspectFile(ctx, tmp, true); err != nil {
		return "", fmt.Errorf("the copy of the backup is not usable: %w", err)
	}
	if f, err = os.OpenFile(tmp, os.O_RDWR, 0); err != nil {
		return "", err
	}
	err = f.Sync()
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return tmp, err
}

// setAside saves the database at dst under a new name beside it, leaving dst
// in place to be renamed over, and moves its sidecar files to the same name,
// so the saved copy is a complete database. undo reverses all of it; done
// tidies up once dst has been replaced.
func setAside(dst string, now time.Time) (saved string, undo func() error, done func(), err error) {
	base := dst + ".before-restore-" + now.Format("20060102-150405")
	saved = base + ".bak"
	for n := 2; ; n++ {
		if _, err := os.Lstat(saved); os.IsNotExist(err) {
			break
		}
		saved = fmt.Sprintf("%s-%d.bak", base, n)
	}

	closeSource := func() {}
	hadFile := false
	var moved []string
	undo = func() error {
		var errs []error
		for _, s := range moved {
			errs = append(errs, os.Rename(saved+s, dst+s))
		}
		closeSource()
		// Never leave the link behind: it is the live database under a name
		// that says it is a copy.
		if hadFile {
			errs = append(errs, os.Remove(saved))
		}
		return errors.Join(errs...)
	}
	done = func() {
		closeSource()
		// Only an index into the WAL, which SQLite rebuilds.
		_ = os.Remove(saved + "-shm")
	}

	if _, err := os.Lstat(dst); err == nil {
		if closeSource, err = linkOrCopy(dst, saved); err != nil {
			return "", nil, nil, fmt.Errorf("save the current database: %w", err)
		}
		hadFile = true
	}
	for _, s := range sidecars {
		err := os.Rename(dst+s, saved+s)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return "", nil, nil, errors.Join(fmt.Errorf("move %s aside: %w", dst+s, err), undo())
		}
		moved = append(moved, s)
	}
	if !hadFile {
		return "", undo, done, nil
	}
	return saved, undo, done, nil
}

// linkOrCopy gives the file at from a second name, or copies it where the
// filesystem has no hard links. A link is instant and, once from is replaced,
// is the old file itself, damage and all.
//
// closing keeps the source open until called: on Unix, closing any handle on a
// file drops all the locks this process holds on it.
func linkOrCopy(from, to string) (closing func(), err error) {
	if err := linkFile(from, to); err == nil {
		return func() {}, nil
	}
	in, err := os.Open(from)
	if err != nil {
		return nil, err
	}
	closing = func() { in.Close() }
	if runtime.GOOS == "windows" {
		defer in.Close() // no locks to keep, and an open file blocks the rename
		closing = func() {}
	}
	out, err := os.OpenFile(to, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err == nil {
		_, err = io.Copy(out, in)
		if err == nil {
			err = out.Sync()
		}
		if cerr := out.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			os.Remove(to)
		}
	}
	if err != nil {
		closing()
		return nil, err
	}
	return closing, nil
}

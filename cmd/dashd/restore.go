package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/tonym128/dashd/internal/store"
)

// runRestore validates a backup, shows it next to the current database, asks,
// and puts it in place. The current database is saved first; see store.Restore.
func runRestore(ctx context.Context, o options, in io.Reader, inTTY bool, out io.Writer) error {
	if o.listBackups {
		if o.restoreFrom != "" {
			return errors.New("restore -list takes no backup file")
		}
		return listBackups(ctx, o, out)
	}
	if o.restoreFrom == "" {
		return errors.New("name the backup: dashd restore FILE (dashd restore -list shows what there is)")
	}

	backup, err := store.InspectFile(ctx, o.restoreFrom, true)
	if err != nil {
		return fmt.Errorf("cannot restore: %w", err)
	}
	current, curErr := store.InspectFile(ctx, o.db, false)
	missing := os.IsNotExist(curErr)

	fmt.Fprintf(out, "backup   %s\ncurrent  %s\n\n", o.restoreFrom, o.db)
	tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	row := func(name string, cell func(store.FileInfo) string) {
		cur := "-"
		if curErr == nil {
			cur = cell(current)
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\n", name, cell(backup), cur)
	}
	fmt.Fprintln(tw, "\tbackup\tcurrent")
	row("schema version", func(i store.FileInfo) string { return strconv.Itoa(i.SchemaVersion) })
	row("calls", func(i store.FileInfo) string { return strconv.FormatInt(i.Calls, 10) })
	row("sessions", func(i store.FileInfo) string { return strconv.FormatInt(i.Sessions, 10) })
	row("first call", func(i store.FileInfo) string { return callTime(i.First) })
	row("last call", func(i store.FileInfo) string { return callTime(i.Last) })
	row("size", func(i store.FileInfo) string { return fileSize(i.Size) })
	if err := tw.Flush(); err != nil {
		return err
	}
	fmt.Fprintln(out)
	switch {
	case missing:
		fmt.Fprintln(out, "There is no current database.")
	case curErr != nil:
		fmt.Fprintf(out, "The current database cannot be read: %v\n", curErr)
	}
	fmt.Fprintln(out, "The backup is a dashd database and passes the integrity check.")
	if o.validateOnly {
		return nil
	}

	if err := inUseHelp(store.CheckNotInUse(ctx, o.db), o.db); err != nil {
		return err
	}
	if backup.LiveTokens > 0 || backup.Users > 0 {
		fmt.Fprintf(out, "Access goes back too: %d working tokens and %d sign-on users, including any revoked or removed since.\n",
			backup.LiveTokens, backup.Users)
	}
	if !o.yes {
		if !inTTY {
			return errors.New("not restoring without a confirmation: standard input is not a terminal, so pass -yes")
		}
		if missing {
			fmt.Fprint(out, "Restore it? [y/N] ")
		} else {
			fmt.Fprint(out, "Save the current database and replace it with the backup? [y/N] ")
		}
		ok, err := confirm(ctx, in)
		if err != nil {
			return err
		}
		if !ok {
			fmt.Fprintln(out, "Nothing changed.")
			return nil
		}
	}

	saved, err := store.Restore(ctx, o.restoreFrom, o.db, time.Now())
	if err != nil {
		return fmt.Errorf("the current database is unchanged: %w", inUseHelp(err, o.db))
	}
	if saved != "" {
		fmt.Fprintf(out, "Saved the previous database to %s\n", saved)
	}
	fmt.Fprintf(out, "Restored %s from %s\n", o.db, o.restoreFrom)
	fmt.Fprintln(out, "The next scan reads what the logs gained since the backup, and push agents resend their history.")
	return nil
}

func inUseHelp(err error, db string) error {
	if errors.Is(err, store.ErrInUse) {
		return fmt.Errorf("%s is in use: stop the dashd server, scan or other command that has it open, then try again: %w", db, err)
	}
	return err
}

// confirm reads a yes or no. The read is abandoned on ctrl-c, which the
// process otherwise only turns into a cancelled context.
func confirm(ctx context.Context, in io.Reader) (bool, error) {
	answer := make(chan string, 1)
	go func() {
		line, _ := bufio.NewReader(in).ReadString('\n')
		answer <- line
	}()
	select {
	case <-ctx.Done():
		return false, errors.New("interrupted; nothing changed")
	case line := <-answer:
		a := strings.ToLower(strings.TrimSpace(line))
		return a == "y" || a == "yes", nil
	}
}

// findBackups lists the files that look like backups of db, newest first:
// anything named after it (automatic, manual, pre-migration and pre-restore
// copies) and any other *.bak, in dir and beside the database.
func findBackups(db, dir string) ([]string, error) {
	type found struct {
		path string
		mod  time.Time
	}
	var all []found
	dirs := []string{filepath.Dir(db)}
	if dir != "" && filepath.Clean(dir) != dirs[0] {
		dirs = append(dirs, dir)
	}
	for _, d := range dirs {
		entries, err := os.ReadDir(d)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return nil, err
		}
		for _, e := range entries {
			name := e.Name()
			if !strings.HasPrefix(name, filepath.Base(db)+".") && !strings.HasSuffix(name, ".bak") ||
				strings.HasSuffix(name, "-wal") || strings.HasSuffix(name, "-shm") ||
				strings.HasSuffix(name, "-journal") || strings.HasSuffix(name, ".tmp") {
				continue
			}
			path := filepath.Join(d, name)
			if fi, err := os.Stat(path); err == nil && fi.Mode().IsRegular() {
				all = append(all, found{path, fi.ModTime()})
			}
		}
	}
	sort.SliceStable(all, func(i, j int) bool { return all[i].mod.After(all[j].mod) })
	out := make([]string, len(all))
	for i, f := range all {
		out[i] = f.path
	}
	return out, nil
}

func listBackups(ctx context.Context, o options, out io.Writer) error {
	paths, err := findBackups(o.db, o.backupDir)
	if err != nil {
		return err
	}
	if len(paths) == 0 {
		where := filepath.Dir(o.db)
		if o.backupDir != "" {
			where += " or " + o.backupDir
		}
		fmt.Fprintf(out, "No backups in %s\n", where)
		return nil
	}
	tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "WRITTEN\tSCHEMA\tCALLS\tFIRST CALL\tLAST CALL\tSIZE\tFILE")
	for _, p := range paths {
		// Not the integrity check, which reads every file in full.
		i, err := store.InspectFile(ctx, p, false)
		written := i.ModTime.Format("2006-01-02 15:04")
		if err != nil {
			fmt.Fprintf(tw, "%s\t-\t-\t-\t-\t%s\t%s (not usable: %v)\n", written, fileSize(i.Size), p, err)
			continue
		}
		fmt.Fprintf(tw, "%s\t%d\t%d\t%s\t%s\t%s\t%s\n", written, i.SchemaVersion, i.Calls,
			callTime(i.First), callTime(i.Last), fileSize(i.Size), p)
	}
	return tw.Flush()
}

func callTime(t time.Time) string {
	if t.IsZero() {
		return "-"
	}
	return t.Format("2006-01-02 15:04")
}

func fileSize(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GiB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MiB", float64(n)/(1<<20))
	}
	return fmt.Sprintf("%.1f KiB", float64(n)/(1<<10))
}

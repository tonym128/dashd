package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/tonym128/dashd/internal/limits"
	"github.com/tonym128/dashd/internal/line"
	"github.com/tonym128/dashd/internal/money"
	"github.com/tonym128/dashd/internal/store"
)

// The status line runs on every prompt or refresh, so it must be fast and it
// must never put an error where the user's prompt goes. Every failure prints
// an empty line; -verbose sends the reason to stderr.

// lineStdin is where Claude Code's status-line JSON is read from; a variable
// so tests can supply it.
var (
	lineStdin       io.Reader = os.Stdin
	lineStdinIsPipe           = func() bool {
		fi, err := os.Stdin.Stat()
		return err == nil && fi.Mode()&os.ModeCharDevice == 0
	}
	lineCacheDir = func() (string, error) {
		dir, err := os.UserCacheDir()
		return filepath.Join(dir, "dashd"), err
	}
	lineErr io.Writer = os.Stderr
)

const (
	// lineRemoteTimeout bounds a remote fetch; past it the cached line (or
	// nothing) is shown rather than holding up the prompt.
	lineRemoteTimeout = 1500 * time.Millisecond
	// lineStaleFor is how long a cached line may stand in when a fresh one
	// cannot be computed, such as while the server is unreachable.
	lineStaleFor = 10 * time.Minute
	// lineStdinTimeout bounds the wait for Claude Code's JSON.
	lineStdinTimeout = 200 * time.Millisecond
)

func runLine(ctx context.Context, o options, stdout io.Writer) error {
	if o.lineInstall != "" {
		return runLineInstall(o, lineStdin, stdout)
	}
	text, err := lineText(ctx, o, time.Now())
	if err != nil && o.verbose {
		fmt.Fprintln(lineErr, "dashd line:", err)
	}
	fmt.Fprintln(stdout, text)
	return nil
}

// lineText computes the line, from the cache when it is fresh enough.
func lineText(ctx context.Context, o options, now time.Time) (string, error) {
	session := o.lineSession
	if session == "" && o.lineTemplate == "claude-code" && lineStdinIsPipe() {
		session = claudeCodeSession(lineStdin)
	}
	source := o.db
	if o.remote != "" {
		source = o.remote
	}
	key := source + "\x00" + session + "\x00" + time.Local.String()

	cache := loadLineCache()
	entry, cached := cache[key]
	var sum line.Summary
	var fetchErr error
	if cached && now.Sub(entry.At) < o.lineTTL && now.After(entry.At.Add(-time.Second)) {
		sum = entry.Summary
	} else {
		sum, fetchErr = fetchLine(ctx, o, session, now)
		switch {
		case fetchErr == nil:
			cache[key] = lineCacheEntry{At: now, Summary: sum}
			saveLineCache(cache, now)
		case cached && now.Sub(entry.At) < lineStaleFor:
			sum = entry.Summary
		default:
			return "", fetchErr
		}
	}
	if sum.Currency != nil && sum.Currency.Rate > 0 && money.Display() == money.USD {
		// No currency was set here, so the line follows its server.
		money.SetDisplay(*sum.Currency)
	}
	if o.lineFields != "" {
		names, err := line.ParseFields(o.lineFields)
		if err != nil {
			return "", err
		}
		return line.RenderFields(sum, names, o.lineSep, now), fetchErr
	}
	text, err := line.Render(sum, o.lineTemplate, now)
	if err != nil {
		return "", err
	}
	return text, fetchErr
}

// fetchLine computes the summary from the server or the local database.
func fetchLine(ctx context.Context, o options, session string, now time.Time) (line.Summary, error) {
	if o.remote != "" {
		cctx, cancel := context.WithTimeout(ctx, lineRemoteTimeout)
		defer cancel()
		path := "/api/line"
		if session != "" {
			path += "?session=" + url.QueryEscape(session)
		}
		data, err := newRemoteClient(o.remote, readTokenForRemote(o)).do(cctx, "GET", path, nil)
		if err != nil {
			return line.Summary{}, err
		}
		var sum line.Summary
		if err := json.Unmarshal(data, &sum); err != nil {
			return line.Summary{}, fmt.Errorf("decode /api/line: %w", err)
		}
		return sum, nil
	}
	if _, err := os.Stat(o.db); err != nil {
		// No database is not an error to show: dashd has not run here yet.
		return line.Summary{}, fmt.Errorf("no database at %s", o.db)
	}
	st, err := store.Open(o.db)
	if err != nil {
		return line.Summary{}, err
	}
	defer st.Close()
	// A broken limits file costs the limit figure, not the whole line;
	// -verbose names it.
	cfg, lerr := limits.Load(o.limitsFile)
	if lerr != nil {
		cfg = limits.Config{}
		if o.verbose {
			fmt.Fprintln(lineErr, "dashd line: limits:", lerr)
		}
	}
	return line.Compute(ctx, st, cfg, session, now)
}

// claudeCodeSession reads the session id from the JSON Claude Code pipes to
// a status-line command. It waits only briefly: a caller that left stdin
// open with nothing on it must not hang the prompt.
func claudeCodeSession(in io.Reader) string {
	done := make(chan string, 1)
	go func() {
		var payload struct {
			SessionID string `json:"session_id"`
		}
		raw, _ := io.ReadAll(io.LimitReader(in, 1<<20))
		if json.Unmarshal(raw, &payload) == nil {
			done <- payload.SessionID
			return
		}
		done <- ""
	}()
	select {
	case id := <-done:
		return id
	case <-time.After(lineStdinTimeout):
		return ""
	}
}

// ---------------------------------------------------------------- cache

type lineCacheEntry struct {
	At      time.Time    `json:"at"`
	Summary line.Summary `json:"summary"`
}

func lineCachePath() string {
	dir, err := lineCacheDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, "line.json")
}

func loadLineCache() map[string]lineCacheEntry {
	out := map[string]lineCacheEntry{}
	path := lineCachePath()
	if path == "" {
		return out
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return out
	}
	_ = json.Unmarshal(raw, &out)
	return out
}

// saveLineCache writes the cache, dropping entries too old to stand in. It
// is written to a temporary file and renamed, so two prompts refreshing at
// once never read half a file.
func saveLineCache(cache map[string]lineCacheEntry, now time.Time) {
	path := lineCachePath()
	if path == "" {
		return
	}
	for k, e := range cache {
		if now.Sub(e.At) > lineStaleFor {
			delete(cache, k)
		}
	}
	raw, err := json.Marshal(cache)
	if err != nil {
		return
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "line-*.json")
	if err != nil {
		return
	}
	_, werr := tmp.Write(raw)
	cerr := tmp.Close()
	if werr != nil || cerr != nil || os.Rename(tmp.Name(), path) != nil {
		_ = os.Remove(tmp.Name())
	}
}

// ---------------------------------------------------------------- install

// runLineInstall writes the status-line entry into Claude Code's user
// settings, after showing the change and asking.
func runLineInstall(o options, in io.Reader, out io.Writer) error {
	if o.lineInstall != "claude-code" {
		return fmt.Errorf("-install %q: only claude-code is supported; for tmux and shell prompts see docs/status-line.md", o.lineInstall)
	}
	if o.readToken != "" && o.readTokenFile == "" {
		return errors.New("pass the read token with -read-token-file, so the token itself is not written into Claude Code's settings")
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	command := lineCommand(o, exe)
	path := filepath.Join(o.home, ".claude", "settings.json")

	settings := map[string]json.RawMessage{}
	mode := os.FileMode(0o600)
	raw, err := os.ReadFile(path)
	switch {
	case err == nil:
		if info, serr := os.Stat(path); serr == nil {
			mode = info.Mode().Perm()
		}
		if len(strings.TrimSpace(string(raw))) > 0 {
			if err := json.Unmarshal(raw, &settings); err != nil {
				return fmt.Errorf("%s is not valid JSON, so it is left alone: %w", path, err)
			}
		}
	case !os.IsNotExist(err):
		return err
	}
	entry, _ := json.Marshal(map[string]any{"type": "command", "command": command, "padding": 0})

	fmt.Fprintf(out, "Claude Code settings: %s\n", path)
	if old, ok := settings["statusLine"]; ok {
		fmt.Fprintf(out, "  current statusLine: %s\n", old)
	} else {
		fmt.Fprintln(out, "  current statusLine: (none)")
	}
	fmt.Fprintf(out, "  new statusLine:     %s\n", entry)
	if !o.yes {
		fmt.Fprint(out, "Write it? [y/N] ")
		answer, _ := bufio.NewReader(in).ReadString('\n')
		if a := strings.ToLower(strings.TrimSpace(answer)); a != "y" && a != "yes" {
			fmt.Fprintln(out, "Nothing written.")
			return nil
		}
	}
	settings["statusLine"] = entry
	updated, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	if raw != nil {
		backup := path + ".dashd-backup"
		if err := os.WriteFile(backup, raw, mode); err != nil {
			return fmt.Errorf("back up %s: %w", path, err)
		}
		fmt.Fprintf(out, "Backed up the old settings to %s\n", backup)
	}
	if err := os.WriteFile(path, append(updated, '\n'), mode); err != nil {
		return err
	}
	fmt.Fprintln(out, "Written. Claude Code shows it from its next status refresh.")
	return nil
}

// lineCommand is the shell command Claude Code runs, carrying the options
// this install was given so the line reads the same data.
func lineCommand(o options, exe string) string {
	args := []string{shellQuote(exe), "line", "-template", "claude-code"}
	if o.remote != "" {
		args = append(args, "-remote", shellQuote(o.remote))
		if o.readTokenFile != "" {
			args = append(args, "-read-token-file", shellQuote(o.readTokenFile))
		}
	} else if home, err := os.UserHomeDir(); err != nil || o.db != filepath.Join(home, ".local/share/dashd/dashboard.db") {
		args = append(args, "-db", shellQuote(o.db))
	}
	if o.limitsFile != "" {
		args = append(args, "-limits-file", shellQuote(o.limitsFile))
	}
	if o.tz != "" {
		args = append(args, "-tz", shellQuote(o.tz))
	}
	if o.currency != "" {
		args = append(args, "-currency", shellQuote(o.currency), "-exchange-rate", strconv.FormatFloat(o.exchangeRate, 'f', -1, 64))
	}
	return strings.Join(args, " ")
}

// shellQuote single-quotes a value for sh when it needs it.
func shellQuote(v string) string {
	if v != "" && strings.IndexFunc(v, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("-_./:=@+,", r))
	}) < 0 {
		return v
	}
	return "'" + strings.ReplaceAll(v, "'", `'\''`) + "'"
}

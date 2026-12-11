package limits

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"time"
)

// The Antigravity usage reader.
//
// Antigravity's CLI reports the account's quota with `agy usage --json`: for
// each model group (Gemini models, Claude and GPT models) a weekly and a
// five-hour bucket, each with the fraction remaining and when it refreshes.
// The CLI fetches that with its own sign-in, so dashd never sees an
// Antigravity credential: it runs the command and reads the numbers.

// ProviderAntigravity names readings from `agy usage`.
const ProviderAntigravity = "antigravity"

// ErrNotInstalled means the provider's tool was not found on this machine. A
// combined reader skips it quietly: most machines have only some agents.
var ErrNotInstalled = errors.New("not installed")

// AntigravityReader runs `agy usage --json` and turns each bucket into a
// reading. Window names are agy's bucket ids: gemini-weekly, gemini-5h,
// 3p-weekly, 3p-5h.
type AntigravityReader struct {
	// Path is the agy binary. Empty looks for agy on PATH, then in
	// ~/.local/bin under Home (where agy installs itself, and which a
	// systemd user service's PATH often lacks).
	Path string
	Home string
	// Run runs the command and returns its stdout; tests replace it.
	Run func(ctx context.Context, path string, args ...string) ([]byte, error)
	Now func() time.Time
}

func (a AntigravityReader) binary() (string, error) {
	if a.Path != "" {
		return a.Path, nil
	}
	name := "agy"
	if runtime.GOOS == "windows" {
		name = "agy.exe"
	}
	if p, err := exec.LookPath(name); err == nil {
		return p, nil
	}
	if a.Home != "" {
		p := filepath.Join(a.Home, ".local", "bin", name)
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
			return p, nil
		}
	}
	return "", fmt.Errorf("antigravity usage: agy %w", ErrNotInstalled)
}

func runCommand(ctx context.Context, path string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, args...)
	var out bytes.Buffer
	cmd.Stdout = &limitedWriter{w: &out, n: 256 << 10}
	// stderr is not kept: it is agy's to word, and could quote anything.
	if err := cmd.Run(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

type limitedWriter struct {
	w *bytes.Buffer
	n int
}

func (l *limitedWriter) Write(p []byte) (int, error) {
	if l.w.Len()+len(p) > l.n {
		return 0, errors.New("output too large")
	}
	return l.w.Write(p)
}

// Read fetches the current readings, one per enabled bucket.
func (a AntigravityReader) Read(ctx context.Context) ([]Reading, error) {
	path, err := a.binary()
	if err != nil {
		return nil, err
	}
	run := a.Run
	if run == nil {
		run = runCommand
	}
	now := time.Now
	if a.Now != nil {
		now = a.Now
	}
	out, err := run(ctx, path, "usage", "--json")
	if err != nil {
		return nil, fmt.Errorf("antigravity usage: %w", err)
	}
	return parseAntigravityUsage(out, now())
}

// parseAntigravityUsage reads the buckets of `agy usage --json`. A disabled
// bucket (the five-hour limit does not apply while the weekly one is spent)
// is left out rather than reported as unused.
func parseAntigravityUsage(body []byte, now time.Time) ([]Reading, error) {
	var top struct {
		Status  string `json:"status"`
		Command struct {
			Data struct {
				Groups []struct {
					Buckets []struct {
						ID        string   `json:"id"`
						Disabled  bool     `json:"disabled"`
						Remaining *float64 `json:"remaining_fraction"`
						ResetTime string   `json:"reset_time"`
					} `json:"buckets"`
				} `json:"groups"`
			} `json:"data"`
		} `json:"command"`
	}
	if err := json.Unmarshal(body, &top); err != nil {
		return nil, fmt.Errorf("antigravity usage: %w", err)
	}
	if top.Status != "" && top.Status != "SUCCESS" {
		return nil, fmt.Errorf("antigravity usage: status %q", top.Status)
	}
	var out []Reading
	for _, g := range top.Command.Data.Groups {
		for _, b := range g.Buckets {
			if b.Disabled || b.ID == "" || b.Remaining == nil {
				continue
			}
			left := min(max(*b.Remaining, 0), 1)
			r := Reading{Provider: ProviderAntigravity, Window: b.ID, Utilization: (1 - left) * 100, ObservedAt: now.UTC()}
			if t, err := time.Parse(time.RFC3339Nano, b.ResetTime); err == nil {
				r.ResetsAt = t.UTC()
			}
			if ValidReading(r) {
				out = append(out, r)
			}
		}
	}
	if len(out) == 0 {
		return nil, errors.New("antigravity usage: no quota buckets in the output")
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Window < out[j].Window })
	return out, nil
}

// Reader reads one provider's usage.
type Reader interface {
	Read(ctx context.Context) ([]Reading, error)
}

// MultiReader reads every provider it holds and returns what it could. A
// provider whose tool or credentials are not on this machine is skipped
// quietly, unless none was found at all; other failures are joined into the
// error, which may come back together with readings.
type MultiReader []Reader

func (m MultiReader) Read(ctx context.Context) ([]Reading, error) {
	var out []Reading
	var errs, absent []error
	for _, r := range m {
		rs, err := r.Read(ctx)
		out = append(out, rs...)
		switch {
		case err == nil:
		case errors.Is(err, ErrNotInstalled) || errors.Is(err, ErrNoCredentials):
			absent = append(absent, err)
		default:
			errs = append(errs, err)
		}
	}
	if len(out) == 0 && len(errs) == 0 && len(absent) > 0 {
		return nil, errors.Join(absent...)
	}
	return out, errors.Join(errs...)
}

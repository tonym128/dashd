package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"
	"time"

	"github.com/tonym128/dashd/internal/limits"
	"github.com/tonym128/dashd/internal/model"
	"github.com/tonym128/dashd/internal/money"
	"github.com/tonym128/dashd/internal/store"
)

// usageEvery is how often provider usage is read. The endpoint is the
// provider's, not ours, so it is polled gently.
const usageEvery = 5 * time.Minute

// usageReader reads provider limit utilization.
type usageReader interface {
	Read(ctx context.Context) ([]limits.Reading, error)
}

// providerReader is the reader -provider-usage turns on: Claude's usage
// endpoint with Claude Code's credentials (under CLAUDE_CONFIG_DIR or -home,
// or on macOS in the Keychain), and `agy usage` when Antigravity's CLI is
// installed.
func providerReader(o options) usageReader {
	return limits.MultiReader{
		limits.ClaudeReader{
			CredentialsPath: limits.ClaudeCredentialsFile(o.home, os.Getenv("CLAUDE_CONFIG_DIR")),
			Keychain:        limits.ClaudeKeychain(),
		},
		limits.AntigravityReader{Home: o.home},
	}
}

// runProviderUsage reads provider usage on an interval and hands each reading
// to save, until ctx ends.
func runProviderUsage(ctx context.Context, r usageReader, save func([]limits.Reading) error, log *slog.Logger) {
	for {
		rs, err := r.Read(ctx)
		if err != nil {
			log.Warn("could not read provider usage", "error", err)
		}
		if len(rs) > 0 {
			if err := save(rs); err != nil {
				log.Warn("could not save provider usage", "error", err)
			}
		}
		timer := time.NewTimer(usageEvery)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

// sendProviderUsage pushes the provider's utilization readings, at most every
// usageEvery. Only percentages and reset times are sent.
func (r *remoteSink) sendProviderUsage(ctx context.Context) error {
	if r.usage == nil || time.Since(r.usageAt) < usageEvery {
		return nil
	}
	r.usageAt = time.Now()
	rs, err := r.usage.Read(ctx)
	if len(rs) == 0 {
		return err
	}
	for i := range rs {
		rs[i].Machine = ""
	}
	return errors.Join(err, r.postIngest(model.IngestRequest{Machine: r.machine, Version: version, ProviderUsage: rs}))
}

// statusLimits measures plan-limit windows for `dashd status`: from the
// server when the agent pushes to one, otherwise from the local database with
// -limits-file. A failure is reported in the output, never as an error: the
// rest of the status is still worth seeing.
func statusLimits(ctx context.Context, o options, st *store.Store, remote string) ([]limits.Status, string) {
	if remote != "" {
		cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		data, err := newRemoteClient(remote, readTokenForRemote(o)).do(cctx, "GET", "/api/limits", nil)
		switch {
		case err == nil:
		case strings.Contains(err.Error(), ": 401 ") || strings.Contains(err.Error(), ": 403 "):
			// A push agent usually holds only an ingest token.
			return nil, "need -read-token to read them from the server"
		case strings.Contains(err.Error(), ": 404 "):
			// A server older than plan limits.
			return nil, ""
		default:
			return nil, "unavailable: " + err.Error()
		}
		var resp struct {
			Configured bool            `json:"configured"`
			Windows    []limits.Status `json:"windows"`
		}
		if json.Unmarshal(data, &resp) != nil || !resp.Configured {
			return nil, ""
		}
		return resp.Windows, ""
	}
	cfg, err := limits.Load(o.limitsFile)
	if err != nil {
		return nil, err.Error()
	}
	if len(cfg.Accounts) == 0 {
		return nil, ""
	}
	out, err := st.LimitStatuses(ctx, cfg, time.Now())
	if err != nil {
		return nil, err.Error()
	}
	return out, ""
}

// printLimits writes one line per window.
func printLimits(out io.Writer, statuses []limits.Status, now time.Time) {
	for _, s := range statuses {
		fmt.Fprintf(out, "%-15s %s\n", "limit", limitLine(s, now))
	}
}

func limitLine(s limits.Status, now time.Time) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s · %s: ", s.Account, s.Window)
	if !s.Active {
		b.WriteString("no block running")
		// The provider still knows where its own window stands.
		if s.Provider != nil {
			fmt.Fprintf(&b, "; %s reports %.0f%%", s.Provider.Provider, s.Provider.Utilization)
			if !s.Provider.ResetsAt.IsZero() {
				fmt.Fprintf(&b, ", resets in %s", s.Provider.ResetsAt.Sub(now).Round(time.Minute))
			}
		}
		return b.String()
	}
	if s.Percent != nil {
		fmt.Fprintf(&b, "%.0f%% (%s tokens, %s)", *s.Percent, money.Count(s.Tokens), money.Grouped(s.Cost, 2))
	} else {
		fmt.Fprintf(&b, "%s tokens, %s", money.Count(s.Tokens), money.Grouped(s.Cost, 2))
	}
	// The provider's reset is the one it enforces; dashd's own is a guess
	// from the calls it has seen.
	reset := s.Reset
	if s.Provider != nil && !s.Provider.ResetsAt.IsZero() {
		reset = s.Provider.ResetsAt
	}
	if !reset.IsZero() {
		fmt.Fprintf(&b, ", resets in %s", reset.Sub(now).Round(time.Minute))
	}
	if s.LimitAt != nil {
		fmt.Fprintf(&b, ", limit in %s at this pace", s.LimitAt.Sub(now).Round(time.Minute))
	}
	if s.Provider != nil {
		fmt.Fprintf(&b, "; %s reports %.0f%%", s.Provider.Provider, s.Provider.Utilization)
	}
	return b.String()
}

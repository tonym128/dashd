package limits

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"time"
)

// The Claude usage reader.
//
// Claude Code keeps an OAuth token for the user's claude.ai subscription, and
// Anthropic's usage endpoint answers with the utilization of each limit window
// for that token. That is the provider's own figure, so where it is available
// it is better than anything derived from logs.
//
// It is off unless -provider-usage is given, and the token is handled
// narrowly: it is read from Claude Code's credentials file for each request,
// sent only to the usage endpoint, never refreshed (refreshing rotates it and
// would sign Claude Code out), and never stored or pushed. Only the
// percentages and reset times leave this file.

// ClaudeUsageURL is Anthropic's OAuth usage endpoint.
const ClaudeUsageURL = "https://api.anthropic.com/api/oauth/usage"

// ProviderClaude names readings from the Claude usage endpoint.
const ProviderClaude = "claude"

// ErrNoCredentials means Claude Code's credentials file was not found or holds
// no usable token. On macOS Claude Code keeps the token in the Keychain, which
// this reader does not open.
var ErrNoCredentials = errors.New("no Claude Code OAuth credentials found")

// ClaudeReader fetches Claude usage readings.
type ClaudeReader struct {
	// CredentialsPath defaults to ~/.claude/.credentials.json.
	CredentialsPath string
	// URL defaults to ClaudeUsageURL.
	URL    string
	Client *http.Client
	Now    func() time.Time
}

// ClaudeCredentialsPath is where Claude Code keeps its token on Linux and
// Windows, under home.
func ClaudeCredentialsPath(home string) string {
	return filepath.Join(home, ".claude", ".credentials.json")
}

type claudeCredentials struct {
	OAuth struct {
		AccessToken string `json:"accessToken"`
		ExpiresAt   int64  `json:"expiresAt"` // epoch milliseconds
	} `json:"claudeAiOauth"`
}

// token reads the access token, refusing an expired one rather than using it.
func (c ClaudeReader) token(now time.Time) (string, error) {
	path := c.CredentialsPath
	if path == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", ErrNoCredentials
		}
		path = ClaudeCredentialsPath(home)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", ErrNoCredentials
	}
	var creds claudeCredentials
	if err := json.Unmarshal(raw, &creds); err != nil || creds.OAuth.AccessToken == "" {
		return "", ErrNoCredentials
	}
	if creds.OAuth.ExpiresAt > 0 && now.After(time.UnixMilli(creds.OAuth.ExpiresAt)) {
		return "", errors.New("the Claude Code OAuth token has expired; it is refreshed the next time Claude Code runs")
	}
	return creds.OAuth.AccessToken, nil
}

// Read fetches the current readings, one per window the endpoint reports.
func (c ClaudeReader) Read(ctx context.Context) ([]Reading, error) {
	now := time.Now
	if c.Now != nil {
		now = c.Now
	}
	tok, err := c.token(now())
	if err != nil {
		return nil, err
	}
	url := c.URL
	if url == "" {
		url = ClaudeUsageURL
	}
	client := c.Client
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("anthropic-beta", "oauth-2025-04-20")
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("claude usage: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		return nil, fmt.Errorf("claude usage: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		// The body is not echoed: an error page could quote the request.
		return nil, fmt.Errorf("claude usage: status %d", resp.StatusCode)
	}
	return parseClaudeUsage(body, now())
}

// parseClaudeUsage reads every top-level window object with a utilization.
// The set of windows (five_hour, seven_day, seven_day_opus, ...) changes as
// plans change, so none is assumed.
func parseClaudeUsage(body []byte, now time.Time) ([]Reading, error) {
	var top map[string]json.RawMessage
	if err := json.Unmarshal(body, &top); err != nil {
		return nil, fmt.Errorf("claude usage: %w", err)
	}
	var out []Reading
	for name, raw := range top {
		var w struct {
			Utilization *float64 `json:"utilization"`
			ResetsAt    string   `json:"resets_at"`
		}
		if json.Unmarshal(raw, &w) != nil || w.Utilization == nil {
			continue
		}
		r := Reading{Provider: ProviderClaude, Window: name, Utilization: *w.Utilization, ObservedAt: now.UTC()}
		if t, err := time.Parse(time.RFC3339Nano, w.ResetsAt); err == nil {
			r.ResetsAt = t.UTC()
		}
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Window < out[j].Window })
	return out, nil
}

// ValidReading reports whether a reading pushed by a client is plausible
// enough to store.
func ValidReading(r Reading) bool {
	short := func(s string) bool {
		if s == "" || len(s) > 64 {
			return false
		}
		for _, c := range s {
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_' || c == '-') {
				return false
			}
		}
		return true
	}
	return short(r.Provider) && short(r.Window) && r.Utilization >= 0 && r.Utilization <= 1000 && !r.ObservedAt.IsZero()
}

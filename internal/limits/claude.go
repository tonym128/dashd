package limits

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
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
// narrowly: it is read from Claude Code's credentials file (or, on macOS, its
// Keychain item) for each request, sent only to the usage endpoint, never refreshed (refreshing rotates it and
// would sign Claude Code out), and never stored or pushed. Only the
// percentages and reset times leave this file.

// ClaudeUsageURL is Anthropic's OAuth usage endpoint.
const ClaudeUsageURL = "https://api.anthropic.com/api/oauth/usage"

// ProviderClaude names readings from the Claude usage endpoint.
const ProviderClaude = "claude"

// ErrNoCredentials means neither Claude Code's credentials file nor, where
// one is read, its Keychain item holds a usable token.
var ErrNoCredentials = errors.New("no Claude Code OAuth credentials found")

// ClaudeReader fetches Claude usage readings.
type ClaudeReader struct {
	// CredentialsPath defaults to ~/.claude/.credentials.json.
	CredentialsPath string
	// Keychain, when set, is read when the credentials file has no token.
	// That is the case on macOS, where Claude Code keeps it in the Keychain.
	Keychain *Keychain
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

// ClaudeCredentialsFile is where Claude Code keeps its token on Linux and
// Windows: in the first directory CLAUDE_CONFIG_DIR names (configDir), if it
// names one, and otherwise under home.
func ClaudeCredentialsFile(home, configDir string) string {
	for _, d := range strings.Split(configDir, ",") {
		d = strings.TrimSpace(d)
		if d == "" {
			continue
		}
		if d == "~" || strings.HasPrefix(d, "~/") {
			d = filepath.Join(home, strings.TrimPrefix(d, "~"))
		}
		return filepath.Join(d, ".credentials.json")
	}
	return ClaudeCredentialsPath(home)
}

// token reads the access token, refusing an expired one rather than using it.
// The credentials file comes first; the Keychain is opened only when the file
// gives no token.
func (c ClaudeReader) token(ctx context.Context, now time.Time) (string, error) {
	path := c.CredentialsPath
	if path == "" {
		if home, err := os.UserHomeDir(); err == nil {
			path = ClaudeCredentialsPath(home)
		}
	}
	var creds claudeCredentials
	raw, err := os.ReadFile(path)
	if path == "" || err != nil || json.Unmarshal(raw, &creds) != nil || creds.OAuth.AccessToken == "" {
		if c.Keychain == nil {
			return "", ErrNoCredentials
		}
		raw, err := c.Keychain.read(ctx)
		if err != nil {
			return "", err
		}
		creds = claudeCredentials{}
		if json.Unmarshal(raw, &creds) != nil || creds.OAuth.AccessToken == "" {
			return "", ErrNoCredentials
		}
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
	tok, err := c.token(ctx, now())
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

// ClaudeKeychainService is the macOS Keychain item Claude Code keeps its OAuth
// credentials in, as the same JSON as the credentials file.
const ClaudeKeychainService = "Claude Code-credentials"

// keychainWait is how long a Keychain read may wait for the user to answer
// macOS's prompt to let dashd read the item.
const keychainWait = time.Minute

// errKeychainItemMissing means the Keychain has no such item: Claude Code is
// not signed in with a subscription yet. That is worth asking again later.
var errKeychainItemMissing = errors.New("no Claude Code item in the Keychain")

// Keychain reads Claude Code's credentials from the macOS Keychain with the
// system's own security tool, so dashd links no Keychain library.
//
// The first read makes macOS ask whether dashd may read the item. If that is
// refused, or not answered within a minute, the Keychain is not asked again
// until dashd restarts, so the question does not come back every few minutes.
// The item's contents are used for one request and never kept.
type Keychain struct {
	// Run reads the item. It defaults to running /usr/bin/security.
	Run func(ctx context.Context) ([]byte, error)

	mu      sync.Mutex
	refused bool
}

// ClaudeKeychain returns the Keychain reader for this system: one on macOS,
// and nil elsewhere, where Claude Code uses its credentials file.
func ClaudeKeychain() *Keychain {
	if runtime.GOOS != "darwin" {
		return nil
	}
	return &Keychain{}
}

func (k *Keychain) read(ctx context.Context) ([]byte, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.refused {
		return nil, ErrNoCredentials
	}
	run := k.Run
	if run == nil {
		run = func(ctx context.Context) ([]byte, error) { return runSecurity(ctx, ClaudeKeychainService) }
	}
	ctx, cancel := context.WithTimeout(ctx, keychainWait)
	defer cancel()
	raw, err := run(ctx)
	switch {
	case err == nil:
		return raw, nil
	case errors.Is(err, errKeychainItemMissing):
		return nil, ErrNoCredentials
	default:
		// Said once, as a warning; after this the reader is quiet.
		k.refused = true
		return nil, fmt.Errorf("could not read Claude Code's token from the Keychain (%v); dashd will not ask again until it restarts", err)
	}
}

// runSecurity prints a generic password item's secret with macOS's security
// tool. Its exit status 44 means the item does not exist.
func runSecurity(ctx context.Context, service string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "/usr/bin/security", "find-generic-password", "-s", service, "-w")
	out, err := cmd.Output()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() == 44 {
			return nil, errKeychainItemMissing
		}
		if ctx.Err() != nil {
			return nil, errors.New("the prompt was not answered")
		}
		// Stderr is not echoed: it is only ever a status line, but nothing
		// from the item should reach a log.
		return nil, fmt.Errorf("security exited: %v", err)
	}
	return out, nil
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

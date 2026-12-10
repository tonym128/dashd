package limits

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const usageBody = `{
 "five_hour": {"utilization": 42.5, "resets_at": "2026-12-10T15:00:00.123+00:00"},
 "seven_day": {"utilization": 12, "resets_at": "2026-12-14T09:00:00Z"},
 "seven_day_opus": null,
 "extra_usage": {"is_enabled": false}
}`

func writeCreds(t *testing.T, token string, expires time.Time) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), ".credentials.json")
	raw := fmt.Sprintf(`{"claudeAiOauth":{"accessToken":%q,"refreshToken":"r","expiresAt":%d}}`, token, expires.UnixMilli())
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestClaudeReaderReadsUtilization(t *testing.T) {
	now := at("2026-12-10T12:00:00Z")
	var gotAuth, gotBeta string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth, gotBeta = r.Header.Get("Authorization"), r.Header.Get("anthropic-beta")
		_, _ = w.Write([]byte(usageBody))
	}))
	defer srv.Close()
	r := ClaudeReader{CredentialsPath: writeCreds(t, "tok-123", now.Add(time.Hour)), URL: srv.URL, Now: func() time.Time { return now }}
	rs, err := r.Read(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if gotAuth != "Bearer tok-123" || gotBeta == "" {
		t.Fatalf("headers = %q %q", gotAuth, gotBeta)
	}
	if len(rs) != 2 || rs[0].Window != "five_hour" || rs[0].Utilization != 42.5 || rs[1].Window != "seven_day" {
		t.Fatalf("readings = %+v", rs)
	}
	if !rs[0].ResetsAt.Equal(at("2026-12-10T15:00:00.123Z")) || !rs[0].ObservedAt.Equal(now) || rs[0].Provider != ProviderClaude {
		t.Fatalf("reading = %+v", rs[0])
	}
	// The token appears nowhere in what is stored or pushed.
	raw, _ := json.Marshal(rs)
	if strings.Contains(string(raw), "tok-123") {
		t.Fatal("token leaked into readings")
	}
	for _, x := range rs {
		if !ValidReading(x) {
			t.Fatalf("own reading invalid: %+v", x)
		}
	}
}

func TestClaudeReaderRefusesWhatItCannotUse(t *testing.T) {
	now := at("2026-12-10T12:00:00Z")
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		http.Error(w, "nope Bearer secret", http.StatusUnauthorized)
	}))
	defer srv.Close()
	clock := func() time.Time { return now }

	missing := ClaudeReader{CredentialsPath: filepath.Join(t.TempDir(), "none.json"), URL: srv.URL, Now: clock}
	if _, err := missing.Read(context.Background()); err != ErrNoCredentials {
		t.Fatalf("missing = %v", err)
	}
	expired := ClaudeReader{CredentialsPath: writeCreds(t, "tok", now.Add(-time.Minute)), URL: srv.URL, Now: clock}
	if _, err := expired.Read(context.Background()); err == nil || !strings.Contains(err.Error(), "expired") {
		t.Fatalf("expired = %v", err)
	}
	if calls != 0 {
		t.Fatal("a request was sent without a usable token")
	}
	empty := filepath.Join(t.TempDir(), "c.json")
	_ = os.WriteFile(empty, []byte(`{"claudeAiOauth":{}}`), 0o600)
	if _, err := (ClaudeReader{CredentialsPath: empty, URL: srv.URL, Now: clock}).Read(context.Background()); err != ErrNoCredentials {
		t.Fatalf("empty token = %v", err)
	}
	refused := ClaudeReader{CredentialsPath: writeCreds(t, "tok", now.Add(time.Hour)), URL: srv.URL, Now: clock}
	_, err := refused.Read(context.Background())
	if err == nil || !strings.Contains(err.Error(), "401") || strings.Contains(err.Error(), "secret") {
		t.Fatalf("refused = %v", err)
	}
}

func TestParseClaudeUsageRejectsJunk(t *testing.T) {
	if _, err := parseClaudeUsage([]byte("not json"), time.Now()); err == nil {
		t.Fatal("junk accepted")
	}
	rs, err := parseClaudeUsage([]byte(`{"five_hour":{"utilization":5}}`), time.Now())
	if err != nil || len(rs) != 1 || !rs[0].ResetsAt.IsZero() {
		t.Fatalf("no reset = %+v %v", rs, err)
	}
}

func TestValidReading(t *testing.T) {
	ok := Reading{Provider: "claude", Window: "five_hour", Utilization: 50, ObservedAt: time.Now()}
	if !ValidReading(ok) {
		t.Fatal("valid reading refused")
	}
	for name, r := range map[string]Reading{
		"provider": {Provider: "Claude!", Window: "w", ObservedAt: time.Now()},
		"window":   {Provider: "claude", Window: strings.Repeat("w", 65), ObservedAt: time.Now()},
		"util":     {Provider: "claude", Window: "w", Utilization: -1, ObservedAt: time.Now()},
		"big":      {Provider: "claude", Window: "w", Utilization: 5000, ObservedAt: time.Now()},
		"observed": {Provider: "claude", Window: "w"},
	} {
		if ValidReading(r) {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestClaudeCredentialsPath(t *testing.T) {
	if got := ClaudeCredentialsPath("/h"); got != filepath.Join("/h", ".claude", ".credentials.json") {
		t.Fatal(got)
	}
}

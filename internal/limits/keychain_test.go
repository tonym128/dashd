package limits

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func keychainItem(token string, expires time.Time) []byte {
	return []byte(fmt.Sprintf(`{"claudeAiOauth":{"accessToken":%q,"refreshToken":"r","expiresAt":%d}}`+"\n", token, expires.UnixMilli()))
}

// With no credentials file, as on macOS, the token comes from the Keychain.
func TestClaudeReaderFallsBackToKeychain(t *testing.T) {
	now := at("2026-12-10T12:00:00Z")
	var gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		_, _ = w.Write([]byte(usageBody))
	}))
	defer srv.Close()
	reads := 0
	kc := &Keychain{Run: func(context.Context) ([]byte, error) {
		reads++
		return keychainItem("kc-tok", now.Add(time.Hour)), nil
	}}
	r := ClaudeReader{CredentialsPath: filepath.Join(t.TempDir(), "none.json"), Keychain: kc, URL: srv.URL, Now: func() time.Time { return now }}
	rs, err := r.Read(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if gotAuth != "Bearer kc-tok" || len(rs) != 2 || reads != 1 {
		t.Fatalf("auth %q, %d readings, %d Keychain reads", gotAuth, len(rs), reads)
	}
}

// A credentials file with a token wins, and the Keychain is never opened, so
// Linux and Windows never see a prompt.
func TestClaudeReaderPrefersFile(t *testing.T) {
	now := at("2026-12-10T12:00:00Z")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(usageBody))
	}))
	defer srv.Close()
	kc := &Keychain{Run: func(context.Context) ([]byte, error) {
		t.Fatal("the Keychain was read although the file had a token")
		return nil, nil
	}}
	r := ClaudeReader{CredentialsPath: writeCreds(t, "file-tok", now.Add(time.Hour)), Keychain: kc, URL: srv.URL, Now: func() time.Time { return now }}
	if _, err := r.Read(context.Background()); err != nil {
		t.Fatal(err)
	}
}

// An expired Keychain token is refused like an expired file token: no request.
func TestKeychainTokenExpiry(t *testing.T) {
	now := at("2026-12-10T12:00:00Z")
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls++ }))
	defer srv.Close()
	kc := &Keychain{Run: func(context.Context) ([]byte, error) { return keychainItem("old", now.Add(-time.Minute)), nil }}
	r := ClaudeReader{CredentialsPath: filepath.Join(t.TempDir(), "none.json"), Keychain: kc, URL: srv.URL, Now: func() time.Time { return now }}
	if _, err := r.Read(context.Background()); err == nil || !strings.Contains(err.Error(), "expired") || calls != 0 {
		t.Fatalf("err %v, %d requests", err, calls)
	}
}

// A missing item is asked about again on the next poll; a refused or
// unanswered prompt is reported once and then not asked again.
func TestKeychainAsksOnceAfterRefusal(t *testing.T) {
	ctx := context.Background()
	missing := &Keychain{Run: func(context.Context) ([]byte, error) { return nil, errKeychainItemMissing }}
	for i := 0; i < 2; i++ {
		if _, err := missing.read(ctx); err != ErrNoCredentials {
			t.Fatalf("missing item, read %d: %v", i, err)
		}
	}
	if missing.refused {
		t.Fatal("a missing item stopped later reads")
	}

	runs := 0
	denied := &Keychain{Run: func(context.Context) ([]byte, error) {
		runs++
		return nil, errors.New("exit status 128")
	}}
	_, err := denied.read(ctx)
	if err == nil || errors.Is(err, ErrNoCredentials) || !strings.Contains(err.Error(), "restarts") {
		t.Fatalf("first refusal should be a reported error, got %v", err)
	}
	for i := 0; i < 3; i++ {
		if _, err := denied.read(ctx); err != ErrNoCredentials {
			t.Fatalf("after refusal: %v", err)
		}
	}
	if runs != 1 {
		t.Fatalf("the Keychain was asked %d times, want 1", runs)
	}
}

// The prompt gets a deadline, so an unanswered one cannot hold a push pass
// forever.
func TestKeychainReadHasDeadline(t *testing.T) {
	kc := &Keychain{Run: func(ctx context.Context) ([]byte, error) {
		if _, ok := ctx.Deadline(); !ok {
			t.Fatal("no deadline on the Keychain read")
		}
		return nil, errKeychainItemMissing
	}}
	_, _ = kc.read(context.Background())
}

// Nothing from the item reaches the readings or the error text.
func TestKeychainSecretNotLeaked(t *testing.T) {
	now := at("2026-12-10T12:00:00Z")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "no", http.StatusUnauthorized)
	}))
	defer srv.Close()
	kc := &Keychain{Run: func(context.Context) ([]byte, error) { return keychainItem("kc-secret", now.Add(time.Hour)), nil }}
	r := ClaudeReader{CredentialsPath: filepath.Join(t.TempDir(), "none.json"), Keychain: kc, URL: srv.URL, Now: func() time.Time { return now }}
	_, err := r.Read(context.Background())
	if err == nil || strings.Contains(err.Error(), "kc-secret") {
		t.Fatalf("err = %v", err)
	}
}

func TestClaudeKeychainOnlyOnMacOS(t *testing.T) {
	if got := ClaudeKeychain(); (got != nil) != (runtime.GOOS == "darwin") {
		t.Fatalf("ClaudeKeychain() = %v on %s", got, runtime.GOOS)
	}
}

func TestClaudeCredentialsFile(t *testing.T) {
	if got := ClaudeCredentialsFile("/h", ""); got != filepath.Join("/h", ".claude", ".credentials.json") {
		t.Fatal(got)
	}
	if got := ClaudeCredentialsFile("/h", " /c ,/d"); got != filepath.Join("/c", ".credentials.json") {
		t.Fatal(got)
	}
	if got := ClaudeCredentialsFile("/h", "~/x"); got != filepath.Join("/h", "x", ".credentials.json") {
		t.Fatal(got)
	}
}

// On macOS, the security tool's answer for an item that does not exist is
// read as "missing", which is asked about again later, not as a refusal.
func TestRunSecurityMissingItem(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("the Keychain is macOS only")
	}
	service := fmt.Sprintf("dashd-test-no-such-item-%d", time.Now().UnixNano())
	if _, err := runSecurity(context.Background(), service); !errors.Is(err, errKeychainItemMissing) {
		t.Fatalf("missing item = %v, want errKeychainItemMissing", err)
	}
}

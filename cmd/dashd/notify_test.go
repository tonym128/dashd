package main

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tonym128/dashd/internal/budget"
	"github.com/tonym128/dashd/internal/notify"
	"github.com/tonym128/dashd/internal/notify/smtptest"
)

func TestDigestGoesToEveryChannel(t *testing.T) {
	db := seededDB(t)
	var published, token string
	topic := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		published, token = string(b), r.Header.Get("Authorization")
	}))
	defer topic.Close()
	down := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(500) }))
	defer down.Close()
	srv := smtptest.New(t, smtptest.Config{})
	tokenFile := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(tokenFile, []byte("tk_example\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Flags and environment mix, as they do for the other options.
	t.Setenv("DASHD_NTFY_URL", topic.URL+"/dashd")
	t.Setenv("DASHD_EMAIL_FROM", "dashd@example.com")
	t.Setenv("DASHD_SMTP_SERVER", srv.Addr)
	args := []string{"digest", "-db", db, "-ntfy-token-file", tokenFile, "-email-to", "a@example.com,b@example.com", "-smtp-tls", "none"}
	out, code := cli(t, args...)
	if code != 0 || !strings.Contains(out, "digest sent") || strings.Contains(out, "Top projects") {
		t.Fatalf("digest = %d %s", code, out)
	}
	if mails := srv.Mail(); !strings.Contains(published, "dashd digest") || token != "Bearer tk_example" ||
		len(mails) != 1 || len(mails[0].To) != 2 || !strings.Contains(mails[0].Data, "dashd digest") {
		t.Fatalf("ntfy %q (%s), mail %+v", published, token, mails)
	}

	// The webhook failing leaves the others alone, and is still a failure.
	out, code = cli(t, append(args, "-webhook-url", down.URL)...)
	if code == 0 || !strings.Contains(out, "status 500") || !strings.Contains(out, "still sent by: ntfy, email") || len(srv.Mail()) != 2 {
		t.Fatalf("with a broken webhook = %d %s, %d mails", code, out, len(srv.Mail()))
	}
}

func TestNotifiersRefuseHalfAConfiguration(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	mail := options{emailTo: "a@example.com", emailFrom: "d@example.com", smtpServer: "mail.example.com"}
	noFrom, noTLS := mail, mail
	noFrom.emailFrom = ""
	noTLS.smtpTLS, noTLS.smtpUsername, noTLS.smtpPassword = "none", "me", "hunter2-example"
	for name, o := range map[string]options{
		"token without a topic": {ntfyToken: "tk"},
		"bad topic":             {ntfyURL: "https://ntfy.sh"},
		"no sender":             noFrom,
		"only a password":       {smtpPassword: "hunter2-example"},
		"password without TLS":  noTLS,
	} {
		if n, err := notifiers(o, log); err == nil || strings.Contains(err.Error(), "hunter2") {
			t.Errorf("%s: %v %v", name, n, err)
		}
	}
	if n, err := notifiers(options{}, log); err != nil || len(n) != 0 {
		t.Errorf("nothing configured: %v %v", n, err)
	}
	// The server finds out at startup.
	if out, code := cli(t, "serve", "-db", seededDB(t), "-addr", "127.0.0.1:0", "-email-to", "a@example.com"); code == 0 || !strings.Contains(out, "-email-from") {
		t.Errorf("serve = %d %s", code, out)
	}

	var warned strings.Builder
	for url, want := range map[string]bool{"http://ntfy.example.com/t": true, "https://ntfy.example.com/t": false, "http://127.0.0.1/t": false} {
		warned.Reset()
		if _, err := notifiers(options{ntfyURL: url, ntfyToken: "tk_example"}, slog.New(slog.NewTextHandler(&warned, nil))); err != nil {
			t.Fatal(err)
		}
		if (warned.Len() > 0) != want || strings.Contains(warned.String(), "tk_example") {
			t.Errorf("%s: logged %q", url, &warned)
		}
	}
}

func TestProxyBudgetEventsReachEveryChannel(t *testing.T) {
	srv := smtptest.New(t, smtptest.Config{})
	down := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(500) }))
	defer down.Close()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	channels, err := notifiers(options{webhookURL: down.URL, emailTo: "a@example.com", emailFrom: "d@example.com", smtpServer: srv.Addr, smtpTLS: "none"}, log)
	if err != nil {
		t.Fatal(err)
	}
	budgetEventSink(filepath.Join(t.TempDir(), "events.jsonl"), channels, log)(
		budget.Event{Budget: "b", Kind: budget.EventBlocked, Message: "over"})
	for deadline := time.Now().Add(20 * time.Second); len(srv.Mail()) == 0 && time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
	}
	if got := srv.Mail(); len(got) != 1 || !strings.Contains(got[0].Data, "dashd: over") {
		t.Errorf("mail %+v", got)
	}

	titles := map[string]bool{}
	for _, kind := range []string{budget.EventSoft, budget.EventHard, budget.EventBlocked, budget.EventThrottled, budget.EventOverride} {
		m := budgetMessage(budget.Event{Budget: "b", Kind: kind, Message: "x"})
		titles[m.Title] = true
		if (m.Severity == notify.Critical) != (kind == budget.EventBlocked) {
			t.Errorf("%s has severity %d", kind, m.Severity)
		}
	}
	if len(titles) != 5 {
		t.Errorf("events share a title: %v", titles)
	}
}

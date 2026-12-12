package main

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"testing"
)

func discardLog() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func TestTopOnceLocal(t *testing.T) {
	db := seededDB(t)
	t.Setenv("COLUMNS", "90")
	out, code := cli(t, "top", "-db", db, "-once", "-period", "all", "-models", "/nonexistent.json")
	if code != 0 {
		t.Fatalf("top = %d %s", code, out)
	}
	for _, want := range []string{"dashd top · All time · local", "claude-sonnet-4-6", "unknown-x", "q quit"} {
		if !strings.Contains(out, want) {
			t.Errorf("top output lacks %q:\n%s", want, out)
		}
	}
	// Piped output is plain text, no escape sequences.
	if strings.Contains(out, "\x1b") {
		t.Errorf("piped output has escapes: %q", out)
	}
	for _, l := range strings.Split(strings.TrimRight(out, "\n"), "\n") {
		if n := len([]rune(l)); n > 90 {
			t.Errorf("line is %d columns, want at most 90: %q", n, l)
		}
	}

	if out, code := cli(t, "top", "-db", db, "-once", "-period", "week"); code == 0 || !strings.Contains(out, "want one of today") {
		t.Fatalf("bad -period = %d %s", code, out)
	}
	if out, code := cli(t, "top", "-db", db, "-once", "-project", "/p/sb", "-period", "all"); code != 0 ||
		strings.Contains(out, "claude-sonnet-4-6") || !strings.Contains(out, "unknown-x") {
		t.Fatalf("top -project = %d %s", code, out)
	}
}

func TestTopOnceRemote(t *testing.T) {
	ts, _ := seedRemoteTestServer(t)
	var out strings.Builder
	o := options{remote: ts.URL, readToken: "read-secret", period: "today", once: true}
	if err := runTop(context.Background(), o, nil, &out, discardLog()); err != nil {
		t.Fatalf("runTop remote: %v", err)
	}
	if s := out.String(); !strings.Contains(s, "Today ·") || !strings.Contains(s, "claude-sonnet-4-6") {
		t.Fatalf("remote top:\n%s", s)
	}

	o.readToken = "wrong"
	if err := runTop(context.Background(), o, nil, &out, discardLog()); err == nil {
		t.Fatal("remote top with a bad token succeeded")
	}
}

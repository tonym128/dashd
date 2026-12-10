package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDoctorProbeAndUnverifiedSources(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, ".grok", "sessions", "s1")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	line := `{"params":{"sessionId":"s1","update":{"sessionUpdate":"turn_completed","usage":{"modelUsage":{"grok-4":{"inputTokens":100,"outputTokens":20}}}},"_meta":{"eventId":"e1","agentTimestampMs":1793966410000}}}` + "\n"
	if err := os.WriteFile(filepath.Join(dir, "updates.jsonl"), []byte(line), 0o644); err != nil {
		t.Fatal(err)
	}
	o := options{db: filepath.Join(home, "d.db"), home: home, models: filepath.Join(home, "models.json"), machine: "m"}

	var out bytes.Buffer
	if err := runDoctor(context.Background(), o, &out); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"grok       found", "[unverified]", "dashd doctor -probe grok", "cursor     not found"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("doctor output lacks %q:\n%s", want, out.String())
		}
	}

	out.Reset()
	o.probe = "grok"
	if err := runDoctor(context.Background(), o, &out); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"probe:     grok (unverified parser)", "calls:     1", "100 in, 20 out", "model:     grok-4 (1 calls)", "Compare these totals"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("probe output lacks %q:\n%s", want, out.String())
		}
	}

	out.Reset()
	o.probe = "kiro"
	if err := runDoctor(context.Background(), o, &out); err != nil || !strings.Contains(out.String(), "found:     nothing") {
		t.Errorf("probe of an absent agent: %v\n%s", err, out.String())
	}
	o.probe = "nonesuch"
	if err := runDoctor(context.Background(), o, &out); err == nil {
		t.Error("probe of an unknown agent succeeded")
	}
}

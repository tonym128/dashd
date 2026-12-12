package source

import (
	"strings"
	"testing"
	"time"
)

// The embedded table says when its rates were checked, so the warning about
// running on it can say how old they are.
func TestFallbackTableHasUpdatedDate(t *testing.T) {
	p, err := NewFallbackPricer()
	if err != nil {
		t.Fatal(err)
	}
	updated := p.FallbackUpdated()
	d, err := time.Parse("2006-01-02", updated)
	if err != nil {
		t.Fatalf("manual_pricing.json updated = %q, want YYYY-MM-DD", updated)
	}
	if d.After(time.Now().Add(24 * time.Hour)) {
		t.Errorf("manual_pricing.json updated %s is in the future", updated)
	}
}

// Patterns are normalised like model names, so one row covers every spelling.
// These dotted forms used to be rows of their own.
func TestFallbackMatchesEverySpelling(t *testing.T) {
	p, err := NewFallbackPricer()
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{"0", "1", "5", "6", "7", "8"} {
		want, ok := p.Resolve("claude-opus-4-" + v)
		if !ok {
			t.Fatalf("claude-opus-4-%s is unpriced", v)
		}
		for _, name := range []string{"claude-opus-4." + v, "Claude-Opus-4." + v, "anthropic/claude-opus-4." + v, "claude-opus-4-" + v + "-20251101"} {
			got, ok := p.Resolve(name)
			if !ok || got.Input != want.Input || got.Output != want.Output {
				t.Errorf("%s = %+v %v, want %+v", name, got, ok, want)
			}
		}
	}
	if _, ok := p.Resolve("gemini-3.1-pro-preview"); !ok {
		t.Error("gemini-3.1-pro-preview is unpriced")
	}
}

func TestFallbackTableFormats(t *testing.T) {
	var p Pricer
	if err := p.loadManualBytes([]byte(`{"gpt-x": {"input": 1, "output": 2}}`), "flat"); err != nil {
		t.Fatalf("a rates-only table: %v", err)
	}
	if p.FallbackUpdated() != "" || len(p.manual) != 1 {
		t.Errorf("flat table read as updated=%q, %d rows", p.FallbackUpdated(), len(p.manual))
	}
	err := p.loadManualBytes([]byte(`{"updated": "2026-01-01", "models": {"m-4.5": {"input": 1}, "m-4-5": {"input": 1}}}`), "dup")
	if err == nil || !strings.Contains(err.Error(), "normalise") {
		t.Errorf("two spellings of one pattern: err = %v", err)
	}
	if err := p.loadManualBytes([]byte(`{"updated": "soon", "models": {}}`), "date"); err == nil {
		t.Error("a malformed updated date was accepted")
	}
}

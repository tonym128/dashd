package source

import (
	"os"
	"path/filepath"
	"testing"
)

func TestContextLength(t *testing.T) {
	path := filepath.Join(t.TempDir(), "models.json")
	doc := `{"data":[
		{"id":"anthropic/claude-sonnet-4.5","context_length":200000,"pricing":{"prompt":"0.000003","completion":"0.000015"}},
		{"id":"anthropic/claude-sonnet-4.5:extended","context_length":1000000,"pricing":{"prompt":"0.000006","completion":"0.00003"}},
		{"id":"vendor/no-window","pricing":{"prompt":"0.000001","completion":"0.000001"}}]}`
	if err := os.WriteFile(path, []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}
	p, err := NewPricer(path, "")
	if err != nil {
		t.Fatal(err)
	}
	for model, want := range map[string]int{
		"claude-sonnet-4-5":          200000,
		"claude-sonnet-4-5-20250929": 200000,
		"no-window":                  0,
		"never-heard-of-it":          0,
		"":                           0,
	} {
		if got := p.ContextLength(model); got != want {
			t.Errorf("ContextLength(%q) = %d, want %d", model, got, want)
		}
	}
	if err := p.ReloadOpenRouter(path); err != nil {
		t.Fatal(err)
	}
	if p.ContextLength("claude-sonnet-4-5") != 200000 {
		t.Error("reload lost the context windows")
	}
	var nilPricer *Pricer
	if nilPricer.ContextLength("x") != 0 {
		t.Error("nil pricer")
	}
}

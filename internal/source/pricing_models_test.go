package source

import (
	"math"
	"os"
	"path/filepath"
	"regexp"
	"testing"
	"time"
)

// Input, output, cache read, five-minute and one-hour cache write per million
// tokens, from Anthropic's price list on 2026-12-23. Both the shipped catalogue
// and the built-in table have to give them.
func TestClaudePrices(t *testing.T) {
	want := map[string][5]float64{
		"claude-fable-5-2":  {8, 40, 0.20, 10, 16},
		"claude-mythos-5-2": {8, 40, 0.20, 10, 16},
		"claude-fable-5-1":  {10, 50, 0.25, 12.5, 20},
		"claude-fable-5":    {10, 50, 1, 12.5, 20},
		"claude-opus-5-6":   {4, 20, 0.20, 5, 8},
		"claude-opus-5-5":   {4, 20, 0.20, 5, 8},
		"claude-opus-5":     {5, 25, 0.50, 6.25, 10},
		"claude-opus-4-8":   {5, 25, 0.50, 6.25, 10},
		"claude-sonnet-5-6": {2, 10, 0.10, 2.5, 4},
		"claude-sonnet-5-5": {2, 10, 0.10, 2.5, 4},
		"claude-sonnet-5":   {2, 10, 0.20, 2.5, 4},
		"claude-sonnet-4-6": {3, 15, 0.30, 3.75, 6},
		"claude-haiku-5-5":  {0.5, 2.5, 0.05, 0.625, 1}, // a prompt over 100K
		"claude-haiku-4-5":  {1, 5, 0.10, 1.25, 2},
	}
	for name, p := range shippedPricers(t) {
		for m, w := range want {
			const n = 1_000_000
			for i, tokens := range [][5]int{{n}, {200_000, n}, {0, 0, n}, {0, 0, 0, n}, {0, 0, 0, n, n}} {
				got, ok := p.CostCall(m, tokens[0], tokens[1], tokens[2], tokens[3], tokens[4])
				if i == 1 {
					got -= 0.2 * w[0]
				}
				if !ok || !near(got, w[i]) {
					t.Errorf("%s: %s rate %d = %v (priced %v), want %v", name, m, i, got, ok, w[i])
				}
			}
		}
		if got, _ := p.CostCall("claude-haiku-5-5", 40_000, 10_000, 50_000, 0, 0); !near(got, 0.0095) {
			t.Errorf("%s: Haiku 5.5 with a 90K prompt = %v, want the lower prices, 0.0095", name, got)
		}
	}
}

func shippedPricers(t *testing.T) map[string]*Pricer {
	t.Helper()
	live, err := NewPricer("../../models.json", "")
	if err != nil {
		t.Fatal(err)
	}
	fallback, err := NewFallbackPricer()
	if err != nil {
		t.Fatal(err)
	}
	return map[string]*Pricer{"models.json": live, "built-in": fallback}
}

func TestFallbackLeavesUnknownClaudeVersionsUnpriced(t *testing.T) {
	p := shippedPricers(t)["built-in"]
	for _, m := range []string{"claude-opus-5-9", "claude-sonnet-5-10-preview", "claude-fable-5-3-20270401"} {
		if r, ok := p.Resolve(m); ok {
			t.Errorf("%s priced as %+v, want unpriced", m, r)
		}
	}
	for _, m := range []string{"claude-opus-5-20260301", "anthropic.claude-opus-5-6-v1:0", "claude-sonnet-4-20250514", "claude-haiku-4-5@20251001"} {
		if _, ok := p.Resolve(m); !ok {
			t.Errorf("%s is unpriced", m)
		}
	}
}

func TestVariablePriceIsNotFree(t *testing.T) {
	path := filepath.Join(t.TempDir(), "models.json")
	if err := os.WriteFile(path, []byte(`{"data":[
		{"id":"x/router","context_length":1000,"pricing":{"prompt":"-1","completion":"-1"}},
		{"id":"x/plain","pricing":{"prompt":"0.000001","completion":"0"}}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	p, err := NewPricer(path, "")
	if err != nil {
		t.Fatal(err)
	}
	if cost, ok := p.Cost("x/router", 1e6, 0, 0, 0); ok {
		t.Errorf("a router with no fixed price cost %v, want unpriced", cost)
	}
	if cost, ok := p.Cost("x/plain", 1e6, 0, 0, 0); !ok || !near(cost, 1) {
		t.Errorf("x/plain = %v %v, want 1", cost, ok)
	}
}

func TestGemini4CacheWritesChargedFromJanuary(t *testing.T) {
	p := shippedPricers(t)["built-in"]
	for day, want := range map[int]float64{11: 0, 12: 5} {
		at := time.Date(2027, 1, day, 12, 0, 0, 0, time.UTC)
		if got, ok := p.CostCallAt(at, "gemini-4-carbon", 0, 0, 0, 1e6, 0); !ok || !near(got, want) {
			t.Errorf("12 January boundary, day %d: %v, want %v", day, got, want)
		}
	}
}

// The release workflow proves the image has its price dump by pricing one model
// that only the dump knows. A refresh that drops the model would otherwise stop
// the next release.
func TestReleaseProbeModel(t *testing.T) {
	workflow, err := os.ReadFile("../../.github/workflows/release.yml")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`"model":"([^"]+)"`).FindSubmatch(workflow)
	if m == nil {
		t.Fatal("release.yml no longer prices a model; delete this test")
	}
	probe := string(m[1])
	pricers := shippedPricers(t)
	if cost, ok := pricers["models.json"].Cost(probe, 1_000_000, 1_000_000, 0, 0); !ok || cost < 0.01 {
		t.Errorf("models.json prices %s at %v (known: %v); pick a model it has for release.yml", probe, cost, ok)
	}
	if _, ok := pricers["built-in"].Cost(probe, 1_000_000, 1_000_000, 0, 0); ok {
		t.Errorf("the fallback table knows %s too, so pricing it proves nothing", probe)
	}
}

// Antigravity's logs name Gemini 4 models without the 4, as Google's price list
// titles them; the catalogue only has the full names.
func TestShortGeminiNamesHaveAPrice(t *testing.T) {
	for name, p := range shippedPricers(t) {
		for _, m := range []string{"carbon", "argon", "neon", "hydrogen"} {
			for _, at := range []string{"2026-12-23", "2027-02-01"} {
				day, _ := time.Parse(time.DateOnly, at)
				short, ok := p.CostCallAt(day, "gemini-"+m, 1e6, 1e6, 1e6, 1e6, 0)
				full, _ := p.CostCallAt(day, "gemini-4-"+m, 1e6, 1e6, 1e6, 1e6, 0)
				if !ok || short == 0 || (name == "built-in" && short != full) {
					t.Errorf("%s: gemini-%s on %s = %v (known: %v), gemini-4-%s = %v", name, m, at, short, ok, m, full)
				}
			}
		}
	}
}

func TestBuiltInTableMatchesCatalogue(t *testing.T) {
	p := shippedPricers(t)
	for _, m := range []string{"muse-wonder", "muse-spark-1.1", "muse-spark-1.2", "muse-spark-1.3", "muse-ember", "muse-ember-1.1",
		"gpt-5.4", "gpt-5.4-mini", "gpt-5.4-nano", "gpt-5.4-pro"} {
		for _, prompt := range []int{100_000, 400_000} {
			want, _ := p["models.json"].Cost(m, prompt, 1000, 0, 0)
			got, ok := p["built-in"].Cost(m, prompt, 1000, 0, 0)
			if !ok || want == 0 || math.Abs(got-want) > 1e-9 {
				t.Errorf("%s, %d tokens in: built-in %v (known: %v), catalogue %v", m, prompt, got, ok, want)
			}
		}
	}
	for name, pr := range p {
		for _, m := range []string{"muse-spark-1.2-contributor-free", "Muse-Glimmer-30B-GGUF-UD-IQ3_M", "muse-ember-1.1:free"} {
			if c, _ := pr.Cost(m, 1e6, 1e6, 0, 0); c != 0 {
				t.Errorf("%s charges %v for %s, which is free to call", name, c, m)
			}
		}
	}
}

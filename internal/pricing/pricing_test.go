package pricing

import (
	"encoding/json"
	"math"
	"testing"

	"github.com/aosplane-hq/aosplane-receipt/internal/activity"
)

func near(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

// Distinct counts per field so a rate applied to the wrong field shows. The
// prompt (13,000 tokens) stays under every long-context threshold.
var mixed = activity.Usage{Input: 1000, Output: 2000, CacheRead: 3000, CacheWrite5m: 4000, CacheWrite1h: 5000}

func TestCostPerFamily(t *testing.T) {
	// want = (input + 2*output + 3*cache_read + 4*write_5m + 5*write_1h) / 1000.
	for _, tc := range []struct {
		model string
		want  float64
	}{
		{"claude-fable-5-2", (8 + 80 + 0.6 + 40 + 80) / 1000.0},
		{"claude-mythos-5-2", (8 + 80 + 0.6 + 40 + 80) / 1000.0},
		{"claude-fable-5-1", (10 + 100 + 0.75 + 50 + 100) / 1000.0},
		{"claude-mythos-5-1", (10 + 100 + 0.75 + 50 + 100) / 1000.0},
		{"claude-fable-5", (10 + 100 + 3 + 50 + 100) / 1000.0},
		{"claude-mythos-5", (10 + 100 + 3 + 50 + 100) / 1000.0},
		{"claude-opus-5-5", (4 + 40 + 0.6 + 20 + 40) / 1000.0},
		{"claude-opus-5", (5 + 50 + 1.5 + 25 + 50) / 1000.0},
		{"claude-opus-4-8", (5 + 50 + 1.5 + 25 + 50) / 1000.0},
		{"claude-opus-4-5", (5 + 50 + 1.5 + 25 + 50) / 1000.0},
		{"claude-opus-4-1", (15 + 150 + 4.5 + 75 + 150) / 1000.0},
		{"claude-opus-4", (15 + 150 + 4.5 + 75 + 150) / 1000.0},
		{"claude-sonnet-5-5", (2 + 20 + 0.3 + 10 + 20) / 1000.0},
		{"claude-sonnet-5", (2 + 20 + 0.6 + 10 + 20) / 1000.0},
		{"claude-sonnet-4-6", (3 + 30 + 0.9 + 15 + 30) / 1000.0},
		{"claude-haiku-5-5", (0.1 + 1 + 0.03 + 0.5 + 1) / 1000.0},
		{"claude-haiku-4-5", (1 + 10 + 0.3 + 5 + 10) / 1000.0},
		// OpenAI bills cache writes as input.
		{"gpt-5.3-codex", (1.75 + 28 + 0.525 + 7 + 8.75) / 1000.0},
		{"gpt-5.1-codex-mini", (0.25 + 4 + 0.075 + 1 + 1.25) / 1000.0},
		{"gpt-6.1-sol", (2 + 20 + 0.3 + 8 + 10) / 1000.0},
		{"gpt-5.6-sol", (5 + 60 + 1.5 + 20 + 25) / 1000.0},
		{"gpt-6.2-astra", (8 + 80 + 1.2 + 32 + 40) / 1000.0},
		{"gpt-6-luna", (0.1 + 1 + 0.03 + 0.4 + 0.5) / 1000.0},
		// No cached-input price listed: cached tokens bill as input.
		{"gpt-5.5-pro", (30 + 360 + 90 + 120 + 150) / 1000.0},
	} {
		got, ok := Cost(tc.model, mixed, false)
		if !ok || !near(got, tc.want) {
			t.Errorf("Cost(%q) = %v, %v; want %v, true", tc.model, got, ok, tc.want)
		}
	}
}

func TestCostCacheWriteTTL(t *testing.T) {
	if got, _ := Cost("claude-opus-5-5", activity.Usage{CacheWrite5m: 1_000_000}, false); !near(got, 5) {
		t.Errorf("5m write = %v, want 5", got)
	}
	if got, _ := Cost("claude-opus-5-5", activity.Usage{CacheWrite1h: 1_000_000}, false); !near(got, 8) {
		t.Errorf("1h write = %v, want 8", got)
	}
}

func TestCostFast(t *testing.T) {
	u := activity.Usage{Input: 1_000_000, Output: 1_000_000}
	if got, ok := Cost("claude-opus-5-5", u, true); !ok || !near(got, 48) {
		t.Errorf("opus-5-5 fast = %v, %v; want 48", got, ok)
	}
	if got, ok := Cost("gpt-5.5", u, true); !ok || !near(got, (5+30)*2.5) {
		t.Errorf("gpt-5.5 fast = %v, %v; want %v", got, ok, (5+30)*2.5)
	}
	if got, ok := Cost("gpt-5-mini", u, true); !ok || !near(got, (0.25+2)*1.8) {
		t.Errorf("gpt-5-mini fast = %v, %v; want %v", got, ok, (0.25+2)*1.8)
	}
	// No fast multiplier on record: list price, still ok.
	if got, ok := Cost("claude-fable-5-1", u, true); !ok || !near(got, 60) {
		t.Errorf("fable-5-1 fast = %v, %v; want 60", got, ok)
	}
}

func TestCostHaiku55LongContext(t *testing.T) {
	// Exactly 100,000 prompt tokens is still base price.
	at := activity.Usage{Input: 40_000, CacheRead: 60_000, Output: 10_000}
	if got, _ := Cost("claude-haiku-5-5", at, false); !near(got, 0.0096) {
		t.Errorf("at threshold = %v, want 0.0096", got)
	}
	// One more prompt token puts every rate, output included, at 5x.
	above := at
	above.Input++
	if got, _ := Cost("claude-haiku-5-5", above, false); !near(got, 0.0096001*5) {
		t.Errorf("above threshold = %v, want %v", got, 0.0096001*5)
	}
}

func TestCostUnknown(t *testing.T) {
	// Near names are different prices: unknown, not their neighbour's.
	for _, m := range []string{"", "codex-auto-review", "claude-3-5-sonnet-20241022", "gemini-3-pro",
		"gpt-5-micro", "gpt-6.2-sol-pro", "claude-opus-4-9", "<synthetic>"} {
		if got, ok := Cost(m, mixed, false); ok || got != 0 {
			t.Errorf("Cost(%q) = %v, %v; want 0, false", m, got, ok)
		}
	}
}

func TestNormalize(t *testing.T) {
	for in, want := range map[string]string{
		"claude-opus-5-5[1m]":                          "claude-opus-5-5",
		"claude-haiku-4-5-20251001":                    "claude-haiku-4-5",
		"us.anthropic.claude-sonnet-4-5-20250929-v1:0": "claude-sonnet-4-5",
		"global.anthropic.claude-opus-4-6-v1:0":        "claude-opus-4-6",
		"anthropic.claude-opus-4-1-20250805-v1:0":      "claude-opus-4-1",
		"anthropic/claude-sonnet-5-5":                  "claude-sonnet-5-5",
		"claude-opus-4-5@20251101":                     "claude-opus-4-5",
		"claude-sonnet-4-20250514":                     "claude-sonnet-4",
		"Claude-Opus-4-8":                              "claude-opus-4-8",
		"gpt-5.3-codex":                                "gpt-5.3-codex",
		"openai/gpt-5.5":                               "gpt-5.5",
		"gpt-5-2025-08-07":                             "gpt-5",
		"gpt-6.2-sol":                                  "gpt-6.2-sol",
		"gpt-5-mini":                                   "gpt-5-mini",
		"gpt-5.5-pro":                                  "gpt-5.5-pro",
		"gpt-5-micro":                                  "",
		"gpt-6.2-sol-pro":                              "",
		"claude-opus-4-9":                              "",
		"claude-fable-5-2-some-variant":                "",
		"codex-auto-review":                            "",
		"claude-3-5-sonnet-20241022":                   "",
		"":                                             "",
	} {
		if got := Normalize(in); got != want {
			t.Errorf("Normalize(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestTable(t *testing.T) {
	var file struct {
		AsOf    string                     `json:"as_of"`
		Sources map[string]json.RawMessage `json:"sources"`
		Models  map[string]struct {
			Source string `json:"source"`
		} `json:"models"`
	}
	if err := json.Unmarshal(pricesJSON, &file); err != nil {
		t.Fatal(err)
	}
	if file.AsOf != AsOf {
		t.Errorf("prices.json as_of %q, AsOf %q", file.AsOf, AsOf)
	}
	for id, m := range file.Models {
		if _, ok := file.Sources[m.Source]; !ok {
			t.Errorf("%s: source %q not in sources", id, m.Source)
		}
		if p := table[id]; p.Input <= 0 || p.Output <= 0 || p.CacheRead <= 0 || p.CacheWrite5m <= 0 || p.CacheWrite1h <= 0 {
			t.Errorf("%s: missing a rate: %+v", id, p)
		}
	}
}

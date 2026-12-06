// Package pricing turns one model response's token counts into its
// list-price USD cost, from a price table embedded at build time.
package pricing

import (
	_ "embed"
	"encoding/json"
	"regexp"
	"strings"

	"github.com/aosplane-hq/aosplane-receipt/internal/activity"
)

// AsOf is the date the embedded price table was last checked.
const AsOf = "2026-12-06"

//go:embed prices.json
var pricesJSON []byte

// price is one model's rates in USD per million tokens.
//
// ponytail: long_context carries one multiplier for every rate, so the
// premiums that raise input and output by different factors are not modeled:
// Claude Sonnet 4.x above 200K prompt tokens (2x input, 1.5x output) and
// OpenAI above 272K input tokens (2x input and cache, 1.5x output). Those
// receipts read low; add an output multiplier when such prompts matter.
type price struct {
	Input          float64 `json:"input"`
	Output         float64 `json:"output"`
	CacheRead      float64 `json:"cache_read"`
	CacheWrite5m   float64 `json:"cache_write_5m"`
	CacheWrite1h   float64 `json:"cache_write_1h"`
	FastMultiplier float64 `json:"fast_multiplier"`
	LongContext    *struct {
		AbovePromptTokens int64   `json:"above_prompt_tokens"`
		Multiplier        float64 `json:"multiplier"`
	} `json:"long_context"`
}

var table = func() map[string]price {
	var t struct {
		Models map[string]price `json:"models"`
	}
	if err := json.Unmarshal(pricesJSON, &t); err != nil {
		panic("pricing: prices.json: " + err.Error())
	}
	return t.Models
}()

// Cost returns the list-price USD cost of one model response. ok is false
// when the model is unknown (cost 0).
func Cost(model string, u activity.Usage, fast bool) (usd float64, ok bool) {
	p, ok := table[Normalize(model)]
	if !ok {
		return 0, false
	}
	m := 1.0
	if fast && p.FastMultiplier > 0 {
		m = p.FastMultiplier
	}
	if lc := p.LongContext; lc != nil && u.Input+u.CacheRead+u.CacheWrite5m+u.CacheWrite1h > lc.AbovePromptTokens {
		m *= lc.Multiplier
	}
	usd = float64(u.Input)*p.Input + float64(u.Output)*p.Output + float64(u.CacheRead)*p.CacheRead +
		float64(u.CacheWrite5m)*p.CacheWrite5m + float64(u.CacheWrite1h)*p.CacheWrite1h
	return usd * m / 1e6, true
}

var (
	providerPrefixes = []string{"global.anthropic.", "us.anthropic.", "eu.anthropic.", "anthropic/", "anthropic.", "openai/"}
	// versionSuffix is a dated snapshot (Anthropic's -20250929, Vertex's
	// @20251101, OpenAI's -2025-08-07) or a Bedrock version (-v1:0). Bedrock
	// ids carry both, so it is stripped in a loop.
	versionSuffix = regexp.MustCompile(`(?:[-@][0-9]{8}|-[0-9]{4}-[0-9]{2}-[0-9]{2}|-v[0-9]+:[0-9]+)$`)
)

// Normalize maps a model name as logs spell it to a price-table id ("" if
// unknown). Only an exact match counts once the spelling is normalized: a
// near name (gpt-5-mini, gpt-5.5-pro) is a different price, and an unknown
// model beats a wrong one.
func Normalize(model string) string {
	m := strings.ToLower(strings.TrimSpace(model))
	if i := strings.LastIndexByte(m, '['); i >= 0 && strings.HasSuffix(m, "]") {
		m = m[:i] // context-window tag: claude-opus-5-5[1m]
	}
	for _, p := range providerPrefixes {
		if s, ok := strings.CutPrefix(m, p); ok {
			m = s
			break
		}
	}
	for s := versionSuffix.ReplaceAllString(m, ""); s != m; s = versionSuffix.ReplaceAllString(m, "") {
		m = s
	}
	if _, ok := table[m]; ok {
		return m
	}
	return ""
}

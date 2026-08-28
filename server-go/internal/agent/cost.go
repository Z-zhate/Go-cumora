// Cost accounting (server/src/agents/cost.ts parity): price lookup +
// usage conversion + effective cost. Seeded prices are treated as
// estimates (callers surface them as such); only values from the
// operator-supplied override table are flagged verified.
package agent

import (
	"encoding/json"
	"os"
	"sort"
	"strings"
)

// TokenUsage mirrors costs.ts TokenUsage (cache-aware breakdown).
type TokenUsage struct {
	InputTokens         int `json:"inputTokens"`
	CachedInputTokens   int `json:"cachedInputTokens"`
	CacheCreationTokens int `json:"cacheCreationTokens"`
	OutputTokens        int `json:"outputTokens"`
}

// ModelPrice mirrors cost.ts ModelPrice (per-M priced shards).
type ModelPrice struct {
	InPer1M         float64 `json:"inPer1M"`
	CachedInPer1M   float64 `json:"cachedInPer1M"`
	CacheWritePer1M float64 `json:"cacheWritePer1M"`
	OutPer1M        float64 `json:"outPer1M"`
	Verified        bool    `json:"verified"`
}

// PriceRef is the operator-supplied override shape (from env JSON).
type PriceRef struct {
	InPer1M         *float64 `json:"inPer1M"`
	CachedInPer1M   *float64 `json:"cachedInPer1M"`
	CacheWritePer1M *float64 `json:"cacheWritePer1M"`
	OutPer1M        *float64 `json:"outPer1M"`
}

var seedPrices = map[string]ModelPrice{
	"gpt-5.5":         {InPer1M: 2.5, CachedInPer1M: 0.25, CacheWritePer1M: 2.5, OutPer1M: 10},
	"gpt-5.4-mini":    {InPer1M: 0.25, CachedInPer1M: 0.025, CacheWritePer1M: 0.25, OutPer1M: 2},
	"claude-opus-4-1": {InPer1M: 15, CachedInPer1M: 1.5, CacheWritePer1M: 18.75, OutPer1M: 75},
	"claude-opus":     {InPer1M: 5, CachedInPer1M: 0.5, CacheWritePer1M: 6.25, OutPer1M: 25},
	"claude-sonnet":   {InPer1M: 3, CachedInPer1M: 0.3, CacheWritePer1M: 3.75, OutPer1M: 15},
	"claude-haiku":    {InPer1M: 1, CachedInPer1M: 0.1, CacheWritePer1M: 1.25, OutPer1M: 5},
}

var fallbackPrice = ModelPrice{InPer1M: 3, CachedInPer1M: 0.3, CacheWritePer1M: 3.75, OutPer1M: 15, Verified: false}

// envOverrides is the operator-supplied map (CUMORA_MODEL_PRICES_JSON).
// Parsed lazily from env.
var envOverrides *map[string]ModelPrice

func loadEnvOverrides() map[string]ModelPrice {
	if envOverrides != nil {
		m := *envOverrides
		if m != nil {
			return m
		}
		return map[string]ModelPrice{}
	}
	m := map[string]ModelPrice{}
	raw := os.Getenv("CUMORA_MODEL_PRICES_JSON")
	if raw != "" {
		var parsed map[string]PriceRef
		if err := json.Unmarshal([]byte(raw), &parsed); err == nil {
			for id, p := range parsed {
				m[id] = ModelPrice{
					InPer1M:         fOr(p.InPer1M, 0),
					CachedInPer1M:   fOr(p.CachedInPer1M, 0),
					CacheWritePer1M: fOr(p.CacheWritePer1M, 0),
					OutPer1M:        fOr(p.OutPer1M, 0),
					Verified:        true,
				}
			}
		}
	}
	envOverrides = &m
	return m
}

// PriceFor resolves the price for a model id: env override (exact) →
// seeded exact → seeded family substring → fallback (cost.ts parity).
func PriceFor(model string) ModelPrice {
	id := strings.ToLower(strings.TrimSpace(model))
	if id == "" {
		return fallbackPrice
	}
	matches := func(key string) bool {
		k := strings.ToLower(key)
		return id == k || strings.Contains(id, k) || strings.Contains(k, id)
	}
	ov := loadEnvOverrides()
	if p, ok := ov[id]; ok {
		return p
	}
	for key, price := range ov {
		if matches(key) {
			return price
		}
	}
	if p, ok := seedPrices[id]; ok {
		return p
	}
	for key, price := range seedPrices {
		if matches(key) {
			return price
		}
	}
	return fallbackPrice
}

// ModelPriceTable mirrors Node modelPriceTable and is used by observability.
func ModelPriceTable() []map[string]any {
	ov := loadEnvOverrides()
	keys := make([]string, 0, len(ov)+len(seedPrices))
	for k := range ov {
		keys = append(keys, k)
	}
	for k := range seedPrices {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]map[string]any, 0, len(keys))
	seen := map[string]bool{}
	for _, key := range keys {
		if seen[key] {
			continue
		}
		seen[key] = true
		p := seedPrices[key]
		if x, ok := ov[key]; ok {
			p = x
		}
		out = append(out, map[string]any{"model": key, "inPer1M": p.InPer1M, "cachedInPer1M": p.CachedInPer1M, "cacheWritePer1M": p.CacheWritePer1M, "outPer1M": p.OutPer1M, "estimated": !p.Verified})
	}
	return out
}

// EffectiveCostUsd computes the cache-aware USD for one model call;
// estimated is true unless the rate was operator-supplied.
func EffectiveCostUsd(model string, usage TokenUsage) (usd float64, estimated bool) {
	p := PriceFor(model)
	usd = (float64(usage.InputTokens)*p.InPer1M +
		float64(usage.CachedInputTokens)*p.CachedInPer1M +
		float64(usage.CacheCreationTokens)*p.CacheWritePer1M +
		float64(usage.OutputTokens)*p.OutPer1M) / 1_000_000
	return usd, !p.Verified
}

// ClearCostOverridesForTests resets the cached env overrides (cost.ts
// parity — the Go cache is global like the Node module cache).
func ClearCostOverridesForTests() {
	envOverrides = nil
}

func fOr(p *float64, fallback float64) float64 {
	if p != nil {
		return *p
	}
	return fallback
}

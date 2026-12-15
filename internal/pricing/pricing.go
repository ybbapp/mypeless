package pricing

import (
	"encoding/json"
	"math"
	"regexp"
	"slices"
	"strings"
)

type TokenUsage struct {
	Model              string `json:"model,omitempty"`
	Provider           string `json:"provider,omitempty"`
	InputTokens        int64  `json:"inputTokens,omitempty"`
	CacheReadTokens    int64  `json:"cacheReadTokens,omitempty"`
	CacheWriteTokens   int64  `json:"cacheWriteTokens,omitempty"`
	OutputTokens       int64  `json:"outputTokens,omitempty"`
	InputIncludesCache bool   `json:"inputIncludesCache,omitempty"`
}

type CostEstimate struct {
	Partial         bool    `json:"partial,omitempty"`
	InputUSD        float64 `json:"inputUsd,omitempty"`
	CacheReadUSD    float64 `json:"cacheReadUsd,omitempty"`
	CacheWriteUSD   float64 `json:"cacheWriteUsd,omitempty"`
	OutputUSD       float64 `json:"outputUsd,omitempty"`
	TotalUSD        float64 `json:"totalUsd,omitempty"`
	CacheSavingsUSD float64 `json:"cacheSavingsUsd,omitempty"`
	MatchedModel    string  `json:"matchedModel,omitempty"`
	PriceSource     string  `json:"priceSource,omitempty"`
	PricingMatched  bool    `json:"pricingMatched,omitempty"`
	LocalFree       bool    `json:"localFree,omitempty"`
}

type ModelPrice struct {
	Input      float64  `json:"input"`
	Output     float64  `json:"output"`
	CacheRead  *float64 `json:"cache_read,omitempty"`
	CacheWrite float64  `json:"cache_write,omitempty"`
	LocalFree  bool     `json:"-"`
}

func Estimate(usage TokenUsage, price ModelPrice) CostEstimate {
	if price.LocalFree {
		return CostEstimate{LocalFree: true, PricingMatched: true}
	}
	input := usage.InputTokens
	if usage.InputIncludesCache {
		input = max(0, input-usage.CacheReadTokens)
	}
	read, write := price.Input, price.CacheWrite
	if price.CacheRead != nil {
		read = max(0, *price.CacheRead)
	}
	if write <= 0 {
		write = price.Input
	}
	cost := CostEstimate{
		PricingMatched:  true,
		InputUSD:        float64(input) * price.Input / 1e6,
		CacheReadUSD:    float64(usage.CacheReadTokens) * read / 1e6,
		CacheWriteUSD:   float64(usage.CacheWriteTokens) * write / 1e6,
		OutputUSD:       float64(usage.OutputTokens) * price.Output / 1e6,
		CacheSavingsUSD: math.Max(0, float64(usage.CacheReadTokens)*(price.Input-read)/1e6),
	}
	cost.TotalUSD = cost.InputUSD + cost.CacheReadUSD + cost.CacheWriteUSD + cost.OutputUSD
	return cost
}

type entry struct {
	id, provider, model, base, normalized string
	price                                 ModelPrice
}

func parse(data []byte) ([]entry, error) {
	type model struct {
		Cost *ModelPrice `json:"cost"`
	}
	var sources map[string]struct {
		model
		Models map[string]model `json:"models"`
	}
	if err := json.Unmarshal(data, &sources); err != nil {
		return nil, err
	}
	var entries []entry
	add := func(provider, name string, price *ModelPrice) {
		if price == nil || name == "" || price.Input < 0 || price.Output < 0 {
			return
		}
		id := name
		if provider != "" {
			id = provider + "/" + name
		}
		base := basename(strings.ToLower(name))
		entries = append(entries, entry{id, strings.ToLower(provider), strings.ToLower(name), base, normalize(base), *price})
	}
	for key, source := range sources {
		add("", key, source.Cost)
		for name, item := range source.Models {
			add(key, name, item.Cost)
		}
	}
	slices.SortFunc(entries, func(left, right entry) int { return strings.Compare(left.id, right.id) })
	return entries, nil
}

var suffix = regexp.MustCompile(`(?:[-:@](?:20\d\d-?\d\d(?:-?\d\d)?|latest|preview|exp|beta|turbo|001|nitro|floor))+$`)
var separators = strings.NewReplacer(".", "-", " ", "-", "_", "-")

func basename(name string) string { return name[strings.LastIndexByte(name, '/')+1:] }
func normalize(name string) string {
	name = separators.Replace(suffix.ReplaceAllString(name, ""))
	for _, family := range []string{"sonnet-", "opus-", "haiku-"} {
		if strings.HasPrefix(name, family) {
			return "claude-" + name
		}
	}
	return name
}

func providerHintFor(hint, base string) string {
	switch hint {
	case "claude":
		return "anthropic"
	case "gemini":
		return "google"
	case "qwen", "dashscope":
		return "alibaba"
	case "openrouter.ai":
		return "openrouter"
	case "", "custom", "openai-compatible":
		for _, pair := range [][2]string{{"gpt-", "openai"}, {"claude-", "anthropic"}, {"gemini-", "google"}, {"deepseek-", "deepseek"}, {"qwen", "alibaba"}} {
			if strings.HasPrefix(base, pair[0]) {
				return pair[1]
			}
		}
	}
	return hint
}

func (status CatalogStatus) Lookup(providerHint, modelID string) (ModelPrice, string, bool) {
	hint, name := strings.ToLower(strings.TrimSpace(providerHint)), strings.ToLower(strings.TrimSpace(modelID))
	if hint == "omlx" || hint == "ollama" || strings.HasPrefix(name, "ollama/") || strings.HasPrefix(name, "omlx/") {
		return ModelPrice{LocalFree: true}, modelID, true
	}
	if strings.HasPrefix(name, "openrouter/") {
		hint = "openrouter"
		name = strings.TrimPrefix(name, "openrouter/")
	}
	if strings.HasSuffix(name, ":free") && hint == "openrouter" {
		return ModelPrice{}, name, true
	}
	base := basename(name)
	hint = providerHintFor(hint, base)
	if len(status.entries) == 0 && (status.SourceURL == "" || status.SourceURL == DefaultSourceURL) {
		status.entries = fallbackEntries
	}
	if base == "" {
		return ModelPrice{}, "", false
	}
	local := strings.Contains(base, "-mlx") || strings.Contains(base, "-4bit") || strings.Contains(base, "-8bit") || strings.Contains(base, "gguf")
	normalized := normalize(base)
	best := 0
	var match entry
	for _, item := range status.entries {
		score := 0
		switch {
		case strings.EqualFold(item.id, hint+"/"+name):
			score = 60000
		case strings.EqualFold(item.id, name):
			score = 55000
		case item.model == name:
			score = 50000
		case item.base == base:
			score = 40000
		case local:
			continue
		case normalized == item.normalized:
			score = 30000
		}
		if score == 0 {
			continue
		}
		if hint != "" && item.provider == hint {
			// Prefer the selected provider even when its model has a dated suffix.
			score += 28000
		}
		if score > best {
			best, match = score, item
		}
	}
	if best == 0 && local {
		return ModelPrice{LocalFree: true}, modelID, true
	}
	return match.price, match.id, best > 0
}

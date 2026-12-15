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

var suffix = regexp.MustCompile(`(?:[-:](?:20\d\d-?\d\d(?:-?\d\d)?|latest|preview|exp|beta))+$`)
var digits = regexp.MustCompile(`\d+`)
var separators = strings.NewReplacer(".", "-", " ", "-")

func basename(name string) string { return name[strings.LastIndexByte(name, '/')+1:] }
func normalize(name string) string {
	return separators.Replace(suffix.ReplaceAllString(name, ""))
}

func similarity(query, candidate string) int {
	if query == "" || candidate == "" || !slices.Equal(digits.FindAllString(query, -1), digits.FindAllString(candidate, -1)) {
		return 0
	}
	if strings.Contains("-"+query+"-", "-"+candidate+"-") || strings.Contains("-"+candidate+"-", "-"+query+"-") {
		return 2000 + min(len(query), len(candidate))
	}
	parts := strings.Split(query, "-")
	other := strings.Split(candidate, "-")
	slices.Sort(parts)
	slices.Sort(other)
	parts, other = slices.Compact(parts), slices.Compact(other)
	common := 0
	word := false
	for _, part := range parts {
		if slices.Contains(other, part) {
			common++
			if part != "" && digits.ReplaceAllString(part, "") != "" {
				word = true
			}
		}
	}
	if word && 3*common >= len(parts)+len(other) {
		return 1000 * common / (len(parts) + len(other) - common)
	}
	return 0
}

func (status CatalogStatus) Lookup(providerHint, modelID string) (ModelPrice, string, bool) {
	hint, name := strings.ToLower(strings.TrimSpace(providerHint)), strings.ToLower(strings.TrimSpace(modelID))
	if hint == "omlx" || hint == "ollama" {
		return ModelPrice{LocalFree: true}, modelID, true
	}
	base := basename(name)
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
		case best < 30000:
			score = similarity(normalized, item.normalized)
		}
		if score == 0 {
			continue
		}
		if hint != "" && item.provider == hint {
			score += 100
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

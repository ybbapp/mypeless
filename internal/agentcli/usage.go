package agentcli

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strings"

	"github.com/ybbapp/mypeless/internal/pricing"
)

func (runner *Runner) PricingStatus(ctx context.Context, source string) (pricing.CatalogStatus, error) {
	return runner.catalog.EnsureLoaded(ctx, source)
}

func (runner *Runner) RefreshPricing(ctx context.Context, source string) (pricing.CatalogStatus, error) {
	return runner.catalog.Refresh(ctx, source)
}

type object = map[string]any

func child(parent object, key string) object { value, _ := parent[key].(object); return value }

func text(parent object, keys ...string) string {
	for _, key := range keys {
		if value, ok := parent[key].(string); ok && value != "" {
			return value
		}
	}
	return ""
}

func number(parent object, keys ...string) int64 {
	for _, key := range keys {
		if value, ok := parent[key].(float64); ok {
			return max(0, int64(value))
		}
	}
	return 0
}

func progress(event object) string {
	if value := text(event, "result", "text", "message", "content", "tool_name", "status"); value != "" {
		return value
	}
	for _, key := range []string{"item", "message", "delta", "tool_call"} {
		part := child(event, key)
		if value := text(part, "text", "name", "tool", "content"); value != "" {
			return value
		}
		blocks, _ := part["content"].([]any)
		for _, block := range blocks {
			item, _ := block.(object)
			if value := text(item, "text", "name"); value != "" {
				return value
			}
		}
	}
	return ""
}

func tokens(provider, model string, data object) pricing.TokenUsage {
	read := number(data, "cached_input_tokens", "cache_read_input_tokens", "cacheReadInputTokens", "cachedContentTokenCount", "cached")
	for _, key := range []string{"prompt_tokens_details", "input_tokens_details"} {
		read = max(read, number(child(data, key), "cached_tokens"))
	}
	includes := provider != "anthropic" && data["cache_read_input_tokens"] == nil && data["cacheReadInputTokens"] == nil && data["cache_creation_input_tokens"] == nil
	return pricing.TokenUsage{
		Provider: provider, Model: model, InputIncludesCache: includes,
		InputTokens:      number(data, "input_tokens", "prompt_tokens", "inputTokens", "promptTokenCount", "input"),
		CacheReadTokens:  read,
		CacheWriteTokens: number(data, "cache_creation_input_tokens", "cacheCreationInputTokens"),
		OutputTokens:     number(data, "output_tokens", "completion_tokens", "outputTokens", "candidatesTokenCount", "output"),
	}
}

func hasTokens(usage pricing.TokenUsage) bool {
	return usage.InputTokens > 0 || usage.OutputTokens > 0 || usage.CacheReadTokens > 0 || usage.CacheWriteTokens > 0
}

func addUsage(total *pricing.TokenUsage, delta pricing.TokenUsage) {
	total.InputTokens += delta.InputTokens
	total.CacheReadTokens += delta.CacheReadTokens
	total.CacheWriteTokens += delta.CacheWriteTokens
	total.OutputTokens += delta.OutputTokens
	total.InputIncludesCache = delta.InputIncludesCache
	total.Provider = delta.Provider
}

type usageEvent struct {
	display  string
	model    string
	details  []pricing.TokenUsage
	reported float64
	summary  bool
}

func parseEvent(provider, line string) usageEvent {
	raw := strings.TrimSpace(line)
	if !strings.HasPrefix(raw, "{") {
		if strings.HasPrefix(raw, "[") && json.Valid([]byte(raw)) {
			return usageEvent{}
		}
		return usageEvent{display: line}
	}
	var event object
	if json.Unmarshal([]byte(raw), &event) != nil {
		return usageEvent{}
	}
	parsed := usageEvent{display: progress(event), summary: event["type"] == "result"}
	parsed.reported, _ = event["total_cost_usd"].(float64)
	for _, part := range []object{event, child(event, "session"), child(event, "message"), child(event, "payload"), child(event, "usage")} {
		if parsed.model = text(part, "model", "model_id"); parsed.model != "" {
			break
		}
	}
	if parsed.model == "" && event["type"] == "model" {
		parsed.model = text(event, "id", "name")
	}
	models := child(event, "modelUsage")
	for _, name := range slices.Sorted(maps.Keys(models)) {
		detail := tokens("anthropic", name, child(models, name))
		if hasTokens(detail) {
			parsed.details = append(parsed.details, detail)
		} else if len(models) == 1 {
			parsed.model = name
		}
	}
	if len(parsed.details) > 0 {
		return parsed
	}
	data := child(event, "usage")
	if data == nil {
		data = child(event, "usageMetadata")
	}
	if data == nil {
		data = child(event, "stats")
	}
	if data == nil {
		data = child(child(event, "message"), "usage")
	}
	switch provider {
	case "codex":
		provider = "openai"
	case "claude":
		provider = "anthropic"
	case "agy", "gemini":
		provider = "google"
	}
	if hint := text(event, "provider"); hint != "" {
		provider = hint
	}
	delta := tokens(provider, parsed.model, data)
	if hasTokens(delta) {
		parsed.details = []pricing.TokenUsage{delta}
	}
	return parsed
}

func parseOutputLine(provider, line string) (string, *pricing.TokenUsage, float64) {
	event := parseEvent(provider, line)
	if len(event.details) == 0 && event.model == "" {
		return event.display, nil, event.reported
	}
	total := pricing.TokenUsage{Model: event.model}
	var names []string
	for _, detail := range event.details {
		addUsage(&total, detail)
		names = append(names, detail.Model)
	}
	if len(names) > 0 {
		total.Model = strings.Join(names, ", ")
	}
	return event.display, &total, event.reported
}

type usageTracker struct {
	local           bool
	provider, model string
	reported        float64
	byModel         map[string]pricing.TokenUsage
}

func localTarget(provider, extra string) bool {
	if provider == "omlx" || provider == "ollama" {
		return true
	}
	args := SplitArgs(extra)
	for index, arg := range args {
		key, value, inline := strings.Cut(arg, "=")
		if key == "--oss" && (!inline || value == "true") {
			return true
		}
		if !inline && index+1 < len(args) {
			value = args[index+1]
		}
		if key == "--provider" && (value == "ollama" || value == "omlx") {
			return true
		}
		if key == "-m" || key == "--model" {
			if strings.HasPrefix(value, "ollama/") || strings.HasPrefix(value, "omlx/") {
				return true
			}
		}
	}
	return false
}

func newUsageTracker(provider, extra string) *usageTracker {
	tracker := &usageTracker{provider: provider, byModel: make(map[string]pricing.TokenUsage)}
	tracker.local = localTarget(provider, extra)
	args := SplitArgs(extra)
	for index, arg := range args {
		key, value, inline := strings.Cut(arg, "=")
		if key == "-m" || key == "--model" {
			if inline {
				tracker.model = value
			} else if index+1 < len(args) {
				tracker.model = args[index+1]
			}
		}
	}
	return tracker
}

func (tracker *usageTracker) consume(line string) string {
	event := parseEvent(tracker.provider, line)
	if event.model != "" {
		tracker.model = event.model
	}
	if event.reported > 0 {
		tracker.reported = event.reported
	}
	if event.summary && len(event.details) > 0 {
		clear(tracker.byModel)
	}
	for _, detail := range event.details {
		if detail.Model == "" {
			detail.Model = tracker.model
		}
		total := tracker.byModel[detail.Model]
		total.Model = detail.Model
		addUsage(&total, detail)
		tracker.byModel[detail.Model] = total
	}
	return event.display
}

func (tracker *usageTracker) estimate(ctx context.Context, catalog *pricing.Catalog, source string) (*pricing.TokenUsage, *pricing.CostEstimate) {
	var usage *pricing.TokenUsage
	if len(tracker.byModel) > 0 {
		var status pricing.CatalogStatus
		if !tracker.local {
			status, _ = catalog.EnsureLoaded(ctx, source)
		}
		names := slices.Sorted(maps.Keys(tracker.byModel))
		usage = &pricing.TokenUsage{Model: strings.Join(names, ", ")}
		total := pricing.CostEstimate{PricingMatched: true, LocalFree: true, PriceSource: status.SourceURL}
		var matches []string
		for _, name := range names {
			detail := tracker.byModel[name]
			addUsage(usage, detail)
			price, id, ok := status.Lookup(detail.Provider, name)
			if tracker.local {
				price, id, ok = pricing.ModelPrice{LocalFree: true}, name, true
			}
			if !ok {
				total.PricingMatched = false
				continue
			}
			matches = append(matches, id)
			cost := pricing.Estimate(detail, price)
			total.LocalFree = total.LocalFree && cost.LocalFree
			total.InputUSD += cost.InputUSD
			total.OutputUSD += cost.OutputUSD
			total.CacheReadUSD += cost.CacheReadUSD
			total.CacheWriteUSD += cost.CacheWriteUSD
			total.TotalUSD += cost.TotalUSD
			total.CacheSavingsUSD += cost.CacheSavingsUSD
		}
		if total.PricingMatched {
			total.MatchedModel = strings.Join(matches, ", ")
			return usage, &total
		}
	}
	if tracker.reported > 0 {
		return usage, &pricing.CostEstimate{TotalUSD: tracker.reported, PriceSource: "cli_reported"}
	}
	return usage, nil
}

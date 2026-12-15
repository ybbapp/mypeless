package pricing

import "github.com/ybbapp/mypeless/internal/domain"

func ApplyUsage(event *domain.UsageEvent, usage TokenUsage, cost CostEstimate) {
	event.InputTokens = usage.InputTokens
	if !usage.InputIncludesCache {
		event.InputTokens += usage.CacheReadTokens + usage.CacheWriteTokens
	}
	event.CacheReadTokens = usage.CacheReadTokens
	event.CacheWriteTokens = usage.CacheWriteTokens
	event.OutputTokens = usage.OutputTokens
	if event.TokensPerSec == 0 {
		event.TokensPerSec = domain.TokenRate(usage.OutputTokens, event.DurationMS)
	}
	event.LocalFree = cost.LocalFree
	event.PricingMatched = cost.PricingMatched
	event.MatchedPriceID = cost.MatchedModel
	event.CostUSD = cost.TotalUSD
	event.CacheSavingsUSD = cost.CacheSavingsUSD
}

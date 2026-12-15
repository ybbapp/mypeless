package domain

import "time"

type UsageFeature string

const (
	UsageFeatureLivePolish  UsageFeature = "live_polish"
	UsageFeaturePolish      UsageFeature = "polish"
	UsageFeatureTranslate   UsageFeature = "translate"
	UsageFeatureMaintenance UsageFeature = "maintenance"
	UsageFeatureVocabulary  UsageFeature = "vocabulary"
	UsageFeatureConnection  UsageFeature = "connection"
)

type UsageEvent struct {
	ID               int64        `json:"id"`
	CreatedAt        time.Time    `json:"createdAt"`
	Feature          UsageFeature `json:"feature"`
	Trigger          string       `json:"trigger,omitempty"`
	Provider         string       `json:"provider,omitempty"`
	Model            string       `json:"model,omitempty"`
	MatchedPriceID   string       `json:"matchedPriceId,omitempty"`
	InputTokens      int64        `json:"inputTokens,omitempty"`
	CacheReadTokens  int64        `json:"cacheReadTokens,omitempty"`
	CacheWriteTokens int64        `json:"cacheWriteTokens,omitempty"`
	OutputTokens     int64        `json:"outputTokens,omitempty"`
	DurationMS       int64        `json:"durationMs,omitempty"`
	TTFTMS           int64        `json:"ttftMs,omitempty"`
	TokensPerSec     float64      `json:"tokensPerSec,omitempty"`
	CostUSD          float64      `json:"costUsd,omitempty"`
	CacheSavingsUSD  float64      `json:"cacheSavingsUsd,omitempty"`
	LocalFree        bool         `json:"localFree,omitempty"`
	PricingMatched   bool         `json:"pricingMatched,omitempty"`
	HistoryID        int64        `json:"historyId,omitempty"`
}

// Unpriced also covers partially priced runs. Older CLI totals have no matched model.
func (event UsageEvent) Unpriced() bool {
	return !event.LocalFree && !event.PricingMatched && (event.CostUSD == 0 || event.MatchedPriceID != "")
}

type FeatureUsageSummary struct {
	LocalFree        bool         `json:"localFree"`
	Unpriced         bool         `json:"unpriced"`
	Feature          UsageFeature `json:"feature"`
	Calls            int          `json:"calls"`
	InputTokens      int64        `json:"inputTokens"`
	CacheReadTokens  int64        `json:"cacheReadTokens"`
	CacheWriteTokens int64        `json:"cacheWriteTokens"`
	OutputTokens     int64        `json:"outputTokens"`
	CostUSD          float64      `json:"costUsd"`
	CacheSavingsUSD  float64      `json:"cacheSavingsUsd"`
	AvgTokensPerSec  float64      `json:"avgTokensPerSec"`
	AvgDurationMS    int64        `json:"avgDurationMs"`
}

type DailyUsageBucket struct {
	CloudCacheTokens int64   `json:"cloudCacheTokens"`
	Date             string  `json:"date"`
	Calls            int     `json:"calls"`
	TotalTokens      int64   `json:"totalTokens"`
	LocalFreeTokens  int64   `json:"localFreeTokens"`
	CloudTokens      int64   `json:"cloudTokens"`
	CloudCostUSD     float64 `json:"cloudCostUsd"`
	CacheSavingsUSD  float64 `json:"cacheSavingsUsd"`
	LocalSavedUSD    float64 `json:"localSavedUsd"`
	AvgTokensPerSec  float64 `json:"avgTokensPerSec"`
}

type UsageSummary struct {
	CloudCacheTokens   int64                 `json:"cloudCacheTokens"`
	LocalCalls         int                   `json:"localCalls"`
	UnpricedCalls      int                   `json:"unpricedCalls"`
	TodayCostUSD       float64               `json:"todayCostUsd"`
	TodayCloudCostUSD  float64               `json:"todayCloudCostUsd"`
	TodaySavingsUSD    float64               `json:"todaySavingsUsd"`
	TodayTokens        int64                 `json:"todayTokens"`
	WeekCostUSD        float64               `json:"weekCostUsd"`
	MonthCostUSD       float64               `json:"monthCostUsd"`
	TotalCalls30d      int                   `json:"totalCalls30d"`
	ActiveDays7d       int                   `json:"activeDays7d"`
	TotalTokens        int64                 `json:"totalTokens"`
	TotalInputTokens   int64                 `json:"totalInputTokens"`
	TotalCacheRead     int64                 `json:"totalCacheRead"`
	TotalOutputTokens  int64                 `json:"totalOutputTokens"`
	AvgTokensPerSec    float64               `json:"avgTokensPerSec"`
	AvgDurationMS      int64                 `json:"avgDurationMs"`
	AvgTTFTMS          int64                 `json:"avgTtftMs"`
	CacheHitRatio      float64               `json:"cacheHitRatio"`
	LocalFreeTokens    int64                 `json:"localFreeTokens"`
	LocalFreeSavedUSD  float64               `json:"localFreeSavedUsd"`
	CacheSavings30dUSD float64               `json:"cacheSavings30dUsd"`
	TotalSavedUSD      float64               `json:"totalSavedUsd"`
	Daily              []DailyUsageBucket    `json:"daily,omitempty"`
	ByFeature          []FeatureUsageSummary `json:"byFeature,omitempty"`
	Recent             []UsageEvent          `json:"recent,omitempty"`
}

type CostSafetyConfig struct {
	DailyBudgetEnabled bool    `json:"dailyBudgetEnabled,omitempty"`
	DailyBudgetUSD     float64 `json:"dailyBudgetUsd,omitempty"`
}

func (config CostSafetyConfig) Budget() float64 {
	if config.DailyBudgetUSD > 0 {
		return config.DailyBudgetUSD
	}
	return 1
}

func TokenRate(output, durationMS int64) float64 {
	if durationMS <= 0 || output <= 0 {
		return 0
	}
	return float64(output) * 1000 / float64(durationMS)
}

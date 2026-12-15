package storage

import (
	"context"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
)

var usageSchema = []string{`
CREATE TABLE IF NOT EXISTS usage_events (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    created_at INTEGER NOT NULL,
    feature TEXT NOT NULL,
    trigger_kind TEXT NOT NULL DEFAULT '',
    provider TEXT NOT NULL DEFAULT '',
    model TEXT NOT NULL DEFAULT '',
    matched_price_id TEXT NOT NULL DEFAULT '',
    input_tokens INTEGER NOT NULL DEFAULT 0,
    cache_read_tokens INTEGER NOT NULL DEFAULT 0,
    cache_write_tokens INTEGER NOT NULL DEFAULT 0,
    output_tokens INTEGER NOT NULL DEFAULT 0,
    duration_ms INTEGER NOT NULL DEFAULT 0,
    ttft_ms INTEGER NOT NULL DEFAULT 0,
    tokens_per_sec REAL NOT NULL DEFAULT 0,
    cost_usd REAL NOT NULL DEFAULT 0,
    cache_savings_usd REAL NOT NULL DEFAULT 0,
    local_free INTEGER NOT NULL DEFAULT 0,
    pricing_matched INTEGER NOT NULL DEFAULT 0,
    history_id INTEGER NOT NULL DEFAULT 0
)`,
	`CREATE INDEX IF NOT EXISTS idx_usage_events_created ON usage_events(created_at DESC)`,
	`CREATE INDEX IF NOT EXISTS idx_usage_events_history ON usage_events(history_id)`,
}

const usageColumns = `created_at,feature,trigger_kind,provider,model,matched_price_id,
input_tokens,cache_read_tokens,cache_write_tokens,output_tokens,duration_ms,ttft_ms,
tokens_per_sec,cost_usd,cache_savings_usd,local_free,pricing_matched,history_id`

func (store *SQLiteStore) RecordUsage(ctx context.Context, event domain.UsageEvent) (int64, error) {
	if event.CreatedAt.IsZero() {
		event.CreatedAt = time.Now()
	}
	if event.LocalFree {
		event.CostUSD = 0
		event.CacheSavingsUSD = 0
	}
	if event.TokensPerSec == 0 {
		event.TokensPerSec = domain.TokenRate(event.OutputTokens, event.DurationMS)
	}
	result, err := store.db.ExecContext(ctx, `INSERT INTO usage_events (`+usageColumns+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		event.CreatedAt.UnixNano(), event.Feature, event.Trigger, event.Provider, event.Model, event.MatchedPriceID,
		event.InputTokens, event.CacheReadTokens, event.CacheWriteTokens, event.OutputTokens, event.DurationMS, event.TTFTMS,
		event.TokensPerSec, event.CostUSD, event.CacheSavingsUSD, event.LocalFree, event.PricingMatched, event.HistoryID)
	if err != nil {
		return 0, err
	}
	return result.LastInsertId()
}

func (store *SQLiteStore) ClearUsage(ctx context.Context) error {
	_, err := store.db.ExecContext(ctx, `DELETE FROM usage_events`)
	return err
}

func midnight(now time.Time) time.Time {
	return time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
}

func (store *SQLiteStore) TodayCloudCostUSD(ctx context.Context, now time.Time) (float64, error) {
	var cost float64
	err := store.db.QueryRowContext(ctx, `SELECT COALESCE(SUM(cost_usd),0) FROM usage_events WHERE local_free=0 AND created_at BETWEEN ? AND ?`, midnight(now).UnixNano(), now.UnixNano()).Scan(&cost)
	return cost, err
}

type usageMeans struct {
	speed                                     float64
	duration, ttft, speeds, durations, firsts int64
}

func (means *usageMeans) add(event domain.UsageEvent) {
	if event.TokensPerSec > 0 {
		means.speed += event.TokensPerSec
		means.speeds++
	}
	if event.DurationMS > 0 {
		means.duration += event.DurationMS
		means.durations++
	}
	if event.TTFTMS > 0 {
		means.ttft += event.TTFTMS
		means.firsts++
	}
}
func (means usageMeans) rate() float64  { return means.speed / float64(max(1, means.speeds)) }
func (means usageMeans) latency() int64 { return means.duration / max(1, means.durations) }

func (store *SQLiteStore) UsageSummary(ctx context.Context, now time.Time, recentLimit int) (domain.UsageSummary, error) {
	var summary domain.UsageSummary
	today := midnight(now)
	days := map[string]*domain.DailyUsageBucket{}
	summary.Daily = make([]domain.DailyUsageBucket, 7)
	for index := range summary.Daily {
		bucket := &summary.Daily[index]
		bucket.Date = today.AddDate(0, 0, index-6).Format(time.DateOnly)
		days[bucket.Date] = bucket
	}
	rows, err := store.db.QueryContext(ctx, `SELECT id,`+usageColumns+` FROM usage_events WHERE created_at BETWEEN ? AND ? ORDER BY created_at DESC,id DESC`, today.AddDate(0, 0, -29).UnixNano(), now.UnixNano())
	if err != nil {
		return summary, err
	}
	defer rows.Close()
	var overall usageMeans
	dayMeans := map[string]*usageMeans{}
	type group struct {
		domain.FeatureUsageSummary
		usageMeans
	}
	groups := map[domain.UsageFeature]*group{}
	var order []domain.UsageFeature
	for rows.Next() {
		var event domain.UsageEvent
		var stamp int64
		if err := rows.Scan(&event.ID, &stamp, &event.Feature, &event.Trigger, &event.Provider, &event.Model, &event.MatchedPriceID,
			&event.InputTokens, &event.CacheReadTokens, &event.CacheWriteTokens, &event.OutputTokens, &event.DurationMS, &event.TTFTMS,
			&event.TokensPerSec, &event.CostUSD, &event.CacheSavingsUSD, &event.LocalFree, &event.PricingMatched, &event.HistoryID); err != nil {
			return summary, err
		}
		event.CreatedAt = time.Unix(0, stamp).In(now.Location())
		if len(summary.Recent) < recentLimit {
			summary.Recent = append(summary.Recent, event)
		}
		overall.add(event)
		tokens := event.InputTokens + event.OutputTokens
		summary.TotalCalls30d++
		summary.TotalTokens += tokens
		summary.MonthCostUSD += event.CostUSD
		summary.TotalInputTokens += event.InputTokens
		summary.TotalOutputTokens += event.OutputTokens
		summary.TotalCacheRead += event.CacheReadTokens
		summary.CacheSavings30dUSD += event.CacheSavingsUSD
		unpriced := !event.LocalFree && !event.PricingMatched && event.CostUSD == 0
		if unpriced {
			summary.UnpricedCalls++
		}
		var saved float64
		if event.LocalFree {
			saved = (float64(event.InputTokens)*0.5 + float64(event.OutputTokens)*1.5) / 1e6
			summary.LocalFreeTokens += tokens
			summary.LocalFreeSavedUSD += saved
			summary.LocalCalls++
		} else {
			summary.CloudCacheTokens += event.CacheReadTokens
		}
		feature := groups[event.Feature]
		if feature == nil {
			feature = &group{}
			feature.Feature = event.Feature
			feature.LocalFree = true
			groups[event.Feature] = feature
			order = append(order, event.Feature)
		}
		feature.add(event)
		feature.Calls++
		feature.LocalFree = feature.LocalFree && event.LocalFree
		feature.Unpriced = feature.Unpriced || unpriced
		feature.InputTokens += event.InputTokens
		feature.OutputTokens += event.OutputTokens
		feature.CacheReadTokens += event.CacheReadTokens
		feature.CacheWriteTokens += event.CacheWriteTokens
		feature.CostUSD += event.CostUSD
		feature.CacheSavingsUSD += event.CacheSavingsUSD
		date := event.CreatedAt.Format(time.DateOnly)
		if bucket := days[date]; bucket != nil {
			if bucket.Calls == 0 {
				summary.ActiveDays7d++
				dayMeans[date] = &usageMeans{}
			}
			dayMeans[date].add(event)
			bucket.AvgTokensPerSec = dayMeans[date].rate()
			bucket.Calls++
			bucket.TotalTokens += tokens
			bucket.CloudCostUSD += event.CostUSD
			bucket.CacheSavingsUSD += event.CacheSavingsUSD
			bucket.LocalSavedUSD += saved
			if event.LocalFree {
				bucket.LocalFreeTokens += tokens
			} else {
				bucket.CloudTokens += tokens
				bucket.CloudCacheTokens += event.CacheReadTokens
			}
			summary.WeekCostUSD += event.CostUSD
		}
	}
	for _, key := range order {
		feature := groups[key]
		feature.AvgTokensPerSec = feature.rate()
		feature.AvgDurationMS = feature.latency()
		summary.ByFeature = append(summary.ByFeature, feature.FeatureUsageSummary)
	}
	last := summary.Daily[6]
	summary.TodayTokens = last.TotalTokens
	summary.TodayCloudCostUSD = last.CloudCostUSD
	summary.TodayCostUSD = last.CloudCostUSD
	summary.TodaySavingsUSD = last.CacheSavingsUSD + last.LocalSavedUSD
	summary.TotalSavedUSD = summary.LocalFreeSavedUSD + summary.CacheSavings30dUSD
	summary.AvgDurationMS = overall.latency()
	summary.AvgTokensPerSec = overall.rate()
	summary.AvgTTFTMS = overall.ttft / max(1, overall.firsts)
	summary.CacheHitRatio = min(1, float64(summary.TotalCacheRead)/float64(max(1, summary.TotalInputTokens)))
	return summary, rows.Err()
}

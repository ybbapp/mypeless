package storage

import (
	"testing"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
)

func TestUsageLedger(t *testing.T) {
	ctx := t.Context()
	store, err := NewSQLiteStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	now := time.Date(2026, 12, 15, 0, 10, 0, 0, time.FixedZone("east", 8*3600))
	entry, err := store.CreateHistory(ctx, domain.HistoryEntry{RawText: "hello"})
	if err != nil {
		t.Fatal(err)
	}
	for index, days := range []int{0, 0, 6, 7, 29, 30} {
		event := domain.UsageEvent{CreatedAt: midnight(now).AddDate(0, 0, -days), Feature: domain.UsageFeaturePolish, Model: "model", InputTokens: 100, CacheReadTokens: 25, OutputTokens: 20, DurationMS: 500, CostUSD: 0.25, CacheSavingsUSD: 0.125, TTFTMS: 50}
		if index == 0 {
			event.LocalFree = true
			event.Feature = domain.UsageFeatureLivePolish
			event.DurationMS = 1000
			event.TTFTMS = 0
		}
		if days == 0 {
			event.HistoryID = entry.ID
		}
		if id, err := store.RecordUsage(ctx, event); err != nil || id == 0 {
			t.Fatal(id, err)
		}
	}
	summary, err := store.UsageSummary(ctx, now, 2)
	if err != nil || summary.TodayCloudCostUSD != 0.25 || summary.WeekCostUSD != 0.5 || summary.MonthCostUSD != 1 || summary.TotalSavedUSD != 0.50008 {
		t.Fatal(summary, err)
	}
	if summary.TotalCalls30d != 5 || summary.ActiveDays7d != 2 || summary.TotalTokens != 600 || summary.LocalFreeTokens != 120 || summary.CacheHitRatio != 0.25 {
		t.Fatal(summary)
	}
	if summary.AvgDurationMS != 600 || summary.AvgTokensPerSec != 36 || summary.AvgTTFTMS != 50 {
		t.Fatal(summary)
	}
	if len(summary.Daily) != 7 || summary.Daily[0].Date != "2026-12-09" || summary.Daily[1].Calls != 0 || summary.Daily[6].Calls != 2 {
		t.Fatal(summary.Daily)
	}
	if len(summary.ByFeature) != 2 || summary.ByFeature[0].Calls != 4 || len(summary.Recent) != 2 {
		t.Fatal(summary.ByFeature, summary.Recent)
	}
	if cost, err := store.TodayCloudCostUSD(ctx, now); err != nil || cost != 0.25 {
		t.Fatal(cost, err)
	}
	page, err := store.SearchHistory(ctx, domain.HistoryQuery{})
	if err != nil {
		t.Fatal(err)
	}
	row := page.Entries[0]
	if row.LLMModel != "model" || row.LLMInputTokens != 200 || row.LLMCacheReadTokens != 50 || row.LLMOutputTokens != 40 || row.LLMCostUSD != 0.25 || row.LLMLocalFree || row.LLMDurationMS != 1500 || row.LLMTokensPerSec != 30 {
		t.Fatal(row)
	}
	if err := store.ClearUsage(ctx); err != nil {
		t.Fatal(err)
	}
	if summary, err := store.UsageSummary(ctx, now, 20); err != nil || summary.TotalCalls30d != 0 || len(summary.Daily) != 7 {
		t.Fatal(summary, err)
	}
}

package pipeline

import (
	"context"
	"log"
	"net"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/ybbapp/mypeless/internal/codexrpc"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/pricing"
)

type UsageStore interface {
	RecordUsage(context.Context, domain.UsageEvent) (int64, error)
	TodayCloudCostUSD(context.Context, time.Time) (float64, error)
}

type usageBatch struct {
	mu           sync.Mutex
	events       []*pendingUsage
	finished     bool
	historyID    int64
	harnessTurns []string
}

type pendingUsage struct {
	event  domain.UsageEvent
	tokens pricing.TokenUsage
}

func localLLM(config domain.LLMConfig) bool {
	switch strings.ToLower(strings.TrimSpace(config.Provider)) {
	case "omlx", "ollama":
		return true
	}
	endpoint, err := url.Parse(strings.TrimSpace(config.BaseURL))
	if err != nil {
		return false
	}
	host := endpoint.Hostname()
	return strings.EqualFold(host, "localhost") || net.ParseIP(host).IsLoopback()
}

func (c *Controller) liveBudgetReached(ctx context.Context, rec *recordingSession) bool {
	safety := rec.settings.CostSafety
	if !safety.DailyBudgetEnabled || localLLM(rec.settings.LLM) || c.deps.Usage == nil {
		return false
	}
	now := c.now().Local()
	cost, err := c.deps.Usage.TodayCloudCostUSD(ctx, now)
	if err != nil {
		return true
	}
	rec.usage.mu.Lock()
	defer rec.usage.mu.Unlock()
	for _, pending := range rec.usage.events {
		if pending.event.CreatedAt.Local().Format(time.DateOnly) == now.Format(time.DateOnly) {
			cost += pending.event.CostUSD
		}
	}
	return cost >= safety.Budget()
}

func (c *Controller) observeUsage(ctx context.Context, rec *recordingSession, feature domain.UsageFeature) context.Context {
	if store, ok := c.deps.Store.(domain.HarnessHistoryStore); ok && feature != domain.UsageFeatureConnection {
		ctx = codexrpc.WithHistory(ctx, store, rec.target.AppName, feature, func(turnID string) {
			batch := &rec.usage
			batch.mu.Lock()
			id := batch.historyID
			if !batch.finished {
				batch.harnessTurns = append(batch.harnessTurns, turnID)
			}
			batch.mu.Unlock()
			if id > 0 {
				linkHarnessTurns(store, []string{turnID}, id)
			}
		})
	}
	return domain.WithLLMUsageObserver(ctx, func(call domain.LLMCallUsage) {
		c.mu.Lock()
		c.applyLLMUsageTelemetryLocked(call)
		c.publishLocked()
		c.mu.Unlock()
		if c.deps.Usage == nil {
			return
		}
		config := rec.settings.LLM
		if call.Provider == "" {
			call.Provider = config.Provider
		}
		if call.Model == "" {
			call.Model = effectiveLLMModel(config)
		}
		event := domain.UsageEvent{
			CreatedAt: c.now(), Feature: feature, Trigger: "auto", Provider: call.Provider, Model: call.Model,
			DurationMS: call.DurationMS, TTFTMS: call.TTFTMS, TokensPerSec: call.TokensPerSec,
		}
		if feature == domain.UsageFeatureTranslate || feature == domain.UsageFeatureConnection {
			event.Trigger = "manual"
		}
		usage := pricing.TokenUsage{
			Provider: call.Provider, Model: call.Model, InputTokens: call.InputTokens, CacheReadTokens: call.CacheReadTokens,
			CacheWriteTokens: call.CacheWriteTokens, OutputTokens: call.OutputTokens, InputIncludesCache: call.InputIncludesCache,
		}
		pending := pendingUsage{event: event, tokens: usage}
		if feature == domain.UsageFeatureLivePolish && rec.settings.CostSafety.DailyBudgetEnabled {
			c.priceUsage(rec, []*pendingUsage{&pending})
		}
		batch := &rec.usage
		batch.mu.Lock()
		if !batch.finished {
			batch.events = append(batch.events, &pending)
			batch.mu.Unlock()
			return
		}
		pending.event.HistoryID = batch.historyID
		batch.mu.Unlock()
		c.priceUsage(rec, []*pendingUsage{&pending})
		c.writeUsage(pending.event)
	})
}

func (c *Controller) priceUsage(rec *recordingSession, events []*pendingUsage) {
	local := localLLM(rec.settings.LLM)
	status := pricing.CatalogStatus{SourceURL: rec.settings.AgentCLI.PricingSourceURL}
	loaded := false
	for _, pending := range events {
		event, usage := &pending.event, pending.tokens
		if event.PricingMatched {
			continue
		}
		cost := pricing.CostEstimate{LocalFree: local, PricingMatched: local}
		if !local && (usage.InputTokens > 0 || usage.OutputTokens > 0 || usage.CacheReadTokens > 0 || usage.CacheWriteTokens > 0) {
			if !loaded && c.deps.Pricing != nil {
				ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				status, _ = c.deps.Pricing.EnsureLoaded(ctx, rec.settings.AgentCLI.PricingSourceURL)
				cancel()
				loaded = true
			}
			price, id, ok := status.Lookup(usage.Provider, usage.Model)
			// Gateways sometimes return an opaque deployment ID instead of the requested model.
			if !ok {
				price, id, ok = status.Lookup(usage.Provider, effectiveLLMModel(rec.settings.LLM))
			}
			if ok && !price.LocalFree {
				cost = pricing.Estimate(usage, price)
				cost.MatchedModel = id
			}
		}
		pricing.ApplyUsage(event, usage, cost)
	}
}

func (c *Controller) finishUsage(rec *recordingSession, id int64) {
	batch := &rec.usage
	batch.mu.Lock()
	if batch.finished {
		batch.mu.Unlock()
		return
	}
	batch.finished = true
	batch.historyID = id
	turns := batch.harnessTurns
	batch.harnessTurns = nil
	events := batch.events
	batch.events = nil
	batch.mu.Unlock()
	if id > 0 && len(turns) > 0 {
		go linkHarnessTurns(c.deps.Store.(domain.HarnessHistoryStore), turns, id)
	}
	c.priceUsage(rec, events)
	for _, item := range events {
		item.event.HistoryID = id
		c.writeUsage(item.event)
	}
}

func (c *Controller) writeUsage(event domain.UsageEvent) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if _, err := c.deps.Usage.RecordUsage(ctx, event); err != nil {
		log.Printf("record dictation usage: %v", err)
	}
}

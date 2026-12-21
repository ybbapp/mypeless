package pipeline

import (
	"context"
	"strings"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
)

const (
	modelCacheTTL     = 5 * time.Minute
	modelRetryDelay   = 15 * time.Second
	modelFetchTimeout = 2 * time.Second
)

type modelCache struct {
	generation uint64
	nextCheck  time.Time
	pending    chan struct{}
}

func (c *Controller) llmCandidateConfigured(config domain.LLMConfig) bool {
	if config.IsCodex() {
		return c.deps.CodexAvailable == nil || c.deps.CodexAvailable()
	}
	return strings.TrimSpace(config.BaseURL) != "" || strings.EqualFold(strings.TrimSpace(config.Provider), "omlx")
}

func (c *Controller) llmConfigured(config domain.LLMConfig) bool {
	if c.llmCandidateConfigured(config) {
		return true
	}
	for _, fb := range config.Fallbacks {
		fb.Fallbacks = nil
		if c.llmCandidateConfigured(fb) {
			return true
		}
	}
	return false
}

func modelEndpoint(config domain.LLMConfig) [2]string {
	if config.IsCodex() {
		return [2]string{"codex:local", ""}
	}
	if strings.TrimSpace(config.BaseURL) == "" && strings.EqualFold(strings.TrimSpace(config.Provider), "omlx") {
		return [2]string{"omlx:auto", config.CredentialKey}
	}
	return [2]string{strings.TrimRight(strings.TrimSpace(config.BaseURL), "/"), config.CredentialKey}
}

func effectiveLLMModel(config domain.LLMConfig) string {
	if model := strings.TrimSpace(config.Model); model != "" {
		return model
	}
	return strings.TrimSpace(config.CachedModel)
}

func (c *Controller) refreshModels(config domain.LLMConfig) <-chan struct{} {
	if c.deps.LLM == nil || !c.llmConfigured(config) {
		return nil
	}
	if c.checkEndpoints(context.Background(), domain.Settings{LLM: config}) != nil {
		return nil
	}
	c.lifeMu.Lock()
	lifeCtx := c.lifeCtx
	c.lifeMu.Unlock()
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.stopped || modelEndpoint(config) != modelEndpoint(c.snapshot.Settings.LLM) {
		return nil
	}
	if c.models.pending != nil || c.now().Before(c.models.nextCheck) {
		return c.models.pending
	}
	pending := make(chan struct{})
	generation := c.models.generation
	c.models.pending = pending
	c.workersWg.Add(1)
	go func() {
		defer c.workersWg.Done()
		defer close(pending)
		ctx, cancel := context.WithTimeout(lifeCtx, modelFetchTimeout)
		defer cancel()
		models, err := c.deps.LLM.ListModels(ctx, config)
		if err == nil {
			c.cacheFirstModel(ctx, config, generation, pending, models)
		}
		c.mu.Lock()
		if c.models.pending == pending {
			c.models.pending = nil
			c.models.nextCheck = c.now().Add(modelRetryDelay)
		}
		c.mu.Unlock()
	}()
	return pending
}

func (c *Controller) cacheFirstModel(ctx context.Context, config domain.LLMConfig, generation uint64, pending chan struct{}, models []string) {
	if len(models) == 0 || strings.TrimSpace(models[0]) == "" || ctx.Err() != nil {
		return
	}
	first := strings.TrimSpace(models[0])
	c.settingsMu.Lock()
	defer c.settingsMu.Unlock()
	c.mu.Lock()
	if c.stopped || c.models.generation != generation || modelEndpoint(config) != modelEndpoint(c.snapshot.Settings.LLM) ||
		(pending != nil && c.models.pending != pending) {
		c.mu.Unlock()
		return
	}
	c.models.nextCheck = c.now().Add(modelCacheTTL)
	next := cloneSettings(c.snapshot.Settings)
	if next.LLM.CachedModel == first {
		c.models.pending = nil
		c.mu.Unlock()
		return
	}
	next.LLM.CachedModel = first
	c.mu.Unlock()

	if c.deps.Store != nil {
		_ = c.deps.Store.SaveSettings(ctx, next)
	}
	c.mu.Lock()
	c.models.pending = nil
	c.snapshot.Settings.LLM.CachedModel = first
	phase := c.snapshot.Capsule.Phase
	if (phase == domain.CapsuleListening || phase == domain.CapsuleTranscribing) &&
		modelEndpoint(c.capsuleLLM) == modelEndpoint(config) && strings.TrimSpace(c.capsuleLLM.Model) == "" {
		c.snapshot.Capsule.AIModel = first
	}
	c.publishLocked()
	c.mu.Unlock()
}

func (c *Controller) resolveLLM(ctx context.Context, config domain.LLMConfig) domain.LLMConfig {
	config = config.Clone()
	for i := range config.Fallbacks {
		fb := &config.Fallbacks[i]
		if !fb.IsCodex() && strings.TrimSpace(fb.Model) == "" && strings.TrimSpace(fb.CachedModel) != "" {
			fb.Model = strings.TrimSpace(fb.CachedModel)
		}
	}
	// For Codex, an empty Model means smart auto-selection; never pin it to a
	// cached model ID from an earlier probe.
	if config.IsCodex() {
		if strings.TrimSpace(config.Model) == "" {
			config.Model = string(domain.LLMCodex)
		}
		return config
	}
	latest := func() string {
		c.mu.Lock()
		defer c.mu.Unlock()
		if modelEndpoint(config) == modelEndpoint(c.snapshot.Settings.LLM) {
			config.CachedModel = c.snapshot.Settings.LLM.CachedModel
		}
		return effectiveLLMModel(config)
	}
	config.Model = latest()
	if config.Model == "" {
		if pending := c.refreshModels(config); pending != nil {
			waitCtx, cancel := context.WithTimeout(ctx, modelFetchTimeout)
			defer cancel()
			select {
			case <-pending:
			case <-waitCtx.Done():
			}
		}
		config.Model = latest()
	}
	return config
}

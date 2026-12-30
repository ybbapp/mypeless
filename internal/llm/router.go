package llm

import (
	"context"
	"errors"
	"log"
	"sort"
	"strings"
	"time"

	"github.com/ybbapp/mypeless/internal/codexrpc"
	"github.com/ybbapp/mypeless/internal/domain"
)

var (
	_ domain.StreamingLLMClient = (*RouterClient)(nil)
	_ domain.LivePolishClient   = (*RouterClient)(nil)
)

// ErrCodexLivePolishSkipped is returned by RouterClient.PolishLiveDelta when
// the active provider is Codex, preventing high-frequency mid-utterance calls.
var ErrCodexLivePolishSkipped = errors.New("live polish skipped for codex provider")

// RouterOption configures optional RouterClient behavior.
type RouterOption func(*RouterClient)

// WithRouterClock injects a custom clock for cooldown tracking in tests.
func WithRouterClock(clock func() time.Time) RouterOption {
	return func(r *RouterClient) {
		if clock != nil {
			r.cooldowns = NewCooldownTracker(clock)
		}
	}
}

// RouterClient dispatches LLM calls to CodexClient when config.IsCodex() and
// to OpenAIClient for all OpenAI-compatible providers, with priority-ordered
// fallback and temporary per-model cooldown tracking.
type RouterClient struct {
	openai    *OpenAIClient
	codex     *CodexClient
	cooldowns *CooldownTracker
}

// NewRouterClient constructs a unified LLM client routing between OpenAI-compatible
// HTTP providers and the local Codex app-server pool.
func NewRouterClient(openai *OpenAIClient, codex *CodexClient, opts ...RouterOption) *RouterClient {
	r := &RouterClient{
		openai:    openai,
		codex:     codex,
		cooldowns: NewCooldownTracker(nil),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(r)
		}
	}
	return r
}

func (r *RouterClient) tracker() *CooldownTracker {
	if r == nil {
		return nil
	}
	if r.cooldowns == nil {
		r.cooldowns = NewCooldownTracker(nil)
	}
	return r.cooldowns
}

// ModelCooldowns returns a sorted snapshot of all models currently in cooldown.
func (r *RouterClient) ModelCooldowns() []ModelCooldown {
	if r == nil || r.cooldowns == nil {
		return nil
	}
	return r.cooldowns.Active()
}

// ClearModelCooldown clears the active cooldown for the given canonical model key.
func (r *RouterClient) ClearModelCooldown(key string) {
	if r == nil || r.cooldowns == nil {
		return
	}
	r.cooldowns.Clear(key)
}

// ClearAllModelCooldowns clears all active model cooldown entries.
func (r *RouterClient) ClearAllModelCooldowns() {
	if r == nil || r.cooldowns == nil {
		return
	}
	r.cooldowns.ClearAll()
}

// Warmup prepares the Harness only when Codex is the selected provider.
func (r *RouterClient) Warmup(ctx context.Context, config domain.LLMConfig) error {
	if !config.IsCodex() {
		return nil
	}
	if r == nil {
		return codexrpc.ErrCodexUnavailable
	}
	return r.codex.Warmup(ctx)
}

func (r *RouterClient) clientFor(config domain.LLMConfig) (domain.StreamingLLMClient, error) {
	if config.IsCodex() {
		if r == nil || r.codex == nil {
			return nil, codexrpc.ErrCodexUnavailable
		}
		return r.codex, nil
	}
	if r == nil || r.openai == nil {
		return nil, domain.ErrInvalidConfig
	}
	return r.openai, nil
}

// candidateOrder returns configured candidates ordered by priority, skipping
// models currently in cooldown. If every candidate is cooling down, it falls
// back to the candidates ordered by soonest cooldown expiry so requests never
// deadlock.
func (r *RouterClient) candidateOrder(config domain.LLMConfig) []domain.LLMConfig {
	candidates := config.Candidates()
	if len(candidates) == 0 {
		stripped := config
		stripped.Fallbacks = nil
		stripped.FallbackCooldownSeconds = 0
		return []domain.LLMConfig{stripped}
	}
	tracker := r.tracker()
	if tracker == nil {
		return candidates
	}
	type coolingItem struct {
		cfg   domain.LLMConfig
		until time.Time
		idx   int
	}
	ready := make([]domain.LLMConfig, 0, len(candidates))
	cooling := make([]coolingItem, 0, len(candidates))
	for i, cand := range candidates {
		if cd, ok := tracker.IsCoolingDown(cand.CanonicalKey()); ok {
			cooling = append(cooling, coolingItem{cfg: cand, until: cd.Until, idx: i})
		} else {
			ready = append(ready, cand)
		}
	}
	if len(ready) > 0 {
		return ready
	}
	sort.Slice(cooling, func(i, j int) bool {
		if !cooling[i].until.Equal(cooling[j].until) {
			return cooling[i].until.Before(cooling[j].until)
		}
		return cooling[i].idx < cooling[j].idx
	})
	fallbackOrder := make([]domain.LLMConfig, len(cooling))
	for i, item := range cooling {
		fallbackOrder[i] = item.cfg
	}
	return fallbackOrder
}

func (r *RouterClient) execute(
	ctx context.Context,
	config domain.LLMConfig,
	onDelta func(string),
	call func(domain.StreamingLLMClient, domain.LLMConfig, func(string)) (string, error),
) (string, error) {
	ordered := r.candidateOrder(config)
	defaultCooldown := config.EffectiveFallbackCooldown()
	tracker := r.tracker()

	var lastErr error
	for i, cand := range ordered {
		client, err := r.clientFor(cand)
		if err != nil {
			lastErr = err
			if shouldCD, dur, fromAPI, reason := ClassifyFailure(ctx, err, defaultCooldown); shouldCD {
				if tracker != nil {
					tracker.Mark(cand, dur, fromAPI, reason)
				}
				logFallbackAttempt(cand, reason, dur, fromAPI, i+1 < len(ordered))
				continue
			}
			return "", err
		}

		emitted := false
		wrappedDelta := onDelta
		if onDelta != nil {
			wrappedDelta = func(chunk string) {
				if chunk != "" {
					emitted = true
				}
				onDelta(chunk)
			}
		}

		text, err := call(client, cand, wrappedDelta)
		if err == nil {
			if tracker != nil {
				tracker.Clear(cand.CanonicalKey())
			}
			return text, nil
		}

		lastErr = err
		shouldCD, dur, fromAPI, reason := ClassifyFailure(ctx, err, defaultCooldown)
		if shouldCD {
			if tracker != nil {
				tracker.Mark(cand, dur, fromAPI, reason)
			}
			logFallbackAttempt(cand, reason, dur, fromAPI, !emitted && i+1 < len(ordered))
		}
		// Never switch models after streaming output has already begun, or on
		// non-failover errors (such as user cancellation).
		if emitted || !shouldCD {
			return "", err
		}
	}
	return "", lastErr
}

func logFallbackAttempt(cand domain.LLMConfig, reason string, dur time.Duration, fromAPI, switching bool) {
	provider := strings.TrimSpace(cand.Provider)
	if provider == "" {
		provider = "custom"
	}
	model := strings.TrimSpace(cand.Model)
	if model == "" {
		model = strings.TrimSpace(cand.CachedModel)
	}
	if model == "" {
		model = "auto"
	}
	action := "cooldown"
	if switching {
		action = "switching_next"
	}
	log.Printf("llm failover: action=%s provider=%s model=%s reason=%s cooldown=%s from_api=%t",
		action, provider, model, reason, dur.Round(time.Second), fromAPI)
}

// Polish delegates through the prioritized candidate chain.
func (r *RouterClient) Polish(ctx context.Context, config domain.LLMConfig, request domain.PolishRequest) (string, error) {
	return r.execute(ctx, config, nil, func(c domain.StreamingLLMClient, cand domain.LLMConfig, _ func(string)) (string, error) {
		return c.Polish(ctx, cand, request)
	})
}

// PolishStream delegates through the prioritized candidate chain, allowing
// failover only before any delta has been emitted to onDelta.
func (r *RouterClient) PolishStream(ctx context.Context, config domain.LLMConfig, request domain.PolishRequest, onDelta func(string)) (string, error) {
	return r.execute(ctx, config, onDelta, func(c domain.StreamingLLMClient, cand domain.LLMConfig, emit func(string)) (string, error) {
		return c.PolishStream(ctx, cand, request, emit)
	})
}

// Translate delegates through the prioritized candidate chain.
func (r *RouterClient) Translate(ctx context.Context, config domain.LLMConfig, request domain.TranslateRequest) (string, error) {
	return r.execute(ctx, config, nil, func(c domain.StreamingLLMClient, cand domain.LLMConfig, _ func(string)) (string, error) {
		return c.Translate(ctx, cand, request)
	})
}

// TranslateStream delegates through the prioritized candidate chain, allowing
// failover only before any delta has been emitted to onDelta.
func (r *RouterClient) TranslateStream(ctx context.Context, config domain.LLMConfig, request domain.TranslateRequest, onDelta func(string)) (string, error) {
	return r.execute(ctx, config, onDelta, func(c domain.StreamingLLMClient, cand domain.LLMConfig, emit func(string)) (string, error) {
		return c.TranslateStream(ctx, cand, request, emit)
	})
}

// Complete delegates through the prioritized candidate chain.
func (r *RouterClient) Complete(ctx context.Context, config domain.LLMConfig, request domain.CompletionRequest) (string, error) {
	return r.execute(ctx, config, nil, func(c domain.StreamingLLMClient, cand domain.LLMConfig, _ func(string)) (string, error) {
		return c.Complete(ctx, cand, request)
	})
}

// TestConnection tests the exact configured candidate without failing over.
func (r *RouterClient) TestConnection(ctx context.Context, config domain.LLMConfig) error {
	c, err := r.clientFor(config)
	if err != nil {
		return err
	}
	return c.TestConnection(ctx, config)
}

// ListModels queries the exact configured candidate without failing over.
func (r *RouterClient) ListModels(ctx context.Context, config domain.LLMConfig) ([]string, error) {
	c, err := r.clientFor(config)
	if err != nil {
		return nil, err
	}
	return c.ListModels(ctx, config)
}

// PolishLiveDelta skips mid-utterance polishing when the active top-priority
// candidate is Codex, and otherwise runs failover across non-Codex candidates.
func (r *RouterClient) PolishLiveDelta(ctx context.Context, config domain.LLMConfig, req domain.LivePolishRequest) (string, error) {
	ordered := r.candidateOrder(config)
	if len(ordered) > 0 && ordered[0].IsCodex() {
		return "", ErrCodexLivePolishSkipped
	}
	if r == nil || r.openai == nil {
		return "", domain.ErrInvalidConfig
	}
	defaultCooldown := config.EffectiveFallbackCooldown()
	tracker := r.tracker()

	var lastErr error
	attempted := false
	for i, cand := range ordered {
		if cand.IsCodex() {
			continue
		}
		attempted = true
		text, err := r.openai.PolishLiveDelta(ctx, cand, req)
		if err == nil {
			if tracker != nil {
				tracker.Clear(cand.CanonicalKey())
			}
			return text, nil
		}
		lastErr = err
		shouldCD, dur, fromAPI, reason := ClassifyFailure(ctx, err, defaultCooldown)
		if shouldCD {
			if tracker != nil {
				tracker.Mark(cand, dur, fromAPI, reason)
			}
			hasNextNonCodex := false
			for _, rem := range ordered[i+1:] {
				if !rem.IsCodex() {
					hasNextNonCodex = true
					break
				}
			}
			logFallbackAttempt(cand, reason, dur, fromAPI, hasNextNonCodex)
		}
		if !shouldCD {
			return "", err
		}
	}
	if !attempted {
		return "", ErrCodexLivePolishSkipped
	}
	return "", lastErr
}

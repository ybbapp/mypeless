package llm

import (
	"context"
	"strconv"
	"strings"

	"github.com/ybbapp/mypeless/internal/domain"
)

const (
	imePredictPromptCacheKey = "ime-predict-v1"
	imePredictMaxTokens      = 48
	imePredictSystemPrompt   = "You are a Chinese Pinyin IME sentence reranker. Given contextBefore, rawPinyin, and local candidates, output ONLY ONE best Chinese text matching rawPinyin. If candidate #1 is already natural and accurate, output exactly KEEP. No explanations, no quotes, no punctuation unless clearly implied."
)

var (
	_ domain.IMEPredictClient = (*RouterClient)(nil)
	_ domain.IMEPredictClient = (*OpenAIClient)(nil)
)

// isSlowReasoningModel reports whether the candidate targets a known slow
// reasoning/thinking model unsuitable for the 1200ms IME prediction budget.
func isSlowReasoningModel(cand domain.LLMConfig) bool {
	model := strings.ToLower(strings.TrimSpace(cand.Model))
	if model == "" {
		model = strings.ToLower(strings.TrimSpace(cand.CachedModel))
	}
	if model == "" {
		return false
	}
	base := model
	if idx := strings.LastIndex(base, "/"); idx >= 0 {
		base = base[idx+1:]
	}
	if idx := strings.Index(base, ":"); idx >= 0 {
		base = base[:idx]
	}
	return base == "o1" || strings.HasPrefix(base, "o1-") ||
		base == "o3" || strings.HasPrefix(base, "o3-") ||
		base == "qwq" || strings.HasPrefix(base, "qwq-") ||
		strings.Contains(base, "deepseek-reasoner") ||
		strings.Contains(base, "-thinking")
}

// isFastIMEPredictCandidate reports whether cand can serve low-latency IME
// predictions over direct HTTP (never Codex, never known slow reasoning models).
func isFastIMEPredictCandidate(cand domain.LLMConfig) bool {
	if cand.IsCodex() {
		return false
	}
	if strings.TrimSpace(cand.BaseURL) == "" {
		return false
	}
	return !isSlowReasoningModel(cand)
}

func resolveIMEPredictLLM(cfg domain.Settings) domain.LLMConfig {
	if resolved, err := cfg.ResolveLLM(cfg.LLM); err == nil {
		return resolved
	}
	// Tolerate a broken fallback profile while preserving any valid candidates.
	primary := cfg.LLM
	fallbacks := primary.Fallbacks
	primary.Fallbacks = nil
	var resolvedPrimary domain.LLMConfig
	hasPrimary := false
	if r, err := cfg.ResolveLLM(primary); err == nil {
		resolvedPrimary = r
		hasPrimary = true
	}
	var resolvedFallbacks []domain.LLMConfig
	for _, fb := range fallbacks {
		fb.Fallbacks = nil
		if r, err := cfg.ResolveLLM(fb); err == nil {
			resolvedFallbacks = append(resolvedFallbacks, r)
		}
	}
	if hasPrimary {
		resolvedPrimary.Fallbacks = resolvedFallbacks
		return resolvedPrimary
	}
	if len(resolvedFallbacks) == 0 {
		return domain.LLMConfig{}
	}
	first := resolvedFallbacks[0]
	first.Fallbacks = resolvedFallbacks[1:]
	return first
}

func buildIMEPredictUserPrompt(req domain.IMEPredictRequest) string {
	var b strings.Builder
	if req.ContextBefore != "" {
		b.WriteString("ctx: ")
		b.WriteString(req.ContextBefore)
		b.WriteByte('\n')
	}
	if req.SelectedPrefix != "" {
		b.WriteString("pre: ")
		b.WriteString(req.SelectedPrefix)
		b.WriteByte('\n')
	}
	b.WriteString("py: ")
	b.WriteString(req.RawPinyin)
	for i, cand := range req.TopLocal {
		if i >= domain.IMEPredictMaxTopLocal {
			break
		}
		if cand == "" {
			continue
		}
		b.WriteByte('\n')
		b.WriteString(strconv.Itoa(i + 1))
		b.WriteString(": ")
		b.WriteString(cand)
	}
	return b.String()
}

// shouldDisableThinkingForIMEPredict reports whether chat_template_kwargs
// {"enable_thinking": false} should be sent to suppress reasoning tokens on
// local loopback OpenAI-compatible servers (oMLX/Ollama/vLLM) and Qwen3/3.5
// family models.
func shouldDisableThinkingForIMEPredict(cand domain.LLMConfig) bool {
	if isStrictLoopbackURL(cand.BaseURL) {
		return true
	}
	model := strings.ToLower(strings.TrimSpace(cand.Model))
	if model == "" {
		model = strings.ToLower(strings.TrimSpace(cand.CachedModel))
	}
	return strings.Contains(model, "qwen3")
}

func hasConfiguredFastIMECandidate(cfg domain.Settings) bool {
	resolved := resolveIMEPredictLLM(cfg)
	for _, cand := range resolved.Candidates() {
		if isFastIMEPredictCandidate(cand) {
			return true
		}
	}
	return false
}

func (c *OpenAIClient) predictIMECandidate(ctx context.Context, config domain.LLMConfig, req domain.IMEPredictRequest) (string, error) {
	return c.predictIMECandidateWithKey(ctx, config, "", req)
}

func (c *OpenAIClient) predictIMECandidateWithKey(ctx context.Context, config domain.LLMConfig, apiKey string, req domain.IMEPredictRequest) (string, error) {
	if c == nil {
		return "", domain.ErrIMEPredictSkipped
	}
	temp := 0.0
	payload := chatCompletionRequest{
		PromptCacheKey: imePredictPromptCacheKey,
		Messages: []chatMessage{
			{Role: "system", Content: imePredictSystemPrompt},
			{Role: "user", Content: buildIMEPredictUserPrompt(req)},
		},
		Temperature: &temp,
		MaxTokens:   imePredictMaxTokens,
		bearerToken: apiKey,
	}
	if shouldDisableThinkingForIMEPredict(config) {
		payload.ChatTemplateKwargs = map[string]any{"enable_thinking": false}
	}
	return c.requestChat(ctx, config, payload, nil)
}

// CanIMEPredict reports whether cfg has at least one fast non-Codex HTTP model
// candidate available for low-latency IME sentence prediction, falling back to
// cached local loopback fast-model auto-discovery (oMLX / Ollama).
func (c *OpenAIClient) CanIMEPredict(cfg domain.Settings) bool {
	if c == nil {
		return false
	}
	if hasConfiguredFastIMECandidate(cfg) {
		return true
	}
	_, ok := c.canLocalIMEPredict(cfg)
	return ok
}

// PredictIMECandidate runs a lightweight non-Codex completion for IME sentence
// reranking directly over HTTP. Priority 1 tries configured fast non-Codex
// HTTP candidates; Priority 2 falls back to local loopback auto-discovery.
func (c *OpenAIClient) PredictIMECandidate(ctx context.Context, cfg domain.Settings, req domain.IMEPredictRequest) (string, error) {
	if c == nil {
		return "", domain.ErrIMEPredictSkipped
	}
	resolved := resolveIMEPredictLLM(cfg)
	var lastErr error
	attempted := false
	for _, cand := range resolved.Candidates() {
		if !isFastIMEPredictCandidate(cand) {
			continue
		}
		attempted = true
		text, err := c.predictIMECandidate(ctx, cand, req)
		if err == nil {
			return text, nil
		}
		lastErr = err
		if ctx.Err() != nil {
			return "", err
		}
	}
	if localCand, ok := c.resolveLocalIMEPredictCandidate(ctx, cfg); ok {
		attempted = true
		text, err := c.predictIMECandidateWithKey(ctx, localCand.config, localCand.apiKey, req)
		if err == nil {
			return text, nil
		}
		if ctx.Err() == nil {
			c.invalidateLocalIMECache()
		}
		lastErr = err
	}
	if !attempted {
		return "", domain.ErrIMEPredictSkipped
	}
	return "", lastErr
}

// CanIMEPredict reports whether the router has an OpenAI-compatible client and
// either a fast non-Codex model candidate configured in cfg or a discovered
// local loopback fast text model.
func (r *RouterClient) CanIMEPredict(cfg domain.Settings) bool {
	if r == nil || r.openai == nil {
		return false
	}
	return r.openai.CanIMEPredict(cfg)
}

// PredictIMECandidate executes a fast, KV-cache-friendly IME sentence rerank
// request over direct HTTP. It NEVER uses Codex Harness and skips known slow
// reasoning models, falling back to discovered local loopback fast text models
// and returning domain.ErrIMEPredictSkipped when no candidate is available.
func (r *RouterClient) PredictIMECandidate(ctx context.Context, cfg domain.Settings, req domain.IMEPredictRequest) (string, error) {
	if r == nil || r.openai == nil {
		return "", domain.ErrIMEPredictSkipped
	}
	resolved := resolveIMEPredictLLM(cfg)
	ordered := r.candidateOrder(resolved)
	defaultCooldown := resolved.EffectiveFallbackCooldown()
	tracker := r.tracker()

	var lastErr error
	attempted := false
	for i, cand := range ordered {
		if !isFastIMEPredictCandidate(cand) {
			continue
		}
		attempted = true
		text, err := r.openai.predictIMECandidate(ctx, cand, req)
		if err == nil {
			if tracker != nil {
				tracker.Clear(cand.CanonicalKey())
			}
			return text, nil
		}
		lastErr = err
		if ctx.Err() != nil {
			return "", err
		}
		shouldCD, dur, fromAPI, reason := ClassifyFailure(ctx, err, defaultCooldown)
		if shouldCD {
			if tracker != nil {
				tracker.Mark(cand, dur, fromAPI, reason)
			}
			hasNextFast := false
			for _, rem := range ordered[i+1:] {
				if isFastIMEPredictCandidate(rem) {
					hasNextFast = true
					break
				}
			}
			logFallbackAttempt(cand, reason, dur, fromAPI, hasNextFast)
		}
		if !shouldCD {
			return "", err
		}
	}
	if localCand, ok := r.openai.resolveLocalIMEPredictCandidate(ctx, cfg); ok {
		attempted = true
		text, err := r.openai.predictIMECandidateWithKey(ctx, localCand.config, localCand.apiKey, req)
		if err == nil {
			return text, nil
		}
		if ctx.Err() == nil {
			r.openai.invalidateLocalIMECache()
		}
		lastErr = err
	}
	if !attempted {
		return "", domain.ErrIMEPredictSkipped
	}
	return "", lastErr
}

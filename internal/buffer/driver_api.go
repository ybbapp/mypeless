package buffer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/ybbapp/mypeless/internal/canvas"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/llm"
)

// JSONChatCaller abstracts domain.LLMClient.Complete for the JSON fallback path
// when an OpenAI-compatible endpoint does not support function calling.
type JSONChatCaller interface {
	Complete(ctx context.Context, config domain.LLMConfig, request domain.CompletionRequest) (string, error)
}

// APIMerger implements Merger over OpenAI-compatible Chat Completions with
// tool calling (prompt_cache_key reuse) and automatic JSON-mode degradation on
// llm.ErrToolsUnsupported.
type APIMerger struct {
	caller   canvas.ToolChatCaller
	fallback JSONChatCaller
	config   domain.LLMConfig

	mu          sync.Mutex
	unsupported bool
	closed      bool
}

// NewAPIMerger creates an OpenAI-compatible API buffer merger.
func NewAPIMerger(caller canvas.ToolChatCaller, fallback JSONChatCaller, config domain.LLMConfig) *APIMerger {
	return &APIMerger{
		caller:   caller,
		fallback: fallback,
		config:   config,
	}
}

// ToolsUnsupported reports whether the remote endpoint rejected tool calling.
func (m *APIMerger) ToolsUnsupported() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.unsupported
}

// Merge calls the OpenAI-compatible endpoint with the buffer_update tool and
// prompt_cache_key. If tool calling is unsupported, it automatically degrades
// to a single-turn JSON completion.
func (m *APIMerger) Merge(ctx context.Context, req MergeRequest) (MergeResult, error) {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return MergeResult{Driver: "api", Model: m.config.Model}, context.Canceled
	}
	skipTools := m.unsupported || m.caller == nil
	m.mu.Unlock()

	base := BaseInstructions()
	dev := DeveloperInstructions(PromptInput{
		AppName:      req.AppName,
		BundleID:     req.BundleID,
		VocabWords:   req.VocabWords,
		ScenePrompt:  req.ScenePrompt,
		Instructions: req.Instructions,
	})
	sys := base
	if dev != "" {
		sys += "\n\n" + dev
	}
	cacheKey := BuildCacheKey(base, dev)
	userMsg := FormatSeedMergeEnvelope(req)

	if skipTools {
		return m.mergeJSONFallback(ctx, sys, userMsg)
	}

	startedAt := time.Now()
	temp := 0.0
	resp, err := m.caller.ChatTools(ctx, m.config, llm.ToolChatRequest{
		Messages: []llm.ToolMessage{
			{Role: "system", Content: sys},
			{Role: "user", Content: userMsg},
		},
		Tools:          canvas.ToOpenAITools(BufferTools()),
		ToolChoice:     "auto",
		PromptCacheKey: cacheKey,
		Temperature:    &temp,
	})
	if err != nil {
		if errors.Is(err, llm.ErrToolsUnsupported) {
			m.mu.Lock()
			m.unsupported = true
			m.mu.Unlock()
			return m.mergeJSONFallback(ctx, sys, userMsg)
		}
		return MergeResult{
			Driver:     "api",
			Model:      m.config.Model,
			DurationMS: time.Since(startedAt).Milliseconds(),
		}, err
	}

	durationMS := time.Since(startedAt).Milliseconds()
	for _, tc := range resp.Message.ToolCalls {
		if tc.Function.Name != ToolBufferUpdate {
			continue
		}
		parsed, parseErr := parseBufferUpdate(json.RawMessage(tc.Function.Arguments))
		if parseErr != nil {
			return MergeResult{
				Driver:           "api",
				Model:            m.config.Model,
				InputTokens:      resp.Usage.InputTokens,
				CachedTokens:     resp.Usage.CacheReadTokens,
				CacheWriteTokens: resp.Usage.CacheWriteTokens,
				OutputTokens:     resp.Usage.OutputTokens,
				DurationMS:       durationMS,
			}, parseErr
		}
		return MergeResult{
			MergedText:       parsed.MergedText,
			Mode:             parsed.Mode,
			Summary:          parsed.Summary,
			Driver:           "api",
			Model:            m.config.Model,
			InputTokens:      resp.Usage.InputTokens,
			CachedTokens:     resp.Usage.CacheReadTokens,
			CacheWriteTokens: resp.Usage.CacheWriteTokens,
			OutputTokens:     resp.Usage.OutputTokens,
			DurationMS:       durationMS,
			EarlyExit:        true,
		}, nil
	}

	// Some endpoints reply with JSON content even when tools are accepted.
	if parsed, parseErr := ParseFallbackJSON(resp.Message.Content); parseErr == nil {
		return MergeResult{
			MergedText:       parsed.MergedText,
			Mode:             parsed.Mode,
			Summary:          parsed.Summary,
			Driver:           "api",
			Model:            m.config.Model,
			InputTokens:      resp.Usage.InputTokens,
			CachedTokens:     resp.Usage.CacheReadTokens,
			CacheWriteTokens: resp.Usage.CacheWriteTokens,
			OutputTokens:     resp.Usage.OutputTokens,
			DurationMS:       durationMS,
		}, nil
	}

	return MergeResult{
		Driver:           "api",
		Model:            m.config.Model,
		InputTokens:      resp.Usage.InputTokens,
		CachedTokens:     resp.Usage.CacheReadTokens,
		CacheWriteTokens: resp.Usage.CacheWriteTokens,
		OutputTokens:     resp.Usage.OutputTokens,
		DurationMS:       durationMS,
	}, fmt.Errorf("api buffer merge returned no %s call", ToolBufferUpdate)
}

func (m *APIMerger) mergeJSONFallback(ctx context.Context, sys, userMsg string) (MergeResult, error) {
	if m.fallback == nil {
		return MergeResult{Driver: "api", Model: m.config.Model}, llm.ErrToolsUnsupported
	}
	startedAt := time.Now()
	jsonSys := sys + "\n\n## Output Format\nTool calling is unavailable. Reply ONLY with a single raw JSON object (no markdown fences, no commentary):\n{\"merged_text\":\"...\",\"mode\":\"append|revise|replace\",\"summary\":\"<=18字中文摘要\"}"
	raw, err := m.fallback.Complete(ctx, m.config, domain.CompletionRequest{
		Instructions: jsonSys,
		Messages: []domain.CompletionMessage{
			{Role: domain.CompletionRoleUser, Text: userMsg},
		},
	})
	durationMS := time.Since(startedAt).Milliseconds()
	if err != nil {
		return MergeResult{
			Driver:     "api",
			Model:      m.config.Model,
			DurationMS: durationMS,
		}, err
	}
	parsed, parseErr := ParseFallbackJSON(raw)
	if parseErr != nil {
		return MergeResult{
			Driver:     "api",
			Model:      m.config.Model,
			DurationMS: durationMS,
		}, parseErr
	}
	return MergeResult{
		MergedText: parsed.MergedText,
		Mode:       parsed.Mode,
		Summary:    parsed.Summary,
		Driver:     "api",
		Model:      m.config.Model,
		DurationMS: durationMS,
	}, nil
}

// Close marks the merger closed.
func (m *APIMerger) Close() error {
	m.mu.Lock()
	m.closed = true
	m.mu.Unlock()
	return nil
}

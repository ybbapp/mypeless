package llm

import (
	"context"
	"errors"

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

// RouterClient dispatches LLM calls to CodexClient when config.IsCodex() and
// to OpenAIClient for all OpenAI-compatible providers.
type RouterClient struct {
	openai *OpenAIClient
	codex  *CodexClient
}

// NewRouterClient constructs a unified LLM client routing between OpenAI-compatible
// HTTP providers and the local Codex app-server pool.
func NewRouterClient(openai *OpenAIClient, codex *CodexClient) *RouterClient {
	return &RouterClient{openai: openai, codex: codex}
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

// Polish delegates to CodexClient or OpenAIClient according to config.
func (r *RouterClient) Polish(ctx context.Context, config domain.LLMConfig, request domain.PolishRequest) (string, error) {
	c, err := r.clientFor(config)
	if err != nil {
		return "", err
	}
	return c.Polish(ctx, config, request)
}

// PolishStream delegates to CodexClient or OpenAIClient according to config.
func (r *RouterClient) PolishStream(ctx context.Context, config domain.LLMConfig, request domain.PolishRequest, onDelta func(string)) (string, error) {
	c, err := r.clientFor(config)
	if err != nil {
		return "", err
	}
	return c.PolishStream(ctx, config, request, onDelta)
}

// Translate delegates to CodexClient or OpenAIClient according to config.
func (r *RouterClient) Translate(ctx context.Context, config domain.LLMConfig, request domain.TranslateRequest) (string, error) {
	c, err := r.clientFor(config)
	if err != nil {
		return "", err
	}
	return c.Translate(ctx, config, request)
}

// TranslateStream delegates to CodexClient or OpenAIClient according to config.
func (r *RouterClient) TranslateStream(ctx context.Context, config domain.LLMConfig, request domain.TranslateRequest, onDelta func(string)) (string, error) {
	c, err := r.clientFor(config)
	if err != nil {
		return "", err
	}
	return c.TranslateStream(ctx, config, request, onDelta)
}

// Complete delegates to CodexClient or OpenAIClient according to config.
func (r *RouterClient) Complete(ctx context.Context, config domain.LLMConfig, request domain.CompletionRequest) (string, error) {
	c, err := r.clientFor(config)
	if err != nil {
		return "", err
	}
	return c.Complete(ctx, config, request)
}

// TestConnection delegates to CodexClient or OpenAIClient according to config.
func (r *RouterClient) TestConnection(ctx context.Context, config domain.LLMConfig) error {
	c, err := r.clientFor(config)
	if err != nil {
		return err
	}
	return c.TestConnection(ctx, config)
}

// ListModels delegates to CodexClient or OpenAIClient according to config.
func (r *RouterClient) ListModels(ctx context.Context, config domain.LLMConfig) ([]string, error) {
	c, err := r.clientFor(config)
	if err != nil {
		return nil, err
	}
	return c.ListModels(ctx, config)
}

// PolishLiveDelta skips mid-utterance polishing for Codex and delegates all
// other providers to OpenAIClient.
func (r *RouterClient) PolishLiveDelta(ctx context.Context, config domain.LLMConfig, req domain.LivePolishRequest) (string, error) {
	if config.IsCodex() {
		return "", ErrCodexLivePolishSkipped
	}
	if r == nil || r.openai == nil {
		return "", domain.ErrInvalidConfig
	}
	return r.openai.PolishLiveDelta(ctx, config, req)
}

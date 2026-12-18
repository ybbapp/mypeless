package llm

import (
	"context"
	"fmt"
	"strings"

	"github.com/ybbapp/mypeless/internal/codexrpc"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/scenes"
)

var _ domain.StreamingLLMClient = (*CodexClient)(nil)

// CodexClient implements domain.StreamingLLMClient over a shared codexrpc.CodexPool.
// Every call opens a fresh ephemeral thread with dynamicTools=[] and enforces
// strict isolation verification before sending user text.
type CodexClient struct {
	pool *codexrpc.CodexPool
}

// NewCodexClient constructs a CodexClient backed by the shared CodexPool.
func NewCodexClient(pool *codexrpc.CodexPool) *CodexClient {
	return &CodexClient{pool: pool}
}

// Polish cleans up transcribed text using the resolved scene and context.
func (c *CodexClient) Polish(ctx context.Context, _ domain.LLMConfig, request domain.PolishRequest) (string, error) {
	return c.polish(ctx, request, nil)
}

// PolishStream cleans up transcribed text with true token-by-token streaming deltas.
func (c *CodexClient) PolishStream(ctx context.Context, _ domain.LLMConfig, request domain.PolishRequest, onDelta func(string)) (string, error) {
	return c.polish(ctx, request, onDelta)
}

func (c *CodexClient) polish(ctx context.Context, request domain.PolishRequest, onDelta func(string)) (string, error) {
	sysPrompt, userPrompt := scenes.BuildPolishPrompt(request)
	if emit := onDelta; emit != nil && !strings.ContainsAny(request.Text, "【】") {
		onDelta = func(chunk string) {
			if clean := domain.StripPolishMarkers("", chunk); clean != "" {
				emit(clean)
			}
		}
	}
	text, err := c.runText(ctx, sysPrompt, userPrompt, onDelta)
	return domain.StripPolishMarkers(request.Text, text), err
}

// Translate translates text into request.TargetLanguage.
func (c *CodexClient) Translate(ctx context.Context, _ domain.LLMConfig, request domain.TranslateRequest) (string, error) {
	return c.translate(ctx, request, nil)
}

// TranslateStream translates text with true token-by-token streaming deltas.
func (c *CodexClient) TranslateStream(ctx context.Context, _ domain.LLMConfig, request domain.TranslateRequest, onDelta func(string)) (string, error) {
	return c.translate(ctx, request, onDelta)
}

func (c *CodexClient) translate(ctx context.Context, request domain.TranslateRequest, onDelta func(string)) (string, error) {
	sysPrompt, userPrompt, err := buildTranslatePrompt(request)
	if err != nil {
		return "", err
	}
	return c.runText(ctx, sysPrompt, userPrompt, onDelta)
}

// Complete runs a general non-streaming text completion over an isolated thread.
func (c *CodexClient) Complete(ctx context.Context, _ domain.LLMConfig, request domain.CompletionRequest) (string, error) {
	sysPrompt, userPrompt, err := buildCompletionPrompt(request)
	if err != nil {
		return "", err
	}
	return c.runText(ctx, sysPrompt, userPrompt, nil)
}

// TestConnection verifies binary presence, authentication, and strict isolation
// by opening an empty-tool isolated thread and running a minimal turn.
func (c *CodexClient) TestConnection(ctx context.Context, _ domain.LLMConfig) error {
	_, err := c.runText(ctx, "Reply with OK.", "Reply with OK.", nil)
	return err
}

// ListModels probes the local Codex app-server and returns its auto-selected model
// without triggering an inference turn.
func (c *CodexClient) ListModels(ctx context.Context, _ domain.LLMConfig) ([]string, error) {
	if c == nil || c.pool == nil {
		return nil, codexrpc.ErrCodexUnavailable
	}
	callCtx, cancel := withDefaultTimeout(ctx, defaultNonStreamTimeout)
	defer cancel()
	model, err := c.pool.ProbeModel(callCtx)
	if err != nil {
		return nil, err
	}
	model = strings.TrimSpace(model)
	if model == "" {
		return nil, nil
	}
	return []string{model}, nil
}

func (c *CodexClient) runText(ctx context.Context, baseInstructions, prompt string, onDelta func(string)) (string, error) {
	if c == nil || c.pool == nil {
		return "", codexrpc.ErrCodexUnavailable
	}
	callCtx, cancel := withDefaultTimeout(ctx, defaultNonStreamTimeout)
	defer cancel()

	thread, err := c.pool.OpenThread(callCtx, codexrpc.ThreadInit{
		BaseInstructions: baseInstructions,
		Tools:            []codexrpc.ToolSpec{}, // hard no-tools guarantee
	})
	if err != nil {
		return "", err
	}
	defer func() { _ = thread.Close() }()

	var text strings.Builder
	pending := 0
	var streamDelta func(string)
	if onDelta != nil {
		streamDelta = func(delta string) {
			if delta == "" {
				return
			}
			text.WriteString(delta)
			pending = emitVisible(text.String()[text.Len()-len(delta)-pending:], onDelta)
		}
	}

	res, err := thread.RunTextTurn(callCtx, prompt, streamDelta)
	if onDelta != nil && err == nil && pending > 0 {
		onDelta(text.String()[text.Len()-pending:])
	}
	return cleanThinking(res.Text), err
}

func buildCompletionPrompt(request domain.CompletionRequest) (sysPrompt, userPrompt string, err error) {
	sysParts := make([]string, 0, 1)
	if inst := strings.TrimSpace(request.Instructions); inst != "" {
		sysParts = append(sysParts, inst)
	}
	var filtered []domain.CompletionMessage
	for _, m := range request.Messages {
		if m.Role == domain.CompletionRoleAssistant && strings.TrimSpace(m.Text) == "" {
			continue
		}
		if m.Role == domain.CompletionRoleSystem {
			if txt := strings.TrimSpace(m.Text); txt != "" {
				sysParts = append(sysParts, txt)
			}
			continue
		}
		filtered = append(filtered, m)
	}
	sysPrompt = strings.Join(sysParts, "\n\n")
	if len(filtered) == 0 && sysPrompt == "" {
		return "", "", fmt.Errorf("%w: at least one message is required", domain.ErrInvalidConfig)
	}
	if len(filtered) == 1 && filtered[0].Role == domain.CompletionRoleUser {
		return sysPrompt, filtered[0].Text, nil
	}
	var b strings.Builder
	for i, m := range filtered {
		if i > 0 {
			b.WriteString("\n\n")
		}
		role := "User"
		if m.Role == domain.CompletionRoleAssistant {
			role = "Assistant"
		}
		b.WriteString("[")
		b.WriteString(role)
		b.WriteString("]\n")
		b.WriteString(m.Text)
	}
	return sysPrompt, b.String(), nil
}

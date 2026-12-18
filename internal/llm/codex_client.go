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
func (c *CodexClient) Polish(ctx context.Context, cfg domain.LLMConfig, request domain.PolishRequest) (string, error) {
	return c.polish(ctx, cfg, request, nil)
}

// PolishStream cleans up transcribed text with true token-by-token streaming deltas.
func (c *CodexClient) PolishStream(ctx context.Context, cfg domain.LLMConfig, request domain.PolishRequest, onDelta func(string)) (string, error) {
	return c.polish(ctx, cfg, request, onDelta)
}

func (c *CodexClient) polish(ctx context.Context, cfg domain.LLMConfig, request domain.PolishRequest, onDelta func(string)) (string, error) {
	sysPrompt, userPrompt := scenes.BuildPolishPrompt(request)
	if emit := onDelta; emit != nil && !strings.ContainsAny(request.Text, "【】") {
		onDelta = func(chunk string) {
			if clean := domain.StripPolishMarkers("", chunk); clean != "" {
				emit(clean)
			}
		}
	}
	text, err := c.runText(ctx, cfg, sysPrompt, userPrompt, onDelta)
	return domain.StripPolishMarkers(request.Text, text), err
}

// Translate translates text into request.TargetLanguage.
func (c *CodexClient) Translate(ctx context.Context, cfg domain.LLMConfig, request domain.TranslateRequest) (string, error) {
	return c.translate(ctx, cfg, request, nil)
}

// TranslateStream translates text with true token-by-token streaming deltas.
func (c *CodexClient) TranslateStream(ctx context.Context, cfg domain.LLMConfig, request domain.TranslateRequest, onDelta func(string)) (string, error) {
	return c.translate(ctx, cfg, request, onDelta)
}

func (c *CodexClient) translate(ctx context.Context, cfg domain.LLMConfig, request domain.TranslateRequest, onDelta func(string)) (string, error) {
	sysPrompt, userPrompt, err := buildTranslatePrompt(request)
	if err != nil {
		return "", err
	}
	return c.runText(ctx, cfg, sysPrompt, userPrompt, onDelta)
}

// Complete runs a general non-streaming text completion over an isolated thread.
func (c *CodexClient) Complete(ctx context.Context, cfg domain.LLMConfig, request domain.CompletionRequest) (string, error) {
	sysPrompt, userPrompt, err := buildCompletionPrompt(request)
	if err != nil {
		return "", err
	}
	return c.runText(ctx, cfg, sysPrompt, userPrompt, nil)
}

// TestConnection verifies binary presence, authentication, and strict isolation
// by opening an empty-tool isolated thread and running a minimal turn.
func (c *CodexClient) TestConnection(ctx context.Context, cfg domain.LLMConfig) error {
	_, err := c.runText(ctx, cfg, "Reply with OK.", "Reply with OK.", nil)
	return err
}

// ListModels probes the local Codex app-server and returns its filtered
// text-capable models (with the active/recommended model first) without
// triggering an inference turn.
func (c *CodexClient) ListModels(ctx context.Context, cfg domain.LLMConfig) ([]string, error) {
	cat, err := c.ProbeCatalog(ctx, cfg)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(cat.Models)+1)
	seen := make(map[string]bool, len(cat.Models)+1)
	if sel := strings.TrimSpace(cat.SelectedModel); sel != "" {
		out = append(out, sel)
		seen[strings.ToLower(sel)] = true
	}
	for _, m := range cat.Models {
		id := strings.TrimSpace(m.ID)
		if id == "" || seen[strings.ToLower(id)] {
			continue
		}
		seen[strings.ToLower(id)] = true
		out = append(out, id)
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

// ProbeCatalog returns the filtered text-capable Codex model catalog evaluated
// against optional explicit Model/ReasoningEffort overrides in cfg.
func (c *CodexClient) ProbeCatalog(ctx context.Context, cfg domain.LLMConfig) (codexrpc.ModelCatalog, error) {
	if c == nil || c.pool == nil {
		return codexrpc.ModelCatalog{}, codexrpc.ErrCodexUnavailable
	}
	callCtx, cancel := withDefaultTimeout(ctx, defaultNonStreamTimeout)
	defer cancel()
	model, effort := codexOverrides(cfg)
	return c.pool.ProbeCatalogWith(callCtx, model, effort)
}

func codexOverrides(cfg domain.LLMConfig) (model, effort string) {
	model = strings.TrimSpace(cfg.Model)
	if strings.EqualFold(model, string(domain.LLMCodex)) {
		model = ""
	}
	effort = strings.TrimSpace(cfg.ReasoningEffort)
	if strings.EqualFold(effort, "auto") {
		effort = ""
	}
	return model, effort
}

func (c *CodexClient) runText(ctx context.Context, cfg domain.LLMConfig, baseInstructions, prompt string, onDelta func(string)) (string, error) {
	if c == nil || c.pool == nil {
		return "", codexrpc.ErrCodexUnavailable
	}
	callCtx, cancel := withDefaultTimeout(ctx, defaultNonStreamTimeout)
	defer cancel()

	model, effort := codexOverrides(cfg)
	thread, err := c.pool.OpenThread(callCtx, codexrpc.ThreadInit{
		BaseInstructions: baseInstructions,
		Tools:            []codexrpc.ToolSpec{}, // hard no-tools guarantee
		Model:            model,
		ReasoningEffort:  effort,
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

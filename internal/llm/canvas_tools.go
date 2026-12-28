package llm

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
)

// ErrToolsUnsupported indicates the configured endpoint rejected tool-calling
// parameters (HTTP 400/422 mentioning tools or tool_choice).
var ErrToolsUnsupported = errors.New("llm tools unsupported")

// ToolFunctionCall describes the function name and JSON arguments returned by
// an OpenAI-compatible Chat Completions tool call.
type ToolFunctionCall struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

// ToolCall describes a single tool invocation returned in an assistant message.
type ToolCall struct {
	ID       string           `json:"id"`
	Type     string           `json:"type"`
	Function ToolFunctionCall `json:"function"`
}

// ToolMessage is a message in a multi-turn Chat Completions tool conversation.
type ToolMessage struct {
	Role       string                   `json:"role"`
	Content    string                   `json:"content,omitempty"`
	Images     []domain.ImageAttachment `json:"-"`
	ToolCalls  []ToolCall               `json:"tool_calls,omitempty"`
	ToolCallID string                   `json:"tool_call_id,omitempty"`
	Name       string                   `json:"name,omitempty"`
}

// MarshalJSON encodes ToolMessage as standard OpenAI multimodal content parts
// when Images are attached.
func (m ToolMessage) MarshalJSON() ([]byte, error) {
	if len(m.Images) == 0 {
		type plain ToolMessage
		return json.Marshal(plain(m))
	}
	parts := make([]map[string]any, 0, len(m.Images)+1)
	parts = append(parts, map[string]any{"type": "text", "text": m.Content})
	for _, img := range m.Images {
		if len(img.Data) == 0 {
			continue
		}
		mime := img.MIME
		if mime == "" {
			mime = "image/jpeg"
		}
		parts = append(parts, map[string]any{
			"type":      "image_url",
			"image_url": map[string]string{"url": "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(img.Data)},
		})
	}
	return json.Marshal(struct {
		Role       string     `json:"role"`
		Content    any        `json:"content"`
		ToolCalls  []ToolCall `json:"tool_calls,omitempty"`
		ToolCallID string     `json:"tool_call_id,omitempty"`
		Name       string     `json:"name,omitempty"`
	}{
		Role:       m.Role,
		Content:    parts,
		ToolCalls:  m.ToolCalls,
		ToolCallID: m.ToolCallID,
		Name:       m.Name,
	})
}

// ToolFunctionDef describes a callable function tool schema.
type ToolFunctionDef struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Parameters  json.RawMessage `json:"parameters"`
}

// ToolDefinition wraps a function tool for OpenAI Chat Completions requests.
type ToolDefinition struct {
	Type     string          `json:"type"`
	Function ToolFunctionDef `json:"function"`
}

// ToolChatRequest configures a single Chat Completions request with tools.
type ToolChatRequest struct {
	Messages       []ToolMessage
	Tools          []ToolDefinition
	ToolChoice     any
	PromptCacheKey string
	Temperature    *float64
	MaxTokens      int
}

// ToolChatResponse returns the assistant reply and token usage from ChatTools.
type ToolChatResponse struct {
	Message      ToolMessage
	FinishReason string
	Usage        domain.LLMCallUsage
}

type toolChatPayload struct {
	Model          string           `json:"model"`
	Messages       []ToolMessage    `json:"messages"`
	Tools          []ToolDefinition `json:"tools,omitempty"`
	ToolChoice     any              `json:"tool_choice,omitempty"`
	Temperature    *float64         `json:"temperature,omitempty"`
	PromptCacheKey string           `json:"prompt_cache_key,omitempty"`
	MaxTokens      int              `json:"max_tokens,omitempty"`
}

type toolChatAPIResponse struct {
	chatMetrics
	Choices []struct {
		Message      ToolMessage `json:"message"`
		FinishReason string      `json:"finish_reason"`
	} `json:"choices"`
	Error *apiErrorPayload `json:"error,omitempty"`
}

func isToolsUnsupportedError(lower string) bool {
	return strings.Contains(lower, "tool_choice") ||
		strings.Contains(lower, "tools is not supported") ||
		strings.Contains(lower, "does not support tool") ||
		strings.Contains(lower, "does not support function") ||
		strings.Contains(lower, "unknown parameter: 'tools'") ||
		strings.Contains(lower, `unknown parameter: "tools"`) ||
		strings.Contains(lower, "unrecognized request argument supplied: tools") ||
		strings.Contains(lower, "extra inputs are not permitted") && strings.Contains(lower, "tools")
}

// ChatTools sends a single non-streaming OpenAI-compatible Chat Completions
// request with tool definitions, reusing credential resolution, /v1 fallback,
// prompt_cache_key auto-degradation, and usage emission.
func (c *OpenAIClient) ChatTools(ctx context.Context, config domain.LLMConfig, req ToolChatRequest) (outResp ToolChatResponse, outErr error) {
	if anthropic(config) {
		return ToolChatResponse{}, ErrToolsUnsupported
	}
	startedAt := time.Now()
	if strings.TrimSpace(config.Model) == "" {
		config.Model = config.CachedModel
	}
	baseURL, apiKey, err := c.prepareConfig(ctx, config, true)
	if err != nil {
		return ToolChatResponse{}, err
	}

	callCtx, cancel := withDefaultTimeout(ctx, defaultNonStreamTimeout)
	defer cancel()

	payload := toolChatPayload{
		Model:          strings.TrimSpace(config.Model),
		Messages:       req.Messages,
		Tools:          req.Tools,
		ToolChoice:     req.ToolChoice,
		Temperature:    req.Temperature,
		PromptCacheKey: strings.TrimSpace(req.PromptCacheKey),
		MaxTokens:      req.MaxTokens,
	}
	if payload.PromptCacheKey != "" && c.promptCacheKeyUnsupported(baseURL, payload.Model) {
		payload.PromptCacheKey = ""
	}

	send := func() (*http.Response, error) {
		bodyBytes, err := json.Marshal(payload)
		if err != nil {
			return nil, err
		}
		return c.doWithV1Fallback(callCtx, config, http.MethodPost, baseURL, "/chat/completions", "application/json", apiKey, bodyBytes)
	}

	resp, err := send()
	if err == nil && payload.PromptCacheKey != "" && (resp.StatusCode == http.StatusBadRequest || resp.StatusCode == http.StatusUnprocessableEntity) {
		errSnippet := readBoundedErrorSnippet(resp.Body)
		_ = resp.Body.Close()
		lowerErr := strings.ToLower(errSnippet)
		cacheKeyErr := isPromptCacheKeyError(lowerErr)
		if isToolsUnsupportedError(lowerErr) && !cacheKeyErr {
			msg := redactSecret(strings.TrimSpace(errSnippet), apiKey)
			if msg == "" {
				msg = http.StatusText(resp.StatusCode)
			}
			return ToolChatResponse{}, fmt.Errorf("%w: HTTP %d: %s", ErrToolsUnsupported, resp.StatusCode, msg)
		}
		payload.PromptCacheKey = ""
		if cacheKeyErr {
			c.markPromptCacheKeyUnsupported(baseURL, payload.Model)
		}
		resp, err = send()
		if err == nil && resp.StatusCode >= 200 && resp.StatusCode < 300 {
			c.markPromptCacheKeyUnsupported(baseURL, payload.Model)
		}
	}
	if err != nil {
		return ToolChatResponse{}, redactErr(err, apiKey)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBodyBytes))
		if resp.StatusCode == http.StatusBadRequest || resp.StatusCode == http.StatusUnprocessableEntity {
			if isToolsUnsupportedError(strings.ToLower(string(body))) {
				msg := redactSecret(strings.TrimSpace(string(body)), apiKey)
				if msg == "" {
					msg = http.StatusText(resp.StatusCode)
				}
				return ToolChatResponse{}, fmt.Errorf("%w: HTTP %d: %s", ErrToolsUnsupported, resp.StatusCode, msg)
			}
		}
		var env apiErrorEnvelope
		if len(body) > 0 && json.Unmarshal(body, &env) == nil && env.Error != nil {
			return ToolChatResponse{}, mapAPIError(resp.StatusCode, env.Error, apiKey)
		}
		msg := redactSecret(strings.TrimSpace(string(body)), apiKey)
		if msg == "" {
			msg = http.StatusText(resp.StatusCode)
		}
		return ToolChatResponse{}, mapStatusErr(resp.StatusCode, msg)
	}

	call := domain.LLMCallUsage{Provider: config.Provider, Model: payload.Model}
	defer func() {
		if outErr != nil && call.InputTokens == 0 && call.OutputTokens == 0 && call.CacheReadTokens == 0 && call.CacheWriteTokens == 0 {
			return
		}
		call.DurationMS = time.Since(startedAt).Milliseconds()
		call.TokensPerSec = domain.TokenRate(call.OutputTokens, call.DurationMS)
		outResp.Usage = call
		domain.EmitLLMUsage(ctx, call)
	}()

	var decoded toolChatAPIResponse
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&decoded); err != nil {
		if callCtx.Err() != nil {
			return ToolChatResponse{}, callCtx.Err()
		}
		return ToolChatResponse{}, fmt.Errorf("%w: decode tool chat response: %s", ErrUpstream, redactSecret(err.Error(), apiKey))
	}
	if decoded.Error != nil {
		return ToolChatResponse{}, mapAPIError(resp.StatusCode, decoded.Error, apiKey)
	}
	decoded.capture(&call)
	if len(decoded.Choices) == 0 {
		return ToolChatResponse{}, fmt.Errorf("%w: empty choices in tool chat response", ErrUpstream)
	}
	choice := decoded.Choices[0]
	msg := choice.Message
	if msg.Role == "" {
		msg.Role = "assistant"
	}
	msg.Content = cleanThinking(msg.Content)
	return ToolChatResponse{
		Message:      msg,
		FinishReason: choice.FinishReason,
		Usage:        call,
	}, nil
}

package llm

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/ybbapp/mypeless/internal/domain"
)

type staticSecrets struct {
	values map[string][]byte
}

func (s staticSecrets) Get(_ context.Context, key string) ([]byte, error) {
	v, ok := s.values[key]
	if !ok {
		return nil, domain.ErrNotFound
	}
	return v, nil
}
func (s staticSecrets) Set(context.Context, string, []byte) error { return nil }
func (s staticSecrets) Delete(context.Context, string) error      { return nil }

func TestChatToolsRoundTripAndUsage(t *testing.T) {
	var seenAuth string
	var seenCacheKey string
	var seenToolCount int
	var seenThinking any

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
		seenAuth = r.Header.Get("Authorization")
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatalf("decode request: %v", err)
		}
		if k, ok := body["prompt_cache_key"].(string); ok {
			seenCacheKey = k
		}
		if tools, ok := body["tools"].([]any); ok {
			seenToolCount = len(tools)
		}
		if tpl, ok := body["chat_template_kwargs"].(map[string]any); ok {
			seenThinking = tpl["enable_thinking"]
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"model": "qwen-test",
			"choices": [{
				"finish_reason": "tool_calls",
				"message": {
					"role": "assistant",
					"content": "",
					"tool_calls": [{
						"id": "call_1",
						"type": "function",
						"function": {
							"name": "subtitle_patch",
							"arguments": "{\"ops\":[{\"seg_id\":\"s1\",\"op\":\"replace\",\"display_text\":\"你好\"}]}"
						}
					}]
				}
			}],
			"usage": {
				"prompt_tokens": 120,
				"completion_tokens": 25,
				"prompt_tokens_details": {"cached_tokens": 90}
			}
		}`))
	}))
	defer srv.Close()

	client := NewOpenAIClient(staticSecrets{values: map[string][]byte{"k": []byte("sk-test-secret")}})
	var observed []domain.LLMCallUsage
	ctx := domain.WithLLMUsageObserver(t.Context(), func(u domain.LLMCallUsage) {
		observed = append(observed, u)
	})

	resp, err := client.ChatTools(ctx, domain.LLMConfig{
		Provider:      "omlx",
		BaseURL:       srv.URL + "/v1",
		Model:         "qwen-test",
		CredentialKey: "k",
	}, ToolChatRequest{
		PromptCacheKey: "mypeless:canvas:v1:abc",
		Messages:       []ToolMessage{{Role: "user", Content: "hi"}},
		Tools: []ToolDefinition{{
			Type: "function",
			Function: ToolFunctionDef{
				Name:       "subtitle_patch",
				Parameters: json.RawMessage(`{"type":"object"}`),
			},
		}},
		ToolChoice: "auto",
	})
	if err != nil {
		t.Fatalf("ChatTools failed: %v", err)
	}
	if seenAuth != "Bearer sk-test-secret" {
		t.Fatalf("unexpected auth header: %q", seenAuth)
	}
	if seenCacheKey != "mypeless:canvas:v1:abc" {
		t.Fatalf("expected prompt_cache_key, got %q", seenCacheKey)
	}
	if seenToolCount != 1 {
		t.Fatalf("expected 1 tool, got %d", seenToolCount)
	}
	if seenThinking != false {
		t.Fatalf("expected omlx enable_thinking=false, got %v", seenThinking)
	}
	if len(resp.Message.ToolCalls) != 1 || resp.Message.ToolCalls[0].Function.Name != "subtitle_patch" {
		t.Fatalf("unexpected tool calls: %+v", resp.Message.ToolCalls)
	}
	if len(observed) != 1 || observed[0].InputTokens != 120 || observed[0].CacheReadTokens != 90 || observed[0].OutputTokens != 25 {
		t.Fatalf("unexpected usage emission: %+v", observed)
	}
}

func TestChatToolsPromptCacheKeyAutoDegrade(t *testing.T) {
	var attempts atomic.Int32
	var thirdHadKey bool

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := attempts.Add(1)
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		_, hasKey := body["prompt_cache_key"]
		if n == 1 {
			if !hasKey {
				t.Errorf("attempt 1 should include prompt_cache_key")
			}
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"message":"Unknown parameter: 'prompt_cache_key'"}}`))
			return
		}
		if n == 3 {
			thirdHadKey = hasKey
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"ok"}}]}`))
	}))
	defer srv.Close()

	client := NewOpenAIClient(nil)
	cfg := domain.LLMConfig{Provider: "openai", BaseURL: srv.URL + "/v1", Model: "m1"}
	req := ToolChatRequest{
		PromptCacheKey: "k1",
		Messages:       []ToolMessage{{Role: "user", Content: "ping"}},
	}

	if _, err := client.ChatTools(t.Context(), cfg, req); err != nil {
		t.Fatalf("first call should succeed after fallback: %v", err)
	}
	if attempts.Load() != 2 {
		t.Fatalf("expected 2 attempts on first call, got %d", attempts.Load())
	}
	if _, err := client.ChatTools(t.Context(), cfg, req); err != nil {
		t.Fatalf("second call failed: %v", err)
	}
	if attempts.Load() != 3 {
		t.Fatalf("expected remembered fallback (3 total attempts), got %d", attempts.Load())
	}
	if thirdHadKey {
		t.Fatalf("expected third request to omit prompt_cache_key")
	}
}

func TestChatToolsUnsupportedError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnprocessableEntity)
		_, _ = w.Write([]byte(`{"error":{"message":"This model does not support tool_choice or tools"}}`))
	}))
	defer srv.Close()

	client := NewOpenAIClient(nil)
	_, err := client.ChatTools(t.Context(), domain.LLMConfig{
		Provider: "custom",
		BaseURL:  srv.URL + "/v1",
		Model:    "legacy-model",
	}, ToolChatRequest{
		PromptCacheKey: "k1",
		Messages:       []ToolMessage{{Role: "user", Content: "hi"}},
		Tools: []ToolDefinition{{
			Type:     "function",
			Function: ToolFunctionDef{Name: "subtitle_patch", Parameters: json.RawMessage(`{}`)},
		}},
	})
	if !errors.Is(err, ErrToolsUnsupported) {
		t.Fatalf("expected ErrToolsUnsupported, got %v", err)
	}
	if !strings.Contains(err.Error(), "422") {
		t.Fatalf("expected status 422 in error, got %v", err)
	}
}

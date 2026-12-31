package llm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
)

func TestRouterIMEPredictSkipsCodex(t *testing.T) {
	codexClient, pool := newFakeCodexClient(t)
	defer pool.Close()

	var httpCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		httpCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"今天晚上去哪儿吃饭"}}]}`)
	}))
	defer srv.Close()

	openaiClient := NewOpenAIClient(nil, WithHTTPClient(srv.Client()))
	router := NewRouterClient(openaiClient, codexClient)

	req := domain.IMEPredictRequest{
		RawPinyin: "jintianwanshangqunachifan",
		TopLocal:  []string{"今天晚上去哪吃饭"},
	}

	// Codex-only config: CanIMEPredict must be false and PredictIMECandidate must skip without touching Codex or HTTP.
	codexOnly := domain.Settings{
		LLM: domain.LLMConfig{Provider: string(domain.LLMCodex)},
	}
	if router.CanIMEPredict(codexOnly) {
		t.Fatal("CanIMEPredict = true for Codex-only config, want false")
	}
	if _, err := router.PredictIMECandidate(t.Context(), codexOnly, req); !errors.Is(err, domain.ErrIMEPredictSkipped) {
		t.Fatalf("PredictIMECandidate err = %v, want ErrIMEPredictSkipped", err)
	}
	if httpCalls.Load() != 0 {
		t.Fatalf("unexpected HTTP calls = %d", httpCalls.Load())
	}

	// Codex primary + fast HTTP fallback: must skip Codex and call the fast HTTP fallback.
	codexWithFallback := domain.Settings{
		LLM: domain.LLMConfig{
			Provider: string(domain.LLMCodex),
			Fallbacks: []domain.LLMConfig{
				{Provider: "custom", BaseURL: srv.URL, Model: "gpt-4.1-nano"},
			},
		},
	}
	if !router.CanIMEPredict(codexWithFallback) {
		t.Fatal("CanIMEPredict = false when fast non-Codex fallback exists, want true")
	}
	got, err := router.PredictIMECandidate(t.Context(), codexWithFallback, req)
	if err != nil {
		t.Fatalf("PredictIMECandidate failed: %v", err)
	}
	if got != "今天晚上去哪儿吃饭" {
		t.Fatalf("got %q, want %q", got, "今天晚上去哪儿吃饭")
	}
	if httpCalls.Load() != 1 {
		t.Fatalf("HTTP calls = %d, want 1", httpCalls.Load())
	}
}

func TestRouterIMEPredictSkipsSlowReasoningModels(t *testing.T) {
	var httpCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		httpCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"今天晚上去哪儿吃饭"}}]}`)
	}))
	defer srv.Close()

	openaiClient := NewOpenAIClient(nil, WithHTTPClient(srv.Client()))
	router := NewRouterClient(openaiClient, nil)

	slowModels := []string{
		"o1",
		"o1-mini",
		"o1-preview",
		"openai/o1-pro",
		"o3",
		"o3-mini",
		"openai/o3-2025-04-16",
		"deepseek-reasoner",
		"deepseek/deepseek-reasoner",
		"qwq",
		"qwq-32b",
		"qwen/qwq-32b-preview",
		"qwq:32b",
		"claude-3.7-sonnet-thinking",
		"gemini-2.0-flash-thinking-exp",
	}
	req := domain.IMEPredictRequest{RawPinyin: "jintianwanshang"}

	for _, model := range slowModels {
		t.Run("skip/"+model, func(t *testing.T) {
			cfg := domain.Settings{
				LLM: domain.LLMConfig{Provider: "custom", BaseURL: srv.URL, Model: model},
			}
			if router.CanIMEPredict(cfg) {
				t.Fatalf("CanIMEPredict(%q) = true, want false", model)
			}
			if openaiClient.CanIMEPredict(cfg) {
				t.Fatalf("OpenAIClient.CanIMEPredict(%q) = true, want false", model)
			}
			if _, err := router.PredictIMECandidate(t.Context(), cfg, req); !errors.Is(err, domain.ErrIMEPredictSkipped) {
				t.Fatalf("PredictIMECandidate(%q) err = %v, want ErrIMEPredictSkipped", model, err)
			}
		})
	}
	if httpCalls.Load() != 0 {
		t.Fatalf("slow reasoning models triggered %d HTTP calls, want 0", httpCalls.Load())
	}

	// Fast models (including ones with "o" in name like gpt-4o-mini) must be allowed.
	fastModels := []string{
		"gpt-4o-mini",
		"gpt-4.1-nano",
		"gemini-2.5-flash-lite",
		"deepseek-chat",
		"qwen-turbo",
		"qwen3-8b",
	}
	for _, model := range fastModels {
		cfg := domain.Settings{
			LLM: domain.LLMConfig{Provider: "custom", BaseURL: srv.URL, Model: model},
		}
		if !router.CanIMEPredict(cfg) {
			t.Fatalf("CanIMEPredict(%q) = false, want true", model)
		}
	}

	// Slow reasoning primary + fast fallback should skip primary and hit fallback.
	var seenModel string
	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body chatCompletionRequest
		_ = json.NewDecoder(r.Body).Decode(&body)
		seenModel = body.Model
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"今天晚上"}}]}`)
	}))
	defer srv2.Close()

	router2 := NewRouterClient(NewOpenAIClient(nil, WithHTTPClient(srv2.Client())), nil)
	mixed := domain.Settings{
		LLM: domain.LLMConfig{
			Provider: "custom",
			BaseURL:  srv2.URL,
			Model:    "deepseek-reasoner",
			Fallbacks: []domain.LLMConfig{
				{Provider: "custom", BaseURL: srv2.URL, Model: "deepseek-chat"},
			},
		},
	}
	got, err := router2.PredictIMECandidate(t.Context(), mixed, req)
	if err != nil {
		t.Fatalf("PredictIMECandidate mixed failed: %v", err)
	}
	if got != "今天晚上" || seenModel != "deepseek-chat" {
		t.Fatalf("got=(%q, model=%q), want (今天晚上, deepseek-chat)", got, seenModel)
	}
}

func TestRouterIMEPredictPromptShapeAndKVSettings(t *testing.T) {
	var captured chatCompletionRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/chat/completions" {
			t.Errorf("unexpected path %q", r.URL.Path)
		}
		if err := json.NewDecoder(r.Body).Decode(&captured); err != nil {
			t.Errorf("decode body: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"今天晚上去哪儿吃饭"}}]}`)
	}))
	defer srv.Close()

	router := NewRouterClient(NewOpenAIClient(nil, WithHTTPClient(srv.Client())), nil)
	cfg := domain.Settings{
		Providers: []domain.ProviderProfile{
			{
				ID:              "local-fast",
				Name:            "Local Fast",
				Protocol:        domain.ProtocolOpenAICompatible,
				BaseURL:         srv.URL,
				Capabilities:    []string{"llm"},
				Enabled:         true,
				RequiresAPIKey:  false,
				DefaultLLMModel: "qwen-turbo",
			},
		},
		LLM: domain.LLMConfig{ProviderID: "local-fast"},
	}

	if !router.CanIMEPredict(cfg) {
		t.Fatal("CanIMEPredict = false for ProviderProfile config, want true")
	}

	req := domain.IMEPredictRequest{
		RawPinyin:      "jintianwanshangqunachifan",
		SelectedPrefix: "好的",
		TopLocal:       []string{"今天晚上去哪吃饭", "今天晚上去哪儿吃饭", "今天晚上去拿吃饭"},
		ContextBefore:  "刚开完会，",
	}
	got, err := router.PredictIMECandidate(t.Context(), cfg, req)
	if err != nil {
		t.Fatalf("PredictIMECandidate failed: %v", err)
	}
	if got != "今天晚上去哪儿吃饭" {
		t.Fatalf("got %q, want %q", got, "今天晚上去哪儿吃饭")
	}
	if captured.Model != "qwen-turbo" {
		t.Fatalf("model = %q, want qwen-turbo", captured.Model)
	}
	if captured.PromptCacheKey != "ime-predict-v1" {
		t.Fatalf("prompt_cache_key = %q, want ime-predict-v1", captured.PromptCacheKey)
	}
	if captured.Temperature == nil || *captured.Temperature != 0 {
		t.Fatalf("temperature = %v, want 0", captured.Temperature)
	}
	if captured.MaxTokens != 48 {
		t.Fatalf("max_tokens = %d, want 48", captured.MaxTokens)
	}
	if len(captured.Messages) != 2 || captured.Messages[0].Role != "system" || captured.Messages[1].Role != "user" {
		t.Fatalf("unexpected messages: %+v", captured.Messages)
	}
	if !strings.Contains(captured.Messages[0].Content, "KEEP") {
		t.Fatalf("system prompt missing KEEP instruction: %q", captured.Messages[0].Content)
	}
	userMsg := captured.Messages[1].Content
	for _, want := range []string{"ctx: 刚开完会，", "pre: 好的", "py: jintianwanshangqunachifan", "1: 今天晚上去哪吃饭", "2: 今天晚上去哪儿吃饭", "3: 今天晚上去拿吃饭"} {
		if !strings.Contains(userMsg, want) {
			t.Fatalf("user prompt missing %q:\n%s", want, userMsg)
		}
	}
}

func TestRouterIMEPredictFailoverAndTimeoutStop(t *testing.T) {
	var primaryCalls, fallbackCalls atomic.Int32
	primarySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		primaryCalls.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
		fmt.Fprint(w, `{"error":{"message":"overloaded"}}`)
	}))
	defer primarySrv.Close()

	fallbackSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fallbackCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"明天下午开会"}}]}`)
	}))
	defer fallbackSrv.Close()

	now := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	router := NewRouterClient(
		NewOpenAIClient(nil, WithHTTPClient(primarySrv.Client()), WithClock(func() time.Time { return now })),
		nil,
		WithRouterClock(func() time.Time { return now }),
	)
	cfg := domain.Settings{
		LLM: domain.LLMConfig{
			Provider: "custom",
			BaseURL:  primarySrv.URL,
			Model:    "fast-a",
			Fallbacks: []domain.LLMConfig{
				{Provider: "custom", BaseURL: fallbackSrv.URL, Model: "fast-b"},
			},
		},
	}

	got, err := router.PredictIMECandidate(t.Context(), cfg, domain.IMEPredictRequest{RawPinyin: "mingtianxiawukaihui"})
	if err != nil {
		t.Fatalf("PredictIMECandidate failover failed: %v", err)
	}
	if got != "明天下午开会" {
		t.Fatalf("got %q, want 明天下午开会", got)
	}
	if primaryCalls.Load() != 1 || fallbackCalls.Load() != 1 {
		t.Fatalf("calls primary=%d fallback=%d, want 1/1", primaryCalls.Load(), fallbackCalls.Load())
	}

	// On deadline exceeded, must NOT try the fallback after ctx expired.
	slowSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(2 * time.Second):
		}
	}))
	defer slowSrv.Close()

	var afterTimeoutCalls atomic.Int32
	secondSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		afterTimeoutCalls.Add(1)
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"不应调用"}}]}`)
	}))
	defer secondSrv.Close()

	routerSlow := NewRouterClient(NewOpenAIClient(nil, WithHTTPClient(slowSrv.Client())), nil)
	slowCfg := domain.Settings{
		LLM: domain.LLMConfig{
			Provider: "custom",
			BaseURL:  slowSrv.URL,
			Model:    "slow-a",
			Fallbacks: []domain.LLMConfig{
				{Provider: "custom", BaseURL: secondSrv.URL, Model: "fast-b"},
			},
		},
	}
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	_, err = routerSlow.PredictIMECandidate(ctx, slowCfg, domain.IMEPredictRequest{RawPinyin: "mingtianxiawukaihui"})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want context.DeadlineExceeded", err)
	}
	if afterTimeoutCalls.Load() != 0 {
		t.Fatalf("fallback called %d times after context timeout, want 0", afterTimeoutCalls.Load())
	}
}

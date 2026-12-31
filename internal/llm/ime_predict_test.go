package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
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

func TestStrictLoopbackURLGuard(t *testing.T) {
	allowed := []string{
		"http://127.0.0.1:8000/v1",
		"http://localhost:11434/v1",
		"http://LOCALHOST:8000/v1",
		"http://[::1]:8000/v1",
		"https://127.0.0.1:8443/v1",
		"http://127.0.1.1:8000",
	}
	for _, u := range allowed {
		if !isStrictLoopbackURL(u) {
			t.Fatalf("isStrictLoopbackURL(%q) = false, want true", u)
		}
	}

	rejected := []string{
		"",
		"http://192.168.1.10:8000/v1",
		"http://10.0.0.5:8000/v1",
		"http://172.16.0.2:8000/v1",
		"http://0.0.0.0:8000/v1",
		"http://elo.local:8000/v1",
		"https://api.openai.com/v1",
		"http://user:pass@127.0.0.1:8000/v1",
		"file:///etc/passwd",
		"ftp://127.0.0.1:8000/v1",
		"http://[fe80::1]:8000/v1",
	}
	for _, u := range rejected {
		if isStrictLoopbackURL(u) {
			t.Fatalf("isStrictLoopbackURL(%q) = true, want false", u)
		}
	}

	// Non-loopback endpoints must NEVER trigger any HTTP request.
	var dialed atomic.Int32
	blockingClient := &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			dialed.Add(1)
			return nil, fmt.Errorf("unexpected outbound probe to %s", req.URL.String())
		}),
	}
	openai := NewOpenAIClient(
		nil,
		WithHTTPClient(blockingClient),
		withLocalIMEProbeEndpoints(
			localIMEProbeTarget{BaseURL: "http://192.168.1.50:8000/v1", Provider: "omlx"},
			localIMEProbeTarget{BaseURL: "https://api.openai.com/v1", Provider: "openai"},
			localIMEProbeTarget{BaseURL: "http://0.0.0.0:8000/v1", Provider: "omlx"},
		),
	)
	router := NewRouterClient(openai, nil)
	codexCfg := domain.Settings{
		LLM: domain.LLMConfig{Provider: string(domain.LLMCodex)},
		STT: domain.STTConfig{Provider: domain.STTOpenAI, BaseURL: "http://192.168.1.99:8000/v1"},
	}
	if router.CanIMEPredict(codexCfg) {
		t.Fatal("CanIMEPredict = true for non-loopback endpoints, want false")
	}
	if _, err := router.PredictIMECandidate(t.Context(), codexCfg, domain.IMEPredictRequest{RawPinyin: "jintianwanshang"}); !errors.Is(err, domain.ErrIMEPredictSkipped) {
		t.Fatalf("PredictIMECandidate err = %v, want ErrIMEPredictSkipped", err)
	}
	if dialed.Load() != 0 {
		t.Fatalf("non-loopback endpoints triggered %d outbound requests, want 0", dialed.Load())
	}
}

func TestLocalIMEPredictDiscoveryFromSTTLoopbackAndTemplateKwargsRetry(t *testing.T) {
	var attempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/v1/models" {
			fmt.Fprint(w, `{"data":[{"id":"Qwen3.5-2B-4bit","model_type":"vlm"}]}`)
			return
		}
		n := attempts.Add(1)
		rawBytes, _ := io.ReadAll(r.Body)
		if n == 1 && strings.Contains(string(rawBytes), "chat_template_kwargs") {
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, `{"error":{"message":"unknown field: chat_template_kwargs"}}`)
			return
		}
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"明天下午三点开会"}}]}`)
	}))
	defer srv.Close()

	// No endpointsOverride: discovers directly from cfg.STT loopback BaseURL!
	openai := NewOpenAIClient(nil, WithHTTPClient(srv.Client()))
	router := NewRouterClient(openai, nil)
	cfg := domain.Settings{
		LLM: domain.LLMConfig{Provider: string(domain.LLMCodex)},
		STT: domain.STTConfig{Provider: domain.STTOpenAI, BaseURL: srv.URL + "/v1"},
	}

	if !router.WarmIMEPredict(t.Context(), cfg) {
		t.Fatal("WarmIMEPredict = false for STT loopback endpoint, want true")
	}
	if !router.CanIMEPredict(cfg) {
		t.Fatal("CanIMEPredict = false after WarmIMEPredict, want true")
	}
	got, err := router.PredictIMECandidate(t.Context(), cfg, domain.IMEPredictRequest{RawPinyin: "mingtianxiawusandiankaihui"})
	if err != nil {
		t.Fatalf("PredictIMECandidate failed: %v", err)
	}
	if got != "明天下午三点开会" {
		t.Fatalf("got %q, want 明天下午三点开会", got)
	}
	if attempts.Load() != 2 {
		t.Fatalf("expected retry stripping chat_template_kwargs (2 attempts), got %d", attempts.Load())
	}
}

func TestLocalIMEPredictDiscoverySelectsBestSmallModelAndAuth(t *testing.T) {
	keyDir := t.TempDir()
	keyPath := filepath.Join(keyDir, ".api_key")
	secretKey := "omlx-test-secret-do-not-log"
	if err := os.WriteFile(keyPath, []byte(secretKey+"\n"), 0o600); err != nil {
		t.Fatalf("WriteFile key: %v", err)
	}

	var (
		modelsCalls atomic.Int32
		chatCalls   atomic.Int32
		seenModel   string
		seenAuth    string
		seenRawBody map[string]any
		mu          sync.Mutex
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+secretKey {
			w.WriteHeader(http.StatusUnauthorized)
			fmt.Fprint(w, `{"error":{"message":"API key required"}}`)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/models":
			modelsCalls.Add(1)
			fmt.Fprint(w, `{"object":"list","data":[
				{"id":"Fun-ASR-Nano-2512-8bit","model_type":"llm"},
				{"id":"GLM-ASR-Nano-2512-8bit","model_type":"audio_stt"},
				{"id":"Qwen3-ASR-1.7B-4bit","model_type":"audio_stt"},
				{"id":"SenseVoiceSmall","model_type":"audio_stt"},
				{"id":"whisper-large-v3-turbo","model_type":"audio_stt"},
				{"id":"Qwen4-35B-A3B-oQ3e-mtp","model_type":"vlm"},
				{"id":"Qwen2.5-VL-3B-Instruct","model_type":"vlm"},
				{"id":"bge-m3-embed","model_type":"embedding"},
				{"id":"deepseek-r1-distill-qwen-7b","model_type":"llm"},
				{"id":"Qwen3.5-0.8B-4bit","model_type":"vlm"},
				{"id":"Qwen3.5-4B-MLX-4bit","model_type":"vlm"},
				{"id":"Qwen3.5-2B-4bit","model_type":"vlm"},
				{"id":"Inkling-2-Mini-oQ4e-mtp","model_type":"vlm"}
			]}`)
		case "/v1/chat/completions":
			chatCalls.Add(1)
			rawBytes, _ := io.ReadAll(r.Body)
			var body map[string]any
			_ = json.Unmarshal(rawBytes, &body)
			mu.Lock()
			seenAuth = r.Header.Get("Authorization")
			seenRawBody = body
			if m, ok := body["model"].(string); ok {
				seenModel = m
			}
			mu.Unlock()
			fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"今天晚上去哪儿吃饭"}}]}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	var logBuf bytes.Buffer
	prevOut := log.Writer()
	log.SetOutput(&logBuf)
	defer log.SetOutput(prevOut)

	codexClient, pool := newFakeCodexClient(t)
	defer pool.Close()

	openai := NewOpenAIClient(
		nil,
		WithHTTPClient(srv.Client()),
		withLocalIMEProbeEndpoints(localIMEProbeTarget{
			BaseURL:        srv.URL + "/v1",
			Provider:       "omlx",
			APIKeyFile:     keyPath,
			FallbackNoAuth: true,
		}),
	)
	router := NewRouterClient(openai, codexClient)

	codexOnly := domain.Settings{
		LLM: domain.LLMConfig{Provider: string(domain.LLMCodex)},
	}
	if !router.CanIMEPredict(codexOnly) {
		t.Fatal("CanIMEPredict = false when local oMLX has Qwen3.5-2B-4bit, want true")
	}

	req := domain.IMEPredictRequest{
		RawPinyin: "jintianwanshangqunachifan",
		TopLocal:  []string{"今天晚上去哪吃饭"},
	}
	got, err := router.PredictIMECandidate(t.Context(), codexOnly, req)
	if err != nil {
		t.Fatalf("PredictIMECandidate failed: %v", err)
	}
	if got != "今天晚上去哪儿吃饭" {
		t.Fatalf("got %q, want 今天晚上去哪儿吃饭", got)
	}

	mu.Lock()
	defer mu.Unlock()
	if seenModel != "Qwen3.5-2B-4bit" {
		t.Fatalf("selected model = %q, want Qwen3.5-2B-4bit", seenModel)
	}
	if seenAuth != "Bearer "+secretKey {
		t.Fatalf("authorization header mismatch")
	}
	kwargs, ok := seenRawBody["chat_template_kwargs"].(map[string]any)
	if !ok || kwargs["enable_thinking"] != false {
		t.Fatalf("chat_template_kwargs = %#v, want {enable_thinking: false}", seenRawBody["chat_template_kwargs"])
	}
	if modelsCalls.Load() != 1 || chatCalls.Load() != 1 {
		t.Fatalf("modelsCalls=%d chatCalls=%d, want 1/1", modelsCalls.Load(), chatCalls.Load())
	}
	if strings.Contains(logBuf.String(), secretKey) {
		t.Fatalf("API key leaked into logs!")
	}

	// On Unix, world/group-readable key file must be refused.
	if runtime.GOOS != "windows" {
		badKeyPath := filepath.Join(keyDir, ".bad_api_key")
		if err := os.WriteFile(badKeyPath, []byte(secretKey), 0o644); err != nil {
			t.Fatalf("WriteFile bad key: %v", err)
		}
		if got := readLocalAPIKeyFile(badKeyPath); got != "" {
			t.Fatalf("readLocalAPIKeyFile allowed mode 0644 file, want empty")
		}
	}
}

func TestLocalIMEPredictModelSelectionRules(t *testing.T) {
	tests := []struct {
		name    string
		entries []localModelEntry
		want    string
		wantOK  bool
	}{
		{
			name: "excludes ASR heavy thinking embed vision and prefers 2B over 4B and 0.8B",
			entries: []localModelEntry{
				{ID: "Fun-ASR-Nano-2512-8bit", ModelType: "llm"},
				{ID: "Qwen3-ASR-1.7B-4bit", ModelType: "audio_stt"},
				{ID: "Qwen4-35B-A3B-oQ3e-mtp", ModelType: "vlm"},
				{ID: "qwen2.5:14b"},
				{ID: "gemma3:12b"},
				{ID: "llama3.3:70b"},
				{ID: "qwq-32b"},
				{ID: "deepseek-reasoner"},
				{ID: "deepseek-r1:8b"},
				{ID: "qwen3-4b-thinking"},
				{ID: "nomic-embed-text"},
				{ID: "bge-reranker-v2"},
				{ID: "Qwen3.5-0.8B-4bit", ModelType: "vlm"},
				{ID: "Qwen3.5-4B-MLX-4bit", ModelType: "vlm"},
				{ID: "Qwen3.5-2B-4bit", ModelType: "vlm"},
			},
			want:   "Qwen3.5-2B-4bit",
			wantOK: true,
		},
		{
			name: "ollama tags match tier 1",
			entries: []localModelEntry{
				{ID: "llama3.2:3b"},
				{ID: "qwen3:1.7b"},
				{ID: "qwen2.5:3b"},
			},
			want:   "qwen3:1.7b",
			wantOK: true,
		},
		{
			name: "falls back to tier 2 small model when no qwen present",
			entries: []localModelEntry{
				{ID: "whisper-large-v3-turbo", ModelType: "audio_stt"},
				{ID: "Inkling-2-Mini-oQ4e-mtp", ModelType: "vlm"},
				{ID: "gemma-2-2b-it-4bit"},
			},
			want:   "gemma-2-2b-it-4bit",
			wantOK: true,
		},
		{
			name: "returns false when only ASR and oversized models exist",
			entries: []localModelEntry{
				{ID: "Fun-ASR-Nano-2512-8bit", ModelType: "llm"},
				{ID: "Qwen3-ASR-0.6B-8bit", ModelType: "audio_stt"},
				{ID: "Qwen4-35B-A3B-oQ3e-mtp", ModelType: "vlm"},
				{ID: "qwen2.5:32b"},
			},
			want:   "",
			wantOK: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := selectBestLocalIMEPredictModel(tc.entries)
			if ok != tc.wantOK || got != tc.want {
				t.Fatalf("selectBestLocalIMEPredictModel() = (%q, %v), want (%q, %v)", got, ok, tc.want, tc.wantOK)
			}
		})
	}
}

func TestIMEPredictDisablesThinkingAndPolishOmitsChatTemplateKwargs(t *testing.T) {
	var (
		mu          sync.Mutex
		rawPayloads []string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bodyBytes, _ := io.ReadAll(r.Body)
		mu.Lock()
		rawPayloads = append(rawPayloads, string(bodyBytes))
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"今天晚上去哪儿吃饭"}}]}`)
	}))
	defer srv.Close()

	client := NewOpenAIClient(nil, WithHTTPClient(srv.Client()))
	llmCfg := domain.LLMConfig{
		Provider: "custom",
		BaseURL:  srv.URL,
		Model:    "Qwen3.5-2B-4bit",
	}

	// 1. Regular Polish MUST omit chat_template_kwargs completely.
	if _, err := client.Polish(t.Context(), llmCfg, domain.PolishRequest{Text: "今天晚上去哪吃饭"}); err != nil {
		t.Fatalf("Polish failed: %v", err)
	}

	// 2. IME Predict MUST include chat_template_kwargs: {"enable_thinking": false}.
	settings := domain.Settings{LLM: llmCfg}
	if _, err := client.PredictIMECandidate(t.Context(), settings, domain.IMEPredictRequest{RawPinyin: "jintianwanshang"}); err != nil {
		t.Fatalf("PredictIMECandidate failed: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(rawPayloads) != 2 {
		t.Fatalf("captured %d payloads, want 2", len(rawPayloads))
	}
	if strings.Contains(rawPayloads[0], "chat_template_kwargs") {
		t.Fatalf("Polish JSON unexpectedly contained chat_template_kwargs: %s", rawPayloads[0])
	}
	var imeBody map[string]any
	if err := json.Unmarshal([]byte(rawPayloads[1]), &imeBody); err != nil {
		t.Fatalf("unmarshal IME body: %v", err)
	}
	kwargs, ok := imeBody["chat_template_kwargs"].(map[string]any)
	if !ok || kwargs["enable_thinking"] != false {
		t.Fatalf("IME predict body missing enable_thinking=false: %s", rawPayloads[1])
	}

	// 3. Verify remote Qwen3/Qwen3.5 model also sets enable_thinking=false, while remote non-Qwen does not.
	if !shouldDisableThinkingForIMEPredict(domain.LLMConfig{BaseURL: "https://api.example.com/v1", Model: "Qwen/Qwen3-8B"}) {
		t.Fatal("expected Qwen3 remote model to disable thinking")
	}
	if shouldDisableThinkingForIMEPredict(domain.LLMConfig{BaseURL: "https://api.example.com/v1", Model: "gpt-4.1-nano"}) {
		t.Fatal("expected remote gpt-4.1-nano not to set chat_template_kwargs")
	}
}

func TestLocalIMEPredictCacheTTLNegativeCacheAndNonBlocking(t *testing.T) {
	var (
		mu             sync.Mutex
		now            = time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
		serveFastModel = true
		blockProbe     = make(chan struct{})
		shouldBlock    atomic.Bool
		probeCalls     atomic.Int32
	)
	clock := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}
	advance := func(d time.Duration) {
		mu.Lock()
		now = now.Add(d)
		mu.Unlock()
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		probeCalls.Add(1)
		if shouldBlock.Load() {
			select {
			case <-blockProbe:
			case <-r.Context().Done():
				return
			}
		}
		w.Header().Set("Content-Type", "application/json")
		mu.Lock()
		fast := serveFastModel
		mu.Unlock()
		if fast {
			fmt.Fprint(w, `{"data":[{"id":"Qwen3.5-2B-4bit","model_type":"vlm"}]}`)
		} else {
			fmt.Fprint(w, `{"data":[{"id":"Fun-ASR-Nano-2512-8bit","model_type":"llm"}]}`)
		}
	}))
	defer srv.Close()

	client := NewOpenAIClient(
		nil,
		WithHTTPClient(srv.Client()),
		WithClock(clock),
		withLocalIMEProbeEndpoints(localIMEProbeTarget{BaseURL: srv.URL + "/v1", Provider: "omlx"}),
		withLocalIMEProbeTimings(250*time.Millisecond, 100*time.Millisecond),
	)
	codexOnly := domain.Settings{LLM: domain.LLMConfig{Provider: string(domain.LLMCodex)}}

	// 1. Positive cache hit for 60s without re-probing.
	if !client.CanIMEPredict(codexOnly) {
		t.Fatal("initial CanIMEPredict = false, want true")
	}
	if probeCalls.Load() != 1 {
		t.Fatalf("probeCalls = %d, want 1", probeCalls.Load())
	}
	advance(59 * time.Second)
	for i := 0; i < 5; i++ {
		if !client.CanIMEPredict(codexOnly) {
			t.Fatal("cached CanIMEPredict = false within 60s TTL, want true")
		}
	}
	if probeCalls.Load() != 1 {
		t.Fatalf("probeCalls within TTL = %d, want 1", probeCalls.Load())
	}

	// 2. Stale refresh after 60s MUST be non-blocking even if server stalls.
	mu.Lock()
	serveFastModel = false
	mu.Unlock()
	shouldBlock.Store(true)
	advance(2 * time.Second) // t = 61s (stale)

	started := time.Now()
	if !client.CanIMEPredict(codexOnly) {
		t.Fatal("stale-while-revalidate CanIMEPredict = false, want cached true immediately")
	}
	if elapsed := time.Since(started); elapsed > 50*time.Millisecond {
		t.Fatalf("stale CanIMEPredict blocked for %v, want non-blocking", elapsed)
	}
	close(blockProbe)

	// Wait for background refresh to finish and populate negative cache.
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if !client.CanIMEPredict(codexOnly) {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if client.CanIMEPredict(codexOnly) {
		t.Fatal("expected negative cache after refresh returned only ASR model")
	}
	callsAfterNegative := probeCalls.Load()

	// 3. Negative cache holds for 30s without re-probing.
	advance(25 * time.Second)
	if client.CanIMEPredict(codexOnly) {
		t.Fatal("expected negative cache hit at +25s")
	}
	if _, err := client.PredictIMECandidate(t.Context(), codexOnly, domain.IMEPredictRequest{RawPinyin: "jintianwanshang"}); !errors.Is(err, domain.ErrIMEPredictSkipped) {
		t.Fatalf("PredictIMECandidate during negative cache err = %v, want ErrIMEPredictSkipped", err)
	}
	if probeCalls.Load() != callsAfterNegative {
		t.Fatalf("negative cache re-probed early: before=%d after=%d", callsAfterNegative, probeCalls.Load())
	}

	// 4. Non-blocking when nothing is listening on loopback.
	deadClient := NewOpenAIClient(
		nil,
		withLocalIMEProbeEndpoints(localIMEProbeTarget{BaseURL: "http://127.0.0.1:1/v1", Provider: "omlx"}),
		withLocalIMEProbeTimings(200*time.Millisecond, 100*time.Millisecond),
	)
	startedDead := time.Now()
	if deadClient.CanIMEPredict(codexOnly) {
		t.Fatal("dead loopback CanIMEPredict = true, want false")
	}
	if elapsed := time.Since(startedDead); elapsed > 500*time.Millisecond {
		t.Fatalf("dead loopback CanIMEPredict took %v, expected quick return", elapsed)
	}
}

func TestPriority1TakesPrecedenceOverLocalDiscoveryAndFallsBackOnError(t *testing.T) {
	var (
		p1Calls    atomic.Int32
		localCalls atomic.Int32
		p1Fail     atomic.Bool
	)
	p1Srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p1Calls.Add(1)
		if p1Fail.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			fmt.Fprint(w, `{"error":{"message":"unavailable"}}`)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"来自优先云端模型"}}]}`)
	}))
	defer p1Srv.Close()

	localSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/v1/models" {
			fmt.Fprint(w, `{"data":[{"id":"Qwen3.5-2B-4bit","model_type":"vlm"}]}`)
			return
		}
		localCalls.Add(1)
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"来自本地回环模型"}}]}`)
	}))
	defer localSrv.Close()

	openai := NewOpenAIClient(
		nil,
		WithHTTPClient(p1Srv.Client()),
		withLocalIMEProbeEndpoints(localIMEProbeTarget{BaseURL: localSrv.URL + "/v1", Provider: "omlx"}),
	)
	router := NewRouterClient(openai, nil)

	cfg := domain.Settings{
		LLM: domain.LLMConfig{
			Provider: string(domain.LLMCodex),
			Fallbacks: []domain.LLMConfig{
				{Provider: "custom", BaseURL: p1Srv.URL, Model: "gpt-4.1-nano"},
			},
		},
	}

	req := domain.IMEPredictRequest{RawPinyin: "laiziyouxianyunduanmoxing"}

	// Priority 1 wins when healthy; local server is NOT called.
	got, err := router.PredictIMECandidate(t.Context(), cfg, req)
	if err != nil {
		t.Fatalf("Priority 1 predict failed: %v", err)
	}
	if got != "来自优先云端模型" {
		t.Fatalf("got %q, want 来自优先云端模型", got)
	}
	if p1Calls.Load() != 1 || localCalls.Load() != 0 {
		t.Fatalf("calls p1=%d local=%d, want 1/0", p1Calls.Load(), localCalls.Load())
	}

	// When Priority 1 fails with 503, falls back to Priority 2 local server.
	p1Fail.Store(true)
	got, err = router.PredictIMECandidate(t.Context(), cfg, req)
	if err != nil {
		t.Fatalf("Priority 2 fallback failed: %v", err)
	}
	if got != "来自本地回环模型" {
		t.Fatalf("got %q, want 来自本地回环模型", got)
	}
	if localCalls.Load() != 1 {
		t.Fatalf("localCalls = %d, want 1", localCalls.Load())
	}
}

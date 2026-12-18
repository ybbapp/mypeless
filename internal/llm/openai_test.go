package llm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/scenes"
)

type memSecrets struct {
	mu   sync.Mutex
	data map[string][]byte
}

func TestChatUsage(t *testing.T) {
	for _, mode := range []string{"json", "stream", "retry", "anthropic", "responses"} {
		t.Run(mode, func(t *testing.T) {
			stream := mode == "stream" || mode == "retry"
			attempts := 0
			client := NewOpenAIClient(nil, WithHTTPClient(newHandlerClient(func(writer http.ResponseWriter, req *http.Request) {
				attempts++
				var payload chatCompletionRequest
				if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
					t.Fatal(err)
				}
				if payload.StreamOptions["include_usage"] != (stream && attempts == 1) {
					t.Fatal(payload)
				}
				if mode == "retry" && attempts == 1 {
					writer.WriteHeader(400)
					return
				}
				time.Sleep(3 * time.Millisecond)
				if stream {
					writer.Header().Set("Content-Type", "text/event-stream")
					fmt.Fprint(writer, `data: {"model":"actual","choices":[{"delta":{"content":"OK"}}]}

data: {"choices":[],"usage":{"prompt_tokens":80,"completion_tokens":10,"prompt_cache_hit_tokens":20}}

data: [DONE]

`)
					return
				}
				if mode == "responses" {
					fmt.Fprint(writer, `{"choices":[{"message":{"content":"OK"}}],"usage":{"input_tokens":80,"output_tokens":10,"input_tokens_details":{"cached_tokens":20}}}`)
					return
				}
				if mode == "anthropic" {
					fmt.Fprint(writer, `{"choices":[{"message":{"content":"OK"}}],"usage":{"input_tokens":80,"output_tokens":10,"cache_read_input_tokens":20,"cache_creation_input_tokens":5}}`)
					return
				}
				fmt.Fprint(writer, `{"choices":[{"message":{"content":"OK"}}],"usage":{"prompt_tokens":80,"completion_tokens":10,"prompt_tokens_details":{"cached_tokens":20}}}`)
			})))
			var calls []domain.LLMCallUsage
			ctx := domain.WithLLMUsageObserver(t.Context(), func(call domain.LLMCallUsage) { calls = append(calls, call) })
			text, err := client.requestChat(ctx, domain.LLMConfig{Provider: "omlx", BaseURL: "http://localhost:42001/v1", Model: "fallback"}, chatCompletionRequest{Stream: stream}, nil)
			if err != nil || text != "OK" || len(calls) != 1 {
				t.Fatal(text, err, calls)
			}
			call := calls[0]
			if call.InputTokens != 80 || call.OutputTokens != 10 || call.CacheReadTokens != 20 || call.InputIncludesCache != (mode != "anthropic") || call.DurationMS < 3 || call.TokensPerSec != 10000/float64(call.DurationMS) || (call.TTFTMS > 0) != stream || call.TTFTMS > call.DurationMS || (call.Model == "actual") != stream || mode == "anthropic" && call.CacheWriteTokens != 5 {
				t.Fatal(call)
			}
		})
	}
}

func TestPolishLiveDelta(t *testing.T) {
	prev := strings.Repeat("检查", 80)
	var livePayload, polishPayload chatCompletionRequest
	client := NewOpenAIClient(nil, WithHTTPClient(newHandlerClient(func(writer http.ResponseWriter, req *http.Request) {
		var payload chatCompletionRequest
		if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
			t.Fatal(err)
		}
		if payload.Stream {
			polishPayload = payload
			writer.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(writer, "data: {\"choices\":[{\"delta\":{\"content\":\"检查，然后看日志。\"}}]}\n\ndata: [DONE]\n\n")
			return
		}
		livePayload = payload
		thinking, set := payload.Template["enable_thinking"]
		if !set || thinking || payload.Temperature == nil || *payload.Temperature != 0 || payload.MaxTokens != 213 || payload.Stream {
			t.Fatalf("unexpected payload: %+v", payload)
		}
		if len(payload.Messages) != 2 || !strings.Contains(payload.Messages[0].Content, "后天上午十点") || !strings.Contains(payload.Messages[1].Content, "上一稿："+prev+"\n新增：然后看日志") {
			t.Fatal(payload.Messages)
		}
		fmt.Fprint(writer, `{"choices":[{"message":{"content":"<think>hidden</think> 检查，然后看日志。 "}}]}`)
	})))
	cfg := domain.LLMConfig{Provider: "omlx", BaseURL: "http://localhost:42001/v1", Model: "test"}
	sharedRules := []domain.PolishSceneRule{{ID: "scenes/code_comment.md", SceneID: "code_comment", Body: "保留代码标识符。"}}
	text, err := client.PolishLiveDelta(t.Context(), cfg, domain.LivePolishRequest{
		PrevDraft:          prev,
		Delta:              "然后看日志",
		StructuredPrompt:   true,
		GlobalInstructions: "保持简洁。",
		Glossary:           "个人词库与纠错偏好：Mypeless",
		StaticSceneRules:   sharedRules,
		Scene:              scenes.DefaultScene(),
	})
	if err != nil || text != "检查，然后看日志。" {
		t.Fatal(text, err)
	}
	_, err = client.PolishStream(t.Context(), cfg, domain.PolishRequest{
		Text:               prev + "然后看日志",
		StructuredPrompt:   true,
		GlobalInstructions: "保持简洁。",
		Glossary:           "个人词库与纠错偏好：Mypeless",
		StaticSceneRules:   sharedRules,
		Scene:              scenes.DefaultScene(),
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if livePayload.PromptCacheKey == "" || livePayload.PromptCacheKey != polishPayload.PromptCacheKey {
		t.Fatalf("live key %q != polish key %q", livePayload.PromptCacheKey, polishPayload.PromptCacheKey)
	}
	if livePayload.Messages[0].Content != polishPayload.Messages[0].Content {
		t.Fatal("PolishLiveDelta and PolishStream system prompts are not byte-identical")
	}
}

func TestThinkingAcrossDeltas(t *testing.T) {
	client := NewOpenAIClient(nil, WithHTTPClient(newHandlerClient(func(writer http.ResponseWriter, req *http.Request) {
		writer.Header().Set("Content-Type", "text/event-stream")
		for _, delta := range []string{"one<th", "ink>private</th", "ink><thi", "nk>hidden</think>two < 3"} {
			fmt.Fprintf(writer, "data: {\"choices\":[{\"delta\":{\"content\":%q}}]}\n\n", delta)
		}
		fmt.Fprint(writer, "data: [DONE]\n\n")
	})))
	var preview strings.Builder
	text, err := client.TranslateStream(t.Context(), domain.LLMConfig{Provider: "omlx", BaseURL: "http://localhost:42001/v1", Model: "test"}, domain.TranslateRequest{Text: "你好", TargetLanguage: "en"}, func(delta string) { preview.WriteString(delta) })
	if err != nil || text != "onetwo < 3" || preview.String() != text {
		t.Fatal(text, preview.String(), err)
	}
}

func TestOMLX(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	write := func(name, text string) {
		t.Helper()
		path := filepath.Join(home, name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, req *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		if req.URL.Path == "/v1/models" {
			fmt.Fprint(writer, `{"data":[{"id":"ASR","model_type":"audio_stt"},{"id":"embed","model_type":"embedding"},{"id":"chat","model_type":"llm"},{"id":"vision","model_type":"vlm"},{"id":"unknown"}]}`)
			return
		}
		var payload chatCompletionRequest
		if err := json.NewDecoder(req.Body).Decode(&payload); err != nil || payload.Template == nil || payload.Template["enable_thinking"] {
			t.Error(payload, err)
		}
		fmt.Fprintf(writer, `{"choices":[{"message":{"content":"<think>private</think> %s"}}]}`, req.Header.Get("Authorization"))
	}))
	defer server.Close()
	port := server.Listener.Addr().(*net.TCPAddr).Port
	write(".omlx/settings.json", fmt.Sprintf(`{"server":{"port":%d}}`, port))
	write(".omlx/.api_key", "local\n")
	client := NewOpenAIClient(&memSecrets{data: map[string][]byte{"external": []byte("chain")}})
	cfg := domain.LLMConfig{Provider: "oMLX", Model: "chat"}
	models, err := client.ListModels(t.Context(), cfg)
	if err != nil || !slices.Equal(models, []string{"chat", "vision", "unknown"}) {
		t.Fatal(models, err)
	}
	verify := func(want string) {
		t.Helper()
		text, err := client.Polish(t.Context(), cfg, domain.PolishRequest{Text: "hello"})
		if err != nil || text != "Bearer "+want {
			t.Fatal(text, err)
		}
	}
	verify("local")
	cfg.CredentialKey = "external"
	verify("chain")
	write(".omlx/settings.json", `{"server":{"port":1}}`)
	write("Library/Application Support/Mypeless/omlx/managed.json", fmt.Sprintf(`{"port":%d,"apiKey":"managed"}`, port))
	verify("managed")
	cfg.BaseURL = server.URL + "/v1"
	cfg.Provider = "compatible"
	verify("managed")
	server.Close()
	cfg.Provider, cfg.BaseURL = "omlx", ""
	mode := "managed"
	client = NewOpenAIClient(nil, WithOMLXMode(func(context.Context) string { return mode }))
	base, key, _, err := client.prepareConfig(t.Context(), cfg, true)
	if err != nil || base != server.URL+"/v1" || key != "managed" {
		t.Fatal(base, err)
	}
	mode = "external"
	base, key, _, err = client.prepareConfig(t.Context(), cfg, true)
	if err != nil || base != "http://127.0.0.1:1/v1" || key != "local" {
		t.Fatal(base, err)
	}
	cfg.BaseURL = "https://example.com:1/v1"
	if _, key, _, err = client.prepareConfig(t.Context(), cfg, true); err == nil || key != "" {
		t.Fatal("remote endpoint received local credentials")
	}
}

func (m *memSecrets) Get(_ context.Context, key string) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.data[key]
	if !ok {
		return nil, domain.ErrNotFound
	}
	return append([]byte(nil), v...), nil
}

func (m *memSecrets) Set(_ context.Context, key string, value []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.data == nil {
		m.data = make(map[string][]byte)
	}
	m.data[key] = append([]byte(nil), value...)
	return nil
}

func (m *memSecrets) Delete(_ context.Context, key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.data, key)
	return nil
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func newHandlerClient(h http.HandlerFunc) *http.Client {
	return &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			rec := httptest.NewRecorder()
			h(rec, r)
			return rec.Result(), nil
		}),
	}
}

func TestOpenAIClientPolishTranslateCompleteModelsAndTestConnection(t *testing.T) {
	ctx := context.Background()
	secrets := &memSecrets{data: map[string][]byte{"openai_key": []byte("sk-super-secret-12345")}}

	httpClient := newHandlerClient(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer sk-super-secret-12345" {
			http.Error(w, `{"error":{"message":"bad auth"}}`, http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/v1/models":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":[{"id":"gpt-4o-mini"},{"id":"gpt-4o"}]}`))
		case "/v1/chat/completions":
			var req chatCompletionRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			last := req.Messages[len(req.Messages)-1].Content
			respText := "polished: " + last
			if strings.Contains(req.Messages[0].Content, "precise, natural translator") {
				respText = "你好，世界"
			} else if req.MaxTokens == 1 {
				respText = "ok"
			} else if len(req.Messages) > 0 && req.Messages[0].Content == "be concise" {
				respText = "done"
			}
			_ = json.NewEncoder(w).Encode(chatCompletionResponse{
				Choices: []struct {
					Message chatMessage `json:"message"`
				}{{Message: chatMessage{Role: "assistant", Content: respText}}},
			})
		default:
			http.NotFound(w, r)
		}
	})

	client := NewOpenAIClient(secrets, WithHTTPClient(httpClient))
	cfg := domain.LLMConfig{
		Provider:      "openai",
		BaseURL:       "https://api.openai.com/v1",
		Model:         "gpt-4o-mini",
		CredentialKey: "openai_key",
	}

	if err := client.TestConnection(ctx, cfg); err != nil {
		t.Fatalf("TestConnection: %v", err)
	}

	// Bare host baseURL without /v1 falls back to /v1 on 404.
	bareCfg := cfg
	bareCfg.BaseURL = "https://api.openai.com"
	if err := client.TestConnection(ctx, bareCfg); err != nil {
		t.Fatalf("TestConnection bare URL fallback: %v", err)
	}
	bareModels, err := client.ListModels(ctx, bareCfg)
	if err != nil || len(bareModels) != 2 {
		t.Fatalf("ListModels bare URL fallback: got=%v err=%v", bareModels, err)
	}

	models, err := client.ListModels(ctx, cfg)
	if err != nil || len(models) != 2 || models[0] != "gpt-4o-mini" {
		t.Fatalf("ListModels: got=%v err=%v", models, err)
	}

	polished, err := client.Polish(ctx, cfg, domain.PolishRequest{Text: "hello um world"})
	if err != nil || !strings.Contains(polished, "hello um world") {
		t.Fatalf("Polish: got=%q err=%v", polished, err)
	}

	translated, err := client.Translate(ctx, cfg, domain.TranslateRequest{
		Text:           "Hello world",
		SourceLanguage: "en",
		TargetLanguage: "zh",
	})
	if err != nil || translated != "你好，世界" {
		t.Fatalf("Translate: got=%q err=%v", translated, err)
	}

	completed, err := client.Complete(ctx, cfg, domain.CompletionRequest{
		Instructions: "be concise",
		Messages:     []domain.CompletionMessage{{Role: domain.CompletionRoleUser, Text: "hi"}},
	})
	if err != nil || completed != "done" {
		t.Fatalf("Complete: got=%q err=%v", completed, err)
	}
}

func TestOpenAIClientLocalhostAllowsEmptyKeyAndRemoteRequiresKey(t *testing.T) {
	ctx := context.Background()
	httpClient := newHandlerClient(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Fatalf("expected no Authorization header, got %q", r.Header.Get("Authorization"))
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"id":"llama3.2"}]}`))
	})

	client := NewOpenAIClient(&memSecrets{}, WithHTTPClient(httpClient))

	// Localhost/127.0.0.1 works without CredentialKey.
	models, err := client.ListModels(ctx, domain.LLMConfig{
		Provider: "ollama",
		BaseURL:  "http://127.0.0.1:11434/v1",
	})
	if err != nil || len(models) != 1 || models[0] != "llama3.2" {
		t.Fatalf("local ListModels: got=%v err=%v", models, err)
	}

	// Remote host without CredentialKey fails with ErrInvalidConfig.
	_, err = client.ListModels(ctx, domain.LLMConfig{
		Provider: "openai",
		BaseURL:  "https://api.openai.com/v1",
	})
	if !errors.Is(err, domain.ErrInvalidConfig) {
		t.Fatalf("expected ErrInvalidConfig for remote without key, got %v", err)
	}
}

func TestOpenAIClientErrorNeverLeaksSecret(t *testing.T) {
	ctx := context.Background()
	secret := "sk-leaked-secret-value-999"
	secrets := &memSecrets{data: map[string][]byte{"k": []byte(secret)}}

	httpClient := newHandlerClient(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = fmt.Fprintf(w, `{"error":{"message":"invalid key %s"}}`, secret)
	})

	client := NewOpenAIClient(secrets, WithHTTPClient(httpClient))
	_, err := client.Polish(ctx, domain.LLMConfig{
		BaseURL:       "https://api.example.com/v1",
		Model:         "gpt-4o-mini",
		CredentialKey: "k",
	}, domain.PolishRequest{Text: "hi"})
	if !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("expected ErrUnauthorized, got %v", err)
	}
	if strings.Contains(err.Error(), secret) {
		t.Fatalf("error leaked API key: %v", err)
	}
}

func TestOpenAIStreamAndJSONFallback(t *testing.T) {
	long := strings.Repeat("字", 24000)
	for _, fallback := range []bool{false, true} {
		client := NewOpenAIClient(nil, WithHTTPClient(newHandlerClient(func(w http.ResponseWriter, r *http.Request) {
			var body chatCompletionRequest
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || !body.Stream || body.Model != "cached" || r.Header.Get("Accept") != "text/event-stream" {
				t.Errorf("stream request: %+v, Accept=%q, err=%v", body, r.Header.Get("Accept"), err)
			}
			if fallback {
				w.Header().Set("Content-Type", "application/json; charset=utf-8")
				fmt.Fprint(w, `{"choices":[{"message":{"content":" 你好 "}}]}`)
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, ": keepalive\r\n\r\ndata: {\"choices\":[{\"delta\":{\"role\":\"assistant\"}}]}\r\n\r\n")
			fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":%q}}]}\n\n", long)
			fmt.Fprint(w, "data: {\"choices\":[\ndata: {\"delta\":{\"content\":\"好\"}}]}\n\ndata: [DONE]\n\ndata: ignored\n\n")
		})))
		var deltas []string
		config := domain.LLMConfig{BaseURL: "http://localhost/v1", CachedModel: "cached"}
		onDelta := func(delta string) { deltas = append(deltas, delta) }
		if fallback {
			text, err := client.TranslateStream(t.Context(), config, domain.TranslateRequest{Text: "hello", TargetLanguage: "zh"}, onDelta)
			if err != nil || text != "你好" || !slices.Equal(deltas, []string{"你好"}) {
				t.Fatalf("JSON fallback: %q, %v, %v", text, deltas, err)
			}
		} else {
			text, err := client.PolishStream(t.Context(), config, domain.PolishRequest{Text: "hi"}, onDelta)
			if err != nil || text != long+"好" || !slices.Equal(deltas, []string{long, "好"}) {
				t.Fatalf("SSE: text length %d, %d deltas, err=%v", len(text), len(deltas), err)
			}
		}
	}
}

func TestOpenAIStreamCancellation(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"first\"}}]}\n\n")
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	result := make(chan error, 1)
	first := make(chan string, 1)
	go func() {
		client := NewOpenAIClient(nil, WithHTTPClient(server.Client()))
		_, err := client.PolishStream(ctx, domain.LLMConfig{BaseURL: server.URL, Model: "test"}, domain.PolishRequest{}, func(delta string) { first <- delta })
		result <- err
	}()
	select {
	case delta := <-first:
		if delta != "first" {
			t.Fatalf("first delta = %q", delta)
		}
	case <-ctx.Done():
		t.Fatal("no streaming delta before response completed")
	}
	cancel()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected cancellation, got %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("cancel did not unblock stream")
	}
}

func TestOpenAIStreamErrors(t *testing.T) {
	const secret = "stream-test-secret"
	for _, suffix := range []string{"", `data: {"error":{"message":"rejected ` + secret + `"}}` + "\n\n"} {
		secrets := &memSecrets{data: map[string][]byte{"k": []byte(secret)}}
		client := NewOpenAIClient(secrets, WithHTTPClient(newHandlerClient(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"first\"}}]}\n\n"+suffix)
		})))
		config := domain.LLMConfig{BaseURL: "https://api.example.com/v1", Model: "test", CredentialKey: "k"}
		var deltas []string
		text, err := client.PolishStream(t.Context(), config, domain.PolishRequest{}, func(delta string) { deltas = append(deltas, delta) })
		if !errors.Is(err, ErrUpstream) || strings.Contains(err.Error(), secret) || text != "" || !slices.Equal(deltas, []string{"first"}) {
			t.Fatalf("SSE failure: %q, %v, %v", text, deltas, err)
		}
		if suffix != "" && !strings.Contains(err.Error(), "rejected [REDACTED]") {
			t.Fatalf("expected redacted upstream message: %v", err)
		}
	}
}

func TestOpenAIFailedZeroTokenSkipsUsageEmit(t *testing.T) {
	secrets := &memSecrets{data: map[string][]byte{"k": []byte("secret")}}
	client := NewOpenAIClient(secrets, WithHTTPClient(newHandlerClient(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		// Stream breaks without sending usage or [DONE].
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"partial\"}}]}\n\n")
	})))

	var calls []domain.LLMCallUsage
	ctx := domain.WithLLMUsageObserver(t.Context(), func(call domain.LLMCallUsage) {
		calls = append(calls, call)
	})
	cfg := domain.LLMConfig{Provider: "openai", BaseURL: "https://api.example.com/v1", Model: "gpt-test", CredentialKey: "k"}
	if _, err := client.PolishStream(ctx, cfg, domain.PolishRequest{Text: "hello"}, nil); err == nil {
		t.Fatal("expected stream error")
	}
	if len(calls) != 0 {
		t.Fatalf("expected 0 emitted usage events on 0-token failure, got %+v", calls)
	}
}

func TestPromptCacheKeyPassthroughAndFallback(t *testing.T) {
	for _, status := range []int{http.StatusBadRequest, http.StatusUnprocessableEntity} {
		t.Run(fmt.Sprintf("downgrade_%d", status), func(t *testing.T) {
			var receivedKeys []string
			client := NewOpenAIClient(nil, WithHTTPClient(newHandlerClient(func(w http.ResponseWriter, r *http.Request) {
				var payload chatCompletionRequest
				if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
					t.Fatal(err)
				}
				receivedKeys = append(receivedKeys, payload.PromptCacheKey)
				if payload.PromptCacheKey != "" {
					w.WriteHeader(status)
					fmt.Fprint(w, `{"error":{"message":"unknown field: prompt_cache_key"}}`)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprint(w, `{"choices":[{"message":{"content":"polished ok"}}],"usage":{"prompt_tokens":1400,"completion_tokens":20,"prompt_tokens_details":{"cached_tokens":1280}}}`)
			})))

			cfg := domain.LLMConfig{Provider: "compatible", BaseURL: "http://localhost:9001/v1", Model: "strict-model"}
			var calls []domain.LLMCallUsage
			ctx := domain.WithLLMUsageObserver(t.Context(), func(call domain.LLMCallUsage) { calls = append(calls, call) })

			// First call sends prompt_cache_key -> gets 400/422 -> retries without it and remembers.
			out, err := client.Polish(ctx, cfg, domain.PolishRequest{Text: "first"})
			if err != nil || out != "polished ok" {
				t.Fatalf("first call: out=%q err=%v", out, err)
			}
			// Second call to the same baseURL+model must immediately skip prompt_cache_key (only 1 HTTP request).
			out, err = client.Polish(ctx, cfg, domain.PolishRequest{Text: "second"})
			if err != nil || out != "polished ok" {
				t.Fatalf("second call: out=%q err=%v", out, err)
			}

			if len(receivedKeys) != 3 {
				t.Fatalf("expected 3 HTTP attempts (fail + retry + skipped), got %d: %v", len(receivedKeys), receivedKeys)
			}
			if !strings.HasPrefix(receivedKeys[0], "mypeless:polish:v1:") || receivedKeys[1] != "" || receivedKeys[2] != "" {
				t.Fatalf("unexpected received prompt_cache_key sequence: %v", receivedKeys)
			}
			if len(calls) != 2 || calls[0].CacheReadTokens != 1280 || calls[1].CacheReadTokens != 1280 {
				t.Fatalf("expected cached_tokens=1280 on both calls, got %+v", calls)
			}

			// A different model on the same endpoint still tries prompt_cache_key independently.
			otherModelCfg := cfg
			otherModelCfg.Model = "other-model"
			if _, err := client.Polish(ctx, otherModelCfg, domain.PolishRequest{Text: "third"}); err != nil {
				t.Fatalf("other model call: %v", err)
			}
			if len(receivedKeys) != 5 || !strings.HasPrefix(receivedKeys[3], "mypeless:polish:v1:") || receivedKeys[4] != "" {
				t.Fatalf("expected separate model tracking, got %v", receivedKeys)
			}
		})
	}
}

func TestPromptCacheKeyConsistentAcrossPolishStream(t *testing.T) {
	var seenKeys []string
	var seenSystems []string
	client := NewOpenAIClient(nil, WithHTTPClient(newHandlerClient(func(w http.ResponseWriter, r *http.Request) {
		var payload chatCompletionRequest
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Fatal(err)
		}
		seenKeys = append(seenKeys, payload.PromptCacheKey)
		seenSystems = append(seenSystems, payload.Messages[0].Content)
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"OK\"}}]}\n\ndata: {\"choices\":[],\"usage\":{\"prompt_tokens\":1400,\"completion_tokens\":5,\"prompt_tokens_details\":{\"cached_tokens\":1200}}}\n\ndata: [DONE]\n\n")
	})))

	cfg := domain.LLMConfig{Provider: "openai", BaseURL: "http://localhost:9002/v1", Model: "gpt-cache-test"}
	var calls []domain.LLMCallUsage
	ctx := domain.WithLLMUsageObserver(t.Context(), func(call domain.LLMCallUsage) { calls = append(calls, call) })

	for _, req := range []domain.PolishRequest{
		{StructuredPrompt: true, GlobalInstructions: "保持自然。", Glossary: "个人词库与纠错偏好：Mypeless", App: domain.ActiveAppContext{AppName: "Herdr"}, Language: "en", Text: "first"},
		{StructuredPrompt: true, GlobalInstructions: "保持自然。", Glossary: "个人词库与纠错偏好：Mypeless", App: domain.ActiveAppContext{AppName: "飞书"}, Language: "zh", Text: "second"},
	} {
		if _, err := client.PolishStream(ctx, cfg, req, nil); err != nil {
			t.Fatal(err)
		}
	}
	if len(seenKeys) != 2 || seenKeys[0] == "" || seenKeys[0] != seenKeys[1] || seenSystems[0] != seenSystems[1] {
		t.Fatalf("expected identical prompt_cache_key and system prompt, keys=%v", seenKeys)
	}
	if len(calls) != 2 || calls[0].CacheReadTokens != 1200 || calls[1].CacheReadTokens != 1200 {
		t.Fatalf("expected cached_tokens=1200, got %+v", calls)
	}
}

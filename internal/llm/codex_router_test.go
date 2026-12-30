package llm

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ybbapp/mypeless/internal/codexrpc"
	"github.com/ybbapp/mypeless/internal/domain"
)

func TestHelperFakeCodexLLM(t *testing.T) {
	if os.Getenv("MYPELESS_FAKE_CODEX_LLM") == "" {
		return
	}
	write := func(v any) {
		data, _ := json.Marshal(v)
		_, _ = fmt.Fprintf(os.Stdout, "%s\n", data)
	}
	reader := bufio.NewReader(os.Stdin)
	seq := 0
	threadModels := make(map[string]string)
	for {
		line, err := reader.ReadBytes('\n')
		if err != nil {
			return
		}
		var req map[string]any
		if json.Unmarshal(line, &req) != nil {
			continue
		}
		method, _ := req["method"].(string)
		id := req["id"]
		switch method {
		case "initialize":
			write(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{}})
		case "model/list":
			write(map[string]any{
				"jsonrpc": "2.0",
				"id":      id,
				"result": map[string]any{
					"data": []map[string]any{
						{"id": "whisper-1", "inputModalities": []string{"audio"}, "outputModalities": []string{"text"}},
						{"id": "codex-mini", "supportedReasoningEfforts": []map[string]any{{"reasoningEffort": "none"}, {"reasoningEffort": "low"}, {"reasoningEffort": "medium"}}},
						{"id": "custom-alt", "supportedReasoningEfforts": []map[string]any{{"reasoningEffort": "low"}, {"reasoningEffort": "medium"}}},
					},
				},
			})
		case "thread/start":
			params, _ := req["params"].(map[string]any)
			tools, ok := params["dynamicTools"].([]any)
			if !ok || len(tools) != 0 {
				write(map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": -32600, "message": "tools must be empty"}})
				return
			}
			reqModel, _ := params["model"].(string)
			respModel := reqModel
			if respModel == "" {
				respModel = "codex-mini"
			}
			seq++
			tid := fmt.Sprintf("t-%d", seq)
			threadModels[tid] = reqModel
			write(map[string]any{
				"jsonrpc": "2.0",
				"id":      id,
				"result": map[string]any{
					"thread":               map[string]any{"id": tid},
					"model":                respModel,
					"isolatedDynamicTools": true,
					"instructionSources":   []string{},
				},
			})
		case "turn/start":
			params, _ := req["params"].(map[string]any)
			tid, _ := params["threadId"].(string)
			turnEffort, _ := params["effort"].(string)
			write(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"turn": map[string]any{"id": "turn-1"}}})
			reply := "【Hello】 World"
			if tm := threadModels[tid]; tm != "" && strings.Contains(fmt.Sprint(params["input"]), "meta") {
				reply = tm + "|" + turnEffort
			}
			for _, delta := range []string{"<thi", "nk>secret</think>", reply} {
				write(map[string]any{
					"jsonrpc": "2.0",
					"method":  "item/agentMessage/delta",
					"params":  map[string]any{"threadId": tid, "delta": delta},
				})
			}
			write(map[string]any{
				"jsonrpc": "2.0",
				"method":  "turn/completed",
				"params":  map[string]any{"threadId": tid, "turn": map[string]any{"status": "completed"}},
			})
		}
	}
}

func newFakeCodexClient(t *testing.T) (*CodexClient, *codexrpc.CodexPool) {
	t.Helper()
	t.Setenv("MYPELESS_FAKE_CODEX_LLM", "1")
	pool := codexrpc.NewCodexPool(codexrpc.CodexConfig{
		BinaryPath:   os.Args[0],
		Args:         []string{"-test.run=^TestHelperFakeCodexLLM$"},
		StartTimeout: 3 * time.Second,
		IdleTimeout:  30 * time.Second,
	})
	return NewCodexClient(pool), pool
}

func TestCodexClientStreamsAndFiltersThinkingAndMarkers(t *testing.T) {
	client, pool := newFakeCodexClient(t)
	defer pool.Close()

	cfg := domain.LLMConfig{Provider: string(domain.LLMCodex)}

	var chunks []string
	polished, err := client.PolishStream(t.Context(), cfg, domain.PolishRequest{Text: "hello world"}, func(d string) {
		chunks = append(chunks, d)
	})
	if err != nil {
		t.Fatalf("PolishStream failed: %v", err)
	}
	if polished != "Hello World" {
		t.Fatalf("got polished %q, want %q", polished, "Hello World")
	}
	if got := strings.Join(chunks, ""); got != "Hello World" {
		t.Fatalf("stream chunks leaked think/markers: %q", got)
	}

	var tChunks []string
	translated, err := client.TranslateStream(t.Context(), cfg, domain.TranslateRequest{
		Text:           "test",
		TargetLanguage: "en",
	}, func(d string) {
		tChunks = append(tChunks, d)
	})
	if err != nil {
		t.Fatalf("TranslateStream failed: %v", err)
	}
	if translated != "【Hello】 World" || strings.Join(tChunks, "") != "【Hello】 World" {
		t.Fatalf("unexpected translation: %q (chunks=%q)", translated, strings.Join(tChunks, ""))
	}

	completed, err := client.Complete(t.Context(), cfg, domain.CompletionRequest{
		Instructions: "Return JSON.",
		Messages:     []domain.CompletionMessage{{Role: domain.CompletionRoleUser, Text: "ping"}},
	})
	if err != nil || completed != "【Hello】 World" {
		t.Fatalf("Complete = %q, err = %v", completed, err)
	}

	if err := client.TestConnection(t.Context(), cfg); err != nil {
		t.Fatalf("TestConnection failed: %v", err)
	}

	models, err := client.ListModels(t.Context(), cfg)
	if err != nil || len(models) != 2 || models[0] != "codex-mini" || models[1] != "custom-alt" {
		t.Fatalf("ListModels = %v, err = %v", models, err)
	}

	// Explicit model and effort overrides are forwarded cleanly.
	overrideCfg := domain.LLMConfig{
		Provider:        string(domain.LLMCodex),
		Model:           "custom-alt",
		ReasoningEffort: "medium",
	}
	gotMeta, err := client.Complete(t.Context(), overrideCfg, domain.CompletionRequest{
		Messages: []domain.CompletionMessage{{Role: domain.CompletionRoleUser, Text: "meta"}},
	})
	if err != nil || gotMeta != "custom-alt|medium" {
		t.Fatalf("override Complete = %q, err = %v (want custom-alt|medium)", gotMeta, err)
	}

	// Placeholder "codex" model and "auto" effort fall back to smart auto-selection.
	placeholderCfg := domain.LLMConfig{
		Provider:        string(domain.LLMCodex),
		Model:           "codex",
		ReasoningEffort: "auto",
	}
	gotAuto, err := client.Complete(t.Context(), placeholderCfg, domain.CompletionRequest{
		Messages: []domain.CompletionMessage{{Role: domain.CompletionRoleUser, Text: "meta"}},
	})
	if err != nil || gotAuto != "codex-mini|none" {
		t.Fatalf("placeholder Complete = %q, err = %v (want codex-mini|none)", gotAuto, err)
	}
}

func TestRouterClientRoutesByProvider(t *testing.T) {
	codexClient, pool := newFakeCodexClient(t)
	defer pool.Close()

	var openaiHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		openaiHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"openai-reply"}}]}`))
	}))
	defer srv.Close()

	openaiClient := NewOpenAIClient(nil, WithHTTPClient(srv.Client()))
	router := NewRouterClient(openaiClient, codexClient)

	codexCfg := domain.LLMConfig{Provider: string(domain.LLMCodex)}
	openaiCfg := domain.LLMConfig{Provider: "openai", BaseURL: srv.URL + "/v1", Model: "gpt-4o-mini"}

	// Silent Warmup prepares Codex without hitting OpenAI HTTP server.
	if err := router.Warmup(t.Context(), codexCfg); err != nil {
		t.Fatalf("router codex Warmup = %v", err)
	}
	if err := router.Warmup(t.Context(), openaiCfg); err != nil {
		t.Fatalf("router openai Warmup = %v", err)
	}

	// Codex routes to CodexClient without hitting OpenAI HTTP server.
	got, err := router.Polish(t.Context(), codexCfg, domain.PolishRequest{Text: "hi"})
	if err != nil || got != "Hello World" {
		t.Fatalf("router codex Polish = %q, err = %v", got, err)
	}
	if _, err := router.PolishLiveDelta(t.Context(), codexCfg, domain.LivePolishRequest{Delta: "hi"}); !errors.Is(err, ErrCodexLivePolishSkipped) {
		t.Fatalf("expected ErrCodexLivePolishSkipped, got %v", err)
	}
	if openaiHits.Load() != 0 {
		t.Fatalf("expected 0 OpenAI hits for codex config, got %d", openaiHits.Load())
	}

	// OpenAI routes to OpenAIClient.
	got, err = router.Polish(t.Context(), openaiCfg, domain.PolishRequest{Text: "hi"})
	if err != nil || got != "openai-reply" {
		t.Fatalf("router openai Polish = %q, err = %v", got, err)
	}
	gotLive, err := router.PolishLiveDelta(t.Context(), openaiCfg, domain.LivePolishRequest{Delta: "hi"})
	if err != nil || gotLive != "openai-reply" {
		t.Fatalf("router openai PolishLiveDelta = %q, err = %v", gotLive, err)
	}
	if openaiHits.Load() != 2 {
		t.Fatalf("expected 2 OpenAI hits, got %d", openaiHits.Load())
	}
}

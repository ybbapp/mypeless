package canvas

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/llm"
)

// TestHelperFakeCodexServer runs a minimal JSON-RPC stdio server mimicking
// `codex app-server --stdio` for deterministic driver_codex tests.
func TestHelperFakeCodexServer(t *testing.T) {
	mode := os.Getenv("MYPELESS_FAKE_CODEX_MODE")
	if mode == "" {
		return
	}

	write := func(v any) {
		data, _ := json.Marshal(v)
		fmt.Fprintf(os.Stdout, "%s\n", data)
	}

	reader := bufio.NewReader(os.Stdin)
	threadSeq := 0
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
			caps, _ := req["params"].(map[string]any)["capabilities"].(map[string]any)
			if caps["experimentalApi"] != true {
				write(map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": -32600, "message": "missing experimentalApi"}})
				continue
			}
			write(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"userAgent": "fake-codex/0.1"}})

		case "initialized":
			// notification

		case "model/list":
			write(map[string]any{
				"jsonrpc": "2.0",
				"id":      id,
				"result": map[string]any{
					"data": []map[string]any{
						{
							"id":                     "fake-model-fast",
							"defaultReasoningEffort": "medium",
							"supportedReasoningEfforts": []map[string]any{
								{"reasoningEffort": "high"},
								{"reasoningEffort": "low"},
								{"reasoningEffort": "none"},
							},
						},
					},
				},
			})

		case "thread/start":
			params, _ := req["params"].(map[string]any)
			// Enforce hard protocol constraints: forbidden fields must never be sent.
			for _, forbidden := range []string{"approvalPolicy", "sandbox", "cwd"} {
				if _, exists := params[forbidden]; exists {
					write(map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": -32600, "message": "forbidden field: " + forbidden}})
					return
				}
			}
			if params["ephemeral"] != true || params["isolatedDynamicTools"] != true {
				write(map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": -32600, "message": "missing isolation flags"}})
				return
			}
			threadSeq++
			isolated := true
			sources := []string{}
			if mode == "isolation_fail" {
				isolated = false
				sources = []string{"/Users/test/.codex/AGENTS.md"}
			} else if mode == "sources_nonempty" {
				sources = []string{"AGENTS.md"}
			}
			write(map[string]any{
				"jsonrpc": "2.0",
				"id":      id,
				"result": map[string]any{
					"thread":               map[string]any{"id": fmt.Sprintf("thr-%d-%d", os.Getpid(), threadSeq)},
					"model":                "fake-model-fast",
					"isolatedDynamicTools": isolated,
					"instructionSources":   sources,
				},
			})

		case "turn/start":
			params, _ := req["params"].(map[string]any)
			tid, _ := params["threadId"].(string)
			effort, _ := params["effort"].(string)
			if effort != "none" {
				write(map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": -32600, "message": "expected lowest effort none, got " + effort}})
				return
			}
			write(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"turn": map[string]any{"id": "turn-1"}}})

			// Emit a dynamic tool call patching s1.
			write(map[string]any{
				"jsonrpc": "2.0",
				"id":      9001,
				"method":  "item/tool/call",
				"params": map[string]any{
					"threadId": tid,
					"tool":     "subtitle_patch",
					"arguments": map[string]any{
						"ops": []map[string]any{
							{
								"seg_id":       "s1",
								"op":           "replace",
								"display_text": "Codex 校准完成",
								"kind":         "term_fix",
								"reason":       "假服务器测试",
							},
						},
					},
				},
			})

			// Wait for tool result.
			if toolRespLine, err := reader.ReadBytes('\n'); err == nil {
				var tr map[string]any
				_ = json.Unmarshal(toolRespLine, &tr)
				res, _ := tr["result"].(map[string]any)
				if res["success"] != true {
					fmt.Fprintf(os.Stderr, "expected tool success=true, got %v\n", tr)
				}
			}

			// Emit token usage.
			write(map[string]any{
				"jsonrpc": "2.0",
				"method":  "thread/tokenUsage/updated",
				"params": map[string]any{
					"threadId": tid,
					"tokenUsage": map[string]any{
						"total": map[string]any{
							"inputTokens":       100,
							"cachedInputTokens": 80,
							"outputTokens":      20,
						},
					},
				},
			})

			// In early_exit mode, intentionally delay turn/completed to prove
			// Final turns return immediately after subtitle_patch succeeds.
			if mode == "early_exit" {
				time.Sleep(5 * time.Second)
			}
			write(map[string]any{
				"jsonrpc": "2.0",
				"method":  "turn/completed",
				"params": map[string]any{
					"threadId": tid,
					"turn":     map[string]any{"status": "completed"},
				},
			})

		case "turn/interrupt":
			// accepted
		}
	}
}

func newFakeCodexPool(t *testing.T, mode string) *CodexPool {
	t.Helper()
	t.Setenv("MYPELESS_FAKE_CODEX_MODE", mode)
	return NewCodexPool(CodexConfig{
		BinaryPath:   os.Args[0],
		Args:         []string{"-test.run=^TestHelperFakeCodexServer$"},
		StartTimeout: 3 * time.Second,
		IdleTimeout:  30 * time.Second,
	})
}

func TestCodexDriverHandshakeToolCallAndReuse(t *testing.T) {
	pool := newFakeCodexPool(t, "normal")
	defer pool.Close()

	init := SessionInit{
		SessionID:             "c1",
		BaseInstructions:      BaseInstructions(),
		DeveloperInstructions: DeveloperInstructions(PromptInput{VocabWords: []string{"Codex"}}),
		Tools:                 DefaultTools(),
	}

	sess1, err := pool.OpenSession(t.Context(), init)
	if err != nil {
		t.Fatalf("OpenSession 1 failed: %v", err)
	}
	if sess1.Effort() != "none" {
		t.Fatalf("expected lowest effort 'none', got %q", sess1.Effort())
	}

	doc := NewSubtitleDocument("c1", NewVocabMatcherStrings([]string{"Codex"}))
	s1 := doc.AddDraft("codeex 测试", false)
	exec := NewToolExecutor(doc, "codex")
	exec.WithBatch(doc.Epoch(), []string{s1.ID})

	var usageCalls []domain.LLMCallUsage
	ctx := domain.WithLLMUsageObserver(t.Context(), func(u domain.LLMCallUsage) {
		usageCalls = append(usageCalls, u)
	})

	meta, err := sess1.RunTurn(ctx, DeltaTurn{Epoch: doc.Epoch(), DocVersion: doc.DocVersion(), Segments: []domain.SubtitleSegment{s1}}, exec.Execute)
	if err != nil {
		t.Fatalf("RunTurn failed: %v", err)
	}
	if meta.Driver != "codex" || meta.InputTokens != 100 || meta.CachedTokens != 80 || meta.OutputTokens != 20 {
		t.Fatalf("unexpected TurnMeta: %+v", meta)
	}
	if len(usageCalls) != 1 || usageCalls[0].Provider != "codex" {
		t.Fatalf("expected codex usage emission, got %+v", usageCalls)
	}
	if got, _ := doc.Segment(s1.ID); got.DisplayText != "Codex 校准完成" {
		t.Fatalf("expected document updated via tool callback, got %q", got.DisplayText)
	}
	pid1 := sess1.proc.cmd.Process.Pid
	_ = sess1.Close()

	// Second session must reuse the exact same app-server PID with a new ephemeral thread.
	sess2, err := pool.OpenSession(t.Context(), init)
	if err != nil {
		t.Fatalf("OpenSession 2 failed: %v", err)
	}
	defer sess2.Close()
	if sess2.proc.cmd.Process.Pid != pid1 {
		t.Fatalf("expected process reuse (pid %d), got %d", pid1, sess2.proc.cmd.Process.Pid)
	}
	if sess2.threadID == sess1.threadID {
		t.Fatalf("expected new ephemeral thread ID per session, both were %q", sess2.threadID)
	}
}

func TestCodexDriverFinalEarlyExit(t *testing.T) {
	pool := newFakeCodexPool(t, "early_exit")
	defer pool.Close()

	sess, err := pool.OpenSession(t.Context(), SessionInit{
		SessionID:             "early",
		BaseInstructions:      BaseInstructions(),
		DeveloperInstructions: DeveloperInstructions(PromptInput{}),
		Tools:                 DefaultTools(),
	})
	if err != nil {
		t.Fatalf("OpenSession failed: %v", err)
	}
	defer sess.Close()

	doc := NewSubtitleDocument("early", nil)
	s1 := doc.AddDraft("原始", false)
	exec := NewToolExecutor(doc, "codex")
	exec.WithBatch(doc.Epoch(), []string{s1.ID})

	start := time.Now()
	meta, err := sess.RunTurn(t.Context(), DeltaTurn{
		Epoch:      doc.Epoch(),
		DocVersion: doc.DocVersion(),
		Final:      true,
		Segments:   []domain.SubtitleSegment{s1},
	}, exec.Execute)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("RunTurn failed: %v", err)
	}
	if !meta.EarlyExit {
		t.Fatalf("expected EarlyExit=true on Final turn")
	}
	if elapsed > 2*time.Second {
		t.Fatalf("expected early exit before 5s delayed turn/completed, took %v", elapsed)
	}
}

func TestCodexDriverIsolationFailureKillsProcessAndFallsBack(t *testing.T) {
	for _, mode := range []string{"isolation_fail", "sources_nonempty"} {
		t.Run(mode, func(t *testing.T) {
			pool := newFakeCodexPool(t, mode)
			defer pool.Close()

			mockAPI := &fakeToolCaller{
				fn: func(ctx context.Context, cfg domain.LLMConfig, req llm.ToolChatRequest) (llm.ToolChatResponse, error) {
					return llm.ToolChatResponse{
						Message: llm.ToolMessage{Role: "assistant", Content: "ok"},
					}, nil
				},
			}

			var fallbackFrom, fallbackTo string
			now := time.Unix(1000, 0)
			resolver := NewDriverResolver(FactoryConfig{
				Driver:    domain.CanvasDriverAuto,
				CodexPool: pool,
				LLMClient: mockAPI,
				LLMConfig: domain.LLMConfig{Provider: "openai", BaseURL: "http://127.0.0.1:9999/v1", Model: "m1"},
				Now:       func() time.Time { return now },
				CodexCooldown: 5 * time.Minute,
				FindBinary: func(string) string { return os.Args[0] },
				OnFallback: func(from, to string, _ error) {
					fallbackFrom, fallbackTo = from, to
				},
			})

			sess, err := resolver.Open(t.Context(), SessionInit{
				SessionID: "iso",
				Tools:     DefaultTools(),
			})
			if err != nil {
				t.Fatalf("expected fallback to API, got error: %v", err)
			}
			if sess.DriverName() != "api" || fallbackFrom != "codex" || fallbackTo != "api" {
				t.Fatalf("expected codex->api fallback, got driver=%s from=%s to=%s", sess.DriverName(), fallbackFrom, fallbackTo)
			}
			if !errors.Is(resolver.LastCodexError(), ErrCodexIsolationFailed) {
				t.Fatalf("expected ErrCodexIsolationFailed, got %v", resolver.LastCodexError())
			}
			if !resolver.CodexInCooldown() {
				t.Fatalf("expected codex in cooldown")
			}
			pool.mu.Lock()
			procNil := pool.proc == nil
			pool.mu.Unlock()
			if !procNil {
				t.Fatalf("expected failed codex subprocess to be killed and cleared")
			}
		})
	}
}

type fakeToolCaller struct {
	calls atomic.Int32
	fn    func(context.Context, domain.LLMConfig, llm.ToolChatRequest) (llm.ToolChatResponse, error)
}

func (f *fakeToolCaller) ChatTools(ctx context.Context, cfg domain.LLMConfig, req llm.ToolChatRequest) (llm.ToolChatResponse, error) {
	f.calls.Add(1)
	return f.fn(ctx, cfg, req)
}

func TestAPIDriverSingleStepNoRedundantOK(t *testing.T) {
	var seenCacheKey string
	caller := &fakeToolCaller{
		fn: func(_ context.Context, _ domain.LLMConfig, req llm.ToolChatRequest) (llm.ToolChatResponse, error) {
			seenCacheKey = req.PromptCacheKey
			return llm.ToolChatResponse{
				Message: llm.ToolMessage{
					Role: "assistant",
					ToolCalls: []llm.ToolCall{{
						ID:   "call_1",
						Type: "function",
						Function: llm.ToolFunctionCall{
							Name:      "subtitle_patch",
							Arguments: `{"ops":[{"seg_id":"s1","op":"replace","display_text":"你好世界","kind":"polish"}]}`,
						},
					}},
				},
				Usage: domain.LLMCallUsage{InputTokens: 90, CacheReadTokens: 70, OutputTokens: 15},
			}, nil
		},
	}

	doc := NewSubtitleDocument("api-1", nil)
	s1 := doc.AddDraft("呃你好世界", false)
	exec := NewToolExecutor(doc, "api")
	exec.WithBatch(doc.Epoch(), []string{s1.ID})

	sess := NewAPISession(caller, domain.LLMConfig{Provider: "openai", BaseURL: "http://localhost:1234/v1", Model: "m"}, SessionInit{
		BaseInstructions:      BaseInstructions(),
		DeveloperInstructions: DeveloperInstructions(PromptInput{}),
		Tools:                 DefaultTools(),
	})

	meta, err := sess.RunTurn(t.Context(), DeltaTurn{
		Epoch:      doc.Epoch(),
		DocVersion: doc.DocVersion(),
		Segments:   []domain.SubtitleSegment{s1},
	}, exec.Execute)
	if err != nil {
		t.Fatalf("RunTurn failed: %v", err)
	}
	if caller.calls.Load() != 1 || !meta.EarlyExit {
		t.Fatalf("expected 1 HTTP call with EarlyExit=true, got calls=%d early=%v", caller.calls.Load(), meta.EarlyExit)
	}
	if seenCacheKey == "" {
		t.Fatalf("expected prompt_cache_key sent")
	}
	if got, _ := doc.Segment(s1.ID); got.DisplayText != "你好世界" {
		t.Fatalf("expected updated text, got %q", got.DisplayText)
	}
}

func TestAPIDriverRevisionConflictRetryAndUnsupported(t *testing.T) {
	doc := NewSubtitleDocument("api-2", nil)
	s1 := doc.AddDraft("初始文本", false) // rev=1
	exec := NewToolExecutor(doc, "api")
	exec.WithBatch(doc.Epoch(), []string{s1.ID})

	step := 0
	caller := &fakeToolCaller{
		fn: func(_ context.Context, _ domain.LLMConfig, req llm.ToolChatRequest) (llm.ToolChatResponse, error) {
			step++
			if step == 1 {
				// Return stale expected_rev=99 to force revision_conflict.
				return llm.ToolChatResponse{
					Message: llm.ToolMessage{
						Role: "assistant",
						ToolCalls: []llm.ToolCall{{
							ID:   "c1",
							Type: "function",
							Function: llm.ToolFunctionCall{
								Name:      "subtitle_patch",
								Arguments: `{"ops":[{"seg_id":"s1","op":"replace","expected_rev":99,"display_text":"冲突"}]}`,
							},
						}},
					},
				}, nil
			}
			// Verify tool error message was appended before retry.
			last := req.Messages[len(req.Messages)-1]
			if last.Role != "tool" || !strings.Contains(last.Content, ErrCodeRevisionConflict) {
				t.Errorf("expected tool revision_conflict in retry messages, got %+v", last)
			}
			return llm.ToolChatResponse{
				Message: llm.ToolMessage{
					Role: "assistant",
					ToolCalls: []llm.ToolCall{{
						ID:   "c2",
						Type: "function",
						Function: llm.ToolFunctionCall{
							Name:      "subtitle_patch",
							Arguments: `{"ops":[{"seg_id":"s1","op":"replace","expected_rev":1,"display_text":"重试成功"}]}`,
						},
					}},
				},
			}, nil
		},
	}

	sess := NewAPISession(caller, domain.LLMConfig{Provider: "openai", BaseURL: "http://localhost:1234/v1", Model: "m"}, SessionInit{
		BaseInstructions: BaseInstructions(),
		Tools:            DefaultTools(),
	})
	meta, err := sess.RunTurn(t.Context(), DeltaTurn{Epoch: doc.Epoch(), DocVersion: doc.DocVersion(), Segments: []domain.SubtitleSegment{s1}}, exec.Execute)
	if err != nil {
		t.Fatalf("RunTurn retry failed: %v", err)
	}
	if caller.calls.Load() != 2 || !meta.EarlyExit {
		t.Fatalf("expected 2 steps with EarlyExit=true, got calls=%d early=%v", caller.calls.Load(), meta.EarlyExit)
	}
	if got, _ := doc.Segment(s1.ID); got.DisplayText != "重试成功" {
		t.Fatalf("expected retried text, got %q", got.DisplayText)
	}

	// Tools unsupported error marks session degraded and rolls back history.
	unsupportedCaller := &fakeToolCaller{
		fn: func(context.Context, domain.LLMConfig, llm.ToolChatRequest) (llm.ToolChatResponse, error) {
			return llm.ToolChatResponse{}, llm.ErrToolsUnsupported
		},
	}
	sess2 := NewAPISession(unsupportedCaller, domain.LLMConfig{Provider: "openai", BaseURL: "http://localhost:1234/v1", Model: "m"}, SessionInit{
		BaseInstructions: BaseInstructions(),
		Tools:            DefaultTools(),
	})
	if _, err := sess2.RunTurn(t.Context(), DeltaTurn{Segments: []domain.SubtitleSegment{s1}}, exec.Execute); !errors.Is(err, llm.ErrToolsUnsupported) {
		t.Fatalf("expected ErrToolsUnsupported, got %v", err)
	}
	if !sess2.ToolsUnsupported() {
		t.Fatalf("expected ToolsUnsupported() == true")
	}
}

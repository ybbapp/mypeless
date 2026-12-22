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

			// Emit a dynamic tool call according to fake server mode.
			emitPatch := func(callID int, ops []map[string]any) map[string]any {
				write(map[string]any{
					"jsonrpc": "2.0",
					"id":      callID,
					"method":  "item/tool/call",
					"params": map[string]any{
						"threadId": tid,
						"tool":     "subtitle_patch",
						"arguments": map[string]any{
							"ops": ops,
						},
					},
				})
				var tr map[string]any
				if toolRespLine, err := reader.ReadBytes('\n'); err == nil {
					_ = json.Unmarshal(toolRespLine, &tr)
				}
				return tr
			}

			switch mode {
			case "request_full_asr":
				write(map[string]any{
					"jsonrpc": "2.0",
					"id":      9001,
					"method":  "item/tool/call",
					"params": map[string]any{
						"threadId": tid,
						"tool":     "subtitle_patch",
						"arguments": map[string]any{
							"ops":              []any{},
							"request_full_asr": true,
						},
					},
				})
				_, _ = reader.ReadBytes('\n')
			case "early_exit_merge":
				emitPatch(9001, []map[string]any{
					{
						"seg_id":            "s2",
						"op":                "merge",
						"merge_into_seg_id": "s1",
						"display_text":      "第一点\n\n第二点",
						"kind":              "polish",
						"reason":            "合并分段",
					},
				})
			case "early_exit_partial_clean":
				// s1 is already clean; only s2 is patched.
				emitPatch(9001, []map[string]any{
					{
						"seg_id":       "s2",
						"op":           "replace",
						"display_text": "第二段已整理。",
						"kind":         "polish",
						"reason":       "整理第二段",
					},
				})
			case "early_exit_conflict_retry":
				// First call uses stale expected_rev -> revision_conflict; must NOT early-exit!
				emitPatch(9001, []map[string]any{
					{
						"seg_id":       "s1",
						"op":           "replace",
						"expected_rev": 99,
						"display_text": "冲突草稿",
						"kind":         "polish",
					},
				})
				// Second call retries with current rev=1 and succeeds -> triggers early exit.
				emitPatch(9002, []map[string]any{
					{
						"seg_id":       "s1",
						"op":           "replace",
						"expected_rev": 1,
						"display_text": "冲突重试成功",
						"kind":         "polish",
					},
				})
			default:
				tr := emitPatch(9001, []map[string]any{
					{
						"seg_id":       "s1",
						"op":           "replace",
						"display_text": "Codex 校准完成",
						"kind":         "term_fix",
						"reason":       "假服务器测试",
					},
				})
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

			// In early_exit modes, intentionally delay turn/completed to prove
			// Final turns return immediately after subtitle_patch succeeds.
			if strings.HasPrefix(mode, "early_exit") {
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

	sess1, err := OpenCodexSession(t.Context(), pool, init)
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
	if meta.Driver != "codex" || !meta.EarlyExit || meta.InputTokens != 100 || meta.CachedTokens != 80 || meta.OutputTokens != 20 {
		t.Fatalf("unexpected TurnMeta: %+v", meta)
	}
	if sess1.Dirty() || !sess1.Healthy() {
		t.Fatalf("expected clean healthy thread after live early exit, dirty=%v healthy=%v", sess1.Dirty(), sess1.Healthy())
	}
	if len(usageCalls) != 1 || usageCalls[0].Provider != "codex" {
		t.Fatalf("expected codex usage emission, got %+v", usageCalls)
	}
	if got, _ := doc.Segment(s1.ID); got.DisplayText != "Codex 校准完成" {
		t.Fatalf("expected document updated via tool callback, got %q", got.DisplayText)
	}
	pid1 := sess1.ProcessPID()
	_ = sess1.Close()

	// Second session must reuse the exact same app-server PID with a new ephemeral thread.
	sess2, err := OpenCodexSession(t.Context(), pool, init)
	if err != nil {
		t.Fatalf("OpenSession 2 failed: %v", err)
	}
	defer sess2.Close()
	if sess2.ProcessPID() != pid1 {
		t.Fatalf("expected process reuse (pid %d), got %d", pid1, sess2.ProcessPID())
	}
	if sess2.ThreadID() == sess1.ThreadID() {
		t.Fatalf("expected new ephemeral thread ID per session, both were %q", sess2.ThreadID())
	}
}

func TestDefaultToolsSingleSlimContract(t *testing.T) {
	tools := DefaultTools()
	if len(tools) != 1 {
		t.Fatalf("expected exactly 1 slim tool in DefaultTools(), got %d: %+v", len(tools), tools)
	}
	if tools[0].Name != "subtitle_patch" {
		t.Fatalf("expected subtitle_patch, got %q", tools[0].Name)
	}
	schema := string(tools[0].InputSchema)
	for _, forbidden := range []string{`"reason"`, `"terms"`, `subtitle_status`, `subtitle_read`} {
		if strings.Contains(schema, forbidden) {
			t.Fatalf("slim subtitle_patch schema should omit %s: %s", forbidden, schema)
		}
	}
	inst := BaseInstructions()
	for _, forbidden := range []string{"subtitle_status", "subtitle_read", "terms[]"} {
		if strings.Contains(inst, forbidden) {
			t.Fatalf("slim BaseInstructions should not mention %s:\n%s", forbidden, inst)
		}
	}

	// PatchOp remains backward-compatible if legacy callers/tests pass reason or terms.
	var op PatchOp
	raw := `{"seg_id":"s1","op":"replace","display_text":"SDK 测试","kind":"term_fix","reason":"兼容测试","terms":[{"text":"SDK","kind":"term","source":"vocab"}]}`
	if err := json.Unmarshal([]byte(raw), &op); err != nil {
		t.Fatalf("legacy PatchOp unmarshal failed: %v", err)
	}
	if op.Reason != "兼容测试" || len(op.Terms) != 1 || op.Terms[0].Text != "SDK" {
		t.Fatalf("unexpected legacy PatchOp: %+v", op)
	}
}

func TestCodexDriverLiveEarlyExit(t *testing.T) {
	t.Run("live turn exits early immediately after clean subtitle_patch", func(t *testing.T) {
		pool := newFakeCodexPool(t, "early_exit")
		defer pool.Close()

		sess, err := OpenCodexSession(t.Context(), pool, SessionInit{
			SessionID:             "live-early",
			BaseInstructions:      BaseInstructions(),
			DeveloperInstructions: DeveloperInstructions(PromptInput{}),
			Tools:                 DefaultTools(),
		})
		if err != nil {
			t.Fatalf("OpenSession failed: %v", err)
		}
		defer sess.Close()

		doc := NewSubtitleDocument("live-early", nil)
		s1 := doc.AddDraft("原始实时句", false)
		exec := NewToolExecutor(doc, "codex")
		exec.WithBatch(doc.Epoch(), []string{s1.ID})

		start := time.Now()
		meta, err := sess.RunTurn(t.Context(), DeltaTurn{
			Epoch:      doc.Epoch(),
			DocVersion: doc.DocVersion(),
			Final:      false,
			Segments:   []domain.SubtitleSegment{s1},
		}, exec.Execute)
		elapsed := time.Since(start)
		if err != nil {
			t.Fatalf("RunTurn live failed: %v", err)
		}
		if !meta.EarlyExit {
			t.Fatalf("expected EarlyExit=true on live (Final=false) turn")
		}
		if elapsed > 2*time.Second {
			t.Fatalf("expected early exit before 5s delayed turn/completed, took %v", elapsed)
		}
		if got, _ := doc.Segment(s1.ID); got.DisplayText != "Codex 校准完成" {
			t.Fatalf("expected updated live text, got %q", got.DisplayText)
		}
	})

	t.Run("live turn with revision_conflict retries before EarlyExit", func(t *testing.T) {
		pool := newFakeCodexPool(t, "early_exit_conflict_retry")
		defer pool.Close()

		sess, err := OpenCodexSession(t.Context(), pool, SessionInit{
			SessionID:             "live-conflict",
			BaseInstructions:      BaseInstructions(),
			DeveloperInstructions: DeveloperInstructions(PromptInput{}),
			Tools:                 DefaultTools(),
		})
		if err != nil {
			t.Fatalf("OpenSession failed: %v", err)
		}
		defer sess.Close()

		doc := NewSubtitleDocument("live-conflict", nil)
		s1 := doc.AddDraft("原始实时冲突句", false)
		exec := NewToolExecutor(doc, "codex")
		exec.WithBatch(doc.Epoch(), []string{s1.ID})

		var patchCalls atomic.Int32
		meta, err := sess.RunTurn(t.Context(), DeltaTurn{
			Epoch:      doc.Epoch(),
			DocVersion: doc.DocVersion(),
			Final:      false,
			Segments:   []domain.SubtitleSegment{s1},
		}, func(ctx context.Context, tool string, args json.RawMessage) (json.RawMessage, bool) {
			if tool == "subtitle_patch" {
				patchCalls.Add(1)
			}
			return exec.Execute(ctx, tool, args)
		})
		if err != nil {
			t.Fatalf("RunTurn live retry failed: %v", err)
		}
		if patchCalls.Load() != 2 || !meta.EarlyExit {
			t.Fatalf("expected 2 patch calls with EarlyExit=true, got calls=%d early=%v", patchCalls.Load(), meta.EarlyExit)
		}
		if got, _ := doc.Segment(s1.ID); got.DisplayText != "冲突重试成功" {
			t.Fatalf("expected retried live text, got %q", got.DisplayText)
		}
	})
}

func TestCodexDriverFinalEarlyExit(t *testing.T) {
	pool := newFakeCodexPool(t, "early_exit")
	defer pool.Close()

	sess, err := OpenCodexSession(t.Context(), pool, SessionInit{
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

func TestCodexDriverFinalEarlyExitMergePartialCleanAndConflictRetry(t *testing.T) {
	t.Run("merge op records MergedInto and triggers EarlyExit immediately", func(t *testing.T) {
		pool := newFakeCodexPool(t, "early_exit_merge")
		defer pool.Close()

		sess, err := OpenCodexSession(t.Context(), pool, SessionInit{
			SessionID:             "early-merge",
			BaseInstructions:      BaseInstructions(),
			DeveloperInstructions: DeveloperInstructions(PromptInput{}),
			Tools:                 DefaultTools(),
		})
		if err != nil {
			t.Fatalf("OpenSession failed: %v", err)
		}
		defer sess.Close()

		doc := NewSubtitleDocument("early-merge", nil)
		s1 := doc.AddDraft("第一段", false)
		s2 := doc.AddDraft("第二段", false)
		exec := NewToolExecutor(doc, "codex")
		exec.WithBatch(doc.Epoch(), []string{s1.ID, s2.ID})

		start := time.Now()
		meta, err := sess.RunTurn(t.Context(), DeltaTurn{
			Epoch:      doc.Epoch(),
			DocVersion: doc.DocVersion(),
			Final:      true,
			Segments:   []domain.SubtitleSegment{s1, s2},
		}, exec.Execute)
		elapsed := time.Since(start)
		if err != nil {
			t.Fatalf("RunTurn failed: %v", err)
		}
		if !meta.EarlyExit {
			t.Fatalf("expected EarlyExit=true after merge op")
		}
		if elapsed > 2*time.Second {
			t.Fatalf("expected early exit before 5s delayed turn/completed, took %v", elapsed)
		}
		if got := doc.CommitText(); got != "第一点\n\n第二点" {
			t.Fatalf("unexpected merged text: %q", got)
		}
	})

	t.Run("partial-clean final batch triggers EarlyExit immediately", func(t *testing.T) {
		pool := newFakeCodexPool(t, "early_exit_partial_clean")
		defer pool.Close()

		sess, err := OpenCodexSession(t.Context(), pool, SessionInit{
			SessionID:             "early-partial",
			BaseInstructions:      BaseInstructions(),
			DeveloperInstructions: DeveloperInstructions(PromptInput{}),
			Tools:                 DefaultTools(),
		})
		if err != nil {
			t.Fatalf("OpenSession failed: %v", err)
		}
		defer sess.Close()

		doc := NewSubtitleDocument("early-partial", nil)
		s1 := doc.AddDraft("第一段已经干净。", false)
		s2 := doc.AddDraft("第二段原始", false)
		exec := NewToolExecutor(doc, "codex")
		exec.WithBatch(doc.Epoch(), []string{s1.ID, s2.ID})

		start := time.Now()
		meta, err := sess.RunTurn(t.Context(), DeltaTurn{
			Epoch:      doc.Epoch(),
			DocVersion: doc.DocVersion(),
			Final:      true,
			Segments:   []domain.SubtitleSegment{s1, s2},
		}, exec.Execute)
		elapsed := time.Since(start)
		if err != nil {
			t.Fatalf("RunTurn failed: %v", err)
		}
		if !meta.EarlyExit {
			t.Fatalf("expected EarlyExit=true on partial-clean final patch")
		}
		if elapsed > 2*time.Second {
			t.Fatalf("expected early exit before 5s delayed turn/completed, took %v", elapsed)
		}
		if got := doc.CommitText(); got != "第一段已经干净。第二段已整理。" {
			t.Fatalf("unexpected committed text: %q", got)
		}
	})

	t.Run("revision_conflict does NOT early-exit and allows retry to succeed", func(t *testing.T) {
		pool := newFakeCodexPool(t, "early_exit_conflict_retry")
		defer pool.Close()

		sess, err := OpenCodexSession(t.Context(), pool, SessionInit{
			SessionID:             "early-conflict",
			BaseInstructions:      BaseInstructions(),
			DeveloperInstructions: DeveloperInstructions(PromptInput{}),
			Tools:                 DefaultTools(),
		})
		if err != nil {
			t.Fatalf("OpenSession failed: %v", err)
		}
		defer sess.Close()

		doc := NewSubtitleDocument("early-conflict", nil)
		s1 := doc.AddDraft("原始段", false)
		exec := NewToolExecutor(doc, "codex")
		exec.WithBatch(doc.Epoch(), []string{s1.ID})

		var patchCalls atomic.Int32
		meta, err := sess.RunTurn(t.Context(), DeltaTurn{
			Epoch:      doc.Epoch(),
			DocVersion: doc.DocVersion(),
			Final:      true,
			Segments:   []domain.SubtitleSegment{s1},
		}, func(ctx context.Context, tool string, args json.RawMessage) (json.RawMessage, bool) {
			if tool == "subtitle_patch" {
				patchCalls.Add(1)
			}
			return exec.Execute(ctx, tool, args)
		})
		if err != nil {
			t.Fatalf("RunTurn failed: %v", err)
		}
		if patchCalls.Load() != 2 {
			t.Fatalf("expected 2 subtitle_patch calls (conflict + retry), got %d", patchCalls.Load())
		}
		if !meta.EarlyExit {
			t.Fatalf("expected EarlyExit=true after successful retry")
		}
		if got := doc.CommitText(); got != "冲突重试成功" {
			t.Fatalf("expected retried text applied, got %q", got)
		}
	})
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
			if pool.HasProcess() {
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

func TestDriversSubtitlePatchRequestFullASR(t *testing.T) {
	// Schema exposes optional request_full_asr boolean without breaking existing ops-only contract.
	tools := DefaultTools()
	if !strings.Contains(string(tools[0].InputSchema), `"request_full_asr"`) {
		t.Fatalf("expected request_full_asr in subtitle_patch schema: %s", string(tools[0].InputSchema))
	}

	t.Run("codex_driver_propagates_request_full_asr_and_early_exits", func(t *testing.T) {
		pool := newFakeCodexPool(t, "request_full_asr")
		defer pool.Close()

		sess, err := OpenCodexSession(t.Context(), pool, SessionInit{
			SessionID:             "codex-replay",
			BaseInstructions:      BaseInstructions(),
			DeveloperInstructions: DeveloperInstructions(PromptInput{}),
			Tools:                 DefaultTools(),
		})
		if err != nil {
			t.Fatalf("OpenCodexSession failed: %v", err)
		}
		defer sess.Close()

		doc := NewSubtitleDocument("codex-replay", nil)
		s1 := doc.AddDraft("流式错乱内容", false)
		exec := NewToolExecutor(doc, "codex")
		exec.WithBatch(doc.Epoch(), []string{s1.ID})
		exec.WithReplayAllowed(true)

		meta, err := sess.RunTurn(t.Context(), DeltaTurn{
			Epoch:              doc.Epoch(),
			DocVersion:         doc.DocVersion(),
			Final:              true,
			AllowFullASRReplay: true,
			Segments:           []domain.SubtitleSegment{s1},
		}, exec.Execute)
		if err != nil {
			t.Fatalf("RunTurn failed: %v", err)
		}
		if !meta.RequestFullASR || !meta.EarlyExit {
			t.Fatalf("expected RequestFullASR=true and EarlyExit=true, got %+v", meta)
		}
	})

	t.Run("api_driver_propagates_request_full_asr_and_early_exits", func(t *testing.T) {
		doc := NewSubtitleDocument("api-replay", nil)
		s1 := doc.AddDraft("流式错乱内容", false)
		exec := NewToolExecutor(doc, "api")
		exec.WithBatch(doc.Epoch(), []string{s1.ID})
		exec.WithReplayAllowed(true)

		caller := &fakeToolCaller{
			fn: func(_ context.Context, _ domain.LLMConfig, req llm.ToolChatRequest) (llm.ToolChatResponse, error) {
				last := req.Messages[len(req.Messages)-1]
				if !strings.Contains(last.Content, `allow_full_asr_replay="true"`) {
					t.Errorf("expected allow_full_asr_replay in API turn prompt: %s", last.Content)
				}
				return llm.ToolChatResponse{
					Message: llm.ToolMessage{
						Role: "assistant",
						ToolCalls: []llm.ToolCall{{
							ID:   "call-replay",
							Type: "function",
							Function: llm.ToolFunctionCall{
								Name:      "subtitle_patch",
								Arguments: `{"ops":[],"request_full_asr":true}`,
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
		meta, err := sess.RunTurn(t.Context(), DeltaTurn{
			Epoch:              doc.Epoch(),
			DocVersion:         doc.DocVersion(),
			Final:              true,
			AllowFullASRReplay: true,
			Segments:           []domain.SubtitleSegment{s1},
		}, exec.Execute)
		if err != nil {
			t.Fatalf("API RunTurn failed: %v", err)
		}
		if !meta.RequestFullASR || !meta.EarlyExit || caller.calls.Load() != 1 {
			t.Fatalf("expected RequestFullASR=true, EarlyExit=true, 1 call; got meta=%+v calls=%d", meta, caller.calls.Load())
		}
	})
}

package codexrpc

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
)

func TestHelperFakeCodexRPC(t *testing.T) {
	mode := os.Getenv("MYPELESS_FAKE_CODEXRPC_MODE")
	if mode == "" {
		return
	}

	var writeMu sync.Mutex
	write := func(v any) {
		data, _ := json.Marshal(v)
		writeMu.Lock()
		_, _ = fmt.Fprintf(os.Stdout, "%s\n", data)
		writeMu.Unlock()
	}

	reportPath := os.Getenv("MYPELESS_FAKE_CODEXRPC_REPORT")
	recordEvent := func(line string) {
		if reportPath == "" {
			return
		}
		f, err := os.OpenFile(reportPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err == nil {
			_, _ = f.WriteString(line + "\n")
			_ = f.Close()
		}
	}

	reader := bufio.NewReader(os.Stdin)
	threadSeq := 0
	turnSeq := 0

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
			write(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"userAgent": "fake-codexrpc/0.1"}})

		case "initialized":

		case "model/list":
			if mode == "smart_catalog" {
				write(map[string]any{
					"jsonrpc": "2.0",
					"id":      id,
					"result": map[string]any{
						"data": []map[string]any{
							{"id": "text-embedding-3-small", "outputModalities": []string{"embedding"}},
							{"id": "whisper-1", "inputModalities": []string{"audio"}, "outputModalities": []string{"text"}},
							{"id": "tts-1", "outputModalities": []string{"audio"}},
							{"id": "sora-2", "outputModalities": []string{"video"}},
							{"id": "gpt-image-1", "outputModalities": []string{"image"}},
							{"id": "dall-e-3"},
							{"id": "custom-disabled-text", "capabilities": map[string]any{"text": false}},
							{
								"id":                     "gpt-5-mini",
								"defaultReasoningEffort": "medium",
								"supportedReasoningEfforts": []map[string]any{
									{"reasoningEffort": "low"},
									{"reasoningEffort": "medium"},
									{"reasoningEffort": "high"},
								},
							},
							{
								"id":                     "gpt-6-luna",
								"hidden":                 true,
								"defaultReasoningEffort": "low",
								"supportedReasoningEfforts": []map[string]any{
									{"reasoningEffort": "none"},
									{"reasoningEffort": "low"},
									{"reasoningEffort": "medium"},
								},
							},
							{
								"id":                     "my-proxy/custom-default",
								"isDefault":              true,
								"defaultReasoningEffort": "medium",
								"supportedReasoningEfforts": []map[string]any{
									{"reasoningEffort": "low"},
									{"reasoningEffort": "medium"},
								},
							},
						},
					},
				})
				continue
			}
			write(map[string]any{
				"jsonrpc": "2.0",
				"id":      id,
				"result": map[string]any{
					"data": []map[string]any{
						{
							"id":                     "fake-gpt-mini",
							"defaultReasoningEffort": "medium",
							"supportedReasoningEfforts": []map[string]any{
								{"reasoningEffort": "high"},
								{"reasoningEffort": "low"},
								{"reasoningEffort": "minimal"},
								{"reasoningEffort": "none"},
							},
						},
					},
				},
			})

		case "thread/start":
			params, _ := req["params"].(map[string]any)
			for _, forbidden := range []string{"approvalPolicy", "sandbox", "cwd"} {
				if _, exists := params[forbidden]; exists {
					write(map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": -32600, "message": "forbidden field: " + forbidden}})
					return
				}
			}
			envs, envOK := params["environments"].([]any)
			roots, rootOK := params["selectedCapabilityRoots"].([]any)
			tools, toolsOK := params["dynamicTools"].([]any)
			if params["ephemeral"] != true || params["isolatedDynamicTools"] != true || !envOK || len(envs) != 0 || !rootOK || len(roots) != 0 || !toolsOK {
				write(map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": -32600, "message": "invalid isolation params"}})
				return
			}
			if mode == "stream_text" && len(tools) != 0 {
				write(map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": -32600, "message": "expected empty dynamicTools"}})
				return
			}
			threadSeq++
			isolated := true
			sources := []string{}
			switch mode {
			case "isolation_false":
				isolated = false
			case "sources_nonempty":
				sources = []string{"AGENTS.md"}
			}
			if reqModel, _ := params["model"].(string); reqModel != "" {
				recordEvent("thread_model:" + reqModel)
			}
			respModel := "fake-gpt-mini"
			if reqModel, _ := params["model"].(string); reqModel != "" {
				respModel = reqModel
			}
			write(map[string]any{
				"jsonrpc": "2.0",
				"id":      id,
				"result": map[string]any{
					"thread":               map[string]any{"id": fmt.Sprintf("thr-%d-%d", os.Getpid(), threadSeq)},
					"model":                respModel,
					"isolatedDynamicTools": isolated,
					"instructionSources":   sources,
				},
			})

		case "turn/start":
			params, _ := req["params"].(map[string]any)
			tid, _ := params["threadId"].(string)
			turnSeq++
			recordEvent(fmt.Sprintf("turn_start:%d", turnSeq))
			if eff, _ := params["effort"].(string); eff != "" {
				recordEvent("turn_effort:" + eff)
			}
			write(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"turn": map[string]any{"id": fmt.Sprintf("turn-%d", turnSeq)}}})

			switch mode {
			case "stream_text":
				for _, chunk := range []string{"你好", "，", "世界！"} {
					write(map[string]any{
						"jsonrpc": "2.0",
						"method":  "item/agentMessage/delta",
						"params": map[string]any{
							"threadId": tid,
							"delta":    chunk,
						},
					})
				}
				write(map[string]any{
					"jsonrpc": "2.0",
					"method":  "thread/tokenUsage/updated",
					"params": map[string]any{
						"threadId": tid,
						"tokenUsage": map[string]any{
							"total": map[string]any{
								"inputTokens":           100 * turnSeq,
								"cachedInputTokens":     40 * turnSeq,
								"cacheWriteInputTokens": 10 * turnSeq,
								"outputTokens":          20 * turnSeq,
								"reasoningOutputTokens": 0,
							},
						},
					},
				})
				write(map[string]any{
					"jsonrpc": "2.0",
					"method":  "turn/completed",
					"params": map[string]any{
						"threadId": tid,
						"turn":     map[string]any{"status": "completed"},
					},
				})

			case "late_usage":
				write(map[string]any{"id": 7001, "method": "item/tool/call", "params": map[string]any{"threadId": tid, "tool": "patch"}})
				reader.ReadBytes('\n') // tool reply
				reader.ReadBytes('\n') // interrupt
				for _, seq := range []int{turnSeq - 1, turnSeq} {
					write(map[string]any{"method": "thread/tokenUsage/updated", "params": map[string]any{"thread_id": tid, "turn_id": fmt.Sprintf("turn-%d", seq), "token_usage": map[string]any{"total": map[string]int{"input_tokens": 4000 * seq, "cached_input_tokens": 3000 * seq}, "last": map[string]int{"input_tokens": 3500}}}})
				}
			case "unexpected_tool":
				write(map[string]any{
					"jsonrpc": "2.0",
					"id":      7001,
					"method":  "item/tool/call",
					"params": map[string]any{
						"threadId":  tid,
						"tool":      "shell",
						"arguments": map[string]any{"cmd": "whoami"},
					},
				})
				if replyLine, err := reader.ReadBytes('\n'); err == nil {
					recordEvent("tool_reply:" + string(replyLine))
				}

			case "hang_until_interrupt":
				write(map[string]any{
					"jsonrpc": "2.0",
					"method":  "item/agentMessage/delta",
					"params": map[string]any{
						"threadId": tid,
						"delta":    "partial",
					},
				})
				// Do not complete; wait for turn/interrupt from client.

			case "turn_failed":
				write(map[string]any{
					"jsonrpc": "2.0",
					"method":  "turn/completed",
					"params": map[string]any{
						"threadId": tid,
						"turn": map[string]any{
							"status": "failed",
							"error":  map[string]any{"message": "not logged in"},
						},
					},
				})

			case "early_exit_settles", "early_exit_slow_settles":
				turnID := fmt.Sprintf("turn-%d", turnSeq)
				if turnSeq == 1 {
					write(map[string]any{
						"jsonrpc": "2.0",
						"id":      7101,
						"method":  "item/tool/call",
						"params": map[string]any{
							"threadId": tid,
							"turnId":   turnID,
							"tool":     "subtitle_patch",
						},
					})
					_, _ = reader.ReadBytes('\n') // tool reply
					write(map[string]any{
						"jsonrpc": "2.0",
						"method":  "thread/tokenUsage/updated",
						"params": map[string]any{
							"threadId": tid,
							"turnId":   turnID,
							"tokenUsage": map[string]any{
								"total": map[string]any{
									"inputTokens":       2000,
									"cachedInputTokens": 1900,
									"outputTokens":      25,
								},
							},
						},
					})
					// Wait for client's turn/interrupt request to emit turn/completed.
				} else {
					write(map[string]any{
						"jsonrpc": "2.0",
						"method":  "turn/completed",
						"params": map[string]any{
							"threadId": tid,
							"turn":     map[string]any{"id": turnID, "status": "completed"},
						},
					})
				}

			case "early_exit_unsettled":
				turnID := fmt.Sprintf("turn-%d", turnSeq)
				if threadSeq == 1 {
					write(map[string]any{
						"jsonrpc": "2.0",
						"id":      7102,
						"method":  "item/tool/call",
						"params": map[string]any{
							"threadId": tid,
							"turnId":   turnID,
							"tool":     "subtitle_patch",
						},
					})
					_, _ = reader.ReadBytes('\n') // tool reply
					write(map[string]any{
						"jsonrpc": "2.0",
						"method":  "thread/tokenUsage/updated",
						"params": map[string]any{
							"threadId": tid,
							"turnId":   turnID,
							"tokenUsage": map[string]any{
								"total": map[string]any{
									"inputTokens":       2000,
									"cachedInputTokens": 1800,
									"outputTokens":      20,
								},
							},
						},
					})
					// Intentionally do NOT send turn/completed even on turn/interrupt.
				} else {
					write(map[string]any{
						"jsonrpc": "2.0",
						"method":  "turn/completed",
						"params": map[string]any{
							"threadId": tid,
							"turn":     map[string]any{"id": turnID, "status": "completed"},
						},
					})
				}

			case "interrupt_settles":
				turnID := fmt.Sprintf("turn-%d", turnSeq)
				if turnSeq == 1 {
					write(map[string]any{
						"jsonrpc": "2.0",
						"method":  "item/agentMessage/delta",
						"params": map[string]any{
							"threadId": tid,
							"turnId":   turnID,
							"delta":    "partial",
						},
					})
					// Wait for turn/interrupt to complete this turn cleanly.
				} else {
					write(map[string]any{
						"jsonrpc": "2.0",
						"method":  "turn/completed",
						"params": map[string]any{
							"threadId": tid,
							"turn":     map[string]any{"id": turnID, "status": "completed"},
						},
					})
				}

			case "early_exit_no_usage_then_real":
				turnID := fmt.Sprintf("turn-%d", turnSeq)
				write(map[string]any{
					"jsonrpc": "2.0",
					"id":      7200 + turnSeq,
					"method":  "item/tool/call",
					"params": map[string]any{
						"threadId": tid,
						"turnId":   turnID,
						"tool":     "subtitle_patch",
						"arguments": map[string]any{
							"ops": []map[string]any{{"seg_id": "s1", "op": "replace", "display_text": "润色文本"}},
						},
					},
				})
				_, _ = reader.ReadBytes('\n') // tool reply
				if turnSeq == 3 {
					// Turn 3 emits real server usage to calibrate watermark.
					write(map[string]any{
						"jsonrpc": "2.0",
						"method":  "thread/tokenUsage/updated",
						"params": map[string]any{
							"threadId": tid,
							"turnId":   turnID,
							"tokenUsage": map[string]any{
								"total": map[string]any{
									"inputTokens":       30000,
									"cachedInputTokens": 24000,
									"outputTokens":      120,
								},
								"last": map[string]any{
									"inputTokens":       12345,
									"cachedInputTokens": 10000,
									"outputTokens":      40,
								},
							},
						},
					})
				}
				// Wait for turn/interrupt to send turn/completed cleanly without usage on turns 1, 2, 4.

			case "cancel_unsettled":
				// Never sends turn/completed, even after turn/interrupt.
			}

		case "turn/interrupt":
			params, _ := req["params"].(map[string]any)
			tid, _ := params["threadId"].(string)
			turnID, _ := params["turnId"].(string)
			hasID := id != nil
			recordEvent(fmt.Sprintf("turn_interrupt id=%t threadId=%s turnId=%s", hasID, tid, turnID))
			if mode == "early_exit_settles" || mode == "early_exit_slow_settles" || mode == "interrupt_settles" || mode == "early_exit_no_usage_then_real" {
				if hasID && tid != "" && turnID != "" {
					if mode == "early_exit_slow_settles" {
						time.Sleep(280 * time.Millisecond)
					}
					write(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{}})
					write(map[string]any{
						"jsonrpc": "2.0",
						"method":  "turn/completed",
						"params": map[string]any{
							"threadId": tid,
							"turn":     map[string]any{"id": turnID, "status": "interrupted"},
						},
					})
				}
			}
		}
	}
}

func newFakePool(t *testing.T, mode string) (*CodexPool, string) {
	t.Helper()
	reportPath := t.TempDir() + "/events.log"
	t.Setenv("MYPELESS_FAKE_CODEXRPC_MODE", mode)
	t.Setenv("MYPELESS_FAKE_CODEXRPC_REPORT", reportPath)
	pool := NewCodexPool(CodexConfig{
		BinaryPath:   os.Args[0],
		Args:         []string{"-test.run=^TestHelperFakeCodexRPC$"},
		StartTimeout: 3 * time.Second,
		IdleTimeout:  30 * time.Second,
	})
	return pool, reportPath
}

func readReport(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return string(raw)
}

func TestPoolIsolationHardReject(t *testing.T) {
	for _, mode := range []string{"isolation_false", "sources_nonempty"} {
		t.Run(mode, func(t *testing.T) {
			pool, _ := newFakePool(t, mode)
			defer pool.Close()

			_, err := pool.OpenThread(t.Context(), ThreadInit{
				BaseInstructions: "Be concise.",
				Tools:            []ToolSpec{},
			})
			if !errors.Is(err, ErrCodexIsolationFailed) {
				t.Fatalf("expected ErrCodexIsolationFailed, got %v", err)
			}
			if pool.HasProcess() {
				t.Fatalf("expected process killed immediately on isolation failure")
			}
		})
	}
}

func TestPoolProbeModelDoesNotStartTurn(t *testing.T) {
	pool, report := newFakePool(t, "stream_text")
	defer pool.Close()

	model, err := pool.ProbeModel(t.Context())
	if err != nil {
		t.Fatalf("ProbeModel failed: %v", err)
	}
	if model != "fake-gpt-mini" {
		t.Fatalf("got model %q, want fake-gpt-mini", model)
	}
	if got := readReport(t, report); got != "" {
		t.Fatalf("ProbeModel must not start a turn, saw events: %q", got)
	}
}

func TestThreadRunTextTurnStreamingAndUsageDiff(t *testing.T) {
	pool, _ := newFakePool(t, "stream_text")
	defer pool.Close()

	thread, err := pool.OpenThread(t.Context(), ThreadInit{
		BaseInstructions: "Polish text.",
		Tools:            []ToolSpec{},
	})
	if err != nil {
		t.Fatalf("OpenThread failed: %v", err)
	}
	defer thread.Close()

	if thread.Effort() != "none" {
		t.Fatalf("expected lowest effort none, got %q", thread.Effort())
	}

	var usageEvents []domain.LLMCallUsage
	ctx := domain.WithLLMUsageObserver(t.Context(), func(u domain.LLMCallUsage) {
		usageEvents = append(usageEvents, u)
	})

	var deltas []string
	res1, err := thread.RunTextTurn(ctx, "hello", func(d string) {
		deltas = append(deltas, d)
	})
	if err != nil {
		t.Fatalf("RunTextTurn 1 failed: %v", err)
	}
	if res1.Text != "你好，世界！" || len(deltas) != 3 {
		t.Fatalf("unexpected stream result: text=%q deltas=%v", res1.Text, deltas)
	}
	if res1.InputTokens != 100 || res1.CachedTokens != 40 || res1.CacheWriteTokens != 10 || res1.OutputTokens != 20 {
		t.Fatalf("unexpected usage 1: %+v", res1)
	}

	// Second turn on the same thread reports incremental delta (200-100 = 100, etc.).
	res2, err := thread.RunTextTurn(ctx, "again", nil)
	if err != nil {
		t.Fatalf("RunTextTurn 2 failed: %v", err)
	}
	if res2.InputTokens != 100 || res2.CachedTokens != 40 || res2.CacheWriteTokens != 10 || res2.OutputTokens != 20 {
		t.Fatalf("expected incremental diff on turn 2, got %+v", res2)
	}
	if len(usageEvents) != 2 || usageEvents[0].Provider != "codex" || !usageEvents[0].InputIncludesCache || usageEvents[1].Model != "fake-gpt-mini" {
		t.Fatalf("unexpected usage events: %+v", usageEvents)
	}
}

func TestThreadRunTextTurnRejectsUnexpectedToolCall(t *testing.T) {
	pool, report := newFakePool(t, "unexpected_tool")
	defer pool.Close()

	thread, err := pool.OpenThread(t.Context(), ThreadInit{
		BaseInstructions: "No tools allowed.",
		Tools:            []ToolSpec{},
	})
	if err != nil {
		t.Fatalf("OpenThread failed: %v", err)
	}
	defer thread.Close()

	_, err = thread.RunTextTurn(t.Context(), "test", nil)
	if !errors.Is(err, ErrCodexIsolationFailed) {
		t.Fatalf("expected ErrCodexIsolationFailed on unexpected tool call, got %v", err)
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if r := readReport(t, report); containsAll(r, `"success":false`, "tools_disabled") {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("expected tools_disabled rejection written to server, report=%q", readReport(t, report))
}

func TestThreadRunTextTurnCancelSendsInterrupt(t *testing.T) {
	pool, report := newFakePool(t, "hang_until_interrupt")
	defer pool.Close()

	thread, err := pool.OpenThread(t.Context(), ThreadInit{
		BaseInstructions: "Stream slowly.",
		Tools:            []ToolSpec{},
	})
	if err != nil {
		t.Fatalf("OpenThread failed: %v", err)
	}
	defer thread.Close()

	ctx, cancel := context.WithCancel(t.Context())
	var sawDelta atomic.Bool
	go func() {
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if sawDelta.Load() {
				cancel()
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
		cancel()
	}()

	_, err = thread.RunTextTurn(ctx, "wait", func(string) {
		sawDelta.Store(true)
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if containsAll(readReport(t, report), "turn_interrupt") {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("expected turn/interrupt sent on cancel, report=%q", readReport(t, report))
}

func TestThreadRunTextTurnFailedStatus(t *testing.T) {
	pool, _ := newFakePool(t, "turn_failed")
	defer pool.Close()

	thread, err := pool.OpenThread(t.Context(), ThreadInit{BaseInstructions: "hi"})
	if err != nil {
		t.Fatalf("OpenThread failed: %v", err)
	}
	defer thread.Close()

	_, err = thread.RunTextTurn(t.Context(), "hi", nil)
	if !errors.Is(err, ErrCodexUnavailable) {
		t.Fatalf("expected ErrCodexUnavailable on failed turn, got %v", err)
	}
}

func TestSmartCatalogFilteringScoringAndOverrides(t *testing.T) {
	pool, report := newFakePool(t, "smart_catalog")
	defer pool.Close()

	cat, err := pool.ProbeCatalog(t.Context())
	if err != nil {
		t.Fatalf("ProbeCatalog failed: %v", err)
	}
	if got := readReport(t, report); got != "" {
		t.Fatalf("ProbeCatalog must not start a turn, got %q", got)
	}
	if cat.SelectedModel != "gpt-6-luna" || cat.SelectedDisplayName != "GPT-6 Luna" || cat.SelectedEffort != "none" || !cat.AutoSelected {
		t.Fatalf("unexpected auto selection: %+v", cat)
	}
	if len(cat.Models) != 3 {
		t.Fatalf("expected 3 text-capable models after filtering non-text models, got %d: %+v", len(cat.Models), cat.Models)
	}
	for _, m := range cat.Models {
		switch m.ID {
		case "gpt-6-luna", "gpt-5-mini", "my-proxy/custom-default":
		default:
			t.Fatalf("non-text model leaked into catalog: %+v", m)
		}
	}

	// Explicit override applies per thread without restarting subprocess.
	tAuto, err := pool.OpenThread(t.Context(), ThreadInit{BaseInstructions: "hi"})
	if err != nil {
		t.Fatalf("OpenThread auto failed: %v", err)
	}
	pid1 := tAuto.ProcessPID()
	if tAuto.Model() != "gpt-6-luna" || tAuto.Effort() != "none" {
		t.Fatalf("auto thread = (%q, %q), want (gpt-6-luna, none)", tAuto.Model(), tAuto.Effort())
	}
	_ = tAuto.Close()

	tOverride, err := pool.OpenThread(t.Context(), ThreadInit{
		BaseInstructions: "hi",
		Model:            "gpt-5-mini",
		ReasoningEffort:  "medium",
	})
	if err != nil {
		t.Fatalf("OpenThread override failed: %v", err)
	}
	if tOverride.ProcessPID() != pid1 {
		t.Fatalf("expected persistent subprocess reuse, got pid %d vs %d", tOverride.ProcessPID(), pid1)
	}
	if tOverride.Model() != "gpt-5-mini" || tOverride.Effort() != "medium" {
		t.Fatalf("override thread = (%q, %q), want (gpt-5-mini, medium)", tOverride.Model(), tOverride.Effort())
	}
	_ = tOverride.Close()

	// Unsupported explicit effort falls back to lowest supported effort.
	tFallbackEff, err := pool.OpenThread(t.Context(), ThreadInit{
		BaseInstructions: "hi",
		Model:            "my-proxy/custom-default",
		ReasoningEffort:  "none",
	})
	if err != nil {
		t.Fatalf("OpenThread fallback effort failed: %v", err)
	}
	if tFallbackEff.Effort() != "low" {
		t.Fatalf("expected unsupported effort none to fall back to low, got %q", tFallbackEff.Effort())
	}
	_ = tFallbackEff.Close()

	// Third-party/proxy model marked isDefault wins when no known family matches.
	thirdParty := filterTextModels([]codexModelInfo{
		{ID: "whisper-large-v3"},
		{ID: "vendor/other-model"},
		{ID: "vendor/custom-default", IsDefault: true, DefaultReasoningEffort: "medium"},
	})
	tpCat := selectFromCatalog(thirdParty, "", "")
	if tpCat.SelectedModel != "vendor/custom-default" || !tpCat.AutoSelected || tpCat.SelectedEffort != "medium" {
		t.Fatalf("unexpected third-party catalog selection: %+v", tpCat)
	}

	// Fallback picks first non-hidden text-capable model when no family or isDefault matches.
	fallbackOnly := filterTextModels([]codexModelInfo{
		{ID: "hidden-exp", Hidden: true},
		{ID: "visible-alpha"},
	})
	fbCat := selectFromCatalog(fallbackOnly, "", "")
	if fbCat.SelectedModel != "visible-alpha" || !fbCat.AutoSelected {
		t.Fatalf("unexpected fallback selection: %+v", fbCat)
	}
}

func containsAll(s string, subs ...string) bool {
	for _, sub := range subs {
		found := false
		for i := 0; i+len(sub) <= len(s); i++ {
			if s[i:i+len(sub)] == sub {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

func TestEarlyExitUsage(t *testing.T) {
	pool, _ := newFakePool(t, "late_usage")
	defer pool.Close()
	th, err := pool.OpenThread(t.Context(), ThreadInit{Tools: []ToolSpec{}})
	if err != nil {
		t.Fatal(err)
	}
	defer th.Close()
	for range 2 {
		res, err := th.RunToolTurn(t.Context(), ToolTurnOptions{Input: "edit", EarlyExit: func(string, json.RawMessage) bool { return true }}, nil)
		if err != nil || !res.EarlyExit || res.InputTokens != 4000 || res.CachedTokens != 3000 || res.ContextTokens != 3500 {
			t.Fatalf("usage %+v err %v", res, err)
		}
	}
}
func TestUsageFallbackAfterGap(t *testing.T) {
	u := turnUsage{gap: true}
	u.update([]byte(`{"tokenUsage":{"total":{"inputTokens":9000},"last":{"inputTokens":3100,"cachedInputTokens":2700}}}`))
	if u.delta.InputTokens != 3100 || u.delta.CachedInputTokens != 2700 || u.baseline.InputTokens != 9000 {
		t.Fatal(u)
	}
	u = turnUsage{}
	u.update([]byte(`{"token_usage":{"last":{"input_tokens":42,"output_tokens":5}}}`))
	if u.delta.InputTokens != 42 || u.delta.OutputTokens != 5 {
		t.Fatal(u)
	}
}

func TestTurnInterruptRequestIncludesThreadAndTurnID(t *testing.T) {
	t.Run("early exit settles cleanly and keeps thread reusable", func(t *testing.T) {
		pool, report := newFakePool(t, "early_exit_settles")
		defer pool.Close()

		th, err := pool.OpenThread(t.Context(), ThreadInit{Tools: []ToolSpec{}})
		if err != nil {
			t.Fatalf("OpenThread failed: %v", err)
		}
		defer th.Close()

		start := time.Now()
		res, err := th.RunToolTurn(t.Context(), ToolTurnOptions{
			Input:       "final",
			RejectDirty: true,
			EarlyExit:   func(string, json.RawMessage) bool { return true },
		}, func(context.Context, string, json.RawMessage) (json.RawMessage, bool) {
			return json.RawMessage(`{"ok":true}`), true
		})
		if err != nil {
			t.Fatalf("turn 1 failed: %v", err)
		}
		if !res.EarlyExit || res.InputTokens != 2000 || res.CachedTokens != 1900 {
			t.Fatalf("unexpected turn 1 result: %+v", res)
		}
		if elapsed := time.Since(start); elapsed > time.Second {
			t.Fatalf("expected fast clean settle, took %v", elapsed)
		}
		if th.Dirty() || !th.Healthy() {
			t.Fatalf("expected clean healthy thread after settled early exit, dirty=%v healthy=%v", th.Dirty(), th.Healthy())
		}

		wantInterrupt := fmt.Sprintf("turn_interrupt id=true threadId=%s turnId=turn-1", th.ID())
		if got := readReport(t, report); !containsAll(got, wantInterrupt) {
			t.Fatalf("expected %q in report, got:\n%s", wantInterrupt, got)
		}

		// Subsequent turn on the SAME thread succeeds with RejectDirty=true.
		if _, err := th.RunToolTurn(t.Context(), ToolTurnOptions{Input: "next", RejectDirty: true}, nil); err != nil {
			t.Fatalf("turn 2 on cleanly settled thread failed: %v", err)
		}
	})

	t.Run("cancel sends request with threadId and turnId and settles cleanly", func(t *testing.T) {
		pool, report := newFakePool(t, "interrupt_settles")
		defer pool.Close()

		th, err := pool.OpenThread(t.Context(), ThreadInit{Tools: []ToolSpec{}})
		if err != nil {
			t.Fatalf("OpenThread failed: %v", err)
		}
		defer th.Close()

		ctx, cancel := context.WithCancel(t.Context())
		var sawDelta atomic.Bool
		go func() {
			deadline := time.Now().Add(2 * time.Second)
			for time.Now().Before(deadline) {
				if sawDelta.Load() {
					cancel()
					return
				}
				time.Sleep(5 * time.Millisecond)
			}
			cancel()
		}()

		_, err = th.RunTextTurn(ctx, "wait", func(string) { sawDelta.Store(true) })
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
		if th.Dirty() || !th.Healthy() {
			t.Fatalf("expected clean thread after settled cancel, dirty=%v healthy=%v", th.Dirty(), th.Healthy())
		}
		wantInterrupt := fmt.Sprintf("turn_interrupt id=true threadId=%s turnId=turn-1", th.ID())
		if got := readReport(t, report); !containsAll(got, wantInterrupt) {
			t.Fatalf("expected %q in report, got:\n%s", wantInterrupt, got)
		}
		if _, err := th.RunToolTurn(t.Context(), ToolTurnOptions{Input: "after_cancel", RejectDirty: true}, nil); err != nil {
			t.Fatalf("subsequent turn on cleanly settled thread failed: %v", err)
		}
	})
}

func TestEarlyExitUnsettledMarksDirtyAndBlocksReuse(t *testing.T) {
	pool, report := newFakePool(t, "early_exit_unsettled")
	defer pool.Close()

	th1, err := pool.OpenThread(t.Context(), ThreadInit{Tools: []ToolSpec{}})
	if err != nil {
		t.Fatalf("OpenThread 1 failed: %v", err)
	}
	defer th1.Close()

	start := time.Now()
	res, err := th1.RunToolTurn(t.Context(), ToolTurnOptions{
		Input:       "final",
		RejectDirty: true,
		EarlyExit:   func(string, json.RawMessage) bool { return true },
	}, func(context.Context, string, json.RawMessage) (json.RawMessage, bool) {
		return json.RawMessage(`{"ok":true}`), true
	})
	if err != nil {
		t.Fatalf("turn 1 failed: %v", err)
	}
	if !res.EarlyExit {
		t.Fatalf("expected EarlyExit=true, got %+v", res)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("expected bounded settle grace, took %v", elapsed)
	}
	if !th1.Dirty() || th1.Healthy() {
		t.Fatalf("expected dirty thread when turn/completed not received, dirty=%v healthy=%v", th1.Dirty(), th1.Healthy())
	}

	wantInterrupt := fmt.Sprintf("turn_interrupt id=true threadId=%s turnId=turn-1", th1.ID())
	if got := readReport(t, report); !containsAll(got, wantInterrupt) {
		t.Fatalf("expected %q in report, got:\n%s", wantInterrupt, got)
	}

	// Reusing dirty thread with RejectDirty=true must fail immediately without sending turn/start.
	if _, err := th1.RunToolTurn(t.Context(), ToolTurnOptions{Input: "must_reject", RejectDirty: true}, nil); !errors.Is(err, ErrCodexThreadDirty) {
		t.Fatalf("expected ErrCodexThreadDirty, got %v", err)
	}
	if got := readReport(t, report); containsAll(got, "turn_start:2") {
		t.Fatalf("dirty thread must not dispatch a second turn/start, report:\n%s", got)
	}

	// Opening a fresh thread on the same pooled subprocess succeeds immediately.
	th2, err := pool.OpenThread(t.Context(), ThreadInit{Tools: []ToolSpec{}, RotationReason: "dirty"})
	if err != nil {
		t.Fatalf("OpenThread 2 failed: %v", err)
	}
	defer th2.Close()
	if th2.ProcessPID() != th1.ProcessPID() {
		t.Fatalf("expected shared subprocess reuse, got pid %d vs %d", th2.ProcessPID(), th1.ProcessPID())
	}
	if _, err := th2.RunToolTurn(t.Context(), ToolTurnOptions{Input: "fresh", RejectDirty: true}, nil); err != nil {
		t.Fatalf("fresh thread turn failed: %v", err)
	}
}

func TestCancelUnsettledMarksDirtyAndBlocksReuse(t *testing.T) {
	pool, report := newFakePool(t, "cancel_unsettled")
	defer pool.Close()

	th, err := pool.OpenThread(t.Context(), ThreadInit{Tools: []ToolSpec{}})
	if err != nil {
		t.Fatalf("OpenThread failed: %v", err)
	}
	defer th.Close()

	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Millisecond)
	defer cancel()

	_, err = th.RunToolTurn(ctx, ToolTurnOptions{Input: "hang", RejectDirty: true}, nil)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected DeadlineExceeded, got %v", err)
	}
	if !th.Dirty() || th.Healthy() {
		t.Fatalf("expected dirty thread after unsettled cancel, dirty=%v healthy=%v", th.Dirty(), th.Healthy())
	}
	wantInterrupt := fmt.Sprintf("turn_interrupt id=true threadId=%s turnId=turn-1", th.ID())
	if got := readReport(t, report); !containsAll(got, wantInterrupt) {
		t.Fatalf("expected %q in report, got:\n%s", wantInterrupt, got)
	}
	if _, err := th.RunToolTurn(t.Context(), ToolTurnOptions{Input: "must_reject", RejectDirty: true}, nil); !errors.Is(err, ErrCodexThreadDirty) {
		t.Fatalf("expected ErrCodexThreadDirty on dirty thread, got %v", err)
	}
}

func TestFormatModelDisplayNameStripsVendorPrefix(t *testing.T) {
	cases := []struct {
		id          string
		displayName string
		want        string
	}{
		{"happeny/gpt-6-luna", "", "GPT-6 Luna"},
		{"happeny/gpt-6-luna", "happeny/gpt-6-luna", "GPT-6 Luna"},
		{"happeny/gpt-6-luna", "gpt-6-luna", "GPT-6 Luna"},
		{"happeny/gpt-6-luna", "GPT-6 Luna", "GPT-6 Luna"},
		{"openai/gpt-4o-mini", "", "GPT-4o Mini"},
		{"anthropic/claude-3.7-sonnet-20250219", "", "Claude 3.7 Sonnet"},
		{"my-proxy/custom-default", "my-proxy/custom-default", "custom-default"},
	}
	for _, tc := range cases {
		if got := FormatModelDisplayName(tc.id, tc.displayName); got != tc.want {
			t.Errorf("FormatModelDisplayName(%q, %q) = %q, want %q", tc.id, tc.displayName, got, tc.want)
		}
	}
}

func TestEarlyExitSettlesWithinExtendedGrace(t *testing.T) {
	pool, _ := newFakePool(t, "early_exit_slow_settles")
	defer pool.Close()

	th, err := pool.OpenThread(t.Context(), ThreadInit{Tools: []ToolSpec{}})
	if err != nil {
		t.Fatalf("OpenThread failed: %v", err)
	}
	defer th.Close()

	res, err := th.RunToolTurn(t.Context(), ToolTurnOptions{
		Input:       "live",
		RejectDirty: true,
		EarlyExit:   func(string, json.RawMessage) bool { return true },
	}, func(context.Context, string, json.RawMessage) (json.RawMessage, bool) {
		return json.RawMessage(`{"ok":true}`), true
	})
	if err != nil {
		t.Fatalf("turn 1 failed: %v", err)
	}
	if !res.EarlyExit {
		t.Fatalf("expected EarlyExit=true, got %+v", res)
	}
	if th.Dirty() || !th.Healthy() {
		t.Fatalf("expected clean healthy warm thread when turn/completed arrives at 280ms (<500ms earlyExitSettleGrace), dirty=%v healthy=%v", th.Dirty(), th.Healthy())
	}
	if _, err := th.RunToolTurn(t.Context(), ToolTurnOptions{Input: "next", RejectDirty: true}, nil); err != nil {
		t.Fatalf("expected warm thread reuse on turn 2, got %v", err)
	}
}

func TestIdleTimerProtectsActiveTurn(t *testing.T) {
	pool, _ := newFakePool(t, "stream_text")
	defer pool.Close()
	pool.cfg.IdleTimeout = 100 * time.Millisecond
	thread, err := pool.OpenThread(t.Context(), ThreadInit{})
	if err != nil {
		t.Fatal(err)
	}
	defer thread.Close()
	var once sync.Once
	_, err = thread.RunTextTurn(t.Context(), "hello", func(string) {
		once.Do(func() {
			time.Sleep(200 * time.Millisecond)
			if !pool.HasProcess() {
				t.Error("pool closed during turn")
			}
		})
	})
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for pool.HasProcess() && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if pool.HasProcess() {
		t.Fatal("idle timer did not rearm")
	}
}

func TestStickySessionLimitsAndTrackSlowTurn(t *testing.T) {
	if MaxSessionInputTokens != 160000 {
		t.Fatalf("MaxSessionInputTokens = %d, want 160000", MaxSessionInputTokens)
	}
	if MaxSessionTurns != 512 {
		t.Fatalf("MaxSessionTurns = %d, want 512", MaxSessionTurns)
	}
	if MaxSessionIdleTTL != 4*time.Hour {
		t.Fatalf("MaxSessionIdleTTL = %v, want 4h", MaxSessionIdleTTL)
	}
	if defaultCodexIdleClose != MaxSessionIdleTTL+15*time.Minute {
		t.Fatalf("defaultCodexIdleClose = %v, want %v", defaultCodexIdleClose, MaxSessionIdleTTL+15*time.Minute)
	}
	if SlowLatencyInputTokens != 64000 || SlowLatencyTurnThreshold != 8*time.Second || SlowLatencyConsecutiveTurns != 2 {
		t.Fatalf("unexpected slow latency thresholds: tokens=%d dur=%v turns=%d",
			SlowLatencyInputTokens, SlowLatencyTurnThreshold, SlowLatencyConsecutiveTurns)
	}

	// Below 64k tokens: even slow turns never increment streak.
	if got := TrackSlowTurn(0, 63999, 12*time.Second, 0, 0); got != 0 {
		t.Fatalf("expected streak 0 below 64k tokens, got %d", got)
	}
	// First slow turn at >=64k increments to 1 (does not rotate yet).
	streak := TrackSlowTurn(0, 64000, 8*time.Second, 0, 0)
	if streak != 1 {
		t.Fatalf("expected streak 1 on first slow turn, got %d", streak)
	}
	// Normal turn (<8s) immediately resets streak to 0.
	streak = TrackSlowTurn(streak, 80000, 7999*time.Millisecond, 0, 0)
	if streak != 0 {
		t.Fatalf("expected streak reset to 0 after fast turn, got %d", streak)
	}
	// Two consecutive slow turns >=8s at >=64k reach SlowLatencyConsecutiveTurns (2).
	streak = TrackSlowTurn(0, 64000, 8*time.Second, 0, 0)
	streak = TrackSlowTurn(streak, 70000, 9*time.Second, 0, 0)
	if streak != SlowLatencyConsecutiveTurns {
		t.Fatalf("expected streak %d after 2 consecutive slow turns, got %d", SlowLatencyConsecutiveTurns, streak)
	}

	// History preserves slow_latency as an explicit rotation reason.
	th := &Thread{threadID: "thr-slow", rotationReason: "slow_latency"}
	h := th.beginHistoryLocked(t.Context())
	if h.turn.RotationReason != "slow_latency" {
		t.Fatalf("history RotationReason = %q, want slow_latency", h.turn.RotationReason)
	}
}

type fakeHarnessHistoryStore struct {
	domain.HarnessHistoryStore
	mu    sync.Mutex
	turns []domain.HarnessTurn
}

func (s *fakeHarnessHistoryStore) AppendHarnessTurn(_ context.Context, _ domain.HarnessSession, turn domain.HarnessTurn) error {
	s.mu.Lock()
	s.turns = append(s.turns, turn)
	s.mu.Unlock()
	return nil
}

func (s *fakeHarnessHistoryStore) LinkHarnessTurn(context.Context, string, int64) error { return nil }
func (s *fakeHarnessHistoryStore) EndHarnessSession(context.Context, string, time.Time) error {
	return nil
}
func (s *fakeHarnessHistoryStore) DeleteHarnessSession(context.Context, string) error { return nil }

func TestEarlyExitTokenWatermarkEstimationCalibrationAndHistory(t *testing.T) {
	pool, _ := newFakePool(t, "early_exit_no_usage_then_real")
	defer pool.Close()

	th, err := pool.OpenThread(t.Context(), ThreadInit{
		BaseInstructions:      "You are Mypeless Subtitle Canvas Agent.",
		DeveloperInstructions: "Polish dictated segments cleanly.",
		Tools: []ToolSpec{
			{Type: "function", Name: "subtitle_patch", Description: "Edit segments", InputSchema: json.RawMessage(`{"type":"object"}`)},
		},
	})
	if err != nil {
		t.Fatalf("OpenThread failed: %v", err)
	}

	histStore := &fakeHarnessHistoryStore{}
	var billed []domain.LLMCallUsage
	ctx := WithHistory(t.Context(), histStore, "Herdr", domain.UsageFeatureLivePolish, nil)
	ctx = domain.WithLLMUsageObserver(ctx, func(u domain.LLMCallUsage) {
		billed = append(billed, u)
	})

	runTurn := func(input string) ToolTurnResult {
		res, err := th.RunToolTurn(ctx, ToolTurnOptions{
			Kind:        "live_canvas",
			Input:       input,
			RejectDirty: true,
			EarlyExit:   func(string, json.RawMessage) bool { return true },
		}, func(context.Context, string, json.RawMessage) (json.RawMessage, bool) {
			return json.RawMessage(`{"ok":true,"results":[{"seg_id":"s1","applied":true}]}`), true
		})
		if err != nil {
			t.Fatalf("RunToolTurn(%q) failed: %v", input, err)
		}
		return res
	}

	// Turn 1: EarlyExit without server usage -> conservative estimate > initPromptTokens, CacheUnknown=true, no fake billing.
	r1 := runTurn("<canvas_delta><seg id=\"s1\">第一段语音内容</seg></canvas_delta>")
	if !r1.EarlyExit || !r1.EstimatedTokens || !r1.CacheUnknown || r1.ContextTokens <= 0 || r1.InputTokens != r1.ContextTokens {
		t.Fatalf("turn 1 unexpected estimated result: %+v", r1)
	}
	if len(billed) != 0 {
		t.Fatalf("estimated early-exit turn must not emit billing usage, got %+v", billed)
	}

	// Turn 2: Second EarlyExit without server usage -> strictly monotonically increasing estimate.
	r2 := runTurn("<canvas_delta><seg id=\"s2\">第二段更长一些的语音输入测试文本</seg></canvas_delta>")
	if !r2.EarlyExit || !r2.EstimatedTokens || !r2.CacheUnknown || r2.ContextTokens <= r1.ContextTokens {
		t.Fatalf("turn 2 expected monotonic growth over r1=%d, got %+v", r1.ContextTokens, r2)
	}

	// Turn 3: Real server usage arrives -> exact calibration to 12345, CacheUnknown=false, real billing emitted.
	r3 := runTurn("<canvas_delta><seg id=\"s3\">第三段校准轮</seg></canvas_delta>")
	if r3.EstimatedTokens || r3.CacheUnknown || r3.ContextTokens != 12345 || r3.CachedTokens != 10000 {
		t.Fatalf("turn 3 expected exact calibration to 12345/10000, got %+v", r3)
	}
	if len(billed) != 1 || billed[0].InputTokens != 12345 || billed[0].CacheReadTokens != 10000 {
		t.Fatalf("expected 1 real billing call on turn 3, got %+v", billed)
	}

	// Turn 4: Subsequent EarlyExit without server usage builds on calibrated 12345.
	r4 := runTurn("<canvas_delta><seg id=\"s4\">第四段继续估算</seg></canvas_delta>")
	if !r4.EarlyExit || !r4.EstimatedTokens || !r4.CacheUnknown || r4.ContextTokens <= 12345 {
		t.Fatalf("turn 4 expected estimate growing above calibrated 12345, got %+v", r4)
	}

	// Close thread and wait for async harness history writes to flush.
	_ = th.Close()
	th.historyWrites.Wait()

	histStore.mu.Lock()
	turns := append([]domain.HarnessTurn(nil), histStore.turns...)
	histStore.mu.Unlock()
	if len(turns) != 4 {
		t.Fatalf("expected 4 harness turns persisted, got %d", len(turns))
	}
	byIdx := make(map[int]domain.HarnessTurn, len(turns))
	for _, ht := range turns {
		byIdx[ht.TurnIndex] = ht
	}
	if byIdx[1].InputTokens != r1.ContextTokens || byIdx[1].CachedTokens != 0 {
		t.Fatalf("harness turn 1 mismatch: got %+v want input=%d", byIdx[1], r1.ContextTokens)
	}
	if byIdx[2].InputTokens != r2.ContextTokens || byIdx[2].InputTokens <= byIdx[1].InputTokens {
		t.Fatalf("harness turn 2 mismatch: got %+v want input=%d", byIdx[2], r2.ContextTokens)
	}
	if byIdx[3].InputTokens != 12345 || byIdx[3].CachedTokens != 10000 {
		t.Fatalf("harness turn 3 mismatch: got %+v", byIdx[3])
	}
	if byIdx[4].InputTokens != r4.ContextTokens || byIdx[4].InputTokens <= 12345 || byIdx[4].CachedTokens != 0 {
		t.Fatalf("harness turn 4 mismatch: got %+v want input=%d", byIdx[4], r4.ContextTokens)
	}
}

func TestCodexPoolWarmupStartsProcessWithoutTurn(t *testing.T) {
	report := t.TempDir() + "/events.log"
	t.Setenv("MYPELESS_FAKE_CODEXRPC_MODE", "smart_catalog")
	t.Setenv("MYPELESS_FAKE_CODEXRPC_REPORT", report)
	pool := NewCodexPool(CodexConfig{
		BinaryPath:   os.Args[0],
		Args:         []string{"-test.run=^TestHelperFakeCodexRPC$"},
		StartTimeout: 3 * time.Second,
		IdleTimeout:  30 * time.Second,
	})
	defer pool.Close()

	if err := pool.Warmup(t.Context()); err != nil {
		t.Fatalf("Warmup failed: %v", err)
	}
	if _, err := os.Stat(report); !errors.Is(err, os.ErrNotExist) {
		data, _ := os.ReadFile(report)
		t.Fatalf("Warmup must not start any thread or turn, got events:\n%s", data)
	}
}

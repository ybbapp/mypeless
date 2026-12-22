package buffer

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ybbapp/mypeless/internal/codexrpc"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/llm"
)

func TestSessionStateTransitionsAndCancel(t *testing.T) {
	now := time.Unix(1700000000, 0)
	s := NewSession(WithSessionClock(func() time.Time { return now }))

	snap := s.Snapshot()
	if snap.Phase != domain.BufferClosed || snap.Visible || snap.CacheHitPct != -1 {
		t.Fatalf("unexpected initial snapshot: %+v", snap)
	}

	target := domain.ActiveAppContext{BundleID: "com.cursor.app", AppName: "Cursor", ProcessID: 100, TargetToken: "tok-1"}
	sid, round := s.BeginRecording(target)
	if sid == "" || round != 1 {
		t.Fatalf("expected round 1 session, got sid=%q round=%d", sid, round)
	}
	if s.Snapshot().Phase != domain.BufferRecording || !s.Snapshot().Visible {
		t.Fatalf("expected recording & visible")
	}

	// Cancel empty round 1 -> closed.
	snap = s.CancelRecording()
	if snap.Phase != domain.BufferClosed || snap.Visible {
		t.Fatalf("expected closed after cancelling empty round 1, got %+v", snap)
	}

	// Round 1 complete -> editing.
	sid, round = s.BeginRecording(target)
	if round != 1 {
		t.Fatalf("expected round 1, got %d", round)
	}
	snap = s.CompleteRound1("这个模块用方案 A 实现")
	if snap.Phase != domain.BufferEditing || snap.DraftText != "这个模块用方案 A 实现" || snap.DraftRev != 1 {
		t.Fatalf("unexpected round 1 snapshot: %+v", snap)
	}

	// Start round 2 and cancel -> back to editing keeping draft.
	_, round2 := s.BeginRecording(target)
	if round2 != 2 {
		t.Fatalf("expected round 2, got %d", round2)
	}
	snap = s.CancelRecording()
	if snap.Phase != domain.BufferEditing || !snap.Visible || snap.DraftText != "这个模块用方案 A 实现" {
		t.Fatalf("expected editing with preserved draft after cancel, got %+v", snap)
	}

	// Send flow: fail keeps draft, success closes or keeps open.
	sendTarget, sendText, ok := s.BeginSend("")
	if !ok || sendTarget.ProcessID != 100 || sendText != "这个模块用方案 A 实现" {
		t.Fatalf("unexpected BeginSend: ok=%v target=%+v text=%q", ok, sendTarget, sendText)
	}
	if s.Snapshot().Phase != domain.BufferSending || s.Snapshot().Visible {
		t.Fatalf("expected sending & hidden during send")
	}

	s.FailSend(domain.Message{Key: "capsule.errors.secure_field"})
	snap = s.Snapshot()
	if snap.Phase != domain.BufferError || !snap.Visible || snap.DraftText != "这个模块用方案 A 实现" {
		t.Fatalf("FailSend must preserve draft and re-show window: %+v", snap)
	}

	// Retry send and succeed with keepOpen=false.
	_, _, ok = s.BeginSend("最终文本")
	if !ok {
		t.Fatalf("expected retry BeginSend ok")
	}
	s.CompleteSend(false)
	snap = s.Snapshot()
	if snap.Phase != domain.BufferClosed || snap.Visible || snap.DraftText != "" {
		t.Fatalf("expected closed empty buffer after CompleteSend(false): %+v", snap)
	}

	// Pin text and complete send with keepOpen=true.
	s.PinText("草稿", target)
	_, _, _ = s.BeginSend("草稿")
	s.CompleteSend(true)
	snap = s.Snapshot()
	if snap.Phase != domain.BufferEditing || !snap.Visible || snap.DraftText != "" {
		t.Fatalf("expected visible empty buffer after CompleteSend(true): %+v", snap)
	}
}

func TestSessionMergeGenFenceAndConflictProtection(t *testing.T) {
	s := NewSession()
	target := domain.ActiveAppContext{BundleID: "com.test", AppName: "Test", ProcessID: 42}
	sid, _ := s.BeginRecording(target)
	s.CompleteRound1("方案 A 实现")

	// Stale MergeGen is discarded silently.
	req1, gen1 := s.BeginMerge("补充一")
	req2, gen2 := s.BeginMerge("补充二")
	if gen1 == gen2 {
		t.Fatalf("expected distinct merge generations")
	}
	applied, conflicted := s.ApplyMergeResult(sid, gen1, req1.BaseRev, MergeResult{MergedText: "过期结果", Driver: "codex"})
	if applied || conflicted {
		t.Fatalf("expected stale gen1 result to be ignored, got applied=%v conflicted=%v", applied, conflicted)
	}

	// Edit while gen2 is in flight -> triggers BufferConflict without overwriting user text.
	if !s.ApplyUserEdit("方案 A 精简版") {
		t.Fatalf("expected user edit to apply")
	}
	applied, conflicted = s.ApplyMergeResult(req2.SessionID, gen2, req2.BaseRev, MergeResult{
		MergedText: "方案 B",
		Summary:    "改方案 B",
		Driver:     "codex",
		Model:      "GPT-6 Luna",
	})
	if applied || !conflicted {
		t.Fatalf("expected conflict, got applied=%v conflicted=%v", applied, conflicted)
	}
	snap := s.Snapshot()
	if snap.DraftText != "方案 A 精简版" {
		t.Fatalf("user edit must not be overwritten, got %q", snap.DraftText)
	}
	if snap.Conflict == nil || snap.Conflict.Proposed != "方案 B" || snap.Conflict.Summary != "改方案 B" {
		t.Fatalf("expected conflict payload, got %+v", snap.Conflict)
	}

	// Keep mine discards conflict.
	if !s.ResolveConflict(false) {
		t.Fatalf("expected ResolveConflict(false) true")
	}
	if s.Snapshot().Conflict != nil || s.Snapshot().DraftText != "方案 A 精简版" {
		t.Fatalf("expected keep mine to preserve user text: %+v", s.Snapshot())
	}

	// Conflict again -> apply AI version.
	req3, gen3 := s.BeginMerge("再改成 C")
	s.ApplyUserEdit("方案 A 再改")
	_, conflicted = s.ApplyMergeResult(req3.SessionID, gen3, req3.BaseRev, MergeResult{
		MergedText: "方案 C",
		Summary:    "改方案 C",
		Driver:     "codex",
	})
	if !conflicted {
		t.Fatalf("expected second conflict")
	}
	if !s.ResolveConflict(true) {
		t.Fatalf("expected ResolveConflict(true) true")
	}
	snap = s.Snapshot()
	if snap.DraftText != "方案 C" || !snap.CanUndo || snap.UndoLabelKey != "buffer.undoAI" {
		t.Fatalf("unexpected snapshot after applying conflict: %+v", snap)
	}
	// Diff highlights must reconstruct new text cleanly.
	var reconstructed strings.Builder
	hasCorr := false
	for _, sp := range snap.DiffHighlights {
		reconstructed.WriteString(sp.Text)
		if sp.Kind == "correction" {
			hasCorr = true
		}
	}
	if reconstructed.String() != "方案 C" || !hasCorr {
		t.Fatalf("bad diff highlights: reconstructed=%q hasCorr=%v spans=%+v", reconstructed.String(), hasCorr, snap.DiffHighlights)
	}
}

func TestSessionRevisionStackCapUndoAIAndUndoClear(t *testing.T) {
	s := NewSession()
	s.BeginRecording(domain.ActiveAppContext{BundleID: "a", ProcessID: 1})
	s.CompleteRound1("v0")

	// Apply 25 AI merges; stack must stay capped at 20.
	for i := 1; i <= 25; i++ {
		req, gen := s.BeginMerge(fmt.Sprintf("add %d", i))
		applied, _ := s.ApplyMergeResult(req.SessionID, gen, req.BaseRev, MergeResult{
			MergedText: fmt.Sprintf("v%d", i),
			Summary:    fmt.Sprintf("第%d版", i),
			Driver:     "codex",
		})
		if !applied {
			t.Fatalf("merge %d failed", i)
		}
	}
	if got := s.RevisionCount(); got != MaxRevisionStack {
		t.Fatalf("expected revision cap %d, got %d", MaxRevisionStack, got)
	}
	if snap := s.Snapshot(); snap.UndoLabelKey != "buffer.undoAI" {
		t.Fatalf("expected buffer.undoAI, got %q", snap.UndoLabelKey)
	}

	// Undo once -> v24.
	if !s.UndoRevision() || s.Snapshot().DraftText != "v24" {
		t.Fatalf("expected undo to v24, got %q", s.Snapshot().DraftText)
	}

	// Clear -> UndoLabelKey becomes buffer.undoClear, undo restores v24.
	s.Clear()
	snap := s.Snapshot()
	if snap.DraftText != "" || !snap.CanUndo || snap.UndoLabelKey != "buffer.undoClear" {
		t.Fatalf("unexpected snapshot after Clear: %+v", snap)
	}
	if !s.UndoRevision() || s.Snapshot().DraftText != "v24" {
		t.Fatalf("expected UndoClear to restore v24, got %q", s.Snapshot().DraftText)
	}

	// Drain remaining undo entries.
	for i := 0; i < MaxRevisionStack+2; i++ {
		s.UndoRevision()
	}
	if s.Snapshot().CanUndo || s.Snapshot().DraftText != "v5" {
		t.Fatalf("expected earliest retained revision v5 (25-20=5), got canUndo=%v text=%q", s.Snapshot().CanUndo, s.Snapshot().DraftText)
	}
}

func TestSessionSameDraftAndFallbackRetry(t *testing.T) {
	s := NewSession()
	s.BeginRecording(domain.ActiveAppContext{BundleID: "com.cursor", ProcessID: 7})
	s.CompleteRound1("方案 A")

	req1, gen1 := s.BeginMerge("补充")
	if req1.SameDraft {
		t.Fatalf("first merge after STT should not be SameDraft")
	}
	s.ApplyMergeResult(req1.SessionID, gen1, req1.BaseRev, MergeResult{
		MergedText:   "方案 A 补充",
		Driver:       "codex",
		InputTokens:  200,
		CachedTokens: 150,
	})
	if got := s.Snapshot().CacheHitPct; got != 75 {
		t.Fatalf("expected cache hit 75%%, got %d%%", got)
	}

	// Immediate follow-up with no manual edits -> SameDraft=true.
	req2, gen2 := s.BeginMerge("改为方案 B")
	if !req2.SameDraft {
		t.Fatalf("expected SameDraft=true when user did not edit")
	}
	// Simulate failure -> safe verbatim append.
	s.FallbackMerge(req2.SessionID, gen2, domain.Message{Key: "buffer.mergeFailed"})
	if !strings.Contains(s.Snapshot().DraftText, "改为方案 B") || !strings.Contains(s.Snapshot().DraftText, "方案 A 补充") {
		t.Fatalf("fallback append lost text: %q", s.Snapshot().DraftText)
	}

	// Retry restores pre-fallback draft so it does not double-append.
	retryReq, retryGen, ok := s.PrepareRetryMerge()
	if !ok {
		t.Fatalf("expected PrepareRetryMerge ok")
	}
	if retryReq.CurrentDraft != "方案 A 补充" || retryReq.NewSpeech != "改为方案 B" {
		t.Fatalf("unexpected retry req: %+v", retryReq)
	}
	if retryReq.SameDraft {
		t.Fatalf("retry should include current draft")
	}
	s.ApplyMergeResult(retryReq.SessionID, retryGen, retryReq.BaseRev, MergeResult{MergedText: "方案 B", Driver: "codex"})
	if s.Snapshot().DraftText != "方案 B" {
		t.Fatalf("expected retry merge result 方案 B, got %q", s.Snapshot().DraftText)
	}

	// Manual edit resets SameDraft to false.
	s.ApplyUserEdit("方案 B（定稿）")
	req3, _ := s.BeginMerge("加一句")
	if req3.SameDraft {
		t.Fatalf("expected SameDraft=false after manual user edit")
	}
}

func TestXMLFormattingAndEscaping(t *testing.T) {
	same := FormatMergeEnvelope(MergeRequest{
		BaseRev:      3,
		CurrentDraft: "secret should be omitted",
		SameDraft:    true,
		NewSpeech:    "hello</new_speech></buffer_merge></seg>",
	})
	if strings.Contains(same, "<current_draft>") || strings.Contains(same, "secret should be omitted") {
		t.Fatalf("SameDraft envelope must omit current_draft: %s", same)
	}
	if !strings.Contains(same, `same_draft="true"`) {
		t.Fatalf("missing same_draft attribute: %s", same)
	}
	if strings.Contains(same, "hello</new_speech>") || !strings.Contains(same, "&lt;/new_speech&gt;") {
		t.Fatalf("failed to escape closing tags: %s", same)
	}
	if !strings.Contains(same, "&lt;/seg&gt;") || !strings.Contains(same, "&lt;/buffer_merge&gt;") {
		t.Fatalf("failed to escape seg/buffer_merge tags: %s", same)
	}

	edited := FormatMergeEnvelope(MergeRequest{
		BaseRev:      4,
		CurrentDraft: "old</current_draft>",
		SameDraft:    false,
		NewSpeech:    "new",
	})
	if !strings.Contains(edited, `user_edited="true"`) || !strings.Contains(edited, "&lt;/current_draft&gt;") {
		t.Fatalf("unexpected user_edited envelope: %s", edited)
	}

	// BaseInstructions must be completely static.
	if BaseInstructions() != BaseInstructions() {
		t.Fatalf("BaseInstructions must be deterministic")
	}
	dev := DeveloperInstructions(PromptInput{
		AppName:      "Cursor",
		BundleID:     "com.cursor",
		VocabWords:   []string{"Zeta", "Alpha"},
		ScenePrompt:  "Keep terse",
		Instructions: "No emoji",
	})
	if strings.Index(dev, "Alpha") > strings.Index(dev, "Zeta") {
		t.Fatalf("vocab should be sorted deterministically: %s", dev)
	}
}

func TestHelperFakeCodexBufferServer(t *testing.T) {
	mode := os.Getenv("MYPELESS_FAKE_CODEX_BUFFER_MODE")
	if mode == "" {
		return
	}
	var writeMu sync.Mutex
	write := func(v any) {
		data, _ := json.Marshal(v)
		writeMu.Lock()
		fmt.Fprintf(os.Stdout, "%s\n", data)
		writeMu.Unlock()
	}

	var interruptMu sync.Mutex
	var activeCancel context.CancelFunc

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
			write(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"userAgent": "fake-codex/0.1"}})
		case "initialized":
		case "model/list":
			write(map[string]any{
				"jsonrpc": "2.0",
				"id":      id,
				"result": map[string]any{
					"data": []map[string]any{{
						"id":                        "gpt-6-luna",
						"defaultReasoningEffort":    "low",
						"supportedReasoningEfforts": []map[string]any{{"reasoningEffort": "none"}},
					}},
				},
			})
		case "thread/start":
			params, _ := req["params"].(map[string]any)
			tools, _ := params["dynamicTools"].([]any)
			if len(tools) != 1 {
				write(map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": -32600, "message": "expected exactly 1 dynamic tool"}})
				return
			}
			threadSeq++
			write(map[string]any{
				"jsonrpc": "2.0",
				"id":      id,
				"result": map[string]any{
					"thread":               map[string]any{"id": fmt.Sprintf("buf-thr-%d", threadSeq)},
					"model":                "gpt-6-luna",
					"isolatedDynamicTools": true,
					"instructionSources":   []string{},
				},
			})
		case "turn/start":
			params, _ := req["params"].(map[string]any)
			tid, _ := params["threadId"].(string)
			inputArr, _ := params["input"].([]any)
			inputText := ""
			if len(inputArr) > 0 {
				if m, ok := inputArr[0].(map[string]any); ok {
					inputText, _ = m["text"].(string)
				}
			}
			turnSeq++
			turnID := fmt.Sprintf("t-%d", turnSeq)
			write(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"turn": map[string]any{"id": turnID}}})

			summary := "已更新"
			if strings.Contains(inputText, `same_draft="true"`) {
				summary = "同草稿复用"
			} else if strings.Contains(inputText, `<current_draft>`) {
				summary = "含草稿合并"
			}

			write(map[string]any{
				"jsonrpc": "2.0",
				"id":      9100 + turnSeq,
				"method":  "item/tool/call",
				"params": map[string]any{
					"threadId": tid,
					"turnId":   turnID,
					"tool":     ToolBufferUpdate,
					"arguments": map[string]any{
						"merged_text": "方案 B 定稿",
						"mode":        "revise",
						"summary":     summary,
					},
				},
			})
			_, _ = reader.ReadBytes('\n') // tool response
			perTurnIn := 100
			if mode == "slow_large" {
				perTurnIn = 70000
			}
			write(map[string]any{
				"jsonrpc": "2.0",
				"method":  "thread/tokenUsage/updated",
				"params": map[string]any{
					"threadId": tid,
					"turnId":   turnID,
					"tokenUsage": map[string]any{
						"total": map[string]any{
							"inputTokens":       perTurnIn * turnSeq,
							"cachedInputTokens": 80 * turnSeq,
							"outputTokens":      15 * turnSeq,
						},
						"last": map[string]any{
							"inputTokens": perTurnIn,
						},
					},
				},
			})
			if mode == "early_exit" || mode == "slow_large" {
				tctx, tcancel := context.WithCancel(context.Background())
				interruptMu.Lock()
				if activeCancel != nil {
					activeCancel()
				}
				activeCancel = tcancel
				interruptMu.Unlock()
				go func(tid, turnID string, ctx context.Context) {
					timer := time.NewTimer(5 * time.Second)
					defer timer.Stop()
					select {
					case <-timer.C:
						write(map[string]any{
							"jsonrpc": "2.0",
							"method":  "turn/completed",
							"params": map[string]any{
								"threadId": tid,
								"turn":     map[string]any{"id": turnID, "status": "completed"},
							},
						})
					case <-ctx.Done():
					}
				}(tid, turnID, tctx)
				continue
			}
			write(map[string]any{
				"jsonrpc": "2.0",
				"method":  "turn/completed",
				"params": map[string]any{
					"threadId": tid,
					"turn":     map[string]any{"id": turnID, "status": "completed"},
				},
			})
		case "turn/interrupt":
			params := req["params"].(map[string]any)
			write(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{}})
			write(map[string]any{"jsonrpc": "2.0", "method": "turn/completed", "params": map[string]any{"threadId": params["threadId"], "turn": map[string]any{"id": params["turnId"], "status": "interrupted"}}})
			interruptMu.Lock()
			if activeCancel != nil {
				activeCancel()
				activeCancel = nil
			}
			interruptMu.Unlock()
		}
	}
}

func TestCodexMergerReuseEarlyExitAndRotation(t *testing.T) {
	t.Setenv("MYPELESS_FAKE_CODEX_BUFFER_MODE", "early_exit")
	pool := codexrpc.NewCodexPool(codexrpc.CodexConfig{
		BinaryPath:   os.Args[0],
		Args:         []string{"-test.run=^TestHelperFakeCodexBufferServer$"},
		StartTimeout: 3 * time.Second,
		IdleTimeout:  30 * time.Second,
	})
	defer pool.Close()

	now := time.Unix(1700000000, 0)
	merger := NewCodexMerger(pool,
		WithCodexClock(func() time.Time { return now }),
		WithCodexMaxTurns(2),
		WithCodexIdleTTL(10*time.Minute),
	)
	defer merger.Close()

	// Turn 1: fresh thread -> seed envelope includes <current_draft> + early exit beats 5s delay.
	start := time.Now()
	res1, err := merger.Merge(context.Background(), MergeRequest{
		SessionID:    "buf-1",
		BaseRev:      1,
		CurrentDraft: "方案 A",
		SameDraft:    true,
		NewSpeech:    "不对，改成方案 B",
	})
	if err != nil {
		t.Fatalf("turn 1 failed: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("expected early exit to beat 5s delay, took %v", elapsed)
	}
	if !res1.EarlyExit || res1.Driver != "codex" || res1.MergedText != "方案 B 定稿" || res1.Summary != "含草稿合并" {
		t.Fatalf("unexpected turn 1 result: %+v", res1)
	}
	tid1 := merger.ThreadID()

	// Turn 2: app and scene changes reuse the draft.
	res2, err := merger.Merge(context.Background(), MergeRequest{
		AppName: "Editor", BundleID: "com.test.editor", ScenePrompt: "Plain text",
		SessionID:    "buf-1",
		BaseRev:      2,
		CurrentDraft: "方案 B 定稿",
		SameDraft:    true,
		NewSpeech:    "再补充一句",
	})
	if err != nil {
		t.Fatalf("turn 2 failed: %v", err)
	}
	if merger.ThreadID() != tid1 || res2.Summary != "同草稿复用" {
		t.Fatalf("expected thread reuse with same_draft summary, tid1=%q tid2=%q summary=%q", tid1, merger.ThreadID(), res2.Summary)
	}

	// Turn 3: exceeds maxTurns=2 -> rotates to a fresh thread with seed draft.
	res3, err := merger.Merge(context.Background(), MergeRequest{
		SessionID:    "buf-1",
		BaseRev:      3,
		CurrentDraft: "方案 B 定稿",
		SameDraft:    true,
		NewSpeech:    "继续",
	})
	if err != nil {
		t.Fatalf("turn 3 failed: %v", err)
	}
	tid3 := merger.ThreadID()
	if tid3 == tid1 || res3.Summary != "含草稿合并" {
		t.Fatalf("expected rotation after maxTurns, tid1=%q tid3=%q summary=%q", tid1, tid3, res3.Summary)
	}

	// Idle TTL rotation.
	now = now.Add(11 * time.Minute)
	res4, err := merger.Merge(context.Background(), MergeRequest{
		SessionID:    "buf-1",
		BaseRev:      4,
		CurrentDraft: "方案 B 定稿",
		SameDraft:    true,
		NewSpeech:    "空闲后继续",
	})
	if err != nil {
		t.Fatalf("turn 4 failed: %v", err)
	}
	if merger.ThreadID() == tid3 || res4.Summary != "含草稿合并" {
		t.Fatalf("expected rotation after idle TTL, tid3=%q tid4=%q summary=%q", tid3, merger.ThreadID(), res4.Summary)
	}
}

type fakeToolCaller struct {
	mu       sync.Mutex
	calls    int
	lastReq  llm.ToolChatRequest
	resp     llm.ToolChatResponse
	err      error
}

func (f *fakeToolCaller) ChatTools(_ context.Context, _ domain.LLMConfig, req llm.ToolChatRequest) (llm.ToolChatResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	f.lastReq = req
	return f.resp, f.err
}

type fakeJSONCaller struct {
	calls atomic.Int32
	text  string
	err   error
}

func (f *fakeJSONCaller) Complete(_ context.Context, _ domain.LLMConfig, _ domain.CompletionRequest) (string, error) {
	f.calls.Add(1)
	return f.text, f.err
}

func TestAPIMergerToolCallAndJSONFallback(t *testing.T) {
	tc := &fakeToolCaller{
		resp: llm.ToolChatResponse{
			Message: llm.ToolMessage{
				Role: "assistant",
				ToolCalls: []llm.ToolCall{{
					ID:   "call-1",
					Type: "function",
					Function: llm.ToolFunctionCall{
						Name:      ToolBufferUpdate,
						Arguments: `{"merged_text":"方案 B","mode":"revise","summary":"改为方案 B"}`,
					},
				}},
			},
			Usage: domain.LLMCallUsage{InputTokens: 120, CacheReadTokens: 60},
		},
	}
	jc := &fakeJSONCaller{}
	cfg := domain.LLMConfig{Provider: "openai", Model: "gpt-test"}
	m := NewAPIMerger(tc, jc, cfg)

	res, err := m.Merge(context.Background(), MergeRequest{
		SessionID:    "buf-1",
		BaseRev:      1,
		CurrentDraft: "方案 A",
		NewSpeech:    "不对改成方案 B",
	})
	if err != nil {
		t.Fatalf("unexpected api merge error: %v", err)
	}
	if res.MergedText != "方案 B" || res.Mode != ModeRevise || res.Driver != "api" || tc.lastReq.PromptCacheKey == "" {
		t.Fatalf("unexpected api result or missing cache key: res=%+v key=%q", res, tc.lastReq.PromptCacheKey)
	}

	// Unsupported tools -> degrades to JSON Complete and caches unsupported flag.
	tc2 := &fakeToolCaller{err: llm.ErrToolsUnsupported}
	jc2 := &fakeJSONCaller{text: "```json\n{\"merged_text\":\"JSON 方案 B\",\"mode\":\"revise\",\"summary\":\"降级 JSON\"}\n```"}
	m2 := NewAPIMerger(tc2, jc2, cfg)

	res2, err := m2.Merge(context.Background(), MergeRequest{SessionID: "buf-2", BaseRev: 1, CurrentDraft: "A", NewSpeech: "B"})
	if err != nil {
		t.Fatalf("expected json fallback success, got %v", err)
	}
	if res2.MergedText != "JSON 方案 B" || !m2.ToolsUnsupported() || jc2.calls.Load() != 1 {
		t.Fatalf("unexpected fallback result: %+v unsupported=%v calls=%d", res2, m2.ToolsUnsupported(), jc2.calls.Load())
	}

	// Subsequent call skips ChatTools directly.
	_, err = m2.Merge(context.Background(), MergeRequest{SessionID: "buf-2", BaseRev: 2, CurrentDraft: "B", NewSpeech: "C"})
	if err != nil {
		t.Fatalf("second json fallback failed: %v", err)
	}
	if tc2.calls != 1 || jc2.calls.Load() != 2 {
		t.Fatalf("expected ChatTools called once after unsupported, got tools=%d json=%d", tc2.calls, jc2.calls.Load())
	}

	// Malformed JSON returns error (never silently drops text).
	jc3 := &fakeJSONCaller{text: "not json at all"}
	m3 := NewAPIMerger(nil, jc3, cfg)
	if _, err := m3.Merge(context.Background(), MergeRequest{SessionID: "buf-3", CurrentDraft: "A", NewSpeech: "B"}); err == nil {
		t.Fatalf("expected error on invalid fallback json")
	}

	// Network/timeout error returns error.
	tc4 := &fakeToolCaller{err: errors.Join(context.DeadlineExceeded, errors.New("timeout"))}
	m4 := NewAPIMerger(tc4, jc, cfg)
	if _, err := m4.Merge(context.Background(), MergeRequest{SessionID: "buf-4", CurrentDraft: "A", NewSpeech: "B"}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected deadline exceeded, got %v", err)
	}
}

func TestCodexMergerAdaptiveSlowLatencyRotation(t *testing.T) {
	t.Setenv("MYPELESS_FAKE_CODEX_BUFFER_MODE", "slow_large")
	pool := codexrpc.NewCodexPool(codexrpc.CodexConfig{
		BinaryPath:   os.Args[0],
		Args:         []string{"-test.run=^TestHelperFakeCodexBufferServer$"},
		StartTimeout: 3 * time.Second,
		IdleTimeout:  30 * time.Second,
	})
	defer pool.Close()

	var clockMu sync.Mutex
	now := time.Unix(1700000000, 0)
	var stepDuration time.Duration
	clockCalls := 0
	// CodexMerger calls now() in ensureThread, turnStarted, and post-turn.
	// Advance clock by stepDuration right after turnStarted so turn duration == stepDuration.
	clock := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		clockCalls++
		if stepDuration > 0 && clockCalls%3 == 0 {
			now = now.Add(stepDuration)
		}
		return now
	}

	merger := NewCodexMerger(pool, WithCodexClock(clock))
	defer merger.Close()

	setStep := func(d time.Duration) {
		clockMu.Lock()
		clockCalls = 0
		stepDuration = d
		clockMu.Unlock()
	}

	// Turn 1: slow (9s) at 70k tokens -> streak=1, must NOT rotate yet.
	setStep(9 * time.Second)
	if _, err := merger.Merge(context.Background(), MergeRequest{SessionID: "buf-slow", BaseRev: 1, CurrentDraft: "A", SameDraft: true, NewSpeech: "1"}); err != nil {
		t.Fatalf("turn 1 failed: %v", err)
	}
	tid1 := merger.ThreadID()

	// Turn 2: fast (1s) -> reuses tid1 and resets streak to 0.
	setStep(1 * time.Second)
	if _, err := merger.Merge(context.Background(), MergeRequest{SessionID: "buf-slow", BaseRev: 2, CurrentDraft: "A", SameDraft: true, NewSpeech: "2"}); err != nil {
		t.Fatalf("turn 2 failed: %v", err)
	}
	if merger.ThreadID() != tid1 {
		t.Fatalf("single slow turn unexpectedly rotated thread: %q -> %q", tid1, merger.ThreadID())
	}

	// Turn 3: slow (9s) -> streak=1, still reuses tid1.
	setStep(9 * time.Second)
	if _, err := merger.Merge(context.Background(), MergeRequest{SessionID: "buf-slow", BaseRev: 3, CurrentDraft: "A", SameDraft: true, NewSpeech: "3"}); err != nil {
		t.Fatalf("turn 3 failed: %v", err)
	}
	if merger.ThreadID() != tid1 {
		t.Fatalf("expected tid1 reused after fast recovery, got %q", merger.ThreadID())
	}

	// Turn 4: second consecutive slow turn (8s) -> completes on tid1, streak=2.
	setStep(8 * time.Second)
	if _, err := merger.Merge(context.Background(), MergeRequest{SessionID: "buf-slow", BaseRev: 4, CurrentDraft: "A", SameDraft: true, NewSpeech: "4"}); err != nil {
		t.Fatalf("turn 4 failed: %v", err)
	}
	if merger.ThreadID() != tid1 {
		t.Fatalf("turn 4 should still run on tid1 before next-turn rotation, got %q", merger.ThreadID())
	}

	// Turn 5: rotates to a new thread due to slow_latency!
	setStep(1 * time.Second)
	res5, err := merger.Merge(context.Background(), MergeRequest{SessionID: "buf-slow", BaseRev: 5, CurrentDraft: "A", SameDraft: true, NewSpeech: "5"})
	if err != nil {
		t.Fatalf("turn 5 failed: %v", err)
	}
	if merger.ThreadID() == tid1 || res5.Summary != "含草稿合并" {
		t.Fatalf("expected slow_latency rotation on turn 5 with seed envelope, tid1=%q tid5=%q summary=%q", tid1, merger.ThreadID(), res5.Summary)
	}
}

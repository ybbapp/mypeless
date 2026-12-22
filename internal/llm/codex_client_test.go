package llm

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ybbapp/mypeless/internal/codexrpc"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/scenes"
)

func TestHelperFakeCodexWarmPool(t *testing.T) {
	if os.Getenv("MYPELESS_FAKE_CODEX_WARM") == "" {
		return
	}
	write := func(v any) {
		data, _ := json.Marshal(v)
		_, _ = fmt.Fprintf(os.Stdout, "%s\n", data)
	}
	reader := bufio.NewReader(os.Stdin)
	seq := 0
	turnCounts := make(map[string]int)
	totalInput := make(map[string]int64)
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
						{"id": "codex-mini", "supportedReasoningEfforts": []map[string]any{{"reasoningEffort": "none"}, {"reasoningEffort": "low"}, {"reasoningEffort": "medium"}}},
						{"id": "codex-alt", "supportedReasoningEfforts": []map[string]any{{"reasoningEffort": "low"}, {"reasoningEffort": "medium"}}},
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
			if reqModel == "" {
				reqModel = "codex-mini"
			}
			seq++
			tid := fmt.Sprintf("warm-t-%d", seq)
			write(map[string]any{
				"jsonrpc": "2.0",
				"id":      id,
				"result": map[string]any{
					"thread":               map[string]any{"id": tid},
					"model":                reqModel,
					"isolatedDynamicTools": true,
					"instructionSources":   []string{},
				},
			})
		case "turn/start":
			params, _ := req["params"].(map[string]any)
			tid, _ := params["threadId"].(string)
			inputText := ""
			if inputArr, ok := params["input"].([]any); ok && len(inputArr) > 0 {
				if first, ok := inputArr[0].(map[string]any); ok {
					inputText, _ = first["text"].(string)
				}
			}
			turnCounts[tid]++
			turnIdx := turnCounts[tid]
			write(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"turn": map[string]any{"id": fmt.Sprintf("turn-%s-%d", tid, turnIdx)}}})

			if strings.Contains(inputText, "[FAIL_TURN]") {
				write(map[string]any{
					"jsonrpc": "2.0",
					"method":  "turn/completed",
					"params": map[string]any{
						"threadId": tid,
						"turn": map[string]any{
							"status": "failed",
							"error":  map[string]any{"message": "simulated failure"},
						},
					},
				})
				continue
			}

			var lastTokens int64 = 1200
			if strings.Contains(inputText, "[TOKENS_160K]") {
				lastTokens = 160000
			} else if strings.Contains(inputText, "[TOKENS_70K]") {
				lastTokens = 70000
			} else if strings.Contains(inputText, "[TOKENS_50K]") {
				lastTokens = 50000
			}
			totalInput[tid] += lastTokens
			write(map[string]any{
				"jsonrpc": "2.0",
				"method":  "thread/tokenUsage/updated",
				"params": map[string]any{
					"threadId": tid,
					"tokenUsage": map[string]any{
						"total": map[string]any{
							"inputTokens":       totalInput[tid],
							"cachedInputTokens": totalInput[tid] / 2,
							"outputTokens":      int64(20 * turnIdx),
						},
						"last": map[string]any{
							"inputTokens": lastTokens,
						},
					},
				},
			})

			reply := fmt.Sprintf("tid=%s;turns=%d;seq=%d", tid, turnIdx, seq)
			write(map[string]any{
				"jsonrpc": "2.0",
				"method":  "item/agentMessage/delta",
				"params":  map[string]any{"threadId": tid, "delta": reply},
			})
			write(map[string]any{
				"jsonrpc": "2.0",
				"method":  "turn/completed",
				"params":  map[string]any{"threadId": tid, "turn": map[string]any{"status": "completed"}},
			})
		}
	}
}

func newFakeWarmCodexClient(t *testing.T) (*CodexClient, *codexrpc.CodexPool) {
	t.Helper()
	t.Setenv("MYPELESS_FAKE_CODEX_WARM", "1")
	pool := codexrpc.NewCodexPool(codexrpc.CodexConfig{
		BinaryPath:   os.Args[0],
		Args:         []string{"-test.run=^TestHelperFakeCodexWarmPool$"},
		StartTimeout: 3 * time.Second,
		IdleTimeout:  30 * time.Second,
	})
	return NewCodexClient(pool), pool
}

func parseWarmReply(t *testing.T, reply string) (tid string, turns int, seq int) {
	t.Helper()
	parts := strings.Split(reply, ";")
	if len(parts) != 3 {
		t.Fatalf("failed to parse reply %q", reply)
	}
	if !strings.HasPrefix(parts[0], "tid=") {
		t.Fatalf("missing tid in reply %q", reply)
	}
	tid = strings.TrimPrefix(parts[0], "tid=")
	if _, err := fmt.Sscanf(parts[1], "turns=%d", &turns); err != nil {
		t.Fatalf("failed to parse turns in %q: %v", reply, err)
	}
	if _, err := fmt.Sscanf(parts[2], "seq=%d", &seq); err != nil {
		t.Fatalf("failed to parse seq in %q: %v", reply, err)
	}
	return tid, turns, seq
}

type fakeHarnessStore struct {
	mu       sync.Mutex
	sessions map[string]domain.HarnessSession
	turns    []domain.HarnessTurn
}

func newFakeHarnessStore() *fakeHarnessStore {
	return &fakeHarnessStore{sessions: make(map[string]domain.HarnessSession)}
}

func (s *fakeHarnessStore) AppendHarnessTurn(_ context.Context, session domain.HarnessSession, turn domain.HarnessTurn) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sessions[session.ID] = session
	s.turns = append(s.turns, turn)
	return nil
}

func (s *fakeHarnessStore) LinkHarnessTurn(context.Context, string, int64) error { return nil }

func (s *fakeHarnessStore) EndHarnessSession(_ context.Context, id string, endedAt time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if sess, ok := s.sessions[id]; ok {
		sess.EndedAt = endedAt
		s.sessions[id] = sess
	}
	return nil
}

func (s *fakeHarnessStore) DeleteHarnessSession(context.Context, string) error { return nil }
func (s *fakeHarnessStore) ListHarnessSessions(context.Context, int, int) ([]domain.HarnessSession, error) {
	return nil, nil
}
func (s *fakeHarnessStore) GetHarnessSessionTurns(context.Context, string) ([]domain.HarnessTurn, error) {
	return nil, nil
}

func (s *fakeHarnessStore) snapshotTurns() []domain.HarnessTurn {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]domain.HarnessTurn, len(s.turns))
	copy(out, s.turns)
	return out
}

func TestCodexClientPersistentThreadReuseAndRotation(t *testing.T) {
	client, pool := newFakeWarmCodexClient(t)
	defer pool.Close()
	defer client.Close()

	var clockMu sync.Mutex
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	client.now = func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return now
	}

	store := newFakeHarnessStore()
	histCtx := codexrpc.WithHistory(t.Context(), store, "Herdr", domain.UsageFeaturePolish, nil)

	cfg := domain.LLMConfig{Provider: string(domain.LLMCodex)}
	codeScene, _ := scenes.BuiltinByID(string(domain.SceneCodeComment))
	socialScene, _ := scenes.BuiltinByID(string(domain.SceneSocialReply))

	reqCode := func(text string) domain.PolishRequest {
		return domain.PolishRequest{
			StructuredPrompt: true,
			Scene:            codeScene,
			Glossary:         "个人词库与纠错偏好：Mypeless",
			Text:             text,
		}
	}

	// 1. First Polish opens warm-t-1 (turns=1, seq=1) and keeps it cached for reuse.
	out1, err := client.Polish(histCtx, cfg, reqCode("check sdk status"))
	if err != nil {
		t.Fatalf("Polish #1 failed: %v", err)
	}
	tid1, turns1, seq1 := parseWarmReply(t, out1)
	if tid1 != "warm-t-1" || turns1 != 1 || seq1 != 1 {
		t.Fatalf("Polish #1 got tid=%s turns=%d seq=%d, want warm-t-1 / 1 / 1", tid1, turns1, seq1)
	}
	if client.ThreadID() != tid1 {
		t.Fatalf("expected active ThreadID %s, got %s", tid1, client.ThreadID())
	}

	// 2. TestConnection, Complete, and Translate must NOT evict or pollute the warm Polish thread.
	if err := client.TestConnection(t.Context(), cfg); err != nil {
		t.Fatalf("TestConnection failed: %v", err)
	}
	if _, err := client.Complete(t.Context(), cfg, domain.CompletionRequest{
		Instructions: "JSON only",
		Messages:     []domain.CompletionMessage{{Role: domain.CompletionRoleUser, Text: "ping"}},
	}); err != nil {
		t.Fatalf("Complete failed: %v", err)
	}
	if _, err := client.Translate(t.Context(), cfg, domain.TranslateRequest{
		Text:           "hello",
		TargetLanguage: "zh",
	}); err != nil {
		t.Fatalf("Translate failed: %v", err)
	}
	if client.ThreadID() != tid1 {
		t.Fatalf("one-shot calls polluted persistent Polish thread: want %s got %s", tid1, client.ThreadID())
	}

	// 3. Second and third Polish with identical key REUSE exact same warm-t-1 (turns=2, turns=3; zero thread/start!).
	out2, err := client.PolishStream(histCtx, cfg, reqCode("check jsbridge init"), nil)
	if err != nil {
		t.Fatalf("PolishStream #2 failed: %v", err)
	}
	tid2, turns2, seq2 := parseWarmReply(t, out2)
	if tid2 != tid1 || turns2 != 2 || seq2 != 4 {
		t.Fatalf("Polish #2 expected reuse of %s (turns=2, seq=4), got tid=%s turns=%d seq=%d", tid1, tid2, turns2, seq2)
	}

	out3, err := client.Polish(histCtx, cfg, reqCode("third consecutive utterance"))
	if err != nil {
		t.Fatalf("Polish #3 failed: %v", err)
	}
	tid3, turns3, seq3 := parseWarmReply(t, out3)
	if tid3 != tid1 || turns3 != 3 || seq3 != 4 {
		t.Fatalf("Polish #3 expected reuse of %s (turns=3, seq=4), got tid=%s turns=%d seq=%d", tid1, tid3, turns3, seq3)
	}

	// 4. Key change (different scene -> different baseInstructions hash) rotates cleanly.
	reqSocial := domain.PolishRequest{
		StructuredPrompt: true,
		Scene:            socialScene,
		Glossary:         "个人词库与纠错偏好：Mypeless",
		Text:             "明天见呀",
	}
	out4, err := client.Polish(histCtx, cfg, reqSocial)
	if err != nil {
		t.Fatalf("Polish #4 (scene switch) failed: %v", err)
	}
	tid4, turns4, _ := parseWarmReply(t, out4)
	if tid4 == tid1 || turns4 != 1 {
		t.Fatalf("scene switch should rotate thread: tid=%s turns=%d", tid4, turns4)
	}

	// 5. Key change via model/effort override rotates cleanly.
	altCfg := domain.LLMConfig{Provider: string(domain.LLMCodex), Model: "codex-alt", ReasoningEffort: "medium"}
	out5, err := client.Polish(histCtx, altCfg, reqSocial)
	if err != nil {
		t.Fatalf("Polish #5 (model override) failed: %v", err)
	}
	tid5, turns5, _ := parseWarmReply(t, out5)
	if tid5 == tid4 || turns5 != 1 {
		t.Fatalf("model switch should rotate thread: tid=%s turns=%d", tid5, turns5)
	}

	// 6. Idle TTL (4h): 3h59m stays sticky; 4h01m rotates with idle_expired.
	clockMu.Lock()
	now = now.Add(3*time.Hour + 59*time.Minute)
	clockMu.Unlock()
	out6, err := client.Polish(histCtx, altCfg, reqSocial)
	if err != nil {
		t.Fatalf("Polish #6 (within 4h TTL) failed: %v", err)
	}
	tid6, turns6, _ := parseWarmReply(t, out6)
	if tid6 != tid5 || turns6 != 2 {
		t.Fatalf("within 4h TTL should reuse %s (turns=2), got tid=%s turns=%d", tid5, tid6, turns6)
	}

	clockMu.Lock()
	now = now.Add(4*time.Hour + time.Second)
	clockMu.Unlock()
	out7, err := client.Polish(histCtx, altCfg, reqSocial)
	if err != nil {
		t.Fatalf("Polish #7 (post-4h TTL) failed: %v", err)
	}
	tid7, turns7, _ := parseWarmReply(t, out7)
	if tid7 == tid5 || turns7 != 1 {
		t.Fatalf("post-4h TTL should rotate thread: tid=%s turns=%d", tid7, turns7)
	}

	// 7. Token limit (160k) rotates on next turn.
	reqBig := reqSocial
	reqBig.Text = "[TOKENS_160K] huge context turn"
	out8, err := client.Polish(histCtx, altCfg, reqBig)
	if err != nil {
		t.Fatalf("Polish #8 (160k tokens) failed: %v", err)
	}
	tid8, turns8, _ := parseWarmReply(t, out8)
	if tid8 != tid7 || turns8 != 2 {
		t.Fatalf("160k turn should complete on %s, got tid=%s turns=%d", tid7, tid8, turns8)
	}
	out9, err := client.Polish(histCtx, altCfg, reqSocial)
	if err != nil {
		t.Fatalf("Polish #9 (after 160k) failed: %v", err)
	}
	tid9, turns9, _ := parseWarmReply(t, out9)
	if tid9 == tid7 || turns9 != 1 {
		t.Fatalf("expected token_limit rotation after 160k, got tid=%s turns=%d", tid9, turns9)
	}

	// 8. Manual ResetSession forces rotation on next turn.
	client.ResetSession()
	if client.ThreadID() != "" {
		t.Fatalf("expected empty ThreadID after ResetSession, got %s", client.ThreadID())
	}
	out10, err := client.Polish(histCtx, altCfg, reqSocial)
	if err != nil {
		t.Fatalf("Polish #10 (after manual reset) failed: %v", err)
	}
	tid10, turns10, _ := parseWarmReply(t, out10)
	if tid10 == tid9 || turns10 != 1 {
		t.Fatalf("expected manual_reset rotation, got tid=%s turns=%d", tid10, turns10)
	}

	// 9. Turn error drops unhealthy thread and recovers cleanly on next call.
	reqFail := reqSocial
	reqFail.Text = "[FAIL_TURN]"
	if _, err := client.Polish(histCtx, altCfg, reqFail); err == nil {
		t.Fatal("expected error on [FAIL_TURN]")
	}
	out11, err := client.Polish(histCtx, altCfg, reqSocial)
	if err != nil {
		t.Fatalf("Polish #11 (error recovery) failed: %v", err)
	}
	tid11, turns11, _ := parseWarmReply(t, out11)
	if tid11 == tid10 || turns11 != 1 {
		t.Fatalf("expected error_recovery rotation after failed turn, got tid=%s turns=%d", tid11, turns11)
	}

	// Verify Harness history recorded multi-turn reuse on warm-t-1 + explicit rotation reasons.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if len(store.snapshotTurns()) >= 11 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	turns := store.snapshotTurns()
	warmT1Turns := 0
	reasons := make(map[string]bool)
	for _, tr := range turns {
		if tr.SessionID == tid1 {
			warmT1Turns++
		}
		reasons[tr.RotationReason] = true
	}
	if warmT1Turns != 3 {
		t.Fatalf("expected 3 harness turns recorded under reused session %s, got %d", tid1, warmT1Turns)
	}
	for _, want := range []string{"cold_start", "reuse", "config_changed", "idle_expired", "token_limit", "manual_reset", "error_recovery"} {
		if !reasons[want] {
			t.Fatalf("expected rotation reason %q in harness history, got %v", want, reasons)
		}
	}

	if err := client.Close(); err != nil {
		t.Fatalf("CodexClient.Close failed: %v", err)
	}
	if client.ThreadID() != "" {
		t.Fatalf("expected empty ThreadID after Close, got %s", client.ThreadID())
	}
}

func TestCodexClientAdaptiveSlowLatencyAndTurnLimit(t *testing.T) {
	client, pool := newFakeWarmCodexClient(t)
	defer pool.Close()
	defer client.Close()

	var clockMu sync.Mutex
	now := time.Date(2026, 12, 22, 13, 0, 0, 0, time.UTC)
	client.now = func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return now
	}
	advance := func(d time.Duration) {
		clockMu.Lock()
		now = now.Add(d)
		clockMu.Unlock()
	}

	store := newFakeHarnessStore()
	histCtx := codexrpc.WithHistory(t.Context(), store, "Herdr", domain.UsageFeaturePolish, nil)
	cfg := domain.LLMConfig{Provider: string(domain.LLMCodex)}
	codeScene, _ := scenes.BuiltinByID(string(domain.SceneCodeComment))
	runWithDur := func(text string, d time.Duration) (string, int) {
		t.Helper()
		var advanced atomic.Bool
		out, err := client.PolishStream(histCtx, cfg, domain.PolishRequest{
			StructuredPrompt: true,
			Scene:            codeScene,
			Text:             text,
		}, func(string) {
			if advanced.CompareAndSwap(false, true) {
				advance(d)
			}
		})
		if err != nil {
			t.Fatalf("PolishStream(%q) failed: %v", text, err)
		}
		tid, turns, _ := parseWarmReply(t, out)
		return tid, turns
	}

	// 1. Slow turns below 64k tokens (50k) must NOT rotate.
	tid1, turns := runWithDur("[TOKENS_50K] slow 1", 9*time.Second)
	if turns != 1 {
		t.Fatalf("turn 1 got turns=%d", turns)
	}
	tid, turns := runWithDur("[TOKENS_50K] slow 2", 9*time.Second)
	if tid != tid1 || turns != 2 {
		t.Fatalf("slow turns <64k must stay on %s, got %s turns=%d", tid1, tid, turns)
	}
	tid, turns = runWithDur("[TOKENS_50K] slow 3", 9*time.Second)
	if tid != tid1 || turns != 3 {
		t.Fatalf("3rd slow turn <64k must stay on %s, got %s turns=%d", tid1, tid, turns)
	}

	// 2. Single slow turn at 70k (>=64k), then fast recovery (<8s) -> must NOT rotate.
	tid, turns = runWithDur("[TOKENS_70K] slow once", 9*time.Second)
	if tid != tid1 || turns != 4 {
		t.Fatalf("first slow turn at 70k must stay on %s, got %s turns=%d", tid1, tid, turns)
	}
	tid, turns = runWithDur("[TOKENS_70K] fast recovery", 2*time.Second)
	if tid != tid1 || turns != 5 {
		t.Fatalf("single slow turn must not rotate: got %s turns=%d", tid, turns)
	}

	// 3. Two consecutive slow turns >=8s at 70k -> rotates on next turn with slow_latency!
	tid, turns = runWithDur("[TOKENS_70K] slow streak 1", 8500*time.Millisecond)
	if tid != tid1 || turns != 6 {
		t.Fatalf("slow streak 1 must stay on %s, got %s turns=%d", tid1, tid, turns)
	}
	tid, turns = runWithDur("[TOKENS_70K] slow streak 2", 8000*time.Millisecond)
	if tid != tid1 || turns != 7 {
		t.Fatalf("slow streak 2 completes on %s before rotation, got %s turns=%d", tid1, tid, turns)
	}
	tid2, turns := runWithDur("post slow_latency rotation", 500*time.Millisecond)
	if tid2 == tid1 || turns != 1 {
		t.Fatalf("expected slow_latency rotation to fresh thread, got tid=%s turns=%d", tid2, turns)
	}

	// 4. Turn limit rotation (override to 3 for fast unit test; default verified == 512).
	if client.maxTurnsLimit() != 512 {
		t.Fatalf("default maxTurnsLimit = %d, want 512", client.maxTurnsLimit())
	}
	client.maxTurns = 3
	runWithDur("turn 2", 500*time.Millisecond)
	tidSame, turns := runWithDur("turn 3", 500*time.Millisecond)
	if tidSame != tid2 || turns != 3 {
		t.Fatalf("turn 3 should still run on %s, got %s turns=%d", tid2, tidSame, turns)
	}
	tid3, turns := runWithDur("turn 4 rotates", 500*time.Millisecond)
	if tid3 == tid2 || turns != 1 {
		t.Fatalf("turn 4 should rotate on turn_limit, got %s turns=%d", tid3, turns)
	}

	// Verify slow_latency and turn_limit recorded in harness history.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if len(store.snapshotTurns()) >= 11 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	reasons := make(map[string]bool)
	for _, tr := range store.snapshotTurns() {
		reasons[tr.RotationReason] = true
	}
	if !reasons["slow_latency"] || !reasons["turn_limit"] {
		t.Fatalf("expected slow_latency and turn_limit in history, got %v", reasons)
	}
}

func TestCodexClientPersistentConcurrentRaceAndNoLeak(t *testing.T) {
	beforeG := runtime.NumGoroutine()
	client, pool := newFakeWarmCodexClient(t)

	cfg := domain.LLMConfig{Provider: string(domain.LLMCodex)}
	codeScene, _ := scenes.BuiltinByID(string(domain.SceneCodeComment))
	socialScene, _ := scenes.BuiltinByID(string(domain.SceneSocialReply))

	const workers = 12
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := range workers {
		go func(idx int) {
			defer wg.Done()
			sc := codeScene
			if idx%3 == 0 {
				sc = socialScene
			}
			req := domain.PolishRequest{
				StructuredPrompt: true,
				Scene:            sc,
				Text:             fmt.Sprintf("concurrent utterance %d", idx),
			}
			out, err := client.Polish(t.Context(), cfg, req)
			if err != nil {
				t.Errorf("worker %d Polish failed: %v", idx, err)
				return
			}
			tid, turns, _ := parseWarmReply(t, out)
			if tid == "" || turns < 1 {
				t.Errorf("worker %d unexpected reply tid=%q turns=%d", idx, tid, turns)
			}
		}(i)
	}
	wg.Wait()

	if err := client.Close(); err != nil {
		t.Fatalf("client.Close failed: %v", err)
	}
	if err := pool.Close(); err != nil {
		t.Fatalf("pool.Close failed: %v", err)
	}

	deadline := time.Now().Add(500 * time.Millisecond)
	for time.Now().Before(deadline) && runtime.NumGoroutine() > beforeG+4 {
		time.Sleep(10 * time.Millisecond)
	}
	if afterG := runtime.NumGoroutine(); afterG > beforeG+4 {
		t.Fatalf("possible goroutine leak after Close: before=%d after=%d", beforeG, afterG)
	}
	if err := client.Close(); err != nil {
		t.Fatalf("second Close failed: %v", err)
	}
}

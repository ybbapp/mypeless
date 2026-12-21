package llm

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"runtime"
	"strings"
	"sync"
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
			turnCounts[tid]++
			turnIdx := turnCounts[tid]
			write(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"turn": map[string]any{"id": fmt.Sprintf("turn-%s-%d", tid, turnIdx)}}})
			// Reply encodes threadId, per-thread turn count (MUST always be 1!), and total thread/start seq so far.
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

func waitWarmSlotReady(t *testing.T, c *CodexClient) *codexrpc.Thread {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		c.warmMu.Lock()
		inFlight := c.warmInFlight
		var th *codexrpc.Thread
		if c.warm != nil {
			th = c.warm.thread
		}
		c.warmMu.Unlock()
		if !inFlight && th != nil {
			return th
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("timed out waiting for pre-warmed 0-turn thread")
	return nil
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

func TestCodexClientPrewarmedZeroTurnThreadLifecycle(t *testing.T) {
	client, pool := newFakeWarmCodexClient(t)
	defer pool.Close()
	defer client.Close()

	var clockMu sync.Mutex
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	client.now = func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return now
	}
	client.warmTTL = 5 * time.Minute

	cfg := domain.LLMConfig{Provider: string(domain.LLMCodex)}
	codeScene, _ := scenes.BuiltinByID(string(domain.SceneCodeComment))
	socialScene, _ := scenes.BuiltinByID(string(domain.SceneSocialReply))

	reqCode1 := domain.PolishRequest{
		StructuredPrompt: true,
		Scene:            codeScene,
		Glossary:         "个人词库与纠错偏好：Mypeless",
		RecalledGlossary: "SDK",
		Text:             "check sdk status",
	}
	reqCode2 := domain.PolishRequest{
		StructuredPrompt: true,
		Scene:            codeScene,
		Glossary:         "个人词库与纠错偏好：Mypeless",
		RecalledGlossary: "JSBridge",
		Text:             "check jsbridge init",
	}

	// 1. First Polish opens warm-t-1, runs 1 turn, closes it, and pre-warms 0-turn warm-t-2.
	out1, err := client.Polish(t.Context(), cfg, reqCode1)
	if err != nil {
		t.Fatalf("Polish #1 failed: %v", err)
	}
	tid1, turns1, seq1 := parseWarmReply(t, out1)
	if tid1 != "warm-t-1" || turns1 != 1 || seq1 != 1 {
		t.Fatalf("Polish #1 got tid=%s turns=%d seq=%d, want warm-t-1 / 1 / 1", tid1, turns1, seq1)
	}

	warmThread2 := waitWarmSlotReady(t, client)
	if warmThread2.ID() != "warm-t-2" || !warmThread2.Healthy() {
		t.Fatalf("expected healthy pre-warmed warm-t-2, got %s healthy=%v", warmThread2.ID(), warmThread2.Healthy())
	}

	// 2. TestConnection and Complete must NOT evict or consume the warm Polish thread.
	if err := client.TestConnection(t.Context(), cfg); err != nil {
		t.Fatalf("TestConnection failed: %v", err)
	}
	if _, err := client.Complete(t.Context(), cfg, domain.CompletionRequest{
		Instructions: "JSON only",
		Messages:     []domain.CompletionMessage{{Role: domain.CompletionRoleUser, Text: "ping"}},
	}); err != nil {
		t.Fatalf("Complete failed: %v", err)
	}
	if !warmThread2.Healthy() {
		t.Fatal("TestConnection/Complete unexpectedly closed the warm Polish thread")
	}

	// 3. Second Polish with identical system prompt pops warm-t-2 (ZERO thread/start before turn/start!).
	//    TestConnection used warm-t-3, Complete used warm-t-4, so seq before Turn 2 is 4,
	//    and Turn 2 MUST run on warm-t-2 with turns==1 and seq==4 (no new thread/start!).
	out2, err := client.PolishStream(t.Context(), cfg, reqCode2, nil)
	if err != nil {
		t.Fatalf("PolishStream #2 failed: %v", err)
	}
	tid2, turns2, seq2 := parseWarmReply(t, out2)
	if tid2 != "warm-t-2" || turns2 != 1 || seq2 != 4 {
		t.Fatalf("Polish #2 expected pre-warmed hit warm-t-2 (turns=1, seq=4), got tid=%s turns=%d seq=%d", tid2, turns2, seq2)
	}
	// Used thread warm-t-2 MUST be closed immediately after the turn (never reused!).
	if warmThread2.Healthy() {
		t.Fatal("used thread warm-t-2 remained healthy after turn completed")
	}

	// Wait for background pre-warm of warm-t-5.
	warmThread5 := waitWarmSlotReady(t, client)
	if warmThread5.ID() != "warm-t-5" {
		t.Fatalf("expected warm-t-5 pre-warmed after Polish #2, got %s", warmThread5.ID())
	}

	// 4. Key change (different scene -> different baseInstructions hash) MUST auto-close old warm-t-5 and open fresh thread.
	reqSocial := domain.PolishRequest{
		StructuredPrompt: true,
		Scene:            socialScene,
		Glossary:         "个人词库与纠错偏好：Mypeless",
		Text:             "明天见呀",
	}
	out3, err := client.Polish(t.Context(), cfg, reqSocial)
	if err != nil {
		t.Fatalf("Polish #3 (scene switch) failed: %v", err)
	}
	tid3, turns3, _ := parseWarmReply(t, out3)
	if tid3 == warmThread5.ID() || turns3 != 1 {
		t.Fatalf("scene switch reused stale warm thread: tid=%s turns=%d", tid3, turns3)
	}
	if warmThread5.Healthy() {
		t.Fatal("stale warm thread warm-t-5 was not closed on key switch")
	}

	// Wait for new warm thread for socialScene.
	warmThreadSocial := waitWarmSlotReady(t, client)

	// 5. Key change via model/effort override MUST also close old warm thread.
	altCfg := domain.LLMConfig{Provider: string(domain.LLMCodex), Model: "codex-alt", ReasoningEffort: "medium"}
	out4, err := client.Polish(t.Context(), altCfg, reqSocial)
	if err != nil {
		t.Fatalf("Polish #4 (model override) failed: %v", err)
	}
	tid4, turns4, _ := parseWarmReply(t, out4)
	if tid4 == warmThreadSocial.ID() || turns4 != 1 {
		t.Fatalf("model switch reused stale warm thread: tid=%s turns=%d", tid4, turns4)
	}
	if warmThreadSocial.Healthy() {
		t.Fatal("stale warm thread was not closed on model/effort switch")
	}

	warmThreadAlt := waitWarmSlotReady(t, client)

	// 6. TTL expiration (>5 minutes) MUST close expired warm thread and open a fresh thread.
	clockMu.Lock()
	now = now.Add(5*time.Minute + time.Second)
	clockMu.Unlock()

	out5, err := client.Polish(t.Context(), altCfg, reqSocial)
	if err != nil {
		t.Fatalf("Polish #5 (post-TTL) failed: %v", err)
	}
	tid5, turns5, _ := parseWarmReply(t, out5)
	if tid5 == warmThreadAlt.ID() || turns5 != 1 {
		t.Fatalf("expired warm thread was reused: tid=%s turns=%d", tid5, turns5)
	}
	if warmThreadAlt.Healthy() {
		t.Fatal("expired warm thread was not closed on pop")
	}

	// Wait for final warm thread, then verify Close() closes it cleanly.
	finalWarm := waitWarmSlotReady(t, client)
	if err := client.Close(); err != nil {
		t.Fatalf("CodexClient.Close failed: %v", err)
	}
	if finalWarm.Healthy() {
		t.Fatal("CodexClient.Close did not close cached warm thread")
	}
}

func TestCodexClientPrewarmConcurrentRaceAndNoLeak(t *testing.T) {
	beforeG := runtime.NumGoroutine()
	client, pool := newFakeWarmCodexClient(t)

	cfg := domain.LLMConfig{Provider: string(domain.LLMCodex)}
	codeScene, _ := scenes.BuiltinByID(string(domain.SceneCodeComment))
	socialScene, _ := scenes.BuiltinByID(string(domain.SceneSocialReply))

	const workers = 12
	var mu sync.Mutex
	seenThreads := make(map[string]int, workers)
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
			if turns != 1 {
				t.Errorf("worker %d ran on reused thread %s (turns=%d)", idx, tid, turns)
			}
			mu.Lock()
			seenThreads[tid]++
			mu.Unlock()
		}(i)
	}
	wg.Wait()

	for tid, count := range seenThreads {
		if count != 1 {
			t.Fatalf("thread %s was used %d times, want strictly 1 (zero cross-turn reuse)", tid, count)
		}
	}
	if len(seenThreads) != workers {
		t.Fatalf("expected %d unique threads, got %d", workers, len(seenThreads))
	}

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
	// Ensure strings import is used in assertions if needed; sanity-check Close is idempotent.
	if err := client.Close(); err != nil || strings.TrimSpace(fmt.Sprint(err)) != "<nil>" {
		t.Fatalf("second Close failed: %v", err)
	}
}

package pipeline

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ybbapp/mypeless/internal/buffer"
	"github.com/ybbapp/mypeless/internal/canvas"
	"github.com/ybbapp/mypeless/internal/codexrpc"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/storage"
)

func TestCodexLLMConfiguredEndpointAndErrorMapping(t *testing.T) {
	codexCfg, ok := domain.LLMPreset(string(domain.LLMCodex))
	if !ok || !codexCfg.IsCodex() {
		t.Fatalf("LLMPreset(codex) = %+v, ok=%v", codexCfg, ok)
	}
	if ep := modelEndpoint(codexCfg); ep != [2]string{"codex:local", ""} {
		t.Fatalf("modelEndpoint(codex) = %v, want [codex:local ]", ep)
	}

	avail := false
	ctrl := NewController(Deps{
		CodexAvailable: func() bool { return avail },
	})
	if ctrl.llmConfigured(codexCfg) {
		t.Fatalf("expected llmConfigured false when CodexAvailable returns false")
	}
	avail = true
	if !ctrl.llmConfigured(codexCfg) {
		t.Fatalf("expected llmConfigured true when CodexAvailable returns true")
	}

	if got := mapLLMErrorKey(codexrpc.ErrCodexUnavailable); got != "capsule.errors.llm_codex_unavailable" {
		t.Fatalf("mapLLMErrorKey(unavailable) = %q", got)
	}
	if got := mapLLMErrorKey(codexrpc.ErrCodexIsolationFailed); got != "capsule.errors.llm_codex_isolation" {
		t.Fatalf("mapLLMErrorKey(isolation) = %q", got)
	}
	if got := mapPolishErrorKey(codexrpc.ErrCodexUnavailable); got != "history.polishReason.codexUnavailable" {
		t.Fatalf("mapPolishErrorKey(unavailable) = %q", got)
	}
	if got := mapPolishErrorKey(codexrpc.ErrCodexIsolationFailed); got != "history.polishReason.codexIsolation" {
		t.Fatalf("mapPolishErrorKey(isolation) = %q", got)
	}
}

func TestCodexResolveLLMAllowsEmptyModelAcrossDictation(t *testing.T) {
	var seenModel string
	client := &fakePolishClient{
		polish: func(_ context.Context, req domain.PolishRequest) (string, error) {
			return "CODEX:" + req.Text, nil
		},
	}
	wrapped := &codexModelCaptureLLM{
		fakePolishClient: client,
		onPolish: func(cfg domain.LLMConfig) {
			seenModel = cfg.Model
		},
	}
	engine := &fakeSTTEngine{
		id: domain.STTAppleSpeech,
		fn: func(context.Context, domain.AudioBuffer, domain.TranscribeOptions) (domain.Transcription, error) {
			return domain.Transcription{Text: "hello world this is a long enough sentence for polish"}, nil
		},
	}
	native := &fakeNative{}
	ctrl, sub := dictationFixture(t, Deps{
		Audio:          &fakeAudio{stopBuf: domain.AudioBuffer{Duration: time.Second}},
		Native:         native,
		LLM:            wrapped,
		CodexAvailable: func() bool { return true },
	}, engine, func(s *domain.Settings) {
		s.AutoPolish = true
		s.DisablePolishFastPath = true
		s.LLM = domain.LLMConfig{Provider: string(domain.LLMCodex)} // empty Model & BaseURL
	})

	if err := ctrl.StartRecording(t.Context(), domain.HotkeyPTT); err != nil {
		t.Fatal(err)
	}
	if err := ctrl.StopRecording(t.Context()); err != nil {
		t.Fatal(err)
	}
	awaitPhase(t, sub, domain.CapsuleSuccess)
	if seenModel != "codex" {
		t.Fatalf("expected codex placeholder model passed to LLM, got %q", seenModel)
	}
	if len(native.injections) != 1 || native.injections[0].Text != "CODEX:hello world this is a long enough sentence for polish" {
		t.Fatalf("unexpected injection: %+v", native.injections)
	}
}

type codexModelCaptureLLM struct {
	*fakePolishClient
	onPolish func(domain.LLMConfig)
}

func (c *codexModelCaptureLLM) Polish(ctx context.Context, cfg domain.LLMConfig, req domain.PolishRequest) (string, error) {
	if c.onPolish != nil {
		c.onPolish(cfg)
	}
	return c.fakePolishClient.Polish(ctx, cfg, req)
}

func (c *codexModelCaptureLLM) ListModels(context.Context, domain.LLMConfig) ([]string, error) {
	return nil, nil
}

func TestCanvasDriverProviderStrictlyFollowsLLMProvider(t *testing.T) {
	var seen []domain.LLMConfig
	ctrl := NewController(Deps{
		CanvasDriverProvider: func(llmCfg domain.LLMConfig) canvas.DriverFactory {
			seen = append(seen, llmCfg)
			return func(context.Context, canvas.SessionInit) (canvas.DriverSession, error) {
				return &fakeCanvasDriverSession{name: "stub"}, nil
			}
		},
	})

	// Deprecated LiveCanvasDriver is ignored; LLM.Provider alone selects the factory.
	sCodex := domain.Settings{
		LiveCanvasDriver: domain.CanvasDriverAPI,
		LLM:              domain.LLMConfig{Provider: string(domain.LLMCodex)},
	}
	if ctrl.canvasDriverFactoryFor(sCodex) == nil {
		t.Fatal("expected factory for codex")
	}
	sAPI := domain.Settings{
		LiveCanvasDriver: domain.CanvasDriverCodex,
		LLM:              domain.LLMConfig{Provider: "openai", BaseURL: "https://api.openai.com/v1", Model: "gpt-4o-mini"},
	}
	if ctrl.canvasDriverFactoryFor(sAPI) == nil {
		t.Fatal("expected factory for openai")
	}
	if len(seen) != 2 || !seen[0].IsCodex() || seen[1].IsCodex() {
		t.Fatalf("unexpected provider calls: %+v", seen)
	}
}

func TestCodexLiveCanvasEnabledByDefaultAndOptOut(t *testing.T) {
	// Live streaming is now opt-in across all providers, including Codex.
	sCodexDefault := domain.Settings{
		AutoPolish: true,
		LLM:        domain.LLMConfig{Provider: string(domain.LLMCodex)},
	}
	if sCodexDefault.LiveStreamingEnabled() || sCodexDefault.LiveCanvasEnabled() {
		t.Fatal("expected LiveStreamingEnabled/LiveCanvasEnabled false by default for Codex")
	}

	// Legacy CodexDisableLiveCanvas=false no longer turns on live streaming.
	sCodexLegacy := sCodexDefault
	sCodexLegacy.CodexDisableLiveCanvas = false
	if sCodexLegacy.LiveStreamingEnabled() || sCodexLegacy.LiveCanvasEnabled() {
		t.Fatal("expected legacy CodexDisableLiveCanvas=false not to enable live streaming")
	}

	// Explicit opt-in enables live streaming for Codex and third-party providers.
	sCodexOn := sCodexDefault
	sCodexOn.LiveStreaming = true
	if !sCodexOn.LiveStreamingEnabled() || !sCodexOn.LiveCanvasEnabled() {
		t.Fatal("expected LiveCanvasEnabled true for Codex when LiveStreaming is true")
	}

	sThirdPartyOff := domain.Settings{
		AutoPolish: true,
		LLM:        domain.LLMConfig{Provider: "openai", BaseURL: "https://api.openai.com/v1", Model: "gpt-4o-mini"},
	}
	if sThirdPartyOff.LiveStreamingEnabled() || sThirdPartyOff.LiveCanvasEnabled() {
		t.Fatal("expected LiveCanvasEnabled false for third-party by default")
	}
	sThirdPartyOn := sThirdPartyOff
	sThirdPartyOn.LiveStreaming = true
	if !sThirdPartyOn.LiveStreamingEnabled() || !sThirdPartyOn.LiveCanvasEnabled() {
		t.Fatal("expected LiveCanvasEnabled true for third-party when LiveStreaming is true")
	}

	// resolveLLM must not pin Codex auto-selection to a stale CachedModel.
	ctrl := NewController(Deps{})
	resolved := ctrl.resolveLLM(t.Context(), domain.LLMConfig{
		Provider:    string(domain.LLMCodex),
		CachedModel: "stale-old-model",
	})
	if resolved.Model != string(domain.LLMCodex) {
		t.Fatalf("expected codex placeholder for auto-selection, got %q", resolved.Model)
	}
	resolvedExplicit := ctrl.resolveLLM(t.Context(), domain.LLMConfig{
		Provider:    string(domain.LLMCodex),
		Model:       "gpt-5-mini",
		CachedModel: "stale-old-model",
	})
	if resolvedExplicit.Model != "gpt-5-mini" {
		t.Fatalf("expected explicit model preserved, got %q", resolvedExplicit.Model)
	}
}

func TestCodexPromptPreservesSpeakerLanguage(t *testing.T) {
	inst := canvas.BaseInstructions()
	if !strings.Contains(inst, "preserve the speaker's original language") || !strings.Contains(inst, "OK") {
		t.Fatalf("expected BaseInstructions to guard against cross-language drift on leading English words, got:\n%s", inst)
	}
}

func TestCodexContextReuseAndResetPolicies(t *testing.T) {
	t.Run("reuse keeps same DriverSession across dictations and increments turns & cache", func(t *testing.T) {
		var factoryCalls atomic.Int32
		var createdSessions []*fakeCanvasDriverSession
		var mu sync.Mutex
		turnSeq := atomic.Int32{}

		nowMu := sync.Mutex{}
		now := time.Date(2026, 12, 19, 6, 0, 0, 0, time.UTC)
		getNow := func() time.Time {
			nowMu.Lock()
			defer nowMu.Unlock()
			return now
		}
		advanceNow := func(d time.Duration) {
			nowMu.Lock()
			now = now.Add(d)
			nowMu.Unlock()
		}

		factory := func(context.Context, canvas.SessionInit) (canvas.DriverSession, error) {
			factoryCalls.Add(1)
			sess := &fakeCanvasDriverSession{
				name: "codex",
				runTurn: func(ctx context.Context, turn canvas.DeltaTurn, onTool canvas.ToolCallHandler) (canvas.TurnMeta, error) {
					n := turnSeq.Add(1)
					if n == 4 {
						envelope := canvas.FormatDeltaEnvelope(turn)
						if !strings.Contains(envelope, "<context>") || !strings.Contains(envelope, "com.example.browser") || strings.Contains(envelope, "com.example.editor") {
							t.Errorf("stale app context: %s", envelope)
						}
					}
					cached := int64(0)
					if n >= 2 {
						cached = 1344
					}
					return canvas.TurnMeta{
						Driver:       "codex",
						Model:        "GPT-6 Luna",
						InputTokens:  1400,
						CachedTokens: cached,
					}, nil
				},
			}
			mu.Lock()
			createdSessions = append(createdSessions, sess)
			mu.Unlock()
			return sess, nil
		}

		native := &fakeNative{activeApp: domain.ActiveAppContext{BundleID: "com.example.editor"}}
		ctrl, sub, emit := canvasTestFixture(t, factory, nil, native, nil, func(s *domain.Settings) {
			s.CodexContextPolicy = domain.CodexContextReuse
			s.LLM = domain.LLMConfig{Provider: string(domain.LLMCodex)}
		})
		ctrl.now = getNow
		ctrl.deps.CanvasDriverProvider = func(domain.LLMConfig) canvas.DriverFactory {
			return factory
		}
		ctrl.deps.CanvasDriverFactory = nil

		// Dictation 1 -> turn 1, CacheHitPct = 0 (measured miss)
		if err := ctrl.StartRecording(t.Context(), domain.HotkeyPTT); err != nil {
			t.Fatal(err)
		}
		emit("第一段测试内容。")
		if err := ctrl.StopRecording(t.Context()); err != nil {
			t.Fatal(err)
		}
		awaitPhase(t, sub, domain.CapsuleSuccess)

		if got := factoryCalls.Load(); got != 1 {
			t.Fatalf("expected 1 session after dictation 1, got %d", got)
		}
		st1 := ctrl.canvasRT.orch.AgentStatus()
		if st1.TurnCount != 1 || st1.ContextTokens != 1400 || st1.CacheHitPct != 0 || st1.Model != "GPT-6 Luna" {
			t.Fatalf("unexpected status after dictation 1: %+v", st1)
		}

		// Dictation 2 in SAME app after 30 minutes -> reuses exact same DriverSession!
		advanceNow(30 * time.Minute)
		if err := ctrl.StartRecording(t.Context(), domain.HotkeyPTT); err != nil {
			t.Fatal(err)
		}
		emit("第二段复用会话。")
		if err := ctrl.StopRecording(t.Context()); err != nil {
			t.Fatal(err)
		}
		awaitPhase(t, sub, domain.CapsuleSuccess)

		if got := factoryCalls.Load(); got != 1 {
			t.Fatalf("expected SAME DriverSession reused on dictation 2, factoryCalls=%d", got)
		}
		st2 := ctrl.canvasRT.orch.AgentStatus()
		if st2.TurnCount != 2 || st2.ContextTokens != 1400 || st2.CacheHitPct != 96 {
			t.Fatalf("unexpected status after dictation 2: %+v", st2)
		}

		// Manual ResetCanvasSession closes old session and zeroes counters.
		if err := ctrl.ResetCanvasSession(t.Context()); err != nil {
			t.Fatal(err)
		}
		stReset := ctrl.canvasRT.orch.AgentStatus()
		if stReset.TurnCount != 0 || stReset.ContextTokens != 0 || stReset.CacheHitPct != -1 {
			t.Fatalf("expected zeroed metrics after ResetCanvasSession, got %+v", stReset)
		}
		mu.Lock()
		firstClosed := createdSessions[0].closed.Load()
		mu.Unlock()
		if firstClosed == 0 {
			t.Fatalf("expected first DriverSession closed on manual reset")
		}

		// Dictation 3 after manual reset creates a fresh session.
		if err := ctrl.StartRecording(t.Context(), domain.HotkeyPTT); err != nil {
			t.Fatal(err)
		}
		emit("第三段全新会话。")
		if err := ctrl.StopRecording(t.Context()); err != nil {
			t.Fatal(err)
		}
		awaitPhase(t, sub, domain.CapsuleSuccess)
		if got := factoryCalls.Load(); got != 2 {
			t.Fatalf("expected fresh session after manual reset, factoryCalls=%d", got)
		}

		// Dictation 4 in DIFFERENT app reuses the thread.
		native.activeApp = domain.ActiveAppContext{BundleID: "com.example.browser"}
		if err := ctrl.StartRecording(t.Context(), domain.HotkeyPTT); err != nil {
			t.Fatal(err)
		}
		emit("第四段切换应用。")
		if err := ctrl.StopRecording(t.Context()); err != nil {
			t.Fatal(err)
		}
		awaitPhase(t, sub, domain.CapsuleSuccess)
		if got := factoryCalls.Load(); got != 2 {
			t.Fatalf("expected reused session on app switch, factoryCalls=%d", got)
		}
	})

	t.Run("idle TTL, per_dictation, turn limit, and token limit trigger rotation", func(t *testing.T) {
		now := time.Date(2026, 12, 19, 6, 0, 0, 0, time.UTC)
		getNow := func() time.Time { return now }

		// per_dictation always creates a new session.
		var pdCalls atomic.Int32
		pdFactory := func(context.Context, canvas.SessionInit) (canvas.DriverSession, error) {
			pdCalls.Add(1)
			return &fakeCanvasDriverSession{
				name: "codex",
				runTurn: func(context.Context, canvas.DeltaTurn, canvas.ToolCallHandler) (canvas.TurnMeta, error) {
					return canvas.TurnMeta{Driver: "codex", Model: "GPT-6 Luna", InputTokens: 500, CachedTokens: 0}, nil
				},
			}, nil
		}
		native := &fakeNative{activeApp: domain.ActiveAppContext{BundleID: "com.example.editor"}}
		ctrl, sub, emit := canvasTestFixture(t, pdFactory, nil, native, nil, func(s *domain.Settings) {
			s.CodexContextPolicy = domain.CodexContextPerDictation
			s.LLM = domain.LLMConfig{Provider: string(domain.LLMCodex)}
		})
		ctrl.now = getNow

		for i := range 2 {
			if err := ctrl.StartRecording(t.Context(), domain.HotkeyPTT); err != nil {
				t.Fatal(err)
			}
			emit("独立会话测试。")
			time.Sleep(50 * time.Millisecond)
			if err := ctrl.StopRecording(t.Context()); err != nil {
				t.Fatal(err)
			}
			awaitPhase(t, sub, domain.CapsuleSuccess)
			if int(pdCalls.Load()) != i+1 {
				t.Fatalf("per_dictation iteration %d: expected %d sessions, got %d", i+1, i+1, pdCalls.Load())
			}
		}

		// Token limit (>=160000), turn limit (>=512), idle TTL (4h), and slow_latency in Orchestrator.
		var rotCalls atomic.Int32
		var rotMu sync.Mutex
		var rotReasons []string
		var nextInput atomic.Int64
		var nextDurMS atomic.Int64
		nextInput.Store(3800)
		nextDurMS.Store(500)
		doc := canvas.NewSubtitleDocument("rot", nil)
		orch := canvas.NewOrchestrator(doc, func(_ context.Context, init canvas.SessionInit) (canvas.DriverSession, error) {
			rotCalls.Add(1)
			rotMu.Lock()
			rotReasons = append(rotReasons, init.RotationReason)
			rotMu.Unlock()
			return &fakeCanvasDriverSession{
				name: "codex",
				runTurn: func(context.Context, canvas.DeltaTurn, canvas.ToolCallHandler) (canvas.TurnMeta, error) {
					return canvas.TurnMeta{
						Driver:       "codex",
						Model:        "GPT-6 Luna",
						InputTokens:  nextInput.Load(),
						CachedTokens: 100,
						DurationMS:   nextDurMS.Load(),
					}, nil
				},
			}, nil
		}, canvas.WithOrchClock(getNow))
		defer func() { _ = orch.Close() }()

		runOne := func(text string) {
			seg := doc.AddDraft(text, false)
			orch.Enqueue(seg.ID)
			if err := orch.Flush(t.Context(), time.Second); err != nil {
				t.Fatal(err)
			}
		}

		// 512 turns fit in session 1; turn 513 rotates to session 2.
		for range 512 {
			runOne("测试轮次")
		}
		if got := rotCalls.Load(); got != 1 {
			t.Fatalf("expected 1 session for 512 turns, got %d", got)
		}
		runOne("第五百一十三轮触发轮换")
		if got := rotCalls.Load(); got != 2 {
			t.Fatalf("expected rotation on 513th turn, got %d", got)
		}

		// Token limit >= 160000 rotates on next turn (64k-159k stays sticky when fast).
		nextInput.Store(100000)
		runOne("十万上下文但响应快不轮换")
		if got := rotCalls.Load(); got != 2 {
			t.Fatalf("100k fast turn should stay on session 2, got %d", got)
		}
		nextInput.Store(160000)
		runOne("超大上下文轮次")
		if got := rotCalls.Load(); got != 2 {
			t.Fatalf("expected same session for triggering turn, got %d", got)
		}
		nextInput.Store(3800)
		runOne("超限后下一轮")
		if got := rotCalls.Load(); got != 3 {
			t.Fatalf("expected rotation after 160k tokens, got %d", got)
		}

		// Adaptive slow_latency: single slow turn >=8s at >=64k does NOT rotate;
		// 2 consecutive slow turns >=8s at >=64k DO rotate with slow_latency.
		nextInput.Store(70000)
		nextDurMS.Store(8500)
		runOne("大上下文偶发慢轮")
		if orch.ShouldRotate(now) {
			t.Fatal("single slow turn must not rotate")
		}
		nextDurMS.Store(1200)
		runOne("恢复快速")
		nextDurMS.Store(8200)
		runOne("连续慢轮1")
		nextDurMS.Store(8100)
		runOne("连续慢轮2")
		if !orch.ShouldRotate(now) {
			t.Fatal("expected ShouldRotate true after 2 consecutive slow turns at >=64k")
		}
		nextInput.Store(3800)
		nextDurMS.Store(500)
		runOne("慢速轮换后")
		if got := rotCalls.Load(); got != 4 {
			t.Fatalf("expected rotation after slow_latency, got %d", got)
		}

		// Idle >= 4 hours rotates on next turn (3h59m stays sticky).
		now = now.Add(3*time.Hour + 59*time.Minute)
		if orch.ShouldRotate(now) {
			t.Fatal("3h59m idle should not trigger 4h TTL")
		}
		now = now.Add(2 * time.Minute)
		if !orch.ShouldRotate(now) {
			t.Fatal("expected ShouldRotate true after 4h idle")
		}
		runOne("超时后下一轮")
		if got := rotCalls.Load(); got != 5 {
			t.Fatalf("expected rotation after 4h idle TTL, got %d", got)
		}
		rotMu.Lock()
		defer rotMu.Unlock()
		wantReasons := []string{"cold_start", "turn_limit", "token_limit", "slow_latency", "idle_expired"}
		if len(rotReasons) != len(wantReasons) {
			t.Fatalf("rotation reasons = %v, want %v", rotReasons, wantReasons)
		}
		for i, want := range wantReasons {
			if rotReasons[i] != want {
				t.Fatalf("rotation[%d] = %q, want %q (all=%v)", i, rotReasons[i], want, rotReasons)
			}
		}
	})
}

func TestToolUsageRecorded(t *testing.T) {
	emitUsage := func(ctx context.Context) {
		domain.EmitLLMUsage(ctx, domain.LLMCallUsage{Provider: "codex", Model: "test", InputTokens: 3800, CacheReadTokens: 3000, InputIncludesCache: true})
	}
	factory := func(context.Context, canvas.SessionInit) (canvas.DriverSession, error) {
		return &fakeCanvasDriverSession{name: "codex", runTurn: func(ctx context.Context, _ canvas.DeltaTurn, _ canvas.ToolCallHandler) (canvas.TurnMeta, error) {
			emitUsage(ctx)
			return canvas.TurnMeta{}, nil
		}}, nil
	}
	ctrl, sub, emit := canvasTestFixture(t, factory, nil, &fakeNative{}, nil, func(s *domain.Settings) { s.CodexContextPolicy = domain.CodexContextReuse })
	store := ctrl.deps.Store.(*storage.SQLiteStore)
	ctrl.deps.Usage = store
	for _, text := range []string{"第一段语音", "第二段语音"} {
		if err := ctrl.StartRecording(t.Context(), domain.HotkeyPTT); err != nil {
			t.Fatal(err)
		}
		emit(text)
		if err := ctrl.StopRecording(t.Context()); err != nil {
			t.Fatal(err)
		}
		awaitPhase(t, sub, domain.CapsuleSuccess)
	}
	summary, err := store.UsageSummary(t.Context(), time.Now(), 10)
	if err != nil || len(summary.Recent) != 2 || summary.Recent[0].HistoryID == summary.Recent[1].HistoryID {
		t.Fatal(summary, err)
	}
	for _, e := range summary.Recent {
		if e.Feature != domain.UsageFeatureLivePolish || e.CacheReadTokens != 3000 || e.HistoryID == 0 {
			t.Fatal(e)
		}
	}
	merger := &fakeBufferMerger{handler: func(ctx context.Context, _ buffer.MergeRequest) (buffer.MergeResult, error) {
		emitUsage(ctx)
		return buffer.MergeResult{MergedText: "草稿", Mode: buffer.ModeAppend}, nil
	}}
	bc, bs := newTestBufferController(t, true, nil, &fakeBufferNative{}, merger)
	bc.deps.Usage = bs
	bc.buf.PinText("原文", domain.ActiveAppContext{})
	bc.completeBufferRound(domain.ActiveAppContext{}, "补充", domain.DefaultSettings(), true)
	bc.workersWg.Wait()
	summary, err = bs.UsageSummary(t.Context(), time.Now(), 1)
	if err != nil || len(summary.Recent) != 1 || summary.Recent[0].Feature != domain.UsageFeaturePolish || summary.Recent[0].CacheReadTokens != 3000 {
		t.Fatal(summary, err)
	}
}

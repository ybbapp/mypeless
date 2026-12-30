package pipeline

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/ybbapp/mypeless/internal/canvas"
	"github.com/ybbapp/mypeless/internal/domain"
)

type gatedAudio struct {
	fakeAudio
	stopStarted chan struct{}
	stopRelease chan struct{}
}

func (a *gatedAudio) Stop(ctx context.Context) (domain.AudioBuffer, error) {
	if a.stopStarted != nil {
		select {
		case a.stopStarted <- struct{}{}:
		default:
		}
	}
	if a.stopRelease != nil {
		select {
		case <-a.stopRelease:
		case <-ctx.Done():
			return domain.AudioBuffer{}, ctx.Err()
		}
	}
	return a.fakeAudio.Stop(ctx)
}

func TestDictationStageTransitionsFullLifecycleAndFallback(t *testing.T) {
	baseTime := time.Date(2026, 12, 21, 9, 0, 0, 0, time.UTC)
	var clockMu sync.Mutex
	now := baseTime
	clock := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return now
	}
	advance := func(d time.Duration) {
		clockMu.Lock()
		now = now.Add(d)
		clockMu.Unlock()
	}

	audio := &gatedAudio{
		fakeAudio: fakeAudio{
			stopBuf: domain.AudioBuffer{Samples: []float32{0.2, 0.4}, Duration: 2 * time.Second},
		},
		stopStarted: make(chan struct{}, 1),
		stopRelease: make(chan struct{}),
	}

	streamConnectGate := make(chan struct{})
	streamFinishStarted := make(chan struct{}, 1)
	streamFinishRelease := make(chan struct{})
	batchStarted := make(chan struct{}, 1)
	batchRelease := make(chan struct{})
	var partialMu sync.Mutex
	var emitPartial func(domain.PartialTranscript)

	engine := &fakeStreamEngine{
		fakeSTTEngine: &fakeSTTEngine{
			id: domain.STTOMLX,
			fn: func(context.Context, domain.AudioBuffer, domain.TranscribeOptions) (domain.Transcription, error) {
				batchStarted <- struct{}{}
				<-batchRelease
				return domain.Transcription{Text: "今天把阶段提示上线并检查一下响应速度", Language: "zh"}, nil
			},
		},
		start: func(_ context.Context, _ domain.TranscribeOptions, partial func(domain.PartialTranscript)) (domain.StreamingSTTSession, error) {
			<-streamConnectGate
			partialMu.Lock()
			emitPartial = partial
			partialMu.Unlock()
			return &fakeStreamSession{
				push:   func(domain.AudioChunk) error { return nil },
				cancel: func() {},
				finish: func(context.Context) (domain.Transcription, error) {
					streamFinishStarted <- struct{}{}
					<-streamFinishRelease
					// Fail stream finish to trigger StageSTTFallback batch transcription.
					return domain.Transcription{}, errors.New("stream finish incomplete")
				},
			}, nil
		},
	}

	aiStarted := make(chan struct{}, 1)
	aiEmitFirst := make(chan struct{})
	aiFinish := make(chan struct{})
	aiStub := &streamingAIStub{
		stream: func(ctx context.Context, _ domain.LLMConfig, _ string, _ string, delta func(string)) (string, error) {
			aiStarted <- struct{}{}
			<-aiEmitFirst
			delta("今天把阶段提示上线，")
			<-aiFinish
			delta("并检查响应速度。")
			return "今天把阶段提示上线，并检查响应速度。", nil
		},
	}

	native := &gatedInjector{
		fakeNative: &fakeNative{},
		requests:   make(chan domain.InjectionRequest, 1),
		release:    make(chan struct{}),
	}

	ctrl, sub := dictationFixture(t, Deps{
		Audio:  audio,
		Native: native,
		LLM:    aiStub,
		Clock:  clock,
	}, engine, func(settings *domain.Settings) {
		settings.STT = domain.STTConfig{Provider: domain.STTOMLX, Model: "Qwen3-ASR"}
		settings.AutoPolish = true
		settings.LiveStreaming = true
		settings.DisablePolishFastPath = true
		settings.LLM = domain.LLMConfig{Provider: "deepseek", BaseURL: "http://localhost/v1", Model: "deepseek-chat"}
	})

	ctx := t.Context()
	if err := ctrl.StartRecording(ctx, domain.HotkeyPTT); err != nil {
		t.Fatal(err)
	}

	// 1. Streaming connect stage while StartStream handshake is in flight.
	connecting := waitForSnapshot(t, sub, func(s domain.AppSnapshot) bool {
		return s.Capsule.Phase == domain.CapsuleListening && s.Capsule.Stage == domain.StageSTTConnecting
	}).Capsule
	if connecting.StageDetail != "oMLX" || connecting.StageStartedAt.IsZero() {
		t.Fatalf("unexpected connecting stage: %+v", connecting)
	}

	// Release handshake -> stage clears back to StageNone during normal listening.
	close(streamConnectGate)
	waitForSnapshot(t, sub, func(s domain.AppSnapshot) bool {
		return s.Capsule.Phase == domain.CapsuleListening && s.Capsule.Stage == domain.StageNone
	})

	// 2. Continuous voice >2.5s without partial -> StageSTTWaiting.
	audio.pushLevel(0.35)
	waitForSnapshot(t, sub, func(s domain.AppSnapshot) bool {
		return s.Capsule.Phase == domain.CapsuleListening && len(s.Capsule.Levels) > 0
	})
	advance(2600 * time.Millisecond)
	audio.pushLevel(0.40)
	waiting := waitForSnapshot(t, sub, func(s domain.AppSnapshot) bool {
		return s.Capsule.Phase == domain.CapsuleListening && s.Capsule.Stage == domain.StageSTTWaiting
	}).Capsule
	if waiting.StageDetail != "oMLX" || waiting.StageStartedAt.IsZero() {
		t.Fatalf("unexpected stt waiting stage: %+v", waiting)
	}

	// Arriving partial clears StageSTTWaiting immediately.
	advance(300 * time.Millisecond)
	partialMu.Lock()
	cb := emitPartial
	partialMu.Unlock()
	cb(domain.PartialTranscript{Text: "今天把阶段提示"})
	waitForSnapshot(t, sub, func(s domain.AppSnapshot) bool {
		return s.Capsule.Phase == domain.CapsuleListening && s.Capsule.Stage == domain.StageNone && s.Capsule.PartialText == "今天把阶段提示"
	})

	// Push exact samples matching stopBuf so stream.finish runs before falling back.
	audio.samplesCh <- domain.AudioChunk{Samples: audio.stopBuf.Samples}

	// 3. StopRecording -> StageStoppingAudio while Audio.Stop is draining.
	stopDone := make(chan error, 1)
	go func() {
		stopDone <- ctrl.StopRecording(ctx)
	}()
	awaitValue(t, audio.stopStarted)
	stopping := waitForSnapshot(t, sub, func(s domain.AppSnapshot) bool {
		return s.Capsule.Stage == domain.StageStoppingAudio
	}).Capsule
	if stopping.StageStartedAt.IsZero() {
		t.Fatalf("expected StageStartedAt on StageStoppingAudio: %+v", stopping)
	}

	// Finish Audio.Stop -> StageSTTFinalizing.
	advance(200 * time.Millisecond)
	close(audio.stopRelease)
	if err := awaitValue(t, stopDone); err != nil {
		t.Fatal(err)
	}
	awaitValue(t, streamFinishStarted)
	finalizing := waitForSnapshot(t, sub, func(s domain.AppSnapshot) bool {
		return s.Capsule.Phase == domain.CapsuleTranscribing && s.Capsule.Stage == domain.StageSTTFinalizing
	}).Capsule
	if finalizing.StageDetail != "oMLX" {
		t.Fatalf("expected oMLX detail on StageSTTFinalizing, got %+v", finalizing)
	}

	// 4. Stream finish fails -> StageSTTFallback during full-audio re-transcription.
	advance(1200 * time.Millisecond)
	close(streamFinishRelease)
	awaitValue(t, batchStarted)
	fallback := waitForSnapshot(t, sub, func(s domain.AppSnapshot) bool {
		return s.Capsule.Phase == domain.CapsuleTranscribing && s.Capsule.Stage == domain.StageSTTFallback
	}).Capsule
	if fallback.StageDetail != "oMLX" || !fallback.StageStartedAt.After(finalizing.StageStartedAt) {
		t.Fatalf("unexpected fallback stage: %+v (prev=%v)", fallback, finalizing.StageStartedAt)
	}

	// 5. Batch STT finishes -> StageAIWaiting before first LLM token.
	advance(1500 * time.Millisecond)
	close(batchRelease)
	awaitValue(t, aiStarted)
	aiWaiting := waitForSnapshot(t, sub, func(s domain.AppSnapshot) bool {
		return s.Capsule.Phase == domain.CapsulePolishing && s.Capsule.Stage == domain.StageAIWaiting
	}).Capsule
	if aiWaiting.StageDetail != "DeepSeek Chat" || !aiWaiting.CanSkipPolish {
		t.Fatalf("unexpected aiWaiting stage: %+v", aiWaiting)
	}

	// 6. First delta chunk -> immediately switches to StageAIStreaming.
	advance(900 * time.Millisecond)
	close(aiEmitFirst)
	aiStreaming := waitForSnapshot(t, sub, func(s domain.AppSnapshot) bool {
		return s.Capsule.Phase == domain.CapsulePolishing && s.Capsule.Stage == domain.StageAIStreaming
	}).Capsule
	if aiStreaming.PolishedText == "" || !aiStreaming.StageStartedAt.After(aiWaiting.StageStartedAt) {
		t.Fatalf("unexpected aiStreaming stage: %+v", aiStreaming)
	}

	// 7. LLM finishes -> StageInjecting while writing into target app.
	advance(600 * time.Millisecond)
	close(aiFinish)
	awaitValue(t, native.requests)
	injecting := waitForSnapshot(t, sub, func(s domain.AppSnapshot) bool {
		return s.Capsule.Phase == domain.CapsuleInjecting && s.Capsule.Stage == domain.StageInjecting
	}).Capsule
	if injecting.StageStartedAt.IsZero() {
		t.Fatalf("expected StageStartedAt on StageInjecting: %+v", injecting)
	}

	// 8. Injection completes -> CapsuleSuccess with cleared stage.
	close(native.release)
	done := awaitPhase(t, sub, domain.CapsuleSuccess)
	if done.Stage != domain.StageNone || !done.StageStartedAt.IsZero() || done.StageDetail != "" {
		t.Fatalf("expected cleared stage on success, got %+v", done)
	}
}

func TestDictationStageCanvasFinalizing(t *testing.T) {
	finalTurnStarted := make(chan struct{}, 1)
	finalTurnRelease := make(chan struct{})
	session := &fakeCanvasDriverSession{
		name: string(domain.LLMCodex),
		runTurn: func(ctx context.Context, turn canvas.DeltaTurn, onTool canvas.ToolCallHandler) (canvas.TurnMeta, error) {
			if turn.Final {
				select {
				case finalTurnStarted <- struct{}{}:
				default:
				}
				select {
				case <-finalTurnRelease:
				case <-ctx.Done():
					return canvas.TurnMeta{}, ctx.Err()
				}
			}
			return canvas.TurnMeta{Driver: string(domain.LLMCodex)}, nil
		},
	}
	factory := func(context.Context, canvas.SessionInit) (canvas.DriverSession, error) {
		return session, nil
	}

	native := &fakeNative{}
	ctrl, sub, emitPartial := canvasTestFixture(t, factory, nil, native, nil, func(s *domain.Settings) {
		s.AutoPolish = true
		s.LLM = domain.LLMConfig{Provider: string(domain.LLMCodex), Model: "gpt-5.3-codex"}
	})

	ctx := t.Context()
	if err := ctrl.StartRecording(ctx, domain.HotkeyPTT); err != nil {
		t.Fatal(err)
	}
	emitPartial("我们把实时画布终稿阶段也接入胶囊提示")
	waitForSnapshot(t, sub, func(s domain.AppSnapshot) bool {
		return s.Capsule.Phase == domain.CapsuleListening && s.Capsule.Canvas != nil
	})

	if err := ctrl.StopRecording(ctx); err != nil {
		t.Fatal(err)
	}
	awaitValue(t, finalTurnStarted)
	finalizing := waitForSnapshot(t, sub, func(s domain.AppSnapshot) bool {
		return s.Capsule.Phase == domain.CapsulePolishing && s.Capsule.Stage == domain.StageCanvasFinalizing
	}).Capsule
	if finalizing.StageDetail != "Codex" || finalizing.StageStartedAt.IsZero() {
		t.Fatalf("unexpected canvas finalizing stage: %+v", finalizing)
	}

	close(finalTurnRelease)
	done := awaitPhase(t, sub, domain.CapsuleSuccess)
	if done.Stage != domain.StageNone {
		t.Fatalf("expected cleared stage after canvas success, got %+v", done)
	}
}

func TestLLMStageDetailFormalNames(t *testing.T) {
	cases := []struct {
		cfg    domain.LLMConfig
		driver string
		want   string
	}{
		{domain.LLMConfig{Provider: string(domain.LLMCodex), Model: "happeny/gpt-6-luna"}, "codex", "Codex"},
		{domain.LLMConfig{Provider: "openai", Model: "gpt-4o-mini"}, "", "GPT-4o Mini"},
		{domain.LLMConfig{Provider: "custom", Model: "happeny/gpt-6-luna"}, "", "GPT-6 Luna"},
		{domain.LLMConfig{Provider: "openrouter", Model: "anthropic/claude-3.7-sonnet-20250219"}, "", "Claude 3.7 Sonnet"},
		{domain.LLMConfig{Provider: "deepseek", Model: "deepseek-chat"}, "", "DeepSeek Chat"},
		{domain.LLMConfig{Provider: "deepseek", Model: ""}, "", "DeepSeek"},
		{domain.LLMConfig{Provider: "custom", Model: "my-proxy/very-long-custom-model-identifier-exceeding-limit"}, "", "very-long-custom-model"},
	}
	for _, tc := range cases {
		if got := llmStageDetail(tc.cfg, tc.driver); got != tc.want {
			t.Errorf("llmStageDetail(%+v, %q) = %q, want %q", tc.cfg, tc.driver, got, tc.want)
		}
	}
}

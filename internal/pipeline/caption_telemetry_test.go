package pipeline

import (
	"testing"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
)

func TestBaseCaptionTelemetryByProvider(t *testing.T) {
	omni := baseCaptionTelemetry(domain.STTConfig{Provider: domain.STTSGLangOmni}, nil)
	if omni == nil || omni.STTEngine != "sglang-omni" || omni.STTBackend != "MLX" || omni.ComputeHost != "local" || omni.STTModel != "Qwen3-ASR-1.7B-4bit" {
		t.Fatalf("unexpected omni telemetry: %+v", omni)
	}

	apple := baseCaptionTelemetry(domain.STTConfig{Provider: domain.STTAppleSpeech, RequireOnDevice: true}, nil)
	if apple == nil || apple.STTEngine != "Apple Speech" || apple.STTBackend != "On-Device" || apple.ComputeHost != "local" {
		t.Fatalf("unexpected apple telemetry: %+v", apple)
	}

	cloud := baseCaptionTelemetry(domain.STTConfig{Provider: domain.STTDeepgram, Model: "nova-3"}, nil)
	if cloud == nil || cloud.STTEngine != "Deepgram" || cloud.STTBackend != "Cloud" || cloud.ComputeHost != "cloud" || cloud.STTMemMB != 0 {
		t.Fatalf("unexpected cloud telemetry: %+v", cloud)
	}

	localOpenAI := baseCaptionTelemetry(domain.STTConfig{Provider: domain.STTOpenAI, BaseURL: "http://127.0.0.1:8080/v1", Model: "whisper-large"}, nil)
	if localOpenAI == nil || localOpenAI.STTBackend != "Local" || localOpenAI.ComputeHost != "local" {
		t.Fatalf("unexpected local OpenAI telemetry: %+v", localOpenAI)
	}
}

func TestPipelineTelemetryMergeAndLLMWithoutUsageStore(t *testing.T) {
	c := &Controller{}
	cfg := domain.STTConfig{Provider: domain.STTSGLangOmni}

	c.mu.Lock()
	c.applySTTMetricsLocked(cfg, nil, domain.STTMetrics{
		Engine:          "sglang-omni",
		Backend:         "MLX",
		Model:           "Qwen3-ASR-1.7B-4bit",
		ComputeHost:     "local",
		AudioDurationMS: 4200,
		FirstMS:         142,
		LatencyMS:       320,
		RTF:             0.08,
		MemMB:           1454,
		MemPeakMB:       1618,
	})
	c.mu.Unlock()

	// LLM usage observer must update Capsule.Telemetry even when Usage store is nil.
	rec := &recordingSession{settings: domain.Settings{STT: cfg}}
	ctx := c.observeUsage(t.Context(), rec, domain.UsageFeaturePolish)
	domain.EmitLLMUsage(ctx, domain.LLMCallUsage{
		TTFTMS:       380,
		DurationMS:   680,
		TokensPerSec: 92,
	})

	snap := c.CaptionTelemetrySnapshot()
	if snap == nil {
		t.Fatal("expected non-nil telemetry snapshot")
	}
	if snap.STTLatencyMS != 320 || snap.STTFirstMS != 142 || snap.STTMemMB != 1454 || snap.STTMemPeakMB != 1618 {
		t.Fatalf("STT metrics lost after LLM update: %+v", snap)
	}
	if snap.LLMTTFTMS != 380 || snap.LLMLatencyMS != 680 || snap.LLMTokensPerSec != 92 {
		t.Fatalf("LLM metrics missing: %+v", snap)
	}

	// Returned snapshot is detached from controller state.
	snap.STTMemMB = 0
	if c.CaptionTelemetrySnapshot().STTMemMB != 1454 {
		t.Fatal("CaptionTelemetrySnapshot must return a cloned pointer")
	}

	// Cloud fallback clears memory metrics.
	cloudCfg := domain.STTConfig{Provider: domain.STTDeepgram, Model: "nova-3"}
	c.mu.Lock()
	c.snapshot.Capsule.Telemetry = baseCaptionTelemetry(cloudCfg, nil)
	c.applySTTDurationFallbackLocked(cloudCfg, nil, 210*time.Millisecond, 2*time.Second)
	c.mu.Unlock()
	cloudSnap := c.CaptionTelemetrySnapshot()
	if cloudSnap.STTMemMB != 0 || cloudSnap.STTLatencyMS != 210 || cloudSnap.STTBackend != "Cloud" {
		t.Fatalf("unexpected cloud fallback telemetry: %+v", cloudSnap)
	}
}

func TestMicDeviceResolutionAndRemotePropagation(t *testing.T) {
	audio := &fakeAudio{
		devices: []domain.AudioDevice{
			{ID: "builtin", Name: "MacBook Pro 麦克风", Default: true},
			{ID: "airpods", Name: "AirPods Pro"},
			{ID: domain.PhoneMicDeviceID, Name: "Phone WebRTC Mic · 鱼@iPhone", Remote: true},
		},
	}
	c := &Controller{
		deps: Deps{Audio: audio},
		snapshot: domain.AppSnapshot{
			Settings: domain.DefaultSettings(),
		},
	}

	// Default local mic name.
	if got := c.resolveDictationMicDevice(t.Context(), domain.Settings{}); got != "MacBook Pro 麦克风" {
		t.Fatalf("default mic = %q, want MacBook Pro 麦克风", got)
	}
	// Explicitly selected AirPods mic.
	if got := c.resolveDictationMicDevice(t.Context(), domain.Settings{AudioDeviceID: "airpods"}); got != "AirPods Pro" {
		t.Fatalf("selected mic = %q, want AirPods Pro", got)
	}
	// Explicitly selected WebRTC phone mic strips transport prefix.
	if got := c.resolveDictationMicDevice(t.Context(), domain.Settings{AudioDeviceID: domain.PhoneMicDeviceID}); got != "鱼@iPhone" {
		t.Fatalf("phone mic = %q, want 鱼@iPhone", got)
	}

	// Remote dictation capsule cleans verbose generation suffix and stores in both CapsuleState and Telemetry.
	c.BeginRemoteDictationCapsule("iPhone SE (3rd generation)", "sess-1")
	cs := c.Snapshot().Capsule
	if cs.MicDeviceName != "iPhone SE" {
		t.Fatalf("MicDeviceName = %q, want iPhone SE", cs.MicDeviceName)
	}
	if cs.Telemetry == nil || cs.Telemetry.MicDevice != "iPhone SE" {
		t.Fatalf("Telemetry.MicDevice = %+v, want iPhone SE", cs.Telemetry)
	}

	// STT metric update preserves MicDevice.
	c.mu.Lock()
	c.applySTTMetricsLocked(c.snapshot.Settings.STT, nil, domain.STTMetrics{
		Engine:    "sglang-omni",
		Backend:   "MLX",
		Model:     "voxt-qwen3_asr-00fe8e3ae95c",
		LatencyMS: 180,
	})
	c.mu.Unlock()
	if got := c.CaptionTelemetrySnapshot(); got == nil || got.MicDevice != "iPhone SE" {
		t.Fatalf("MicDevice lost after STT metrics update: %+v", got)
	}
}

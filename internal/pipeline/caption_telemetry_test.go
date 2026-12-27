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

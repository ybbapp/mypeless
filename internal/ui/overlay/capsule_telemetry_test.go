package overlay

import (
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
)

func TestCapsuleTelemetryFormatting(t *testing.T) {
	// 1. Local MLX listening state.
	mlx := &domain.CaptionTelemetry{
		STTEngine:       "sglang-omni",
		STTBackend:      "MLX",
		STTModel:        "Qwen3-ASR-1.7B-4bit",
		ComputeHost:     "local",
		AudioDurationMS: 4200,
		STTFirstMS:      142,
		STTLatencyMS:    142,
		STTRTF:          0.11,
		STTMemMB:        1454,
		STTMemPeakMB:    1618,
		LLMTTFTMS:       380,
		LLMLatencyMS:    680,
		LLMTokensPerSec: 92,
	}
	listenSegs := formatTelemetrySegments(domain.CapsuleListening, mlx)
	if len(listenSegs) != 3 {
		t.Fatalf("listening segs=%+v", listenSegs)
	}
	if listenSegs[0].text != "Qwen3-ASR 1.7B (MLX)" || listenSegs[1].text != "142ms" || listenSegs[2].text != "1.42 GB" {
		t.Fatalf("unexpected listening segs: %+v", listenSegs)
	}
	if listenSegs[1].warn {
		t.Fatal("142ms must not warn")
	}

	// 2. Success state includes RTF and LLM latency.
	mlx.STTLatencyMS = 320
	succSegs := formatTelemetrySegments(domain.CapsuleSuccess, mlx)
	if len(succSegs) != 4 || succSegs[1].text != "320ms (0.11×)" || succSegs[3].text != "✦ 680ms" {
		t.Fatalf("unexpected success segs: %+v", succSegs)
	}

	// 3. Cloud STT hides zero memory item.
	cloud := &domain.CaptionTelemetry{
		STTEngine:    "Deepgram",
		STTBackend:   "Cloud",
		STTModel:     "nova-3",
		ComputeHost:  "cloud",
		STTLatencyMS: 210,
		STTMemMB:     0,
	}
	cloudSegs := formatTelemetrySegments(domain.CapsuleListening, cloud)
	if len(cloudSegs) != 2 || cloudSegs[0].text != "nova-3 (Cloud)" || cloudSegs[1].text != "210ms" {
		t.Fatalf("cloud segs should hide memory: %+v", cloudSegs)
	}

	// 4. Future iOS ANE WhisperKit format.
	ane := &domain.CaptionTelemetry{
		STTEngine:    "WhisperKit",
		STTBackend:   "ANE",
		ComputeHost:  "local",
		STTLatencyMS: 185,
		STTMemMB:     620,
	}
	aneSegs := formatTelemetrySegments(domain.CapsuleListening, ane)
	if len(aneSegs) != 3 || aneSegs[0].text != "WhisperKit (ANE)" || aneSegs[2].text != "620 MB" {
		t.Fatalf("unexpected ANE segs: %+v", aneSegs)
	}

	// 5. Anomaly warning threshold (>1500ms or RTF >0.6).
	slow := &domain.CaptionTelemetry{
		STTEngine:    "sglang-omni",
		STTBackend:   "MLX",
		STTLatencyMS: 1620,
		STTRTF:       0.72,
		LLMLatencyMS: 1800,
	}
	slowSegs := formatTelemetrySegments(domain.CapsuleSuccess, slow)
	if !slowSegs[1].warn || !slowSegs[2].warn {
		t.Fatalf("expected warn flags on slow STT & LLM: %+v", slowSegs)
	}

	// 6. Expanded detail line includes peak mem, audio duration, RTF, LLM TTFT/total.
	detail := formatTelemetryDetailLine(mlx)
	for _, want := range []string{"sglang-omni (MLX)", "Audio 4.2s", "RTF 0.11×", "Mem 1.42 GB (Peak 1.58 GB)", "LLM 380/680ms", "92 tok/s"} {
		if !strings.Contains(detail, want) {
			t.Fatalf("detail %q missing %q", detail, want)
		}
	}
}

func TestCapsuleExpandedDimensions(t *testing.T) {
	if capsuleWindowWidth != 600 {
		t.Fatalf("capsuleWindowWidth=%d, want 600", capsuleWindowWidth)
	}
	if capsuleTranscriptMaxCols != 70 {
		t.Fatalf("capsuleTranscriptMaxCols=%d, want 70", capsuleTranscriptMaxCols)
	}
	if capsulePaperMaxVisibleLines != 9 || capsulePaperMaxVisibleH != 181 {
		t.Fatalf("paper viewport lines=%d h=%d, want 9 / 181", capsulePaperMaxVisibleLines, capsulePaperMaxVisibleH)
	}
	if capsuleTypewriterMaxHeight != 413 {
		t.Fatalf("capsuleTypewriterMaxHeight=%d, want 413", capsuleTypewriterMaxHeight)
	}
}

func TestCapsuleTelemetryBarVisibilityAndToggle(t *testing.T) {
	settings := domain.DefaultSettings()
	settings.Language = domain.LanguageChinese
	settings.Theme = domain.ThemeDark
	tel := &domain.CaptionTelemetry{
		STTEngine:       "sglang-omni",
		STTBackend:      "MLX",
		STTModel:        "Qwen3-ASR-1.7B-4bit",
		ComputeHost:     "local",
		AudioDurationMS: 3000,
		STTLatencyMS:    142,
		STTRTF:          0.05,
		STTMemMB:        1454,
		STTMemPeakMB:    1618,
	}
	cs := domain.CapsuleState{
		Phase:       domain.CapsuleListening,
		PartialText: "测试字幕遥测",
		Telemetry:   tel,
	}
	noTelCS := cs
	noTelCS.Telemetry = nil

	_, hNoTel := desiredCapsuleSize(noTelCS)
	_, hWithTel := desiredCapsuleSize(cs)
	if hWithTel != hNoTel+capsuleTelemetryBarH {
		t.Fatalf("expected telemetry bar to add %dpx: noTel=%d withTel=%d", capsuleTelemetryBarH, hNoTel, hWithTel)
	}

	// Disabled via setting removes extra window height.
	disabledSettings := settings
	disabledSettings.HideCaptionTelemetry = true
	_, hDisabled := desiredCapsuleSizeForSnapshot(domain.AppSnapshot{Settings: disabledSettings, Capsule: cs})
	if hDisabled != hNoTel {
		t.Fatalf("disabled telemetry should not add height: got %d want %d", hDisabled, hNoTel)
	}

	// Render enabled bar, verify text, click to expand details.
	ctrl := newFakeController(domain.AppSnapshot{Settings: settings, Capsule: cs})
	tester := ui.NewTesterWith(NewCapsuleView(ctrl, &i18n.Translator{}), capsuleWindowWidth, float32(hWithTel+capsuleTelemetryDetailH), ui.TesterOptions{Dark: true})
	waitUntil(t, tester, time.Second, func() bool {
		return tester.HasText("Qwen3-ASR 1.7B (MLX)") && tester.HasText("142ms") && tester.HasText("1.42 GB")
	})
	if err := tester.Click("展开或收起字幕性能详情"); err != nil {
		t.Fatalf("click telemetry bar: %v", err)
	}
	waitUntil(t, tester, time.Second, func() bool {
		return tester.HasText("Peak 1.58 GB")
	})

	// Hide via settings -> telemetry disappears cleanly.
	ctrl.Publish(func(s *domain.AppSnapshot) {
		s.Settings.HideCaptionTelemetry = true
	})
	waitUntil(t, tester, time.Second, func() bool {
		return !tester.HasText("1.42 GB")
	})
}

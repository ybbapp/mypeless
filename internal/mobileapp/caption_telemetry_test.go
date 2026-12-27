package mobileapp

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/ybbapp/mypeless/internal/domain"
)

func TestMobileCaptionTelemetryFormatting(t *testing.T) {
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
	}
	if got := formatMobileTelemetryCompact("listening", mlx); got != "Qwen3-ASR 1.7B (MLX) · 142ms · 1.42 GB" {
		t.Fatalf("listening compact = %q", got)
	}
	mlx.STTLatencyMS = 320
	if got := formatMobileTelemetryCompact("success", mlx); got != "Qwen3-ASR 1.7B · 320ms (0.11×) · 1.42 GB · ✦ 680ms" {
		t.Fatalf("success compact = %q", got)
	}

	cloud := &domain.CaptionTelemetry{
		STTEngine:    "Deepgram",
		STTBackend:   "Cloud",
		STTModel:     "nova-3",
		ComputeHost:  "cloud",
		STTLatencyMS: 210,
		STTMemMB:     0,
	}
	if got := formatMobileTelemetryCompact("listening", cloud); got != "nova-3 (Cloud) · 210ms" {
		t.Fatalf("cloud compact should hide memory, got %q", got)
	}

	ane := &domain.CaptionTelemetry{
		STTEngine:    "WhisperKit",
		STTBackend:   "ANE",
		ComputeHost:  "local",
		STTLatencyMS: 165,
		STTMemMB:     620,
	}
	if got := formatMobileTelemetryCompact("listening", ane); got != "WhisperKit (ANE) · 165ms · 620 MB" {
		t.Fatalf("ANE compact = %q", got)
	}

	if !isMobileTelemetryWarn(1600, 0.2) || !isMobileTelemetryWarn(200, 0.7) || isMobileTelemetryWarn(300, 0.15) {
		t.Fatal("anomaly warning thresholds mismatch")
	}

	detail := formatMobileTelemetryDetail(mlx)
	for _, want := range []string{"sglang-omni (MLX)", "local", "Audio 4.2s", "RTF 0.11×", "Mem 1.42 GB (Peak 1.58 GB)", "LLM 380/680ms"} {
		if !strings.Contains(detail, want) {
			t.Fatalf("detail %q missing %q", detail, want)
		}
	}
}

func TestMobileCaptionDynamicColsAndLines(t *testing.T) {
	// iPad wide viewport must break the old 42-col cap up to 96 cols.
	if cols := captionColsForWidth(340); cols < 30 || cols > 45 {
		t.Fatalf("phone cols=%d out of expected range", cols)
	}
	if cols := captionColsForWidth(900); cols <= 42 || cols > 96 {
		t.Fatalf("iPad cols=%d should break 42 cap and stay <= 96", cols)
	}
	if cols := captionColsForWidth(1400); cols != 96 {
		t.Fatalf("very wide viewport should cap at 96 cols, got %d", cols)
	}

	// Phone line budgets: dynamic 3..5 collapsed, up to 8 expanded.
	for _, tc := range []struct {
		tablet, expanded bool
		content          int
		wantVis          int
		wantScroll       bool
	}{
		{false, false, 1, 3, false},
		{false, false, 4, 4, false},
		{false, false, 7, 5, true},
		{false, true, 7, 7, true},
		{false, true, 12, 8, true},
		{true, false, 2, 4, false},
		{true, false, 5, 5, false},
		{true, false, 9, 6, true},
		{true, true, 8, 8, true},
		{true, true, 14, 10, true},
	} {
		vis, scroll := captionLineBudget(tc.tablet, tc.expanded, tc.content)
		if vis != tc.wantVis || scroll != tc.wantScroll {
			t.Fatalf("captionLineBudget(tablet=%v exp=%v n=%d) = (%d,%v), want (%d,%v)",
				tc.tablet, tc.expanded, tc.content, vis, scroll, tc.wantVis, tc.wantScroll)
		}
	}

	// Overlay card width: min(680, 82%w).
	if w := captionCardMaxWidth(400); w != 328 {
		t.Fatalf("phone overlay card width=%v, want 328", w)
	}
	if w := captionCardMaxWidth(1000); w != 680 {
		t.Fatalf("iPad overlay card width=%v, want 680", w)
	}
}

func TestMobileCaptionTelemetryPrefDefaultAndRoundTrip(t *testing.T) {
	a := newApp(nil, nil)
	if !a.captionTelemetryEnabled() {
		t.Fatal("caption telemetry must default to enabled")
	}
	a.loadCaptionTelemetryPref(nil)
	if !a.captionTelemetryEnabled() {
		t.Fatal("nil pref must keep telemetry enabled")
	}
	off, _ := json.Marshal(captionTelemetryPref{Enabled: false})
	a.loadCaptionTelemetryPref(off)
	if a.captionTelemetryEnabled() {
		t.Fatal("expected telemetry disabled after loading false")
	}
	on, _ := json.Marshal(captionTelemetryPref{Enabled: true})
	a.loadCaptionTelemetryPref(on)
	if !a.captionTelemetryEnabled() {
		t.Fatal("expected telemetry enabled after loading true")
	}
}

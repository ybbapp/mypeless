package phonemic

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/ybbapp/mypeless/internal/domain"
)

func TestCaptionUpdateTelemetryWireCompatibility(t *testing.T) {
	// Legacy update omits telemetry key completely.
	legacy := CaptionUpdate{Type: "caption", Phase: "listening", PartialText: "hi"}
	rawLegacy, err := json.Marshal(legacy)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rawLegacy), "telemetry") {
		t.Fatalf("legacy CaptionUpdate must omit telemetry: %s", rawLegacy)
	}
	var decodedLegacy CaptionUpdate
	if err := json.Unmarshal([]byte(`{"type":"caption","phase":"listening","partialText":"hi"}`), &decodedLegacy); err != nil {
		t.Fatal(err)
	}
	if decodedLegacy.Telemetry != nil {
		t.Fatalf("expected nil telemetry for legacy payload, got %+v", decodedLegacy.Telemetry)
	}

	// Full telemetry round-trip (including future iOS local WhisperKit + ANE shape).
	update := CaptionUpdate{
		Type:  "caption",
		Phase: "success",
		Telemetry: &domain.CaptionTelemetry{
			STTEngine:       "WhisperKit",
			STTBackend:      "ANE",
			STTModel:        "large-v3-turbo",
			ComputeHost:     "local",
			AudioDurationMS: 4200,
			STTFirstMS:      120,
			STTLatencyMS:    320,
			STTRTF:          0.08,
			LLMTTFTMS:       380,
			LLMLatencyMS:    680,
			LLMTokensPerSec: 92,
			STTMemMB:        620,
			STTMemPeakMB:    710,
		},
	}
	raw, err := json.Marshal(update)
	if err != nil {
		t.Fatal(err)
	}
	var got CaptionUpdate
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if got.Telemetry == nil || *got.Telemetry != *update.Telemetry {
		t.Fatalf("round-trip mismatch:\ngot  %+v\nwant %+v", got.Telemetry, update.Telemetry)
	}
}

type fakeTelemetryComputeBackend struct {
	tel *domain.CaptionTelemetry
}

func (f fakeTelemetryComputeBackend) ComputeInfo() (domain.STTProvider, bool, bool) {
	return domain.STTSGLangOmni, true, true
}

func (f fakeTelemetryComputeBackend) RemoteCompute(context.Context, domain.ComputeRequest) (domain.ComputeResult, error) {
	return domain.ComputeResult{}, nil
}

func (f fakeTelemetryComputeBackend) CaptionTelemetrySnapshot() *domain.CaptionTelemetry {
	return f.tel
}

func TestLatestHUDIncludesCaptionTelemetry(t *testing.T) {
	tel := &domain.CaptionTelemetry{
		STTEngine:    "sglang-omni",
		STTBackend:   "MLX",
		STTModel:     "Qwen3-ASR-1.7B-4bit",
		ComputeHost:  "local",
		STTLatencyMS: 320,
		STTRTF:       0.11,
		STTMemMB:     1454,
	}
	hud := latestHUD(fakeTelemetryComputeBackend{tel: tel})
	if hud == nil || hud.Telemetry == nil {
		t.Fatalf("expected telemetry in compute HUD, got %+v", hud)
	}
	if *hud.Telemetry != *tel {
		t.Fatalf("HUD telemetry mismatch: got %+v want %+v", *hud.Telemetry, *tel)
	}
	// Mutating returned copy must not mutate source.
	hud.Telemetry.STTMemMB = 1
	if tel.STTMemMB != 1454 {
		t.Fatalf("expected cloned telemetry pointer")
	}

	if emptyHUD := latestHUD(fakeTelemetryComputeBackend{tel: &domain.CaptionTelemetry{}}); emptyHUD != nil {
		t.Fatalf("expected nil HUD for empty telemetry, got %+v", emptyHUD)
	}
}

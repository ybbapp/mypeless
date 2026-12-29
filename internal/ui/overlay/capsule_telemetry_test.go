package overlay

import (
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/buildinfo"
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

	// 2. Success state shows clean latency (no RTF multiplier) and LLM latency.
	mlx.STTLatencyMS = 320
	succSegs := formatTelemetrySegments(domain.CapsuleSuccess, mlx)
	if len(succSegs) != 4 || succSegs[1].text != "320ms" || succSegs[3].text != "✦ 680ms" {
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

func TestCapsuleDebugReleaseMode(t *testing.T) {
	origMode, origTime, origVer := buildinfo.BuildMode, buildinfo.BuildTime, buildinfo.Version
	t.Cleanup(func() {
		buildinfo.BuildMode, buildinfo.BuildTime, buildinfo.Version = origMode, origTime, origVer
	})

	settings := domain.DefaultSettings()
	settings.Language = domain.LanguageChinese
	settings.Theme = domain.ThemeDark
	settings.LLM = domain.LLMConfig{Provider: string(domain.LLMCodex)}
	tel := &domain.CaptionTelemetry{
		STTEngine:    "sglang-omni",
		STTBackend:   "MLX",
		STTModel:     "Qwen3-ASR-1.7B-4bit",
		STTLatencyMS: 142,
		STTMemMB:     1454,
	}
	cs := domain.CapsuleState{
		Phase:       domain.CapsuleListening,
		PartialText: "测试字幕模式切换",
		Telemetry:   tel,
	}
	noTelCS := cs
	noTelCS.Telemetry = nil
	_, hNoTel := desiredCapsuleSize(noTelCS)

	// Debug mode shows version + build time on the telemetry bar.
	buildinfo.BuildMode = "debug"
	buildinfo.Version = "0.3.104"
	buildinfo.BuildTime = "261227-1743"
	if !capsuleShowsTelemetryBar(cs) {
		t.Fatal("debug mode must show telemetry bar")
	}
	_, hDebug := desiredCapsuleSize(cs)
	if hDebug != hNoTel+capsuleTelemetryBarH {
		t.Fatalf("debug height=%d, want %d", hDebug, hNoTel+capsuleTelemetryBarH)
	}
	ctrl := newFakeController(domain.AppSnapshot{Settings: settings, Capsule: cs})
	debugTester := ui.NewTesterWith(NewCapsuleView(ctrl, &i18n.Translator{}), capsuleWindowWidth, float32(hDebug), ui.TesterOptions{Dark: true})
	waitUntil(t, debugTester, time.Second, func() bool {
		return debugTester.HasText("Qwen3-ASR 1.7B (MLX)") && debugTester.HasText("0.3.104") && debugTester.HasText("261227-1743")
	})

	// Release mode omits telemetry bar entirely (zero height) and hides Codex metrics.
	buildinfo.BuildMode = "release"
	if capsuleShowsTelemetryBar(cs) {
		t.Fatal("release mode must hide telemetry bar")
	}
	_, hRelease := desiredCapsuleSize(cs)
	if hRelease != hNoTel {
		t.Fatalf("release height=%d, want %d (zero telemetry height)", hRelease, hNoTel)
	}
	releaseTester := ui.NewTesterWith(NewCapsuleView(ctrl, &i18n.Translator{}), capsuleWindowWidth, float32(hRelease), ui.TesterOptions{Dark: true})
	releaseTester.Frame()
	if releaseTester.HasText("261227-1743") || releaseTester.HasText("1.42 GB") || releaseTester.HasText("142ms") {
		t.Fatalf("release capsule leaked telemetry: %v", releaseTester.Texts())
	}

	// Codex HUD keeps model name & reset capability, hides turns/tokens/cache%.
	snap := domain.AppSnapshot{
		Settings: settings,
		Capsule: domain.CapsuleState{
			Canvas: &domain.SubtitleCanvas{
				AgentStatus: domain.AgentCanvasStatus{
					Driver:        "codex",
					Model:         "happeny/gpt-6-luna",
					TurnCount:     3,
					ContextTokens: 1400,
					CacheHitPct:   96,
				},
			},
		},
	}
	hud := formatCodexHUD(&i18n.Translator{}, domain.LanguageChinese, snap, 285)
	if !hud.Active || !hud.CanReset || hud.Model != "GPT-6 Luna" || hud.Full != "GPT-6 Luna" {
		t.Fatalf("release codex HUD = %+v, want model-only with CanReset=true", hud)
	}
	if hud.hasMetrics() {
		t.Fatalf("release codex HUD must hide turns/tokens/cache%%: %+v", hud)
	}
}

func TestCapsuleMicDeviceNameAndSanitizedHashModel(t *testing.T) {
	origMode, origTime, origVer := buildinfo.BuildMode, buildinfo.BuildTime, buildinfo.Version
	t.Cleanup(func() {
		buildinfo.BuildMode, buildinfo.BuildTime, buildinfo.Version = origMode, origTime, origVer
	})
	buildinfo.BuildMode = "debug"
	buildinfo.Version = "0.3.104"
	buildinfo.BuildTime = "261228-2025"

	settings := domain.DefaultSettings()
	settings.Language = domain.LanguageChinese
	settings.Theme = domain.ThemeDark

	tel := &domain.CaptionTelemetry{
		STTEngine:    "sglang-omni",
		STTBackend:   "MLX",
		STTModel:     "voxt-qwen3_asr-00fe8e3ae95c",
		STTLatencyMS: 1880,
		STTRTF:       0.11,
		STTMemMB:     56,
		LLMLatencyMS: 3502,
		MicDevice:    "iPhone SE (3rd generation)",
	}
	segs := formatTelemetrySegments(domain.CapsuleSuccess, tel)
	if len(segs) < 5 {
		t.Fatalf("expected segments with cleaned model and mic device, got %+v", segs)
	}
	if segs[0].text != "Qwen3-ASR" {
		t.Fatalf("model segment = %q, want Qwen3-ASR", segs[0].text)
	}
	if segs[4].text != "iPhone SE" {
		t.Fatalf("mic segment = %q, want iPhone SE", segs[4].text)
	}
	if detail := formatTelemetryDetailLine(tel); !strings.Contains(detail, "Mic iPhone SE") {
		t.Fatalf("detail %q missing Mic iPhone SE", detail)
	}

	// Top route pill shows concrete phone device name instead of generic "局域网".
	ctrl := newFakeController(domain.AppSnapshot{
		Settings: settings,
		Capsule: domain.CapsuleState{
			Phase:         domain.CapsuleListening,
			Mode:          domain.HotkeyPTT,
			Duration:      4 * time.Second,
			PartialText:   "测试具体设备名展示",
			AudioSource:   "lan",
			MicDeviceName: "iPhone SE (3rd generation)",
			STTRoute:      "local",
			Telemetry:     tel,
		},
	})
	tester := ui.NewTesterWith(NewCapsuleView(ctrl, &i18n.Translator{}), capsuleWindowWidth, capsuleWindowHeight, ui.TesterOptions{Dark: true})
	waitUntil(t, tester, time.Second, func() bool {
		return tester.HasText("iPhone SE · 本地识别") && tester.HasText("Qwen3-ASR (MLX)")
	})
	if tester.HasText("voxt-qwen3_asr-00fe8e3ae95c") || tester.HasText("局域网 · 本地识别") {
		t.Fatalf("capsule leaked raw hash model or generic LAN tag: %v", tester.Texts())
	}

	// Local Mac mic shows concrete local mic name.
	ctrl.Publish(func(s *domain.AppSnapshot) {
		s.Capsule.AudioSource = "local"
		s.Capsule.MicDeviceName = "MacBook Pro 麦克风"
		s.Capsule.Telemetry = &domain.CaptionTelemetry{
			STTEngine:    "sglang-omni",
			STTBackend:   "MLX",
			STTModel:     "voxt-qwen3_asr-00fe8e3ae95c",
			STTLatencyMS: 180,
			MicDevice:    "MacBook Pro 麦克风",
		}
	})
	waitUntil(t, tester, time.Second, func() bool {
		return tester.HasText("MacBook Pro 麦克风 · 本地识别")
	})

	// Very long device name truncates gracefully while preserving route suffix.
	ctrl.Publish(func(s *domain.AppSnapshot) {
		s.Capsule.AudioSource = "lan"
		s.Capsule.MicDeviceName = "Super Long Conference Room USB Condenser Microphone"
	})
	waitUntil(t, tester, time.Second, func() bool {
		for _, txt := range tester.Texts() {
			if strings.Contains(txt, "… · 本地识别") {
				return true
			}
		}
		return false
	})

	// Success phase shows cleaned model and mic device in debug bottom bar.
	ctrl.Publish(func(s *domain.AppSnapshot) {
		s.Capsule.Phase = domain.CapsuleSuccess
		s.Capsule.MicDeviceName = "鱼@iPhone"
		s.Capsule.Telemetry = &domain.CaptionTelemetry{
			STTEngine:    "sglang-omni",
			STTBackend:   "MLX",
			STTModel:     "voxt-qwen3_asr-00fe8e3ae95c",
			STTLatencyMS: 1880,
			STTRTF:       0.11,
			STTMemMB:     56,
			LLMLatencyMS: 3502,
			MicDevice:    "鱼@iPhone",
		}
	})
	waitUntil(t, tester, time.Second, func() bool {
		return tester.HasText("Qwen3-ASR") && tester.HasText("1880ms") && tester.HasText("鱼@iPhone")
	})
	if tester.HasText("1880ms (0.11×)") {
		t.Fatalf("debug bottom bar leaked RTF multiplier: %v", tester.Texts())
	}

	// Release mode hides debug bottom bar completely.
	buildinfo.BuildMode = "release"
	relTester := ui.NewTesterWith(NewCapsuleView(ctrl, &i18n.Translator{}), capsuleWindowWidth, capsuleWindowHeight, ui.TesterOptions{Dark: true})
	relTester.Frame()
	if relTester.HasText("261228-2025") || relTester.HasText("1880ms") || relTester.HasText("1880ms (0.11×)") || relTester.HasText("voxt-qwen3_asr-00fe8e3ae95c") {
		t.Fatalf("release mode leaked debug telemetry: %v", relTester.Texts())
	}
}

func TestCapsuleReleaseDevModeTelemetryAndCodexHUD(t *testing.T) {
	origMode, origTime, origVer := buildinfo.BuildMode, buildinfo.BuildTime, buildinfo.Version
	t.Cleanup(func() {
		buildinfo.BuildMode, buildinfo.BuildTime, buildinfo.Version = origMode, origTime, origVer
	})
	buildinfo.BuildMode = "release"
	buildinfo.Version = "0.3.202"
	buildinfo.BuildTime = "261229-1200"

	settings := domain.DefaultSettings()
	settings.Language = domain.LanguageChinese
	settings.Theme = domain.ThemeDark
	settings.LLM = domain.LLMConfig{Provider: string(domain.LLMCodex)}
	tel := &domain.CaptionTelemetry{
		STTEngine:    "sglang-omni",
		STTBackend:   "MLX",
		STTModel:     "Qwen3-ASR-1.7B-4bit",
		STTLatencyMS: 142,
		STTMemMB:     1454,
	}
	cs := domain.CapsuleState{
		Phase:       domain.CapsuleListening,
		PartialText: "测试正式版开发者遥测",
		Telemetry:   tel,
		Canvas: &domain.SubtitleCanvas{
			AgentStatus: domain.AgentCanvasStatus{
				Driver:        "codex",
				Model:         "happeny/gpt-6-luna",
				TurnCount:     3,
				ContextTokens: 1400,
				CacheHitPct:   96,
			},
		},
	}
	noTelCS := cs
	noTelCS.Telemetry = nil
	_, hNoTel := desiredCapsuleSize(noTelCS)

	// 1. Release + DevMode=false -> hidden, zero extra height, Codex metrics hidden.
	offSnap := domain.AppSnapshot{Settings: settings, Capsule: cs}
	if capsuleShowsTelemetryBarForSettings(offSnap.Settings, cs) {
		t.Fatal("release with DevMode=false must hide telemetry bar")
	}
	if _, h := desiredCapsuleSizeForSnapshot(offSnap); h != hNoTel {
		t.Fatalf("release DevMode=false height=%d, want %d", h, hNoTel)
	}
	if hud := formatCodexHUD(&i18n.Translator{}, domain.LanguageChinese, offSnap, 285); hud.hasMetrics() {
		t.Fatalf("release DevMode=false must hide Codex metrics: %+v", hud)
	}

	ctrl := newFakeController(offSnap)
	tester := ui.NewTesterWith(NewCapsuleView(ctrl, &i18n.Translator{}), capsuleWindowWidth, float32(hNoTel+capsuleTelemetryBarH), ui.TesterOptions{Dark: true})
	tester.Frame()
	if tester.HasText("1.42 GB") || tester.HasText("142ms") {
		t.Fatalf("release DevMode=false leaked telemetry: %v", tester.Texts())
	}

	// 2. Release + DevMode=true -> visible reactively, adds bar height, Codex metrics shown.
	devSettings := settings
	devSettings.DevMode = true
	devSnap := domain.AppSnapshot{Settings: devSettings, Capsule: cs}
	if !capsuleShowsTelemetryBarForSettings(devSnap.Settings, cs) {
		t.Fatal("release with DevMode=true must allow telemetry bar")
	}
	if _, h := desiredCapsuleSizeForSnapshot(devSnap); h != hNoTel+capsuleTelemetryBarH {
		t.Fatalf("release DevMode=true height=%d, want %d", h, hNoTel+capsuleTelemetryBarH)
	}
	if hud := formatCodexHUD(&i18n.Translator{}, domain.LanguageChinese, devSnap, 285); !hud.hasMetrics() || hud.Turns == "" || hud.Tokens == "" || hud.CachePct == "" {
		t.Fatalf("release DevMode=true must show Codex metrics: %+v", hud)
	}
	ctrl.Publish(func(s *domain.AppSnapshot) {
		s.Settings.DevMode = true
	})
	waitUntil(t, tester, time.Second, func() bool {
		return tester.HasText("Qwen3-ASR 1.7B (MLX)") && tester.HasText("142ms") && tester.HasText("1.42 GB")
	})

	// 3. Release + DevMode=true + HideCaptionTelemetry=true -> user toggle still hides telemetry bar!
	hiddenSettings := devSettings
	hiddenSettings.HideCaptionTelemetry = true
	hiddenSnap := domain.AppSnapshot{Settings: hiddenSettings, Capsule: cs}
	if _, h := desiredCapsuleSizeForSnapshot(hiddenSnap); h != hNoTel {
		t.Fatalf("release DevMode=true HideCaptionTelemetry=true height=%d, want %d", h, hNoTel)
	}
	ctrl.Publish(func(s *domain.AppSnapshot) {
		s.Settings.HideCaptionTelemetry = true
	})
	waitUntil(t, tester, time.Second, func() bool {
		return !tester.HasText("1.42 GB")
	})
}

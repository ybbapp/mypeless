package ui

import (
	"context"
	"errors"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	mygoui "github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/codexrpc"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
)

const u100ShotDir = "/tmp/mypeless-u100-shots"

func saveUITestPNG(t *testing.T, view *mygoui.Tester, dir, name string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", dir, err)
	}
	path := filepath.Join(dir, name)
	f, err := os.Create(path)
	if err != nil {
		t.Fatalf("create %s: %v", path, err)
	}
	if err := png.Encode(f, view.Image()); err != nil {
		_ = f.Close()
		t.Fatalf("encode %s: %v", path, err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("close %s: %v", path, err)
	}
}

func countRectPixelDiffs(a, b *image.RGBA, r mygoui.Rect) int {
	if a == nil || b == nil {
		return 0
	}
	ba := a.Bounds()
	minX := max(ba.Min.X, int(r.X))
	minY := max(ba.Min.Y, int(r.Y))
	maxX := min(ba.Max.X, int(r.X+r.W))
	maxY := min(ba.Max.Y, int(r.Y+r.H))
	diffs := 0
	for y := minY; y < maxY; y++ {
		for x := minX; x < maxX; x++ {
			if a.RGBAAt(x, y) != b.RGBAAt(x, y) {
				diffs++
			}
		}
	}
	return diffs
}

func cloneRGBA(src *image.RGBA) *image.RGBA {
	dst := image.NewRGBA(src.Bounds())
	copy(dst.Pix, src.Pix)
	return dst
}

func TestOutputPaceFrameChoreography(t *testing.T) {
	// Fast mode ("After speaking"): 3 pause dots light sequentially -> sweep -> one-shot clean reveal.
	f0 := outputPaceFrameAt(false, 0.10, 12)
	if f0.Stage != outputPaceStageFastListening || f0.LitDots != 0 || f0.FinalOpacity != 0 {
		t.Fatalf("unexpected fast start frame: %+v", f0)
	}
	f1 := outputPaceFrameAt(false, 0.22, 12)
	if f1.LitDots != 1 {
		t.Fatalf("expected 1 lit dot at p=0.22, got %+v", f1)
	}
	f2 := outputPaceFrameAt(false, 0.38, 12)
	if f2.LitDots != 2 {
		t.Fatalf("expected 2 lit dots at p=0.38, got %+v", f2)
	}
	f3 := outputPaceFrameAt(false, 0.49, 12)
	if f3.LitDots != 3 || f3.Stage != outputPaceStageFastListening {
		t.Fatalf("expected 3 lit dots at p=0.49, got %+v", f3)
	}
	fSweep := outputPaceFrameAt(false, 0.62, 12)
	if fSweep.Stage != outputPaceStageFastReveal || fSweep.SweepProgress <= 0 || fSweep.SweepProgress >= 1 {
		t.Fatalf("expected active sweep at p=0.62, got %+v", fSweep)
	}
	fReveal := outputPaceFrameAt(false, 0.76, 12)
	if fReveal.Stage != outputPaceStageFastReveal || fReveal.FinalOpacity < 0.99 {
		t.Fatalf("expected full final reveal at p=0.76, got %+v", fReveal)
	}

	// Live mode ("Live as you speak"): progressive draft streaming -> shimmer sweep -> polished final text.
	l0 := outputPaceFrameAt(true, 0.12, 16)
	l1 := outputPaceFrameAt(true, 0.42, 16)
	if l0.Stage != outputPaceStageLiveStreaming || l1.Stage != outputPaceStageLiveStreaming {
		t.Fatalf("expected live streaming stages, got %+v / %+v", l0, l1)
	}
	if l0.DraftRunes <= 0 || l1.DraftRunes <= l0.DraftRunes || l1.ShowPolished {
		t.Fatalf("expected monotonic draft rune streaming, got %+v -> %+v", l0, l1)
	}
	lPolish := outputPaceFrameAt(true, 0.62, 16)
	if lPolish.Stage != outputPaceStageLivePolishing || !lPolish.ShowPolished || lPolish.SweepProgress <= 0 {
		t.Fatalf("expected live polishing sweep at p=0.62, got %+v", lPolish)
	}
	lSettled := outputPaceFrameAt(true, 0.76, 16)
	if !lSettled.ShowPolished || lSettled.FinalOpacity < 0.99 {
		t.Fatalf("expected settled polished text at p=0.76, got %+v", lSettled)
	}
}

func TestSettingsAIUnifyStatesAndScreenshots(t *testing.T) {
	sampleCatalog := codexrpc.ModelCatalog{
		Models: []codexrpc.ModelOption{
			{ID: "gpt-6-luna", DisplayName: "GPT-6 Luna", SupportedEfforts: []string{"none", "low", "medium"}, DefaultReasoningEffort: "low"},
			{ID: "gpt-5.4-mini", DisplayName: "GPT-5.4 Mini", SupportedEfforts: []string{"low", "medium", "high"}, DefaultReasoningEffort: "medium"},
			{ID: "my-proxy/custom-default", DisplayName: "my-proxy/custom-default", IsDefault: true, SupportedEfforts: []string{"low", "medium"}, DefaultReasoningEffort: "medium"},
		},
		SelectedModel:       "gpt-6-luna",
		SelectedDisplayName: "GPT-6 Luna",
		SelectedEffort:      "none",
		AutoSelected:        true,
	}

	jargonForbidden := []string{
		"实时字幕校准",
		"停顿自动分段识别",
		"PauseChunkASR",
		"DisablePauseChunkASR",
		"VAD",
		"SSE",
		"Live Canvas",
		"停顿后整理口语，标出专有名词与改对的词。",
	}

	// 0. Off state: pure dictation hint only, no AI service or output pace controls.
	{
		ctrl := newFakeController(true)
		ctrl.snap.Settings.Language = domain.LanguageChinese
		ctrl.snap.Settings.Theme = domain.ThemeLight
		ctrl.snap.Settings.AutoPolish = false
		opts := newTestOptions(ctrl, PagePolish, nil)
		opts.CodexAvailable = func() bool { return true }
		opts.CodexCatalog = func(context.Context) (codexrpc.ModelCatalog, error) { return sampleCatalog, nil }
		view := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 1040, 820)
		waitFor(t, view, "off state hint", func() bool {
			return view.HasText("纯听写模式，说完直接上屏。")
		})
		for _, hidden := range append([]string{"AI 服务", "出稿方式", "说完快出", "边说边写", "高级设置", "LLM 模型", "Save LLM Key"}, jargonForbidden...) {
			if view.HasText(hidden) {
				t.Fatalf("off state should hide %q, got %v", hidden, view.Texts())
			}
		}
		assertNoReactiveBugs(t, view)
	}

	// 1. Light · Codex ready main card: unified Output Pace selector (defaults to "说完快出") + animated preview.
	{
		baseGoroutines := runtime.NumGoroutine()
		ctrl := newFakeController(true)
		ctrl.snap.Settings.Language = domain.LanguageChinese
		ctrl.snap.Settings.Theme = domain.ThemeLight
		ctrl.snap.Settings.AutoPolish = true
		ctrl.snap.Settings.LiveStreaming = false
		ctrl.snap.Settings.LiveCanvas = true             // legacy flag should be cleared on toggle
		ctrl.snap.Settings.CodexDisableLiveCanvas = true // legacy flag should be cleared on toggle
		ctrl.snap.Settings.LLM = domain.LLMConfig{Provider: string(domain.LLMCodex)}
		opts := newTestOptions(ctrl, PagePolish, nil)
		opts.CodexAvailable = func() bool { return true }
		opts.CodexCatalog = func(context.Context) (codexrpc.ModelCatalog, error) { return sampleCatalog, nil }
		view := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 1040, 1280)
		waitFor(t, view, "codex ready with unified output pace", func() bool {
			return view.HasText("AI 服务") &&
				view.HasText("Codex（本机 · 免配密钥）") &&
				view.HasText("已自动选用 GPT-6 Luna · 跨应用持续复用上下文") &&
				view.HasText("出稿方式") &&
				view.HasText("说完快出") &&
				view.HasText("边说边写") &&
				view.HasText("说完一次出稿，更快更准") &&
				view.HasText("高级设置 ▸")
		})
		for _, forbidden := range append([]string{"校准引擎", "当前润色服务", "Space", "获取可用模型", "保存密钥", "LLM 模型", "LLM API Key", "自动快速通道"}, jargonForbidden...) {
			if view.HasText(forbidden) {
				t.Fatalf("codex main card should not show %q, got %v", forbidden, view.Texts())
			}
		}

		previewRect, ok := view.Find("出稿方式动效演示")
		if !ok {
			t.Fatal("expected animated output pace preview box to be mounted")
		}
		if previewRect.H < 76 || previewRect.H > 92 {
			t.Fatalf("preview height %.1f outside 76..92px target", previewRect.H)
		}

		// Advance to Fast Mode Keyframe 1 (recording with 2 lit background dots, t ≈ 1.8s).
		view.Advance(1800 * time.Millisecond)
		imgFastK1 := cloneRGBA(view.Image())
		saveUITestPNG(t, view, u100ShotDir, "01-settings-fast-light-k1-listening.png")

		// Advance to Fast Mode Keyframe 2 (clean one-shot final reveal, t ≈ 3.6s).
		view.Advance(1800 * time.Millisecond)
		imgFastK2 := cloneRGBA(view.Image())
		saveUITestPNG(t, view, u100ShotDir, "02-settings-fast-light-k2-reveal.png")
		if diff := countRectPixelDiffs(imgFastK1, imgFastK2, previewRect); diff < 120 {
			t.Fatalf("expected fast-mode preview animation to visibly advance between keyframes, got %d diff px", diff)
		}

		// Switch to "边说边写" -> updates subtitle, sets LiveStreaming=true, clears legacy fields, restarts preview.
		syncClick(t, view, "边说边写")
		waitFor(t, view, "switched to live streaming mode", func() bool {
			return view.HasText("说话时实时出字并动态修订")
		})
		view.Advance(1400 * time.Millisecond)
		imgLiveK1 := cloneRGBA(view.Image())
		saveUITestPNG(t, view, u100ShotDir, "03-settings-live-light-k1-streaming.png")

		view.Advance(2000 * time.Millisecond)
		imgLiveK2 := cloneRGBA(view.Image())
		saveUITestPNG(t, view, u100ShotDir, "04-settings-live-light-k2-polished.png")
		if diff := countRectPixelDiffs(imgLiveK1, imgLiveK2, previewRect); diff < 80 {
			t.Fatalf("expected live-mode preview animation to visibly advance between keyframes, got %d diff px", diff)
		}

		// Save and verify LiveStreaming=true persisted with clean legacy flags.
		syncClick(t, view, "保存设置")
		waitFor(t, view, "saved LiveStreaming=true", func() bool {
			s := ctrl.Snapshot().Settings
			return s.LiveStreaming && !s.LiveCanvas && !s.CodexDisableLiveCanvas
		})

		// Switch back to "说完快出" -> saves LiveStreaming=false and keeps legacy fields zeroed.
		syncClick(t, view, "说完快出")
		waitFor(t, view, "switched back to fast mode", func() bool {
			return view.HasText("说完一次出稿，更快更准")
		})
		syncClick(t, view, "保存设置")
		waitFor(t, view, "saved LiveStreaming=false", func() bool {
			s := ctrl.Snapshot().Settings
			return !s.LiveStreaming && !s.LiveCanvas && !s.CodexDisableLiveCanvas
		})

		// Verify Test Connection shows lightweight "已连接" feedback.
		if err := view.Click("Test LLM Connection"); err != nil {
			t.Fatalf("click Test LLM Connection: %v", err)
		}
		waitFor(t, view, "codex connected badge", func() bool {
			return view.HasText("已连接")
		})

		// Leaving settings page stops the preview timeline cleanly with zero leaked animation/goroutines.
		syncClick(t, view, "首页")
		waitFor(t, view, "navigated away to home", func() bool {
			return !view.HasText("出稿方式")
		})
		view.Advance(200 * time.Millisecond)
		if view.Animating() {
			t.Fatal("expected preview animation timeline to stop after leaving Settings page")
		}
		if got := runtime.NumGoroutine(); got > baseGoroutines+6 {
			t.Fatalf("unexpected goroutine growth after leaving preview page: before=%d after=%d", baseGoroutines, got)
		}
		assertNoReactiveBugs(t, view)
	}

	// 2. Dark · Codex Tab 0 preview keyframes + Advanced Settings expanded (NO Live Calibration switch in Advanced).
	{
		ctrl := newFakeController(true)
		ctrl.snap.Settings.Language = domain.LanguageChinese
		ctrl.snap.Settings.Theme = domain.ThemeDark
		ctrl.snap.Settings.AutoPolish = true
		ctrl.snap.Settings.LiveStreaming = false
		ctrl.snap.Settings.DisablePolishFastPath = false
		ctrl.snap.Settings.LLM = domain.LLMConfig{Provider: string(domain.LLMCodex)}
		opts := newTestOptions(ctrl, PagePolish, nil)
		opts.CodexAvailable = func() bool { return true }
		opts.CodexCatalog = func(context.Context) (codexrpc.ModelCatalog, error) { return sampleCatalog, nil }
		view := mygoui.NewTesterWith(NewMainView(ctrl, &i18n.Translator{}, opts), 1040, 1280, mygoui.TesterOptions{Dark: true})
		waitFor(t, view, "codex dark catalog ready", func() bool {
			return view.HasText("已自动选用 GPT-6 Luna · 跨应用持续复用上下文") &&
				view.HasText("出稿方式") &&
				view.HasText("高级设置 ▸")
		})

		// Capture dark-theme preview keyframes for both modes.
		view.Advance(1800 * time.Millisecond)
		saveUITestPNG(t, view, u100ShotDir, "05-settings-fast-dark-k1-listening.png")
		view.Advance(1800 * time.Millisecond)
		saveUITestPNG(t, view, u100ShotDir, "06-settings-fast-dark-k2-reveal.png")

		syncClick(t, view, "边说边写")
		waitFor(t, view, "dark live mode selected", func() bool {
			return view.HasText("说话时实时出字并动态修订")
		})
		view.Advance(1400 * time.Millisecond)
		saveUITestPNG(t, view, u100ShotDir, "07-settings-live-dark-k1-streaming.png")
		view.Advance(2000 * time.Millisecond)
		saveUITestPNG(t, view, u100ShotDir, "08-settings-live-dark-k2-polished.png")

		// Expand Advanced Settings -> must NOT duplicate Live Calibration or expose PauseChunkASR.
		syncClick(t, view, "高级设置")
		waitFor(t, view, "codex advanced expanded", func() bool {
			return view.HasText("高级设置 ▾") &&
				view.HasText("模型") &&
				view.HasText("自动推荐（GPT-6 Luna）") &&
				view.HasText("思考强度") &&
				view.HasText("自动推荐（不思考）") &&
				view.HasText("上下文策略") &&
				view.HasText("持续复用（跨应用保留，空闲 10 分钟或快满自动新开）") &&
				view.HasText("自动快速通道") &&
				view.HasText("短文本跳过字数") &&
				!view.HasText("根据当前应用调整写作风格") &&
				!view.HasText("翻译目标语言")
		})
		for _, forbidden := range append([]string{"16 轮", "8000", "8,000", "8k"}, jargonForbidden...) {
			if view.HasText(forbidden) {
				t.Fatalf("advanced settings must not expose %q", forbidden)
			}
		}

		// Switching context policy & explicit model updates main card summary and persists cleanly.
		syncClick(t, view, "上下文策略")
		syncClick(t, view, "每次重置（每次听写独立，不保留前文）")
		waitFor(t, view, "codex summary reflects per_dictation policy", func() bool {
			return view.HasText("已自动选用 GPT-6 Luna · 每次听写独立会话")
		})
		syncClick(t, view, "模型")
		syncClick(t, view, "GPT-5.4 Mini")
		waitFor(t, view, "codex explicit model summary", func() bool {
			return view.HasText("已选用 GPT-5.4 Mini · 每次听写独立会话")
		})
		syncClick(t, view, "保存设置")
		waitFor(t, view, "saved codex overrides", func() bool {
			s := ctrl.Snapshot().Settings
			return s.LLM.Model == "gpt-5.4-mini" && s.LiveStreaming && !s.CodexDisableLiveCanvas && s.CodexContextPolicy == domain.CodexContextPerDictation
		})
		assertNoReactiveBugs(t, view)
	}

	// 3. Light · Third-party (OpenAI) presents the exact same unified Output Pace entry as Codex.
	{
		ctrl := newFakeController(true)
		ctrl.snap.Settings.Language = domain.LanguageChinese
		ctrl.snap.Settings.Theme = domain.ThemeLight
		ctrl.snap.Settings.AutoPolish = true
		ctrl.snap.Settings.LiveStreaming = true
		ctrl.snap.Settings.Providers = []domain.ProviderProfile{
			{
				ID: "openai", PluginID: "openai", Name: "OpenAI",
				Protocol: domain.ProtocolOpenAICompatible, BaseURL: "https://api.openai.com/v1",
				CredentialKey: "provider.openai.api_key", Capabilities: []string{"llm", "stt"},
				Enabled: true, RequiresAPIKey: true, DefaultLLMModel: "gpt-4o-mini",
			},
		}
		ctrl.snap.Settings.LLM = domain.LLMConfig{
			ProviderID:    "openai",
			Provider:      "openai",
			BaseURL:       "https://api.openai.com/v1",
			Model:         "gpt-4o-mini",
			CredentialKey: "provider.openai.api_key",
		}
		ctrl.secrets["provider.openai.api_key"] = []byte("sk-saved-secret")
		opts := newTestOptions(ctrl, PagePolish, nil)
		opts.CodexAvailable = func() bool { return true }
		opts.CodexCatalog = func(context.Context) (codexrpc.ModelCatalog, error) { return sampleCatalog, nil }
		view := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 1040, 1280)
		waitFor(t, view, "third-party selector has unified output pace entry", func() bool {
			return view.HasText("OpenAI") &&
				view.HasText("获取可用模型") &&
				view.HasText("编辑该供应商 ›") &&
				view.HasText("出稿方式") &&
				view.HasText("说完快出") &&
				view.HasText("边说边写") &&
				view.HasText("说话时实时出字并动态修订")
		})
		for _, forbidden := range append([]string{"校准引擎", "当前润色服务", "接口地址（Base URL）", "自动快速通道", "保存密钥"}, jargonForbidden...) {
			if view.HasText(forbidden) {
				t.Fatalf("openai state should not show %q, got %v", forbidden, view.Texts())
			}
		}
		// Toggling third-party to "说完快出" updates LiveStreaming=false identically to Codex.
		syncClick(t, view, "说完快出")
		waitFor(t, view, "openai switched to fast mode", func() bool {
			return view.HasText("说完一次出稿，更快更准")
		})
		syncClick(t, view, "保存设置")
		waitFor(t, view, "openai saved LiveStreaming=false", func() bool {
			s := ctrl.Snapshot().Settings
			return !s.LiveStreaming && !s.LiveCanvas && !s.CodexDisableLiveCanvas
		})
		assertNoReactiveBugs(t, view)
	}

	// 4. Dark · Codex missing warning + switch service action.
	{
		ctrl := newFakeController(true)
		ctrl.snap.Settings.Language = domain.LanguageChinese
		ctrl.snap.Settings.Theme = domain.ThemeDark
		ctrl.snap.Settings.AutoPolish = true
		ctrl.snap.Settings.LiveStreaming = false
		ctrl.snap.Settings.Providers = []domain.ProviderProfile{
			{
				ID: "openai", PluginID: "openai", Name: "OpenAI",
				Protocol: domain.ProtocolOpenAICompatible, BaseURL: "https://api.openai.com/v1",
				CredentialKey: "provider.openai.api_key", Capabilities: []string{"llm"},
				Enabled: true, RequiresAPIKey: true, DefaultLLMModel: "gpt-4o-mini",
			},
		}
		ctrl.snap.Settings.LLM = domain.LLMConfig{Provider: string(domain.LLMCodex)}
		ctrl.secrets["provider.openai.api_key"] = []byte("sk-keep-me")
		opts := newTestOptions(ctrl, PagePolish, nil)
		opts.CodexAvailable = func() bool { return false }
		view := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 1040, 1280)
		waitFor(t, view, "codex missing warning", func() bool {
			return view.HasText("Codex（本机 · 未安装）") &&
				view.HasText("未检测到可用的本机 Codex。请先安装并登录，或改用其他服务。") &&
				view.HasText("切换其他服务")
		})
		syncClick(t, view, "切换其他服务")
		waitFor(t, view, "switched to openai", func() bool {
			return view.HasText("OpenAI") && view.HasText("获取可用模型") && view.HasText("编辑该供应商 ›")
		})
		ok, err := ctrl.HasCredential(context.Background(), "provider.openai.api_key")
		if err != nil || !ok {
			t.Fatalf("expected Keychain secret preserved after switching, ok=%v err=%v", ok, err)
		}
		assertNoReactiveBugs(t, view)
	}
}

func TestSettingsCodexSwitchPreservesKeyAndHomeSummary(t *testing.T) {
	ctrl := newFakeController(true)
	ctrl.snap.Settings.Language = domain.LanguageChinese
	ctrl.snap.Settings.AutoPolish = true
	ctrl.snap.Settings.Providers = []domain.ProviderProfile{
		{
			ID: "openai", PluginID: "openai", Name: "OpenAI",
			Protocol: domain.ProtocolOpenAICompatible, BaseURL: "https://api.openai.com/v1",
			CredentialKey: "provider.openai.api_key", Capabilities: []string{"llm"},
			Enabled: true, RequiresAPIKey: true, DefaultLLMModel: "gpt-4.1-mini",
		},
	}
	ctrl.snap.Settings.LLM = domain.LLMConfig{
		ProviderID:    "openai",
		Provider:      "openai",
		BaseURL:       "https://api.openai.com/v1",
		Model:         "gpt-4.1-mini",
		CredentialKey: "provider.openai.api_key",
	}
	ctrl.secrets["provider.openai.api_key"] = []byte("sk-original")
	opts := newTestOptions(ctrl, PagePolish, nil)
	opts.CodexAvailable = func() bool { return true }
	view := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 1040, 1280)
	waitFor(t, view, "openai ready", func() bool { return view.HasText("OpenAI") && view.HasText("编辑该供应商 ›") })

	syncClick(t, view, "AI 服务")
	syncClick(t, view, "Codex（本机 · 免配密钥）")
	waitFor(t, view, "switched to codex", func() bool {
		return view.HasText("自动选用本机最佳模型 · 跨应用持续复用上下文") && !view.HasText("保存密钥")
	})

	ok, _ := ctrl.HasCredential(context.Background(), "provider.openai.api_key")
	if !ok {
		t.Fatal("expected provider.openai.api_key to remain in Keychain when switching to Codex")
	}

	syncClick(t, view, "AI 服务")
	syncClick(t, view, "OpenAI")
	waitFor(t, view, "restored openai", func() bool {
		return view.HasText("OpenAI") && view.HasText("编辑该供应商 ›")
	})
	syncClick(t, view, "保存设置")
	waitFor(t, view, "saved restored openai config", func() bool {
		got := ctrl.Snapshot().Settings.LLM
		return got.Provider == "openai" && got.Model == "gpt-4.1-mini" && got.BaseURL == "https://api.openai.com/v1"
	})
	assertNoReactiveBugs(t, view)

	for _, tc := range []struct {
		lang domain.Language
		want string
	}{
		{domain.LanguageChinese, "Codex（本机）"},
		{domain.LanguageEnglish, "Codex (Local)"},
	} {
		hCtrl := newFakeController(true)
		hCtrl.snap.Settings.Language = tc.lang
		hCtrl.snap.Settings.AutoPolish = true
		hCtrl.snap.Settings.LLM = domain.LLMConfig{Provider: string(domain.LLMCodex), CachedModel: "gpt-5-codex-very-long-internal-name"}
		hView := mygoui.NewTester(NewMainView(hCtrl, &i18n.Translator{}, newTestOptions(hCtrl, PageHome, nil)), 1040, 820)
		waitFor(t, hView, "home summary "+tc.want, func() bool { return hView.HasText(tc.want) })
		if hView.HasText("gpt-5-codex-very-long-internal-name") {
			t.Fatalf("home summary should not expose internal Codex model name")
		}
	}

	if got := formatLLMConnectionError(&i18n.Translator{}, domain.LanguageChinese, codexrpc.ErrCodexUnavailable); got != "未登录或连接失败，请在终端运行 codex login 后重试。" {
		t.Fatalf("unexpected codex unavailable error: %q", got)
	}
	if got := formatLLMConnectionError(&i18n.Translator{}, domain.LanguageChinese, codexrpc.ErrCodexIsolationFailed); got != "当前 Codex 版本不支持安全隔离模式，请升级 Codex 或改用其他 AI 服务。" {
		t.Fatalf("unexpected codex isolation error: %q", got)
	}
	if got := formatLLMConnectionError(&i18n.Translator{}, domain.LanguageEnglish, errors.New("timeout")); got != "Connection failed: timeout" {
		t.Fatalf("unexpected generic error: %q", got)
	}
}

func TestAIUnifyI18nKeysPresent(t *testing.T) {
	keys := []string{
		"settings.outputPace.title",
		"settings.outputPace.fast",
		"settings.outputPace.live",
		"settings.outputPace.fastDesc",
		"settings.outputPace.liveDesc",
		"settings.outputPace.previewLabel",
		"settings.outputPace.previewBadgeDone",
		"settings.outputPace.previewBadgeLive",
		"settings.outputPace.previewBadgePolished",
		"settings.outputPace.previewFastResult",
		"settings.outputPace.previewLiveDraft",
		"settings.outputPace.previewLiveFinal",
		"settings.llmService.provider",
		"settings.llmCodexReadyOption",
		"settings.llmCodexMissingOption",
		"settings.llmCodexReadyHint",
		"settings.llmCodexReadyAuto",
		"settings.llmCodexReadyCustom",
		"settings.llmCodexReadyPending",
		"settings.llmCodexAutoOption",
		"settings.llmCodexAutoPlain",
		"settings.llmCodexModel",
		"settings.llmCodexEffort",
		"settings.llmCodexEffortNone",
		"settings.llmCodexEffortMinimal",
		"settings.llmCodexEffortLow",
		"settings.llmCodexEffortMedium",
		"settings.llmCodexEffortHigh",
		"settings.llmCodexContextPolicy",
		"settings.llmCodexContextReuse",
		"settings.llmCodexContextPerDictation",
		"settings.llmCodexPolicyTagReuse",
		"settings.llmCodexPolicyTagFresh",
		"settings.llmCodexMissingHint",
		"settings.llmCodexSwitchService",
		"settings.llmCodexConnected",
		"settings.llmCodexUnavailableError",
		"settings.llmCodexIsolationError",
		"capsule.preparedChunksLabel",
		"capsule.canvasTag",
		"capsule.canvasCalibrating",
		"capsule.canvasCorrected",
		"capsule.canvasResetContext",
		"capsule.canvasTurnOne",
		"capsule.canvasTurns",
	}
	for _, lang := range []domain.Language{domain.LanguageChinese, domain.LanguageEnglish} {
		for _, k := range keys {
			v := i18n.T(lang, k)
			if v == "" || v == k {
				t.Errorf("missing translation for %s (%s)", k, lang)
			}
		}
	}
}

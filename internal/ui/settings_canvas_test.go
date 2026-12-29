package ui

import (
	"context"
	"errors"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	mygoui "github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/codexrpc"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
)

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

func TestSettingsAIUnifyStatesAndScreenshots(t *testing.T) {
	const shotDir = "/tmp/codex-smart-screenshots"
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

	// 0. Off state: pure dictation hint only, no AI service or live canvas controls.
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
		for _, hidden := range []string{"AI 服务", "实时字幕校准", "高级设置", "LLM 模型", "Save LLM Key"} {
			if view.HasText(hidden) {
				t.Fatalf("off state should hide %q, got %v", hidden, view.Texts())
			}
		}
		assertNoReactiveBugs(t, view)
	}

	// 1. Light · Codex ready main card (auto-selected GPT-6 Luna + built-in live calibration line, no standalone switch on main card).
	{
		ctrl := newFakeController(true)
		ctrl.snap.Settings.Language = domain.LanguageChinese
		ctrl.snap.Settings.Theme = domain.ThemeLight
		ctrl.snap.Settings.AutoPolish = true
		ctrl.snap.Settings.LiveCanvas = false // zero-value compatible: still enabled for Codex
		ctrl.snap.Settings.LLM = domain.LLMConfig{Provider: string(domain.LLMCodex)}
		opts := newTestOptions(ctrl, PagePolish, nil)
		opts.CodexAvailable = func() bool { return true }
		opts.CodexCatalog = func(context.Context) (codexrpc.ModelCatalog, error) { return sampleCatalog, nil }
		view := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 1040, 1280)
		waitFor(t, view, "codex ready smart summary", func() bool {
			return view.HasText("AI 服务") &&
				view.HasText("Codex（本机 · 免配密钥）") &&
				view.HasText("已自动选用 GPT-6 Luna · 跨应用持续复用上下文") &&
				view.HasText("高级设置 ▸")
		})
		for _, forbidden := range []string{"校准引擎", "当前润色服务", "Space", "获取可用模型", "保存密钥", "LLM 模型", "LLM API Key", "自动快速通道", "停顿后整理口语，标出专有名词与改对的词。"} {
			if view.HasText(forbidden) {
				t.Fatalf("codex main card should not show %q, got %v", forbidden, view.Texts())
			}
		}
		view.Advance(150 * time.Millisecond)
		saveUITestPNG(t, view, shotDir, "01-codex-main-light.png")

		// Verify Test Connection shows lightweight "已连接" feedback.
		if err := view.Click("Test LLM Connection"); err != nil {
			t.Fatalf("click Test LLM Connection: %v", err)
		}
		waitFor(t, view, "codex connected badge", func() bool {
			return view.HasText("已连接")
		})
		assertNoReactiveBugs(t, view)
	}

	// 2. Dark · Codex with Advanced Settings expanded (Model, Reasoning Effort, Live Calibration, Fast Path, Writing options).
	{
		ctrl := newFakeController(true)
		ctrl.snap.Settings.Language = domain.LanguageChinese
		ctrl.snap.Settings.Theme = domain.ThemeDark
		ctrl.snap.Settings.AutoPolish = true
		ctrl.snap.Settings.DisablePolishFastPath = false
		ctrl.snap.Settings.LLM = domain.LLMConfig{Provider: string(domain.LLMCodex)}
		opts := newTestOptions(ctrl, PagePolish, nil)
		opts.CodexAvailable = func() bool { return true }
		opts.CodexCatalog = func(context.Context) (codexrpc.ModelCatalog, error) { return sampleCatalog, nil }
		view := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 1040, 1400)
		waitFor(t, view, "codex catalog ready", func() bool {
			return view.HasText("已自动选用 GPT-6 Luna · 跨应用持续复用上下文") &&
				view.HasText("高级设置 ▸")
		})
		syncClick(t, view, "高级设置")
		waitFor(t, view, "codex advanced expanded", func() bool {
			return view.HasText("高级设置 ▾") &&
				view.HasText("模型") &&
				view.HasText("自动推荐（GPT-6 Luna）") &&
				view.HasText("思考强度") &&
				view.HasText("自动推荐（不思考）") &&
				view.HasText("上下文策略") &&
				view.HasText("持续复用（跨应用保留，空闲 10 分钟或快满自动新开）") &&
				view.HasText("实时字幕校准") &&
				view.HasText("自动快速通道") &&
				view.HasText("短文本跳过字数") &&
				!view.HasText("根据当前应用调整写作风格") &&
				!view.HasText("翻译目标语言")
		})
		for _, forbidden := range []string{"16 轮", "8000", "8,000", "8k"} {
			if view.HasText(forbidden) {
				t.Fatalf("advanced settings must not expose numeric tuning control %q", forbidden)
			}
		}
		view.Advance(150 * time.Millisecond)
		saveUITestPNG(t, view, shotDir, "02-codex-advanced-dark.png")

		// Switching context policy updates main card summary and persists cleanly.
		syncClick(t, view, "上下文策略")
		syncClick(t, view, "每次重置（每次听写独立，不保留前文）")
		waitFor(t, view, "codex summary reflects per_dictation policy", func() bool {
			return view.HasText("已自动选用 GPT-6 Luna · 每次听写独立会话")
		})

		// Toggling Live Calibration off in Advanced updates the main card summary.
		syncClick(t, view, "实时字幕校准")
		waitFor(t, view, "codex summary reflects calibration off", func() bool {
			return view.HasText("已自动选用 GPT-6 Luna · 实时字幕校准已在高级设置中关闭")
		})
		// Picking an explicit model updates the main card summary and saves cleanly.
		syncClick(t, view, "模型")
		syncClick(t, view, "GPT-5.4 Mini")
		waitFor(t, view, "codex explicit model summary", func() bool {
			return view.HasText("已选用 GPT-5.4 Mini · 实时字幕校准已在高级设置中关闭")
		})
		syncClick(t, view, "保存设置")
		waitFor(t, view, "saved codex overrides", func() bool {
			s := ctrl.Snapshot().Settings
			return s.LLM.Model == "gpt-5.4-mini" && s.CodexDisableLiveCanvas && s.CodexContextPolicy == domain.CodexContextPerDictation
		})
		assertNoReactiveBugs(t, view)
	}

	// 2b. Light · Codex Advanced Settings expanded screenshot for context policy review.
	{
		ctrl := newFakeController(true)
		ctrl.snap.Settings.Language = domain.LanguageChinese
		ctrl.snap.Settings.Theme = domain.ThemeLight
		ctrl.snap.Settings.AutoPolish = true
		ctrl.snap.Settings.LLM = domain.LLMConfig{Provider: string(domain.LLMCodex)}
		opts := newTestOptions(ctrl, PagePolish, nil)
		opts.CodexAvailable = func() bool { return true }
		opts.CodexCatalog = func(context.Context) (codexrpc.ModelCatalog, error) { return sampleCatalog, nil }
		view := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 1040, 1400)
		waitFor(t, view, "codex light policy ready", func() bool {
			return view.HasText("已自动选用 GPT-6 Luna · 跨应用持续复用上下文") &&
				view.HasText("高级设置 ▸")
		})
		syncClick(t, view, "高级设置")
		waitFor(t, view, "codex light advanced expanded", func() bool {
			return view.HasText("上下文策略") &&
				view.HasText("持续复用（跨应用保留，空闲 10 分钟或快满自动新开）")
		})
		view.Advance(150 * time.Millisecond)
		saveUITestPNG(t, view, "/tmp/codex-hud-screenshots", "03-settings-context-policy-light.png")
		assertNoReactiveBugs(t, view)
	}

	// 3. Light · Third-party (OpenAI) pure selector on Tab 0 with zero inline API Key / BaseURL forms.
	{
		ctrl := newFakeController(true)
		ctrl.snap.Settings.Language = domain.LanguageChinese
		ctrl.snap.Settings.Theme = domain.ThemeLight
		ctrl.snap.Settings.AutoPolish = true
		ctrl.snap.Settings.LiveCanvas = true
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
		waitFor(t, view, "third-party selector without duplicate key boxes", func() bool {
			return view.HasText("OpenAI") &&
				view.HasText("获取可用模型") &&
				view.HasText("编辑该供应商 ›") &&
				view.HasText("实时字幕校准") &&
				view.HasText("停顿后整理口语，标出专有名词与改对的词。")
		})
		for _, forbidden := range []string{"校准引擎", "当前润色服务", "接口地址（Base URL）", "自动快速通道", "保存密钥"} {
			if view.HasText(forbidden) {
				t.Fatalf("openai state should not show %q, got %v", forbidden, view.Texts())
			}
		}
		view.Advance(150 * time.Millisecond)
		saveUITestPNG(t, view, shotDir, "03-thirdparty-light.png")
		assertNoReactiveBugs(t, view)
	}

	// 4. Dark · Codex missing warning + switch service action.
	{
		ctrl := newFakeController(true)
		ctrl.snap.Settings.Language = domain.LanguageChinese
		ctrl.snap.Settings.Theme = domain.ThemeDark
		ctrl.snap.Settings.AutoPolish = true
		ctrl.snap.Settings.LiveCanvas = true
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
		// Clicking "切换其他服务" switches to OpenAI and never deletes Keychain secret.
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
	// Switching OpenAI -> Codex -> OpenAI preserves Keychain key & model config.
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

	// Keychain key is untouched.
	ok, _ := ctrl.HasCredential(context.Background(), "provider.openai.api_key")
	if !ok {
		t.Fatal("expected provider.openai.api_key to remain in Keychain when switching to Codex")
	}

	// Switch back to OpenAI -> key and model restored.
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

	// Home summary shows concise "Codex（本机）" / "Codex (Local)".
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

	// Human-readable error formatting for Codex errors.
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
		"settings.liveCanvas",
		"settings.liveCanvasDesc",
		"settings.llmService.provider",
		"settings.llmCodexReadyOption",
		"settings.llmCodexMissingOption",
		"settings.llmCodexReadyHint",
		"settings.llmCodexReadyAuto",
		"settings.llmCodexReadyAutoNoCanvas",
		"settings.llmCodexReadyCustom",
		"settings.llmCodexReadyCustomNoCanvas",
		"settings.llmCodexReadyPending",
		"settings.llmCodexReadyPendingNoCanvas",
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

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
	const shotDir = "/tmp/ai-unify-screenshots"

	// 0. Off state: pure dictation hint only, no AI service or live canvas controls.
	{
		ctrl := newFakeController(true)
		ctrl.snap.Settings.Language = domain.LanguageChinese
		ctrl.snap.Settings.Theme = domain.ThemeLight
		ctrl.snap.Settings.AutoPolish = false
		opts := newTestOptions(ctrl, PagePolish, nil)
		opts.CodexAvailable = func() bool { return true }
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

	// 1. Light · Codex ready minimal state (zero model / API key inputs).
	{
		ctrl := newFakeController(true)
		ctrl.snap.Settings.Language = domain.LanguageChinese
		ctrl.snap.Settings.Theme = domain.ThemeLight
		ctrl.snap.Settings.AutoPolish = true
		ctrl.snap.Settings.LiveCanvas = true
		ctrl.snap.Settings.LLM = domain.LLMConfig{Provider: string(domain.LLMCodex)}
		opts := newTestOptions(ctrl, PagePolish, nil)
		opts.CodexAvailable = func() bool { return true }
		view := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 1040, 820)
		waitFor(t, view, "codex ready minimal", func() bool {
			return view.HasText("AI 服务") &&
				view.HasText("Codex（本机 · 免配密钥）") &&
				view.HasText("复用本机 Codex 配置，无需 API 密钥。") &&
				view.HasText("实时字幕校准") &&
				view.HasText("高级设置 ▸")
		})
		for _, forbidden := range []string{"校准引擎", "当前润色服务", "Space", "获取可用模型", "保存密钥", "LLM 模型", "LLM API Key", "自动快速通道"} {
			if view.HasText(forbidden) {
				t.Fatalf("codex ready state should not show %q, got %v", forbidden, view.Texts())
			}
		}
		view.Advance(150 * time.Millisecond)
		saveUITestPNG(t, view, shotDir, "01-codex-ready-light.png")

		// Verify Test Connection shows lightweight "已连接" feedback.
		if err := view.Click("Test LLM Connection"); err != nil {
			t.Fatalf("click Test LLM Connection: %v", err)
		}
		waitFor(t, view, "codex connected badge", func() bool {
			return view.HasText("已连接")
		})
		assertNoReactiveBugs(t, view)
	}

	// 2. Dark · Third-party (OpenAI) expanded inline form.
	{
		ctrl := newFakeController(true)
		ctrl.snap.Settings.Language = domain.LanguageChinese
		ctrl.snap.Settings.Theme = domain.ThemeDark
		ctrl.snap.Settings.AutoPolish = true
		ctrl.snap.Settings.LiveCanvas = true
		ctrl.snap.Settings.LLM = domain.LLMConfig{
			Provider:      "openai",
			BaseURL:       "https://api.openai.com/v1",
			Model:         "gpt-4o-mini",
			CredentialKey: "llm.api_key",
		}
		ctrl.secrets["llm.api_key"] = []byte("sk-saved-secret")
		opts := newTestOptions(ctrl, PagePolish, nil)
		opts.CodexAvailable = func() bool { return true }
		view := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 1040, 820)
		waitFor(t, view, "third-party expanded", func() bool {
			return view.HasText("OpenAI") &&
				view.HasText("获取可用模型") &&
				view.HasText("保存密钥") &&
				view.HasText("API 密钥已存入系统钥匙串") &&
				view.HasText("实时字幕校准")
		})
		for _, forbidden := range []string{"校准引擎", "当前润色服务", "接口地址（Base URL）", "自动快速通道"} {
			if view.HasText(forbidden) {
				t.Fatalf("openai state should not show %q, got %v", forbidden, view.Texts())
			}
		}
		view.Advance(150 * time.Millisecond)
		saveUITestPNG(t, view, shotDir, "02-thirdparty-dark.png")
		assertNoReactiveBugs(t, view)
	}

	// 3. Light · Advanced Settings expanded (flat, zero box-in-box).
	{
		ctrl := newFakeController(true)
		ctrl.snap.Settings.Language = domain.LanguageChinese
		ctrl.snap.Settings.Theme = domain.ThemeLight
		ctrl.snap.Settings.AutoPolish = true
		ctrl.snap.Settings.LiveCanvas = true
		ctrl.snap.Settings.DisablePolishFastPath = false
		ctrl.snap.Settings.LLM = domain.LLMConfig{Provider: string(domain.LLMCodex)}
		opts := newTestOptions(ctrl, PagePolish, nil)
		opts.CodexAvailable = func() bool { return true }
		view := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 1040, 920)
		waitFor(t, view, "advanced collapsed", func() bool { return view.HasText("高级设置 ▸") })
		syncClick(t, view, "高级设置")
		waitFor(t, view, "advanced expanded", func() bool {
			return view.HasText("高级设置 ▾") &&
				view.HasText("自动快速通道") &&
				view.HasText("短文本跳过字数") &&
				view.HasText("根据当前应用调整写作风格") &&
				view.HasText("润色时附带当前选中文本") &&
				view.HasText("自定义润色指令") &&
				view.HasText("翻译目标语言")
		})
		view.Advance(150 * time.Millisecond)
		saveUITestPNG(t, view, shotDir, "03-advanced-expanded-light.png")
		assertNoReactiveBugs(t, view)
	}

	// 4. Dark · Codex missing warning + switch service action.
	{
		ctrl := newFakeController(true)
		ctrl.snap.Settings.Language = domain.LanguageChinese
		ctrl.snap.Settings.Theme = domain.ThemeDark
		ctrl.snap.Settings.AutoPolish = true
		ctrl.snap.Settings.LiveCanvas = true
		ctrl.snap.Settings.LLM = domain.LLMConfig{Provider: string(domain.LLMCodex)}
		ctrl.secrets["llm.api_key"] = []byte("sk-keep-me")
		opts := newTestOptions(ctrl, PagePolish, nil)
		opts.CodexAvailable = func() bool { return false }
		view := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 1040, 820)
		waitFor(t, view, "codex missing warning", func() bool {
			return view.HasText("Codex（本机 · 未安装）") &&
				view.HasText("未检测到可用的本机 Codex。请先安装并登录，或改用其他服务。") &&
				view.HasText("切换其他服务")
		})
		view.Advance(150 * time.Millisecond)
		saveUITestPNG(t, view, shotDir, "04-codex-missing-dark.png")

		// Clicking "切换其他服务" switches to OpenAI and never deletes Keychain secret.
		syncClick(t, view, "切换其他服务")
		waitFor(t, view, "switched to openai", func() bool {
			return view.HasText("OpenAI") && view.HasText("获取可用模型") && view.HasText("保存密钥")
		})
		ok, err := ctrl.HasCredential(context.Background(), "llm.api_key")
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
	ctrl.snap.Settings.LLM = domain.LLMConfig{
		Provider:      "openai",
		BaseURL:       "https://api.openai.com/v1",
		Model:         "gpt-4.1-mini",
		CredentialKey: "llm.api_key",
	}
	ctrl.secrets["llm.api_key"] = []byte("sk-original")
	opts := newTestOptions(ctrl, PagePolish, nil)
	opts.CodexAvailable = func() bool { return true }
	view := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 1040, 820)
	waitFor(t, view, "openai ready", func() bool { return view.HasText("API 密钥已存入系统钥匙串") })

	syncClick(t, view, "AI 服务")
	syncClick(t, view, "Codex（本机 · 免配密钥）")
	waitFor(t, view, "switched to codex", func() bool {
		return view.HasText("复用本机 Codex 配置，无需 API 密钥。") && !view.HasText("保存密钥")
	})

	// Keychain key is untouched.
	ok, _ := ctrl.HasCredential(context.Background(), "llm.api_key")
	if !ok {
		t.Fatal("expected llm.api_key to remain in Keychain when switching to Codex")
	}

	// Switch back to OpenAI -> key and model restored.
	syncClick(t, view, "AI 服务")
	syncClick(t, view, "OpenAI")
	waitFor(t, view, "restored openai", func() bool {
		return view.HasText("API 密钥已存入系统钥匙串") && view.HasText("OpenAI")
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
		"settings.llmCodexMissingHint",
		"settings.llmCodexSwitchService",
		"settings.llmCodexConnected",
		"settings.llmCodexUnavailableError",
		"settings.llmCodexIsolationError",
		"capsule.canvasTag",
		"capsule.canvasCalibrating",
		"capsule.canvasCorrected",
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

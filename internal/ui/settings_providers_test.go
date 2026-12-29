package ui

import (
	"context"
	"errors"
	"testing"
	"time"

	mygoui "github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/agentcli"
	"github.com/ybbapp/mypeless/internal/codexrpc"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
	"github.com/ybbapp/mypeless/internal/stt"
)

func TestSettingsProvidersCRUDAndZeroDuplicateInputs(t *testing.T) {
	ctrl := newFakeController(true)
	ctrl.snap.Settings.Language = domain.LanguageChinese
	ctrl.snap.Settings.Theme = domain.ThemeLight
	ctrl.snap.Settings.AutoPolish = true
	ctrl.snap.Settings.MigrationNotice = "已将旧版语音和润色密钥整理到「API 供应商」。"
	ctrl.snap.Settings.Providers = nil
	ctrl.snap.Settings.LLM = domain.LLMConfig{Provider: string(domain.LLMCodex)}

	// Include builtin templates plus a user JSON template.
	plugins := domain.BuiltinProviderPlugins()
	plugins = append(plugins, domain.ProviderPluginManifest{
		ID:              "my-corp-proxy",
		Name:            "公司内网网关",
		Protocol:        domain.ProtocolOpenAICompatible,
		BaseURL:         "https://llm.corp.internal/v1",
		Capabilities:    []string{"llm", "stt"},
		RequiresAPIKey:  true,
		DefaultLLMModel: "corp-gpt-4o",
		Builtin:         false,
		SourcePath:      "/Users/tester/.config/mypeless/providers/corp.json",
	})
	ctrl.providerPlugins = plugins

	opts := newTestOptions(ctrl, PageSettings, nil)
	opts.CodexAvailable = func() bool { return true }
	tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 980, 1100)

	// 1. Migration notice visible and dismissible (clears Settings.MigrationNotice).
	waitFor(t, tt, "migration notice shown", func() bool {
		return tt.HasText("配置已自动整理") && tt.HasText("已将旧版语音和润色密钥整理到「API 供应商」。")
	})
	syncClick(t, tt, "知道了")
	waitFor(t, tt, "migration notice cleared", func() bool {
		return !tt.HasText("配置已自动整理") && ctrl.Snapshot().Settings.MigrationNotice == ""
	})

	// 2. Tab 0 Capabilities has ZERO API Key / BaseURL inputs.
	for _, forbidden := range []string{"保存密钥", "接口地址（Base URL）", "云端语音识别密钥", "LLM API Key"} {
		if tt.HasText(forbidden) {
			t.Fatalf("Tab 0 must not show %q, got %q", forbidden, tt.Texts())
		}
	}

	// 3. Switch to Tab 2 API Providers -> empty state -> open "+ 添加供应商".
	syncClick(t, tt, "API 供应商")
	waitFor(t, tt, "empty providers state", func() bool {
		return tt.HasText("还没有添加云端 API 供应商") && tt.HasText("+ 添加供应商")
	})
	syncClick(t, tt, "+ 添加供应商")
	waitFor(t, tt, "template grid shows builtins and user JSON template", func() bool {
		return tt.HasText("OpenAI") &&
			tt.HasText("DeepSeek") &&
			tt.HasText("Google Gemini") &&
			tt.HasText("OpenRouter") &&
			tt.HasText("公司内网网关") &&
			tt.HasText("自定义模板")
	})

	// Pick DeepSeek, enter key, test & add.
	syncClick(t, tt, "DeepSeek")
	waitFor(t, tt, "deepseek form visible", func() bool {
		return tt.HasText("← 换一个模板") && tt.HasText("测试并添加")
	})
	syncClick(t, tt, "Add API 密钥")
	tt.Type("sk-deepseek-live-test")
	syncClick(t, tt, "测试并添加")
	waitFor(t, tt, "deepseek added and tested", func() bool {
		provs := ctrl.ListProviders()
		return len(provs) == 1 &&
			provs[0].PluginID == "deepseek" &&
			len(ctrl.testedProviders) == 1 &&
			tt.HasText("DeepSeek") &&
			tt.HasText("密钥已保存")
	})

	// Test failed connection preserves user input and does not leave a broken profile.
	ctrl.mu.Lock()
	ctrl.providerTestErr = errors.New("401 unauthorized")
	ctrl.mu.Unlock()
	syncClick(t, tt, "+ 添加供应商")
	syncClick(t, tt, "OpenAI")
	syncClick(t, tt, "Add API 密钥")
	tt.Type("sk-bad")
	syncClick(t, tt, "测试并添加")
	waitFor(t, tt, "test failure shown inline", func() bool {
		return tt.HasText("连接失败：401 unauthorized") && len(ctrl.ListProviders()) == 1
	})
	ctrl.mu.Lock()
	ctrl.providerTestErr = nil
	ctrl.mu.Unlock()
	syncClick(t, tt, "关闭")

	// Expand DeepSeek card, edit display name, save, and run standalone test.
	// Collapsed card shows header quick test button; expanded card hides it so only bottom "测试连接" is shown.
	if _, ok := tt.Find("测试 DeepSeek"); !ok {
		t.Fatalf("collapsed DeepSeek card should expose header quick test button")
	}
	syncClick(t, tt, "编辑 DeepSeek")
	waitFor(t, tt, "deepseek edit form expanded", func() bool {
		_, hasHeaderTest := tt.Find("测试 DeepSeek")
		return tt.HasText("已安全保存在系统钥匙串") && tt.HasText("拉取模型列表") && !hasHeaderTest
	})
	syncClick(t, tt, "测试连接 deepseek")
	waitFor(t, tt, "provider test ok", func() bool { return tt.HasText("连接正常") })

	// Delete DeepSeek with AlertDialog confirmation.
	syncClick(t, tt, "删除 DeepSeek")
	waitFor(t, tt, "delete confirmation dialog", func() bool {
		return tt.HasText("确认删除「DeepSeek」？")
	})
	syncClick(t, tt, "删除")
	waitFor(t, tt, "deepseek deleted", func() bool {
		return len(ctrl.ListProviders()) == 0 && tt.HasText("还没有添加云端 API 供应商")
	})

	assertNoReactiveBugs(t, tt)
}

func TestHistoryThreeTabHarnessHook(t *testing.T) {
	origHook := renderHarnessHistoryHook
	defer func() { renderHarnessHistoryHook = origHook }()

	hookCalled := false
	renderHarnessHistoryHook = func(s *appState, lang domain.Language) {
		hookCalled = true
		mygoui.Text("Custom Harness History View").Style(sectionTitleStyle)
	}

	ctrl := newFakeController(true)
	ctrl.snap.Settings.Language = domain.LanguageChinese
	tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, newTestOptions(ctrl, PageHistory, nil)), 980, 680)
	waitFor(t, tt, "3 history tabs visible", func() bool {
		return tt.HasText("转写记录") && tt.HasText("润色调用链路") && tt.HasText("用量统计")
	})
	syncClick(t, tt, "润色调用链路")
	waitFor(t, tt, "harness history hook rendered", func() bool {
		return hookCalled && tt.HasText("Custom Harness History View")
	})
	assertNoReactiveBugs(t, tt)
}

func TestW2ConfigCenterScreenshots(t *testing.T) {
	const dir = "/tmp/mypeless-w2-ui-shots"
	catalog := codexrpc.ModelCatalog{
		Models: []codexrpc.ModelOption{
			{ID: "gpt-6-luna", DisplayName: "GPT-6 Luna", SupportedEfforts: []string{"none", "low", "medium"}, DefaultReasoningEffort: "low"},
			{ID: "gpt-5.4", DisplayName: "GPT-5.4", SupportedEfforts: []string{"none", "low", "medium", "high"}, DefaultReasoningEffort: "low"},
			{ID: "gpt-5.4-mini", DisplayName: "GPT-5.4 Mini", SupportedEfforts: []string{"low", "medium", "high"}, DefaultReasoningEffort: "medium"},
		},
		SelectedModel:       "gpt-6-luna",
		SelectedDisplayName: "GPT-6 Luna",
		SelectedEffort:      "low",
		AutoSelected:        true,
	}

	sampleProviders := []domain.ProviderProfile{
		{
			ID: "openai", PluginID: "openai", Name: "OpenAI",
			Protocol: domain.ProtocolOpenAICompatible, BaseURL: "https://api.openai.com/v1",
			CredentialKey: "provider.openai.api_key", Capabilities: []string{"llm", "stt"},
			Enabled: true, RequiresAPIKey: true, DefaultLLMModel: "gpt-4o-mini", DefaultSTTModel: "whisper-1",
		},
		{
			ID: "deepseek", PluginID: "deepseek", Name: "DeepSeek",
			Protocol: domain.ProtocolOpenAICompatible, BaseURL: "https://api.deepseek.com/v1",
			CredentialKey: "provider.deepseek.api_key", Capabilities: []string{"llm"},
			Enabled: true, RequiresAPIKey: true, DefaultLLMModel: "deepseek-chat",
		},
		{
			ID: "ollama", PluginID: "ollama", Name: "Ollama（本机）",
			Protocol: domain.ProtocolOpenAICompatible, BaseURL: "http://127.0.0.1:11434/v1",
			CredentialKey: "provider.ollama.api_key", Capabilities: []string{"llm"},
			Enabled: true, RequiresAPIKey: false, DefaultLLMModel: "llama3.2",
		},
	}

	// Shot 4: Config Center Tab 0 Capabilities (Light 980px, 0 URL/key boxes, single-line fallback + cooldown strip)
	{
		base := newFakeController(true)
		base.snap.Settings.Language = domain.LanguageChinese
		base.snap.Settings.Theme = domain.ThemeLight
		base.snap.Settings.AutoPolish = true
		base.snap.Settings.STT = domain.STTConfig{Provider: domain.STTSGLangOmni, Model: "Qwen3-ASR-1.7B-4bit"}
		base.snap.Settings.Providers = sampleProviders
		base.snap.Settings.LLM = domain.LLMConfig{
			Provider: string(domain.LLMCodex),
			Fallbacks: []domain.LLMConfig{
				{ProviderID: "deepseek", Provider: "deepseek", BaseURL: "https://api.deepseek.com/v1", Model: "deepseek-chat"},
				{ProviderID: "openai", Provider: "openai", BaseURL: "https://api.openai.com/v1", Model: "gpt-4o-mini"},
			},
			FallbackCooldownSeconds: 300,
		}
		ctrl := &cooldownFakeController{
			fakeController: base,
			cooldowns: []domain.LLMModelCooldown{
				{
					Key:       "deepseek|https://api.deepseek.com/v1|deepseek-chat",
					Provider:  "deepseek",
					Model:     "deepseek-chat",
					Until:     time.Now().Add(2*time.Minute + 15*time.Second),
					Remaining: 2*time.Minute + 15*time.Second,
					FromAPI:   true,
					Reason:    "rate_limited",
				},
			},
		}
		omni := newFakeOmniService(true, true)
		omni.status.State = stt.OmniStateRunning
		omni.status.Running = true
		omni.status.ModelID = "Qwen3-ASR-1.7B-4bit"

		opts := newTestOptions(base, PageSettings, nil)
		opts.Omni = omni
		opts.CodexAvailable = func() bool { return true }
		opts.CodexCatalog = func(context.Context) (codexrpc.ModelCatalog, error) { return catalog, nil }
		tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 980, 960)
		waitFor(t, tt, "shot 4 ready", func() bool {
			return tt.HasText("语音与润色") && tt.HasText("备选模型与故障切换") && tt.HasText("API 限流")
		})
		if tt.HasText("+ 添加 API 供应商 ›") {
			t.Fatalf("Tab 0 AI Polish card should not duplicate add-provider button alongside '+ 添加'")
		}
		tt.Scroll(mygoui.Point{X: 600, Y: 480}, 0, 260)
		tt.Advance(150 * time.Millisecond)
		saveUITestPNG(t, tt, dir, "04-config-tab0-capabilities-light-980.png")
		assertNoReactiveBugs(t, tt)
	}

	// Shot 5: Config Center Tab 1 Local & Engines (Dark 980px, sglang-omni + Codex ready)
	{
		ctrl := newFakeController(true)
		ctrl.snap.Settings.Language = domain.LanguageChinese
		ctrl.snap.Settings.Theme = domain.ThemeDark
		ctrl.snap.Settings.STT = domain.STTConfig{Provider: domain.STTSGLangOmni, Model: "Qwen3-ASR-1.7B-4bit"}
		ctrl.snap.Settings.LLM = domain.LLMConfig{Provider: string(domain.LLMCodex)}
		omni := newFakeOmniService(true, true)
		omni.status.State = stt.OmniStateRunning
		omni.status.Running = true
		omni.status.ModelID = "Qwen3-ASR-1.7B-4bit"
		agentSvc := &fakeAgentCLIService{
			detection: agentcli.Detection{
				Available: []agentcli.DetectedAgent{
					{Provider: "codex", Name: "Codex (codex)", Path: "/opt/homebrew/bin/codex", Installed: true},
					{Provider: "claude", Name: "Claude Code (claude)", Path: "/Users/evlic/.local/bin/claude", Installed: true},
				},
				Active: &agentcli.DetectedAgent{Provider: "codex", Name: "Codex (codex)", Path: "/opt/homebrew/bin/codex", Installed: true},
			},
		}
		opts := newTestOptions(ctrl, PageSettings, nil)
		opts.Omni = omni
		opts.AgentCLI = agentSvc
		opts.CodexAvailable = func() bool { return true }
		opts.CodexCatalog = func(context.Context) (codexrpc.ModelCatalog, error) { return catalog, nil }
		tt := mygoui.NewTesterWith(NewMainView(ctrl, &i18n.Translator{}, opts), 980, 980, mygoui.TesterOptions{Dark: true})
		syncClick(t, tt, "本地引擎与 Agent")
		waitFor(t, tt, "shot 5 ready", func() bool {
			return tt.HasText("Qwen3-ASR 1.7B · 4-bit") && tt.HasText("Codex CLI 已就绪")
		})
		tt.Scroll(mygoui.Point{X: 600, Y: 480}, 0, 240)
		tt.Advance(150 * time.Millisecond)
		saveUITestPNG(t, tt, dir, "05-config-tab1-local-engines-dark-980.png")
		assertNoReactiveBugs(t, tt)
	}

	// Shot 6: Config Center Tab 1 Local & Engines (Codex Missing, Light 760px)
	{
		ctrl := newFakeController(true)
		ctrl.snap.Settings.Language = domain.LanguageChinese
		ctrl.snap.Settings.Theme = domain.ThemeLight
		omni := newFakeOmniService(false, false)
		opts := newTestOptions(ctrl, PageSettings, nil)
		opts.Omni = omni
		opts.AgentCLI = &fakeAgentCLIService{}
		opts.CodexAvailable = func() bool { return false }
		opts.OpenExternalURL = func(string) {}
		tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 760, 900)
		syncClick(t, tt, "本地引擎与 Agent")
		waitFor(t, tt, "shot 6 ready", func() bool {
			return tt.HasText("本机尚未安装 Codex") && tt.HasText(codexInstallCommand)
		})
		tt.Scroll(mygoui.Point{X: 500, Y: 480}, 0, 520)
		tt.Advance(150 * time.Millisecond)
		saveUITestPNG(t, tt, dir, "06-config-tab1-codex-missing-light-760.png")
		assertNoReactiveBugs(t, tt)
	}

	// Shot 7: Config Center Tab 2 API Providers (Collapsed + Expanded, Light 980px)
	{
		ctrl := newFakeController(true)
		ctrl.snap.Settings.Language = domain.LanguageChinese
		ctrl.snap.Settings.Theme = domain.ThemeLight
		ctrl.snap.Settings.AutoPolish = true
		ctrl.snap.Settings.Providers = sampleProviders
		ctrl.snap.Settings.LLM = domain.LLMConfig{ProviderID: "openai", Provider: "openai", Model: "gpt-4o-mini"}
		ctrl.secrets["provider.openai.api_key"] = []byte("sk-openai")
		ctrl.secrets["provider.deepseek.api_key"] = []byte("sk-deepseek")
		opts := newTestOptions(ctrl, PageSettings, nil)
		tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 980, 920)
		syncClick(t, tt, "API 供应商")
		waitFor(t, tt, "providers list ready", func() bool {
			return tt.HasText("OpenAI") && tt.HasText("DeepSeek") && tt.HasText("Ollama（本机）")
		})
		syncClick(t, tt, "编辑 OpenAI")
		waitFor(t, tt, "openai expanded", func() bool {
			return tt.HasText("已安全保存在系统钥匙串") && tt.HasText("拉取模型列表")
		})
		tt.Advance(150 * time.Millisecond)
		saveUITestPNG(t, tt, dir, "07-config-tab2-providers-light-980.png")
		assertNoReactiveBugs(t, tt)
	}

	// Shot 8: Config Center Tab 2 "+ 添加供应商" Dialog (Template Grid & Selected Form, Dark 980px)
	{
		ctrl := newFakeController(true)
		ctrl.snap.Settings.Language = domain.LanguageChinese
		ctrl.snap.Settings.Theme = domain.ThemeDark
		ctrl.snap.Settings.Providers = sampleProviders[:1]
		ctrl.secrets["provider.openai.api_key"] = []byte("sk-openai")
		opts := newTestOptions(ctrl, PageSettings, nil)
		tt := mygoui.NewTesterWith(NewMainView(ctrl, &i18n.Translator{}, opts), 980, 760, mygoui.TesterOptions{Dark: true})
		syncClick(t, tt, "API 供应商")
		syncClick(t, tt, "+ 添加供应商")
		waitFor(t, tt, "template grid dialog", func() bool {
			return tt.HasText("添加 API 供应商") && tt.HasText("DeepSeek") && tt.HasText("OpenRouter")
		})
		tt.Advance(150 * time.Millisecond)
		saveUITestPNG(t, tt, dir, "08a-add-provider-grid-dark-980.png")

		syncClick(t, tt, "DeepSeek")
		waitFor(t, tt, "template form dialog", func() bool {
			return tt.HasText("← 换一个模板") && tt.HasText("测试并添加")
		})
		tt.Advance(150 * time.Millisecond)
		saveUITestPNG(t, tt, dir, "08b-add-provider-form-dark-980.png")
		assertNoReactiveBugs(t, tt)
	}
}

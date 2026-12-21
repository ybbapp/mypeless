package ui

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	mygoui "github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/codexrpc"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
)

type cooldownFakeController struct {
	*fakeController
	cdMu      sync.Mutex
	cooldowns []domain.LLMModelCooldown
}

func (c *cooldownFakeController) ModelCooldowns() []domain.LLMModelCooldown {
	c.cdMu.Lock()
	defer c.cdMu.Unlock()
	out := make([]domain.LLMModelCooldown, len(c.cooldowns))
	copy(out, c.cooldowns)
	return out
}

func (c *cooldownFakeController) ClearModelCooldown(key string) {
	c.cdMu.Lock()
	defer c.cdMu.Unlock()
	next := c.cooldowns[:0]
	for _, cd := range c.cooldowns {
		if cd.Key != key {
			next = append(next, cd)
		}
	}
	c.cooldowns = next
}

func (c *cooldownFakeController) ClearAllModelCooldowns() {
	c.cdMu.Lock()
	defer c.cdMu.Unlock()
	c.cooldowns = nil
}

func sampleFallbackCodexCatalog() codexrpc.ModelCatalog {
	return codexrpc.ModelCatalog{
		Models: []codexrpc.ModelOption{
			{ID: "gpt-6-luna", DisplayName: "GPT-6 Luna", SupportedEfforts: []string{"none", "low", "medium"}, DefaultReasoningEffort: "low"},
			{ID: "gpt-5.4", DisplayName: "GPT-5.4", SupportedEfforts: []string{"none", "low", "medium", "high"}, DefaultReasoningEffort: "low"},
			{ID: "gpt-5.4-mini", DisplayName: "GPT-5.4 Mini", SupportedEfforts: []string{"low", "medium", "high"}, DefaultReasoningEffort: "medium"},
			{ID: "gpt-5.3-codex", DisplayName: "GPT-5.3 Codex", SupportedEfforts: []string{"low", "medium", "high"}, DefaultReasoningEffort: "medium"},
		},
		SelectedModel:       "gpt-6-luna",
		SelectedDisplayName: "GPT-6 Luna",
		SelectedEffort:      "none",
		AutoSelected:        true,
	}
}

func sampleFallbackProviders() []domain.ProviderProfile {
	return []domain.ProviderProfile{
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
			ID: "openrouter", PluginID: "openrouter", Name: "OpenRouter",
			Protocol: domain.ProtocolOpenAICompatible, BaseURL: "https://openrouter.ai/api/v1",
			CredentialKey: "provider.openrouter.api_key", Capabilities: []string{"llm"},
			Enabled: true, RequiresAPIKey: true, DefaultLLMModel: "openai/gpt-4o-mini",
		},
	}
}

func TestSettingsFallbackAddReorderRemoveAndSave(t *testing.T) {
	ctrl := newFakeController(true)
	ctrl.snap.Settings.Language = domain.LanguageChinese
	ctrl.snap.Settings.Theme = domain.ThemeLight
	ctrl.snap.Settings.AutoPolish = true
	ctrl.snap.Settings.Providers = sampleFallbackProviders()
	ctrl.snap.Settings.LLM = domain.LLMConfig{
		ProviderID:    "openai",
		Provider:      "openai",
		BaseURL:       "https://api.openai.com/v1",
		Model:         "gpt-4o-mini",
		CredentialKey: "provider.openai.api_key",
	}
	ctrl.secrets["provider.openai.api_key"] = []byte("sk-primary")
	ctrl.secrets["provider.deepseek.api_key"] = []byte("sk-deepseek")

	opts := newTestOptions(ctrl, PagePolish, nil)
	opts.CodexAvailable = func() bool { return false }
	opts.CodexCatalog = func(context.Context) (codexrpc.ModelCatalog, error) { return sampleFallbackCodexCatalog(), nil }
	view := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 1040, 1280)
	waitFor(t, view, "fallback section ready", func() bool {
		return view.HasText("备选模型与故障切换") && view.HasText("+ 添加备选模型")
	})

	// Change default cooldown to 3 min.
	syncClick(t, view, "默认冷却")
	syncClick(t, view, "3 分钟")

	// Add 2 fallbacks: #2 defaults to DeepSeek, #3 defaults to OpenRouter (zero key boxes on Tab 0).
	syncClick(t, view, "+ 添加备选模型")
	waitFor(t, view, "fallback #2 added", func() bool {
		return view.HasText("#2") && view.HasText("DeepSeek") && !view.HasText("存入")
	})
	syncClick(t, view, "+ 添加备选模型")
	waitFor(t, view, "fallback #3 added", func() bool {
		return view.HasText("#3") && view.HasText("OpenRouter")
	})

	// Move #3 up so OpenRouter becomes #2 and DeepSeek becomes #3.
	syncClick(t, view, "上移备选 #3")
	waitFor(t, view, "save pill visible", func() bool {
		return view.HasText("保存设置")
	})

	// Save and verify persisted order and cooldown duration.
	syncClick(t, view, "保存设置")
	waitFor(t, view, "fallbacks saved", func() bool {
		llmCfg := ctrl.Snapshot().Settings.LLM
		return llmCfg.FallbackCooldownSeconds == 180 &&
			len(llmCfg.Fallbacks) == 2 &&
			llmCfg.Fallbacks[0].ProviderID == "openrouter" &&
			llmCfg.Fallbacks[1].ProviderID == "deepseek"
	})

	// Move #2 down back to #3, then remove #3.
	syncClick(t, view, "下移备选 #2")
	syncClick(t, view, "移除备选 #3")
	syncClick(t, view, "保存设置")
	waitFor(t, view, "fallback removed and saved", func() bool {
		llmCfg := ctrl.Snapshot().Settings.LLM
		return len(llmCfg.Fallbacks) == 1 && llmCfg.Fallbacks[0].ProviderID == "deepseek"
	})

	assertNoReactiveBugs(t, view)
}

func TestSettingsFallbackCodexIndependentModelAndEffort(t *testing.T) {
	var catalogProbes atomic.Int32
	ctrl := newFakeController(true)
	ctrl.snap.Settings.Language = domain.LanguageChinese
	ctrl.snap.Settings.Theme = domain.ThemeLight
	ctrl.snap.Settings.AutoPolish = true
	ctrl.snap.Settings.LLM = domain.LLMConfig{
		Provider:      "openai",
		BaseURL:       "https://api.openai.com/v1",
		Model:         "gpt-4.1-mini",
		CredentialKey: "llm.api_key",
	}
	ctrl.secrets["llm.api_key"] = []byte("sk-primary")

	opts := newTestOptions(ctrl, PagePolish, nil)
	opts.CodexAvailable = func() bool { return true }
	opts.CodexCatalog = func(context.Context) (codexrpc.ModelCatalog, error) {
		catalogProbes.Add(1)
		return sampleFallbackCodexCatalog(), nil
	}
	view := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 1040, 960)
	waitFor(t, view, "third-party primary ready", func() bool {
		return view.HasText("备选模型与故障切换") && view.HasText("+ 添加备选模型")
	})

	// Add fallback #2 and switch its provider to Codex even though primary is OpenAI.
	syncClick(t, view, "+ 添加备选模型")
	waitFor(t, view, "fallback #2 added", func() bool { return view.HasText("#2") })
	syncClick(t, view, "备选 #2 服务商")
	syncClick(t, view, "Codex")

	// Codex catalog must be probed automatically and model/effort selects shown.
	waitFor(t, view, "codex fallback model dropdown populated", func() bool {
		return catalogProbes.Load() >= 1 &&
			view.HasText("自动推荐（GPT-6 Luna）") &&
			view.HasText("自动推荐（不思考）") &&
			!view.HasText("自动选用本机 Codex 模型，无需 API 密钥。")
	})

	// Pick an explicit Codex model and reasoning effort independently.
	syncClick(t, view, "备选 #2 模型")
	syncClick(t, view, "GPT-5.4 Mini")
	waitFor(t, view, "codex fallback model selected", func() bool {
		return view.HasText("GPT-5.4 Mini")
	})
	syncClick(t, view, "备选 #2 思考强度")
	syncClick(t, view, "低")

	syncClick(t, view, "保存设置")
	waitFor(t, view, "codex fallback model and effort saved", func() bool {
		llmCfg := ctrl.Snapshot().Settings.LLM
		return len(llmCfg.Fallbacks) == 1 &&
			llmCfg.Fallbacks[0].Provider == "codex" &&
			llmCfg.Fallbacks[0].Model == "gpt-5.4-mini" &&
			llmCfg.Fallbacks[0].ReasoningEffort == "low"
	})

	assertNoReactiveBugs(t, view)
}

func TestSettingsFallbackPrimaryCodexDistinctFallbackAndChangeModel(t *testing.T) {
	ctrl := newFakeController(true)
	ctrl.snap.Settings.Language = domain.LanguageChinese
	ctrl.snap.Settings.Theme = domain.ThemeLight
	ctrl.snap.Settings.AutoPolish = true
	ctrl.snap.Settings.LLM = domain.LLMConfig{
		Provider: string(domain.LLMCodex),
	}

	opts := newTestOptions(ctrl, PagePolish, nil)
	opts.CodexAvailable = func() bool { return true }
	opts.CodexCatalog = func(context.Context) (codexrpc.ModelCatalog, error) { return sampleFallbackCodexCatalog(), nil }
	view := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 1040, 1020)
	waitFor(t, view, "primary codex catalog ready", func() bool {
		return view.HasText("已自动选用 GPT-6 Luna · 同应用持续复用上下文") &&
			view.HasText("切换模型")
	})

	// Add fallback #2 and switch to Codex: should auto-preselect a model distinct from primary (GPT-6 Luna -> GPT-5.4).
	syncClick(t, view, "+ 添加备选模型")
	waitFor(t, view, "fallback #2 added", func() bool { return view.HasText("#2") })
	syncClick(t, view, "备选 #2 服务商")
	syncClick(t, view, "Codex")
	waitFor(t, view, "distinct codex fallback preselected", func() bool {
		return view.HasText("GPT-5.4") && view.HasText("备选 #2 思考强度")
	})

	// User can still switch #2 to any other Codex model and effort (including High).
	syncClick(t, view, "备选 #2 模型")
	syncClick(t, view, "GPT-5.3 Codex")
	syncClick(t, view, "备选 #2 思考强度")
	syncClick(t, view, "高")

	// Clicking "切换模型" on primary card expands Advanced Settings to switch primary Codex model cleanly.
	syncClick(t, view, "切换模型")
	waitFor(t, view, "advanced expanded via change model", func() bool {
		return view.HasText("高级设置 ▾") && view.HasText("自动推荐（GPT-6 Luna）")
	})

	syncClick(t, view, "保存设置")
	waitFor(t, view, "codex primary + codex fallback saved", func() bool {
		llmCfg := ctrl.Snapshot().Settings.LLM
		cands := llmCfg.Candidates()
		return len(llmCfg.Fallbacks) == 1 &&
			llmCfg.Fallbacks[0].Provider == "codex" &&
			llmCfg.Fallbacks[0].Model == "gpt-5.3-codex" &&
			llmCfg.Fallbacks[0].ReasoningEffort == "high" &&
			len(cands) == 2 &&
			cands[0].CanonicalKey() != cands[1].CanonicalKey()
	})

	assertNoReactiveBugs(t, view)
}

func TestSettingsFallbackSameThirdPartyProviderIndependentKeySlot(t *testing.T) {
	ctrl := newFakeController(true)
	ctrl.snap.Settings.Language = domain.LanguageChinese
	ctrl.snap.Settings.Theme = domain.ThemeLight
	ctrl.snap.Settings.AutoPolish = true
	ctrl.snap.Settings.Providers = []domain.ProviderProfile{
		{
			ID: "openai-main", PluginID: "openai", Name: "OpenAI 主账号",
			Protocol: domain.ProtocolOpenAICompatible, BaseURL: "https://api.openai.com/v1",
			CredentialKey: "provider.openai-main.api_key", Capabilities: []string{"llm"},
			Enabled: true, RequiresAPIKey: true, DefaultLLMModel: "gpt-4.1",
		},
		{
			ID: "openai-backup", PluginID: "openai", Name: "OpenAI 备用账号",
			Protocol: domain.ProtocolOpenAICompatible, BaseURL: "https://api.openai.com/v1",
			CredentialKey: "provider.openai-backup.api_key", Capabilities: []string{"llm"},
			Enabled: true, RequiresAPIKey: true, DefaultLLMModel: "gpt-4o-mini",
		},
	}
	ctrl.snap.Settings.LLM = domain.LLMConfig{
		ProviderID:    "openai-main",
		Provider:      "openai",
		BaseURL:       "https://api.openai.com/v1",
		Model:         "gpt-4.1",
		CredentialKey: "provider.openai-main.api_key",
		Fallbacks: []domain.LLMConfig{
			{
				ProviderID:    "openai-backup",
				Provider:      "openai",
				BaseURL:       "https://api.openai.com/v1",
				Model:         "gpt-4o-mini",
				CredentialKey: "provider.openai-backup.api_key",
			},
		},
	}
	ctrl.secrets["provider.openai-main.api_key"] = []byte("sk-primary-key")
	ctrl.secrets["provider.openai-backup.api_key"] = []byte("sk-backup-openai")

	opts := newTestOptions(ctrl, PagePolish, nil)
	opts.CodexAvailable = func() bool { return true }
	view := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 1040, 1200)
	waitFor(t, view, "single-line fallback with zero duplicate key inputs", func() bool {
		return view.HasText("OpenAI 主账号") && view.HasText("OpenAI 备用账号") && !view.HasText("备选 #2 API 密钥") && !view.HasText("保存密钥")
	})

	assertNoReactiveBugs(t, view)
}

func TestSettingsFallbackCodexMissingShowsWarningAndAllowsSwitch(t *testing.T) {
	ctrl := newFakeController(true)
	ctrl.snap.Settings.Language = domain.LanguageChinese
	ctrl.snap.Settings.Theme = domain.ThemeDark
	ctrl.snap.Settings.AutoPolish = true
	ctrl.snap.Settings.Providers = sampleFallbackProviders()
	ctrl.snap.Settings.LLM = domain.LLMConfig{
		ProviderID: "openai",
		Provider:   "openai",
		BaseURL:    "https://api.openai.com/v1",
		Model:      "gpt-4.1-mini",
		Fallbacks: []domain.LLMConfig{
			{Provider: string(domain.LLMCodex), Model: "gpt-5.4-mini"},
		},
	}

	opts := newTestOptions(ctrl, PagePolish, nil)
	opts.CodexAvailable = func() bool { return false }
	view := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 920, 1180)
	waitFor(t, view, "codex missing fallback warning", func() bool {
		return view.HasText("Codex（未安装）") &&
			view.HasText("未检测到本机 Codex，该备选暂不可用。")
	})

	// User can still switch #2 away from missing Codex to DeepSeek.
	syncClick(t, view, "备选 #2 服务商")
	syncClick(t, view, "DeepSeek")
	waitFor(t, view, "switched missing codex fallback to deepseek", func() bool {
		return view.HasText("DeepSeek") && !view.HasText("未检测到本机 Codex，该备选暂不可用。")
	})

	assertNoReactiveBugs(t, view)
}

func TestSettingsFallbackCooldownBannerAndRecovery(t *testing.T) {
	base := newFakeController(true)
	base.snap.Settings.Language = domain.LanguageChinese
	base.snap.Settings.Theme = domain.ThemeLight
	base.snap.Settings.AutoPolish = true
	base.snap.Settings.LLM = domain.LLMConfig{
		Provider:      "openai",
		BaseURL:       "https://api.openai.com/v1",
		Model:         "gpt-4o-mini",
		CredentialKey: "llm.api_key",
		Fallbacks: []domain.LLMConfig{
			{Provider: "deepseek", BaseURL: "https://api.deepseek.com/v1", Model: "deepseek-chat", CredentialKey: "llm.deepseek"},
		},
	}
	ctrl := &cooldownFakeController{
		fakeController: base,
		cooldowns: []domain.LLMModelCooldown{
			{
				Key:       "openai|https://api.openai.com/v1|gpt-4o-mini",
				Provider:  "openai",
				BaseURL:   "https://api.openai.com/v1",
				Model:     "gpt-4o-mini",
				Until:     time.Now().Add(45 * time.Second),
				Remaining: 45 * time.Second,
				FromAPI:   true,
				Reason:    "rate_limited",
			},
			{
				Key:       "deepseek|https://api.deepseek.com/v1|deepseek-chat",
				Provider:  "deepseek",
				BaseURL:   "https://api.deepseek.com/v1",
				Model:     "deepseek-chat",
				Until:     time.Now().Add(3 * time.Minute),
				Remaining: 3 * time.Minute,
				FromAPI:   false,
				Reason:    "server_error",
			},
		},
	}

	opts := newTestOptions(base, PagePolish, nil)
	opts.CodexAvailable = func() bool { return true }
	view := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 1040, 960)
	waitFor(t, view, "cooldown banner visible", func() bool {
		return view.HasText("GPT-4o Mini · OpenAI") &&
			view.HasText("API 限流") &&
			view.HasText("默认冷却") &&
			view.HasText("立即恢复")
	})

	// Recover openai model immediately.
	syncClick(t, view, "立即恢复 GPT-4o Mini · OpenAI")
	waitFor(t, view, "openai cooldown cleared", func() bool {
		return !view.HasText("GPT-4o Mini · OpenAI") && view.HasText("DeepSeek Chat · DeepSeek")
	})

	// Recover deepseek model too -> banner disappears completely.
	syncClick(t, view, "立即恢复 DeepSeek Chat · DeepSeek")
	waitFor(t, view, "all cooldowns cleared", func() bool {
		return !view.HasText("DeepSeek Chat · DeepSeek") && !view.HasText("立即恢复")
	})

	assertNoReactiveBugs(t, view)
}

func TestSettingsFallbackScreenshots(t *testing.T) {
	const shotDir = "/tmp/llm-fallback-v2-shots"
	catalog := sampleFallbackCodexCatalog()

	// 1. Light · ZH · Primary Codex + Codex fallback (distinct model & effort) + DeepSeek fallback (1040px)
	{
		ctrl := newFakeController(true)
		ctrl.snap.Settings.Language = domain.LanguageChinese
		ctrl.snap.Settings.Theme = domain.ThemeLight
		ctrl.snap.Settings.AutoPolish = true
		ctrl.snap.Settings.LLM = domain.LLMConfig{
			Provider: string(domain.LLMCodex),
			Fallbacks: []domain.LLMConfig{
				{Provider: string(domain.LLMCodex), Model: "gpt-5.4-mini", ReasoningEffort: "low"},
				{Provider: "deepseek", BaseURL: "https://api.deepseek.com/v1", Model: "deepseek-chat", CredentialKey: "llm.deepseek"},
			},
		}
		ctrl.secrets["llm.deepseek"] = []byte("sk-deepseek")
		opts := newTestOptions(ctrl, PagePolish, nil)
		opts.CodexAvailable = func() bool { return true }
		opts.CodexCatalog = func(context.Context) (codexrpc.ModelCatalog, error) { return catalog, nil }
		view := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 1040, 1280)
		waitFor(t, view, "codex primary + codex fallback light zh", func() bool {
			return view.HasText("已自动选用 GPT-6 Luna · 同应用持续复用上下文") &&
				view.HasText("GPT-5.4 Mini") &&
				view.HasText("DeepSeek")
		})
		view.Advance(150 * time.Millisecond)
		saveUITestPNG(t, view, shotDir, "01-codex-primary-with-codex-fallback-light-zh.png")
		assertNoReactiveBugs(t, view)
	}

	// 2. Dark · ZH · Third-party primary + active cooldown + Codex fallback (explicit model & effort) + Custom (1040px)
	{
		base := newFakeController(true)
		base.snap.Settings.Language = domain.LanguageChinese
		base.snap.Settings.Theme = domain.ThemeDark
		base.snap.Settings.AutoPolish = true
		base.snap.Settings.LLM = domain.LLMConfig{
			Provider:                "openai",
			BaseURL:                 "https://api.openai.com/v1",
			Model:                   "gpt-4.1-mini",
			CredentialKey:           "llm.api_key",
			FallbackCooldownSeconds: 300,
			Fallbacks: []domain.LLMConfig{
				{Provider: string(domain.LLMCodex), Model: "gpt-5.4", ReasoningEffort: "medium"},
				{Provider: "deepseek", BaseURL: "https://api.deepseek.com/v1", Model: "deepseek-chat", CredentialKey: "llm.deepseek"},
				{Provider: "custom", BaseURL: "https://llm.example.com/v1", Model: "qwen-plus", CredentialKey: "llm.fallback.4"},
			},
		}
		base.secrets["llm.api_key"] = []byte("sk-primary")
		base.secrets["llm.deepseek"] = []byte("sk-deepseek")
		ctrl := &cooldownFakeController{
			fakeController: base,
			cooldowns: []domain.LLMModelCooldown{
				{
					Key:       "openai|https://api.openai.com/v1|gpt-4.1-mini",
					Provider:  "openai",
					BaseURL:   "https://api.openai.com/v1",
					Model:     "gpt-4.1-mini",
					Until:     time.Now().Add(42 * time.Second),
					Remaining: 42 * time.Second,
					FromAPI:   true,
					Reason:    "rate_limited",
				},
			},
		}
		opts := newTestOptions(base, PagePolish, nil)
		opts.CodexAvailable = func() bool { return true }
		opts.CodexCatalog = func(context.Context) (codexrpc.ModelCatalog, error) { return catalog, nil }
		view := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 1040, 1140)
		waitFor(t, view, "third-party primary + codex fallback dark zh", func() bool {
			return view.HasText("API 限流") && view.HasText("GPT-5.4") && view.HasText("#4")
		})
		view.Advance(150 * time.Millisecond)
		saveUITestPNG(t, view, shotDir, "02-thirdparty-primary-with-codex-fallback-dark-zh.png")
		assertNoReactiveBugs(t, view)
	}

	// 3. Light · ZH · Narrow 760px window (verify aiFallbackDesc wraps cleanly with zero horizontal clipping)
	{
		ctrl := newFakeController(true)
		ctrl.snap.Settings.Language = domain.LanguageChinese
		ctrl.snap.Settings.Theme = domain.ThemeLight
		ctrl.snap.Settings.AutoPolish = true
		ctrl.snap.Settings.LLM = domain.LLMConfig{
			Provider: string(domain.LLMCodex),
			Fallbacks: []domain.LLMConfig{
				{Provider: string(domain.LLMCodex), Model: "gpt-5.4-mini", ReasoningEffort: "low"},
				{Provider: "openai", BaseURL: "https://api.openai.com/v1", Model: "gpt-4o-mini", CredentialKey: "llm.openai"},
			},
		}
		ctrl.secrets["llm.openai"] = []byte("sk-openai")
		opts := newTestOptions(ctrl, PagePolish, nil)
		opts.CodexAvailable = func() bool { return true }
		opts.CodexCatalog = func(context.Context) (codexrpc.ModelCatalog, error) { return catalog, nil }
		view := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 760, 1020)
		waitFor(t, view, "narrow 760 light zh", func() bool {
			return view.HasText("备选模型与故障切换") && view.HasText("GPT-5.4 Mini") && view.HasText("OpenAI")
		})
		view.Advance(150 * time.Millisecond)
		saveUITestPNG(t, view, shotDir, "03-narrow-760-light-zh.png")
		assertNoReactiveBugs(t, view)
	}

	// 4. Dark · EN · Narrow 760px window (verify English description and Codex fallback wrap cleanly)
	{
		ctrl := newFakeController(true)
		ctrl.snap.Settings.Language = domain.LanguageEnglish
		ctrl.snap.Settings.Theme = domain.ThemeDark
		ctrl.snap.Settings.AutoPolish = true
		ctrl.snap.Settings.LLM = domain.LLMConfig{
			Provider:                "openai",
			BaseURL:                 "https://api.openai.com/v1",
			Model:                   "gpt-4.1-mini",
			CredentialKey:           "llm.api_key",
			FallbackCooldownSeconds: 180,
			Fallbacks: []domain.LLMConfig{
				{Provider: string(domain.LLMCodex), Model: "gpt-5.4-mini", ReasoningEffort: "low"},
				{Provider: "deepseek", BaseURL: "https://api.deepseek.com/v1", Model: "deepseek-chat", CredentialKey: "llm.deepseek"},
			},
		}
		ctrl.secrets["llm.api_key"] = []byte("sk-primary")
		ctrl.secrets["llm.deepseek"] = []byte("sk-deepseek")
		opts := newTestOptions(ctrl, PagePolish, nil)
		opts.CodexAvailable = func() bool { return true }
		opts.CodexCatalog = func(context.Context) (codexrpc.ModelCatalog, error) { return catalog, nil }
		view := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 760, 1280)
		waitFor(t, view, "narrow 760 dark en", func() bool {
			return view.HasText("Fallback Models") && view.HasText("GPT-5.4 Mini") && view.HasText("DeepSeek")
		})
		view.Advance(150 * time.Millisecond)
		saveUITestPNG(t, view, shotDir, "04-narrow-760-dark-en.png")
		assertNoReactiveBugs(t, view)
	}

	// 5. Dark · ZH · Codex missing amber warning in fallback slot (900px)
	{
		ctrl := newFakeController(true)
		ctrl.snap.Settings.Language = domain.LanguageChinese
		ctrl.snap.Settings.Theme = domain.ThemeDark
		ctrl.snap.Settings.AutoPolish = true
		ctrl.snap.Settings.LLM = domain.LLMConfig{
			Provider:      "openai",
			BaseURL:       "https://api.openai.com/v1",
			Model:         "gpt-4.1-mini",
			CredentialKey: "llm.api_key",
			Fallbacks: []domain.LLMConfig{
				{Provider: string(domain.LLMCodex), Model: "gpt-5.4-mini"},
			},
		}
		ctrl.secrets["llm.api_key"] = []byte("sk-primary")
		opts := newTestOptions(ctrl, PagePolish, nil)
		opts.CodexAvailable = func() bool { return false }
		view := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 900, 880)
		waitFor(t, view, "codex missing fallback dark zh", func() bool {
			return view.HasText("Codex（未安装）") && view.HasText("未检测到本机 Codex，该备选暂不可用。")
		})
		view.Advance(150 * time.Millisecond)
		saveUITestPNG(t, view, shotDir, "05-codex-missing-fallback-dark-zh.png")
		assertNoReactiveBugs(t, view)
	}
}

func TestAIFallbackI18nKeysPresent(t *testing.T) {
	keys := []string{
		"settings.aiFallbackTitle",
		"settings.aiFallbackDesc",
		"settings.aiFallbackCooldownLabel",
		"settings.aiFallbackCooldown1m",
		"settings.aiFallbackCooldown3m",
		"settings.aiFallbackCooldown5m",
		"settings.aiFallbackCooldown15m",
		"settings.aiFallbackAdd",
		"settings.aiFallbackMaxHint",
		"settings.aiFallbackMoveUp",
		"settings.aiFallbackMoveDown",
		"settings.aiFallbackRemove",
		"settings.aiFallbackProviderLabel",
		"settings.aiFallbackModelLabel",
		"settings.aiFallbackEffortLabel",
		"settings.aiFallbackBaseURLLabel",
		"settings.aiFallbackAPIKeyLabel",
		"settings.aiFallbackModelPlaceholder",
		"settings.aiFallbackCodexAuto",
		"settings.aiFallbackCodexMissing",
		"settings.aiFallbackCodexNoKey",
		"settings.aiFallbackOmlxHint",
		"settings.aiFallbackKeySaved",
		"settings.aiFallbackKeyChange",
		"settings.aiFallbackKeySave",
		"settings.aiFallbackKeyPlaceholder",
		"settings.aiFallbackCooldownActive",
		"settings.aiFallbackSourceAPI",
		"settings.aiFallbackSourceDefault",
		"settings.aiFallbackRecoverNow",
		"settings.aiFallbackDurationSeconds",
		"settings.aiFallbackDurationMinutes",
		"settings.aiFallbackDurationMinutesExact",
		"settings.aiFallbackDurationHours",
		"settings.llmCodexChangeModel",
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

package ui

import (
	"sync"
	"testing"
	"time"

	mygoui "github.com/egoist/mygo/ui"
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

func TestSettingsFallbackAddReorderRemoveAndSave(t *testing.T) {
	ctrl := newFakeController(true)
	ctrl.snap.Settings.Language = domain.LanguageChinese
	ctrl.snap.Settings.Theme = domain.ThemeLight
	ctrl.snap.Settings.AutoPolish = true
	ctrl.snap.Settings.LLM = domain.LLMConfig{
		Provider:      "openai",
		BaseURL:       "https://api.openai.com/v1",
		Model:         "gpt-4o-mini",
		CredentialKey: "llm.api_key",
	}
	ctrl.secrets["llm.api_key"] = []byte("sk-primary")
	ctrl.secrets["llm.deepseek"] = []byte("sk-deepseek")

	opts := newTestOptions(ctrl, PagePolish, nil)
	opts.CodexAvailable = func() bool { return true }
	view := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 1040, 960)
	waitFor(t, view, "fallback section ready", func() bool {
		return view.HasText("备选模型与故障切换") && view.HasText("+ 添加备选模型")
	})

	// Change default cooldown to 3 min.
	syncClick(t, view, "默认冷却")
	syncClick(t, view, "3 分钟")

	// Add 2 fallbacks: #2 defaults to DeepSeek, #3 defaults to OpenRouter.
	syncClick(t, view, "+ 添加备选模型")
	waitFor(t, view, "fallback #2 added", func() bool {
		return view.HasText("#2") && view.HasText("DeepSeek") && view.HasText("密钥已存入钥匙串")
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
			llmCfg.Fallbacks[0].Provider == "openrouter" &&
			llmCfg.Fallbacks[1].Provider == "deepseek"
	})

	// Move #2 down back to #3, then remove #3.
	syncClick(t, view, "下移备选 #2")
	syncClick(t, view, "移除备选 #3")
	syncClick(t, view, "保存设置")
	waitFor(t, view, "fallback removed and saved", func() bool {
		llmCfg := ctrl.Snapshot().Settings.LLM
		return len(llmCfg.Fallbacks) == 1 && llmCfg.Fallbacks[0].Provider == "deepseek"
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
	const shotDir = "/tmp/llm-fallback-shots"

	// 1. Light · ZH · Empty fallback state (clean & restrained)
	{
		ctrl := newFakeController(true)
		ctrl.snap.Settings.Language = domain.LanguageChinese
		ctrl.snap.Settings.Theme = domain.ThemeLight
		ctrl.snap.Settings.AutoPolish = true
		ctrl.snap.Settings.LLM = domain.LLMConfig{
			Provider:      "openai",
			BaseURL:       "https://api.openai.com/v1",
			Model:         "gpt-4o-mini",
			CredentialKey: "llm.api_key",
		}
		ctrl.secrets["llm.api_key"] = []byte("sk-primary")
		opts := newTestOptions(ctrl, PagePolish, nil)
		opts.CodexAvailable = func() bool { return true }
		view := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 1040, 880)
		waitFor(t, view, "empty fallback light zh", func() bool {
			return view.HasText("备选模型与故障切换") && view.HasText("+ 添加备选模型")
		})
		view.Advance(150 * time.Millisecond)
		saveUITestPNG(t, view, shotDir, "01-fallback-empty-light-zh.png")
		assertNoReactiveBugs(t, view)
	}

	// 2. Light · ZH · Configured fallbacks + active cooldown banner
	{
		base := newFakeController(true)
		base.snap.Settings.Language = domain.LanguageChinese
		base.snap.Settings.Theme = domain.ThemeLight
		base.snap.Settings.AutoPolish = true
		base.snap.Settings.LLM = domain.LLMConfig{
			Provider:                "openai",
			BaseURL:                 "https://api.openai.com/v1",
			Model:                   "gpt-4.1-mini",
			CredentialKey:           "llm.api_key",
			FallbackCooldownSeconds: 300,
			Fallbacks: []domain.LLMConfig{
				{Provider: "deepseek", BaseURL: "https://api.deepseek.com/v1", Model: "deepseek-chat", CredentialKey: "llm.deepseek"},
				{Provider: "gemini", BaseURL: "https://generativelanguage.googleapis.com/v1beta/openai", Model: "gemini-2.5-flash", CredentialKey: "llm.gemini"},
				{Provider: "omlx", Model: "Qwen3.5-4B"},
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
		view := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 1040, 1080)
		waitFor(t, view, "configured fallback light zh", func() bool {
			return view.HasText("API 限流") && view.HasText("#4") && view.HasText("密钥已存入钥匙串")
		})
		view.Advance(150 * time.Millisecond)
		saveUITestPNG(t, view, shotDir, "02-fallback-active-light-zh.png")
		assertNoReactiveBugs(t, view)
	}

	// 3. Dark · ZH · Configured fallbacks + active cooldown banner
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
				{Provider: "deepseek", BaseURL: "https://api.deepseek.com/v1", Model: "deepseek-chat", CredentialKey: "llm.deepseek"},
				{Provider: "codex"},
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
				{
					Key:       "deepseek|https://api.deepseek.com/v1|deepseek-chat",
					Provider:  "deepseek",
					BaseURL:   "https://api.deepseek.com/v1",
					Model:     "deepseek-chat",
					Until:     time.Now().Add(4*time.Minute + 15*time.Second),
					Remaining: 4*time.Minute + 15*time.Second,
					FromAPI:   false,
					Reason:    "server_error",
				},
			},
		}
		opts := newTestOptions(base, PagePolish, nil)
		opts.CodexAvailable = func() bool { return true }
		view := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 1040, 1120)
		waitFor(t, view, "configured fallback dark zh", func() bool {
			return view.HasText("API 限流") && view.HasText("默认冷却") && view.HasText("#4")
		})
		view.Advance(150 * time.Millisecond)
		saveUITestPNG(t, view, shotDir, "03-fallback-active-dark-zh.png")
		assertNoReactiveBugs(t, view)
	}

	// 4. Light · EN · Configured fallbacks + cooldown banner (verify English no overflow)
	{
		base := newFakeController(true)
		base.snap.Settings.Language = domain.LanguageEnglish
		base.snap.Settings.Theme = domain.ThemeLight
		base.snap.Settings.AutoPolish = true
		base.snap.Settings.LLM = domain.LLMConfig{
			Provider:                "openai",
			BaseURL:                 "https://api.openai.com/v1",
			Model:                   "gpt-4.1-mini",
			CredentialKey:           "llm.api_key",
			FallbackCooldownSeconds: 180,
			Fallbacks: []domain.LLMConfig{
				{Provider: "deepseek", BaseURL: "https://api.deepseek.com/v1", Model: "deepseek-chat", CredentialKey: "llm.deepseek"},
				{Provider: "gemini", BaseURL: "https://generativelanguage.googleapis.com/v1beta/openai", Model: "gemini-2.5-flash", CredentialKey: "llm.gemini"},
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
					Until:     time.Now().Add(45 * time.Second),
					Remaining: 45 * time.Second,
					FromAPI:   true,
					Reason:    "rate_limited",
				},
			},
		}
		opts := newTestOptions(base, PagePolish, nil)
		opts.CodexAvailable = func() bool { return true }
		view := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 1040, 1020)
		waitFor(t, view, "configured fallback light en", func() bool {
			return view.HasText("Fallback Models") && view.HasText("API limit") && view.HasText("Recover now")
		})
		view.Advance(150 * time.Millisecond)
		saveUITestPNG(t, view, shotDir, "04-fallback-active-light-en.png")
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
		"settings.aiFallbackBaseURLLabel",
		"settings.aiFallbackAPIKeyLabel",
		"settings.aiFallbackModelPlaceholder",
		"settings.aiFallbackCodexAuto",
		"settings.aiFallbackCodexMissing",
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

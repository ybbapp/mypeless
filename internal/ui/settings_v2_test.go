package ui

import (
	"context"
	"strings"
	"sync"
	"testing"

	mygoui "github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/agentcli"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
	"github.com/ybbapp/mypeless/internal/profile"
	"github.com/ybbapp/mypeless/internal/stt"
)

type fakeProfileService struct {
	mu          sync.Mutex
	dir         string
	summary     profile.Summary
	openCalls   int
	reloadCalls int
}

func (f *fakeProfileService) Dir() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.dir
}

func (f *fakeProfileService) OpenDir() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.openCalls++
	return nil
}

func (f *fakeProfileService) Summary() profile.Summary {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.summary
}

func (f *fakeProfileService) Reload() (profile.Summary, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reloadCalls++
	return f.summary, nil
}

func (f *fakeProfileService) AgentMaintenancePrompt(lang domain.Language) string {
	return profile.AgentMaintenancePrompt(lang)
}

type fakeAgentCLIService struct {
	mu          sync.Mutex
	detection   agentcli.Detection
	launchRes   agentcli.LaunchResult
	detectCalls []domain.AgentCLIConfig
	launchCalls []struct {
		cfg domain.AgentCLIConfig
		req agentcli.LaunchRequest
	}
}

func (f *fakeAgentCLIService) Detect(cfg domain.AgentCLIConfig) agentcli.Detection {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.detectCalls = append(f.detectCalls, cfg)
	return f.detection
}

func (f *fakeAgentCLIService) Launch(_ context.Context, cfg domain.AgentCLIConfig, req agentcli.LaunchRequest) agentcli.LaunchResult {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.launchCalls = append(f.launchCalls, struct {
		cfg domain.AgentCLIConfig
		req agentcli.LaunchRequest
	}{cfg: cfg, req: req})
	return f.launchRes
}

func TestSettingsV2FourTabsLayoutAndCrossNavigation(t *testing.T) {
	ctrl := newFakeController(true)
	ctrl.snap.Settings.Language = domain.LanguageChinese
	ctrl.snap.Settings.AutoPolish = true
	ctrl.snap.Settings.STT = domain.STTConfig{
		Provider: domain.STTOMLX,
		OMLXMode: "managed",
		Model:    "Qwen3-ASR-1.7B-4bit",
	}
	ctrl.snap.Settings.LLM = domain.LLMConfig{
		Provider: "deepseek",
		BaseURL:  "https://api.deepseek.com/v1",
		Model:    "deepseek-chat",
	}

	mc := stt.OMLXManagedConfig{Port: 18765, APIKey: "k-1234", ModelDir: "/Users/tester/.omlx/models", IdleTimeoutSeconds: 60, AutoStart: true}
	omlx := &fakeOMLXService{
		managedCfg: mc,
		status: stt.OMLXStatus{
			SupportedPlatform: true,
			Installed:         true,
			CLIPath:           "/Applications/oMLX.app/Contents/MacOS/omlx-cli",
			ManagedRunning:    true,
			ManagedPID:        10001,
			ManagedBaseURL:    "http://127.0.0.1:18765/v1",
			ManagedConfig:     mc,
			Running:           true,
			BaseURL:           "http://127.0.0.1:18765/v1",
			STTModels: []stt.OMLXModelInfo{
				{ID: "Qwen3-ASR-1.7B-4bit", ModelType: "audio_stt", Loaded: true, SizeBytes: 1610612736},
			},
			AllModels: []stt.OMLXModelInfo{
				{ID: "Qwen3-ASR-1.7B-4bit", ModelType: "audio_stt", Loaded: true, SizeBytes: 1610612736},
				{ID: "Qwen3.5-4B-MLX-4bit", ModelType: "llm", Loaded: false, SizeBytes: 2684354560},
			},
		},
	}
	prof := &fakeProfileService{
		dir: "/Users/tester/.mypeless",
		summary: profile.Summary{
			Dir:             "/Users/tester/.mypeless",
			PolishActive:    true,
			PolishRuleLines: 4,
			PinnedCount:     3,
			CorrectionCount: 2,
			LearnedCount:    5,
			SceneFiles:      []string{"email.md", "code_comment.md"},
		},
	}
	agentSvc := &fakeAgentCLIService{
		detection: agentcli.Detection{
			Active: &agentcli.DetectedAgent{Provider: "pi", Name: "Pi (pi)", Path: "/opt/homebrew/bin/pi", Installed: true},
		},
		launchRes: agentcli.LaunchResult{Launched: true, AgentProvider: "pi", Terminal: "herdr"},
	}

	var clip []string
	opts := newTestOptions(ctrl, PageSettings, &clip)
	opts.OMLX = omlx
	opts.Profile = prof
	opts.AgentCLI = agentSvc

	tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 1060, 2200)

	// 1. Tab 0 shows all 4 new tab titles, Speech-to-Text, AI Polish behavior, and Markdown Rules & Vocabulary summary.
	waitFor(t, tt, "Tab 0 v2 cards ready", func() bool {
		return tt.HasText("语音识别") &&
			tt.HasText("AI 配置") &&
			tt.HasText("按键与权限") &&
			tt.HasText("iCloud 同步") &&
			tt.HasText("语音转文字") &&
			tt.HasText("● 本地 AI 就绪 :18765") &&
			tt.HasText("DeepSeek · deepseek-chat") &&
			tt.HasText("更换 / 配置 →") &&
			tt.HasText("规则与词库") &&
			tt.HasText("润色规则已生效 · 固定 3 词 · 纠错 2 条 · 候选 5 词 · 2 个场景") &&
			tt.HasText("启动 Agent 维护")
	})

	// Copy maintenance prompt & Reload on Tab 0.
	if err := tt.Click("复制指令"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "maintenance prompt copied", func() bool {
		return len(clip) > 0 && strings.Contains(clip[len(clip)-1], "AGENTS.md")
	})
	if err := tt.Click("重载"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "profile reloaded", func() bool {
		prof.mu.Lock()
		defer prof.mu.Unlock()
		return prof.reloadCalls == 1
	})

	// 2. Click "更换 / 配置 →" -> jumps to Tab 1 AI Config.
	if err := tt.Click("更换 / 配置 →"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "Tab 1 AI Config ready", func() bool {
		return tt.HasText("本地 AI 引擎 · oMLX") &&
			tt.HasText("语音模型（STT）") &&
			tt.HasText("对话 / 润色模型（LLM）") &&
			tt.HasText("Qwen3.5-4B-MLX-4bit") &&
			tt.HasText("设为润色") &&
			tt.HasText("润色模型服务") &&
			tt.HasText("本地 Agent CLI") &&
			tt.HasText("● 已就绪 · Pi (pi)") &&
			tt.HasText("▸ 云端语音识别密钥")
	})

	// Verify oMLX is the first LLM preset and does not need Base URL or API key.
	presets := llmProviderPresets(domain.LanguageChinese)
	if len(presets) == 0 || presets[0].ID != "omlx" || presets[0].Label != "oMLX（本地 AI）" {
		t.Fatalf("expected oMLX as first LLM preset, got %+v", presets)
	}
	if llmPresetNeedsBaseURL("omlx") || llmPresetNeedsAPIKey("omlx") {
		t.Fatalf("expected oMLX LLM preset to require neither BaseURL nor APIKey")
	}

	// Verify Pi (pi) is present in Agent CLI options.
	foundPi := false
	for _, opt := range agentCLIProviderOptions(domain.LanguageChinese) {
		if opt.Value == "pi" && opt.Label == "Pi (pi)" {
			foundPi = true
			break
		}
	}
	if !foundPi {
		t.Fatalf("expected Pi (pi) in agentCLIProviderOptions")
	}

	// 3. Click "设为润色" on Qwen3.5-4B-MLX-4bit -> sets LLM to omlx + Qwen3.5-4B-MLX-4bit, shows oMLX LLM tip, hides API Key.
	if err := tt.Click("Use LLM Qwen3.5-4B-MLX-4bit"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "oMLX polish model applied and synced to Card 2", func() bool {
		saved := ctrl.Snapshot().Settings.LLM
		return saved.Provider == "omlx" &&
			saved.Model == "Qwen3.5-4B-MLX-4bit" &&
			tt.HasText("✓ 润色中") &&
			tt.HasText("实测建议 ≥ 4B 本地模型") &&
			!tt.HasText("Save LLM Key")
	})

	// 4. Switch back to Tab 0 -> Current polish service reflects oMLX（本地 AI）· Qwen3.5-4B-MLX-4bit.
	if err := tt.Click("语音识别"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "Tab 0 reflects oMLX polish service", func() bool {
		return tt.HasText("oMLX（本地 AI）· Qwen3.5-4B-MLX-4bit")
	})
	assertNoReactiveBugs(t, tt)
}

func TestSettingsV2SenseVoiceLocalLLMPitfallWarning(t *testing.T) {
	ctrl := newFakeController(true)
	ctrl.snap.Settings.Language = domain.LanguageChinese
	ctrl.snap.Settings.AutoPolish = true
	ctrl.snap.Settings.STT = domain.STTConfig{
		Provider: domain.STTOMLX,
		OMLXMode: "managed",
		Model:    "Qwen3-ASR-1.7B-4bit",
	}
	ctrl.snap.Settings.LLM = domain.LLMConfig{
		Provider: "omlx",
		Model:    "Qwen3.5-4B-MLX-4bit",
	}

	mc := stt.OMLXManagedConfig{Port: 18765, ModelDir: "/Users/tester/.omlx/models", IdleTimeoutSeconds: 60, AutoStart: true}
	omlx := &fakeOMLXService{
		managedCfg: mc,
		status: stt.OMLXStatus{
			SupportedPlatform: true,
			Installed:         true,
			CLIPath:           "/Applications/oMLX.app/Contents/MacOS/omlx-cli",
			ManagedRunning:    true,
			ManagedBaseURL:    "http://127.0.0.1:18765/v1",
			ManagedConfig:     mc,
			Running:           true,
			STTModels: []stt.OMLXModelInfo{
				{ID: "Qwen3-ASR-1.7B-4bit", ModelType: "audio_stt"},
				{ID: "SenseVoiceSmall", ModelType: "audio_stt"},
			},
		},
	}

	opts := newTestOptions(ctrl, PageSettings, nil)
	opts.OMLX = omlx
	tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 1040, 1800)

	// Not shown when using Qwen3-ASR 1.7B.
	waitFor(t, tt, "tab 0 loaded without SenseVoice warning", func() bool {
		return tt.HasText("Qwen3-ASR 1.7B") && tt.HasText("oMLX（本地 AI）· Qwen3.5-4B-MLX-4bit")
	})
	if tt.HasText("SenseVoiceSmall 不自带标点，本地小模型润色易漂移或代答") {
		t.Fatalf("expected SenseVoice warning to be hidden when using Qwen3-ASR 1.7B")
	}

	// Switch STT to SenseVoiceSmall -> pitfall warning appears immediately.
	if err := tt.Click("Use SenseVoiceSmall"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "SenseVoice + local oMLX pitfall warning shown", func() bool {
		return tt.HasText("SenseVoiceSmall 不自带标点，本地小模型润色易漂移或代答")
	})

	// Switch LLM to cloud DeepSeek -> pitfall warning disappears.
	ctrl.mu.Lock()
	ctrl.snap.Settings.LLM = domain.LLMConfig{Provider: "deepseek", BaseURL: "https://api.deepseek.com/v1", Model: "deepseek-chat"}
	ctrl.publishLocked(false)
	ctrl.mu.Unlock()
	waitFor(t, tt, "warning disappears with cloud LLM", func() bool {
		return tt.HasText("DeepSeek · deepseek-chat") && !tt.HasText("SenseVoiceSmall 不自带标点，本地小模型润色易漂移或代答")
	})
	assertNoReactiveBugs(t, tt)
}

func TestSettingsV2AgentCLIZeroErrorAndGracefulFallback(t *testing.T) {
	// Case 1: No local Agent CLI installed -> neutral status, Launch Agent Maintenance gracefully copies prompt + opens dir.
	{
		ctrl := newFakeController(true)
		ctrl.snap.Settings.Language = domain.LanguageChinese
		prof := &fakeProfileService{
			dir: "/Users/tester/.mypeless",
			summary: profile.Summary{
				Dir:          "/Users/tester/.mypeless",
				PolishActive: true,
			},
		}
		agentSvc := &fakeAgentCLIService{
			detection: agentcli.Detection{Active: nil},
			launchRes: agentcli.LaunchResult{Launched: false, FallbackCopy: true, Reason: "not_installed"},
		}
		var clip []string
		var clipMu sync.Mutex
		opts := newTestOptions(ctrl, PageSettings, nil)
		opts.Profile = prof
		opts.AgentCLI = agentSvc
		opts.ClipboardWriter = func(s string) {
			clipMu.Lock()
			clip = append(clip, s)
			clipMu.Unlock()
		}
		tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 1040, 1800)

		waitFor(t, tt, "launch agent maintenance button ready", func() bool {
			return tt.HasText("启动 Agent 维护")
		})
		if err := tt.Click("启动 Agent 维护"); err != nil {
			t.Fatal(err)
		}
		waitFor(t, tt, "graceful fallback copy + open dir + neutral toast", func() bool {
			clipMu.Lock()
			copied := len(clip) > 0 && strings.Contains(clip[len(clip)-1], "AGENTS.md")
			clipMu.Unlock()
			prof.mu.Lock()
			opened := prof.openCalls == 1
			prof.mu.Unlock()
			return copied && opened && tt.HasText("未检测到本地 Agent CLI，已复制维护指令并打开目录。")
		})

		// Switch to Tab 1 -> neutral "未检测到" badge, never an error.
		if err := tt.Click("AI 配置"); err != nil {
			t.Fatal(err)
		}
		waitFor(t, tt, "agent CLI shows neutral not detected", func() bool {
			return tt.HasText("本地 Agent CLI") && tt.HasText("未检测到")
		})
		assertNoReactiveBugs(t, tt)
	}

	// Case 2: Configured Agent CLI was uninstalled (MissingConfigured: true) -> gentle notice, never error; Test Launch copies prompt.
	{
		ctrl := newFakeController(true)
		ctrl.snap.Settings.Language = domain.LanguageChinese
		ctrl.snap.Settings.AgentCLI = domain.AgentCLIConfig{Provider: "pi", Terminal: "herdr"}
		agentSvc := &fakeAgentCLIService{
			detection: agentcli.Detection{
				Active:             nil,
				MissingConfigured:  true,
				ConfiguredProvider: "pi",
			},
			launchRes: agentcli.LaunchResult{Launched: false, FallbackCopy: true, Reason: "not_installed"},
		}
		var clip []string
		var clipMu sync.Mutex
		opts := newTestOptions(ctrl, PageSettings, nil)
		opts.AgentCLI = agentSvc
		opts.ClipboardWriter = func(s string) {
			clipMu.Lock()
			clip = append(clip, s)
			clipMu.Unlock()
		}
		tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 1040, 1800)

		if err := tt.Click("AI 配置"); err != nil {
			t.Fatal(err)
		}
		waitFor(t, tt, "missing configured shows gentle fallback notice", func() bool {
			return tt.HasText("已选工具未检测到（将自动复制指令）")
		})
		if err := tt.Click("测试启动"); err != nil {
			t.Fatal(err)
		}
		waitFor(t, tt, "test launch falls back to copy with gentle toast", func() bool {
			clipMu.Lock()
			copied := len(clip) > 0 && strings.Contains(clip[len(clip)-1], "Mypeless")
			clipMu.Unlock()
			return copied && tt.HasText("未检测到本地 Agent CLI，已复制指令到剪贴板。")
		})
		assertNoReactiveBugs(t, tt)
	}

	// Case 3: AgentCLI == nil -> Launch Agent Maintenance still copies prompt & opens dir gracefully.
	{
		ctrl := newFakeController(true)
		ctrl.snap.Settings.Language = domain.LanguageEnglish
		prof := &fakeProfileService{dir: "/Users/tester/.mypeless", summary: profile.Summary{Dir: "/Users/tester/.mypeless"}}
		var clip []string
		var clipMu sync.Mutex
		opts := newTestOptions(ctrl, PageSettings, nil)
		opts.Profile = prof
		opts.AgentCLI = nil
		opts.ClipboardWriter = func(s string) {
			clipMu.Lock()
			clip = append(clip, s)
			clipMu.Unlock()
		}
		tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 1040, 1800)
		waitFor(t, tt, "english launch agent button", func() bool {
			return tt.HasText("Launch Agent Maintenance")
		})
		if err := tt.Click("Launch Agent Maintenance"); err != nil {
			t.Fatal(err)
		}
		waitFor(t, tt, "nil agent service falls back gracefully", func() bool {
			clipMu.Lock()
			copied := len(clip) > 0 && strings.Contains(clip[len(clip)-1], "AGENTS.md")
			clipMu.Unlock()
			prof.mu.Lock()
			opened := prof.openCalls == 1
			prof.mu.Unlock()
			return copied && opened && tt.HasText("No local Agent CLI detected. Copied maintenance prompt and opened folder.")
		})
		assertNoReactiveBugs(t, tt)
	}
}

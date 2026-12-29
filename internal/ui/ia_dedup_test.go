package ui

import (
	"context"
	"os"
	"testing"
	"time"

	mygoui "github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/agentcli"
	"github.com/ybbapp/mypeless/internal/codexrpc"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
	"github.com/ybbapp/mypeless/internal/phonemic"
	"github.com/ybbapp/mypeless/internal/profile"
	"github.com/ybbapp/mypeless/internal/stt"
	"github.com/ybbapp/mypeless/internal/ui/overlay"
	"github.com/ybbapp/mypeless/internal/updater"
)

func TestIADedupSidebarTopBarAndSubpages(t *testing.T) {
	base := newFakeController(true)
	base.snap.Settings.Language = domain.LanguageChinese
	base.snap.Settings.AutoPolish = true
	base.history = []domain.HistoryEntry{
		{
			ID:        1,
			RawText:       "明天把 Mac 端主窗口的侧边栏整理一下",
			ProcessedText: "明天把 Mac 端主窗口的侧边栏整理一下。",
			AudioPath: "/tmp/sample.wav",
			AppName:   "Herdr",
			Provider:  domain.STTSGLangOmni,
			Duration:  6 * time.Second,
			CreatedAt: time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC),
		},
	}
	ctrl := &vocabController{
		fakeController: base,
		words: []domain.VocabularyWord{
			{Text: "Mypeless", Pinned: true},
			{Text: "sglang-omni", Card: domain.VocabCardYellow},
			{Text: "purego", Card: domain.VocabCardYellow},
		},
	}
	nav := &Navigator{}
	player := &fakeHistoryAudioPlayer{}
	phone := newCombinedPairPhoneService(domain.PhoneMicState{
		HostName:  "mac.local",
		LocalIPs:  []string{"192.168.1.10"},
		Connected: true,
		DeviceID:  "iphone-16",
		PeerIP:    "192.168.1.88",
		Route:     "lan",
	})
	phone.setDevices([]phonemic.Device{{DeviceID: "iphone-16", DeviceName: "Evlic 的 iPhone", Status: phonemic.Approved, Connected: true}})
	presenter := overlay.NewAgentPresenter()

	opts := newTestOptions(base, PageHome, nil)
	opts.Navigator = nav
	opts.PhoneMic = phone
	opts.HistoryAudioPlayer = player
	opts.AgentPresenter = presenter
	opts.AgentCLI = &fakeAgentCLIService{}
	opts.Profile = &fakeProfileService{
		dir: "/Users/tester/.mypeless",
		summary: profile.Summary{
			Dir:          "/Users/tester/.mypeless",
			PolishActive: true,
			PinnedCount:  3,
		},
	}

	tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 1080, 780)

	// 1. Minimal 4-item sidebar, yellow-card count badge "2", no redundant group headers, no top-bar EN toggle, no giant phone mic card on Home.
	waitFor(t, tt, "home workbench ready", func() bool {
		return tt.HasText("首页") &&
			tt.HasText("词库与规则") &&
			tt.HasText("语音与模型") &&
			tt.HasText("系统与设备") &&
			tt.HasText("2") &&
			tt.HasText("Evlic 的 iPhone") &&
			tt.HasText("查看全部历史 & 用量 ›")
	})
	for _, forbidden := range []string{"日常使用", "个性化", "配置中心", "快捷键与系统", "词库与场景", "EN", "允许局域网手机遥控", "展开二维码"} {
		if tt.HasText(forbidden) {
			t.Fatalf("home should not show removed element %q; texts=%v", forbidden, tt.Texts())
		}
	}

	// 2. Home recent history supports one-click audio replay.
	syncClick(t, tt, "播放 1")
	waitFor(t, tt, "home audio replay started", func() bool {
		player.mu.Lock()
		defer player.mu.Unlock()
		return len(player.played) == 1 && player.played[0] == "/tmp/sample.wav"
	})

	// 3. All 4 Home tiles route accurately.
	syncClick(t, tt, "语音与润色")
	waitFor(t, tt, "tile 1 -> Voice & Models", func() bool {
		return tt.HasText("语音与润色") && tt.HasText("本地引擎与 Agent") && tt.HasText("API 供应商")
	})
	// Idle settings page top bar hides Start Recording and EN buttons.
	if tt.HasText("开始录音") || tt.HasText("EN") {
		t.Fatalf("idle settings top bar must hide recording and language buttons: %v", tt.Texts())
	}
	// Active dictation DOES surface Stop Recording in settings top bar.
	base.mu.Lock()
	base.snap.Capsule.Phase = domain.CapsuleListening
	base.publishLocked(false)
	base.mu.Unlock()
	waitFor(t, tt, "active dictation shows Stop Recording in settings top bar", func() bool {
		return tt.HasText("停止录音")
	})
	base.mu.Lock()
	base.snap.Capsule.Phase = domain.CapsuleIdle
	base.publishLocked(false)
	base.mu.Unlock()
	waitFor(t, tt, "idle settings top bar hides Stop Recording again", func() bool {
		return !tt.HasText("停止录音")
	})

	syncClick(t, tt, "首页")
	syncClick(t, tt, "AI 助手")
	waitFor(t, tt, "tile 2 -> AI Assistant subpage with back button", func() bool {
		return tt.HasText("‹ 首页") && tt.HasText("概览与记录") && tt.HasText("定时设置")
	})
	syncClick(t, tt, "返回首页")
	waitFor(t, tt, "returned to Home from AI Assistant", func() bool {
		return tt.HasText("查看全部历史 & 用量 ›")
	})

	syncClick(t, tt, "手机连接")
	waitFor(t, tt, "tile 3 -> System & Devices -> Devices & Sync phone panel", func() bool {
		return tt.HasText("多设备与同步") && tt.HasText("局域网手机麦") && tt.HasText("允许局域网手机遥控")
	})

	syncClick(t, tt, "首页")
	syncClick(t, tt, "词库与规则")
	waitFor(t, tt, "tile 4 -> Words & Rules", func() bool {
		return tt.HasText("热词词库") && tt.HasText("写作规则") && tt.HasText("Mypeless")
	})

	// 4. Tray / external Navigator jumps to History subpage with "‹ 首页" return.
	nav.Navigate(PageHistory)
	waitFor(t, tt, "navigator opened History subpage", func() bool {
		return tt.HasText("‹ 首页") && tt.HasText("转写记录") && tt.HasText("润色调用链路") && tt.HasText("用量统计")
	})
	// Clicking sidebar "首页" while on a Home subpage returns to Home.
	syncClick(t, tt, "首页")
	waitFor(t, tt, "sidebar Home click returned from History subpage", func() bool {
		return tt.HasText("查看全部历史 & 用量 ›") && !tt.HasText("‹ 首页")
	})

	assertNoReactiveBugs(t, tt)
}

func TestIADedupAllSevenDuplicatesEliminated(t *testing.T) {
	ctrl := newFakeController(true)
	ctrl.snap.Settings.Language = domain.LanguageChinese
	ctrl.snap.Settings.AutoPolish = true
	ctrl.snap.Settings.STT = domain.STTConfig{Provider: domain.STTSGLangOmni, Model: "Qwen3-ASR-1.7B-4bit"}
	ctrl.snap.Settings.LLM = domain.LLMConfig{Provider: string(domain.LLMCodex)}

	omni := newFakeOmniService(true, true)
	phone := newFakePhoneMicService(domain.PhoneMicState{
		HostName: "mac.local",
		LocalIPs: []string{"192.168.1.10"},
		Waiting:  true,
		Invite:   "https://mypeless.ybbapp.com/m#dedup",
		QR:       sampleTestQRMatrix(),
	})
	opts := newTestOptions(ctrl, PageSettings, nil)
	opts.Omni = omni
	opts.PhoneMic = phone
	opts.CodexAvailable = func() bool { return true }
	opts.CodexCatalog = func(context.Context) (codexrpc.ModelCatalog, error) {
		return codexrpc.ModelCatalog{
			Models:        []codexrpc.ModelOption{{ID: "gpt-6-luna", DisplayName: "GPT-6 Luna", SupportedEfforts: []string{"none", "low"}}},
			SelectedModel: "gpt-6-luna",
		}, nil
	}
	opts.AgentCLI = &fakeAgentCLIService{}
	opts.CLIExecutable = "/Applications/Mypeless.app/Contents/MacOS/Mypeless"
	opts.Profile = &fakeProfileService{dir: "/Users/tester/.mypeless", summary: profile.Summary{Dir: "/Users/tester/.mypeless", PolishActive: true}}
	opts.Updater = updater.NewManager(updater.Options{})
	opts.AppVersion = "0.3.202"

	tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 1080, 1600)

	// 1. Voice & Models -> Voice & Polish: NO AutoStopOnSilence, NO Phone Mic, NO Phone pairing banner; HAS Daily Budget.
	waitFor(t, tt, "Voice & Polish ready", func() bool {
		return tt.HasText("语音与润色") && tt.HasText("每日云端费用上限")
	})
	for _, dup := range []string{"说完停顿自动发送", "局域网手机麦", "手机局域网配对", "根据当前应用调整写作风格", "翻译目标语言"} {
		if tt.HasText(dup) {
			t.Fatalf("Voice & Polish must not contain deduplicated/relocated item %q", dup)
		}
	}

	// 2. Voice & Models -> Local Engine & Agent: NO duplicate STT language, NO duplicate Codex Model/Effort, NO "让 AI 检查配置".
	syncClick(t, tt, "本地引擎与 Agent")
	syncClick(t, tt, "Agent CLI 高级参数")
	waitFor(t, tt, "Local Engine & Agent ready", func() bool {
		return tt.HasText("Qwen3-ASR 1.7B · 4-bit") && tt.HasText("Codex CLI 已就绪")
	})
	for _, dup := range []string{"Local Codex 模型", "Local Codex 思考强度", "让 AI 检查配置"} {
		if _, found := tt.Find(dup); found {
			t.Fatalf("Local Engine & Agent must not contain duplicate %q", dup)
		}
	}
	if _, found := tt.Find("识别语言"); found {
		t.Fatalf("Local Engine & Agent must not contain duplicate STT recognition language selector")
	}

	// 3. Words & Rules -> Writing Rules: HAS writing context options + unique Rules & Vocabulary folder card.
	syncClick(t, tt, "词库与规则")
	syncClick(t, tt, "写作规则")
	waitFor(t, tt, "Writing Rules has writing context and profile dir", func() bool {
		return tt.HasText("写作上下文") &&
			tt.HasText("根据当前应用调整写作风格") &&
			tt.HasText("润色时附带当前选中文本") &&
			tt.HasText("自定义润色指令") &&
			tt.HasText("规则与词库")
	})

	// 4. AI Assistant -> Schedule: NO duplicate Rules & Vocabulary directory card.
	syncClick(t, tt, "首页")
	syncClick(t, tt, "AI 助手")
	syncClick(t, tt, "定时设置")
	waitFor(t, tt, "AI Assistant schedule tab ready", func() bool {
		return tt.HasText("自动定时维护") && tt.HasText("管理本地 Agent ›")
	})
	if tt.HasText("打开目录") || tt.HasText("重新加载") {
		t.Fatalf("AI Assistant Schedule tab must not duplicate Rules & Vocabulary directory card")
	}

	// 5. System & Devices -> all 3 tabs have clean ownership.
	syncClick(t, tt, "系统与设备")
	waitFor(t, tt, "Shortcuts & Output owns AutoStopOnSilence + Translation Target Language", func() bool {
		return tt.HasText("说完停顿自动发送") && tt.HasText("听写并翻译") && tt.HasText("翻译目标语言")
	})

	syncClick(t, tt, "多设备与同步")
	waitFor(t, tt, "Devices & Sync owns Phone Mic + iCloud + LAN Pairing + collapsed Advanced Services", func() bool {
		return tt.HasText("局域网手机麦") && tt.HasText("iCloud 同步") && tt.HasText("电脑间配置同步配对") && tt.HasText("高级系统服务 ▸")
	})

	syncClick(t, tt, "常规与权限")
	waitFor(t, tt, "General & Permissions owns Language + Audio + Permissions + About", func() bool {
		return tt.HasText("语言") && tt.HasText("简体中文") && tt.HasText("保留历史记录音频") && tt.HasText("系统权限") && tt.HasText("关于与版本更新")
	})

	assertNoReactiveBugs(t, tt)
}

func TestIADedupVisualScreenshots(t *testing.T) {
	dir := os.Getenv("MYPELESS_IA_SHOTS_DIR")
	if dir == "" {
		dir = t.TempDir()
	}

	makeSetup := func(dark bool, page Page) (*mygoui.Tester, *fakeController) {
		base := newFakeController(true)
		base.snap.Settings.Language = domain.LanguageChinese
		if dark {
			base.snap.Settings.Theme = domain.ThemeDark
		} else {
			base.snap.Settings.Theme = domain.ThemeLight
		}
		base.snap.Settings.AutoPolish = true
		base.snap.Settings.STT = domain.STTConfig{Provider: domain.STTSGLangOmni, Model: "Qwen3-ASR-1.7B-4bit"}
		base.snap.Settings.LLM = domain.LLMConfig{Provider: string(domain.LLMCodex)}
		base.snap.Settings.ProfileMaintenance = domain.ProfileMaintenanceConfig{Enabled: true, Interval: "daily", ScheduleTime: "22:00"}
		base.history = []domain.HistoryEntry{
			{
				ID:        1,
				RawText:       "帮我把今天的语音转写界面整理成四个侧边栏入口",
				ProcessedText: "帮我把今天的语音转写界面整理成四个侧边栏入口。",
				AudioPath: "/tmp/h1.wav",
				AppName:   "Herdr",
				Provider:  domain.STTSGLangOmni,
				Duration:  8 * time.Second,
				CreatedAt: time.Date(2026, 12, 29, 13, 40, 0, 0, time.UTC),
			},
			{
				ID:        2,
				RawText:       "确认一下本地模型和云端备用模型的切换逻辑",
				ProcessedText: "确认一下本地模型与云端备用模型的切换逻辑。",
				AppName:   "Cursor",
				Provider:  domain.STTAppleSpeech,
				Duration:  5 * time.Second,
				CreatedAt: time.Date(2026, 12, 29, 12, 15, 0, 0, time.UTC),
			},
		}
		ctrl := &vocabController{
			fakeController: base,
			words: []domain.VocabularyWord{
				{Text: "Mypeless", Pinned: true},
				{Text: "sglang-omni", Pinned: true},
				{Text: "purego", Card: domain.VocabCardYellow},
				{Text: "Keychain", Card: domain.VocabCardYellow},
			},
		}
		omni := newFakeOmniService(true, true)
		omni.status.State = stt.OmniStateRunning
		omni.status.Running = true
		phone := newCombinedPairPhoneService(domain.PhoneMicState{
			HostName:  "evlic-mbp.local",
			LocalIPs:  []string{"192.168.1.10"},
			Connected: true,
			DeviceID:  "iphone-16",
			PeerIP:    "192.168.1.88",
			Route:     "lan",
			Control:   true,
			Invite:    "https://mypeless.ybbapp.com/m#shot",
			QR:        sampleTestQRMatrix(),
		})
		phone.setDevices([]phonemic.Device{{DeviceID: "iphone-16", DeviceName: "Evlic 的 iPhone", Status: phonemic.Approved, Connected: true}})

		opts := newTestOptions(base, page, nil)
		opts.Omni = omni
		opts.PhoneMic = phone
		opts.HistoryAudioPlayer = &fakeHistoryAudioPlayer{}
		opts.CodexAvailable = func() bool { return true }
		opts.AgentCLI = &fakeAgentCLIService{
			detection: agentcli.Detection{
				Available: []agentcli.DetectedAgent{
					{Provider: "agy", Name: "Antigravity (agy)", Path: "/opt/homebrew/bin/agy", Installed: true},
					{Provider: "codex", Name: "Codex (codex)", Path: "/opt/homebrew/bin/codex", Installed: true},
				},
				Active: &agentcli.DetectedAgent{Provider: "agy", Name: "Antigravity (agy)", Installed: true},
			},
			history: []agentcli.MaintenanceRecord{
				{ID: "m1", Status: "succeeded", FinishedAt: time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC), WordsChanged: 4, RulesChanged: 1, ChangedFiles: []string{"vocabulary.md"}},
			},
		}
		opts.Profile = &fakeProfileService{
			dir: "/Users/tester/.mypeless",
			summary: profile.Summary{
				Dir:          "/Users/tester/.mypeless",
				PolishActive: true,
				GlobalPrompt: "保留原意，修正口误与标点。",
				PinnedCount:  154,
				LearnedCount: 150,
				CorrectionCount: 203,
				SceneFiles:   []string{"dev.md", "chat.md"},
			},
		}
		opts.Updater = updater.NewManager(updater.Options{})
		opts.AppVersion = "0.3.202"

		var tt *mygoui.Tester
		if dark {
			tt = mygoui.NewTesterWith(NewMainView(ctrl, &i18n.Translator{}, opts), 1080, 820, mygoui.TesterOptions{Dark: true})
		} else {
			tt = mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 1080, 820)
		}
		return tt, base
	}

	// 1. Home Light & Dark
	for _, dark := range []bool{false, true} {
		tt, _ := makeSetup(dark, PageHome)
		waitFor(t, tt, "home shot ready", func() bool { return tt.HasText("语音与润色") && tt.HasText("Evlic 的 iPhone") })
		tt.Advance(150 * time.Millisecond)
		name := "01-home-light.png"
		if dark {
			name = "01-home-dark.png"
		}
		saveUITestPNG(t, tt, dir, name)
	}

	// 2. Words & Rules (Tab 0 Vocab + Tab 1 Rules)
	{
		tt, _ := makeSetup(false, PageScenes)
		waitFor(t, tt, "words vocab tab ready", func() bool { return tt.HasText("Mypeless") && tt.HasText("热词词库") })
		tt.Advance(120 * time.Millisecond)
		saveUITestPNG(t, tt, dir, "02-words-rules-vocab-light.png")

		syncClick(t, tt, "写作规则")
		waitFor(t, tt, "words rules tab ready", func() bool { return tt.HasText("当前生效的写作规则") && tt.HasText("写作上下文") })
		tt.Advance(120 * time.Millisecond)
		saveUITestPNG(t, tt, dir, "02-words-rules-writing-light.png")
	}

	// 3. Voice & Models (Tab 0 + Tab 1)
	{
		tt, _ := makeSetup(false, PageSettings)
		waitFor(t, tt, "voice models tab0 ready", func() bool { return tt.HasText("语音与润色") && tt.HasText("每日云端费用上限") })
		tt.Advance(120 * time.Millisecond)
		saveUITestPNG(t, tt, dir, "03-voice-models-tab0-light.png")

		syncClick(t, tt, "本地引擎与 Agent")
		waitFor(t, tt, "voice models tab1 ready", func() bool { return tt.HasText("Codex CLI 已就绪") })
		tt.Advance(120 * time.Millisecond)
		saveUITestPNG(t, tt, dir, "03-voice-models-tab1-light.png")
	}

	// 4. System & Devices (Tab 0 + Tab 1 + Tab 2)
	{
		tt, _ := makeSetup(false, PageSystem)
		waitFor(t, tt, "system tab0 ready", func() bool { return tt.HasText("快捷键与输出") && tt.HasText("翻译目标语言") })
		tt.Advance(120 * time.Millisecond)
		saveUITestPNG(t, tt, dir, "04-system-tab0-shortcuts-light.png")

		syncClick(t, tt, "多设备与同步")
		waitFor(t, tt, "system tab1 ready", func() bool { return tt.HasText("局域网手机麦") && tt.HasText("高级系统服务 ▸") })
		tt.Advance(120 * time.Millisecond)
		saveUITestPNG(t, tt, dir, "04-system-tab1-devices-light.png")

		syncClick(t, tt, "常规与权限")
		waitFor(t, tt, "system tab2 ready", func() bool { return tt.HasText("外观与启动") && tt.HasText("系统权限") })
		tt.Advance(120 * time.Millisecond)
		saveUITestPNG(t, tt, dir, "04-system-tab2-general-light.png")
	}

	// 5. Subpages with "‹ 首页" return bar (History + AI Assistant)
	{
		tt, _ := makeSetup(false, PageHistory)
		waitFor(t, tt, "history subpage ready", func() bool { return tt.HasText("‹ 首页") && tt.HasText("润色调用链路") })
		tt.Advance(120 * time.Millisecond)
		saveUITestPNG(t, tt, dir, "05-subpage-history-light.png")

		tt2, _ := makeSetup(true, PageAgent)
		waitFor(t, tt2, "agent subpage ready", func() bool { return tt2.HasText("‹ 首页") && tt2.HasText("概览与记录") })
		tt2.Advance(120 * time.Millisecond)
		saveUITestPNG(t, tt2, dir, "05-subpage-agent-dark.png")
	}
}

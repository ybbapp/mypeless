package ui

import (
	"context"
	"sync"
	"testing"
	"time"

	mygoui "github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
)

type fakePeerSyncController struct {
	*fakeController
	peerMu sync.Mutex

	peers           []domain.PeerConfigSummary
	gaps            []domain.LocalDepGap
	reuseReqs       []domain.PeerReuseRequest
	reuseErr        error
	reuseResultGaps []domain.LocalDepGap
	dismissedIDs    []string

	shareCode    string
	shareExpires time.Time
	shareStops   int
	shareErr     error
}

func (f *fakePeerSyncController) DiscoverPeerConfigs(context.Context) ([]domain.PeerConfigSummary, error) {
	f.peerMu.Lock()
	defer f.peerMu.Unlock()
	out := make([]domain.PeerConfigSummary, len(f.peers))
	copy(out, f.peers)
	return out, nil
}

func (f *fakePeerSyncController) ReusePeerConfig(_ context.Context, req domain.PeerReuseRequest) (domain.PeerReuseResult, error) {
	f.peerMu.Lock()
	f.reuseReqs = append(f.reuseReqs, req)
	err := f.reuseErr
	gaps := append([]domain.LocalDepGap(nil), f.reuseResultGaps...)
	f.gaps = gaps
	f.peerMu.Unlock()
	if err != nil {
		return domain.PeerReuseResult{}, err
	}
	return domain.PeerReuseResult{
		Settings: f.Snapshot().Settings,
		Gaps:     gaps,
	}, nil
}

func (f *fakePeerSyncController) DismissPeerPrompt(deviceID string) error {
	f.peerMu.Lock()
	f.dismissedIDs = append(f.dismissedIDs, deviceID)
	f.peerMu.Unlock()
	return nil
}

func (f *fakePeerSyncController) StartLANShare(context.Context) (string, time.Time, func(), error) {
	f.peerMu.Lock()
	defer f.peerMu.Unlock()
	if f.shareErr != nil {
		return "", time.Time{}, nil, f.shareErr
	}
	code := f.shareCode
	if code == "" {
		code = "482917"
	}
	exp := f.shareExpires
	if exp.IsZero() {
		exp = time.Date(2026, 12, 11, 14, 49, 38, 0, time.UTC)
	}
	stop := func() {
		f.peerMu.Lock()
		f.shareStops++
		f.peerMu.Unlock()
	}
	return code, exp, stop, nil
}

func (f *fakePeerSyncController) DetectLocalDepGaps(context.Context) []domain.LocalDepGap {
	f.peerMu.Lock()
	defer f.peerMu.Unlock()
	out := make([]domain.LocalDepGap, len(f.gaps))
	copy(out, f.gaps)
	return out
}

func TestOnboardingPeerReuseAndLocalOverview(t *testing.T) {
	base := newFakeController(false)
	base.snap.Settings.Language = domain.LanguageChinese
	base.snap.Settings.Theme = domain.ThemeLight
	now := time.Date(2026, 12, 11, 14, 45, 0, 0, time.UTC)

	ctrl := &fakePeerSyncController{
		fakeController: base,
		peers: []domain.PeerConfigSummary{
			{
				DeviceID:            "mac-studio-1",
				DeviceName:          "Evlic 的 Mac Studio",
				UpdatedAt:           now.Add(-12 * time.Minute),
				Transport:           domain.PeerICloud,
				STTProvider:         "sglang-omni",
				STTModel:            "1.7B 4-bit",
				LLMProvider:         "Codex",
				ProviderNames:       []string{"OpenAI", "DeepSeek", "OpenRouter"},
				SceneCount:          6,
				VocabCount:          128,
				HasEncryptedSecrets: true,
			},
			{
				DeviceID:      "macbook-pro-2",
				DeviceName:    "Evlic 的 MacBook Pro",
				UpdatedAt:     now.Add(-2 * time.Minute),
				Transport:     domain.PeerLAN,
				Address:       "192.168.1.42:54820",
				ProviderNames: []string{"OpenAI"},
				SceneCount:    4,
				VocabCount:    42,
			},
		},
		reuseResultGaps: []domain.LocalDepGap{
			{Kind: domain.GapOmniModel, SuggestedModel: "Qwen3-ASR-0.6B-4bit"},
			{Kind: domain.GapCodexCLI},
		},
	}

	omni := newFakeOmniService(false, false)
	opts := newTestOptions(base, PageHome, nil)
	opts.Omni = omni
	opts.CodexAvailable = func() bool { return true }
	tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 980, 760)
	advanceOnboardingSplash(t, tt)

	// 1. Peer discovery card shows iCloud summary + LAN switch.
	waitFor(t, tt, "peer reuse card shown", func() bool {
		return tt.HasText("发现另一台 Mac 的配置") &&
			tt.HasText("API 供应商 3 个") &&
			tt.HasText("自定义词条 128 个") &&
			tt.HasText("局域网配对")
	})

	// Reuse iCloud config -> invokes ReusePeerConfig and proceeds to Permissions step.
	syncClick(t, tt, "复用并继续")
	waitFor(t, tt, "reused peer config and moved to permissions", func() bool {
		ctrl.peerMu.Lock()
		n := len(ctrl.reuseReqs)
		ctrl.peerMu.Unlock()
		return n == 1 && ctrl.reuseReqs[0].Source == domain.PeerICloud && tt.HasText("基础权限")
	})

	// 2. Step 1: Local vs Cloud overview ("看看哪些功能跑在这台 Mac 上").
	syncClick(t, tt, "下一步")
	waitFor(t, tt, "local overview visible", func() bool {
		return tt.HasText("看看哪些功能跑在这台 Mac 上") &&
			tt.HasText("sglang-omni 语音引擎") &&
			tt.HasText("Codex 本机助手") &&
			tt.HasText("已检测到") &&
			tt.HasText("现在添加")
	})

	// One-click install sglang-omni in onboarding.
	syncClick(t, tt, "一键安装")
	waitFor(t, tt, "omni installed in onboarding", func() bool {
		omni.mu.Lock()
		called := len(omni.ensureCalls)
		omni.mu.Unlock()
		return called == 1 && tt.HasText("✓ 已就绪")
	})

	assertNoReactiveBugs(t, tt)
}

func TestHomeMissingDepsBannerAndLowMemoryDowngrade(t *testing.T) {
	base := newFakeController(true)
	base.snap.Settings.Language = domain.LanguageChinese
	base.snap.Settings.Theme = domain.ThemeLight
	base.snap.Settings.STT = domain.STTConfig{Provider: domain.STTSGLangOmni, Model: "Qwen3-ASR-1.7B-4bit"}

	ctrl := &fakePeerSyncController{
		fakeController: base,
		gaps: []domain.LocalDepGap{
			{Kind: domain.GapOmniModel, SuggestedModel: "Qwen3-ASR-0.6B-4bit"},
			{Kind: domain.GapCodexCLI},
		},
	}

	var copied []string
	omni := newFakeOmniService(false, false)
	opts := newTestOptions(base, PageHome, &copied)
	opts.Omni = omni
	opts.CodexAvailable = func() bool { return false }
	tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 980, 960)

	waitFor(t, tt, "missing deps banner with 0.6B low-mem hint", func() bool {
		return tt.HasText("本机还缺 2 项本地组件") &&
			tt.HasText("Qwen3-ASR 0.6B · 4-bit") &&
			tt.HasText("内存较小") &&
			tt.HasText("一键补齐本机组件") &&
			tt.HasText("先用系统自带语音")
	})

	// Copy Codex install command directly from banner.
	syncClick(t, tt, "复制命令")
	if len(copied) != 1 || copied[0] != codexInstallCommand {
		t.Fatalf("copied = %v, want %q", copied, codexInstallCommand)
	}

	// Click "先用系统自带语音" switches STT to Apple Speech cleanly.
	syncClick(t, tt, "先用系统自带语音")
	waitFor(t, tt, "switched to apple speech", func() bool {
		return ctrl.Snapshot().Settings.STT.Provider == domain.STTAppleSpeech
	})

	assertNoReactiveBugs(t, tt)
}

func TestHomeMissingDepsBannerOmniRuntimeOnlyPreservesModel(t *testing.T) {
	base := newFakeController(true)
	base.snap.Settings.Language = domain.LanguageChinese
	base.snap.Settings.Theme = domain.ThemeLight
	base.snap.Settings.STT = domain.STTConfig{Provider: domain.STTSGLangOmni, Model: "Qwen3-ASR-0.6B-8bit"}

	ctrl := &fakePeerSyncController{
		fakeController: base,
		gaps: []domain.LocalDepGap{
			{Kind: domain.GapOmniRuntime, Provider: string(domain.STTSGLangOmni), Action: "install_omni"},
		},
	}

	omni := newFakeOmniService(false, true)
	opts := newTestOptions(base, PageHome, nil)
	opts.Omni = omni
	tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 980, 960)

	waitFor(t, tt, "runtime-only banner shows current model and reuse hint", func() bool {
		return tt.HasText("本机还缺 1 项本地组件") &&
			tt.HasText("本地语音：sglang-omni 推理运行时（将复用本机 Qwen3-ASR 0.6B · 8-bit 模型，无需重下）") &&
			!tt.HasText("Qwen3-ASR 1.7B · 4-bit") &&
			!tt.HasText("内存较小")
	})

	// One-click install keeps the user's configured 0.6B-8bit model.
	syncClick(t, tt, "一键补齐本机组件")
	waitFor(t, tt, "omni installed with preserved configured model", func() bool {
		omni.mu.Lock()
		calls := append([]string(nil), omni.ensureCalls...)
		omni.mu.Unlock()
		return len(calls) == 1 && calls[0] == "Qwen3-ASR-0.6B-8bit" &&
			ctrl.Snapshot().Settings.STT.Model == "Qwen3-ASR-0.6B-8bit"
	})

	assertNoReactiveBugs(t, tt)
}

func TestHomeMissingDepsBannerMergesOmniRuntimeAndModelCount(t *testing.T) {
	base := newFakeController(true)
	base.snap.Settings.Language = domain.LanguageChinese
	base.snap.Settings.Theme = domain.ThemeLight
	base.snap.Settings.STT = domain.STTConfig{Provider: domain.STTSGLangOmni, Model: "Qwen3-ASR-0.6B-8bit"}

	ctrl := &fakePeerSyncController{
		fakeController: base,
		gaps: []domain.LocalDepGap{
			{Kind: domain.GapOmniRuntime, Provider: string(domain.STTSGLangOmni), Action: "install_omni"},
			{Kind: domain.GapOmniModel, Provider: string(domain.STTSGLangOmni), Action: "download_model"},
		},
	}

	omni := newFakeOmniService(false, false)
	opts := newTestOptions(base, PageHome, nil)
	opts.Omni = omni
	tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 980, 960)

	waitFor(t, tt, "runtime+model merged into 1 missing item", func() bool {
		return tt.HasText("本机还缺 1 项本地组件") &&
			!tt.HasText("本机还缺 2 项本地组件") &&
			tt.HasText("本地语音：sglang-omni · Qwen3-ASR 0.6B · 8-bit") &&
			!tt.HasText("无需重下") &&
			!tt.HasText("内存较小")
	})

	assertNoReactiveBugs(t, tt)
}

func TestLANPairingSendAndReceiveUI(t *testing.T) {
	base := newFakeController(true)
	base.snap.Settings.Language = domain.LanguageChinese
	base.snap.Settings.Theme = domain.ThemeLight
	base.SyncCommands = &fakeSyncCommands{ctrl: base}
	base.snap.Sync = domain.SyncSnapshot{Enabled: true, State: domain.SyncIdle, CredentialState: domain.CredentialSyncUnlocked}

	ctrl := &fakePeerSyncController{
		fakeController: base,
		shareCode:      "482917",
		peers: []domain.PeerConfigSummary{
			{
				DeviceID:   "peer-mbp",
				DeviceName: "Evlic 的 MacBook Pro",
				Transport:  domain.PeerLAN,
				Address:    "192.168.1.42:54820",
			},
		},
		reuseResultGaps: []domain.LocalDepGap{
			{Kind: domain.GapOmniRuntime, SuggestedModel: "Qwen3-ASR-1.7B-4bit"},
		},
	}

	opts := newTestOptions(base, PageSystem, nil)
	tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 760, 960)
	syncClick(t, tt, "同步与多设备")

	// 1. Send mode -> displays 6-digit spaced Menlo code and countdown.
	waitFor(t, tt, "lan pairing card visible", func() bool {
		return tt.HasText("电脑间配置同步配对") && tt.HasText("发送本机配置")
	})
	syncClick(t, tt, "发送本机配置")
	waitFor(t, tt, "6-digit code displayed", func() bool {
		return tt.HasText("482 917") && tt.HasText("等待连接") && tt.HasText("4:38")
	})
	syncClick(t, tt, "停止发送")
	waitFor(t, tt, "share stopped cleanly", func() bool {
		ctrl.peerMu.Lock()
		stops := ctrl.shareStops
		ctrl.peerMu.Unlock()
		return stops == 1 && tt.HasText("发送本机配置")
	})

	// 2. Receive mode -> discovers LAN host, enters 6-digit code, connects & imports.
	syncClick(t, tt, "从另一台 Mac 接收")
	waitFor(t, tt, "lan host discovered", func() bool {
		return tt.HasText("发现「Evlic 的 MacBook Pro」正在等待配对")
	})
	syncClick(t, tt, "6 位配对码")
	tt.Type("482917")
	syncClick(t, tt, "连接并导入")
	waitFor(t, tt, "lan config imported", func() bool {
		ctrl.peerMu.Lock()
		n := len(ctrl.reuseReqs)
		ctrl.peerMu.Unlock()
		return n == 1 && ctrl.reuseReqs[0].Source == domain.PeerLAN && ctrl.reuseReqs[0].PairingCode == "482917" && tt.HasText("配置已导入。")
	})

	assertNoReactiveBugs(t, tt)
}

func TestW2OnboardingHomeAndSyncScreenshots(t *testing.T) {
	const dir = "/tmp/mypeless-w2-ui-shots"
	now := time.Date(2026, 12, 11, 14, 45, 0, 0, time.UTC)

	// Shot 1: Onboarding — Peer Config Discovery & Reuse (Light 980px)
	{
		base := newFakeController(false)
		base.snap.Settings.Language = domain.LanguageChinese
		base.snap.Settings.Theme = domain.ThemeLight
		ctrl := &fakePeerSyncController{
			fakeController: base,
			peers: []domain.PeerConfigSummary{
				{
					DeviceID:            "mac-studio-1",
					DeviceName:          "Evlic 的 Mac Studio",
					UpdatedAt:           now.Add(-15 * time.Minute),
					Transport:           domain.PeerICloud,
					STTProvider:         "sglang-omni",
					STTModel:            "1.7B 4-bit",
					LLMProvider:         "Codex",
					ProviderNames:       []string{"OpenAI", "DeepSeek", "OpenRouter"},
					SceneCount:          6,
					VocabCount:          128,
					HasEncryptedSecrets: true,
				},
				{
					DeviceID:   "mbp-lan",
					DeviceName: "Evlic 的 MacBook Pro",
					UpdatedAt:  now.Add(-2 * time.Minute),
					Transport:  domain.PeerLAN,
					Address:    "192.168.1.42:54820",
				},
			},
		}
		tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, newTestOptions(base, PageHome, nil)), 980, 680)
		advanceOnboardingSplash(t, tt)
		waitFor(t, tt, "shot 1 peer reuse", func() bool {
			return tt.HasText("发现另一台 Mac 的配置") && tt.HasText("复用并继续")
		})
		tt.Advance(150 * time.Millisecond)
		saveUITestPNG(t, tt, dir, "01-onboarding-peer-reuse-light-980.png")
		assertNoReactiveBugs(t, tt)
	}

	// Shot 2: Onboarding — Local vs Cloud Overview (Light 980px, sglang-omni uninstalled + Codex ready)
	{
		ctrl := newFakeController(false)
		ctrl.snap.Settings.Language = domain.LanguageChinese
		ctrl.snap.Settings.Theme = domain.ThemeLight
		omni := newFakeOmniService(false, false)
		opts := newTestOptions(ctrl, PageHome, nil)
		opts.Omni = omni
		opts.CodexAvailable = func() bool { return true }
		tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 980, 680)
		advanceOnboardingSplash(t, tt)
		syncClick(t, tt, "下一步")
		waitFor(t, tt, "shot 2 local overview", func() bool {
			return tt.HasText("看看哪些功能跑在这台 Mac 上") && tt.HasText("sglang-omni 语音引擎") && tt.HasText("Codex 本机助手")
		})
		tt.Advance(150 * time.Millisecond)
		saveUITestPNG(t, tt, dir, "02-onboarding-local-overview-light-980.png")
		assertNoReactiveBugs(t, tt)
	}

	// Shot 3a & 3b: Home — 2x2 Readiness Card + Missing Local Deps Banner (Light 980px & Dark 760px)
	for _, tc := range []struct {
		name string
		w, h float32
		dark bool
	}{
		{"03a-home-readiness-light-980.png", 980, 820, false},
		{"03b-home-readiness-dark-760.png", 760, 960, true},
	} {
		base := newFakeController(true)
		base.snap.Settings.Language = domain.LanguageChinese
		if tc.dark {
			base.snap.Settings.Theme = domain.ThemeDark
		} else {
			base.snap.Settings.Theme = domain.ThemeLight
		}
		base.snap.Settings.STT = domain.STTConfig{Provider: domain.STTSGLangOmni, Model: "Qwen3-ASR-1.7B-4bit"}
		base.snap.Settings.AutoPolish = true
		base.snap.Settings.LLM = domain.LLMConfig{
			Provider: string(domain.LLMCodex),
			Fallbacks: []domain.LLMConfig{
				{Provider: "deepseek", Model: "deepseek-chat"},
			},
		}
		ctrl := &fakePeerSyncController{
			fakeController: base,
			gaps: []domain.LocalDepGap{
				{Kind: domain.GapOmniModel, SuggestedModel: "Qwen3-ASR-0.6B-4bit"},
				{Kind: domain.GapCodexCLI},
			},
		}
		omni := newFakeOmniService(false, false)
		opts := newTestOptions(base, PageHome, nil)
		opts.Omni = omni
		opts.CodexAvailable = func() bool { return false }
		tt := mygoui.NewTesterWith(NewMainView(ctrl, &i18n.Translator{}, opts), tc.w, tc.h, mygoui.TesterOptions{Dark: tc.dark})
		waitFor(t, tt, tc.name, func() bool {
			return tt.HasText("本机能力状态") && tt.HasText("本机还缺 2 项本地组件")
		})
		tt.Advance(150 * time.Millisecond)
		saveUITestPNG(t, tt, dir, tc.name)
		assertNoReactiveBugs(t, tt)
	}

	// Shot 9a & 9b: System -> Sync & Devices — LAN 6-Digit Pairing Send & Receive (Light 760px)
	{
		base := newFakeController(true)
		base.snap.Settings.Language = domain.LanguageChinese
		base.snap.Settings.Theme = domain.ThemeLight
		base.SyncCommands = &fakeSyncCommands{ctrl: base}
		base.snap.Sync = domain.SyncSnapshot{
			Enabled:         true,
			State:           domain.SyncIdle,
			LastSyncAt:      now.Add(-5 * time.Minute),
			PeerDeviceCount: 1,
			CredentialState: domain.CredentialSyncUnlocked,
		}
		ctrl := &fakePeerSyncController{
			fakeController: base,
			shareCode:      "482917",
			peers: []domain.PeerConfigSummary{
				{
					DeviceID:   "peer-mbp",
					DeviceName: "Evlic 的 MacBook Pro",
					Transport:  domain.PeerLAN,
					Address:    "192.168.1.42:54820",
				},
			},
		}
		opts := newTestOptions(base, PageSystem, nil)
		tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 760, 820)
		syncClick(t, tt, "同步与多设备")
		syncClick(t, tt, "发送本机配置")
		waitFor(t, tt, "shot 9a lan send", func() bool { return tt.HasText("482 917") })
		tt.Scroll(mygoui.Point{X: 500, Y: 480}, 0, 260)
		tt.Advance(150 * time.Millisecond)
		saveUITestPNG(t, tt, dir, "09a-system-sync-lan-send-light-760.png")

		syncClick(t, tt, "停止发送")
		syncClick(t, tt, "从另一台 Mac 接收")
		waitFor(t, tt, "shot 9b lan receive", func() bool {
			return tt.HasText("发现「Evlic 的 MacBook Pro」正在等待配对")
		})
		tt.Scroll(mygoui.Point{X: 500, Y: 480}, 0, 260)
		tt.Advance(150 * time.Millisecond)
		saveUITestPNG(t, tt, dir, "09b-system-sync-lan-receive-light-760.png")
		assertNoReactiveBugs(t, tt)
	}
}

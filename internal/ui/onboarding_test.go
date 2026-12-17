package ui

import (
	"context"
	"image/color"
	"strings"
	"testing"
	"time"

	mygoui "github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/agentcli"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
)

func advanceOnboardingSplash(t *testing.T, tt *mygoui.Tester) {
	t.Helper()
	tt.Advance(onboardingSplashDuration + 48*time.Millisecond)
}

func TestSplashPoseTimeline(t *testing.T) {
	opacity, scale, _ := splashPose(0)
	if opacity != 0 || scale >= 1 {
		t.Fatalf("splash should start faded and slightly small: opacity=%v scale=%v", opacity, scale)
	}
	opacity, scale, glow := splashPose(onboardingSplashIn + onboardingSplashHold/2)
	if opacity != 1 || scale != 1 || glow <= 1 {
		t.Fatalf("splash hold = opacity %v scale %v glow %v", opacity, scale, glow)
	}
	opacity, _, _ = splashPose(onboardingSplashDuration)
	if opacity != 0 {
		t.Fatalf("splash end opacity = %v, want 0", opacity)
	}
}

func TestOnboardingSplashSkipAndNoLanguagePicker(t *testing.T) {
	ctrl := newFakeController(false)
	tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, newTestOptions(ctrl, PageHome, nil)), 980, 680)

	waitFor(t, tt, "splash visible", func() bool {
		return tt.HasText("Mypeless") && tt.HasText("Click anywhere to continue") && !tt.HasText("Basic Permissions")
	})
	tt.Advance(400 * time.Millisecond)
	if tt.HasText("Basic Permissions") || tt.HasText("Choose your language") || tt.HasText("Welcome") {
		t.Fatalf("splash should still cover setup: %q", tt.Texts())
	}
	if err := tt.Click("Skip intro"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "permissions after skip", func() bool {
		return tt.HasText("Basic Permissions") &&
			!tt.HasText("Vocabulary") &&
			!tt.HasText("Click anywhere to continue") &&
			!tt.HasText("Choose your language") &&
			!tt.HasText("Welcome")
	})
	assertNoReactiveBugs(t, tt)
}

func TestOnboardingUILanguageMapping(t *testing.T) {
	cases := []struct {
		tag  string
		want domain.Language
	}{
		{tag: "zh", want: domain.LanguageChinese},
		{tag: "zh-Hans", want: domain.LanguageChinese},
		{tag: "zh-Hant", want: domain.LanguageChinese},
		{tag: "zh_CN", want: domain.LanguageChinese},
		{tag: "en", want: domain.LanguageEnglish},
		{tag: "en-US", want: domain.LanguageEnglish},
		{tag: "ja-JP", want: domain.LanguageEnglish},
		{tag: "fr-FR", want: domain.LanguageEnglish},
	}
	for _, tc := range cases {
		if got := domain.MatchUILanguage(tc.tag); got != tc.want {
			t.Errorf("MatchUILanguage(%q) = %q, want %q", tc.tag, got, tc.want)
		}
	}
	saved := domain.DefaultSettings()
	saved.Language = domain.LanguageEnglish
	if got := domain.ApplyInstallLanguage(saved, true, []string{"zh-CN"}); got.Language != domain.LanguageEnglish {
		t.Fatalf("saved language = %q", got.Language)
	}
	if got := i18n.DetectUILanguage(); got != domain.LanguageEnglish {
		t.Fatalf("headless detection = %q, want en", got)
	}
}

type trialFake struct{ *fakeController }

func (c trialFake) RunTrial(ctx context.Context, cfg domain.STTConfig, id string, stop <-chan struct{}, preview func([]float32, string)) (string, error) {
	preview([]float32{.4, .8}, "Tomorrow")
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case <-stop:
		return "Tomorrow at three", nil
	}
}

func TestOnboardingFlowAndSkip(t *testing.T) {
	ctrl := newFakeController(false)
	ctrl.snap.Permissions.Microphone = domain.PermissionNotDetermined
	ctrl.snap.Permissions.Accessibility = domain.PermissionDenied
	var clip []string
	tt := mygoui.NewTester(NewMainView(trialFake{ctrl}, &i18n.Translator{}, newTestOptions(ctrl, PageHome, &clip)), 980, 680)
	advanceOnboardingSplash(t, tt)
	if tt.HasText("Accessibility") || tt.HasText("Input Monitoring") || tt.HasText("Open System Settings") {
		t.Fatal(tt.Texts())
	}
	syncClick(t, tt, "Allow Microphone")
	waitFor(t, tt, "mic ready", func() bool { return tt.HasText("Try Dictation") })
	syncClick(t, tt, "Try Dictation")
	syncClick(t, tt, "Click or hold to speak")
	waitFor(t, tt, "preview", func() bool { return tt.HasExactText("Tomorrow") })
	syncClick(t, tt, "Stop and Transcribe")
	waitFor(t, tt, "result", func() bool { return tt.HasText("Tomorrow at three") })
	if len(clip) > 0 {
		t.Fatal(clip)
	}
	syncClick(t, tt, "Copy")
	if len(clip) != 1 || clip[0] != "Tomorrow at three" {
		t.Fatal(clip)
	}
	syncClick(t, tt, "Next")
	waitFor(t, tt, "copy fallback", func() bool { return tt.HasText("Copy Setup Instructions") && !tt.HasText("Start Guided Setup") })
	syncClick(t, tt, "Copy Setup Instructions")
	waitFor(t, tt, "home", func() bool {
		return tt.HasText("Current Configuration") && len(clip) == 2 && strings.Contains(clip[1], "--dry-run")
	})
	if tt.HasText("Permission setup") || !ctrl.Snapshot().Settings.OnboardingComplete {
		t.Fatal(tt.Texts())
	}
	assertNoReactiveBugs(t, tt)
}

func TestOnboardingLater(t *testing.T) {
	ctrl := newFakeController(false)
	ctrl.snap.Permissions.Microphone = domain.PermissionDenied
	tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, newTestOptions(ctrl, PageHome, nil)), 980, 680)
	advanceOnboardingSplash(t, tt)
	if tt.HasText("Allow") || !tt.HasText("Open System Settings") {
		t.Fatal(tt.Texts())
	}
	syncClick(t, tt, "Set Up Later")
	waitFor(t, tt, "home with reminder", func() bool {
		return tt.HasText("Current Configuration") && tt.HasText("Fix permissions") && !tt.HasText("Permission setup")
	})
	assertNoReactiveBugs(t, tt)
}

type testSetupPrompt struct{}

func (testSetupPrompt) SetupPrompt(context.Context, domain.Language) (string, error) {
	return "session-bound prompt", nil
}
func TestOnboardingAgent(t *testing.T) {
	ctrl := newFakeController(false)
	opts := newTestOptions(ctrl, PageHome, nil)
	service := &fakeAgentCLIService{launchRes: agentcli.LaunchResult{Launched: true}, detection: agentcli.Detection{Available: []agentcli.DetectedAgent{{Provider: "pi", Name: "Pi"}, {Provider: "codex", Name: "Codex"}}}}
	opts.AgentCLI = service
	opts.Setup = testSetupPrompt{}
	tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 980, 680)
	advanceOnboardingSplash(t, tt)
	syncClick(t, tt, "Try Dictation")
	syncClick(t, tt, "Skip Trial")
	waitFor(t, tt, "assistant", func() bool { return tt.HasText("Codex") })
	syncClick(t, tt, "Codex")
	ctrl.mu.Lock()
	ctrl.updateSettingsErr = context.Canceled
	ctrl.mu.Unlock()
	syncClick(t, tt, "Start Guided Setup")
	waitFor(t, tt, "save failed", func() bool { return tt.HasText("Could not save settings") })
	service.mu.Lock()
	calls := len(service.launchCalls)
	service.mu.Unlock()
	if calls != 0 || ctrl.Snapshot().Settings.OnboardingComplete {
		t.Fatal("handoff before save")
	}
	if r, ok := tt.Find("Notifications"); !ok || r.X != 20 || r.Y+r.H != 608 {
		t.Fatal(r)
	}
	ctrl.mu.Lock()
	ctrl.updateSettingsErr = nil
	ctrl.snap.Settings.LLM.Model = "external"
	ctrl.mu.Unlock()
	syncClick(t, tt, "Start Guided Setup")
	waitFor(t, tt, "launch", func() bool {
		service.mu.Lock()
		defer service.mu.Unlock()
		return len(service.launchCalls) == 1 && service.launchCalls[0].req.Source == agentcli.SourceSetup && service.launchCalls[0].req.Prompt == "session-bound prompt" && service.launchCalls[0].cfg.Provider == "codex" && ctrl.Snapshot().Settings.OnboardingComplete && ctrl.Snapshot().Settings.LLM.Model == "external"
	})
	assertNoReactiveBugs(t, tt)
}

func TestHoldTrialAndPermissionProbe(t *testing.T) {
	ctrl := newFakeController(false)
	ctrl.snap.Permissions.InputMonitoring = domain.PermissionDenied
	opts := newTestOptions(ctrl, PageHome, nil)
	opts.Trial = trialFake{ctrl}
	opts.ProbeGlobalShortcut = func(context.Context) (bool, error) { return true, nil }
	tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 900, 600)
	advanceOnboardingSplash(t, tt)
	syncClick(t, tt, "Optional · Dictate in other apps with a shortcut")
	waitFor(t, tt, "working shortcut", func() bool { return tt.HasText("Dictation in other apps is ready") && !tt.HasText("Input Monitoring") })
	syncClick(t, tt, "Try Dictation")
	tt.Frame()
	button, ok := tt.Find("Click or hold to speak")
	if !ok {
		t.Fatal(tt.Texts())
	}
	tt.PressButton(button.Center(), 0, 1)
	tt.Advance(400 * time.Millisecond)
	tt.ReleaseButton(button.Center(), 0)
	waitFor(t, tt, "release transcribes", func() bool { return tt.HasText("Tomorrow at three") })
	assertNoReactiveBugs(t, tt)
}

func TestChineseTrialNextAndDefaults(t *testing.T) {
	ctrl := newFakeController(false)
	ctrl.snap.Settings.Language = domain.LanguageChinese
	tt := mygoui.NewTester(NewMainView(trialFake{ctrl}, &i18n.Translator{}, newTestOptions(ctrl, PageHome, nil)), 980, 680)
	advanceOnboardingSplash(t, tt)
	// Compare the fill with the known primary action using the same theme.
	buttonFill := func(label string) color.RGBA {
		tt.MoveTo(mygoui.Point{X: 10, Y: 10})
		tt.Advance(300 * time.Millisecond)
		bounds, ok := tt.Find(label)
		if !ok {
			t.Fatal(label, tt.Texts())
		}
		return tt.Image().RGBAAt(int(bounds.X)+6, int(bounds.Y+bounds.H/2))
	}
	primary := buttonFill("开始试说")
	syncClick(t, tt, "开始试说")
	syncClick(t, tt, "点击或按住说话")
	waitFor(t, tt, "preview", func() bool { return tt.HasExactText("Tomorrow") })
	syncClick(t, tt, "停止并识别")
	waitFor(t, tt, "next", func() bool { return tt.HasText("下一步") })
	syncClick(t, tt, "下一步")
	waitFor(t, tt, "no assistant", func() bool { return tt.HasText("复制配置指令") })
	if got := buttonFill("先用默认设置，直接开始"); got != primary {
		t.Fatalf("defaults fill %v, want primary %v without a local assistant", got, primary)
	}
	syncClick(t, tt, "先用默认设置，直接开始")
	waitFor(t, tt, "home", func() bool { return tt.HasText("当前配置") })
}

func TestTrialNoMicrophoneActions(t *testing.T) {
	ctrl := newFakeController(false)
	ctrl.devices = nil
	tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, newTestOptions(ctrl, PageHome, nil)), 860, 580)
	advanceOnboardingSplash(t, tt)
	syncClick(t, tt, "Try Dictation")
	waitFor(t, tt, "audio devices", func() bool { return tt.HasText("Sound Settings") })
	sound, ok := tt.Find("Sound Settings")
	refresh, found := tt.Find("Refresh")
	if !ok || !found || sound.Y != refresh.Y || sound.X+sound.W > refresh.X {
		t.Fatal(sound, refresh)
	}
}

package ui

import (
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
		return tt.HasText("Mypeless") && tt.HasText("Click anywhere to continue") && !tt.HasText("System Permissions")
	})
	tt.Advance(400 * time.Millisecond)
	if tt.HasText("System Permissions") || tt.HasText("Choose your language") || tt.HasText("Welcome") {
		t.Fatalf("splash should still cover setup: %q", tt.Texts())
	}
	if err := tt.Click("Skip intro"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "permissions after skip", func() bool {
		return tt.HasText("System Permissions") &&
			tt.HasText("Vocabulary") &&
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

func TestOnboardingVocabularyChoicePersists(t *testing.T) {
	ctrl := newFakeController(false)
	opts := newTestOptions(ctrl, PageHome, nil)
	opts.AgentCLI = &fakeAgentCLIService{detectFn: func(domain.AgentCLIConfig) agentcli.Detection {
		codex := agentcli.DetectedAgent{Provider: "codex", Name: "Codex (codex)", Path: "/opt/homebrew/bin/codex", Installed: true}
		return agentcli.Detection{
			Available: []agentcli.DetectedAgent{
				codex,
				{Provider: "claude", Name: "Claude Code (claude)", Path: "/opt/homebrew/bin/claude", Installed: true},
			},
			Active: &codex,
		}
	}}
	tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 1040, 980)
	advanceOnboardingSplash(t, tt)
	if err := tt.Click("Next"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("Next"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "vocabulary step with detected agents", func() bool {
		return tt.HasText("Organize your vocabulary") &&
			tt.HasText("Codex (codex)") &&
			tt.HasText("Claude Code (claude)") &&
			!tt.HasText("No local agent yet")
	})
	if err := tt.Click("Organize automatically"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "maintenance schedule", func() bool {
		return tt.HasText("Maintenance schedule")
	})
	if err := tt.Click("Codex (codex)"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("Maintenance schedule"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("Every 3 days"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("Next"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("Get Started"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "vocabulary choices saved", func() bool {
		settings := ctrl.Snapshot().Settings
		if !settings.OnboardingComplete || !settings.ProfileMaintenance.Enabled {
			return false
		}
		if settings.AgentCLI.Provider != "codex" || settings.ProfileMaintenance.Interval != "every_3_days" {
			return false
		}
		return tt.HasText("Current Configuration")
	})
	assertNoReactiveBugs(t, tt)
}

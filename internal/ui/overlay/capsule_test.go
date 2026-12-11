package overlay

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
)

func TestCapsuleWindowOptions(t *testing.T) {
	ctrl := newFakeController(domain.AppSnapshot{})
	opts := CapsuleWindowOptions(ctrl, &i18n.Translator{})

	if !opts.Frameless || !opts.Transparent || !opts.AlwaysOnTop || !opts.DisableFocus {
		t.Fatalf("unexpected window flags: %+v", opts)
	}
	if opts.Content == nil {
		t.Fatal("expected Content to be configured")
	}
}

func TestCapsuleAllPhasesAndInteractions(t *testing.T) {
	settings := domain.DefaultSettings()
	settings.Language = domain.LanguageEnglish
	settings.Theme = domain.ThemeDark
	settings.HideCapsuleWhenIdle = true

	ctrl := newFakeController(domain.AppSnapshot{
		Settings: settings,
		Capsule: domain.CapsuleState{
			Phase: domain.CapsuleIdle,
		},
	})

	tester := ui.NewTester(NewCapsuleView(ctrl, &i18n.Translator{}), capsuleWindowWidth, capsuleWindowHeight)

	// 1. Idle with HideCapsuleWhenIdle=true hides the capsule pill.
	if tester.HasText("Ready to record") {
		t.Fatalf("expected capsule to be hidden when HideCapsuleWhenIdle=true, texts=%q", tester.Texts())
	}

	// 2. Idle with HideCapsuleWhenIdle=false shows compact idle pill + hotkey hint.
	ctrl.Publish(func(s *domain.AppSnapshot) {
		s.Settings.HideCapsuleWhenIdle = false
	})
	waitUntil(t, tester, time.Second, func() bool {
		return tester.HasText("Ready to record") && tester.HasText("Fn")
	})

	// 3. Listening phase with levels, mode color, duration MM:SS, animation advance, and cancel button.
	ctrl.Publish(func(s *domain.AppSnapshot) {
		s.Capsule = domain.CapsuleState{
			Phase:    domain.CapsuleListening,
			Mode:     domain.HotkeyPTT,
			Levels:   []float32{0.1, 0.4, 0.9, 0.6, 0.3},
			Duration: 65 * time.Second,
		}
	})
	waitUntil(t, tester, time.Second, func() bool {
		return tester.HasExactText("01:05") && tester.HasText("Cancel recording")
	})

	// Update levels and advance animation frames.
	ctrl.Publish(func(s *domain.AppSnapshot) {
		s.Capsule.Mode = domain.HotkeyTranslate
		s.Capsule.Levels = []float32{0.2, 0.8, 1.0, 0.5, 0.7, 0.9}
		s.Capsule.Duration = 68 * time.Second
	})
	waitUntil(t, tester, time.Second, func() bool {
		return tester.HasExactText("01:08")
	})
	tester.Advance(120 * time.Millisecond)

	// Click cancel button -> triggers CancelRecording.
	if err := tester.Click("Cancel recording"); err != nil {
		t.Fatalf("click cancel recording: %v", err)
	}
	waitCond(t, time.Second, func() bool {
		return ctrl.CancelCalls() == 1
	})

	// 4. Transcribing phase.
	ctrl.Publish(func(s *domain.AppSnapshot) {
		s.Capsule = domain.CapsuleState{Phase: domain.CapsuleTranscribing}
	})
	waitUntil(t, tester, time.Second, func() bool {
		return tester.HasText("Transcribing…")
	})

	// 5. Polishing phase.
	ctrl.Publish(func(s *domain.AppSnapshot) {
		s.Capsule = domain.CapsuleState{Phase: domain.CapsulePolishing}
	})
	waitUntil(t, tester, time.Second, func() bool {
		return tester.HasText("Polishing…")
	})

	// 6. Injecting phase.
	ctrl.Publish(func(s *domain.AppSnapshot) {
		s.Capsule = domain.CapsuleState{Phase: domain.CapsuleInjecting}
	})
	waitUntil(t, tester, time.Second, func() bool {
		return tester.HasText("Inserting text…")
	})

	// 7. Success phase.
	ctrl.Publish(func(s *domain.AppSnapshot) {
		s.Capsule = domain.CapsuleState{Phase: domain.CapsuleSuccess}
	})
	waitUntil(t, tester, time.Second, func() bool {
		return tester.HasText("Done")
	})

	// 8. Error phase with formatted message key & args.
	ctrl.Publish(func(s *domain.AppSnapshot) {
		s.Capsule = domain.CapsuleState{
			Phase:   domain.CapsuleError,
			Message: domain.Message{Key: "capsule.errors.stt_invalid_key"},
		}
	})
	waitUntil(t, tester, time.Second, func() bool {
		return tester.HasText("Check STT key")
	})

	// 9. Cancelled phase.
	ctrl.Publish(func(s *domain.AppSnapshot) {
		s.Capsule = domain.CapsuleState{Phase: domain.CapsuleCancelled}
	})
	waitUntil(t, tester, time.Second, func() bool {
		return tester.HasText("Cancelled")
	})

	// 10. Switch to Chinese & Light theme + System theme.
	ctrl.Publish(func(s *domain.AppSnapshot) {
		s.Settings.Language = domain.LanguageChinese
		s.Settings.Theme = domain.ThemeLight
		s.Capsule = domain.CapsuleState{Phase: domain.CapsulePolishing}
	})
	waitUntil(t, tester, time.Second, func() bool {
		return tester.HasText("正在润色…")
	})

	ctrl.Publish(func(s *domain.AppSnapshot) {
		s.Settings.Theme = domain.ThemeSystem
		s.Capsule = domain.CapsuleState{Phase: domain.CapsuleCancelled}
	})
	waitUntil(t, tester, time.Second, func() bool {
		return tester.HasText("已取消")
	})
	tester.SetDark(true)
	tester.SetDark(false)

	assertCleanReactivity(t, tester)
}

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

func TestCapsuleLiveSubtitlesSkipPolishAndCycleLanguage(t *testing.T) {
	settings := domain.DefaultSettings()
	settings.Language = domain.LanguageChinese
	settings.Theme = domain.ThemeDark

	ctrl := newFakeController(domain.AppSnapshot{
		Settings: settings,
		Capsule: domain.CapsuleState{
			Phase:       domain.CapsuleListening,
			Mode:        domain.HotkeyPTT,
			Levels:      []float32{0.2, 0.55, 0.85, 0.72, 0.48, 0.90},
			Duration:    9 * time.Second,
			PartialText: "大家好，今天我们来评审一下新版语音输入胶囊的实时字幕体验",
			Language:    "zh-CN",
			AudioSource: "lan",
			STTRoute:    "local",
		},
	})

	tester := ui.NewTester(NewCapsuleView(ctrl, &i18n.Translator{}), capsuleWindowWidth, capsuleWindowHeight)
	waitUntil(t, tester, time.Second, func() bool {
		return tester.HasText("大家好，今天我们来评审一下新版语音输入胶囊的实时字幕体验") &&
			tester.HasText("局域网 · 本地识别") &&
			tester.HasText("中文")
	})

	// Verify desired window height expands for subtitle and compacts without it.
	if _, h := desiredCapsuleSize(ctrl.Snapshot().Capsule); h != capsuleWindowHeight {
		t.Fatalf("expected expanded height %d, got %d", capsuleWindowHeight, h)
	}
	if _, h := desiredCapsuleSize(domain.CapsuleState{Phase: domain.CapsuleIdle}); h != capsuleCompactHeight {
		t.Fatalf("expected compact height %d, got %d", capsuleCompactHeight, h)
	}

	// Click language switcher -> triggers CycleSTTLanguage.
	if err := tester.Click("切换识别语言"); err != nil {
		t.Fatalf("click switch language: %v", err)
	}
	waitCond(t, time.Second, func() bool {
		return ctrl.CycleSTTLanguageCalls() == 1
	})

	// Transcribing preserves PartialText without flicker.
	ctrl.Publish(func(s *domain.AppSnapshot) {
		s.Capsule.Phase = domain.CapsuleTranscribing
	})
	waitUntil(t, tester, time.Second, func() bool {
		return tester.HasText("正在转写…") && tester.HasText("实时字幕体验")
	})

	// Polishing with CanSkipPolish=true shows Space skip chip and clicking calls SkipPolish.
	ctrl.Publish(func(s *domain.AppSnapshot) {
		s.Capsule.Phase = domain.CapsulePolishing
		s.Capsule.CanSkipPolish = true
		s.Capsule.PartialText = "嗯就是说这个方案我们可以先上线一个版本看看反馈"
	})
	waitUntil(t, tester, time.Second, func() bool {
		return tester.HasText("正在润色…") &&
			tester.HasText("Space") &&
			tester.HasText("跳过润色直接上屏") &&
			tester.HasText("原稿")
	})

	if err := tester.Click("按 Space 跳过润色直接上屏"); err != nil {
		t.Fatalf("click skip polish: %v", err)
	}
	waitCond(t, time.Second, func() bool {
		return ctrl.SkipPolishCalls() == 1
	})

	// When CanSkipPolish=false, the skip chip is hidden.
	ctrl.Publish(func(s *domain.AppSnapshot) {
		s.Capsule.CanSkipPolish = false
	})
	waitUntil(t, tester, time.Second, func() bool {
		return !tester.HasText("跳过润色直接上屏")
	})

	assertCleanReactivity(t, tester)
}

func TestCapsuleTransparentBackgroundRegression(t *testing.T) {
	cases := []struct {
		name       string
		theme      domain.Theme
		dark       bool
		phase      domain.CapsulePhase
		text       string
		resultText string
		manualCopy bool
		msgKey     string
		h          float32
	}{
		{
			name:  "light-compact-listening",
			theme: domain.ThemeLight,
			dark:  false,
			phase: domain.CapsuleListening,
			h:     capsuleCompactHeight,
		},
		{
			name:  "dark-compact-listening",
			theme: domain.ThemeDark,
			dark:  true,
			phase: domain.CapsuleListening,
			h:     capsuleCompactHeight,
		},
		{
			name:  "light-expanded-subtitle",
			theme: domain.ThemeLight,
			dark:  false,
			phase: domain.CapsuleListening,
			text:  "Testing transparent floating capsule with live streaming subtitles.",
			h:     capsuleWindowHeight,
		},
		{
			name:  "dark-expanded-subtitle",
			theme: domain.ThemeDark,
			dark:  true,
			phase: domain.CapsulePolishing,
			text:  "测试深色模式悬浮胶囊背景完全透明且阴影柔和无黑边。",
			h:     capsuleWindowHeight,
		},
		{
			name:    "light-fastpath-success",
			theme:   domain.ThemeLight,
			dark:    false,
			phase:   domain.CapsuleSuccess,
			msgKey:  "capsule.fastPathSuccess",
			h:       capsuleCompactHeight,
		},
		{
			name:    "dark-fastpath-success",
			theme:   domain.ThemeDark,
			dark:    true,
			phase:   domain.CapsuleSuccess,
			msgKey:  "capsule.fastPathSuccess",
			h:       capsuleCompactHeight,
		},
		{
			name:    "dark-polish-skipped-success",
			theme:   domain.ThemeDark,
			dark:    true,
			phase:   domain.CapsuleSuccess,
			msgKey:  "capsule.polishSkipped",
			h:       capsuleCompactHeight,
		},
		{
			name:       "light-manual-copy",
			theme:      domain.ThemeLight,
			dark:       false,
			phase:      domain.CapsuleSuccess,
			resultText: "刚才在评审会上确认的三个关键上线节点已经整理好了，由于切换了桌面空间，请直接复制或插入当前光标处，确保不会丢失任何内容。",
			manualCopy: true,
			h:          capsuleManualCopyHeight,
		},
		{
			name:       "dark-manual-copy",
			theme:      domain.ThemeDark,
			dark:       true,
			phase:      domain.CapsuleSuccess,
			resultText: "刚才在评审会上确认的三个关键上线节点已经整理好了，由于切换了桌面空间，请直接复制或插入当前光标处，确保不会丢失任何内容。",
			manualCopy: true,
			h:          capsuleManualCopyHeight,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			settings := domain.DefaultSettings()
			settings.Language = domain.LanguageChinese
			settings.Theme = tc.theme
			settings.HideCapsuleWhenIdle = false

			ctrl := newFakeController(domain.AppSnapshot{
				Settings: settings,
				Capsule: domain.CapsuleState{
					Phase:           tc.phase,
					Mode:            domain.HotkeyPTT,
					Levels:          []float32{0.2, 0.5, 0.85, 0.6, 0.35},
					Duration:        12 * time.Second,
					PartialText:     tc.text,
					ResultText:      tc.resultText,
					NeedsManualCopy: tc.manualCopy,
					CanSkipPolish:   tc.phase == domain.CapsulePolishing,
					Language:        "zh-CN",
					AudioSource:     "local",
					STTRoute:        "local",
					Message:         domain.Message{Key: tc.msgKey},
				},
			})

			tester := ui.NewTesterWith(
				NewCapsuleView(ctrl, &i18n.Translator{}),
				capsuleWindowWidth,
				tc.h,
				ui.TesterOptions{Dark: tc.dark},
			)
			tester.Advance(100 * time.Millisecond)

			img := tester.Image()
			b := img.Bounds()
			w, h := b.Dx(), b.Dy()
			if w <= 0 || h <= 0 {
				t.Fatalf("empty image bounds: %v", b)
			}

			// Sample all four outer corners of the transparent window canvas.
			corners := [][2]int{
				{b.Min.X + 2, b.Min.Y + 2},
				{b.Max.X - 3, b.Min.Y + 2},
				{b.Min.X + 2, b.Max.Y - 3},
				{b.Max.X - 3, b.Max.Y - 3},
			}
			for _, pt := range corners {
				px := img.RGBAAt(pt[0], pt[1])
				if px.A != 0 {
					t.Fatalf("%s: corner pixel (%d,%d) has non-zero alpha %d (rgba=%+v); overlay background must be fully transparent", tc.name, pt[0], pt[1], px.A, px)
				}
			}

			// Verify outer 1px perimeter stays virtually transparent so box shadows are never hard-clipped.
			var maxEdgeA uint8
			for x := b.Min.X; x < b.Max.X; x++ {
				if a := img.RGBAAt(x, b.Min.Y).A; a > maxEdgeA {
					maxEdgeA = a
				}
				if a := img.RGBAAt(x, b.Max.Y-1).A; a > maxEdgeA {
					maxEdgeA = a
				}
			}
			for y := b.Min.Y; y < b.Max.Y; y++ {
				if a := img.RGBAAt(b.Min.X, y).A; a > maxEdgeA {
					maxEdgeA = a
				}
				if a := img.RGBAAt(b.Max.X-1, y).A; a > maxEdgeA {
					maxEdgeA = a
				}
			}
			if maxEdgeA > 4 {
				t.Fatalf("%s: shadow clipped at window perimeter (max edge alpha=%d > 4)", tc.name, maxEdgeA)
			}

			// Also confirm the pill itself actually rendered opaque pixels near the bottom-center.
			centerY := b.Max.Y - 40
			centerPx := img.RGBAAt(b.Min.X+w/2, centerY)
			if centerPx.A < 200 {
				t.Fatalf("%s: expected opaque pill at center (%d,%d), got alpha=%d", tc.name, b.Min.X+w/2, centerY, centerPx.A)
			}

			assertCleanReactivity(t, tester)
		})
	}
}

func TestCapsuleFastPathAndPolishSkippedSuccess(t *testing.T) {
	settings := domain.DefaultSettings()
	settings.Language = domain.LanguageChinese
	settings.Theme = domain.ThemeDark

	ctrl := newFakeController(domain.AppSnapshot{
		Settings: settings,
		Capsule: domain.CapsuleState{
			Phase:   domain.CapsuleSuccess,
			Message: domain.Message{Key: "capsule.fastPathSuccess"},
		},
	})

	tester := ui.NewTesterWith(
		NewCapsuleView(ctrl, &i18n.Translator{}),
		capsuleWindowWidth,
		capsuleCompactHeight,
		ui.TesterOptions{Dark: true},
	)

	waitUntil(t, tester, time.Second, func() bool {
		return tester.HasExactText("快速直出 · 无需润色")
	})
	tester.Advance(100 * time.Millisecond)

	// Verify transparent corners on fast-path success pill.
	img := tester.Image()
	b := img.Bounds()
	if px := img.RGBAAt(b.Min.X+2, b.Min.Y+2); px.A != 0 {
		t.Fatalf("expected transparent top-left corner for fast-path capsule, got %+v", px)
	}
	if px := img.RGBAAt(b.Min.X+b.Dx()/2, b.Max.Y-40); px.A < 200 {
		t.Fatalf("expected opaque fast-path capsule pill, got alpha=%d", px.A)
	}

	// Switch to English fast-path message while remaining in CapsuleSuccess.
	ctrl.Publish(func(s *domain.AppSnapshot) {
		s.Settings.Language = domain.LanguageEnglish
		s.Settings.Theme = domain.ThemeLight
	})
	waitUntil(t, tester, time.Second, func() bool {
		return tester.HasExactText("Fast path · No polish needed")
	})

	// Switch to polishSkipped in Chinese and English and confirm full untruncated copy.
	ctrl.Publish(func(s *domain.AppSnapshot) {
		s.Settings.Language = domain.LanguageChinese
		s.Capsule.Message = domain.Message{Key: "capsule.polishSkipped"}
	})
	waitUntil(t, tester, time.Second, func() bool {
		return tester.HasExactText("已跳过润色 · 原文上屏")
	})

	ctrl.Publish(func(s *domain.AppSnapshot) {
		s.Settings.Language = domain.LanguageEnglish
	})
	waitUntil(t, tester, time.Second, func() bool {
		return tester.HasExactText("Polish skipped · Inserted raw")
	})

	// Verify transparent corners remain intact for polishSkipped as well.
	imgSkipped := tester.Image()
	bs := imgSkipped.Bounds()
	if px := imgSkipped.RGBAAt(bs.Max.X-3, bs.Min.Y+2); px.A != 0 {
		t.Fatalf("expected transparent top-right corner for polishSkipped capsule, got %+v", px)
	}

	assertCleanReactivity(t, tester)
}

func TestCapsuleManualCopyPopoverInteractions(t *testing.T) {
	settings := domain.DefaultSettings()
	settings.Language = domain.LanguageChinese
	settings.Theme = domain.ThemeDark
	settings.HideCapsuleWhenIdle = true

	sampleText := "刚才讨论的发布计划已经同步到文档里，下午三点前我们再确认一遍灰度名单和回滚预案。"
	ctrl := newFakeController(domain.AppSnapshot{
		Settings: settings,
		Capsule: domain.CapsuleState{
			Phase:           domain.CapsuleIdle,
			NeedsManualCopy: true,
			ResultText:      sampleText,
		},
	})

	if w, h := desiredCapsuleSize(ctrl.Snapshot().Capsule); w != capsuleWindowWidth || h != capsuleManualCopyHeight {
		t.Fatalf("expected manual copy size %dx%d, got %dx%d", capsuleWindowWidth, capsuleManualCopyHeight, w, h)
	}

	tester := ui.NewTesterWith(
		NewCapsuleView(ctrl, &i18n.Translator{}),
		capsuleWindowWidth,
		capsuleManualCopyHeight,
		ui.TesterOptions{Dark: true},
	)

	// Even with Phase=CapsuleIdle & HideCapsuleWhenIdle=true, manual-copy popover stays visible.
	waitUntil(t, tester, time.Second, func() bool {
		return tester.HasText("窗口已切换 · 已存入历史") &&
			tester.HasText(sampleText) &&
			tester.HasText("复制文本") &&
			tester.HasText("插入当前窗口")
	})

	// Click "复制文本" -> calls CopyCapsuleResult.
	if err := tester.Click("复制文本"); err != nil {
		t.Fatalf("click copy result: %v", err)
	}
	waitCond(t, time.Second, func() bool {
		return ctrl.CopyResultCalls() == 1
	})

	// Click "插入当前窗口" -> calls InsertCapsuleResultHere.
	if err := tester.Click("插入当前窗口"); err != nil {
		t.Fatalf("click insert here: %v", err)
	}
	waitCond(t, time.Second, func() bool {
		return ctrl.InsertHereCalls() == 1
	})

	// Click close button -> calls CancelRecording.
	if err := tester.Click("关闭"); err != nil {
		t.Fatalf("click close manual copy: %v", err)
	}
	waitCond(t, time.Second, func() bool {
		return ctrl.CancelCalls() == 1
	})

	// Transition to English + copied confirmation pill.
	ctrl.Publish(func(s *domain.AppSnapshot) {
		s.Settings.Language = domain.LanguageEnglish
		s.Capsule = domain.CapsuleState{
			Phase:   domain.CapsuleSuccess,
			Message: domain.Message{Key: "capsule.copied"},
		}
	})
	waitUntil(t, tester, time.Second, func() bool {
		return tester.HasExactText("Copied to clipboard")
	})

	assertCleanReactivity(t, tester)
}

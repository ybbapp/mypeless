package overlay

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
)

func TestRevisionTimeline(t *testing.T) {
	var timeline *ui.Timeline
	var flash, fade *ui.Memo[float32]
	ui.NewTester(func() {
		timeline, flash, fade = newRevisionTimeline()
	}, 100, 100)
	timeline.Seek(400 * time.Millisecond)
	if flash.Get() <= 0 || flash.Get() >= 0.15 {
		t.Fatal(flash.Get())
	}
	timeline.Seek(450 * time.Millisecond)
	if flash.Get() != 0 {
		t.Fatal(flash.Get())
	}
	timeline.Seek(1800 * time.Millisecond)
	if fade.Get() != 1 {
		t.Fatal(fade.Get())
	}
	timeline.Seek(2000 * time.Millisecond)
	if fade.Get() <= 0 || fade.Get() >= 1 {
		t.Fatal(fade.Get())
	}
	timeline.Seek(2200 * time.Millisecond)
	if fade.Get() != 0 {
		t.Fatal(fade.Get())
	}
}

func TestCapsuleLiveRevision(t *testing.T) {
	settings := domain.DefaultSettings()
	settings.Language = domain.LanguageChinese
	ctrl := newFakeController(domain.AppSnapshot{Settings: settings, Capsule: domain.CapsuleState{
		Phase: domain.CapsuleListening, Mode: domain.HotkeyPTT, STTModel: "SenseVoiceSmall", PartialText: "帮我定明天下午三点的会议",
	}})
	tester := ui.NewTester(NewCapsuleView(ctrl, &i18n.Translator{}), capsuleWindowWidth, capsuleWindowHeight)
	wait := func(text string) {
		t.Helper()
		waitUntil(t, tester, time.Second, func() bool { return tester.HasExactText(text) })
	}
	revise := func(seq uint64, oldText, newText string) {
		ctrl.Publish(func(snap *domain.AppSnapshot) {
			snap.Capsule.PartialText = "帮我定" + newText + "的会议"
			snap.Capsule.LiveRevision = &domain.LiveRevision{Revision: seq, OldText: oldText, NewText: newText}
		})
		wait("✦ 已更新：" + oldText + " → " + newText)
	}
	wait("SenseVoiceSmall")
	revise(1, "明天下午三点", "后天上午十点")
	tester.Advance(time.Second)
	ctrl.Publish(func(snap *domain.AppSnapshot) {
		snap.Capsule.Levels = []float32{0.7}
		snap.Capsule.Duration = time.Second
	})
	wait("00:01")
	if !tester.HasExactText("✦ 已更新：明天下午三点 → 后天上午十点") {
		t.Fatal(tester.Texts())
	}
	tester.Advance(time.Second)
	if !tester.HasExactText("✦ 已更新：明天下午三点 → 后天上午十点") {
		t.Fatal(tester.Texts())
	}
	tester.Advance(220 * time.Millisecond)
	wait("SenseVoiceSmall")
	revise(2, "十点", "九点")
	tester.Advance(time.Second)
	revise(3, "九点", "八点")
	tester.Advance(600 * time.Millisecond)
	if !tester.HasExactText("✦ 已更新：九点 → 八点") || tester.HasText("十点 → 九点") {
		t.Fatal(tester.Texts())
	}
	ctrl.Publish(func(snap *domain.AppSnapshot) { snap.Capsule.LiveRevision = nil })
	wait("SenseVoiceSmall")
	revise(4, "八点", "七点")
	ctrl.Publish(func(snap *domain.AppSnapshot) { snap.Capsule.Phase = domain.CapsuleTranscribing })
	waitUntil(t, tester, time.Second, func() bool { return !tester.HasText("已更新") })
}

func TestCapsuleWindowOptions(t *testing.T) {
	ctrl := newFakeController(domain.AppSnapshot{})
	opts := CapsuleWindowOptions(ctrl, &i18n.Translator{})

	if !opts.Frameless || !opts.Transparent || !opts.AlwaysOnTop || !opts.Panel || opts.DisableFocus {
		t.Fatalf("unexpected window flags (want non-activating focusable Panel): %+v", opts)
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

	// Verify desired window height fits 1-line subtitle tightly and compacts without it.
	if _, h := desiredCapsuleSize(ctrl.Snapshot().Capsule); h != capsuleSubtitle1LineHeight {
		t.Fatalf("expected 1-line subtitle height %d, got %d", capsuleSubtitle1LineHeight, h)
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
			Phase:             domain.CapsuleIdle,
			NeedsManualCopy:   true,
			CopiedToClipboard: true,
			ResultText:        sampleText,
		},
	})

	if w, h := desiredCapsuleSize(ctrl.Snapshot().Capsule); w != capsuleWindowWidth || h != capsuleManualCopyHeight {
		t.Fatalf("expected 2-line recovery size %dx%d, got %dx%d", capsuleWindowWidth, capsuleManualCopyHeight, w, h)
	}

	tester := ui.NewTesterWith(
		NewCapsuleView(ctrl, &i18n.Translator{}),
		capsuleWindowWidth,
		capsuleManualCopyHeight,
		ui.TesterOptions{Dark: true},
	)

	// Even with Phase=CapsuleIdle & HideCapsuleWhenIdle=true, recovery bar stays visible.
	waitUntil(t, tester, time.Second, func() bool {
		return tester.HasText("已复制 · ⌘V 粘贴") &&
			tester.HasText(sampleText) &&
			tester.HasText("复制") &&
			tester.HasText("插入当前窗口")
	})

	// Click "复制" -> calls CopyCapsuleResult.
	if err := tester.Click("复制"); err != nil {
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

	// When original target drifted, primary button becomes "插回 Herdr" + secondary "插入当前".
	ctrl.Publish(func(s *domain.AppSnapshot) {
		s.Capsule.FocusDrifted = true
		s.Capsule.ReturnAppName = "Herdr"
	})
	waitUntil(t, tester, time.Second, func() bool {
		return tester.HasText("插回 Herdr") && tester.HasText("插入当前")
	})
	if err := tester.Click("插回 Herdr"); err != nil {
		t.Fatalf("click insert into original: %v", err)
	}
	waitCond(t, time.Second, func() bool {
		return ctrl.InsertOriginalCalls() == 1
	})
	if err := tester.Click("插入当前"); err != nil {
		t.Fatalf("click insert current short: %v", err)
	}
	waitCond(t, time.Second, func() bool {
		return ctrl.InsertHereCalls() == 2
	})

	// Password field skipped state renders clean non-copied title.
	ctrl.Publish(func(s *domain.AppSnapshot) {
		s.Capsule.CopiedToClipboard = false
		s.Capsule.FocusDrifted = false
		s.Capsule.ReturnAppName = ""
		s.Capsule.Message = domain.Message{Key: "capsule.errors.secure_field"}
	})
	waitUntil(t, tester, time.Second, func() bool {
		return tester.HasText("密码框已跳过")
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

func TestCapsuleDesiredSizeDynamicFit(t *testing.T) {
	cases := []struct {
		name string
		cs   domain.CapsuleState
		want int
	}{
		{
			name: "compact idle",
			cs:   domain.CapsuleState{Phase: domain.CapsuleIdle},
			want: capsuleCompactHeight,
		},
		{
			name: "compact listening without subtitle",
			cs:   domain.CapsuleState{Phase: domain.CapsuleListening},
			want: capsuleCompactHeight,
		},
		{
			name: "1-line subtitle",
			cs:   domain.CapsuleState{Phase: domain.CapsuleListening, PartialText: "今天下午三点开评审会"},
			want: capsuleSubtitle1LineHeight,
		},
		{
			name: "2-line subtitle",
			cs:   domain.CapsuleState{Phase: domain.CapsuleListening, PartialText: "第一行内容\n第二行内容"},
			want: capsuleSubtitle2LineHeight,
		},
		{
			name: "3-line subtitle",
			cs:   domain.CapsuleState{Phase: domain.CapsulePolishing, PolishedText: "第一行\n第二行\n第三行"},
			want: capsuleSubtitle3LineHeight,
		},
		{
			name: "4-line subtitle enters typewriter paper mode",
			cs:   domain.CapsuleState{Phase: domain.CapsulePolishing, PolishedText: "第一行\n第二行\n第三行\n第四行"},
			want: desiredTypewriterCapsuleHeight(4),
		},
		{
			name: "7-line subtitle grows typewriter paper upward",
			cs:   domain.CapsuleState{Phase: domain.CapsuleListening, PartialText: "第一行\n第二行\n第三行\n第四行\n第五行\n第六行\n第七行"},
			want: desiredTypewriterCapsuleHeight(7),
		},
		{
			name: "14-line subtitle caps at max typewriter height",
			cs:   domain.CapsuleState{Phase: domain.CapsuleListening, PartialText: "1\n2\n3\n4\n5\n6\n7\n8\n9\n10\n11\n12\n13\n14"},
			want: capsuleTypewriterMaxHeight,
		},
		{
			name: "1-line recovery bar",
			cs: domain.CapsuleState{
				Phase:             domain.CapsuleError,
				NeedsManualCopy:   true,
				CopiedToClipboard: true,
				ResultText:        "短句恢复内容",
			},
			want: capsuleRecovery1LineHeight,
		},
		{
			name: "2-line recovery bar",
			cs: domain.CapsuleState{
				Phase:             domain.CapsuleError,
				NeedsManualCopy:   true,
				CopiedToClipboard: true,
				ResultText:        "刚才讨论的发布计划已经同步到文档里，下午三点前我们再确认一遍灰度名单和回滚预案。",
			},
			want: capsuleManualCopyHeight,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w, h := desiredCapsuleSize(tc.cs)
			if w != capsuleWindowWidth || h != tc.want {
				t.Fatalf("desiredCapsuleSize() = %dx%d, want %dx%d", w, h, capsuleWindowWidth, tc.want)
			}
			// Also verify rendering at exact dynamic height does not clip shadows.
			settings := domain.DefaultSettings()
			settings.Language = domain.LanguageChinese
			settings.Theme = domain.ThemeDark
			settings.HideCapsuleWhenIdle = false
			ctrl := newFakeController(domain.AppSnapshot{Settings: settings, Capsule: tc.cs})
			tester := ui.NewTesterWith(NewCapsuleView(ctrl, &i18n.Translator{}), float32(w), float32(h), ui.TesterOptions{Dark: true})
			tester.Advance(60 * time.Millisecond)
			img := tester.Image()
			b := img.Bounds()
			var maxEdgeA uint8
			for x := b.Min.X; x < b.Max.X; x++ {
				maxEdgeA = max(maxEdgeA, img.RGBAAt(x, b.Min.Y).A, img.RGBAAt(x, b.Max.Y-1).A)
			}
			for y := b.Min.Y; y < b.Max.Y; y++ {
				maxEdgeA = max(maxEdgeA, img.RGBAAt(b.Min.X, y).A, img.RGBAAt(b.Max.X-1, y).A)
			}
			if maxEdgeA > 4 {
				t.Fatalf("%s: shadow clipped at dynamic height %d (maxEdgeA=%d > 4)", tc.name, h, maxEdgeA)
			}
		})
	}
}

func TestCapsuleFocusDriftReturnButton(t *testing.T) {
	settings := domain.DefaultSettings()
	settings.Language = domain.LanguageChinese
	settings.Theme = domain.ThemeDark

	ctrl := newFakeController(domain.AppSnapshot{
		Settings: settings,
		Capsule: domain.CapsuleState{
			Phase:         domain.CapsuleListening,
			Mode:          domain.HotkeyPTT,
			Levels:        []float32{0.3, 0.7, 0.5},
			Duration:      5 * time.Second,
			AudioSource:   "local",
			STTRoute:      "local",
			FocusDrifted:  true,
			ReturnAppName: "Herdr",
		},
	})

	tester := ui.NewTesterWith(NewCapsuleView(ctrl, &i18n.Translator{}), capsuleWindowWidth, capsuleCompactHeight, ui.TesterOptions{Dark: true})
	waitUntil(t, tester, time.Second, func() bool {
		return tester.HasText("回到 Herdr")
	})

	if err := tester.Click("回到 Herdr"); err != nil {
		t.Fatalf("click return to app during listening: %v", err)
	}
	waitCond(t, time.Second, func() bool {
		return ctrl.ReturnTargetCalls() == 1
	})

	// Clearing FocusDrifted hides the return button and restores the route pill.
	ctrl.Publish(func(s *domain.AppSnapshot) {
		s.Capsule.FocusDrifted = false
	})
	waitUntil(t, tester, time.Second, func() bool {
		return !tester.HasText("回到 Herdr") && tester.HasText("本机 · 本地识别")
	})

	// Polishing with FocusDrifted in English shows "Back to Cursor".
	ctrl.Publish(func(s *domain.AppSnapshot) {
		s.Settings.Language = domain.LanguageEnglish
		s.Capsule.Phase = domain.CapsulePolishing
		s.Capsule.CanSkipPolish = true
		s.Capsule.FocusDrifted = true
		s.Capsule.ReturnAppName = "Cursor"
	})
	waitUntil(t, tester, time.Second, func() bool {
		return tester.HasText("Back to Cursor")
	})
	if err := tester.Click("Back to Cursor"); err != nil {
		t.Fatalf("click return to app during polishing: %v", err)
	}
	waitCond(t, time.Second, func() bool {
		return ctrl.ReturnTargetCalls() == 2
	})

	assertCleanReactivity(t, tester)
}

func TestWrapTranscriptWindowRollingAndMixedLanguages(t *testing.T) {
	// 1. <= 3 lines stays un-scrolled.
	short := wrapTranscriptWindow("你好世界，今天天气不错", 20, 3)
	if short.Scrolled {
		t.Fatalf("expected short text not scrolled, got %+v", short)
	}
	if len(short.Lines) != 2 || short.Lines[0] != "你好世界，今天天气不" || short.Lines[1] != "错" {
		t.Fatalf("unexpected short wrap: %+v", short.Lines)
	}

	// 2. Growing past 3 lines scrolls out only whole line 1 while keeping lines 2-3 stable.
	base := "The quick brown fox jumps over the lazy dog"
	w3 := wrapTranscriptWindow(base, 15, 3)
	if w3.Scrolled {
		t.Fatalf("expected 3 lines not scrolled, got %+v", w3)
	}
	want3 := []string{"The quick brown", "fox jumps over", "the lazy dog"}
	if len(w3.Lines) != 3 || w3.Lines[0] != want3[0] || w3.Lines[1] != want3[1] || w3.Lines[2] != want3[2] {
		t.Fatalf("got %q, want %q", w3.Lines, want3)
	}

	w4 := wrapTranscriptWindow(base+" and runs away", 15, 3)
	if !w4.Scrolled {
		t.Fatalf("expected 4 lines to set Scrolled=true, got %+v", w4)
	}
	want4 := []string{"fox jumps over", "the lazy dog", "and runs away"}
	if len(w4.Lines) != 3 || w4.Lines[0] != want4[0] || w4.Lines[1] != want4[1] || w4.Lines[2] != want4[2] {
		t.Fatalf("expected whole-line scroll keeping prior lines stable: got %q, want %q", w4.Lines, want4)
	}

	// 3. Mixed CJK + English avoids splitting English words mid-word.
	mixed := wrapTranscriptWindow("请帮我把 Mypeless 的 streaming 功能上线", 16, 3)
	if !mixed.Scrolled {
		t.Fatalf("expected mixed text to scroll to latest 3 lines, got %+v", mixed)
	}
	wantMixed := []string{"Mypeless 的", "streaming 功能上", "线"}
	if len(mixed.Lines) != 3 || mixed.Lines[0] != wantMixed[0] || mixed.Lines[1] != wantMixed[1] || mixed.Lines[2] != wantMixed[2] {
		t.Fatalf("mixed wrap split word unexpectedly: got %q, want %q", mixed.Lines, wantMixed)
	}

	// 4. Respects explicit \n and \r\n newlines and skips empty lines.
	multi := wrapTranscriptWindow("第一点：接口对齐\r\n\r\n第二点：灰度发布\n第三点：观察延迟\n第四点：全量上线\n", 56, 3)
	if !multi.Scrolled {
		t.Fatalf("expected 4 newline-separated items to scroll, got %+v", multi)
	}
	wantMulti := []string{"第二点：灰度发布", "第三点：观察延迟", "第四点：全量上线"}
	if len(multi.Lines) != 3 || multi.Lines[0] != wantMulti[0] || multi.Lines[1] != wantMulti[1] || multi.Lines[2] != wantMulti[2] {
		t.Fatalf("newline wrap got %q, want %q", multi.Lines, wantMulti)
	}

	// 5. Oversized contiguous ASCII token wraps cleanly without overflowing maxCols.
	longTok := wrapTranscriptWindow("abcdefghijklmnopqrstuvwxyz", 10, 3)
	if longTok.Scrolled || len(longTok.Lines) != 3 || longTok.Lines[0] != "abcdefghij" || longTok.Lines[1] != "klmnopqrst" || longTok.Lines[2] != "uvwxyz" {
		t.Fatalf("oversized token wrap got %+v", longTok)
	}
}

func TestCapsulePolishingStreamingTranslateAndSkip(t *testing.T) {
	settings := domain.DefaultSettings()
	settings.Language = domain.LanguageChinese
	settings.Theme = domain.ThemeDark
	settings.AutoPolish = true

	ctrl := newFakeController(domain.AppSnapshot{
		Settings: settings,
		Capsule: domain.CapsuleState{
			Phase:         domain.CapsulePolishing,
			Mode:          domain.HotkeyPTT,
			CanSkipPolish: true,
			PartialText:   "嗯就是说这个版本我们可以先灰度发布然后观察一下延迟指标",
			AIProvider:    "deepseek",
			AIModel:       "deepseek-chat",
			STTModel:      "Apple Speech",
		},
	})

	tester := ui.NewTesterWith(
		NewCapsuleView(ctrl, &i18n.Translator{}),
		capsuleWindowWidth,
		capsuleTypewriterMaxHeight,
		ui.TesterOptions{Dark: true},
	)

	// 1. Before first AI token arrives: shows Draft badge, raw draft text, AI model badge, no streaming cursor.
	waitUntil(t, tester, time.Second, func() bool {
		return tester.HasText("正在润色…") &&
			tester.HasText("原稿") &&
			tester.HasText("DeepSeek Chat · DeepSeek") &&
			tester.HasText("嗯就是说这个版本") &&
			!tester.HasText("AI 润色") &&
			!tester.HasText("Streaming cursor")
	})

	// 2. First AI token streams in: switches smoothly to AI Polish badge + PolishedText + breathing cursor.
	ctrl.Publish(func(s *domain.AppSnapshot) {
		s.Capsule.PolishedText = "这个版本可以先进行灰度发布，\n随后重点观察首字延迟和整体耗时，\n确认稳定后再推进全量上线，\n并同步更新发布记录。"
	})
	waitUntil(t, tester, time.Second, func() bool {
		return tester.HasText("AI 润色") &&
			!tester.HasText("原稿") &&
			tester.HasText("Streaming cursor")
	})
	// Advance virtual animation time so Revealer finishes draining all 4 lines deterministically.
	for range 40 {
		tester.Advance(40 * time.Millisecond)
	}
	waitUntil(t, tester, time.Second, func() bool {
		return tester.HasText("这个版本可以先进行灰度发布，") &&
			tester.HasText("随后重点观察首字延迟和整体耗时，") &&
			tester.HasText("确认稳定后再推进全量上线，") &&
			tester.HasText("并同步更新发布记录。")
	})

	// Verify typewriter split order: line 1 feeds upward into Paper Sheet while
	// lines 2, 3, 4 occupy the bottom 3-line Live Carriage in monotonic order.
	r1, ok1 := tester.Find("这个版本可以先进行灰度发布，")
	r2, ok2 := tester.Find("随后重点观察首字延迟和整体耗时，")
	r3, ok3 := tester.Find("确认稳定后再推进全量上线，")
	r4, ok4 := tester.Find("并同步更新发布记录。")
	if !ok1 || !ok2 || !ok3 || !ok4 {
		t.Fatalf("expected all 4 transcript line rects, got ok=(%v,%v,%v,%v)", ok1, ok2, ok3, ok4)
	}
	if !(r1.Y < r2.Y && r2.Y < r3.Y && r3.Y < r4.Y) {
		t.Fatalf("expected monotonic top-to-bottom typewriter order, got y=(%.1f, %.1f, %.1f, %.1f)", r1.Y, r2.Y, r3.Y, r4.Y)
	}
	if dy := r3.Y - r2.Y; dy < 18 || dy > 26 {
		t.Fatalf("expected carriage single-line pitch ~22px, got %.1f", dy)
	}
	if dy := r4.Y - r3.Y; dy < 18 || dy > 26 {
		t.Fatalf("expected carriage single-line pitch ~22px, got %.1f", dy)
	}

	// Space skip button remains interactive during streaming.
	if err := tester.Click("按 Space 跳过润色直接上屏"); err != nil {
		t.Fatalf("click skip polish during streaming: %v", err)
	}
	waitCond(t, time.Second, func() bool {
		return ctrl.SkipPolishCalls() == 1
	})

	// 3. Translate mode shows translating header & AI Translate badge.
	ctrl.Publish(func(s *domain.AppSnapshot) {
		s.Capsule.Mode = domain.HotkeyTranslate
		s.Capsule.PolishedText = "Let's roll out this release gradually and monitor latency."
	})
	waitUntil(t, tester, time.Second, func() bool {
		return tester.HasText("正在翻译…") &&
			tester.HasText("AI 翻译") &&
			tester.HasText("Let's roll out this release gradually")
	})

	// 4. capsuleHasSubtitleArea expands tightly when only PolishedText is present.
	onlyPolished := domain.CapsuleState{
		Phase:        domain.CapsulePolishing,
		PolishedText: "Polished output",
	}
	if !capsuleHasSubtitleArea(onlyPolished) {
		t.Fatal("expected capsuleHasSubtitleArea=true when PolishedText is non-empty")
	}
	if _, h := desiredCapsuleSize(onlyPolished); h != capsuleSubtitle1LineHeight {
		t.Fatalf("expected 1-line subtitle height %d for PolishedText, got %d", capsuleSubtitle1LineHeight, h)
	}

	assertCleanReactivity(t, tester)
}

func TestCapsuleModelBadgesAndLongNameTruncation(t *testing.T) {
	// 1. Unit checks for resolveCapsuleModelBadge priority, formal formatting & width hiding.
	if lbl, isAI := resolveCapsuleModelBadge(domain.AppSnapshot{
		Settings: domain.Settings{AutoPolish: true},
		Capsule: domain.CapsuleState{
			Phase:      domain.CapsuleListening,
			AIProvider: "openai",
			AIModel:    "gpt-4o-mini",
			STTModel:   "Apple Speech",
		},
	}); lbl != "GPT-4o Mini · OpenAI" || !isAI {
		t.Fatalf("expected GPT-4o Mini · OpenAI (AI), got %q isAI=%v", lbl, isAI)
	}

	if lbl, isAI := resolveCapsuleModelBadge(domain.AppSnapshot{
		Settings: domain.Settings{AutoPolish: true},
		Capsule: domain.CapsuleState{
			Phase:      domain.CapsuleListening,
			AIProvider: "codex",
			AIModel:    "happeny/gpt-6-luna",
		},
	}); lbl != "GPT-6 Luna · Codex" || !isAI {
		t.Fatalf("expected GPT-6 Luna · Codex (AI), got %q isAI=%v", lbl, isAI)
	}

	// Narrow width budget hides "· Provider" first while keeping the formal model name intact.
	if got := formatAIModelBadgeFit("openai", "gpt-4o-mini", 95); got != "GPT-4o Mini" {
		t.Fatalf("narrow formatAIModelBadgeFit = %q, want GPT-4o Mini", got)
	}
	if got := formatAIModelBadgeFit("openai", "gpt-4o-mini", 160); got != "GPT-4o Mini · OpenAI" {
		t.Fatalf("wide formatAIModelBadgeFit = %q, want GPT-4o Mini · OpenAI", got)
	}

	if lbl, isAI := resolveCapsuleModelBadge(domain.AppSnapshot{
		Settings: domain.Settings{AutoPolish: false},
		Capsule: domain.CapsuleState{
			Phase:    domain.CapsuleListening,
			Mode:     domain.HotkeyPTT,
			AIModel:  "gpt-4o-mini",
			STTModel: "Apple Speech",
		},
	}); lbl != "Apple Speech" || isAI {
		t.Fatalf("expected STT fallback Apple Speech when AutoPolish=false, got %q isAI=%v", lbl, isAI)
	}

	if lbl, isAI := resolveCapsuleModelBadge(domain.AppSnapshot{
		Settings: domain.Settings{AutoPolish: false},
		Capsule: domain.CapsuleState{
			Phase:      domain.CapsuleListening,
			Mode:       domain.HotkeyTranslate,
			AIProvider: "custom",
			AIModel:    "qwen2.5-72b",
			STTModel:   "whisper-1",
		},
	}); lbl != "Qwen 2.5 72B" || !isAI {
		t.Fatalf("expected custom AI model Qwen 2.5 72B in translate mode, got %q isAI=%v", lbl, isAI)
	}

	// 2. Render Listening -> Transcribing -> Polishing with model badge transitions and overlong model name.
	settings := domain.DefaultSettings()
	settings.Language = domain.LanguageEnglish
	settings.Theme = domain.ThemeLight
	settings.AutoPolish = false

	ctrl := newFakeController(domain.AppSnapshot{
		Settings: settings,
		Capsule: domain.CapsuleState{
			Phase:       domain.CapsuleListening,
			Mode:        domain.HotkeyPTT,
			Levels:      []float32{0.3, 0.7, 0.5},
			Duration:    5 * time.Second,
			PartialText: "Testing pure dictation model badge",
			STTModel:    "whisper-1",
		},
	})

	tester := ui.NewTesterWith(
		NewCapsuleView(ctrl, &i18n.Translator{}),
		capsuleWindowWidth,
		capsuleWindowHeight,
		ui.TesterOptions{Dark: false},
	)

	// Pure dictation shows STT model badge.
	waitUntil(t, tester, time.Second, func() bool {
		return tester.HasText("whisper-1")
	})

	// Enable AutoPolish with a very long model name in Transcribing -> hides provider suffix and renders without clipping window perimeter.
	longModel := "anthropic/claude-3.7-sonnet-20250219-extended-thinking-preview-super-long-name"
	wantLongCompact := domain.FormatModelDisplayName(longModel, "")
	ctrl.Publish(func(s *domain.AppSnapshot) {
		s.Settings.AutoPolish = true
		s.Capsule.Phase = domain.CapsuleTranscribing
		s.Capsule.AIProvider = "openrouter"
		s.Capsule.AIModel = longModel
	})
	waitUntil(t, tester, time.Second, func() bool {
		return tester.HasText(wantLongCompact) && !tester.HasText("OpenRouter")
	})
	tester.Advance(100 * time.Millisecond)

	// Confirm the capsule stays cleanly within transparent bounds despite the overlong model name.
	img := tester.Image()
	b := img.Bounds()
	if px := img.RGBAAt(b.Max.X-2, b.Min.Y+2); px.A != 0 {
		t.Fatalf("overlong model name broke transparent corner alpha=%d", px.A)
	}
	if px := img.RGBAAt(b.Max.X-1, b.Min.Y+b.Dy()/2); px.A > 4 {
		t.Fatalf("overlong model name overflowed right window edge alpha=%d", px.A)
	}

	assertCleanReactivity(t, tester)
}

func TestCapsuleWatchListeningDisplay(t *testing.T) {
	settings := domain.DefaultSettings()
	settings.Language = domain.LanguageChinese
	settings.Theme = domain.ThemeLight

	ctrl := newFakeController(domain.AppSnapshot{
		Settings: settings,
		Capsule: domain.CapsuleState{
			Phase:       domain.CapsuleListening,
			Mode:        domain.HotkeyPTT,
			Message:     domain.Message{Key: "capsule.watchListening", Args: []any{"Apple Watch"}},
			AudioSource: "watch",
			STTRoute:    "local",
		},
	})

	tester := ui.NewTester(NewCapsuleView(ctrl, &i18n.Translator{}), capsuleWindowWidth, capsuleWindowHeight)
	waitUntil(t, tester, time.Second, func() bool {
		return tester.HasText("Apple Watch 聆听中…") && tester.HasText("手表 · 本地识别")
	})

	ctrl.Publish(func(s *domain.AppSnapshot) {
		s.Settings.Language = domain.LanguageEnglish
	})
	waitUntil(t, tester, time.Second, func() bool {
		return tester.HasText("Apple Watch listening…") && tester.HasText("Watch · On-device")
	})

	assertCleanReactivity(t, tester)
}

type fakePaperController struct {
	*fakeController

	paperMu    sync.Mutex
	paperEdits []string
}

func newFakePaperController(initial domain.AppSnapshot) *fakePaperController {
	return &fakePaperController{
		fakeController: newFakeController(initial),
	}
}

func (f *fakePaperController) ApplyLivePaperEdit(_ context.Context, editedFullText string) error {
	f.paperMu.Lock()
	f.paperEdits = append(f.paperEdits, editedFullText)
	f.paperMu.Unlock()
	return nil
}

func (f *fakePaperController) PaperEdits() []string {
	f.paperMu.Lock()
	defer f.paperMu.Unlock()
	out := make([]string, len(f.paperEdits))
	copy(out, f.paperEdits)
	return out
}

type atomicBoundsWindow struct {
	bounds []mygo.Rectangle
	shows  int
	hides  int
}

func (w *atomicBoundsWindow) SetSize(int, int)             {}
func (w *atomicBoundsWindow) SetPosition(int, int)         {}
func (w *atomicBoundsWindow) SetBounds(r mygo.Rectangle)   { w.bounds = append(w.bounds, r) }
func (w *atomicBoundsWindow) ShowInactive()                { w.shows++ }
func (w *atomicBoundsWindow) Hide()                        { w.hides++ }

func TestCapsuleBottomAnchoredUpwardGrowth(t *testing.T) {
	// Standard macOS display with 25px menu bar and 875px usable height -> bottom = 900.
	area := mygo.Rectangle{X: 0, Y: 25, Width: 1440, Height: 875}
	screen := func() (mygo.Rectangle, bool) { return area, true }

	var win atomicBoundsWindow
	p := capsulePlacement{width: capsuleWindowWidth, height: capsuleCompactHeight}

	heights := []int{
		capsuleCompactHeight,       // 78
		capsuleSubtitle1LineHeight, // 138
		capsuleSubtitle2LineHeight, // 160
		capsuleSubtitle3LineHeight, // 182
		248,                        // 4 lines
		288,                        // 6 lines
		348,                        // 9 lines
		capsuleTypewriterMaxHeight, // 380
	}

	wantBottomY := area.Y + area.Height - capsuleScreenBottomMargin // 890
	prevY := 1 << 30
	for _, h := range heights {
		p.apply(&win, true, capsuleWindowWidth, h, screen)
		got := win.bounds[len(win.bounds)-1]
		if got.Height != h {
			t.Fatalf("height=%d: got bounds height %d", h, got.Height)
		}
		if gotBottom := got.Y + got.Height; gotBottom != wantBottomY {
			t.Fatalf("height=%d: bottomY=%d, want constant %d (bounds=%+v)", h, gotBottom, wantBottomY, got)
		}
		if got.Y >= prevY {
			t.Fatalf("height=%d: expected upward growth (Y=%d < prevY=%d)", h, got.Y, prevY)
		}
		if got.Y < area.Y {
			t.Fatalf("height=%d: top edge Y=%d intruded above menu bar area.Y=%d", h, got.Y, area.Y)
		}
		prevY = got.Y
	}
	if win.shows != 1 {
		t.Fatalf("shows=%d, want 1", win.shows)
	}

	// Short display safe-area clamp: window must never intrude above menu bar
	// area.Y or overflow below area.Y + area.Height.
	shortArea := mygo.Rectangle{X: 0, Y: 38, Width: 1280, Height: 320}
	clamped := computeBottomAnchoredBounds(capsuleWindowWidth, capsuleTypewriterMaxHeight, shortArea)
	if clamped.Y < shortArea.Y {
		t.Fatalf("short display Y=%d < area.Y=%d", clamped.Y, shortArea.Y)
	}
	if clamped.Y+clamped.Height > shortArea.Y+shortArea.Height {
		t.Fatalf("short display bottom %d > work area bottom %d", clamped.Y+clamped.Height, shortArea.Y+shortArea.Height)
	}
}

func TestTypewriterPaperScrollFollowAndManualPause(t *testing.T) {
	settings := domain.DefaultSettings()
	settings.Language = domain.LanguageChinese
	settings.Theme = domain.ThemeDark

	lines := []string{
		"第01行：今天下午我们一起回顾一下长段语音输入悬浮窗的打字机纸页设计。",
		"第02行：用户连续口述两三分钟时，只看三行会忘记前面说过什么。",
		"第03行：现在超过三行之后，旧内容会从滚筒平滑送入上方纸页区。",
		"第04行：上方纸页区采用更柔和的纸张层级和舒适的阅读行高。",
		"第05行：窗口底部锚点保持不动，纸页从下往上自然生长。",
		"第06行：达到优雅的最大高度上限后，纸页区自动贴底滚动。",
		"第07行：用户随时可以用滚轮向上翻阅前面已经产出的文字。",
		"第08行：手动上翻时会自动暂停贴底，绝不会强行拉回底部。",
		"第09行：右上角会出现轻量跳转按钮，一键恢复底部跟随。",
		"第10行：点击纸页区还可以直接编辑上文而不打断录音。",
		"第11行：底部三行继续实时产出新说出来的内容。",
		"第12行：最终传给 Agent 的依然是同一份连续统一的完整文稿。",
		"第13行：正在产出的倒数第三行实时字幕内容。",
		"第14行：正在产出的倒数第二行实时字幕内容。",
		"第15行：正在产出的最新一行实时字幕内容。",
	}

	ctrl := newFakePaperController(domain.AppSnapshot{
		Settings: settings,
		Capsule: domain.CapsuleState{
			Phase:       domain.CapsuleListening,
			Mode:        domain.HotkeyPTT,
			Levels:      []float32{0.3, 0.7, 0.5},
			Duration:    45 * time.Second,
			Language:    "zh-CN",
			AudioSource: "local",
			STTRoute:    "local",
			STTModel:    "Apple Speech",
			PartialText: strings.Join(lines, "\n"),
		},
	})

	tester := ui.NewTesterWith(
		NewCapsuleView(ctrl, &i18n.Translator{}),
		capsuleWindowWidth,
		capsuleTypewriterMaxHeight,
		ui.TesterOptions{Dark: true},
	)

	waitUntil(t, tester, time.Second, func() bool {
		return tester.HasText("纸页 · 点击可编辑") &&
			tester.HasText("第15行：正在产出的最新一行实时字幕内容。")
	})
	tester.Advance(100 * time.Millisecond)

	// Initially auto-pinned to bottom -> "回到底部" button is hidden.
	if tester.HasExactText("回到底部") {
		t.Fatalf("expected scroll-to-bottom pill hidden while auto-pinned, texts=%q", tester.Texts())
	}

	// Scroll UP inside the paper ScrollView -> pauses auto-follow and shows "回到底部".
	paperRect, ok := tester.Find("编辑上文")
	if !ok {
		t.Fatalf("missing paper scroll view (texts=%q)", tester.Texts())
	}
	center := ui.Point{X: paperRect.X + paperRect.W/2, Y: paperRect.Y + paperRect.H/2}
	tester.Scroll(center, 0, -140)
	tester.Frame()
	waitUntil(t, tester, time.Second, func() bool {
		return tester.HasText("回到底部")
	})

	// New spoken line arrives while scrolled up -> remains paused (does not yank back).
	ctrl.Publish(func(s *domain.AppSnapshot) {
		s.Capsule.PartialText = strings.Join(append(lines, "第16行：继续说话产生的新的一行。"), "\n")
	})
	tester.Advance(400 * time.Millisecond)
	if !tester.HasText("回到底部") {
		t.Fatalf("expected auto-follow to remain paused after new line arrived while user scrolled up")
	}

	// Click "回到底部" -> resumes auto-follow and hides the pill.
	if err := tester.Click("回到底部"); err != nil {
		t.Fatalf("click 回到底部: %v", err)
	}
	tester.Advance(400 * time.Millisecond)
	waitUntil(t, tester, time.Second, func() bool {
		return !tester.HasText("回到底部")
	})

	assertCleanReactivity(t, tester)
}

func TestTypewriterPaperEditProtectionMergeAndFocusReturn(t *testing.T) {
	settings := domain.DefaultSettings()
	settings.Language = domain.LanguageChinese
	settings.Theme = domain.ThemeDark

	initialDoc := strings.Join([]string{
		"第一行：今天下午三点开评审会。",
		"第二行：同步实时字幕和纸页进展。",
		"第三行：底部保持三行活跃滚筒区。",
		"第四行：正在说出来的第一句尾声。",
		"第五行：正在说出来的第二句尾声。",
		"第六行：正在说出来的第三句尾声。",
	}, "\n")

	var editHookEvents []bool
	ctrl := newFakePaperController(domain.AppSnapshot{
		Settings: settings,
		Capsule: domain.CapsuleState{
			Phase:       domain.CapsuleListening,
			Mode:        domain.HotkeyPTT,
			Levels:      []float32{0.3, 0.8, 0.5},
			Duration:    32 * time.Second,
			Language:    "zh-CN",
			AudioSource: "local",
			STTRoute:    "local",
			STTModel:    "Apple Speech",
			PartialText: initialDoc,
		},
	})

	tester := ui.NewTesterWith(
		NewCapsuleView(ctrl, &i18n.Translator{}, CapsuleViewHooks{
			OnPaperEditChanged: func(editing bool) {
				editHookEvents = append(editHookEvents, editing)
			},
		}),
		capsuleWindowWidth,
		capsuleTypewriterMaxHeight,
		ui.TesterOptions{Dark: true},
	)

	waitUntil(t, tester, time.Second, func() bool {
		return tester.HasText("纸页 · 点击可编辑") &&
			tester.HasText("第六行：正在说出来的第三句尾声。")
	})

	// 1. Click paper area to enter direct edit mode without interrupting recording.
	if err := tester.Click("编辑上文"); err != nil {
		t.Fatalf("click paper area to edit: %v", err)
	}
	waitUntil(t, tester, time.Second, func() bool {
		return tester.HasText("编辑中 · 录音继续") && tester.HasText("完成")
	})
	if len(editHookEvents) != 1 || !editHookEvents[0] {
		t.Fatalf("expected OnPaperEditChanged(true), got %v", editHookEvents)
	}

	// 2. User types an amendment into the paper editor.
	if err := tester.Focus("纸页编辑区"); err != nil {
		t.Fatalf("focus paper editor: %v", err)
	}
	tester.Type("【已修正】")
	tester.Frame()

	infoBefore, ok := tester.AccessNamed("纸页编辑区")
	if !ok || !strings.Contains(infoBefore.Value, "【已修正】") {
		t.Fatalf("expected user edit in paper editor, got ok=%v value=%q", ok, infoBefore.Value)
	}

	// 3. Background STT streams two new spoken lines while the user is STILL editing!
	// User's TextArea buffer MUST NOT be overwritten, AND live carriage MUST update!
	ctrl.Publish(func(s *domain.AppSnapshot) {
		s.Capsule.PartialText = initialDoc + "\n第七行：编辑期间继续说出来的新内容。\n第八行：最新实时产出不会冲掉上文编辑。"
	})
	waitUntil(t, tester, time.Second, func() bool {
		return tester.HasText("第八行：最新实时产出不会冲掉上文编辑。")
	})

	infoAfter, ok := tester.AccessNamed("纸页编辑区")
	if !ok || infoAfter.Value != infoBefore.Value {
		t.Fatalf("background STT overwrote active paper edit! got %q, want %q", infoAfter.Value, infoBefore.Value)
	}

	// 4. Advance past 400ms debounce -> ApplyLivePaperEdit receives unified editedPaper + liveTail.
	tester.Advance(450 * time.Millisecond)
	waitCond(t, time.Second, func() bool {
		return len(ctrl.PaperEdits()) >= 1
	})
	edits := ctrl.PaperEdits()
	merged := edits[len(edits)-1]
	if !strings.Contains(merged, "【已修正】") {
		t.Fatalf("debounced ApplyLivePaperEdit missing user edit: %q", merged)
	}
	if !strings.Contains(merged, "第八行：最新实时产出不会冲掉上文编辑。") {
		t.Fatalf("debounced ApplyLivePaperEdit dropped live speech tail: %q", merged)
	}

	// 5. Click "完成" -> exits edit mode, fires OnPaperEditChanged(false), returns focus to target app,
	// and preserves edited text without flicker even before backend publishes the updated snapshot.
	if err := tester.Click("完成"); err != nil {
		t.Fatalf("click 完成: %v", err)
	}
	waitUntil(t, tester, time.Second, func() bool {
		return tester.HasText("纸页 · 点击可编辑") && !tester.HasText("编辑中 · 录音继续")
	})
	if len(editHookEvents) != 2 || editHookEvents[1] {
		t.Fatalf("expected OnPaperEditChanged(false) on finish, got %v", editHookEvents)
	}
	waitCond(t, time.Second, func() bool {
		return ctrl.ReturnTargetCalls() == 1
	})
	if !tester.HasText("【已修正】") {
		t.Fatalf("edited paper flickered back before backend acknowledgement, texts=%q", tester.Texts())
	}

	// 6. Re-enter edit mode, type another edit, then phase leaves Listening -> flushes & exits cleanly.
	if err := tester.Click("编辑上文"); err != nil {
		t.Fatalf("re-enter paper edit: %v", err)
	}
	waitUntil(t, tester, time.Second, func() bool {
		return tester.HasText("编辑中 · 录音继续")
	})
	if err := tester.Focus("纸页编辑区"); err != nil {
		t.Fatalf("focus paper editor second time: %v", err)
	}
	tester.Type("追加修订")
	tester.Frame()

	ctrl.Publish(func(s *domain.AppSnapshot) {
		s.Capsule.Phase = domain.CapsuleTranscribing
	})
	waitUntil(t, tester, time.Second, func() bool {
		return tester.HasText("正在转写…") && !tester.HasText("编辑中 · 录音继续")
	})
	waitCond(t, time.Second, func() bool {
		ed := ctrl.PaperEdits()
		return len(ed) >= 2 && strings.Contains(ed[len(ed)-1], "追加修订")
	})

	assertCleanReactivity(t, tester)
}

func TestTypewriterPaperCanvasUnifiedMode(t *testing.T) {
	settings := domain.DefaultSettings()
	settings.Language = domain.LanguageChinese
	settings.Theme = domain.ThemeDark
	settings.AutoPolish = true
	settings.LiveCanvas = true

	ctrl := newFakePaperController(domain.AppSnapshot{
		Settings: settings,
		Capsule: domain.CapsuleState{
			Phase:       domain.CapsuleListening,
			Mode:        domain.HotkeyPTT,
			Levels:      []float32{0.4, 0.8, 0.6},
			Duration:    52 * time.Second,
			Language:    "zh-CN",
			AudioSource: "local",
			STTRoute:    "local",
			AIProvider:  "codex",
			AIModel:     "gpt-6-luna",
			Canvas: &domain.SubtitleCanvas{
				SessionID:  "canvas-paper-1",
				Epoch:      1,
				DocVersion: 4,
				Segments: []domain.SubtitleSegment{
					{
						ID:          "s1",
						DisplayText: "第一段：我们在 Mypeless 里实现了打字机纸页悬浮窗，\n第二段：上文像纸张一样从下方滚筒平滑向上吐出，\n第三段：点击上方纸页就可以随时修订专有名词。",
						State:       domain.SegmentEdited,
						Spans: []domain.CanvasSpan{
							{Text: "第一段：我们在 ", Kind: "text"},
							{Text: "Mypeless", Kind: "term", Source: domain.TermSourceVocab},
							{Text: " 里实现了打字机纸页悬浮窗，\n第二段：上文像纸张一样从下方滚筒平滑向上吐出，\n第三段：点击上方纸页就可以随时修订专有名词。", Kind: "text"},
						},
					},
					{
						ID:          "s2",
						DisplayText: "\n第四段：底部三行继续显示 Codex 实时校准，\n第五段：确保长段口述时前文清晰可见，\n第六段：结束时把统一全文原封不动传给目标应用。",
						State:       domain.SegmentListening,
						Spans: []domain.CanvasSpan{
							{Text: "\n第四段：底部三行继续显示 ", Kind: "text"},
							{Text: "Codex", Kind: "term", Source: domain.TermSourceVocab},
							{Text: " 实时校准，\n第五段：确保长段口述时前文清晰可见，\n第六段：结束时把统一全文原封不动传给目标应用。", Kind: "raw"},
						},
					},
				},
				AgentStatus: domain.AgentCanvasStatus{
					Driver:        "codex",
					Model:         "gpt-6-luna",
					TurnCount:     2,
					ContextTokens: 1200,
					CacheHitPct:   94,
				},
			},
		},
	})

	_, h := desiredCapsuleSize(ctrl.Snapshot().Capsule)
	if h <= capsuleSubtitle3LineHeight || h > capsuleTypewriterMaxHeight {
		t.Fatalf("expected canvas 6-line height in (%d, %d], got %d", capsuleSubtitle3LineHeight, capsuleTypewriterMaxHeight, h)
	}

	tester := ui.NewTesterWith(
		NewCapsuleView(ctrl, &i18n.Translator{}),
		capsuleWindowWidth,
		float32(h),
		ui.TesterOptions{Dark: true},
	)

	waitUntil(t, tester, time.Second, func() bool {
		return tester.HasText("纸页 · 点击可编辑") &&
			tester.HasText("Mypeless") &&
			tester.HasText("Codex") &&
			tester.HasText("第六段：结束时把统一全文原封不动传给目标应用。")
	})

	// Enter edit mode on Live Canvas paper sheet and press Escape to commit & exit.
	if err := tester.Click("编辑上文"); err != nil {
		t.Fatalf("click canvas paper to edit: %v", err)
	}
	waitUntil(t, tester, time.Second, func() bool {
		return tester.HasText("编辑中 · 录音继续")
	})
	if err := tester.Focus("纸页编辑区"); err != nil {
		t.Fatalf("focus canvas paper editor: %v", err)
	}
	tester.Type("【已核对】")
	tester.Frame()
	tester.Key(0, ui.KeyEscape)
	waitUntil(t, tester, time.Second, func() bool {
		return !tester.HasText("编辑中 · 录音继续")
	})
	waitCond(t, time.Second, func() bool {
		ed := ctrl.PaperEdits()
		return len(ed) == 1 && strings.Contains(ed[0], "【已核对】") && strings.Contains(ed[0], "第六段：结束时把统一全文原封不动传给目标应用。")
	})

	assertCleanReactivity(t, tester)
}

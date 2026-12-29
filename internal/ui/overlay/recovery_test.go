package overlay

import (
	"bytes"
	"image/color"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
)

func waitForOverlayCond(t *testing.T, tt *ui.Tester, desc string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		tt.Advance(16 * time.Millisecond)
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", desc)
}

func TestRecoveryViewTransparentRootAndNoAutoDismiss(t *testing.T) {
	settings := domain.DefaultSettings()
	settings.Language = domain.LanguageChinese
	settings.Theme = domain.ThemeDark
	ctrl := newFakeController(domain.AppSnapshot{
		Settings: settings,
		Recovery: domain.RecoveryState{
			ID:          1,
			Visible:     true,
			Reason:      domain.RecoveryReasonFocusChanged,
			Text:        "录音中途切了窗口，这段话安全保留在左下角。",
			OriginApp:   "Cursor",
			VisualCount: 2,
		},
	})
	tt := ui.NewTester(NewRecoveryView(ctrl, &i18n.Translator{}), recoveryWindowWidth, recoveryCompact2LineHeight)
	tt.Advance(32 * time.Millisecond)

	// Root corner pixel outside the card shadow must stay fully transparent (not MyGo grey #18181b).
	img := tt.Image()
	corner := img.RGBAAt(0, 0)
	if corner != (color.RGBA{0, 0, 0, 0}) {
		t.Fatalf("expected transparent root at (0,0), got RGBA=%+v", corner)
	}

	// Reason badge, char count, image count, origin app, preview text, and action buttons visible.
	for _, want := range []string{
		"焦点已切换 · 已保留",
		"21 字",
		"含 2 张图",
		"原窗口：Cursor",
		"复制",
		"关闭",
	} {
		if !tt.HasText(want) {
			t.Fatalf("expected text %q to be rendered", want)
		}
	}

	// Never auto-dismisses even after 30 seconds.
	tt.Advance(30 * time.Second)
	if !tt.HasText("焦点已切换 · 已保留") || !tt.HasText("复制") {
		t.Fatal("recovery view unexpectedly auto-dismissed")
	}
}

func TestRecoveryViewCopyShowsFeedbackAndDismissesAfter350ms(t *testing.T) {
	settings := domain.DefaultSettings()
	settings.Language = domain.LanguageChinese
	ctrl := newFakeController(domain.AppSnapshot{
		Settings: settings,
		Recovery: domain.RecoveryState{
			ID:      7,
			Visible: true,
			Reason:  domain.RecoveryReasonNoEditable,
			Text:    "桌面没有输入框，点复制写入剪贴板。",
		},
	})
	tt := ui.NewTester(NewRecoveryView(ctrl, &i18n.Translator{}), recoveryWindowWidth, recoveryCompact2LineHeight)
	tt.Advance(32 * time.Millisecond)

	if !tt.HasText("未找到输入框 · 已保留") {
		t.Fatal("missing no-editable reason label")
	}

	if err := tt.Click("复制"); err != nil {
		t.Fatalf("click Copy failed: %v", err)
	}

	// CopyRecoveryResult runs immediately, UI flips to "已复制" and stays visible before 350ms.
	waitForOverlayCond(t, tt, "copied feedback visible", func() bool {
		return tt.HasText("已复制")
	})
	ctrl.mu.Lock()
	copyCalls := ctrl.copyRecoveryCalls
	copiedText := ctrl.copiedRecoveryText
	dismissBefore := ctrl.dismissRecoveryCalls
	ctrl.mu.Unlock()
	if copyCalls != 1 || copiedText != "桌面没有输入框，点复制写入剪贴板。" {
		t.Fatalf("copyCalls=%d copiedText=%q", copyCalls, copiedText)
	}
	if dismissBefore != 0 {
		t.Fatalf("dismissed too early before 350ms feedback: %d", dismissBefore)
	}

	// Advance past 350ms feedback delay -> automatically dismisses.
	tt.Advance(recoveryCopiedDismissDelay + 20*time.Millisecond)
	waitForOverlayCond(t, tt, "dismissed after 350ms copied feedback", func() bool {
		ctrl.mu.Lock()
		defer ctrl.mu.Unlock()
		return ctrl.dismissRecoveryCalls == 1 && !ctrl.snap.Recovery.Visible
	})
}

func TestRecoveryViewCloseDismissesImmediatelyWithoutClipboard(t *testing.T) {
	settings := domain.DefaultSettings()
	settings.Language = domain.LanguageEnglish
	ctrl := newFakeController(domain.AppSnapshot{
		Settings: settings,
		Recovery: domain.RecoveryState{
			ID:      9,
			Visible: true,
			Reason:  domain.RecoveryReasonInjectFailed,
			Text:    "Close without copying",
		},
	})
	tt := ui.NewTester(NewRecoveryView(ctrl, &i18n.Translator{}), recoveryWindowWidth, recoveryCompact2LineHeight)
	tt.Advance(32 * time.Millisecond)

	if !tt.HasText("Insert failed · Saved") || !tt.HasText("Close") || !tt.HasText("Copy") {
		t.Fatal("missing English recovery labels")
	}
	if err := tt.Click("Close"); err != nil {
		t.Fatalf("click Close failed: %v", err)
	}
	waitForOverlayCond(t, tt, "dismissed immediately on Close", func() bool {
		ctrl.mu.Lock()
		defer ctrl.mu.Unlock()
		return ctrl.dismissRecoveryCalls == 1 && !ctrl.snap.Recovery.Visible
	})
	ctrl.mu.Lock()
	copyCalls := ctrl.copyRecoveryCalls
	ctrl.mu.Unlock()
	if copyCalls != 0 {
		t.Fatalf("Close unexpectedly called CopyRecoveryResult: %d", copyCalls)
	}
}

func TestRecoveryViewLongTextExpandAndCollapse(t *testing.T) {
	longText := strings.Repeat("这是一段超过三行的长语音转写内容，用于验证展开查看全文与收起功能。", 4)
	settings := domain.DefaultSettings()
	settings.Language = domain.LanguageChinese
	ctrl := newFakeController(domain.AppSnapshot{
		Settings: settings,
		Recovery: domain.RecoveryState{
			ID:      11,
			Visible: true,
			Reason:  domain.RecoveryReasonFocusChanged,
			Text:    longText,
		},
	})

	var expandEvents []bool
	tt := ui.NewTester(NewRecoveryView(ctrl, &i18n.Translator{}, RecoveryViewHooks{
		OnExpandChanged: func(expanded bool) {
			expandEvents = append(expandEvents, expanded)
		},
	}), recoveryWindowWidth, recoveryExpandedHeight)
	tt.Advance(32 * time.Millisecond)

	if !tt.HasText("展开") {
		t.Fatal("expected expand toggle for long text")
	}
	if err := tt.Click("展开"); err != nil {
		t.Fatalf("click expand failed: %v", err)
	}
	waitForOverlayCond(t, tt, "collapse toggle visible", func() bool {
		return tt.HasText("收起")
	})
	if len(expandEvents) != 1 || !expandEvents[0] {
		t.Fatalf("expandEvents = %v, want [true]", expandEvents)
	}

	if err := tt.Click("收起"); err != nil {
		t.Fatalf("click collapse failed: %v", err)
	}
	waitForOverlayCond(t, tt, "expand toggle restored", func() bool {
		return tt.HasText("展开")
	})
	if len(expandEvents) != 2 || expandEvents[1] {
		t.Fatalf("expandEvents = %v, want [true false]", expandEvents)
	}
}

func TestRecoveryBottomLeftPlacementAndMultiDisplaySelection(t *testing.T) {
	// Work area already accounts for left/bottom Dock and top menu bar.
	primary := mygo.Display{
		Bounds:   mygo.Rectangle{X: 0, Y: 0, Width: 1512, Height: 982},
		WorkArea: mygo.Rectangle{X: 0, Y: 38, Width: 1512, Height: 874},
	}
	secondary := mygo.Display{
		Bounds:   mygo.Rectangle{X: 1512, Y: 0, Width: 2560, Height: 1440},
		WorkArea: mygo.Rectangle{X: 1512, Y: 25, Width: 2560, Height: 1365},
	}

	area, ok := displayWorkAreaForPoint(2100, 600, []mygo.Display{primary, secondary})
	if !ok || area != secondary.WorkArea {
		t.Fatalf("cursor display area = %+v (ok=%v), want secondary work area %+v", area, ok, secondary.WorkArea)
	}

	// Compact -> Expanded keeps visual bottom-left corner rock-solid anchored.
	compact := computeBottomLeftAnchoredBounds(recoveryWindowWidth, recoveryCompact2LineHeight, secondary.WorkArea)
	expanded := computeBottomLeftAnchoredBounds(recoveryWindowWidth, recoveryExpandedHeight, secondary.WorkArea)

	wantX := secondary.WorkArea.X + recoveryScreenLeftMargin - recoveryShadowPad
	if compact.X != wantX || expanded.X != wantX {
		t.Fatalf("X = (%d, %d), want %d", compact.X, expanded.X, wantX)
	}
	compactBottom := compact.Y + compact.Height
	expandedBottom := expanded.Y + expanded.Height
	if compactBottom != expandedBottom {
		t.Fatalf("bottom edge drifted on expand: compactBottom=%d expandedBottom=%d", compactBottom, expandedBottom)
	}
	wantBottom := secondary.WorkArea.Y + secondary.WorkArea.Height - recoveryScreenBottomMargin + recoveryShadowPad
	if compactBottom != wantBottom {
		t.Fatalf("bottom edge = %d, want %d", compactBottom, wantBottom)
	}
}

func TestRecoveryViewInsertIntoOriginButtonAndHighlight(t *testing.T) {
	settings := domain.DefaultSettings()
	settings.Language = domain.LanguageChinese
	settings.Theme = domain.ThemeDark
	ctrl := newFakeController(domain.AppSnapshot{
		Settings: settings,
		Recovery: domain.RecoveryState{
			ID:             21,
			Visible:        true,
			Reason:         domain.RecoveryReasonFocusChanged,
			Text:           "切回原应用后一键插回。",
			OriginApp:      "Herdr",
			OriginBundleID: "dev.herdr.app",
			CanInsertBack:  true,
			OriginFocused:  false,
		},
	})
	tt := ui.NewTester(NewRecoveryView(ctrl, &i18n.Translator{}), recoveryWindowWidth, recoveryCompact2LineHeight+22)
	tt.Advance(32 * time.Millisecond)

	if !tt.HasText("插回 Herdr") {
		t.Fatalf("expected insert-back button label, texts=%v", tt.Texts())
	}
	if !tt.HasText("原窗口：Herdr") {
		t.Fatalf("expected origin cue while away, texts=%v", tt.Texts())
	}
	unfocusedImg := tt.Image()

	// Returning to Herdr highlights the cue and button subtly.
	ctrl.Publish(func(s *domain.AppSnapshot) {
		s.Recovery.OriginFocused = true
	})
	waitForOverlayCond(t, tt, "origin returned cue visible", func() bool {
		return tt.HasText("已回到 Herdr")
	})
	focusedImg := tt.Image()
	if bytes.Equal(unfocusedImg.Pix, focusedImg.Pix) {
		t.Fatal("expected visual highlight change when OriginFocused flips to true")
	}

	if err := tt.Click("插回 Herdr"); err != nil {
		t.Fatalf("click insert-back failed: %v", err)
	}
	waitForOverlayCond(t, tt, "InsertRecoveryIntoOrigin invoked", func() bool {
		ctrl.mu.Lock()
		defer ctrl.mu.Unlock()
		return ctrl.insertRecoveryCalls == 1
	})

	// Warning message rendered when trying to insert while away from origin.
	ctrl.Publish(func(s *domain.AppSnapshot) {
		s.Recovery.OriginFocused = false
		s.Recovery.Message = domain.Message{Key: "recovery.insertNotOrigin", Args: []any{"Herdr"}}
	})
	waitForOverlayCond(t, tt, "not-origin warning visible", func() bool {
		return tt.HasText("当前不在 Herdr，已保留未插入")
	})

	assertCleanReactivity(t, tt)
}

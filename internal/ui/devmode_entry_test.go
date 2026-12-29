package ui

import (
	"testing"
	"time"

	"github.com/egoist/mygo/style"
	mygoui "github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
)

func TestDevModeHoldStateTimingsAndCancellation(t *testing.T) {
	triggers := 0
	var hold *devModeHoldState
	tt := mygoui.NewTester(func() {
		mygoui.Box().Style(style.Width(200), style.Height(200), style.Align(style.Center), style.Justify(style.Center)).Children(func() {
			hold = renderDevModeLogoEntry(36, 24, 10, "Mypeless Logo", func() {
				triggers++
			})
		})
	}, 200, 200)
	tt.Frame()

	rect, ok := tt.Find("Mypeless Logo")
	if !ok {
		t.Fatal("missing Mypeless Logo entry")
	}
	center := mygoui.Point{X: rect.X + rect.W/2, Y: rect.Y + rect.H/2}

	// 1. Hold 1s -> completely silent; 2s -> progress begins; 9.9s -> not triggered; 10s -> triggers & resets ring.
	tt.Press(center, 0)
	tt.Advance(1 * time.Second)
	if got := hold.progress.Peek(); got != 0 {
		t.Fatalf("at 1s progress=%v, want 0 (silent)", got)
	}
	if triggers != 0 {
		t.Fatalf("triggered early at 1s")
	}
	tt.Advance(1 * time.Second) // t = 2s
	if got := hold.progress.Peek(); got <= 0 {
		t.Fatalf("at 2s progress=%v, want > 0", got)
	}
	tt.Advance(7900 * time.Millisecond) // t = 9.9s
	if got := hold.progress.Peek(); got <= 0.9 || got >= 1.0 {
		t.Fatalf("at 9.9s progress=%v, want in (0.9, 1.0)", got)
	}
	if triggers != 0 {
		t.Fatalf("triggered early at 9.9s")
	}
	tt.Advance(100 * time.Millisecond) // t = 10.0s
	if triggers != 1 {
		t.Fatalf("at 10s triggers=%d, want 1", triggers)
	}
	if got := hold.progress.Peek(); got != 0 {
		t.Fatalf("after trigger progress=%v, want 0", got)
	}
	tt.Release(center)

	// 2. Early release at 5s cancels cleanly and does not trigger later.
	tt.Press(center, 0)
	tt.Advance(5 * time.Second)
	if hold.progress.Peek() <= 0 {
		t.Fatal("expected progress at 5s")
	}
	tt.Release(center)
	if hold.progress.Peek() != 0 {
		t.Fatal("expected progress reset on release")
	}
	tt.Advance(6 * time.Second)
	if triggers != 1 {
		t.Fatalf("released press must not trigger: triggers=%d", triggers)
	}

	// 3. Small drift <= 12px (hypot(8, 6) = 10px) does NOT cancel.
	tt.Press(center, 0)
	tt.Advance(3 * time.Second)
	smallDrift := mygoui.Point{X: center.X + 8, Y: center.Y + 6}
	tt.MoveTo(smallDrift)
	tt.Advance(7 * time.Second)
	if triggers != 2 {
		t.Fatalf("small drift <= 12px must still trigger: triggers=%d", triggers)
	}
	tt.Release(smallDrift)

	// 4. Drift > 12px cancels immediately.
	tt.Press(center, 0)
	tt.Advance(3 * time.Second)
	if hold.progress.Peek() <= 0 {
		t.Fatal("expected progress at 3s")
	}
	bigDrift := mygoui.Point{X: center.X + 13, Y: center.Y}
	tt.MoveTo(bigDrift)
	if hold.progress.Peek() != 0 {
		t.Fatal("drift > 12px must reset progress immediately")
	}
	tt.Advance(8 * time.Second)
	if triggers != 2 {
		t.Fatalf("canceled drift must not trigger: triggers=%d", triggers)
	}
	tt.Release(bigDrift)

	// 5. PointerCancel / re-press generation guard prevents stale timer firing.
	tt.Press(center, 0)
	tt.Advance(4 * time.Second)
	hold.handlePointer(nil, mygoui.PointerEvent{Kind: mygoui.PointerCancel})
	if hold.progress.Peek() != 0 {
		t.Fatal("PointerCancel must reset progress")
	}
	tt.Advance(7 * time.Second)
	if triggers != 2 {
		t.Fatalf("PointerCancel must prevent trigger: triggers=%d", triggers)
	}
}

func TestSettingsAboutCardReleaseDevModeLogoEntryAndSwitch(t *testing.T) {
	setTestBuildInfo(t, "release", "261229-1200", "0.3.202")
	ctrl := newFakeController(true)
	ctrl.snap.Settings.Language = domain.LanguageChinese
	ctrl.snap.Settings.DevMode = false
	opts := newTestOptions(ctrl, PageSystem, nil)
	opts.Updater = nil // About card must still render even without Updater!
	opts.AppVersion = "0.3.202"

	tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 1040, 1400)
	tt.Frame()
	if err := tt.Click("常规与权限"); err != nil {
		t.Fatalf("click general tab failed: %v; texts=%v", err, tt.Texts())
	}
	waitFor(t, tt, "about card visible without updater", func() bool {
		_, ok := tt.Find("Mypeless Logo")
		return ok && tt.HasText("关于与版本更新") && tt.HasText("v0.3.202")
	})
	if tt.HasText("检查更新") {
		t.Fatal("update button must remain hidden when Updater is nil")
	}
	if _, ok := tt.Find("开发者调试模式"); ok {
		t.Fatal("release mode must hide devMode switch before unlock")
	}

	// Hold Logo for 9.9s -> still off.
	rect, _ := tt.Find("Mypeless Logo")
	center := mygoui.Point{X: rect.X + rect.W/2, Y: rect.Y + rect.H/2}
	tt.Press(center, 0)
	tt.Advance(9900 * time.Millisecond)
	if ctrl.Snapshot().Settings.DevMode {
		t.Fatal("DevMode must stay false at 9.9s")
	}

	// Cross 10s -> unlocks, persists, reveals switch & shows toast.
	tt.Advance(200 * time.Millisecond)
	tt.Release(center)
	waitFor(t, tt, "DevMode enabled and visible switch shown", func() bool {
		_, hasSwitch := tt.Find("开发者调试模式")
		return ctrl.Snapshot().Settings.DevMode && hasSwitch
	})
	if !tt.HasText("已开启开发者调试选项") {
		t.Fatalf("expected unlock toast, got texts=%v", tt.Texts())
	}

	// Clicking the visible switch turns DevMode off immediately without another 10s hold.
	if err := tt.Click("开发者调试模式"); err != nil {
		t.Fatalf("click devMode switch: %v", err)
	}
	waitFor(t, tt, "DevMode disabled via visible switch", func() bool {
		_, hasSwitch := tt.Find("开发者调试模式")
		return !ctrl.Snapshot().Settings.DevMode && !hasSwitch
	})
	if !tt.HasText("已关闭开发者调试选项") {
		t.Fatalf("expected lock toast, got texts=%v", tt.Texts())
	}
	assertNoReactiveBugs(t, tt)
}

func TestSettingsAboutCardDebugBuildHint(t *testing.T) {
	setTestBuildInfo(t, "debug", "261229-1200", "0.3.202")
	ctrl := newFakeController(true)
	ctrl.snap.Settings.Language = domain.LanguageChinese
	opts := newTestOptions(ctrl, PageSystem, nil)
	opts.Updater = nil
	opts.AppVersion = "0.3.202"

	tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 1040, 1400)
	tt.Frame()
	if err := tt.Click("常规与权限"); err != nil {
		t.Fatalf("click general tab failed: %v", err)
	}
	waitFor(t, tt, "debug build hint visible", func() bool {
		return tt.HasText("开发者调试模式") && tt.HasText("当前为 Debug 构建，调试诊断默认开启。")
	})
	assertNoReactiveBugs(t, tt)
}

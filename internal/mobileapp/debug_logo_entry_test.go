package mobileapp

import (
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/buildinfo"
)

func TestMobileLogoHoldStateTimingsAndCancellation(t *testing.T) {
	triggers := 0
	var hold *mobileLogoHoldState
	tt := ui.NewTester(func() {
		ctx := ui.Current()
		hold = &mobileLogoHoldState{
			progress:  ui.NewSignal(float32(0)),
			onTrigger: func() { triggers++ },
		}
		ui.Box().Style(s.Width(200), s.Height(200), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
			ui.Box().
				Label("Mypeless Logo").
				OnPointer(func(ev ui.PointerEvent) { hold.handlePointer(ctx, ev) }).
				Style(s.Width(44), s.Height(44))
		})
	}, 200, 200)
	tt.Frame()

	rect, ok := tt.Find("Mypeless Logo")
	if !ok {
		t.Fatal("missing Mypeless Logo")
	}
	center := ui.Point{X: rect.X + rect.W/2, Y: rect.Y + rect.H/2}

	// 1. 0-2s silent, 2-10s progress grows, 10s triggers & collapses ring.
	tt.Press(center, 0)
	tt.Advance(1 * time.Second)
	if got := hold.progress.Peek(); got != 0 {
		t.Fatalf("at 1s progress=%v, want 0", got)
	}
	tt.Advance(1 * time.Second) // 2s
	if got := hold.progress.Peek(); got <= 0 {
		t.Fatalf("at 2s progress=%v, want > 0", got)
	}
	tt.Advance(7900 * time.Millisecond) // 9.9s
	if triggers != 0 || hold.progress.Peek() <= 0.9 || hold.progress.Peek() >= 1.0 {
		t.Fatalf("at 9.9s triggers=%d progress=%v", triggers, hold.progress.Peek())
	}
	tt.Advance(100 * time.Millisecond) // 10.0s
	if triggers != 1 || hold.progress.Peek() != 0 {
		t.Fatalf("at 10s triggers=%d progress=%v, want 1 / 0", triggers, hold.progress.Peek())
	}
	tt.Release(center)

	// 2. Early Release cancels.
	tt.Press(center, 0)
	tt.Advance(5 * time.Second)
	tt.Release(center)
	if hold.progress.Peek() != 0 {
		t.Fatal("Release must reset progress")
	}
	tt.Advance(6 * time.Second)
	if triggers != 1 {
		t.Fatalf("early Release must not trigger: %d", triggers)
	}

	// 3. Move <= 12px (hypot(6, 8) = 10px) still triggers.
	tt.Press(center, 0)
	tt.Advance(3 * time.Second)
	near := ui.Point{X: center.X + 6, Y: center.Y + 8}
	tt.MoveTo(near)
	tt.Advance(7 * time.Second)
	if triggers != 2 {
		t.Fatalf("small drift must still trigger: %d", triggers)
	}
	tt.Release(near)

	// 4. Move > 12px cancels immediately.
	tt.Press(center, 0)
	tt.Advance(3 * time.Second)
	far := ui.Point{X: center.X + 14, Y: center.Y}
	tt.MoveTo(far)
	if hold.progress.Peek() != 0 {
		t.Fatal("drift > 12px must reset progress")
	}
	tt.Advance(8 * time.Second)
	if triggers != 2 {
		t.Fatalf("large drift must not trigger: %d", triggers)
	}
	tt.Release(far)

	// 5. PointerCancel cancels immediately and invalidates stale timers.
	tt.Press(center, 0)
	tt.Advance(3 * time.Second)
	hold.handlePointer(nil, ui.PointerEvent{Kind: ui.PointerCancel})
	if hold.progress.Peek() != 0 {
		t.Fatal("PointerCancel must reset progress")
	}
	tt.Advance(8 * time.Second)
	if triggers != 2 {
		t.Fatalf("PointerCancel must not trigger: %d", triggers)
	}
	tt.Release(center)
}

func TestMobileReleaseStableLogoLongPressEntryAndFooter(t *testing.T) {
	origMode, origChannel, origMobCh, origVer, origTime := buildinfo.BuildMode, buildinfo.Channel, mobileChannel, buildinfo.Version, buildinfo.BuildTime
	t.Cleanup(func() {
		buildinfo.BuildMode, buildinfo.Channel, mobileChannel, buildinfo.Version, buildinfo.BuildTime = origMode, origChannel, origMobCh, origVer, origTime
	})
	t.Setenv("MYPELESS_DEBUG_METRICS", "")
	t.Setenv("MYPELESS_SCREEN_DEBUG", "")
	buildinfo.BuildMode = "release"
	buildinfo.Channel = "stable"
	mobileChannel = "stable"
	buildinfo.Version = "0.3.202"
	buildinfo.BuildTime = "261229-1200"

	haptics := &countingHaptics{}
	v := render(t, func(a *app) {
		a.pad.haptic = haptics
	})
	v.Resize(402, 844)
	v.Frame()

	// Before unlock: footer hidden, captionTelemetryEnabled false.
	if v.remote.captionTelemetryEnabled() {
		t.Fatal("Release Stable must disable captionTelemetryEnabled before unlock")
	}
	if _, ok := v.Find("debug-footer"); ok {
		t.Fatal("Release Stable must hide debug-footer before unlock")
	}

	// Open connected Settings -> Logo visible on the first screen (top header), disable button absent.
	v.click("设置")
	v.Frame()
	logoRect := v.bounds("Mypeless Logo")
	if logoRect.Y >= 260 {
		t.Fatalf("connected Settings Logo must be visible in top viewport without scrolling, got Y=%v (rect=%+v)", logoRect.Y, logoRect)
	}
	center := ui.Point{X: logoRect.X + logoRect.W/2, Y: logoRect.Y + logoRect.H/2}
	if _, ok := v.Find("关闭开发者模式"); ok {
		t.Fatal("must not show disable button before unlock")
	}

	// Interrupted holds must not unlock.
	v.Press(center, 0)
	v.Advance(5 * time.Second)
	v.Release(center)
	v.Advance(6 * time.Second)
	if v.remote.prefs.DebugModeUnlocked {
		t.Fatal("early Release must not unlock")
	}

	v.Press(center, 0)
	v.Advance(3 * time.Second)
	v.MoveTo(ui.Point{X: center.X + 14, Y: center.Y})
	v.Advance(8 * time.Second)
	v.Release(ui.Point{X: center.X + 14, Y: center.Y})
	if v.remote.prefs.DebugModeUnlocked {
		t.Fatal("move > 12px must not unlock")
	}

	// Full 10s hold unlocks at 10s (not 9.9s).
	v.Press(center, 0)
	v.Advance(9900 * time.Millisecond)
	if v.remote.prefs.DebugModeUnlocked {
		t.Fatal("must not unlock at 9.9s")
	}
	v.Advance(200 * time.Millisecond)
	v.Release(center)
	v.Frame()

	if !v.remote.prefs.DebugModeUnlocked || !v.remote.screenDiagnosticsAllowed() {
		t.Fatalf("expected unlocked after 10s hold: pref=%v allowed=%v", v.remote.prefs.DebugModeUnlocked, v.remote.screenDiagnosticsAllowed())
	}
	if !v.remote.captionTelemetryEnabled() {
		t.Fatal("captionTelemetryEnabled must be true after Release Stable unlock")
	}
	if haptics.successes != 1 {
		t.Fatalf("expected 1 success haptic on unlock, got %d", haptics.successes)
	}
	if v.remote.status != "已开启开发者调试选项" {
		t.Fatalf("status=%q, want 已开启开发者调试选项", v.remote.status)
	}
	v.bounds("关闭开发者模式")

	// Main screen now shows debug-footer in Release Stable mode!
	v.click("返回")
	v.Frame()
	if _, ok := v.Find("debug-footer"); !ok {
		t.Fatalf("unlocked Release Stable must show debug-footer; texts=%v", v.Texts())
	}
	if !v.HasText("0.3.202 · 261229-1200") {
		t.Fatalf("debug-footer text missing: %v", v.Texts())
	}

	// Return to Settings and click visible disable button (scroll viewport to reach bottom card).
	v.click("设置")
	v.Resize(402, 1600)
	v.Frame()
	v.click("关闭开发者模式")
	v.Frame()
	if v.remote.prefs.DebugModeUnlocked || v.remote.screenDiagnosticsAllowed() || v.remote.captionTelemetryEnabled() {
		t.Fatal("disable button must lock developer diagnostics immediately")
	}
	if v.remote.status != "已关闭开发者调试选项" {
		t.Fatalf("status=%q, want 已关闭开发者调试选项", v.remote.status)
	}
	if _, ok := v.Find("关闭开发者模式"); ok {
		t.Fatal("disable button must disappear after locking")
	}

	// Main screen hides debug-footer again.
	v.click("返回")
	v.Frame()
	if _, ok := v.Find("debug-footer"); ok {
		t.Fatal("debug-footer must hide after disabling developer mode")
	}

	// Disconnected Settings also renders Mypeless Logo on the first screen and supports 10s unlock/lock.
	v.Resize(402, 844)
	v.remote.connected = false
	v.remote.settings = true
	v.remote.refresh()
	v.Frame()
	discLogo := v.bounds("Mypeless Logo")
	if discLogo.Y >= 260 {
		t.Fatalf("disconnected Settings Logo must be visible in top viewport without scrolling, got Y=%v (rect=%+v)", discLogo.Y, discLogo)
	}
	discCenter := ui.Point{X: discLogo.X + discLogo.W/2, Y: discLogo.Y + discLogo.H/2}
	v.Press(discCenter, 0)
	v.Advance(10100 * time.Millisecond)
	v.Release(discCenter)
	v.Frame()
	if !v.remote.prefs.DebugModeUnlocked {
		t.Fatal("disconnected 10s hold must unlock")
	}
	discLogo = v.bounds("Mypeless Logo")
	discCenter = ui.Point{X: discLogo.X + discLogo.W/2, Y: discLogo.Y + discLogo.H/2}
	v.Press(discCenter, 0)
	v.Advance(10100 * time.Millisecond)
	v.Release(discCenter)
	v.Frame()
	if v.remote.prefs.DebugModeUnlocked {
		t.Fatal("second 10s hold must lock")
	}
}

package mobileapp

import (
	"math"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
)

func TestDesktopPinchIsLocal(t *testing.T) {
	for _, tc := range []struct {
		name   string
		locked bool
	}{
		{"unlocked", false},
		{"locked with loupe", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := renderIPadFullscreen(t, nil)
			a := v.remote
			a.mirror.screenLocked = tc.locked
			if tc.locked {
				v.click("缩放")
			}
			zoom, prefs := a.desktop.zoom, a.prefs.ScreenZoomLevel
			v.messages = nil
			stage := v.bounds("桌面画面")
			cx, cy := float64(stage.Center().X), float64(stage.Center().Y)
			now := a.now()
			a.handleTwoFingerGesture(now, "begin", cx-24, cy-16, 100, 0, 0, false)
			a.handleTwoFingerGesture(now.Add(16*time.Millisecond), "move", cx-14, cy-7, 190, 0, 0, false)
			a.handleTwoFingerGesture(now.Add(180*time.Millisecond), "move", cx-14, cy-7, 215, 0, 0, false)
			a.handleTwoFingerGesture(now.Add(200*time.Millisecond), "end", 0, 0, 0, 0, 0, false)
			if d := &a.desktop; d.viewScale != 2.15 || d.viewOffsetX == 0 || d.viewOffsetY == 0 || d.zoom != zoom || d.vpad.phase != vpadIdle {
				t.Fatalf("pinch produced scale=%g offset=(%g,%g) loupe=%g overlay=%v", d.viewScale, d.viewOffsetX, d.viewOffsetY, d.zoom, d.vpad.phase)
			}

			// Shrink to exactly the 1.12x boundary before lifting the fingers.
			now = now.Add(time.Second)
			a.handleTwoFingerGesture(now, "begin", cx, cy, 215, 0, 0, false)
			a.handleTwoFingerGesture(now.Add(16*time.Millisecond), "move", cx, cy, 112, 0, 0, false)
			a.handleTwoFingerGesture(now.Add(32*time.Millisecond), "end", 0, 0, 0, 0, 0, false)
			if d := &a.desktop; d.viewScale != 1 || d.viewOffsetX != 0 || d.viewOffsetY != 0 || d.zoom != zoom || a.prefs.ScreenZoomLevel != prefs {
				t.Fatalf("snap produced scale=%g offset=(%g,%g) loupe=%g", d.viewScale, d.viewOffsetX, d.viewOffsetY, d.zoom)
			}
			if len(v.messages) != 0 {
				t.Fatalf("desktop pinch sent remote messages: %+v", v.messages)
			}
		})
	}
}

func TestDesktopPinchFallbackIsLocal(t *testing.T) {
	v := renderIPadFullscreen(t, nil)
	v.remote.mirror.screenLocked = true
	center := v.bounds("桌面画面").Center()
	v.messages = nil
	v.Pinch(center, 7)
	v.Advance(200 * time.Millisecond)
	if v.remote.desktop.viewScale != 4 {
		t.Fatalf("fallback pinch scale = %g, want 4", v.remote.desktop.viewScale)
	}
	v.Pinch(center, 0.275)
	v.Advance(200 * time.Millisecond)
	if v.remote.desktop.viewScale != 1 || len(v.messages) != 0 {
		t.Fatalf("fallback did not reset locally: scale=%g commands=%+v", v.remote.desktop.viewScale, v.messages)
	}
}

func TestTwoFingerSwipeRoutesByViewport(t *testing.T) {
	for _, tc := range []struct {
		name    string
		desktop bool
		scale   float64
		pan     bool
	}{
		{"zoomed desktop", true, 2, true},
		{"1x desktop", true, 1, false},
		{"trackpad home", false, 2, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var v *harness
			if tc.desktop {
				v = renderIPadFullscreen(t, nil)
			} else {
				v = render(t, nil)
			}
			a := v.remote
			d := &a.desktop
			d.setViewport(tc.scale, 0, 0)
			now := a.now()
			v.messages = nil
			a.handleTwoFingerGesture(now, "begin", 300, 200, 100, 0, 0, false)
			a.handleTwoFingerGesture(now.Add(16*time.Millisecond), "move", 320, 202, 100, 0, 0, false)
			if tc.pan && (d.viewOffsetX != 20 || d.viewOffsetY != 2) {
				t.Fatalf("expected free diagonal pan, got (%g,%g)", d.viewOffsetX, d.viewOffsetY)
			}
			a.handleTwoFingerGesture(now.Add(32*time.Millisecond), "move", 2400, 2000, 100, 0, 0, false)
			a.handleTwoFingerGesture(now.Add(48*time.Millisecond), "end", 0, 0, 0, 0, 0, false)
			v.Advance(150 * time.Millisecond)
			if tc.pan {
				stage := a.vpadStageRect()
				frame := containImageRect(stage, 2560, 1600)
				if d.viewOffsetX != (2*frame.W-stage.W)/2 || d.viewOffsetY != (2*frame.H-stage.H)/2 || len(v.messages) != 0 || a.pad.scrollVelocity != (point{}) {
					t.Fatalf("expected clamped local pan without remote inertia, got (%g,%g), commands=%+v velocity=%+v", d.viewOffsetX, d.viewOffsetY, v.messages, a.pad.scrollVelocity)
				}
				return
			}
			if d.viewOffsetX != 0 || d.viewOffsetY != 0 || len(v.messages) == 0 || v.messages[0].Type != "s" || v.messages[0].DX == 0 || v.messages[0].DY != 0 {
				t.Fatalf("expected axis-locked remote scroll, got (%g,%g) commands=%+v", d.viewOffsetX, d.viewOffsetY, v.messages)
			}
		})
	}
}

func TestLoupeTouchKeepsItsRouteAndProjectsWithViewport(t *testing.T) {
	v := renderIPadFullscreen(t, nil)
	a := v.remote
	v.click("缩放")
	d := &a.desktop
	d.state.Displays = []domain.ScreenDisplay{{ID: 1, Active: true, Width: 1000, Height: 800}}
	lens := domain.ScreenCursorLens{SrcX: .3, SrcY: .4, SrcW: .2, SrcH: .1, DstX: .35, DstY: .35, DstW: .4, DstH: .4}
	d.cursor.applyRemote(domain.ScreenCursorState{DisplayID: 1, X: .4, Y: .45, Visible: true, Lens: &lens}, a.now())
	d.setViewport(2, 35, -20)
	v.Frame()
	stage := v.bounds("桌面画面")
	frame := d.viewportFrameRect(stage)
	x, y := cursorScreenPoint(frame, .4, .45, &lens)
	if math.Abs(float64(x-(frame.X+.55*frame.W))) > .001 || math.Abs(float64(y-(frame.Y+.55*frame.H))) > .001 {
		t.Fatalf("projected cursor (%g,%g) disagrees with zoomed pixels in %+v", x, y, frame)
	}

	// Double-tap drag starts on the transformed lens, then stays in that route
	// even if the Mac reports its floating lens somewhere else mid-gesture.
	start := ui.Point{X: x, Y: y}
	v.tap(start)
	v.messages = nil
	v.FingerDown(start)
	v.Advance(fullscreenDoubleTapHoldMin + time.Millisecond)
	changed := lens
	changed.DstX = 0
	d.cursor.Lens = &changed
	move := ui.Point{X: x + 62, Y: y - 32}
	v.FingerMove(move)
	v.FingerUp(move)
	travel := point{62, -32}
	factor := 1 - fullscreenDeadzonePt/travel.length()
	wantX := math.Trunc(62 * factor / float64(frame.W) * .2 / .4 * 1000)
	wantY := math.Trunc(-32 * factor / float64(frame.H) * .1 / .4 * 800)
	if len(v.messages) != 3 || v.messages[0].Type != "mouse-down" || v.messages[1].Type != "m" || v.messages[1].DX != wantX || v.messages[1].DY != wantY || v.messages[2].Type != "mouse-up" {
		t.Fatalf("expected precise drag delta (%g,%g), got %+v", wantX, wantY, v.messages)
	}
	if d.viewOffsetX != 35 || d.viewOffsetY != -20 || d.vpad.phase != vpadIdle {
		t.Fatal("lens drag affected the local viewport or raised the virtual trackpad")
	}

	v.messages = nil
	d.cursor.Lens = &lens
	outside := ui.Point{X: stage.X + 12, Y: start.Y}
	v.FingerDown(outside)
	v.FingerMove(start)
	v.FingerUp(start)
	if d.viewOffsetX <= 35 || len(v.messages) != 0 {
		t.Fatalf("outside press crossing into lens should pan only, offset=%g messages=%+v", d.viewOffsetX, v.messages)
	}

	d.resetViewport()
	v.FingerDown(outside)
	v.FingerMove(ui.Point{X: outside.X + 30, Y: outside.Y})
	v.FingerUp(ui.Point{X: outside.X + 30, Y: outside.Y})
	if len(v.messages) == 0 || v.messages[0].Type != "m" || d.viewScale != 1 || d.viewOffsetX != 0 {
		t.Fatalf("outside press at 1x should move the remote cursor, offset=%g messages=%+v", d.viewOffsetX, v.messages)
	}
}

func TestViewportAnchorAndLetterboxBounds(t *testing.T) {
	v := desktopView{state: screenState{Width: 400, Height: 200}}
	stage := ui.Rect{W: 400, H: 400}
	v.scaleViewport(stage, ui.Point{X: 160, Y: 190}, ui.Point{X: 190, Y: 210}, 3)
	x, y := cursorScreenPoint(v.viewportFrameRect(stage), .4, .45, nil)
	if x != 190 || y != 210 {
		t.Fatalf("pinch must keep the same pixel under the moving center, got (%g,%g)", x, y)
	}
	v.panViewport(stage, -900, 900)
	if v.viewOffsetX != -400 || v.viewOffsetY != 100 {
		t.Fatalf("zoomed content must cover the stage at its pan limits, got (%g,%g)", v.viewOffsetX, v.viewOffsetY)
	}
	v.scaleViewport(stage, stage.Center(), stage.Center(), 1.5)
	if v.viewOffsetY != 0 {
		t.Fatalf("letterboxed axis should stay centered, got y=%g", v.viewOffsetY)
	}
}

func TestViewportResetAcrossFullscreenLayouts(t *testing.T) {
	for _, tc := range []struct {
		name   string
		w, h   float32
		tablet bool
	}{
		{"portrait", 375, 667, false},
		{"one-column landscape", 667, 375, false},
		{"two-column landscape", 874, 402, false},
		{"tablet side rail", 1133, 744, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v, _ := renderWithBuiltinKeyboard(t, func(a *app) {
				a.desktop.tabletKnown, a.desktop.tablet = true, tc.tablet
			})
			v.Resize(tc.w, tc.h)
			v.Frame()
			v.message(availableScreen)
			a := v.remote
			d := &a.desktop
			v.bounds("缩放")
			v.bounds("2.2×")
			if _, ok := v.Find("1× 还原"); ok {
				t.Fatal("default viewport leaves a reset control")
			}
			a.mirror.screenLocked = true
			a.refresh()
			d.setViewport(1, 4, 0)
			v.Frame()
			v.bounds("1× 还原")
			d.setViewport(1.8, 18, -12)
			v.Frame()
			badge := v.bounds("1.8× · 还原")
			lock := v.bounds("🔒 锁屏 · 输密码")
			stage := v.bounds("桌面画面")
			if badge.X-stage.X != 10 || badge.Y-stage.Y != 8 || badge.X+badge.W >= lock.X {
				t.Fatalf("reset capsule not clear of lock capsule: reset=%+v lock=%+v stage=%+v", badge, lock, stage)
			}
			v.click("🔒 锁屏 · 输密码")
			if _, ok := v.Find("1.8× · 还原"); ok {
				t.Fatal("reset capsule overlaps open keyboard")
			}
			a.dismissKeyboard()
			v.Frame()
			v.messages = nil
			v.click("1.8× · 还原")
			if _, ok := v.Find("1.8× · 还原"); ok || d.viewScale != 1 || d.viewOffsetX != 0 || d.viewOffsetY != 0 || len(v.messages) != 0 {
				t.Fatalf("reset did not restore viewport locally: scale=%g offset=(%g,%g) messages=%+v", d.viewScale, d.viewOffsetX, d.viewOffsetY, v.messages)
			}
		})
	}
}

func TestQualityPreservesLoupeAndLocalViewport(t *testing.T) {
	v := renderIPadFullscreen(t, nil)
	a := v.remote
	a.desktop.setViewport(2, 20, -30)
	for _, wantZoom := range []float64{1, 2.2} {
		if wantZoom > 1 {
			v.click("缩放")
		}
		// A stale status can arrive between tapping the loupe button and picking quality.
		stale := a.desktop.state
		stale.Zoom, stale.Follow = 4, true
		a.updateScreen(stale)
		a.setScreenQuality(screenQualitySmooth)
		msg := v.last()
		if msg.Action != "zoom" || msg.Zoom != wantZoom || msg.Follow == nil || *msg.Follow != (wantZoom > 1) || msg.MaxEdge != 1600 {
			t.Fatalf("quality sent wrong loupe configuration for %gx: %+v", wantZoom, msg)
		}
		if d := &a.desktop; d.viewScale != 2 || d.viewOffsetX != 20 || d.viewOffsetY != -30 || d.zoom != wantZoom {
			t.Fatalf("quality changed viewport or loupe: scale=%g offset=(%g,%g) loupe=%g", d.viewScale, d.viewOffsetX, d.viewOffsetY, d.zoom)
		}
	}
}

func TestViewportResetsOnDisplayChangeAndReconnect(t *testing.T) {
	v := renderIPadFullscreen(t, nil)
	a := v.remote
	d := &a.desktop
	assertReset := func() {
		t.Helper()
		if d.viewScale != 1 || d.viewOffsetX != 0 || d.viewOffsetY != 0 {
			t.Fatalf("expected fresh viewport, got %gx offset=(%g,%g)", d.viewScale, d.viewOffsetX, d.viewOffsetY)
		}
	}
	d.state.Displays = []domain.ScreenDisplay{{ID: 1, Active: true}}
	d.setViewport(2, 30, 20)
	state := d.state
	state.Displays = []domain.ScreenDisplay{{ID: 2, Active: true}}
	a.updateScreen(state)
	assertReset()
	d.setViewport(2, 30, 20)
	a.exitScreenToHome(false)
	assertReset()
	a.startScreen()
	assertReset()
	d.setViewport(2, 30, 20)
	a.resetPeer()
	assertReset()
}

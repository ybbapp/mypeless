package mobileapp

import (
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
)

func TestDesktopPinchIsLocal(t *testing.T) {
	for _, tc := range []struct {
		name      string
		startZoom bool
		locked    bool
		wantPeak  float64
	}{
		{"unlocked", false, false, 2.15},
		{"locked after button zoom", true, true, 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := renderIPadFullscreen(t, nil)
			a := v.remote
			a.mirror.screenLocked = tc.locked
			if tc.startZoom {
				v.click("缩放")
			}
			prefs := a.prefs.ScreenZoomLevel
			v.messages = nil
			stage := v.bounds("桌面画面")
			cx, cy := float64(stage.Center().X), float64(stage.Center().Y)
			now := a.now()
			a.handleTwoFingerGesture(now, "begin", cx-24, cy-16, 100, 0, 0, false)
			a.handleTwoFingerGesture(now.Add(16*time.Millisecond), "move", cx-14, cy-7, 190, 0, 0, false)
			a.handleTwoFingerGesture(now.Add(180*time.Millisecond), "move", cx-14, cy-7, 215, 0, 0, false)
			a.handleTwoFingerGesture(now.Add(200*time.Millisecond), "end", 0, 0, 0, 0, 0, false)
			if d := &a.desktop; d.viewScale != tc.wantPeak || d.viewOffsetX == 0 || d.viewOffsetY == 0 || !d.followCursor || d.zoom > 1.01 || d.vpad.phase != vpadIdle {
				t.Fatalf("pinch produced scale=%g offset=(%g,%g) follow=%v loupe=%g overlay=%v", d.viewScale, d.viewOffsetX, d.viewOffsetY, d.followCursor, d.zoom, d.vpad.phase)
			}

			// Shrink to exactly the 1.12x boundary before lifting the fingers.
			now = now.Add(time.Second)
			a.handleTwoFingerGesture(now, "begin", cx, cy, 400, 0, 0, false)
			a.handleTwoFingerGesture(now.Add(16*time.Millisecond), "move", cx, cy, 112, 0, 0, false)
			a.handleTwoFingerGesture(now.Add(32*time.Millisecond), "end", 0, 0, 0, 0, 0, false)
			if d := &a.desktop; d.viewScale != 1 || d.viewOffsetX != 0 || d.viewOffsetY != 0 || d.followCursor || d.zoom > 1.01 || a.prefs.ScreenZoomLevel != prefs {
				t.Fatalf("snap produced scale=%g offset=(%g,%g) follow=%v loupe=%g", d.viewScale, d.viewOffsetX, d.viewOffsetY, d.followCursor, d.zoom)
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

func TestZoomedSingleFingerMovesCursorAndIgnoresLegacyLens(t *testing.T) {
	v := renderIPadFullscreen(t, nil)
	a := v.remote
	d := &a.desktop
	d.state.CursorSep = true
	d.state.Displays = []domain.ScreenDisplay{{ID: 1, Active: true, Width: 1000, Height: 800}}
	// Even if a legacy Mac frame carries a Lens field, local viewport zoom keeps activeLoupe disabled.
	lens := domain.ScreenCursorLens{SrcX: .3, SrcY: .4, SrcW: .2, SrcH: .1, DstX: .35, DstY: .35, DstW: .4, DstH: .4}
	d.cursor.applyRemote(domain.ScreenCursorState{DisplayID: 1, X: .4, Y: .45, Visible: true, Lens: &lens}, a.now())
	v.messages = nil
	v.click("缩放")
	if d.viewScale != 2.2 || !d.followCursor || d.zoom > 1.01 || d.activeLoupe() != nil {
		t.Fatalf("expected local 2.2x follow mode without remote loupe: scale=%g follow=%v zoom=%g lens=%+v", d.viewScale, d.followCursor, d.zoom, d.activeLoupe())
	}
	if len(v.messages) != 0 {
		t.Fatalf("tapping zoom sent unexpected remote commands: %+v", v.messages)
	}

	// Single-finger drag anywhere in zoomed mode moves the cursor and re-centers the viewport immediately.
	stage := v.bounds("桌面画面")
	prevX, prevY := d.viewOffsetX, d.viewOffsetY
	start := ui.Point{X: stage.X + 40, Y: stage.Center().Y}
	end := ui.Point{X: start.X + 90, Y: start.Y - 40}
	v.FingerDown(start)
	v.FingerMove(end)
	v.FingerUp(end)
	if len(v.messages) == 0 || v.messages[0].Type != "m" {
		t.Fatalf("expected zoomed single-finger drag to emit mouse moves, got %+v", v.messages)
	}
	for _, msg := range v.messages {
		if msg.Type == "screen" && msg.Action == "zoom" {
			t.Fatalf("zoomed drag must send 0 screen/zoom commands, got %+v", msg)
		}
	}
	if d.viewOffsetX == prevX && d.viewOffsetY == prevY {
		t.Fatalf("expected viewport to follow cursor drag, stayed at (%g,%g)", prevX, prevY)
	}
	if !d.followCursor {
		t.Fatal("expected followCursor to remain true during single-finger cursor drag")
	}

	// Lens projection helper itself remains accurate for compatibility callers.
	frame := d.viewportFrameRect(stage)
	x, y := cursorScreenPoint(frame, .4, .45, &lens)
	if math.Abs(float64(x-(frame.X+.55*frame.W))) > .001 || math.Abs(float64(y-(frame.Y+.55*frame.H))) > .001 {
		t.Fatalf("projected cursor (%g,%g) disagrees with zoomed pixels in %+v", x, y, frame)
	}
}

func TestCenterViewportOnCursorAndEdgeClamping(t *testing.T) {
	v := desktopView{state: screenState{Width: 1600, Height: 800}}
	stage := ui.Rect{W: 800, H: 800}
	v.setViewport(3, 0, 0)
	// Center cursor keeps viewport centered.
	v.centerViewportOnCursor(stage, 0.5, 0.5)
	if v.viewOffsetX != 0 || v.viewOffsetY != 0 {
		t.Fatalf("center cursor offset = (%g,%g), want (0,0)", v.viewOffsetX, v.viewOffsetY)
	}
	// Interior cursor lands at exact stage center (400, 400).
	// Frame at 3x is 2400x1200 -> pan limits x=±800, y=±200.
	v.centerViewportOnCursor(stage, 0.4, 0.45)
	cx, cy := cursorScreenPoint(v.viewportFrameRect(stage), 0.4, 0.45, nil)
	if math.Abs(float64(cx-400)) > 0.01 || math.Abs(float64(cy-400)) > 0.01 {
		t.Fatalf("cursor (%g,%g) not centered at (400,400)", cx, cy)
	}
	// Extreme corners clamp tightly with zero black borders.
	for _, pt := range [][2]float64{{0, 0}, {1, 1}, {-0.5, 1.5}} {
		v.centerViewportOnCursor(stage, pt[0], pt[1])
		frame := v.viewportFrameRect(stage)
		if frame.X > stage.X+0.01 || frame.Y > stage.Y+0.01 ||
			frame.X+frame.W < stage.X+stage.W-0.01 || frame.Y+frame.H < stage.Y+stage.H-0.01 {
			t.Fatalf("cursor %v exposed black border: frame=%+v stage=%+v", pt, frame, stage)
		}
	}
	// Letterboxed axis remains centered when enlarged frame still doesn't fill stage height.
	v.setViewport(1.5, 0, 0)
	v.centerViewportOnCursor(stage, 0.1, 0.1)
	if v.viewOffsetY != 0 {
		t.Fatalf("letterboxed axis must stay centered, got y=%g", v.viewOffsetY)
	}
}

func TestZoomCursorFollowStateMachine(t *testing.T) {
	v := renderIPadFullscreen(t, nil)
	a := v.remote
	d := &a.desktop
	d.state.CursorSep = true
	d.state.Displays = []domain.ScreenDisplay{{ID: 1, Active: true, Width: 1600, Height: 1000}}
	now := a.now()
	d.cursor.applyRemote(domain.ScreenCursorState{DisplayID: 1, X: 0.5, Y: 0.5, Visible: true}, now)
	stage := v.bounds("桌面画面")
	cx, cy := float64(stage.Center().X), float64(stage.Center().Y)

	// 1. Pinch in sets followCursor=true while keeping the finger midpoint anchor (no jump on remote echo mid-pinch).
	a.handleTwoFingerGesture(now, "begin", cx-30, cy-20, 100, 0, 0, false)
	a.handleTwoFingerGesture(now.Add(16*time.Millisecond), "move", cx-30, cy-20, 200, 0, 0, false)
	anchorX, anchorY := d.viewOffsetX, d.viewOffsetY
	if !d.followCursor {
		t.Fatal("expected pinch zoom > 1.01 to set followCursor=true")
	}
	v.message(`{"type":"screen-cursor","displayId":1,"x":0.2,"y":0.2,"visible":true}`)
	if d.viewOffsetX != anchorX || d.viewOffsetY != anchorY {
		t.Fatalf("mid-pinch remote cursor stole finger anchor: got (%g,%g), want (%g,%g)", d.viewOffsetX, d.viewOffsetY, anchorX, anchorY)
	}
	a.handleTwoFingerGesture(now.Add(32*time.Millisecond), "end", 0, 0, 0, 0, 0, false)

	// 2. Two-finger pan pauses followCursor and holds manual view.
	v.messages = nil
	a.handleTwoFingerGesture(now.Add(100*time.Millisecond), "begin", cx, cy, 100, 0, 0, false)
	a.handleTwoFingerGesture(now.Add(120*time.Millisecond), "move", cx+40, cy+25, 100, 0, 0, false)
	a.handleTwoFingerGesture(now.Add(140*time.Millisecond), "end", 0, 0, 0, 0, 0, false)
	manualX, manualY := d.viewOffsetX, d.viewOffsetY
	if d.followCursor {
		t.Fatal("expected two-finger pan to pause followCursor")
	}

	// 3. Remote cursor jitter <= 0.002 deadzone must NOT steal manual view.
	v.message(`{"type":"screen-cursor","displayId":1,"x":0.2015,"y":0.2005,"visible":true}`)
	if d.followCursor || d.viewOffsetX != manualX || d.viewOffsetY != manualY {
		t.Fatalf("tiny jitter stole manual view: follow=%v offset=(%g,%g) want (%g,%g)", d.followCursor, d.viewOffsetX, d.viewOffsetY, manualX, manualY)
	}

	// 4. Remote cursor movement > 0.002 resumes followCursor and re-centers viewport.
	v.message(`{"type":"screen-cursor","displayId":1,"x":0.75,"y":0.70,"visible":true}`)
	if !d.followCursor {
		t.Fatal("expected remote cursor move > 0.002 to resume followCursor")
	}
	wantX, wantY := d.centeredViewOffset(a.vpadStageRect(), d.viewScale, d.cursor.PredX, d.cursor.PredY)
	if math.Abs(float64(d.viewOffsetX-wantX)) > 0.01 || math.Abs(float64(d.viewOffsetY-wantY)) > 0.01 {
		t.Fatalf("expected remote follow offset (%g,%g), got (%g,%g)", wantX, wantY, d.viewOffsetX, d.viewOffsetY)
	}

	// 5. Pan again, then local drag immediately resumes followCursor with zero lag.
	d.panViewport(a.vpadStageRect(), 50, 30)
	if d.followCursor {
		t.Fatal("expected panViewport to pause followCursor")
	}
	a.predictCursorDelta(-200, -100)
	if !d.followCursor {
		t.Fatal("expected local cursor drag to resume followCursor")
	}
	wantX, wantY = d.centeredViewOffset(a.vpadStageRect(), d.viewScale, d.cursor.PredX, d.cursor.PredY)
	if math.Abs(float64(d.viewOffsetX-wantX)) > 0.01 || math.Abs(float64(d.viewOffsetY-wantY)) > 0.01 {
		t.Fatalf("expected zero-lag local follow offset (%g,%g), got (%g,%g)", wantX, wantY, d.viewOffsetX, d.viewOffsetY)
	}

	// 6. Pinch-pan + cursor follow never emitted a single remote screen/zoom message.
	for _, msg := range v.messages {
		if msg.Type == "screen" && msg.Action == "zoom" {
			t.Fatalf("unexpected remote screen/zoom command: %+v", msg)
		}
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

func TestDualZoomButtonsLocalAcrossAllFourLayouts(t *testing.T) {
	for _, tc := range []struct {
		name   string
		w, h   float32
		tablet bool
	}{
		{"top stage", 375, 667, false},
		{"utility wing", 667, 375, false},
		{"utility wing two col", 874, 402, false},
		{"side rail", 1133, 744, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := render(t, func(a *app) {
				a.desktop.tabletKnown, a.desktop.tablet = true, tc.tablet
			})
			v.Resize(tc.w, tc.h)
			v.Frame()
			v.message(availableScreen)
			v.message(`{"type":"screen-state","available":true,"permission":true,"active":true,"cursorSep":true,"width":2560,"height":1600,"fps":60,"zoom":1,"follow":false}`)
			v.message(`{"type":"screen-cursor","displayId":1,"x":0.2,"y":0.2,"visible":true}`)
			v.Frame()
			a := v.remote
			d := &a.desktop
			v.messages = nil

			// 1. Tap "缩放" -> local 2.2x centered on cursor, reset pill visible, 0 action:"zoom".
			v.click("缩放")
			if d.viewScale != 2.2 || !d.followCursor || d.zoom > 1.01 {
				t.Fatalf("expected 2.2x local follow, got scale=%g follow=%v loupe=%g", d.viewScale, d.followCursor, d.zoom)
			}
			v.bounds("2.2× · 还原")

			// 2. Tap "2.2×" -> cycles to 3x, stays centered, 0 action:"zoom".
			v.click("2.2×")
			if d.viewScale != 3 || !d.followCursor {
				t.Fatalf("expected 3x local follow, got scale=%g follow=%v", d.viewScale, d.followCursor)
			}
			v.bounds("3× · 还原")

			// 3. Tap "缩放" -> back to 1x, offset zeroed, reset pill hidden, remembers 3x.
			v.click("缩放")
			if d.viewScale != 1 || d.viewOffsetX != 0 || d.viewOffsetY != 0 || d.followCursor {
				t.Fatalf("expected reset to 1x, got scale=%g offset=(%g,%g) follow=%v", d.viewScale, d.viewOffsetX, d.viewOffsetY, d.followCursor)
			}
			if _, ok := v.Find("3× · 还原"); ok {
				t.Fatal("reset pill should hide at 1x")
			}
			v.bounds("3×")

			// 4. Tap "3×" while at 1x -> activates 4x centered.
			v.click("3×")
			if d.viewScale != 4 || !d.followCursor {
				t.Fatalf("expected 4x local follow, got scale=%g follow=%v", d.viewScale, d.followCursor)
			}
			// 5. Tap top-left "4× · 还原" -> resets locally to 1x.
			v.click("4× · 还原")
			if d.viewScale != 1 || d.viewOffsetX != 0 || d.viewOffsetY != 0 || d.followCursor {
				t.Fatalf("expected pill reset to 1x, got scale=%g offset=(%g,%g) follow=%v", d.viewScale, d.viewOffsetX, d.viewOffsetY, d.followCursor)
			}
			for _, msg := range v.messages {
				if msg.Type == "screen" && msg.Action == "zoom" {
					t.Fatalf("layout %s emitted remote action:zoom: %+v", tc.name, msg)
				}
			}
		})
	}
}

func TestQualityKeepsRemoteLoupeDisabledAndPreservesLocalViewport(t *testing.T) {
	v := renderIPadFullscreen(t, nil)
	a := v.remote
	a.desktop.setViewport(2, 20, -30)
	v.Frame()
	for _, step := range []struct {
		tapZoom bool
		want    float64
	}{
		{false, 2},
		{true, 1},
		{true, 2},
	} {
		if step.tapZoom {
			v.click("缩放")
		}
		// Even if a stale status reports zoom=4, quality commands keep the remote loupe disabled.
		stale := a.desktop.state
		stale.Zoom, stale.Follow = 4, true
		a.updateScreen(stale)
		a.setScreenQuality(screenQualitySmooth)
		msg := v.last()
		if msg.Action != "zoom" || msg.Zoom != 1 || msg.Follow == nil || *msg.Follow || msg.MaxEdge != 1600 {
			t.Fatalf("quality must keep remote loupe disabled: %+v", msg)
		}
		if d := &a.desktop; d.viewScale != step.want || d.zoom > 1.01 {
			t.Fatalf("quality changed local viewport or re-enabled loupe: scale=%g want=%g loupe=%g", d.viewScale, step.want, d.zoom)
		}
	}
}

func TestViewportResetsOnDisplayChangeAndReconnect(t *testing.T) {
	v := renderIPadFullscreen(t, nil)
	a := v.remote
	d := &a.desktop
	assertReset := func() {
		t.Helper()
		if d.viewScale != 1 || d.viewOffsetX != 0 || d.viewOffsetY != 0 || d.followCursor {
			t.Fatalf("expected fresh viewport, got %gx offset=(%g,%g) follow=%v", d.viewScale, d.viewOffsetX, d.viewOffsetY, d.followCursor)
		}
	}
	d.state.Displays = []domain.ScreenDisplay{{ID: 1, Active: true}}
	d.setViewport(2, 30, 20)
	d.followCursor = true
	state := d.state
	state.Displays = []domain.ScreenDisplay{{ID: 2, Active: true}}
	a.updateScreen(state)
	assertReset()
	d.setViewport(2, 30, 20)
	d.followCursor = true
	a.exitScreenToHome(false)
	assertReset()
	a.startScreen()
	assertReset()
	d.setViewport(2, 30, 20)
	d.followCursor = true
	a.resetPeer()
	assertReset()
}

func TestExportZoomCursorFollowScreenshots(t *testing.T) {
	dir := os.Getenv("ZOOM_FOLLOW_SCREENSHOTS")
	if dir == "" {
		t.Skip("set ZOOM_FOLLOW_SCREENSHOTS to export screenshots")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	makeBitmap := func(w, h int) *ui.Bitmap {
		img := image.NewRGBA(image.Rect(0, 0, w, h))
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				bg := color.RGBA{R: 26, G: 38, B: 62, A: 255}
				if (x/80+y/80)%2 == 0 {
					bg = color.RGBA{R: 34, G: 49, B: 79, A: 255}
				}
				if x < 24 || x >= w-24 || y < 24 || y >= h-24 {
					bg = color.RGBA{R: 59, G: 130, B: 246, A: 255}
				}
				// Highlight a distinct target card around (0.25, 0.30).
				tx, ty := int(float64(w)*0.25), int(float64(h)*0.30)
				if x >= tx-110 && x <= tx+110 && y >= ty-70 && y <= ty+70 {
					bg = color.RGBA{R: 52, G: 84, B: 138, A: 255}
					if x >= tx-110 && x <= tx-104 || x >= tx+104 && x <= tx+110 || y >= ty-70 && y <= ty-64 || y >= ty+64 && y <= ty+70 {
						bg = color.RGBA{R: 125, G: 211, B: 252, A: 255}
					}
				}
				img.SetRGBA(x, y, bg)
			}
		}
		return ui.NewBitmap(img)
	}
	save := func(v *harness, name string) {
		t.Helper()
		f, err := os.Create(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, v.Image()); err != nil {
			t.Fatal(err)
		}
	}

	// 1 & 2: iPad landscape SideRail (1x default and 2.2x centered on cursor).
	v := renderIPadFullscreen(t, nil)
	v.remote.desktop.bitmap = makeBitmap(1280, 800)
	v.message(`{"type":"screen-state","available":true,"permission":true,"active":true,"cursorSep":true,"width":1280,"height":800,"fps":60,"zoom":1,"follow":false}`)
	v.message(`{"type":"screen-cursor","displayId":1,"x":0.25,"y":0.30,"visible":true,"shape":"arrow"}`)
	v.Frame()
	save(v, "01-ipad-1x-default.png")
	v.click("缩放")
	v.Frame()
	save(v, "02-ipad-2.2x-cursor-follow.png")

	// 3: iPhone portrait TopStage (2.2x centered on cursor).
	vp := render(t, func(a *app) {
		a.desktop.tabletKnown, a.desktop.tablet = true, false
	})
	vp.Resize(390, 844)
	vp.Frame()
	vp.message(availableScreen)
	vp.remote.desktop.bitmap = makeBitmap(1280, 800)
	vp.message(`{"type":"screen-state","available":true,"permission":true,"active":true,"cursorSep":true,"width":1280,"height":800,"fps":60,"zoom":1,"follow":false}`)
	vp.message(`{"type":"screen-cursor","displayId":1,"x":0.25,"y":0.30,"visible":true,"shape":"arrow"}`)
	vp.click("缩放")
	vp.Frame()
	save(vp, "03-phone-portrait-2.2x.png")
}

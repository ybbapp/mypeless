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

func TestKeepCursorInComfortBox(t *testing.T) {
	v := desktopView{state: screenState{Width: 1600, Height: 800}}
	stage := ui.Rect{X: 100, Y: 50, W: 800, H: 800}
	// At 3x, fitted frame is 2400x1200. Comfort box is X:[300,700], Y:[250,650].
	v.setViewport(3, 0, 0)
	v.centerViewportOnCursor(stage, 0.5, 0.5)
	if v.viewOffsetX != 0 || v.viewOffsetY != 0 {
		t.Fatalf("initial centered offset = (%g,%g), want (0,0)", v.viewOffsetX, v.viewOffsetY)
	}

	// Case 1: Repeated moves inside the central 50% comfort box keep viewport strictly still.
	minX := stage.X + cursorComfortBoxMargin*stage.W
	maxX := stage.X + (1-cursorComfortBoxMargin)*stage.W
	minY := stage.Y + cursorComfortBoxMargin*stage.H
	maxY := stage.Y + (1-cursorComfortBoxMargin)*stage.H
	for _, pt := range [][2]float64{{0.42, 0.35}, {0.58, 0.65}, {0.50, 0.50}, {0.42, 0.65}} {
		if changed := v.keepCursorInComfortBox(stage, pt[0], pt[1]); changed {
			t.Fatalf("cursor %v inside comfort box unexpectedly moved viewport to (%g,%g)", pt, v.viewOffsetX, v.viewOffsetY)
		}
		if v.viewOffsetX != 0 || v.viewOffsetY != 0 {
			t.Fatalf("expected 0px shake for %v, got (%g,%g)", pt, v.viewOffsetX, v.viewOffsetY)
		}
	}

	// Case 2: Pushing past right (75%) and bottom (75%) comfort-box edges pans minimally
	// so the cursor stays pinned on maxX/maxY without snapping back to center.
	if !v.keepCursorInComfortBox(stage, 0.62, 0.72) {
		t.Fatal("expected push past right/bottom comfort-box edge to move viewport")
	}
	px, py := cursorScreenPoint(v.viewportFrameRect(stage), 0.62, 0.72, nil)
	if math.Abs(float64(px-maxX)) > 0.01 || math.Abs(float64(py-maxY)) > 0.01 {
		t.Fatalf("expected cursor pinned at (%g,%g), got (%g,%g)", maxX, maxY, px, py)
	}

	// Continuing to the extreme right/bottom clamps tightly with zero black borders.
	for _, pt := range [][2]float64{{0.66, 0.76}, {0.72, 0.82}, {0.80, 0.90}} {
		v.keepCursorInComfortBox(stage, pt[0], pt[1])
		frame := v.viewportFrameRect(stage)
		if frame.X > stage.X+0.01 || frame.Y > stage.Y+0.01 ||
			frame.X+frame.W < stage.X+stage.W-0.01 || frame.Y+frame.H < stage.Y+stage.H-0.01 {
			t.Fatalf("cursor %v exposed black border: frame=%+v stage=%+v", pt, frame, stage)
		}
	}

	// Case 3: Pushing back past left (25%) and top (25%) edges pans minimally to minX/minY.
	v.centerViewportOnCursor(stage, 0.5, 0.5)
	if !v.keepCursorInComfortBox(stage, 0.38, 0.28) {
		t.Fatal("expected push past left/top comfort-box edge to move viewport")
	}
	px, py = cursorScreenPoint(v.viewportFrameRect(stage), 0.38, 0.28, nil)
	if math.Abs(float64(px-minX)) > 0.01 || math.Abs(float64(py-minY)) > 0.01 {
		t.Fatalf("expected cursor pinned at (%g,%g), got (%g,%g)", minX, minY, px, py)
	}

	// Case 4: Jumping far outside visible stage recenters cursor so it is never lost.
	v.centerViewportOnCursor(stage, 0.5, 0.5)
	for _, pt := range [][2]float64{{0.95, 0.5}, {0.05, 0.5}, {0.5, 0.98}, {0.5, 0.02}} {
		if !v.keepCursorInComfortBox(stage, pt[0], pt[1]) {
			t.Fatalf("expected out-of-stage jump %v to move viewport", pt)
		}
		wantX, wantY := v.centeredViewOffset(stage, v.viewScale, pt[0], pt[1])
		if math.Abs(float64(v.viewOffsetX-wantX)) > 0.01 || math.Abs(float64(v.viewOffsetY-wantY)) > 0.01 {
			t.Fatalf("out-of-stage jump %v got offset (%g,%g), want centered (%g,%g)", pt, v.viewOffsetX, v.viewOffsetY, wantX, wantY)
		}
		v.centerViewportOnCursor(stage, 0.5, 0.5)
	}

	// Case 5: Letterboxed axis remains centered.
	v.setViewport(1.5, 0, 0)
	v.keepCursorInComfortBox(stage, 0.1, 0.1)
	if v.viewOffsetY != 0 {
		t.Fatalf("letterboxed axis must stay centered, got y=%g", v.viewOffsetY)
	}
}

func TestInitialZoomCentersThenComfortBoxHoldsStill(t *testing.T) {
	v := renderIPadFullscreen(t, nil)
	a := v.remote
	d := &a.desktop
	d.state.CursorSep = true
	d.state.Displays = []domain.ScreenDisplay{{ID: 1, Active: true, Width: 1600, Height: 1000}}
	now := a.now()
	d.cursor.applyRemote(domain.ScreenCursorState{DisplayID: 1, X: 0.35, Y: 0.40, Visible: true}, now)
	stage := v.bounds("桌面画面")

	// First activation via "缩放" still centers the cursor.
	v.click("缩放")
	if d.viewScale != 2.2 || !d.followCursor {
		t.Fatalf("expected 2.2x follow mode, got scale=%g follow=%v", d.viewScale, d.followCursor)
	}
	cx, cy := cursorScreenPoint(d.viewportFrameRect(stage), 0.35, 0.40, nil)
	if math.Abs(float64(cx-stage.Center().X)) > 0.01 || math.Abs(float64(cy-stage.Center().Y)) > 0.01 {
		t.Fatalf("first zoom did not center cursor: got (%g,%g), stage center (%g,%g)", cx, cy, stage.Center().X, stage.Center().Y)
	}

	// Small back-and-forth movement inside comfort box causes strictly 0 viewport shift.
	lockedX, lockedY := d.viewOffsetX, d.viewOffsetY
	for _, pt := range [][2]float64{{0.37, 0.42}, {0.33, 0.38}, {0.36, 0.41}, {0.35, 0.40}} {
		a.receive(event{
			Type:   "screen-cursor",
			Cursor: &domain.ScreenCursorState{DisplayID: 1, X: pt[0], Y: pt[1], Visible: true},
		})
		if d.viewOffsetX != lockedX || d.viewOffsetY != lockedY {
			t.Fatalf("comfort-box move %v shifted viewport from (%g,%g) to (%g,%g)", pt, lockedX, lockedY, d.viewOffsetX, d.viewOffsetY)
		}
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

	// 5. Pan slightly so cursor stays inside comfort box; resuming follow on move must NOT jump.
	stageRect := a.vpadStageRect()
	d.panViewport(stageRect, 10, 8)
	manualX, manualY = d.viewOffsetX, d.viewOffsetY
	if d.followCursor {
		t.Fatal("expected panViewport to pause followCursor")
	}
	v.message(`{"type":"screen-cursor","displayId":1,"x":0.76,"y":0.71,"visible":true}`)
	if !d.followCursor {
		t.Fatal("expected remote move inside comfort box to resume followCursor")
	}
	if d.viewOffsetX != manualX || d.viewOffsetY != manualY {
		t.Fatalf("resuming follow inside comfort box jumped viewport: got (%g,%g), want (%g,%g)", d.viewOffsetX, d.viewOffsetY, manualX, manualY)
	}

	// 6. Pan again, then local drag stays in comfort box (no jump) and then pushes edge smoothly.
	d.panViewport(stageRect, 15, 10)
	manualX, manualY = d.viewOffsetX, d.viewOffsetY
	if d.followCursor {
		t.Fatal("expected panViewport to pause followCursor")
	}
	a.predictCursorDelta(-20, -10)
	if !d.followCursor {
		t.Fatal("expected local cursor drag to resume followCursor")
	}
	if d.viewOffsetX != manualX || d.viewOffsetY != manualY {
		t.Fatalf("small local drag inside comfort box jumped viewport: got (%g,%g), want (%g,%g)", d.viewOffsetX, d.viewOffsetY, manualX, manualY)
	}

	// Move further so cursor pushes past left/top comfort-box edge (still inside stage):
	// viewport must shift minimally to pin cursor on the comfort-box edge, NOT jump to center.
	minX := stageRect.X + cursorComfortBoxMargin*stageRect.W
	minY := stageRect.Y + cursorComfortBoxMargin*stageRect.H
	a.predictCursorDelta(-400, -250)
	px, py := cursorScreenPoint(d.viewportFrameRect(stageRect), d.cursor.PredX, d.cursor.PredY, nil)
	if math.Abs(float64(px-minX)) > 0.01 || math.Abs(float64(py-minY)) > 0.01 {
		t.Fatalf("expected pushed cursor on comfort-box edge (%g,%g), got (%g,%g)", minX, minY, px, py)
	}

	// 7. Pinch-pan + cursor follow never emitted a single remote screen/zoom message.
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
			v.bounds("满屏")
			if _, ok := v.Find("还原"); ok {
				t.Fatal("default viewport should show 缩放, not 还原")
			}
			a.mirror.screenLocked = true
			a.refresh()
			d.setViewport(1, 4, 0)
			v.Frame()
			v.bounds("还原")
			if _, ok := v.Find("1× 还原"); ok {
				t.Fatal("floating reset capsule must be removed")
			}
			d.setViewport(1.8, 18, -12)
			v.Frame()
			v.bounds("还原")
			v.bounds("1.8×")
			if _, ok := v.Find("1.8× · 还原"); ok {
				t.Fatal("floating reset capsule must not overlay desktop menu bar")
			}
			v.bounds("🔒 锁屏 · 输密码")
			v.click("🔒 锁屏 · 输密码")
			v.bounds("还原")
			a.dismissKeyboard()
			v.Frame()
			v.messages = nil
			v.click("还原")
			if _, ok := v.Find("还原"); ok || d.viewScale != 1 || d.viewOffsetX != 0 || d.viewOffsetY != 0 || len(v.messages) != 0 {
				t.Fatalf("reset did not restore viewport locally: scale=%g offset=(%g,%g) messages=%+v", d.viewScale, d.viewOffsetX, d.viewOffsetY, v.messages)
			}
			v.bounds("缩放")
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

			// 1. Tap "缩放" -> local fit zoom centered on cursor, toggle button switches to "还原", 0 action:"zoom".
			wantFit := d.fitScreenZoomLevel()
			v.click("缩放")
			if d.viewScale != wantFit || !d.viewFitMode || a.prefs.ScreenZoomCustom || !d.followCursor || d.zoom > 1.01 {
				t.Fatalf("expected fit (%g) local follow, got scale=%g fitMode=%v custom=%v follow=%v loupe=%g", wantFit, d.viewScale, d.viewFitMode, a.prefs.ScreenZoomCustom, d.followCursor, d.zoom)
			}
			v.bounds("还原")
			v.bounds("满屏")

			// 2. Tap "满屏" -> cycles to 1.6x custom, stays centered, 0 action:"zoom".
			v.click("满屏")
			if d.viewScale != 1.6 || d.viewFitMode || !a.prefs.ScreenZoomCustom || !d.followCursor {
				t.Fatalf("expected 1.6x custom follow, got scale=%g fitMode=%v custom=%v follow=%v", d.viewScale, d.viewFitMode, a.prefs.ScreenZoomCustom, d.followCursor)
			}
			v.bounds("还原")
			v.bounds("1.6×")

			// 3. Tap "1.6×" -> 2.2x -> 3x.
			v.click("1.6×")
			v.click("2.2×")
			if d.viewScale != 3 || !d.followCursor {
				t.Fatalf("expected 3x local follow, got scale=%g follow=%v", d.viewScale, d.followCursor)
			}
			v.bounds("还原")
			v.bounds("3×")

			// 4. Tap "还原" -> back to 1x, offset zeroed, toggle returns to "缩放", remembers custom 3x.
			v.click("还原")
			if d.viewScale != 1 || d.viewOffsetX != 0 || d.viewOffsetY != 0 || d.followCursor || !a.prefs.ScreenZoomCustom {
				t.Fatalf("expected reset to 1x remembering custom 3x, got scale=%g offset=(%g,%g) follow=%v custom=%v", d.viewScale, d.viewOffsetX, d.viewOffsetY, d.followCursor, a.prefs.ScreenZoomCustom)
			}
			if _, ok := v.Find("还原"); ok {
				t.Fatal("toggle button should revert to 缩放 at 1x")
			}
			v.bounds("缩放")
			v.bounds("3×")

			// 5. Tap "3×" while at 1x -> activates 4x centered.
			v.click("3×")
			if d.viewScale != 4 || !d.followCursor {
				t.Fatalf("expected 4x local follow, got scale=%g follow=%v", d.viewScale, d.followCursor)
			}
			// 6. Tap "4×" -> wraps back to fit mode!
			v.click("4×")
			if d.viewScale != wantFit || !d.viewFitMode || a.prefs.ScreenZoomCustom || !d.followCursor {
				t.Fatalf("expected wrap back to fit (%g), got scale=%g fitMode=%v custom=%v follow=%v", wantFit, d.viewScale, d.viewFitMode, a.prefs.ScreenZoomCustom, d.followCursor)
			}
			v.bounds("还原")
			v.bounds("满屏")
			// 7. Tap "还原" button -> resets locally to 1x while keeping fit mode selected.
			v.click("还原")
			if d.viewScale != 1 || d.viewOffsetX != 0 || d.viewOffsetY != 0 || d.followCursor || a.prefs.ScreenZoomCustom {
				t.Fatalf("expected reset to 1x keeping fit mode, got scale=%g offset=(%g,%g) follow=%v custom=%v", d.viewScale, d.viewOffsetX, d.viewOffsetY, d.followCursor, a.prefs.ScreenZoomCustom)
			}
			v.bounds("缩放")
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
		tapLabel string
		want     float64
	}{
		{"", 2},
		{"还原", 1},
		{"缩放", a.desktop.fitScreenZoomLevel()},
	} {
		if step.tapLabel != "" {
			v.click(step.tapLabel)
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

func TestFitScreenZoomLevelBounds(t *testing.T) {
	cases := []struct {
		name           string
		stageW, stageH float32
		frameW, frameH int
		want           float64
	}{
		{"portrait phone 16:9 zero-bar fill", 390, 620, 1920, 1080, 2.83},
		{"portrait phone 1600x900 rounds up", 360, 640, 1600, 900, 3.17},
		{"near 16:9 landscape falls back", 1280, 720, 1920, 1080, 2.2},
		{"ipad 16:10 fill <= 1.15 falls back", 1133, 744, 2560, 1600, 2.2},
		{"exact 1.15 threshold falls back", 1150, 1150, 1150, 1000, 2.2},
		{"just above 1.15 uses fit rounded up", 1200, 1000, 1200, 833, 1.21},
		{"ultra tall phone fills beyond 4x", 300, 1000, 1920, 1080, 5.93},
		{"super ultrawide 32:9 fills beyond 4x", 390, 620, 5120, 1440, 5.66},
		{"extreme aspect clamped to fit max", 100, 1000, 1920, 1080, viewportMaxFitScale},
		{"missing stage size falls back", 0, 0, 1920, 1080, 2.2},
		{"missing frame size falls back", 390, 620, 0, 0, 2.2},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			v := desktopView{
				state:     screenState{Width: tc.frameW, Height: tc.frameH},
				viewportW: tc.stageW,
				viewportH: tc.stageH,
			}
			got := v.fitScreenZoomLevel()
			if math.Abs(got-tc.want) > 0.005 {
				t.Fatalf("fitScreenZoomLevel(%gx%g, %dx%d) = %g, want %g", tc.stageW, tc.stageH, tc.frameW, tc.frameH, got, tc.want)
			}
		})
	}
}

func TestFitZoomPinchShowsMeasuredRatioThenCyclesCustom(t *testing.T) {
	v := render(t, nil)
	v.Resize(390, 844)
	v.Frame()
	v.message(availableScreen)
	v.message(`{"type":"screen-state","available":true,"permission":true,"active":true,"cursorSep":true,"width":1920,"height":1080,"fps":60,"zoom":1,"follow":false}`)
	v.Frame()
	a := v.remote
	d := &a.desktop
	stage := v.bounds("桌面画面")
	cx, cy := float64(stage.Center().X), float64(stage.Center().Y)

	// Start in fit mode on portrait phone.
	v.click("缩放")
	if !d.viewFitMode || a.prefs.ScreenZoomCustom {
		t.Fatalf("expected fit mode active, got fitMode=%v custom=%v", d.viewFitMode, a.prefs.ScreenZoomCustom)
	}
	v.bounds("满屏")

	// Two-finger pinch to 1.9x (clearly away from fit ratio) displays measured "1.9×".
	now := a.now()
	targetScale := 1.9
	a.handleTwoFingerGesture(now, "begin", cx, cy, 100, 0, 0, false)
	a.handleTwoFingerGesture(now.Add(16*time.Millisecond), "move", cx, cy, 100*(targetScale/d.viewScale), 0, 0, false)
	a.handleTwoFingerGesture(now.Add(32*time.Millisecond), "end", 0, 0, 0, 0, 0, false)
	v.Frame()
	if d.viewFitMode {
		t.Fatalf("expected free pinch to leave fit mode (scale=%g fit=%g)", d.viewScale, d.fitScreenZoomLevel())
	}
	v.bounds("还原")
	v.bounds("1.9×")

	// Tapping the measured ratio button continues into the next custom preset (2.2x).
	v.click("1.9×")
	if !a.prefs.ScreenZoomCustom || d.viewScale != 2.2 || a.prefs.ScreenZoomLevel != 2.2 {
		t.Fatalf("expected click on pinched 1.9x to enter custom 2.2x, got custom=%v scale=%g level=%g", a.prefs.ScreenZoomCustom, d.viewScale, a.prefs.ScreenZoomLevel)
	}
	v.bounds("还原")
	v.bounds("2.2×")

	// Toggling off in fit mode keeps fit mode; toggling off in custom mode keeps custom mode.
	v.click("还原")
	if !a.prefs.ScreenZoomCustom || a.prefs.ScreenZoomLevel != 2.2 || d.viewScale != 1 {
		t.Fatalf("expected toggle off to keep custom 2.2x, got custom=%v level=%g scale=%g", a.prefs.ScreenZoomCustom, a.prefs.ScreenZoomLevel, d.viewScale)
	}
	v.click("2.2×")
	v.click("3×")
	v.click("4×")
	if a.prefs.ScreenZoomCustom || !d.viewFitMode {
		t.Fatalf("expected wrap back to fit mode, got custom=%v fitMode=%v", a.prefs.ScreenZoomCustom, d.viewFitMode)
	}
	v.click("还原")
	if a.prefs.ScreenZoomCustom || d.viewScale != 1 {
		t.Fatalf("expected toggle off from fit mode to keep fit mode, got custom=%v scale=%g", a.prefs.ScreenZoomCustom, d.viewScale)
	}
}

func TestFitZoomAdaptsOnRotationAndDisplayChange(t *testing.T) {
	v := render(t, nil)
	v.Resize(390, 844)
	v.Frame()
	v.message(availableScreen)
	v.message(`{"type":"screen-state","available":true,"permission":true,"active":true,"cursorSep":true,"width":1920,"height":1080,"fps":60,"zoom":1,"follow":false,"displays":[{"id":1,"name":"屏1","active":true,"enabled":true,"width":1920,"height":1080},{"id":2,"name":"屏2","active":false,"enabled":true,"width":1200,"height":1600}]}`)
	v.message(`{"type":"screen-cursor","displayId":1,"x":0.8,"y":0.2,"visible":true}`)
	v.Frame()
	a := v.remote
	d := &a.desktop

	// Enter fit zoom in portrait.
	v.click("缩放")
	v.Frame()
	portraitFit := d.viewScale
	if !d.viewFitMode || portraitFit <= 1.15 {
		t.Fatalf("expected portrait fit zoom > 1.15, got scale=%g fitMode=%v", portraitFit, d.viewFitMode)
	}
	v.bounds("满屏")

	// Rotate to landscape (near-16:9 stage -> fallback 2.2x) while cursor stays in comfort box.
	v.Resize(844, 390)
	v.Frame()
	v.Frame()
	landscapeFit := d.fitScreenZoomLevel()
	if math.Abs(d.viewScale-landscapeFit) > 0.01 || !d.viewFitMode {
		t.Fatalf("expected rotation to recompute fit zoom %g, got scale=%g fitMode=%v", landscapeFit, d.viewScale, d.viewFitMode)
	}
	stage := v.bounds("桌面画面")
	px, py := cursorScreenPoint(d.viewportFrameRect(stage), d.cursor.PredX, d.cursor.PredY, nil)
	if px < stage.X-0.5 || px > stage.X+stage.W+0.5 || py < stage.Y-0.5 || py > stage.Y+stage.H+0.5 {
		t.Fatalf("cursor fell outside visible stage after rotation: cursor=(%g,%g) stage=%+v", px, py, stage)
	}

	// Rotate back to portrait and verify fit scale updates back cleanly.
	v.Resize(390, 844)
	v.Frame()
	v.Frame()
	if math.Abs(d.viewScale-portraitFit) > 0.01 || !d.viewFitMode {
		t.Fatalf("expected rotating back to restore portrait fit zoom %g, got scale=%g fitMode=%v", portraitFit, d.viewScale, d.viewFitMode)
	}

	// Switch display while in fit mode: selectDisplay must NOT reset fit zoom;
	// updateScreen with new display resolution recomputes fitScreenZoomLevel().
	a.selectDisplay(2)
	if !d.viewFitMode || d.viewScale <= viewportPanThreshold {
		t.Fatalf("selectDisplay(2) should keep fit mode active pending new resolution, got scale=%g fitMode=%v", d.viewScale, d.viewFitMode)
	}
	v.message(`{"type":"screen-state","available":true,"permission":true,"active":true,"cursorSep":true,"width":1200,"height":1600,"fps":60,"zoom":1,"follow":false,"displays":[{"id":1,"name":"屏1","active":false,"enabled":true,"width":1920,"height":1080},{"id":2,"name":"屏2","active":true,"enabled":true,"width":1200,"height":1600}]}`)
	v.Frame()
	wantDisplay2Fit := d.fitScreenZoomLevel()
	if math.Abs(d.viewScale-wantDisplay2Fit) > 0.01 || !d.viewFitMode {
		t.Fatalf("expected display switch to recompute fit zoom %g, got scale=%g fitMode=%v", wantDisplay2Fit, d.viewScale, d.viewFitMode)
	}
	// Verify display 2 has a different fit ratio than display 1 (1200x1600 portrait vs 1920x1080 landscape).
	if math.Abs(wantDisplay2Fit-portraitFit) < 0.05 {
		t.Fatalf("expected display 2 fit (%g) to differ from display 1 fit (%g)", wantDisplay2Fit, portraitFit)
	}
}

func assertStageFullyCovered(t *testing.T, frame, stage ui.Rect, label string) {
	t.Helper()
	const eps = 0.01
	if frame.W < stage.W-eps || frame.H < stage.H-eps ||
		frame.X > stage.X+eps || frame.Y > stage.Y+eps ||
		frame.X+frame.W < stage.X+stage.W-eps || frame.Y+frame.H < stage.Y+stage.H-eps {
		t.Fatalf("%s exposed letterbox border: frame=%+v stage=%+v", label, frame, stage)
	}
}

func TestFitZoomZeroLetterboxCoverage(t *testing.T) {
	cases := []struct {
		name           string
		stage          ui.Rect
		frameW, frameH int
	}{
		{"portrait 360x560 + 1920x1080", ui.Rect{W: 360, H: 560}, 1920, 1080},
		{"portrait 390x620 + 3440x1440 ultrawide", ui.Rect{W: 390, H: 620}, 3440, 1440},
		{"portrait 390x620 + 2560x1080 ultrawide", ui.Rect{W: 390, H: 620}, 2560, 1080},
		{"portrait 390x620 + 5120x1440 super ultrawide", ui.Rect{W: 390, H: 620}, 5120, 1440},
		{"portrait 360x640 + 1600x900", ui.Rect{W: 360, H: 640}, 1600, 900},
		{"portrait 378x583 + 1920x1080", ui.Rect{W: 378, H: 583}, 1920, 1080},
		{"portrait 412x682 + 1920x1080", ui.Rect{W: 412, H: 682}, 1920, 1080},
		{"landscape 844x390 + 1920x1080", ui.Rect{W: 844, H: 390}, 1920, 1080},
		{"landscape 844x390 + 1080x1920 vertical monitor", ui.Rect{W: 844, H: 390}, 1080, 1920},
		{"portrait 390x620 + 1080x1920 vertical monitor", ui.Rect{W: 390, H: 620}, 1080, 1920},
		{"offset stage 6,44,378x600 + 1920x1080", ui.Rect{X: 6, Y: 44, W: 378, H: 600}, 1920, 1080},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := desktopView{
				state:         screenState{Width: tc.frameW, Height: tc.frameH},
				lastDrawStage: tc.stage,
			}
			fill := d.fitScreenZoomLevelForStage(tc.stage)
			d.setViewport(fill, 0, 0)
			assertStageFullyCovered(t, d.viewportFrameRect(tc.stage), tc.stage, "centered")
			for _, pt := range [][2]float64{{0, 0}, {1, 0}, {0, 1}, {1, 1}} {
				d.centerViewportOnCursor(tc.stage, pt[0], pt[1])
				assertStageFullyCovered(t, d.viewportFrameRect(tc.stage), tc.stage, "corner")
			}
		})
	}
}

func TestFitZoomTriggeredBeforeLayoutAndFirstFrame(t *testing.T) {
	v := render(t, nil)
	v.Resize(390, 844)
	v.Frame()
	v.message(availableScreen)
	a := v.remote
	d := &a.desktop

	// Simulate tapping fit zoom before surface layout or first frame dimensions exist.
	savedSurface := d.surface
	d.surface = nil
	d.lastDrawStage = ui.Rect{}
	d.state.Width, d.state.Height = 0, 0
	d.vpad.stageSize = ui.Size{Width: 844, Height: 390} // stale previous orientation
	a.enableFitZoom()
	if !d.viewFitMode || d.viewScale != fitZoomFallbackScale {
		t.Fatalf("expected temporary fallback %g with fit mode on, got scale=%g fitMode=%v", fitZoomFallbackScale, d.viewScale, d.viewFitMode)
	}
	if d.lastFitStage != (ui.Rect{}) || d.lastFitFrameW != 0 || d.lastFitFrameH != 0 {
		t.Fatalf("must not latch stale/fallback stage: lastFitStage=%+v frame=%dx%d", d.lastFitStage, d.lastFitFrameW, d.lastFitFrameH)
	}

	// Restore mounted surface and deliver a real super-ultrawide frame (5120x1440 -> >4x fill).
	d.surface = savedSurface
	d.bitmap = ui.NewBitmap(image.NewRGBA(image.Rect(0, 0, 5120, 1440)))
	d.state.Width, d.state.Height = 5120, 1440
	d.surface.Repaint()
	v.Frame()
	stage := v.bounds("桌面画面")
	want := d.fitScreenZoomLevelForStage(stage)
	if want <= viewportMaxScale {
		t.Fatalf("test fixture expected fill > %g, got %g (stage=%+v)", viewportMaxScale, want, stage)
	}
	if !d.viewFitMode || math.Abs(d.viewScale-want) > 0.005 {
		t.Fatalf("expected Draw sync to update fit zoom to %g, got scale=%g fitMode=%v", want, d.viewScale, d.viewFitMode)
	}
	assertStageFullyCovered(t, d.viewportFrameRect(stage), stage, "after first 32:9 frame")

	// Small pinch while >4x in fit mode must not snap back down to 4.0x.
	cx, cy := float64(stage.Center().X), float64(stage.Center().Y)
	now := a.now()
	a.handleTwoFingerGesture(now, "begin", cx, cy, 100, 0, 0, false)
	a.handleTwoFingerGesture(now.Add(16*time.Millisecond), "move", cx, cy, 99, 0, 0, false)
	a.handleTwoFingerGesture(now.Add(32*time.Millisecond), "end", 0, 0, 0, 0, 0, false)
	if d.viewScale <= viewportMaxScale+0.5 {
		t.Fatalf("small pinch near >4x fit snapped down to %g", d.viewScale)
	}
}

func TestExportFitZoomFillScreenshots(t *testing.T) {
	dir := os.Getenv("FIT_FILL_SCREENSHOTS")
	if dir == "" {
		t.Skip("set FIT_FILL_SCREENSHOTS to export fit-fill screenshots")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	makeChecker := func(w, h int) *ui.Bitmap {
		img := image.NewRGBA(image.Rect(0, 0, w, h))
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				c := color.RGBA{R: 30, G: 110, B: 220, A: 255}
				if (x/120+y/120)%2 == 0 {
					c = color.RGBA{R: 235, G: 242, B: 255, A: 255}
				}
				// Bright magenta border around the source frame edges.
				if x < 24 || x >= w-24 || y < 24 || y >= h-24 {
					c = color.RGBA{R: 255, G: 0, B: 180, A: 255}
				}
				img.SetRGBA(x, y, c)
			}
		}
		return ui.NewBitmap(img)
	}
	for _, tc := range []struct {
		name           string
		winW, winH     float32
		frameW, frameH int
		file           string
	}{
		{"portrait-16x9", 390, 844, 1920, 1080, "01-portrait-16x9-fit.png"},
		{"portrait-21x9", 390, 844, 3440, 1440, "02-portrait-21x9-fit.png"},
		{"portrait-32x9", 390, 844, 5120, 1440, "03-portrait-32x9-fit.png"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := render(t, nil)
			v.Resize(tc.winW, tc.winH)
			v.Frame()
			v.message(availableScreen)
			v.remote.desktop.bitmap = makeChecker(tc.frameW, tc.frameH)
			v.message(`{"type":"screen-state","available":true,"permission":true,"active":true,"cursorSep":true,"width":` +
				itoa(tc.frameW) + `,"height":` + itoa(tc.frameH) + `,"fps":60,"zoom":1,"follow":false}`)
			v.Frame()
			v.click("缩放")
			v.Frame()
			stage := v.bounds("桌面画面")
			frame := v.remote.desktop.viewportFrameRect(stage)
			assertStageFullyCovered(t, frame, stage, tc.name)
			shot := v.Image()
			f, err := os.Create(filepath.Join(dir, tc.file))
			if err != nil {
				t.Fatal(err)
			}
			if err := png.Encode(f, shot); err != nil {
				f.Close()
				t.Fatal(err)
			}
			f.Close()
			// Verify no #050810 black bar pixels on all 4 inner edges of the stage (avoiding rounded corners).
			isBg := func(x, y int) bool {
				r, g, b, _ := shot.At(x, y).RGBA()
				return r>>8 == 5 && g>>8 == 8 && b>>8 == 16
			}
			x0, x1 := int(math.Ceil(float64(stage.X)))+16, int(math.Floor(float64(stage.X+stage.W)))-16
			y0, y1 := int(math.Ceil(float64(stage.Y)))+16, int(math.Floor(float64(stage.Y+stage.H)))-16
			topY := int(math.Ceil(float64(stage.Y))) + 2
			botY := int(math.Floor(float64(stage.Y+stage.H))) - 2
			leftX := int(math.Ceil(float64(stage.X))) + 2
			rightX := int(math.Floor(float64(stage.X+stage.W))) - 2
			for x := x0; x <= x1; x++ {
				if isBg(x, topY) {
					t.Fatalf("%s top edge has black bar pixel at (%d,%d) stage=%+v frame=%+v", tc.name, x, topY, stage, frame)
				}
				if isBg(x, botY) {
					t.Fatalf("%s bottom edge has black bar pixel at (%d,%d) stage=%+v frame=%+v", tc.name, x, botY, stage, frame)
				}
			}
			for y := y0; y <= y1; y++ {
				if isBg(leftX, y) {
					t.Fatalf("%s left edge has black bar pixel at (%d,%d) stage=%+v frame=%+v", tc.name, leftX, y, stage, frame)
				}
				if isBg(rightX, y) {
					t.Fatalf("%s right edge has black bar pixel at (%d,%d) stage=%+v frame=%+v", tc.name, rightX, y, stage, frame)
				}
			}
			t.Logf("%s: scale=%.2f stage=%+v frame=%+v -> 0px black bars verified", tc.name, v.remote.desktop.viewScale, stage, frame)
		})
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [12]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}

func TestKeyboardTogglePreservesCustomAndFitZoom(t *testing.T) {
	t.Run("custom zoom stays exact and keeps cursor visible", func(t *testing.T) {
		v, _ := renderWithBuiltinKeyboard(t, nil)
		v.Resize(390, 844)
		v.Frame()
		v.message(availableScreen)
		v.message(`{"type":"screen-state","available":true,"permission":true,"active":true,"cursorSep":true,"width":1920,"height":1080,"fps":60,"zoom":1,"follow":false}`)
		v.message(`{"type":"screen-cursor","displayId":1,"x":0.5,"y":0.92,"visible":true}`)
		v.Frame()
		a := v.remote
		d := &a.desktop

		a.prefs.ScreenZoomCustom = true
		a.prefs.ScreenZoomLevel = 2.3
		a.setLocalZoomCentered(2.3)
		v.Frame()
		fullStage := v.bounds("桌面画面")
		if d.viewScale != 2.3 || d.viewFitMode || !d.followCursor {
			t.Fatalf("setup expected custom 2.3x follow, got scale=%g fit=%v follow=%v", d.viewScale, d.viewFitMode, d.followCursor)
		}

		// Open built-in keyboard -> stage shrinks; scale must remain 2.3x and cursor must stay inside stage.
		a.setComposerMode("keyboard", true)
		a.builtinKbdHeight.Set(260)
		v.Frame()
		v.Frame()
		kbdStage := v.bounds("桌面画面")
		if kbdStage.H >= fullStage.H-80 {
			t.Fatalf("expected keyboard to shrink stage height: full=%+v kbd=%+v", fullStage, kbdStage)
		}
		if d.viewScale != 2.3 || d.viewFitMode || !d.followCursor {
			t.Fatalf("opening keyboard mutated custom zoom: scale=%g fit=%v follow=%v", d.viewScale, d.viewFitMode, d.followCursor)
		}
		px, py := cursorScreenPoint(d.viewportFrameRect(kbdStage), d.cursor.PredX, d.cursor.PredY, nil)
		if px < kbdStage.X-0.5 || px > kbdStage.X+kbdStage.W+0.5 || py < kbdStage.Y-0.5 || py > kbdStage.Y+kbdStage.H+0.5 {
			t.Fatalf("cursor fell outside visible stage with keyboard open: cursor=(%g,%g) stage=%+v", px, py, kbdStage)
		}

		// Dismiss keyboard -> stage grows back; scale stays strictly 2.3x with covered axis clamped cleanly.
		a.dismissKeyboard()
		v.Frame()
		v.Frame()
		if d.viewScale != 2.3 || d.viewFitMode || !d.followCursor {
			t.Fatalf("dismissing keyboard mutated custom zoom: scale=%g fit=%v follow=%v", d.viewScale, d.viewFitMode, d.followCursor)
		}
		finalStage := v.bounds("桌面画面")
		finalFrame := d.viewportFrameRect(finalStage)
		if finalFrame.X > finalStage.X+0.01 || finalFrame.X+finalFrame.W < finalStage.X+finalStage.W-0.01 {
			t.Fatalf("after keyboard dismiss horizontal edge exposed: frame=%+v stage=%+v", finalFrame, finalStage)
		}
	})

	t.Run("fit zoom adapts to keyboard stage and restores full fill", func(t *testing.T) {
		v, _ := renderWithBuiltinKeyboard(t, nil)
		v.Resize(390, 844)
		v.Frame()
		v.message(availableScreen)
		v.message(`{"type":"screen-state","available":true,"permission":true,"active":true,"cursorSep":true,"width":1920,"height":1080,"fps":60,"zoom":1,"follow":false}`)
		v.message(`{"type":"screen-cursor","displayId":1,"x":0.8,"y":0.85,"visible":true}`)
		v.Frame()
		a := v.remote
		d := &a.desktop

		v.click("缩放")
		v.Frame()
		fullStage := v.bounds("桌面画面")
		fullFit := d.viewScale
		if !d.viewFitMode || math.Abs(fullFit-d.fitScreenZoomLevelForStage(fullStage)) > 0.01 {
			t.Fatalf("expected fit mode active at %g, got scale=%g fit=%v", d.fitScreenZoomLevelForStage(fullStage), fullFit, d.viewFitMode)
		}

		// Open keyboard -> stays in fit mode and recomputes fill for shorter stage.
		a.setComposerMode("keyboard", true)
		a.builtinKbdHeight.Set(260)
		v.Frame()
		v.Frame()
		kbdStage := v.bounds("桌面画面")
		wantKbdFit := d.fitScreenZoomLevelForStage(kbdStage)
		if !d.viewFitMode || math.Abs(d.viewScale-wantKbdFit) > 0.01 {
			t.Fatalf("expected fit zoom to adapt to keyboard stage %g, got scale=%g fit=%v", wantKbdFit, d.viewScale, d.viewFitMode)
		}
		assertStageFullyCovered(t, d.viewportFrameRect(kbdStage), kbdStage, "fit with keyboard open")

		// Dismiss keyboard -> automatically expands back to full portrait fill.
		a.dismissKeyboard()
		v.Frame()
		v.Frame()
		restoredStage := v.bounds("桌面画面")
		if !d.viewFitMode || math.Abs(d.viewScale-fullFit) > 0.01 {
			t.Fatalf("expected fit zoom to restore to %g after dismissing keyboard, got scale=%g fit=%v", fullFit, d.viewScale, d.viewFitMode)
		}
		assertStageFullyCovered(t, d.viewportFrameRect(restoredStage), restoredStage, "fit after keyboard dismiss")
	})
}

func TestBackgroundResumeRestoresFitAndCustomZoom(t *testing.T) {
	setup := func(t *testing.T) (*harness, *app, *desktopView) {
		t.Helper()
		v := render(t, nil)
		v.Resize(390, 844)
		v.Frame()
		v.message(availableScreen)
		v.message(`{"type":"screen-state","available":true,"permission":true,"active":true,"cursorSep":true,"width":1920,"height":1080,"fps":60,"zoom":1,"follow":false}`)
		v.message(`{"type":"screen-cursor","displayId":1,"x":0.82,"y":0.78,"visible":true}`)
		v.Frame()
		return v, v.remote, &v.remote.desktop
	}

	resume := func(a *app) {
		a.backgrounded = false
		a.resetAutoOpenOnForeground()
	}

	t.Run("fit mode resumes from background", func(t *testing.T) {
		v, a, d := setup(t)
		v.click("缩放")
		v.Frame()
		wantFit := d.viewScale
		if !d.viewFitMode || wantFit <= viewportPanThreshold {
			t.Fatalf("expected fit mode > 1, got scale=%g fit=%v", wantFit, d.viewFitMode)
		}

		// Background -> closes screen but keeps savedViewport.
		a.handleHide()
		if d.open || d.savedViewport == nil || !d.savedViewport.fitMode {
			t.Fatalf("expected closed screen with saved fit viewport, got open=%v saved=%+v", d.open, d.savedViewport)
		}

		// Return to foreground -> auto-reopens screen and restores fit zoom.
		resume(a)
		v.message(`{"type":"screen-state","available":true,"permission":true,"active":true,"cursorSep":true,"width":1920,"height":1080,"fps":60,"zoom":1,"follow":false}`)
		v.Frame()
		v.Frame()
		stage := v.bounds("桌面画面")
		if !d.open || !d.viewFitMode || math.Abs(d.viewScale-wantFit) > 0.01 {
			t.Fatalf("expected foreground resume to restore fit zoom %g, got open=%v scale=%g fit=%v", wantFit, d.open, d.viewScale, d.viewFitMode)
		}
		assertStageFullyCovered(t, d.viewportFrameRect(stage), stage, "fit after resume")
		px, py := cursorScreenPoint(d.viewportFrameRect(stage), 0.82, 0.78, nil)
		if px < stage.X-0.5 || px > stage.X+stage.W+0.5 || py < stage.Y-0.5 || py > stage.Y+stage.H+0.5 {
			t.Fatalf("cursor fell outside stage after fit resume: cursor=(%g,%g) stage=%+v", px, py, stage)
		}
	})

	t.Run("custom zoom with follow resumes from background", func(t *testing.T) {
		v, a, d := setup(t)
		a.prefs.ScreenZoomCustom = true
		a.prefs.ScreenZoomLevel = 2.3
		a.setLocalZoomCentered(2.3)
		v.Frame()

		a.handleHide()
		if d.open || d.savedViewport == nil || d.savedViewport.scale != 2.3 || !d.savedViewport.followCursor {
			t.Fatalf("expected saved custom 2.3x viewport, got open=%v saved=%+v", d.open, d.savedViewport)
		}

		resume(a)
		v.message(`{"type":"screen-state","available":true,"permission":true,"active":true,"cursorSep":true,"width":1920,"height":1080,"fps":60,"zoom":1,"follow":false}`)
		v.Frame()
		v.Frame()
		stage := v.bounds("桌面画面")
		if !d.open || d.viewFitMode || d.viewScale != 2.3 || !d.followCursor {
			t.Fatalf("expected foreground resume to restore custom 2.3x follow, got open=%v scale=%g fit=%v follow=%v", d.open, d.viewScale, d.viewFitMode, d.followCursor)
		}
		px, py := cursorScreenPoint(d.viewportFrameRect(stage), 0.82, 0.78, nil)
		if px < stage.X-0.5 || px > stage.X+stage.W+0.5 || py < stage.Y-0.5 || py > stage.Y+stage.H+0.5 {
			t.Fatalf("cursor fell outside stage after custom resume: cursor=(%g,%g) stage=%+v", px, py, stage)
		}
		v.bounds("还原")
		v.bounds("2.3×")
	})

	t.Run("custom zoom with manual pan preserves offsets", func(t *testing.T) {
		v, a, d := setup(t)
		a.setLocalZoomCentered(2.3)
		v.Frame()
		stage := v.bounds("桌面画面")
		d.panViewport(stage, 35, -18)
		wantX, wantY := d.viewOffsetX, d.viewOffsetY
		if d.followCursor {
			t.Fatal("expected pan to disable followCursor")
		}

		a.handleHide()
		resume(a)
		v.message(`{"type":"screen-state","available":true,"permission":true,"active":true,"cursorSep":true,"width":1920,"height":1080,"fps":60,"zoom":1,"follow":false}`)
		v.Frame()
		v.Frame()
		if d.viewScale != 2.3 || d.followCursor || d.viewOffsetX != wantX || d.viewOffsetY != wantY {
			t.Fatalf("expected manual pan preserved: got scale=%g follow=%v offset=(%g,%g) want (%g,%g)", d.viewScale, d.followCursor, d.viewOffsetX, d.viewOffsetY, wantX, wantY)
		}
	})

	t.Run("explicit reset and exit still reset to 1x", func(t *testing.T) {
		v, a, d := setup(t)
		a.setLocalZoomCentered(2.3)
		v.Frame()
		v.click("还原")
		a.handleHide()
		resume(a)
		v.message(`{"type":"screen-state","available":true,"permission":true,"active":true,"cursorSep":true,"width":1920,"height":1080,"fps":60,"zoom":1,"follow":false}`)
		v.Frame()
		if d.viewScale != 1 || d.viewFitMode {
			t.Fatalf("after explicit reset, resume should stay 1x: scale=%g fit=%v", d.viewScale, d.viewFitMode)
		}

		a.setLocalZoomCentered(2.3)
		a.exitScreenToHome(false)
		if d.savedViewport != nil {
			t.Fatalf("exitScreenToHome must clear savedViewport: %+v", d.savedViewport)
		}
		a.startScreen()
		if d.viewScale != 1 || d.viewFitMode {
			t.Fatalf("after exitScreenToHome, startScreen should start at 1x: scale=%g fit=%v", d.viewScale, d.viewFitMode)
		}
	})
}

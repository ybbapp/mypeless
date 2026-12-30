package mobileapp

import (
	"encoding/json"
	"math"
	"testing"
	"time"

	"github.com/egoist/mygo/native"
	"github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
)

func TestCursorEventUnmarshalAndStartCommand(t *testing.T) {
	var ev event
	raw := `{"type":"screen-cursor","displayId":2,"x":0.42,"y":0.68,"visible":true,"shape":"ibeam","lens":{"srcX":0.2,"srcY":0.3,"srcW":0.4,"srcH":0.4,"dstX":0.1,"dstY":0.15,"dstW":0.6,"dstH":0.6}}`
	if err := json.Unmarshal([]byte(raw), &ev); err != nil {
		t.Fatal(err)
	}
	if ev.Type != "screen-cursor" || ev.Cursor == nil || ev.Cursor.DisplayID != 2 || ev.Cursor.Shape != domain.ScreenCursorIBeam || ev.Cursor.Lens == nil {
		t.Fatalf("unexpected event: %+v", ev)
	}
	if math.Abs(ev.Cursor.X-0.42) > 1e-6 || math.Abs(ev.Cursor.Lens.DstW-0.6) > 1e-6 {
		t.Fatalf("unexpected cursor coords: %+v %+v", ev.Cursor, ev.Cursor.Lens)
	}

	yes := true
	ch, data := command{Type: "screen", Action: "start", Zoom: 1, CursorSep: &yes}.encode()
	if ch != "control" || string(data) != `{"zoom":1,"cursorSep":true,"type":"screen","action":"start"}` {
		t.Fatalf("unexpected encoded command: ch=%s data=%s", ch, data)
	}
}

func TestCursorProjectionNormalAndZoom(t *testing.T) {
	// 16:10 image (1600x1000) letterboxed vertically inside a 400x400 container.
	// Fitted rect should be X=0, Y=75, W=400, H=250.
	container := ui.Rect{X: 0, Y: 0, W: 400, H: 400}
	imgRect := containImageRect(container, 1600, 1000)
	if imgRect.X != 0 || imgRect.Y != 75 || imgRect.W != 400 || imgRect.H != 250 {
		t.Fatalf("unexpected containImageRect: %+v", imgRect)
	}

	// Normal 1x mode: center (0.5, 0.5) maps to (200, 200).
	sx, sy := cursorScreenPoint(imgRect, 0.5, 0.5, nil)
	if math.Abs(float64(sx-200)) > 0.1 || math.Abs(float64(sy-200)) > 0.1 {
		t.Fatalf("normal mode center got (%.2f, %.2f), want (200, 200)", sx, sy)
	}
	// Normal 1x mode: top-left (0, 0) maps to fitted image top-left (0, 75), NOT (0, 0).
	sx, sy = cursorScreenPoint(imgRect, 0, 0, nil)
	if math.Abs(float64(sx-0)) > 0.1 || math.Abs(float64(sy-75)) > 0.1 {
		t.Fatalf("normal mode origin got (%.2f, %.2f), want (0, 75)", sx, sy)
	}

	// Zoom/magnifier mode:
	// Lens crops [0.25, 0.75] x [0.2, 0.7] and renders into [0.2, 0.8] x [0.1, 0.9].
	lens := &domain.ScreenCursorLens{
		SrcX: 0.25, SrcY: 0.2, SrcW: 0.5, SrcH: 0.5,
		DstX: 0.2, DstY: 0.1, DstW: 0.6, DstH: 0.8,
	}
	// Cursor at source center (0.5, 0.45) -> frame (0.5, 0.5) -> screen (200, 200).
	sx, sy = cursorScreenPoint(imgRect, 0.5, 0.45, lens)
	if math.Abs(float64(sx-200)) > 0.1 || math.Abs(float64(sy-200)) > 0.1 {
		t.Fatalf("zoom mode center got (%.2f, %.2f), want (200, 200)", sx, sy)
	}
	// Cursor at source top-left (0.25, 0.2) -> frame (0.2, 0.1) -> screen (80, 75 + 25 = 100).
	sx, sy = cursorScreenPoint(imgRect, 0.25, 0.2, lens)
	if math.Abs(float64(sx-80)) > 0.1 || math.Abs(float64(sy-100)) > 0.1 {
		t.Fatalf("zoom mode top-left got (%.2f, %.2f), want (80, 100)", sx, sy)
	}
	// Cursor outside lens source rect clamps safely inside destination lens rect.
	fx, fy := projectCursorToFrame(0.95, 0.01, lens)
	if math.Abs(fx-0.8) > 1e-6 || math.Abs(fy-0.1) > 1e-6 {
		t.Fatalf("zoom mode clamp got (%.3f, %.3f), want (0.8, 0.1)", fx, fy)
	}
}

func TestCursorMultiDisplayAndLocalPrediction(t *testing.T) {
	t0 := time.Unix(1000, 0)
	var cur remoteCursorState

	// Initial authoritative cursor on display 1.
	cur.applyRemote(domain.ScreenCursorState{DisplayID: 1, X: 0.5, Y: 0.5, Visible: true, Shape: domain.ScreenCursorArrow}, t0)
	x, y, vis := cur.displayPos()
	if !vis || x != 0.5 || y != 0.5 {
		t.Fatalf("initial got (%.3f, %.3f, %v)", x, y, vis)
	}

	// Local trackpad delta predicts immediately on 1000x1000 display.
	cur.applyLocalDelta(50, -30, 1000, 1000, t0.Add(5*time.Millisecond))
	x, y, vis = cur.displayPos()
	if !vis || math.Abs(x-0.55) > 1e-6 || math.Abs(y-0.47) > 1e-6 {
		t.Fatalf("after local delta got (%.3f, %.3f), want (0.55, 0.47)", x, y)
	}

	// Authoritative Mac coordinate slightly behind blends smoothly instead of jumping harshly.
	cur.applyRemote(domain.ScreenCursorState{DisplayID: 1, X: 0.51, Y: 0.49, Visible: true, Shape: domain.ScreenCursorPointer}, t0.Add(12*time.Millisecond))
	x, y, _ = cur.displayPos()
	if !(x > 0.51 && x < 0.55) || !(y > 0.47 && y < 0.49) {
		t.Fatalf("expected smooth blend between predicted and remote, got (%.4f, %.4f)", x, y)
	}
	if cur.Shape != domain.ScreenCursorPointer {
		t.Fatalf("expected shape pointer, got %q", cur.Shape)
	}

	// Switching display snaps immediately (no cross-monitor interpolation).
	cur.applyRemote(domain.ScreenCursorState{DisplayID: 2, X: 0.1, Y: 0.9, Visible: true, Shape: domain.ScreenCursorArrow}, t0.Add(18*time.Millisecond))
	x, y, vis = cur.displayPos()
	if !vis || x != 0.1 || y != 0.9 || cur.DisplayID != 2 {
		t.Fatalf("display switch should snap immediately, got disp=%d (%.3f, %.3f)", cur.DisplayID, x, y)
	}
}

func TestZeroCopyTextureLocalCursorRendersAndAligns(t *testing.T) {
	now := time.Unix(2000, 0)
	a := newApp(nil, func(command) bool { return true })
	a.now = func() time.Time { return now }
	a.desktop.open = true
	a.desktop.state = screenState{
		Available:  true,
		Permission: true,
		Active:     true,
		CursorSep:  true,
		Width:      1600,
		Height:     1000,
	}
	a.desktop.cursor.applyRemote(domain.ScreenCursorState{
		DisplayID: 1,
		X:         0.5,
		Y:         0.5,
		Visible:   true,
		Shape:     domain.ScreenCursorPointer,
		Lens: &domain.ScreenCursorLens{
			SrcX: 0.25, SrcY: 0.25, SrcW: 0.5, SrcH: 0.5,
			DstX: 0.2, DstY: 0.1, DstW: 0.6, DstH: 0.8,
		},
	}, now)

	// Neither bitmap nor texture -> must not draw.
	if a.desktop.canDrawLocalCursor() {
		t.Fatal("expected canDrawLocalCursor=false when both bitmap and texture are nil")
	}

	// Zero-copy iOS mode: v.texture != nil && v.bitmap == nil -> MUST draw cursor!
	a.desktop.texture = native.NewTexture()
	a.desktop.zoom = 2.2
	a.desktop.bitmap = nil
	if !a.desktop.canDrawLocalCursor() {
		t.Fatal("expected canDrawLocalCursor=true when v.texture != nil && v.bitmap == nil")
	}

	drawn := false
	var box ui.Element
	tester := ui.NewTester(func() {
		box = ui.Box().Style().Draw(func(p *ui.Painter, r ui.Rect) {
			drawn = a.drawLocalCursor(p, ui.Rect{X: 0, Y: 0, W: 400, H: 400})
		})
	}, 400, 400)
	tester.Frame()
	if !drawn {
		t.Fatal("expected drawLocalCursor to render in zero-copy texture mode (v.texture != nil && v.bitmap == nil)")
	}

	// All distinct cursor shapes + click halo render cleanly in zero-copy mode.
	a.noteLocalCursorClick("left")
	if a.desktop.cursor.ClickAt.IsZero() || a.desktop.cursor.ClickButton != "left" {
		t.Fatalf("expected click halo state recorded, got %+v", a.desktop.cursor)
	}
	for _, shape := range []domain.ScreenCursorShape{
		domain.ScreenCursorArrow,
		domain.ScreenCursorPointer,
		domain.ScreenCursorIBeam,
		domain.ScreenCursorCrosshair,
		domain.ScreenCursorOpenHand,
		domain.ScreenCursorClosedHand,
	} {
		a.desktop.cursor.Shape = shape
		a.desktop.cursor.recordClick("right", now)
		drawn = false
		box.Repaint()
		tester.Frame()
		if !drawn {
			t.Fatalf("expected shape %q to render in zero-copy mode", shape)
		}
	}

	// Zooming back to 1x immediately clears stale Lens to prevent cursor jump during RTT.
	a.desktop.zoom = 2.2
	a.screenZoom("zoom", 1)
	if a.desktop.cursor.Lens != nil {
		t.Fatalf("expected screenZoom(1) to immediately clear cursor.Lens, got %+v", a.desktop.cursor.Lens)
	}
}

func TestCursorProjectionAsymmetricDynamicIslandLandscape(t *testing.T) {
	now := time.Unix(3000, 0)
	v := render(t, func(a *app) {
		a.now = func() time.Time { return now }
	})
	v.Resize(874, 402)
	v.SetInsets(0, 0, 21, 59) // Left-flip Dynamic Island
	v.Frame()
	v.message(availableScreen)
	v.message(`{"type":"screen-state","available":true,"permission":true,"active":true,"cursorSep":true,"width":1280,"height":800,"fps":60,"tier":3,"codec":"hevc","zoom":1,"follow":false}`)
	// Zero-copy iOS mode (v.texture != nil, v.bitmap == nil).
	v.remote.desktop.texture = &native.Texture{}
	v.remote.desktop.bitmap = nil
	v.Frame()

	lens := &domain.ScreenCursorLens{
		SrcX: 0.25, SrcY: 0.20, SrcW: 0.50, SrcH: 0.50,
		DstX: 0.20, DstY: 0.10, DstW: 0.60, DstH: 0.80,
	}

	verifyOrientation := func(name string, safeL, safeR float32) ui.Rect {
		t.Helper()
		v.SetInsets(0, safeR, 21, safeL)
		v.Frame()
		stage := v.bounds("桌面画面")
		imgRect := containImageRect(stage, 1280, 800)

		// 1. Center cursor (0.5, 0.5) in 1x mode must align with exact stage center.
		cx, cy := cursorScreenPoint(imgRect, 0.5, 0.5, nil)
		wantCX, wantCY := stage.X+stage.W/2, stage.Y+stage.H/2
		if math.Abs(float64(cx-wantCX)) > 0.1 || math.Abs(float64(cy-wantCY)) > 0.1 {
			t.Fatalf("%s: 1x center cursor=(%.2f, %.2f), want stage center=(%.2f, %.2f) stage=%+v", name, cx, cy, wantCX, wantCY, stage)
		}

		// 2. Origin (0,0) and far corner (1,1) map exactly to containImageRect bounds.
		ox, oy := cursorScreenPoint(imgRect, 0, 0, nil)
		fx, fy := cursorScreenPoint(imgRect, 1, 1, nil)
		if math.Abs(float64(ox-imgRect.X)) > 0.1 || math.Abs(float64(oy-imgRect.Y)) > 0.1 ||
			math.Abs(float64(fx-(imgRect.X+imgRect.W))) > 0.1 || math.Abs(float64(fy-(imgRect.Y+imgRect.H))) > 0.1 {
			t.Fatalf("%s: 1x corners=(%.2f,%.2f)-(%.2f,%.2f), want imgRect=%+v", name, ox, oy, fx, fy, imgRect)
		}

		// 3. Magnifier lens mode: source center (0.5, 0.45) maps to frame center (0.5, 0.5) -> stage center;
		// source top-left (0.25, 0.20) maps to dst top-left (0.20, 0.10) inside imgRect.
		lcx, lcy := cursorScreenPoint(imgRect, 0.5, 0.45, lens)
		if math.Abs(float64(lcx-wantCX)) > 0.1 || math.Abs(float64(lcy-wantCY)) > 0.1 {
			t.Fatalf("%s: lens center cursor=(%.2f, %.2f), want (%.2f, %.2f)", name, lcx, lcy, wantCX, wantCY)
		}
		lox, loy := cursorScreenPoint(imgRect, 0.25, 0.20, lens)
		wantLOX := imgRect.X + 0.20*imgRect.W
		wantLOY := imgRect.Y + 0.10*imgRect.H
		if math.Abs(float64(lox-wantLOX)) > 0.1 || math.Abs(float64(loy-wantLOY)) > 0.1 {
			t.Fatalf("%s: lens origin cursor=(%.2f, %.2f), want (%.2f, %.2f)", name, lox, loy, wantLOX, wantLOY)
		}

		// 4. Zero-copy local cursor actively draws in this orientation with lens active.
		v.remote.desktop.cursor.applyRemote(domain.ScreenCursorState{
			DisplayID: 1, X: 0.5, Y: 0.45, Visible: true, Shape: domain.ScreenCursorArrow, Lens: lens,
		}, now)
		if !v.remote.desktop.canDrawLocalCursor() {
			t.Fatalf("%s: expected canDrawLocalCursor=true in zero-copy texture mode", name)
		}
		return stage
	}

	leftStage := verifyOrientation("left-flip", 59, 0)
	rightStage := verifyOrientation("right-flip", 0, 59)

	// Stage must shift cleanly by 49pt (59 - 10) between left-flip and right-flip with identical width.
	if math.Abs(float64(leftStage.W-rightStage.W)) > 0.5 {
		t.Fatalf("expected identical stage width across flips: left=%+v right=%+v", leftStage, rightStage)
	}
	if shift := leftStage.X - rightStage.X; math.Abs(float64(shift-(59-fullscreenNonIslandEdgePad))) > 0.5 {
		t.Fatalf("expected stage X shift of %.1fpt between left/right flip, got %.1f (L=%+v R=%+v)", 59-fullscreenNonIslandEdgePad, shift, leftStage, rightStage)
	}
}

func TestLocalCursorFallbackAgainstStaleScreenState(t *testing.T) {
	now := time.Unix(4000, 0)
	a := newApp(nil, func(command) bool { return true })
	a.now = func() time.Time { return now }
	a.desktop.open = true
	a.desktop.texture = native.NewTexture()

	// Legacy host: cursorSep=false and no screen-cursor received -> must NOT draw.
	a.desktop.state = screenState{Available: true, Permission: true, Active: true, CursorSep: false, Width: 1280, Height: 720}
	if a.desktop.canDrawLocalCursor() {
		t.Fatal("expected legacy host without screen-cursor to disable local cursor")
	}

	// Host emitting screen-cursor (meaning SCStream hides system cursor):
	// even if a stale screen-state arrives with cursorSep=false after a tier switch,
	// local cursor MUST keep rendering so the user never hits a double-blind blackout.
	a.desktop.cursor.applyRemote(domain.ScreenCursorState{
		DisplayID: 1, X: 0.5, Y: 0.5, Visible: true, Shape: domain.ScreenCursorArrow,
	}, now)
	a.updateScreen(screenState{Available: true, Permission: true, Active: true, CursorSep: false, Width: 1280, Height: 720})
	if !a.desktop.canDrawLocalCursor() {
		t.Fatal("expected local cursor to stay enabled when host actively emits screen-cursor despite stale cursorSep=false")
	}
}

func TestCursorPredictionSuppressesBackwardRTTPullAndConvergesOnStop(t *testing.T) {
	t0 := time.Unix(5000, 0)
	var cur remoteCursorState
	cur.applyRemote(domain.ScreenCursorState{DisplayID: 1, X: 0.30, Y: 0.50, Visible: true, Shape: domain.ScreenCursorArrow}, t0)

	// Fast rightward drag advances prediction from 0.30 -> 0.42 (+0.12 > old cursorSnapDist 0.08).
	cur.applyLocalDelta(60, 0, 1000, 1000, t0.Add(8*time.Millisecond))
	cur.applyLocalDelta(60, 0, 1000, 1000, t0.Add(16*time.Millisecond))
	beforeX, _, _ := cur.displayPos()
	if math.Abs(beforeX-0.42) > 1e-6 {
		t.Fatalf("expected PredX=0.42, got %.4f", beforeX)
	}

	// RTT-delayed remote echo arrives 12ms later still at 0.31 (0.11 behind!).
	// Must NOT hard-snap backwards to 0.31 and must suppress backward pull-back (< 6% of gap).
	cur.applyRemote(domain.ScreenCursorState{DisplayID: 1, X: 0.31, Y: 0.50, Visible: true, Shape: domain.ScreenCursorArrow}, t0.Add(28*time.Millisecond))
	afterX, _, _ := cur.displayPos()
	pullBack := beforeX - afterX
	if pullBack > 0.01 {
		t.Fatalf("expected backward RTT pull-back suppressed (<0.01), got pullBack=%.4f (before=%.4f after=%.4f)", pullBack, beforeX, afterX)
	}

	// After stopping for > cursorPredSettleTime (e.g. 90ms after last pred), remote smoothly pulls closer.
	cur.applyRemote(domain.ScreenCursorState{DisplayID: 1, X: 0.40, Y: 0.50, Visible: true, Shape: domain.ScreenCursorArrow}, t0.Add(110*time.Millisecond))
	settledX, _, _ := cur.displayPos()
	if !(settledX > 0.40 && settledX < afterX) {
		t.Fatalf("expected smooth convergence after stop, got settledX=%.4f (afterX=%.4f)", settledX, afterX)
	}

	// Once cursorPredActiveTime (180ms) elapses, converges cleanly to authoritative remote coordinate.
	cur.applyRemote(domain.ScreenCursorState{DisplayID: 1, X: 0.40, Y: 0.50, Visible: true, Shape: domain.ScreenCursorArrow}, t0.Add(220*time.Millisecond))
	finalX, _, _ := cur.displayPos()
	if math.Abs(finalX-0.40) > 1e-6 {
		t.Fatalf("expected exact convergence after pred window, got %.4f", finalX)
	}
}

func TestActiveDisplayLogicalSizeAvoidsRetinaEncodedPixelDrift(t *testing.T) {
	a := newApp(nil, func(command) bool { return true })
	a.pad.screen = point{0, 0}

	// Explicit LogicalWidth/LogicalHeight takes precedence over pixel dimensions (4K HiDPI 1920x1080).
	a.desktop.state = screenState{
		Width:  3840,
		Height: 2160,
		Displays: []domain.ScreenDisplay{
			{ID: 1, Name: "4K HiDPI", Active: true, Enabled: true, Width: 3840, Height: 2160, LogicalWidth: 1920, LogicalHeight: 1080},
		},
	}
	w, h := a.activeDisplayLogicalSize()
	if w != 1920 || h != 1080 {
		t.Fatalf("expected explicit logical size 1920x1080, got %.0fx%.0f", w, h)
	}

	// Native logical 2560x1440 must NOT be mis-halved when LogicalWidth/LogicalHeight is reported.
	a.desktop.state.Displays = []domain.ScreenDisplay{
		{ID: 1, Name: "2K External", Active: true, Enabled: true, Width: 2560, Height: 1440, LogicalWidth: 2560, LogicalHeight: 1440},
	}
	w, h = a.activeDisplayLogicalSize()
	if w != 2560 || h != 1440 {
		t.Fatalf("expected explicit logical size 2560x1440, got %.0fx%.0f", w, h)
	}

	// Legacy Mac without LogicalWidth/LogicalHeight falls back to Width/Height (with >2200 halving).
	a.desktop.state.Displays = []domain.ScreenDisplay{
		{ID: 1, Name: "Built-in", Active: true, Enabled: true, Width: 1512, Height: 982},
	}
	w, h = a.activeDisplayLogicalSize()
	if w != 1512 || h != 982 {
		t.Fatalf("expected active display fallback size 1512x982, got %.0fx%.0f", w, h)
	}
	a.desktop.state.Displays = []domain.ScreenDisplay{
		{ID: 1, Name: "Legacy Retina", Active: true, Enabled: true, Width: 2880, Height: 1800},
	}
	w, h = a.activeDisplayLogicalSize()
	if w != 1440 || h != 900 {
		t.Fatalf("expected legacy Retina display halved to 1440x900, got %.0fx%.0f", w, h)
	}

	// When Displays is empty and pad.screen is unset, Retina encoded >2200 is halved rather than mixing 2x pixels.
	a.desktop.state.Width, a.desktop.state.Height = 2880, 1800
	a.desktop.state.Displays = nil
	w, h = a.activeDisplayLogicalSize()
	if w != 1440 || h != 900 {
		t.Fatalf("expected Retina encoded fallback halved to 1440x900, got %.0fx%.0f", w, h)
	}
}

func TestPredictCursorDeltaComfortBoxZeroLag(t *testing.T) {
	now := time.Unix(4000, 0)
	a := newApp(nil, func(command) bool { return true })
	a.now = func() time.Time { return now }
	a.desktop.open = true
	a.desktop.viewportW, a.desktop.viewportH = 800, 800
	a.desktop.state = screenState{
		Available:  true,
		Permission: true,
		Active:     true,
		CursorSep:  true,
		Width:      1600,
		Height:     800,
		Displays:   []domain.ScreenDisplay{{ID: 1, Active: true, Width: 1600, Height: 800}},
	}
	a.desktop.cursor.applyRemote(domain.ScreenCursorState{DisplayID: 1, X: 0.5, Y: 0.5, Visible: true}, now)
	a.desktop.setViewport(3, 0, 0)
	a.desktop.followCursor = false
	stage := a.vpadStageRect()

	// Small move stays inside comfort box [200, 600]: resumes follow with 0 viewport shake.
	a.predictCursorDelta(-80, 0)
	if !a.desktop.followCursor {
		t.Fatal("expected predictCursorDelta to enable followCursor when zoomed")
	}
	if math.Abs(a.desktop.cursor.PredX-0.45) > 1e-6 {
		t.Fatalf("expected PredX=0.45, got %g", a.desktop.cursor.PredX)
	}
	if a.desktop.viewOffsetX != 0 || a.desktop.viewOffsetY != 0 {
		t.Fatalf("expected 0 viewport shift inside comfort box, got (%g,%g)", a.desktop.viewOffsetX, a.desktop.viewOffsetY)
	}

	// Pushing past the 25% left comfort-box boundary shifts minimally to keep cursor at x=200.
	a.predictCursorDelta(-80, 0)
	if math.Abs(a.desktop.cursor.PredX-0.4) > 1e-6 {
		t.Fatalf("expected PredX=0.4, got %g", a.desktop.cursor.PredX)
	}
	cx, _ := cursorScreenPoint(a.desktop.viewportFrameRect(stage), a.desktop.cursor.PredX, a.desktop.cursor.PredY, nil)
	if math.Abs(float64(cx-200)) > 0.01 {
		t.Fatalf("expected cursor pushed at comfort-box edge x=200 with zero lag, got %.2f", cx)
	}

	// Large jump outside visible stage recenters cursor (clamped to left edge so no black border).
	a.predictCursorDelta(-400, 0)
	wantX, wantY := a.desktop.centeredViewOffset(stage, a.desktop.viewScale, a.desktop.cursor.PredX, a.desktop.cursor.PredY)
	if math.Abs(float64(a.desktop.viewOffsetX-wantX)) > 0.01 || math.Abs(float64(a.desktop.viewOffsetY-wantY)) > 0.01 {
		t.Fatalf("expected out-of-stage cursor jump to recenter to (%g,%g), got (%g,%g)", wantX, wantY, a.desktop.viewOffsetX, a.desktop.viewOffsetY)
	}
	frame := a.desktop.viewportFrameRect(stage)
	if frame.X > stage.X+0.01 {
		t.Fatalf("expected no left black border after recenter: frame=%+v stage=%+v", frame, stage)
	}
}

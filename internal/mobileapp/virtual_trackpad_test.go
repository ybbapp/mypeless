package mobileapp

import (
	"encoding/json"
	"math"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
)

func TestResolveVirtualTrackpadRectAdaptiveAndClamping(t *testing.T) {
	// 1. iPad Pro 11" landscape stage (SideRail subtracted -> ~1072x800).
	ipadStage := ui.Rect{X: 0, Y: 0, W: 1072, H: 800}
	center := resolveVirtualTrackpadRect(ipadStage, ui.Point{X: 536, Y: 400}, true)
	if center.W < 320 || center.W > 400 {
		t.Fatalf("iPad width = %.2f, want in [320, 400]", center.W)
	}
	if center.H < 195 || center.H > 245 {
		t.Fatalf("iPad height = %.2f, want in [195, 245]", center.H)
	}
	if math.Abs(float64((center.X+center.W/2)-536)) > 0.5 || math.Abs(float64((center.Y+center.H/2)-400)) > 0.5 {
		t.Fatalf("expected centered rect around (536,400), got %+v", center)
	}

	// Edge anchors clamp strictly to 16pt safe margin on iPad.
	topLeft := resolveVirtualTrackpadRect(ipadStage, ui.Point{X: 0, Y: 0}, true)
	if topLeft.X != 16 || topLeft.Y != 16 {
		t.Fatalf("iPad top-left clamp = (%.1f, %.1f), want (16, 16)", topLeft.X, topLeft.Y)
	}
	bottomRight := resolveVirtualTrackpadRect(ipadStage, ui.Point{X: 1072, Y: 800}, true)
	if math.Abs(float64(bottomRight.X+bottomRight.W-(1072-16))) > 0.5 || math.Abs(float64(bottomRight.Y+bottomRight.H-(800-16))) > 0.5 {
		t.Fatalf("iPad bottom-right clamp = %+v, want right=1056 bottom=784", bottomRight)
	}

	// 2. iPhone 17 Pro landscape with Dynamic Island safe inset (X=59, W=551, H=372).
	iphoneStage := ui.Rect{X: 59, Y: 0, W: 551, H: 372}
	phoneCenter := resolveVirtualTrackpadRect(iphoneStage, ui.Point{X: 334, Y: 186}, false)
	if phoneCenter.W < 190 || phoneCenter.W > 290 || phoneCenter.W > iphoneStage.W-24 {
		t.Fatalf("iPhone width = %.2f, want in [190, 290] and <= stage.W-24", phoneCenter.W)
	}
	if phoneCenter.H < 125 || phoneCenter.H > 185 || phoneCenter.H > iphoneStage.H-24 {
		t.Fatalf("iPhone height = %.2f, want in [125, 185] and <= stage.H-24", phoneCenter.H)
	}
	// Left-edge anchor must stay strictly right of Dynamic Island (stage.X + 10 = 69).
	phoneLeft := resolveVirtualTrackpadRect(iphoneStage, ui.Point{X: 59, Y: 5}, false)
	if phoneLeft.X < iphoneStage.X+10 || phoneLeft.Y < iphoneStage.Y+10 {
		t.Fatalf("iPhone Dynamic Island clamp violated: %+v", phoneLeft)
	}
	phoneRight := resolveVirtualTrackpadRect(iphoneStage, ui.Point{X: 610, Y: 372}, false)
	if phoneRight.X+phoneRight.W > iphoneStage.X+iphoneStage.W-10+0.1 || phoneRight.Y+phoneRight.H > iphoneStage.Y+iphoneStage.H-10+0.1 {
		t.Fatalf("iPhone bottom-right clamp violated: %+v", phoneRight)
	}

	// 3. Compact small stage protects W <= stage.W-24 and H <= stage.H-24.
	compact := resolveVirtualTrackpadRect(ui.Rect{W: 200, H: 140}, ui.Point{X: 100, Y: 70}, false)
	if compact.W <= 0 || compact.W > 176 || compact.H <= 0 || compact.H > 116 {
		t.Fatalf("compact stage rect = %+v, want W<=176 H<=116", compact)
	}

	// 4. Tiny stage (e.g. keyboard open) returns empty rect.
	if empty := resolveVirtualTrackpadRect(ui.Rect{W: 170, H: 200}, ui.Point{X: 85, Y: 100}, false); empty.W != 0 || empty.H != 0 {
		t.Fatalf("expected empty rect for narrow stage, got %+v", empty)
	}
	if empty := resolveVirtualTrackpadRect(ui.Rect{W: 400, H: 115}, ui.Point{X: 200, Y: 50}, true); empty.W != 0 || empty.H != 0 {
		t.Fatalf("expected empty rect for short stage, got %+v", empty)
	}
}

func TestVirtualTrackpadQuickTapNoFlashAndTriggers(t *testing.T) {
	stage := ui.Rect{W: 1000, H: 760}
	now := time.Date(2026, 12, 27, 18, 0, 0, 0, time.UTC)

	// Quick tap (<5pt & <90ms) must never flash visible.
	var v virtualTrackpadState
	v.onPointerPress(ui.Point{X: 500, Y: 380}, stage, true, false, now)
	if v.phase != vpadArmed || v.alpha != 0 {
		t.Fatalf("expected armed with alpha=0, got phase=%v alpha=%v", v.phase, v.alpha)
	}
	v.onPointerMove(ui.Point{X: 503, Y: 382}, stage, true, false, now.Add(40*time.Millisecond))
	repaint, more := v.step(now.Add(60*time.Millisecond), false, 1080, 1, stage, true, nil)
	if v.phase != vpadArmed || v.alpha != 0 || repaint || !more {
		t.Fatalf("quick tap should stay hidden armed: phase=%v alpha=%v repaint=%v more=%v", v.phase, v.alpha, repaint, more)
	}
	v.onPointerRelease(false, now.Add(75*time.Millisecond))
	if v.phase != vpadIdle || v.alpha != 0 {
		t.Fatalf("quick tap release must return to idle cleanly: phase=%v alpha=%v", v.phase, v.alpha)
	}
	repaint, more = v.step(now.Add(90*time.Millisecond), false, 1080, 1, stage, true, nil)
	if repaint || more {
		t.Fatalf("idle step should not request repaint or frame: repaint=%v more=%v", repaint, more)
	}

	// Trigger by displacement >= 5pt -> 120ms smooth ease-out fade-in.
	v.onPointerPress(ui.Point{X: 500, Y: 380}, stage, true, false, now)
	v.onPointerMove(ui.Point{X: 506, Y: 380}, stage, true, false, now.Add(16*time.Millisecond))
	if v.phase != vpadVisible {
		t.Fatalf("move >=5pt should enter visible, got phase=%v", v.phase)
	}
	repaint, more = v.step(now.Add(76*time.Millisecond), false, 1080, 1, stage, true, nil)
	if !repaint || !more || v.alpha <= 0.1 || v.alpha >= 1 {
		t.Fatalf("mid fade-in expected 0<alpha<1: alpha=%v repaint=%v more=%v", v.alpha, repaint, more)
	}
	repaint, more = v.step(now.Add(140*time.Millisecond), false, 1080, 1, stage, true, nil)
	if !repaint || more || v.alpha != 1 {
		t.Fatalf("completed fade-in expected alpha=1 and 0 idle frames: alpha=%v repaint=%v more=%v", v.alpha, repaint, more)
	}

	// Trigger by hold >= 90ms without moving.
	v.beginSession(now)
	v.onPointerPress(ui.Point{X: 400, Y: 300}, stage, true, false, now)
	_, _ = v.step(now.Add(80*time.Millisecond), false, 1080, 1, stage, true, nil)
	if v.phase != vpadArmed {
		t.Fatalf("80ms hold should still be armed, got %v", v.phase)
	}
	repaint, more = v.step(now.Add(95*time.Millisecond), false, 1080, 1, stage, true, nil)
	if v.phase != vpadVisible || !repaint || !more {
		t.Fatalf("95ms hold should trigger visible fade-in: phase=%v repaint=%v more=%v", v.phase, repaint, more)
	}
}

func TestVirtualTrackpadLingerRelayReanchorAndFadeOut(t *testing.T) {
	stage := ui.Rect{W: 1000, H: 760}
	now := time.Date(2026, 12, 27, 18, 0, 0, 0, time.UTC)

	var v virtualTrackpadState
	v.onPointerPress(ui.Point{X: 300, Y: 300}, stage, true, false, now)
	v.onPointerMove(ui.Point{X: 320, Y: 300}, stage, true, false, now.Add(16*time.Millisecond))
	_, _ = v.step(now.Add(150*time.Millisecond), false, 1080, 1, stage, true, nil)
	if v.alpha != 1 {
		t.Fatalf("expected alpha=1, got %v", v.alpha)
	}

	// Release enters 750ms linger at original anchor.
	tRel := now.Add(200 * time.Millisecond)
	v.onPointerRelease(false, tRel)
	if v.phase != vpadLinger {
		t.Fatalf("expected linger, got %v", v.phase)
	}
	repaint, more := v.step(tRel.Add(400*time.Millisecond), false, 1080, 1, stage, true, nil)
	if v.phase != vpadLinger || v.alpha != 1 || repaint || !more {
		t.Fatalf("during linger expected steady alpha=1: phase=%v alpha=%v repaint=%v more=%v", v.phase, v.alpha, repaint, more)
	}

	// Relay touch inside/near pad (<=40pt) during intro preserves anchor without jump.
	origAnchor := v.anchor
	tRelay := tRel.Add(500 * time.Millisecond)
	v.onPointerPress(ui.Point{X: origAnchor.X + 20, Y: origAnchor.Y - 10}, stage, true, false, tRelay)
	if v.phase != vpadVisible || v.anchor != origAnchor || v.reanchoring {
		t.Fatalf("nearby relay should preserve anchor: phase=%v anchor=%+v orig=%+v reanchoring=%v", v.phase, v.anchor, origAnchor, v.reanchoring)
	}

	// Distant touch during intro (>40pt outside pad) smoothly re-anchors.
	v.beginSession(now)
	v.onPointerPress(ui.Point{X: 300, Y: 300}, stage, true, false, now)
	v.onPointerMove(ui.Point{X: 320, Y: 300}, stage, true, false, now.Add(16*time.Millisecond))
	_, _ = v.step(now.Add(150*time.Millisecond), false, 1080, 1, stage, true, nil)
	tRel2 := now.Add(200 * time.Millisecond)
	v.onPointerRelease(false, tRel2)
	farTarget := ui.Point{X: 820, Y: 600}
	tFar := tRel2.Add(100 * time.Millisecond)
	v.onPointerPress(farTarget, stage, true, false, tFar)
	if !v.reanchoring || v.phase != vpadVisible {
		t.Fatalf("distant touch should smoothly re-anchor: phase=%v reanchoring=%v", v.phase, v.reanchoring)
	}
	_, _ = v.step(tFar.Add(60*time.Millisecond), false, 1080, 1, stage, true, nil)
	if v.anchor.X <= origAnchor.X || v.anchor.X >= farTarget.X {
		t.Fatalf("expected interpolated mid-anchor, got %+v", v.anchor)
	}
	_, _ = v.step(tFar.Add(130*time.Millisecond), false, 1080, 1, stage, true, nil)
	if v.reanchoring || v.anchor != farTarget {
		t.Fatalf("expected completed re-anchor to %+v, got %+v (reanchoring=%v)", farTarget, v.anchor, v.reanchoring)
	}

	// Release -> 750ms linger -> 260ms fade-out -> idle with 0 idle frames.
	tRel3 := tFar.Add(150 * time.Millisecond)
	v.onPointerRelease(false, tRel3)
	repaint, more = v.step(tRel3.Add(750*time.Millisecond), false, 1080, 1, stage, true, nil)
	if v.phase != vpadFading || !repaint || !more {
		t.Fatalf("at 750ms expected transition to fading: phase=%v repaint=%v more=%v", v.phase, repaint, more)
	}
	repaint, more = v.step(tRel3.Add(750*time.Millisecond+130*time.Millisecond), false, 1080, 1, stage, true, nil)
	if v.phase != vpadFading || v.alpha <= 0.1 || v.alpha >= 0.9 || !repaint || !more {
		t.Fatalf("mid fade-out expected ~0.5 alpha: phase=%v alpha=%v repaint=%v more=%v", v.phase, v.alpha, repaint, more)
	}
	repaint, more = v.step(tRel3.Add(750*time.Millisecond+265*time.Millisecond), false, 1080, 1, stage, true, nil)
	if v.phase != vpadIdle || v.alpha != 0 || !repaint || more {
		t.Fatalf("after 260ms fade-out expected idle & more=false: phase=%v alpha=%v repaint=%v more=%v", v.phase, v.alpha, repaint, more)
	}
	repaint, more = v.step(tRel3.Add(2*time.Second), false, 1080, 1, stage, true, nil)
	if repaint || more {
		t.Fatalf("post-fade idle must emit 0 idle frames: repaint=%v more=%v", repaint, more)
	}
}

func TestVirtualTrackpadEdgeGlideRules(t *testing.T) {
	padRect := ui.Rect{X: 300, Y: 200, W: 360, H: 220}

	// Interior safe area -> 0.
	vx, vy, edges := computeEdgeGlide(ui.Point{X: 480, Y: 310}, padRect)
	if vx != 0 || vy != 0 || edges != ([4]float32{}) {
		t.Fatalf("interior should not glide: vx=%v vy=%v edges=%v", vx, vy, edges)
	}
	// Exact inner boundary of 22pt band -> 0.
	vx, vy, edges = computeEdgeGlide(ui.Point{X: padRect.X + 22, Y: 310}, padRect)
	if vx != 0 || vy != 0 || edges != ([4]float32{}) {
		t.Fatalf("22pt boundary should have 0 glide: vx=%v vy=%v edges=%v", vx, vy, edges)
	}
	// Halfway into 22pt band (11pt from right edge) -> quadratic depth^2 = 0.25.
	vx, vy, edges = computeEdgeGlide(ui.Point{X: padRect.X + padRect.W - 11, Y: 310}, padRect)
	if math.Abs(vx-0.25) > 0.01 || vy != 0 || math.Abs(float64(edges[1]-0.25)) > 0.01 {
		t.Fatalf("half-band right glide = vx:%v vy:%v edges:%v, want 0.25", vx, vy, edges)
	}
	// Outside top-left corner -> full (-1, -1) with left & top edges at 1.0.
	vx, vy, edges = computeEdgeGlide(ui.Point{X: padRect.X - 10, Y: padRect.Y - 10}, padRect)
	if vx != -1 || vy != -1 || edges[0] != 1 || edges[2] != 1 || edges[1] != 0 || edges[3] != 0 {
		t.Fatalf("top-left outside glide = vx:%v vy:%v edges:%v, want (-1,-1) [1,0,1,0]", vx, vy, edges)
	}

	// Ordinary pointer move (dragging=false) MUST NOT trigger Edge-Glide.
	stage := ui.Rect{W: 1000, H: 760}
	now := time.Date(2026, 12, 27, 18, 0, 0, 0, time.UTC)
	var v virtualTrackpadState
	v.onPointerPress(ui.Point{X: 500, Y: 380}, stage, true, false, now)
	v.onPointerMove(ui.Point{X: 700, Y: 380}, stage, true, false, now.Add(20*time.Millisecond))
	_, _ = v.step(now.Add(160*time.Millisecond), false, 1080, 1, stage, true, nil)

	var deltas []point
	emit := func(dx, dy float64) { deltas = append(deltas, point{dx, dy}) }
	_, _ = v.step(now.Add(180*time.Millisecond), false, 1080, 1, stage, true, emit)
	if len(deltas) != 0 || v.edgeGlide != ([4]float32{}) {
		t.Fatalf("ordinary pointer move must not trigger Edge-Glide: deltas=%v edges=%v", deltas, v.edgeGlide)
	}

	// Dragging near right edge emits smooth quadratic-eased positive dx and stops immediately on pullback.
	v.onPointerMove(ui.Point{X: 700, Y: 380}, stage, true, true, now.Add(190*time.Millisecond))
	repaint, more := v.step(now.Add(210*time.Millisecond), true, 1080, 1, stage, true, emit)
	if !repaint || !more || len(deltas) != 1 || deltas[0].x <= 0 || v.edgeGlide[1] <= 0 {
		t.Fatalf("expected active right Edge-Glide: repaint=%v more=%v deltas=%v edges=%v", repaint, more, deltas, v.edgeGlide)
	}

	// Huge frame gap clamps dt to 50ms.
	deltas = nil
	_, _ = v.step(now.Add(900*time.Millisecond), true, 1080, 1, stage, true, emit)
	maxExpected := edgeGlideBaseSpeed(1080, 1) * 0.050
	if len(deltas) != 1 || deltas[0].x > maxExpected+0.1 {
		t.Fatalf("dt clamp failed: got dx=%v maxExpected=%v", deltas, maxExpected)
	}

	// Pull back inside safe center -> instant stop.
	deltas = nil
	v.onPointerMove(ui.Point{X: 500, Y: 380}, stage, true, true, now.Add(910*time.Millisecond))
	_, more = v.step(now.Add(926*time.Millisecond), true, 1080, 1, stage, true, emit)
	if len(deltas) != 0 || v.edgeGlide != ([4]float32{}) || more {
		t.Fatalf("pullback should stop Edge-Glide immediately: deltas=%v edges=%v more=%v", deltas, v.edgeGlide, more)
	}
}

func TestVirtualTrackpadCursorDotMapping(t *testing.T) {
	padRect := ui.Rect{X: 100, Y: 50, W: 320, H: 200}

	tl, ok := resolveVirtualTrackpadCursorPoint(padRect, 0, 0)
	if !ok || tl.X != 114 || tl.Y != 64 {
		t.Fatalf("(0,0) = %+v ok=%v, want (114,64)", tl, ok)
	}
	br, ok := resolveVirtualTrackpadCursorPoint(padRect, 1, 1)
	if !ok || br.X != 406 || br.Y != 236 {
		t.Fatalf("(1,1) = %+v ok=%v, want (406,236)", br, ok)
	}
	mid, ok := resolveVirtualTrackpadCursorPoint(padRect, 0.5, 0.5)
	if !ok || mid.X != 260 || mid.Y != 150 {
		t.Fatalf("(0.5,0.5) = %+v ok=%v, want (260,150)", mid, ok)
	}
	// Out-of-bounds normalized coordinates clamp cleanly within inset interior.
	clamped, ok := resolveVirtualTrackpadCursorPoint(padRect, -0.5, 1.8)
	if !ok || clamped.X != 114 || clamped.Y != 236 {
		t.Fatalf("clamped (-0.5,1.8) = %+v ok=%v, want (114,236)", clamped, ok)
	}
	// Tiny rect refuses to map.
	if _, ok := resolveVirtualTrackpadCursorPoint(ui.Rect{W: 28, H: 28}, 0.5, 0.5); ok {
		t.Fatal("expected ok=false for 28x28 rect")
	}
}

func TestVirtualTrackpadPreferencesAndSettingsToggle(t *testing.T) {
	// Default is true.
	if !decodePreferences(nil).FullscreenVirtualTrackpad {
		t.Fatal("expected FullscreenVirtualTrackpad default true")
	}
	// Legacy JSON without the field upgrades to true.
	legacy := []byte(`{"theme":"dark","keepAlive":true,"edgeArrowsEnabled":true}`)
	decodedLegacy := decodePreferences(legacy)
	if !decodedLegacy.FullscreenVirtualTrackpad {
		t.Fatal("legacy JSON without fullscreenVirtualTrackpad must default to true")
	}
	// Explicit false persists and round-trips cleanly.
	prefs := decodePreferences(nil)
	prefs.FullscreenVirtualTrackpad = false
	raw, err := json.Marshal(prefs)
	if err != nil {
		t.Fatal(err)
	}
	roundTrip := decodePreferences(raw)
	if roundTrip.FullscreenVirtualTrackpad || roundTrip != prefs {
		t.Fatalf("false preference did not round-trip: raw=%s got=%+v", string(raw), roundTrip)
	}

	// Settings UI toggle switches FullscreenVirtualTrackpad off and back on.
	view := render(t, nil)
	view.click("设置")
	view.bounds("桌面虚拟触控板 · 开")
	view.click("桌面虚拟触控板 · 开")
	if view.remote.prefs.FullscreenVirtualTrackpad {
		t.Fatal("expected FullscreenVirtualTrackpad toggled false")
	}
	view.bounds("桌面虚拟触控板 · 关")
	view.click("桌面虚拟触控板 · 关")
	if !view.remote.prefs.FullscreenVirtualTrackpad {
		t.Fatal("expected FullscreenVirtualTrackpad toggled back to true")
	}
}

func renderIPadFullscreen(t *testing.T, init func(*app)) *harness {
	t.Helper()
	v := render(t, func(a *app) {
		a.desktop.tabletKnown = true
		a.desktop.tablet = true
		a.desktop.viewportW = 1194
		a.desktop.viewportH = 834
		if init != nil {
			init(a)
		}
	})
	v.Resize(1194, 834)
	v.Frame()
	v.message(`{"type":"screen-state","available":true,"permission":true,"active":true,"cursorSep":true,"width":2560,"height":1600,"fps":60,"zoom":1,"follow":false}`)
	v.Frame()
	if !v.remote.desktop.open {
		t.Fatal("expected iPad fullscreen desktop auto-opened")
	}
	v.remote.desktop.cursor.applyRemote(domain.ScreenCursorState{
		DisplayID: 1,
		X:         0.35,
		Y:         0.62,
		Visible:   true,
		Shape:     domain.ScreenCursorArrow,
	}, v.remote.now())
	v.Frame()
	return v
}

func TestVirtualTrackpadOnFrameDrivesDoubleTapAndThreeFingerEdgeGlide(t *testing.T) {
	v := renderIPadFullscreen(t, nil)
	area := v.bounds("桌面画面")
	start := area.Center()

	// Double-tap and hold to enter drag, then push finger past virtual pad right edge and hold stationary.
	v.FingerDown(start)
	v.Advance(30 * time.Millisecond)
	v.FingerUp(start)
	v.Advance(50 * time.Millisecond)

	v.FingerDown(start)
	v.Advance(150 * time.Millisecond) // triggers double-tap hold drag (120ms) & vpad visible (90ms)
	if !v.remote.pad.dragging {
		t.Fatalf("expected double-tap drag active, msgs=%v", v.messages)
	}
	if v.remote.desktop.vpad.phase != vpadVisible || v.remote.desktop.vpad.mode != vpadModeDrag {
		t.Fatalf("expected vpad visible in drag mode, got phase=%v mode=%v", v.remote.desktop.vpad.phase, v.remote.desktop.vpad.mode)
	}

	// Push finger right past the virtual pad edge into the Edge-Glide band.
	edgePt := ui.Point{X: start.X + 210, Y: start.Y}
	v.FingerMove(edgePt)
	v.Advance(140 * time.Millisecond) // ensure fade-in completes (alpha == 1)

	countBefore := 0
	for _, m := range v.messages {
		if m.Type == "m" && m.DX > 0 {
			countBefore++
		}
	}

	// Hold finger completely stationary while frames advance: pad.frame() returns
	// false in dragging state, so only OnFrame merging vpad.step can push "m" deltas!
	for range 6 {
		v.Advance(16 * time.Millisecond)
	}
	countAfter := 0
	for _, m := range v.messages {
		if m.Type == "m" && m.DX > 0 {
			countAfter++
		}
	}
	if countAfter <= countBefore+2 {
		t.Fatalf("expected stationary drag Edge-Glide to emit continuous 'm' deltas via OnFrame: before=%d after=%d edges=%v alpha=%v",
			countBefore, countAfter, v.remote.desktop.vpad.edgeGlide, v.remote.desktop.vpad.alpha)
	}

	// Pull finger back into safe interior -> Edge-Glide stops immediately.
	v.FingerMove(start)
	v.Advance(16 * time.Millisecond)
	countStopped := len(v.messages)
	for range 4 {
		v.Advance(16 * time.Millisecond)
	}
	if len(v.messages) != countStopped {
		t.Fatalf("expected Edge-Glide to stop after pullback: before=%d after=%d", countStopped, len(v.messages))
	}
	v.FingerUp(start)

	// Wait out linger + fade-out and verify three-finger drag Edge-Glide via OnFrame.
	v.Advance(1200 * time.Millisecond)
	if v.remote.desktop.vpad.phase != vpadIdle {
		t.Fatalf("expected vpad idle after fade-out, got %v", v.remote.desktop.vpad.phase)
	}

	v.remote.threeFingers(v.remote.now(), "begin", point{})
	v.Advance(140 * time.Millisecond)
	if v.remote.desktop.vpad.phase != vpadVisible || v.remote.desktop.vpad.mode != vpadModeDrag {
		t.Fatalf("expected three-finger begin to show drag vpad: phase=%v mode=%v", v.remote.desktop.vpad.phase, v.remote.desktop.vpad.mode)
	}
	// Incrementally push 3-finger virtual fingertip past right edge.
	for range 5 {
		v.remote.threeFingers(v.remote.now(), "move", point{45, 0})
		v.Advance(16 * time.Millisecond)
	}
	threeBefore := len(v.messages)
	for range 6 {
		v.Advance(16 * time.Millisecond)
	}
	threeAfter := len(v.messages)
	if threeAfter <= threeBefore+2 {
		t.Fatalf("expected three-finger stationary Edge-Glide via OnFrame: before=%d after=%d edges=%v",
			threeBefore, threeAfter, v.remote.desktop.vpad.edgeGlide)
	}
	v.remote.threeFingers(v.remote.now(), "end", point{})
	if v.remote.desktop.vpad.phase != vpadLinger {
		t.Fatalf("expected three-finger end to enter linger, got %v", v.remote.desktop.vpad.phase)
	}
}

func TestVirtualTrackpadTwoFingerGesturesAndNoFlashOnRightClick(t *testing.T) {
	v := renderIPadFullscreen(t, nil)
	area := v.bounds("桌面画面")
	cx, cy := float64(area.Center().X), float64(area.Center().Y)

	// 1. Short two-finger right-click tap must NOT flash vpad.
	v.remote.handleTwoFingerGesture(v.remote.now(), "begin", cx, cy, 80, 0, 0, false)
	v.Advance(50 * time.Millisecond)
	v.remote.handleTwoFingerGesture(v.remote.now(), "end", cx, cy, 80, 0, 0, false)
	if v.last().Type != "mouse-click" || v.last().Button != "right" {
		t.Fatalf("expected right-click, got %+v", v.last())
	}
	if v.remote.desktop.vpad.phase != vpadIdle || v.remote.desktop.vpad.alpha != 0 {
		t.Fatalf("two-finger tap must not flash vpad: phase=%v alpha=%v", v.remote.desktop.vpad.phase, v.remote.desktop.vpad.alpha)
	}

	// 2. Two-finger scroll shows scroll mode and enters linger on end.
	v.remote.handleTwoFingerGesture(v.remote.now(), "begin", cx, cy, 80, 0, 0, false)
	v.Advance(16 * time.Millisecond)
	v.remote.handleTwoFingerGesture(v.remote.now(), "move", cx, cy+24, 80, 0, 24, false)
	v.Advance(140 * time.Millisecond)
	if v.remote.desktop.vpad.phase != vpadVisible || v.remote.desktop.vpad.mode != vpadModeScroll || v.remote.desktop.vpad.alpha < 0.99 {
		t.Fatalf("expected visible scroll vpad, got phase=%v mode=%v alpha=%v",
			v.remote.desktop.vpad.phase, v.remote.desktop.vpad.mode, v.remote.desktop.vpad.alpha)
	}
	v.remote.handleTwoFingerGesture(v.remote.now(), "end", cx, cy+24, 80, 0, 0, false)
	if v.remote.desktop.vpad.phase != vpadLinger {
		t.Fatalf("expected linger after scroll end, got %v", v.remote.desktop.vpad.phase)
	}

	// 3. Two-finger pinch shows pinch mode with live zoom and preserves dual zoom buttons.
	v.remote.handleTwoFingerGesture(v.remote.now(), "begin", cx, cy, 100, 0, 0, false)
	v.Advance(16 * time.Millisecond)
	v.remote.handleTwoFingerGesture(v.remote.now(), "move", cx, cy, 180, 0, 0, false)
	v.Advance(140 * time.Millisecond)
	if v.remote.desktop.vpad.phase != vpadVisible || v.remote.desktop.vpad.mode != vpadModePinch || v.remote.desktop.vpad.pinchZoom <= 1.2 {
		t.Fatalf("expected visible pinch vpad, got phase=%v mode=%v zoom=%v",
			v.remote.desktop.vpad.phase, v.remote.desktop.vpad.mode, v.remote.desktop.vpad.pinchZoom)
	}
	v.remote.handleTwoFingerGesture(v.remote.now(), "end", cx, cy, 180, 0, 0, false)
	v.Frame()
	// Both "缩放" toggle and zoom level button must remain intact on the side rail.
	v.bounds("缩放")
	if v.remote.desktop.zoom <= 1.01 {
		t.Fatalf("expected committed pinch zoom > 1, got %v", v.remote.desktop.zoom)
	}
}

func TestVirtualTrackpadDisabledAndHideGuards(t *testing.T) {
	// 1. Disabled via preference: never appears and never emits Edge-Glide.
	v := renderIPadFullscreen(t, func(a *app) {
		a.prefs.FullscreenVirtualTrackpad = false
	})
	area := v.bounds("桌面画面")
	start := area.Center()

	// Double-tap drag to right edge while disabled.
	v.FingerDown(start)
	v.Advance(25 * time.Millisecond)
	v.FingerUp(start)
	v.Advance(40 * time.Millisecond)
	v.FingerDown(start)
	v.Advance(150 * time.Millisecond)
	v.FingerMove(ui.Point{X: start.X + 240, Y: start.Y})
	v.Advance(16 * time.Millisecond)
	before := len(v.messages)
	for range 5 {
		v.Advance(16 * time.Millisecond)
	}
	if len(v.messages) != before {
		t.Fatalf("disabled vpad must not emit Edge-Glide commands: before=%d after=%d", before, len(v.messages))
	}
	if v.remote.desktop.vpad.phase != vpadIdle || v.remote.desktop.vpad.alpha != 0 {
		t.Fatalf("disabled vpad must stay idle: phase=%v alpha=%v", v.remote.desktop.vpad.phase, v.remote.desktop.vpad.alpha)
	}
	v.FingerUp(ui.Point{X: start.X + 240, Y: start.Y})

	// 2. Enabled: hides immediately when keyboard opens, and side-rail clicks never trigger it.
	v2 := renderIPadFullscreen(t, nil)
	v2.click("缩放")
	v2.Advance(120 * time.Millisecond)
	if v2.remote.desktop.vpad.phase != vpadIdle || v2.remote.desktop.vpad.alpha != 0 {
		t.Fatalf("side-rail button click must not trigger vpad: phase=%v alpha=%v", v2.remote.desktop.vpad.phase, v2.remote.desktop.vpad.alpha)
	}

	a2 := v2.bounds("桌面画面")
	p0 := a2.Center()
	v2.FingerDown(p0)
	v2.FingerMove(ui.Point{X: p0.X + 20, Y: p0.Y})
	v2.Advance(140 * time.Millisecond)
	if v2.remote.desktop.vpad.alpha != 1 {
		t.Fatalf("expected visible vpad before keyboard open, got alpha=%v", v2.remote.desktop.vpad.alpha)
	}
	v2.FingerUp(ui.Point{X: p0.X + 20, Y: p0.Y})

	// Open keyboard -> vpad hides immediately on next frame.
	v2.remote.keyboardOpen.Set(true)
	v2.Advance(16 * time.Millisecond)
	if v2.remote.desktop.vpad.phase != vpadIdle || v2.remote.desktop.vpad.alpha != 0 {
		t.Fatalf("keyboard open must hide vpad immediately: phase=%v alpha=%v", v2.remote.desktop.vpad.phase, v2.remote.desktop.vpad.alpha)
	}
}

func TestVirtualTrackpadIPhoneLandscapeFullscreen(t *testing.T) {
	v := render(t, func(a *app) {
		a.desktop.tabletKnown = true
		a.desktop.tablet = false
		a.desktop.viewportW = 852
		a.desktop.viewportH = 393
	})
	v.Resize(852, 393)
	v.Frame()
	v.message(`{"type":"screen-state","available":true,"permission":true,"active":true,"cursorSep":true,"width":1920,"height":1080,"fps":60,"zoom":2.2,"follow":true}`)
	v.Frame()
	if !v.remote.desktop.open {
		t.Fatal("expected iPhone landscape fullscreen desktop auto-opened")
	}
	area := v.bounds("桌面画面")
	p0 := area.Center()

	// Quick tap does not flash on iPhone landscape either.
	v.FingerDown(p0)
	v.Advance(30 * time.Millisecond)
	v.FingerUp(p0)
	if v.remote.desktop.vpad.phase != vpadIdle || v.remote.desktop.vpad.alpha != 0 {
		t.Fatalf("iPhone quick tap must not flash vpad: phase=%v alpha=%v", v.remote.desktop.vpad.phase, v.remote.desktop.vpad.alpha)
	}

	// Swipe activates adaptive compact virtual trackpad strictly inside stage bounds.
	v.FingerDown(p0)
	v.FingerMove(ui.Point{X: p0.X + 18, Y: p0.Y})
	v.Advance(140 * time.Millisecond)
	if v.remote.desktop.vpad.phase != vpadVisible || v.remote.desktop.vpad.alpha != 1 || !v.remote.desktop.vpad.showPadChrome {
		t.Fatalf("iPhone landscape swipe should show vpad during intro: phase=%v alpha=%v chrome=%v", v.remote.desktop.vpad.phase, v.remote.desktop.vpad.alpha, v.remote.desktop.vpad.showPadChrome)
	}
	padRect := resolveVirtualTrackpadRect(ui.Rect{W: area.W, H: area.H}, v.remote.desktop.vpad.anchor, false)
	if padRect.W <= 0 || padRect.W > area.W-20 || padRect.H <= 0 || padRect.H > area.H-20 {
		t.Fatalf("iPhone landscape padRect out of safe bounds: padRect=%+v stage=%+v", padRect, area)
	}
	v.FingerUp(ui.Point{X: p0.X + 18, Y: p0.Y})
}

func TestVirtualTrackpadQuietAfterIntroAndSessionReset(t *testing.T) {
	stage := ui.Rect{W: 1000, H: 760}
	t0 := time.Date(2026, 12, 28, 0, 30, 0, 0, time.UTC)

	t.Run("first two valid swipes show intro then go quiet while keeping Edge-Glide", func(t *testing.T) {
		var v virtualTrackpadState
		v.beginSession(t0)

		// Quick tap does NOT consume intro moves and does NOT flash.
		v.onPointerPress(ui.Point{X: 400, Y: 380}, stage, true, false, t0.Add(200*time.Millisecond))
		v.onPointerRelease(false, t0.Add(240*time.Millisecond))
		if v.introMoves != 0 || v.introCompleted || v.phase != vpadIdle {
			t.Fatalf("quick tap must not consume intro: moves=%d done=%v phase=%v", v.introMoves, v.introCompleted, v.phase)
		}

		// Valid swipe #1 (within 10s) shows full virtual trackpad chrome and fades out cleanly.
		t1 := t0.Add(1 * time.Second)
		v.onPointerPress(ui.Point{X: 400, Y: 380}, stage, true, false, t1)
		v.onPointerMove(ui.Point{X: 430, Y: 380}, stage, true, false, t1.Add(20*time.Millisecond))
		_, _ = v.step(t1.Add(150*time.Millisecond), false, 1080, 1, stage, true, nil)
		if !v.showPadChrome || v.phase != vpadVisible || v.alpha != 1 || v.introMoves != 1 {
			t.Fatalf("swipe #1 expected full intro chrome: chrome=%v phase=%v alpha=%v moves=%d", v.showPadChrome, v.phase, v.alpha, v.introMoves)
		}
		v.onPointerRelease(false, t1.Add(180*time.Millisecond))
		_, _ = v.step(t1.Add(180*time.Millisecond+vpadLingerDuration), false, 1080, 1, stage, true, nil)
		_, _ = v.step(t1.Add(180*time.Millisecond+vpadLingerDuration+vpadFadeOutDuration+10*time.Millisecond), false, 1080, 1, stage, true, nil)
		if v.phase != vpadIdle || v.introMoves != 1 || v.introCompleted {
			t.Fatalf("after swipe #1 fade expected moves=1 not completed: phase=%v moves=%d done=%v", v.phase, v.introMoves, v.introCompleted)
		}

		// Valid swipe #2 (within 10s) shows full intro chrome, then marks introCompleted on fade-out.
		t2 := t0.Add(4 * time.Second)
		v.onPointerPress(ui.Point{X: 500, Y: 380}, stage, true, false, t2)
		v.onPointerMove(ui.Point{X: 530, Y: 380}, stage, true, false, t2.Add(20*time.Millisecond))
		_, _ = v.step(t2.Add(150*time.Millisecond), false, 1080, 1, stage, true, nil)
		if !v.showPadChrome || v.phase != vpadVisible || v.introMoves != 2 {
			t.Fatalf("swipe #2 expected full intro chrome: chrome=%v phase=%v moves=%d", v.showPadChrome, v.phase, v.introMoves)
		}
		v.onPointerRelease(false, t2.Add(180*time.Millisecond))
		_, _ = v.step(t2.Add(180*time.Millisecond+vpadLingerDuration), false, 1080, 1, stage, true, nil)
		_, _ = v.step(t2.Add(180*time.Millisecond+vpadLingerDuration+vpadFadeOutDuration+10*time.Millisecond), false, 1080, 1, stage, true, nil)
		if !v.introCompleted || v.phase != vpadIdle {
			t.Fatalf("after swipe #2 fade expected introCompleted=true & idle: done=%v phase=%v", v.introCompleted, v.phase)
		}

		// Swipe #3 (ordinary pointer move after intro) stays completely silent: NO rectangle popup!
		t3 := t0.Add(6 * time.Second)
		v.onPointerPress(ui.Point{X: 450, Y: 380}, stage, true, false, t3)
		v.onPointerMove(ui.Point{X: 520, Y: 380}, stage, true, false, t3.Add(20*time.Millisecond))
		repaint, more := v.step(t3.Add(150*time.Millisecond), false, 1080, 1, stage, true, nil)
		if v.showPadChrome || v.phase != vpadIdle || v.alpha != 0 || repaint || more {
			t.Fatalf("swipe #3 after intro must stay silent: chrome=%v phase=%v alpha=%v repaint=%v more=%v", v.showPadChrome, v.phase, v.alpha, repaint, more)
		}
		v.onPointerRelease(false, t3.Add(180*time.Millisecond))

		// Two-finger scroll and pinch after intro stay silent too.
		v.onTwoFingerScroll(ui.Point{X: 500, Y: 380}, 0, 24, stage, true, t3.Add(220*time.Millisecond))
		if v.showPadChrome || v.phase != vpadIdle || v.alpha != 0 {
			t.Fatalf("two-finger scroll after intro must stay silent: chrome=%v phase=%v alpha=%v", v.showPadChrome, v.phase, v.alpha)
		}
		v.onTwoFingerPinch(ui.Point{X: 500, Y: 380}, 1, 2.2, stage, true, t3.Add(260*time.Millisecond))
		if v.showPadChrome || v.phase != vpadIdle || v.alpha != 0 {
			t.Fatalf("two-finger pinch after intro must stay silent: chrome=%v phase=%v alpha=%v", v.showPadChrome, v.phase, v.alpha)
		}

		// Drag Edge-Glide STILL works after intro with showPadChrome=false (edge glow ONLY, no big pad box!).
		t4 := t0.Add(7 * time.Second)
		v.onPointerPress(ui.Point{X: 500, Y: 380}, stage, true, false, t4)
		// Promote stationary press into double-tap drag via step(dragging=true).
		_, _ = v.step(t4.Add(120*time.Millisecond), true, 1080, 1, stage, true, nil)
		v.onPointerMove(ui.Point{X: 720, Y: 380}, stage, true, true, t4.Add(140*time.Millisecond))
		_, _ = v.step(t4.Add(260*time.Millisecond), true, 1080, 1, stage, true, nil)
		var deltas []point
		repaint, more = v.step(t4.Add(280*time.Millisecond), true, 1080, 1, stage, true, func(dx, dy float64) {
			deltas = append(deltas, point{dx, dy})
		})
		if v.showPadChrome {
			t.Fatal("post-intro drag Edge-Glide must keep showPadChrome=false (no big pad box)")
		}
		if !repaint || !more || len(deltas) == 0 || deltas[0].x <= 0 || v.edgeGlide[1] <= 0 {
			t.Fatalf("post-intro drag Edge-Glide must still emit deltas & edge glow: repaint=%v more=%v deltas=%v edges=%v", repaint, more, deltas, v.edgeGlide)
		}
		v.onPointerRelease(false, t4.Add(300*time.Millisecond))
		if v.phase != vpadIdle || v.alpha != 0 {
			t.Fatalf("post-intro drag release must return immediately to idle: phase=%v alpha=%v", v.phase, v.alpha)
		}

		// Re-starting session resets intro cleanly.
		v.beginSession(t0.Add(20 * time.Second))
		if v.introMoves != 0 || v.introCompleted {
			t.Fatalf("beginSession must reset intro state: moves=%d done=%v", v.introMoves, v.introCompleted)
		}
		v.onPointerPress(ui.Point{X: 400, Y: 380}, stage, true, false, t0.Add(21*time.Second))
		v.onPointerMove(ui.Point{X: 430, Y: 380}, stage, true, false, t0.Add(21*time.Second+20*time.Millisecond))
		if !v.showPadChrome || v.phase != vpadVisible || v.introMoves != 1 {
			t.Fatalf("new session should show intro again: chrome=%v phase=%v moves=%d", v.showPadChrome, v.phase, v.introMoves)
		}
	})

	t.Run("10s timeout ends intro after first swipe, while delayed first swipe still hints once", func(t *testing.T) {
		var v virtualTrackpadState
		v.beginSession(t0)

		// Swipe #1 at t+1s -> intro shows.
		v.onPointerPress(ui.Point{X: 400, Y: 380}, stage, true, false, t0.Add(1*time.Second))
		v.onPointerMove(ui.Point{X: 430, Y: 380}, stage, true, false, t0.Add(1*time.Second+20*time.Millisecond))
		v.onPointerRelease(false, t0.Add(1*time.Second+40*time.Millisecond))
		_, _ = v.step(t0.Add(3*time.Second), false, 1080, 1, stage, true, nil)
		_, _ = v.step(t0.Add(4*time.Second), false, 1080, 1, stage, true, nil)

		// Swipe #2 at t+12s (>10s) -> timed out, stays quiet!
		v.onPointerPress(ui.Point{X: 400, Y: 380}, stage, true, false, t0.Add(12*time.Second))
		v.onPointerMove(ui.Point{X: 430, Y: 380}, stage, true, false, t0.Add(12*time.Second+20*time.Millisecond))
		if v.showPadChrome || v.phase != vpadIdle || !v.introCompleted {
			t.Fatalf("swipe #2 past 10s must stay silent: chrome=%v phase=%v done=%v", v.showPadChrome, v.phase, v.introCompleted)
		}

		// Delayed very first swipe (introMoves==0 at t+15s) still hints once, then 2nd swipe is silent.
		var v2 virtualTrackpadState
		v2.beginSession(t0)
		v2.onPointerPress(ui.Point{X: 400, Y: 380}, stage, true, false, t0.Add(15*time.Second))
		v2.onPointerMove(ui.Point{X: 430, Y: 380}, stage, true, false, t0.Add(15*time.Second+20*time.Millisecond))
		if !v2.showPadChrome || v2.phase != vpadVisible || v2.introMoves != 1 {
			t.Fatalf("first swipe before any completed move should still hint once: chrome=%v phase=%v moves=%d", v2.showPadChrome, v2.phase, v2.introMoves)
		}
		v2.onPointerRelease(false, t0.Add(15*time.Second+40*time.Millisecond))
		_, _ = v2.step(t0.Add(17*time.Second), false, 1080, 1, stage, true, nil)
		_, _ = v2.step(t0.Add(18*time.Second), false, 1080, 1, stage, true, nil)

		v2.onPointerPress(ui.Point{X: 400, Y: 380}, stage, true, false, t0.Add(19*time.Second))
		v2.onPointerMove(ui.Point{X: 430, Y: 380}, stage, true, false, t0.Add(19*time.Second+20*time.Millisecond))
		if v2.showPadChrome || v2.phase != vpadIdle || !v2.introCompleted {
			t.Fatalf("second swipe after >10s must stay silent: chrome=%v phase=%v done=%v", v2.showPadChrome, v2.phase, v2.introCompleted)
		}
	})

	t.Run("UI integration: reopening screen resets intro and post-intro three-finger Edge-Glide stays active", func(t *testing.T) {
		v := renderIPadFullscreen(t, nil)
		area := v.bounds("桌面画面")
		c := area.Center()

		// Complete 2 valid intro swipes via UI tester.
		for i := range 2 {
			v.FingerDown(c)
			v.FingerMove(ui.Point{X: c.X + 24, Y: c.Y})
			v.Advance(140 * time.Millisecond)
			if !v.remote.desktop.vpad.showPadChrome || v.remote.desktop.vpad.phase != vpadVisible {
				t.Fatalf("intro swipe #%d expected visible chrome: chrome=%v phase=%v", i+1, v.remote.desktop.vpad.showPadChrome, v.remote.desktop.vpad.phase)
			}
			v.FingerUp(ui.Point{X: c.X + 24, Y: c.Y})
			v.Advance(1100 * time.Millisecond)
		}
		if !v.remote.desktop.vpad.introCompleted {
			t.Fatal("expected introCompleted=true after 2 swipes")
		}

		// 3rd ordinary swipe stays quiet.
		v.FingerDown(c)
		v.FingerMove(ui.Point{X: c.X + 24, Y: c.Y})
		v.Advance(140 * time.Millisecond)
		if v.remote.desktop.vpad.showPadChrome || v.remote.desktop.vpad.phase != vpadIdle {
			t.Fatalf("3rd swipe should stay quiet: chrome=%v phase=%v", v.remote.desktop.vpad.showPadChrome, v.remote.desktop.vpad.phase)
		}
		v.FingerUp(ui.Point{X: c.X + 24, Y: c.Y})

		// Post-intro three-finger drag Edge-Glide still emits continuous deltas without popping the full box.
		v.remote.threeFingers(v.remote.now(), "begin", point{})
		v.Advance(140 * time.Millisecond)
		for range 5 {
			v.remote.threeFingers(v.remote.now(), "move", point{45, 0})
			v.Advance(16 * time.Millisecond)
		}
		before := len(v.messages)
		for range 6 {
			v.Advance(16 * time.Millisecond)
		}
		if len(v.messages) <= before+2 {
			t.Fatalf("expected post-intro three-finger Edge-Glide deltas: before=%d after=%d", before, len(v.messages))
		}
		if v.remote.desktop.vpad.showPadChrome {
			t.Fatal("post-intro three-finger Edge-Glide must not draw full pad box")
		}
		v.remote.threeFingers(v.remote.now(), "end", point{})

		// Exit pure screen and reopen via 看桌面 -> resets intro state cleanly!
		v.click("返回触控板")
		v.click("进入桌面模式")
		v.Frame()
		if v.remote.desktop.vpad.introMoves != 0 || v.remote.desktop.vpad.introCompleted {
			t.Fatalf("reopening screen must reset intro: moves=%d done=%v", v.remote.desktop.vpad.introMoves, v.remote.desktop.vpad.introCompleted)
		}
		area2 := v.bounds("桌面画面")
		c2 := area2.Center()
		v.FingerDown(c2)
		v.FingerMove(ui.Point{X: c2.X + 24, Y: c2.Y})
		v.Advance(140 * time.Millisecond)
		if !v.remote.desktop.vpad.showPadChrome || v.remote.desktop.vpad.phase != vpadVisible {
			t.Fatalf("reopened session should display intro again: chrome=%v phase=%v", v.remote.desktop.vpad.showPadChrome, v.remote.desktop.vpad.phase)
		}
		v.FingerUp(ui.Point{X: c2.X + 24, Y: c2.Y})
	})
}


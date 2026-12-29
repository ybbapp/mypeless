package mobileapp

import (
	"math"
	"slices"
	"sync"
	"testing"
	"time"
)

type recorder struct {
	mu       sync.Mutex
	messages []command
	feedback []string
}

func (record *recorder) Light() {
	record.mu.Lock()
	record.feedback = append(record.feedback, "light")
	record.mu.Unlock()
}
func (record *recorder) Medium() {
	record.mu.Lock()
	record.feedback = append(record.feedback, "medium")
	record.mu.Unlock()
}
func (record *recorder) Selection() {
	record.mu.Lock()
	record.feedback = append(record.feedback, "selection")
	record.mu.Unlock()
}
func (record *recorder) Success() {
	record.mu.Lock()
	record.feedback = append(record.feedback, "success")
	record.mu.Unlock()
}
func (record *recorder) send(message command) bool {
	record.mu.Lock()
	record.messages = append(record.messages, message)
	record.mu.Unlock()
	return true
}
func (record *recorder) snapshot() []command {
	record.mu.Lock()
	defer record.mu.Unlock()
	return slices.Clone(record.messages)
}
func (record *recorder) last() command {
	record.mu.Lock()
	defer record.mu.Unlock()
	if len(record.messages) == 0 {
		return command{}
	}
	return record.messages[len(record.messages)-1]
}
func setupPad() (*pad, *recorder) {
	record := new(recorder)
	return &pad{size: point{400, 500}, screen: point{2000, 1200}, send: record.send, haptic: record}, record
}

func TestTwoFingerArbiterIntentLockingAndHysteresis(t *testing.T) {
	t0 := time.Unix(7000, 0)

	t.Run("two-finger scroll locks and never mis-triggers pinch even when spread changes later", func(t *testing.T) {
		var arb twoFingerArbiter
		arb.begin(300, 300, 100, t0, true, 1.0)
		// Sub-threshold jitter inside deadzone emits nothing.
		if act := arb.move(304, 304, 105, t0.Add(16*time.Millisecond)); act.kind != twoFingerActionNone {
			t.Fatalf("expected deadzone suppression, got %+v", act)
		}
		// Move center 14pt vertically with small spread change (3pt < 12pt, ratio 14/4=3.5 >= 1.4) -> locks scroll.
		act := arb.move(301, 314, 103, t0.Add(32*time.Millisecond))
		if arb.state != twoFingerScrollLocked || act.kind != twoFingerActionScroll {
			t.Fatalf("expected TwoFingerScrollLocked, got state=%v act=%+v", arb.state, act)
		}
		// Subsequent large finger spread (+40pt) during the same gesture MUST stay scroll-locked and never pinch!
		act2 := arb.move(301, 340, 143, t0.Add(48*time.Millisecond))
		if arb.state != twoFingerScrollLocked || act2.kind != twoFingerActionScroll {
			t.Fatalf("scroll lock must never switch to pinch mid-gesture, got state=%v act=%+v", arb.state, act2)
		}
		if endAct := arb.end(t0.Add(64*time.Millisecond), false); endAct.kind == twoFingerActionPinchEnd {
			t.Fatalf("scroll gesture must never emit PinchEnd, got %+v", endAct)
		}
	})

	t.Run("two-finger pinch locks and never emits scroll even when center drifts later", func(t *testing.T) {
		var arb twoFingerArbiter
		arb.begin(300, 300, 100, t0, true, 1.0)
		// Spread changes by +22pt (>=14pt, +22% >= 8%, ratio 22/(2+1)=7.3 >= 0.85) -> locks pinch.
		act := arb.move(302, 300, 122, t0.Add(16*time.Millisecond))
		if arb.state != twoFingerPinchLocked || act.kind != twoFingerActionPinchPreview {
			t.Fatalf("expected PinchZoomLocked, got state=%v act=%+v", arb.state, act)
		}
		// Large center drift (+45pt) mid-pinch MUST stay pinch-locked and never emit scroll!
		act2 := arb.move(347, 320, 162, t0.Add(32*time.Millisecond))
		if arb.state != twoFingerPinchLocked || act2.kind != twoFingerActionPinchPreview {
			t.Fatalf("pinch lock must never switch to scroll mid-gesture, got state=%v act=%+v", arb.state, act2)
		}
		endAct := arb.end(t0.Add(48*time.Millisecond), false)
		if endAct.kind != twoFingerActionPinchEnd || act2.previewZoom != 1.62 {
			t.Fatalf("expected continuous 1.62x followed by PinchEnd, got %+v and %+v", act2, endAct)
		}
	})

	t.Run("quick two-finger tap emits right-click", func(t *testing.T) {
		var arb twoFingerArbiter
		arb.begin(300, 300, 90, t0, true, 1.0)
		arb.move(302, 301, 92, t0.Add(40*time.Millisecond))
		endAct := arb.end(t0.Add(90*time.Millisecond), false)
		if endAct.kind != twoFingerActionTap {
			t.Fatalf("expected two-finger tap, got %+v", endAct)
		}
	})
}

func TestIPadFullscreenCanvasGainInstantTapNoLongPressSwitcherAndTouchGen(t *testing.T) {
	now := time.Unix(8000, 0)
	pad, record := setupPad()
	pad.size = point{1060, 760}
	pad.screen = point{1920, 1080}
	pad.fullscreenCanvas = true
	pad.disallowHoldSwitcher = true
	pad.SystemSwitcherSupported = true
	pad.zoomScale = 1.0

	// 1. Slow drag (50pt over 800ms -> ~62.5 pt/s) on iPad 1060x760 canvas:
	//    Old collapsed gain produced < 6px; recalibrated ergonomic gain moves smoothly >= 30px!
	pad.press(point{200, 200}, now)
	for i := 1; i <= 10; i++ {
		now = now.Add(80 * time.Millisecond)
		pad.move(point{200 + float64(i)*5, 200}, now)
	}
	pad.release(now, false)
	var totalDX1x float64
	for _, m := range record.snapshot() {
		if m.Type == "m" {
			totalDX1x += m.DX
		}
	}
	if totalDX1x < 30 {
		t.Fatalf("expected responsive iPad slow-drag travel (>=30px), got %.1fpx", totalDX1x)
	}

	// 2. Zoomed 2.2x applies gentle inverse scaling (1/pow(2.2, 0.35) ≈ 0.76) for finer aiming.
	record.messages = nil
	pad.zoomScale = 2.2
	now = now.Add(200 * time.Millisecond)
	pad.press(point{200, 200}, now)
	for i := 1; i <= 10; i++ {
		now = now.Add(80 * time.Millisecond)
		pad.move(point{200 + float64(i)*5, 200}, now)
	}
	pad.release(now, false)
	var totalDX22x float64
	for _, m := range record.snapshot() {
		if m.Type == "m" {
			totalDX22x += m.DX
		}
	}
	if !(totalDX22x > totalDX1x*0.65 && totalDX22x < totalDX1x*0.88) {
		t.Fatalf("expected gentle inverse zoom scaling at 2.2x: 1x=%.1f 2.2x=%.1f", totalDX1x, totalDX22x)
	}

	// 3. First frame crossing 2.5pt deadzone subtracts deadzone excess (no jump spike).
	record.messages = nil
	pad.zoomScale = 1.0
	now = now.Add(200 * time.Millisecond)
	pad.press(point{400, 400}, now)
	pad.move(point{402.0, 400}, now.Add(16*time.Millisecond)) // inside 2.5pt deadzone
	if len(record.snapshot()) != 0 {
		t.Fatalf("movement inside 2.5pt deadzone should not emit pointer delta: %+v", record.snapshot())
	}
	pad.move(point{403.0, 400}, now.Add(32*time.Millisecond)) // excess = 0.5pt -> tiny smooth step
	pad.release(now.Add(48*time.Millisecond), false)
	for _, m := range record.snapshot() {
		if m.Type == "m" && math.Abs(m.DX) > 6 {
			t.Fatalf("crossing 2.5pt deadzone caused first-frame spike: %+v", m)
		}
	}

	// 4. Instant single tap sends mouse-click(left, 1) IMMEDIATELY (no 350ms wait!),
	//    and in-place 2nd tap within 260ms sends mouse-click(left, 2).
	record.messages = nil
	now = now.Add(300 * time.Millisecond)
	pad.press(point{500, 300}, now)
	pad.release(now.Add(40*time.Millisecond), false)
	msgs := record.snapshot()
	if len(msgs) != 1 || msgs[0].Type != "mouse-click" || msgs[0].Button != "left" || msgs[0].Count != 1 {
		t.Fatalf("expected immediate left click on fullscreen tap release (0ms delay), got %+v", msgs)
	}
	pad.press(point{505, 302}, now.Add(120*time.Millisecond))
	pad.release(now.Add(160*time.Millisecond), false)
	msgs = record.snapshot()
	if len(msgs) != 2 || msgs[1].Type != "mouse-click" || msgs[1].Button != "left" || msgs[1].Count != 2 {
		t.Fatalf("expected in-place double click within 260ms, got %+v", msgs)
	}

	// 5. Fullscreen canvas disables 360ms long-press Cmd+Tab switcher.
	record.messages = nil
	now = now.Add(400 * time.Millisecond)
	pad.press(point{500, 300}, now)
	pad.hold(now.Add(500 * time.Millisecond))
	if pad.SystemSwitcherActive || pad.switching {
		t.Fatal("fullscreen canvas must disable 360ms long-press Cmd+Tab switcher")
	}
	pad.release(now.Add(520*time.Millisecond), false)
	for _, m := range record.snapshot() {
		if m.Type == "app-switch" {
			t.Fatalf("fullscreen canvas must never emit app-switch on long press: %+v", m)
		}
	}
}

func TestFullscreenTouchGenerationAcceptsImmediatePressAfterTwoFingerEnd(t *testing.T) {
	now := time.Unix(9000, 0)
	v := render(t, func(a *app) {
		a.now = func() time.Time { return now }
	})
	v.Resize(1180, 820)
	v.Frame()
	v.message(availableScreen)
	v.message(`{"type":"screen-state","available":true,"permission":true,"active":true,"width":2560,"height":1600,"fps":60,"tier":4,"codec":"hevc","zoom":1,"follow":false}`)
	v.Frame()

	// Complete a two-finger scroll gesture.
	v.remote.handleTwoFingerGesture(now, "begin", 400, 400, 90, 0, 0, false)
	now = now.Add(16 * time.Millisecond)
	v.remote.handleTwoFingerGesture(now, "move", 400, 420, 91, 0, 0, false)
	now = now.Add(16 * time.Millisecond)
	v.remote.handleTwoFingerGesture(now, "end", 400, 420, 91, 0, 0, false)

	// Immediately (only 16ms later, well inside old 180-300ms suppressUntil/blockUntil)
	// tap the fullscreen stage -> MUST register an immediate left click (NOT swallowed!).
	v.messages = nil
	stage := v.bounds("桌面画面")
	v.tap(stage.Center())
	gotClick := false
	for _, m := range v.messages {
		if m.Type == "mouse-click" && m.Button == "left" && m.Count == 1 {
			gotClick = true
		}
	}
	if !gotClick {
		t.Fatalf("expected immediate single-finger tap right after two-finger gesture to succeed without 180-300ms swallow, got %+v", v.messages)
	}
}

func TestAdaptiveGain(t *testing.T) {
	for speed := 1.; speed <= 1500; speed++ {
		if gain(speed) < gain(speed-1) || gain(speed)-gain(speed-1) > .003 {
			t.Fatal(speed)
		}
	}
	if gain(10)*5 >= 1 || gain(1200)*.75 < 1 {
		t.Fatal("slow precision or fast sweep")
	}
}

func TestScreenScale(t *testing.T) {
	for _, screen := range []point{{1920, 1080}, {2560, 1440}} {
		pad, record := setupPad()
		pad.size, pad.screen = point{315 + padEdgeWidth, 460}, screen
		now := time.Now()
		pad.press(point{}, now)
		for step := 1; step <= 12; step++ {
			now = now.Add(16 * time.Millisecond)
			pad.move(point{float64(step * 20), 0}, now)
		}
		pad.release(now, false)
		for pad.frame(now.Add(16 * time.Millisecond)) {
			now = now.Add(16 * time.Millisecond)
		}
		var travel float64
		for _, msg := range record.messages {
			travel += msg.DX
			if msg.DX > 400 || msg.DY != 0 {
				t.Fatal(msg)
			}
		}
		if travel < screen.x {
			t.Fatalf("travel %v on %v", travel, screen)
		}
	}
}

func TestPadAspect(t *testing.T) {
	swipe := func(width float64, delta point, duration time.Duration, steps int) (point, bool) {
		pad, record := setupPad()
		pad.size, pad.screen = point{width + padEdgeWidth, 460}, point{1920, 1080}
		now := time.Now()
		pad.press(point{}, now)
		stepDelta := point{delta.x / float64(steps), delta.y / float64(steps)}
		stepDur := duration / time.Duration(steps)
		pos := point{}
		for range steps {
			now = now.Add(stepDur)
			pos = point{pos.x + stepDelta.x, pos.y + stepDelta.y}
			pad.move(pos, now)
		}
		var total point
		for _, msg := range record.snapshot() {
			total.x += msg.DX
			total.y += msg.DY
		}
		total.x += pad.residual.x
		total.y += pad.residual.y
		pad.release(now, false)
		return total, pad.frame(now.Add(16 * time.Millisecond))
	}
	slow, coast := swipe(315, point{5, 5}, 250*time.Millisecond, 1)
	if coast || slow.x/slow.y < 1.1 || slow.x/slow.y > 1.25 {
		t.Fatal(slow, coast)
	}
	// Multi-frame horizontal sweep >= 28pt: narrow portrait pad boosts horizontal speed and coasts,
	// whereas wide landscape pad matches vertical speed and stays below coast threshold.
	narrow, narrowCoast := swipe(315, point{36, 0}, 64*time.Millisecond, 4)
	wide, wideCoast := swipe(800, point{36, 0}, 64*time.Millisecond, 4)
	vertical, _ := swipe(315, point{0, 36}, 64*time.Millisecond, 4)
	wideVertical, _ := swipe(800, point{0, 36}, 64*time.Millisecond, 4)
	if !narrowCoast || wideCoast || narrow.x < 2*wide.x || vertical != wideVertical || math.Abs(wide.x/vertical.y-1) > .03 {
		t.Fatal(narrow, wide, vertical, wideVertical, narrowCoast, wideCoast)
	}
}

func TestMoveAndCoastLimit(t *testing.T) {
	pad, record := setupPad()
	now := time.Now()
	pad.press(point{}, now)
	now = now.Add(5 * time.Millisecond)
	pad.move(point{300, -300}, now)
	pad.release(now, false)
	if pad.velocity.length() > coastMaxVelPxS+1e-6 {
		t.Fatalf("coast initial velocity %v exceeded safety cap %v", pad.velocity.length(), coastMaxVelPxS)
	}
	pad.frame(now.Add(16 * time.Millisecond))
	if len(record.messages) != 2 {
		t.Fatal(record.messages)
	}
	if length := math.Hypot(record.messages[0].DX, record.messages[0].DY); length > 400 || length < 398 {
		t.Fatalf("first move not clamped to 400: %+v", record.messages[0])
	}
	// Capped initial coast velocity keeps each 16ms coast frame smooth and bounded (never 400px fly-off).
	if length := math.Hypot(record.messages[1].DX, record.messages[1].DY); length <= 0 || length > 60 {
		t.Fatalf("coast frame out of safe range: %+v (len=%v)", record.messages[1], length)
	}
}

func TestResidual(t *testing.T) {
	pad, record := setupPad()
	for range 8 {
		pad.movePixels(point{.125, -.25})
	}
	if len(record.messages) != 2 || record.last().DX != 1 || record.last().DY != -1 || pad.residual != (point{}) {
		t.Fatal(record.messages)
	}
}

func TestMomentumBrake(t *testing.T) {
	pad, record := setupPad()
	now := time.Now()
	pad.press(point{}, now)
	now = now.Add(20 * time.Millisecond)
	pad.move(point{30, 10}, now)
	pad.release(now, false)
	if !pad.frame(now.Add(16*time.Millisecond)) || len(record.messages) != 2 {
		t.Fatal("no momentum")
	}
	pad.press(point{}, now)
	pad.release(now, false)
	pad.frame(now.Add(time.Second))
	if len(record.messages) != 2 || pad.velocity.length() != 0 {
		t.Fatal(record.messages)
	}
}

func TestDirections(t *testing.T) {
	pad, record := setupPad()
	pad.directions = true
	now := time.Now()
	for pos, name := range map[point]string{{200, 16}: "up", {200, 484}: "down", {48, 250}: "left", {352, 250}: "right"} {
		pad.press(pos, now)
		pad.release(now, false)
		if record.last().Key != name {
			t.Fatal(record.messages)
		}
	}
}

func TestDoubleTap(t *testing.T) {
	pad, record := setupPad()
	now := time.Now()
	for range 2 {
		pad.press(point{}, now)
		pad.release(now, false)
		now = now.Add(100 * time.Millisecond)
	}
	pad.frame(now.Add(time.Second))
	if len(record.messages) != 1 || record.last().Count != 2 {
		t.Fatal(record.messages)
	}
}

func TestDragCancellation(t *testing.T) {
	pad, record := setupPad()
	now := time.Now()
	pad.press(point{}, now)
	pad.release(now, false)
	pad.press(point{}, now)
	pad.frame(now.Add(180 * time.Millisecond))
	pad.move(point{20, 30}, now.Add(210*time.Millisecond))
	pad.release(now, true)
	if len(record.messages) != 3 || record.messages[0].Type != "mouse-down" || record.last().Type != "mouse-up" || pad.velocity.length() != 0 {
		t.Fatal(record.messages)
	}
}

func TestHoldSwitch(t *testing.T) {
	pad, record := setupPad()
	pad.apps = []application{{PID: 1, Active: true}, {PID: 2}, {PID: 3}}
	now := time.Now()
	pad.press(point{100, 200}, now)
	// Must not trigger before 360ms.
	pad.hold(now.Add(359 * time.Millisecond))
	if pad.switching {
		t.Fatal("triggered app switch before 360ms")
	}
	pad.move(point{192, 200}, now.Add(360*time.Millisecond))
	pad.release(now.Add(400*time.Millisecond), false)
	if record.last().Type != "activate-app" || record.last().PID != 3 || !slices.Equal(record.feedback, []string{"medium", "selection", "selection"}) {
		t.Fatal(record)
	}
}

func TestHoldSwitchFallbackUpwardCancel(t *testing.T) {
	pad, record := setupPad()
	pad.apps = []application{{PID: 1, Active: true}, {PID: 2}}
	now := time.Now()
	pad.press(point{100, 200}, now)
	pad.hold(now.Add(360 * time.Millisecond))
	pad.move(point{146, 200}, now.Add(380*time.Millisecond))
	if !pad.switching || pad.index != 1 || pad.SwitchDirection != 1 {
		t.Fatalf("unexpected switch state: switching=%v index=%d dir=%d", pad.switching, pad.index, pad.SwitchDirection)
	}
	// Slide up >= 56px cancels without sending activate-app.
	pad.move(point{146, 144}, now.Add(400*time.Millisecond))
	if !pad.SwitchCancelActive || pad.switching {
		t.Fatalf("expected cancel active after 56px upward slide: cancel=%v switching=%v", pad.SwitchCancelActive, pad.switching)
	}
	pad.release(now.Add(420*time.Millisecond), false)
	if len(record.snapshot()) != 0 {
		t.Fatalf("expected no activate-app after upward cancel, got %+v", record.snapshot())
	}
}

func TestSystemAppSwitcherGestureCoalesceKeepaliveAndCancel(t *testing.T) {
	t.Run("works with empty apps list, coalesces rapid steps, flushes before commit", func(t *testing.T) {
		pad, record := setupPad()
		pad.SystemSwitcherSupported = true
		pad.ensureSwitcher().keepaliveInterval = 2 * time.Second
		pad.ensureSwitcher().coalesceWindow = 32 * time.Millisecond
		now := time.Unix(10_000, 0)

		pad.press(point{100, 200}, now)
		pad.hold(now.Add(359 * time.Millisecond))
		if pad.SystemSwitcherActive || len(record.snapshot()) != 0 {
			t.Fatal("triggered system switcher before 360ms")
		}
		pad.hold(now.Add(360 * time.Millisecond))
		if !pad.SystemSwitcherActive || !pad.switching {
			t.Fatal("expected system switcher active at 360ms even with empty apps")
		}
		// First step sends immediately (0ms latency).
		t1 := now.Add(370 * time.Millisecond)
		pad.move(point{146, 200}, t1)
		if pad.SwitchDirection != 1 || pad.SwitchSteps != 1 {
			t.Fatalf("dir=%d steps=%d", pad.SwitchDirection, pad.SwitchSteps)
		}
		// Two rapid moves within 32ms coalesce into a single pending delta (+2 - 1 = +1), flushed on commit.
		pad.move(point{238, 200}, t1.Add(10*time.Millisecond))
		pad.move(point{192, 200}, t1.Add(20*time.Millisecond))
		if pad.SwitchDirection != -1 || pad.SwitchSteps != 2 {
			t.Fatalf("dir=%d steps=%d", pad.SwitchDirection, pad.SwitchSteps)
		}
		pad.release(t1.Add(25*time.Millisecond), false)
		if pad.SystemSwitcherActive || pad.switching {
			t.Fatal("expected inactive after release")
		}

		msgs := record.snapshot()
		want := []command{
			{Type: "app-switch", ID: 1, Seq: 1, Action: "begin"},
			{Type: "app-switch", ID: 1, Seq: 2, Action: "step", Delta: 1},
			{Type: "app-switch", ID: 1, Seq: 3, Action: "step", Delta: 1},
			{Type: "app-switch", ID: 1, Seq: 4, Action: "commit"},
		}
		if !slices.EqualFunc(msgs, want, func(a, b command) bool {
			return a.Type == b.Type && a.ID == b.ID && a.Seq == b.Seq && a.Action == b.Action && a.Delta == b.Delta
		}) {
			t.Fatalf("messages = %+v, want %+v", msgs, want)
		}
	})

	t.Run("independent keepalive goroutine ticks without ui.OnFrame", func(t *testing.T) {
		pad, record := setupPad()
		pad.SystemSwitcherSupported = true
		pad.ensureSwitcher().keepaliveInterval = 15 * time.Millisecond
		now := time.Now()

		pad.press(point{100, 200}, now)
		pad.hold(now.Add(360 * time.Millisecond))
		// Do NOT call pad.frame(); wait for at least 2 background keepalives.
		deadline := time.Now().Add(500 * time.Millisecond)
		for time.Now().Before(deadline) {
			keepalives := 0
			for _, m := range record.snapshot() {
				if m.Type == "app-switch" && m.Action == "keepalive" {
					keepalives++
				}
			}
			if keepalives >= 2 {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
		pad.release(now.Add(500*time.Millisecond), false)

		msgs := record.snapshot()
		keepalives := 0
		for i, m := range msgs {
			if m.Seq != uint32(i+1) {
				t.Fatalf("non-monotonic seq at index %d: %+v", i, msgs)
			}
			if m.Action == "keepalive" {
				keepalives++
			}
		}
		if keepalives < 2 || msgs[len(msgs)-1].Action != "commit" {
			t.Fatalf("expected >=2 keepalives and commit, got %+v", msgs)
		}
	})

	t.Run("upward slide >= 56px immediately stops keepalive and sends cancel", func(t *testing.T) {
		pad, record := setupPad()
		pad.SystemSwitcherSupported = true
		pad.ensureSwitcher().keepaliveInterval = 25 * time.Millisecond
		now := time.Now()

		pad.press(point{100, 200}, now)
		pad.hold(now.Add(360 * time.Millisecond))
		pad.move(point{100, 144}, now.Add(380*time.Millisecond))
		if !pad.SwitchCancelActive || pad.SystemSwitcherActive {
			t.Fatalf("expected immediate cancel on 56px up slide: cancel=%v active=%v", pad.SwitchCancelActive, pad.SystemSwitcherActive)
		}
		countAtCancel := len(record.snapshot())
		if last := record.last(); last.Type != "app-switch" || last.Action != "cancel" {
			t.Fatalf("expected immediate cancel wire command, got %+v", last)
		}
		// Keepalive must have stopped; no further messages should arrive during wait or on release.
		time.Sleep(60 * time.Millisecond)
		pad.move(point{220, 144}, now.Add(420*time.Millisecond))
		pad.release(now.Add(450*time.Millisecond), false)
		if len(record.snapshot()) != countAtCancel {
			t.Fatalf("unexpected commands after upward cancel: %+v", record.snapshot())
		}
	})

	t.Run("remote ended receipt stops keepalive and prevents commit on release", func(t *testing.T) {
		pad, record := setupPad()
		pad.SystemSwitcherSupported = true
		pad.ensureSwitcher().keepaliveInterval = 20 * time.Millisecond
		now := time.Now()

		pad.press(point{100, 200}, now)
		pad.hold(now.Add(360 * time.Millisecond))
		pad.handleSwitchState(1, "ended", "timeout")
		if pad.SystemSwitcherActive || pad.switching {
			t.Fatal("expected inactive after remote ended")
		}
		count := len(record.snapshot())
		time.Sleep(50 * time.Millisecond)
		pad.release(now.Add(450*time.Millisecond), false)
		if len(record.snapshot()) != count {
			t.Fatalf("unexpected messages after remote ended: %+v", record.snapshot())
		}
	})

	t.Run("system switcher initializes index to second MRU app and wraps cleanly with concurrent keepalive", func(t *testing.T) {
		pad, record := setupPad()
		pad.SystemSwitcherSupported = true
		pad.apps = []application{
			{PID: 1, Name: "Finder", Active: true},
			{PID: 2, Name: "Safari"},
			{PID: 3, Name: "Terminal"},
		}
		pad.ensureSwitcher().keepaliveInterval = 15 * time.Millisecond
		pad.ensureSwitcher().coalesceWindow = 10 * time.Millisecond
		now := time.Now()

		pad.press(point{100, 200}, now)
		pad.hold(now.Add(360 * time.Millisecond))
		if !pad.SystemSwitcherActive || pad.index != 1 {
			t.Fatalf("expected initial system switcher index=1 (Safari), got active=%v index=%d", pad.SystemSwitcherActive, pad.index)
		}
		// Wait briefly for keepalives, then swipe right twice (wrap to 0) and left once (back to 2).
		time.Sleep(35 * time.Millisecond)
		t1 := now.Add(400 * time.Millisecond)
		pad.move(point{146, 200}, t1)
		if pad.index != 2 {
			t.Fatalf("expected index=2 (Terminal) after +1 step, got %d", pad.index)
		}
		pad.move(point{192, 200}, t1.Add(20*time.Millisecond))
		if pad.index != 0 {
			t.Fatalf("expected index=0 (Finder) after wraparound, got %d", pad.index)
		}
		pad.move(point{146, 200}, t1.Add(40*time.Millisecond))
		if pad.index != 2 {
			t.Fatalf("expected index=2 (Terminal) after -1 step, got %d", pad.index)
		}
		pad.release(t1.Add(50*time.Millisecond), false)

		msgs := record.snapshot()
		if len(msgs) < 4 || msgs[0].Action != "begin" || msgs[len(msgs)-1].Action != "commit" {
			t.Fatalf("unexpected wire messages: %+v", msgs)
		}
		stepSum := 0
		for i, m := range msgs {
			if m.Seq != uint32(i+1) {
				t.Fatalf("non-monotonic seq at %d: %+v", i, msgs)
			}
			if m.Action == "step" {
				stepSum += m.Delta
			}
		}
		if stepSum != 1 {
			t.Fatalf("net step delta = %d, want 1 (msgs=%+v)", stepSum, msgs)
		}
	})
}

func TestScrollAndRightClick(t *testing.T) {
	pad, record := setupPad()
	now := time.Now()
	pad.press(point{380, 0}, now)
	pad.move(point{372, 30}, now.Add(20*time.Millisecond))
	pad.release(now, false)
	if record.last().Type != "s" || record.last().DX != 0 || math.Abs(record.last().DY) != 30 {
		t.Fatal(record.messages)
	}
	pad.twoFingers(point{3, -4}, false)
	if record.last().DX != 3 || record.last().DY != -4 {
		t.Fatal(record.messages)
	}
	pad.twoFingers(point{}, true)
	if record.last().Button != "right" {
		t.Fatal(record.messages)
	}
}

func TestEdgeScrollExpansionMomentumAndDirection(t *testing.T) {
	pad, record := setupPad()
	now := time.Now()
	if pad.visualEdgeWidth() != padEdgeWidth {
		t.Fatalf("resting edge width = %v, want %v", pad.visualEdgeWidth(), padEdgeWidth)
	}

	// Fast right-edge vertical scroll expands the strip smoothly and coasts after release.
	pad.press(point{388, 200}, now)
	now = now.Add(16 * time.Millisecond)
	pad.move(point{388, 224}, now)
	if !pad.edgeScrolling() {
		t.Fatal("expected edgeScrolling() to be true during right-edge drag")
	}
	if record.last().Type != "s" || record.last().DY != 24 {
		t.Fatalf("natural edge scroll got %+v", record.last())
	}
	y := 224.0
	for range 20 {
		now = now.Add(16 * time.Millisecond)
		y += 14
		pad.move(point{388, y}, now)
		pad.frame(now)
	}
	if pad.visualEdgeWidth() < padEdgeExpandedWidth-1 {
		t.Fatalf("expected expanded edge width near %v, got %v", padEdgeExpandedWidth, pad.visualEdgeWidth())
	}

	// Releasing right after fast scroll triggers decaying scroll momentum and contracts strip back to resting width.
	beforeRelease := len(record.messages)
	pad.release(now, false)
	if pad.edgeScrolling() {
		t.Fatal("edgeScrolling() must be false after release")
	}
	for range 30 {
		now = now.Add(16 * time.Millisecond)
		pad.frame(now)
	}
	if len(record.messages) <= beforeRelease {
		t.Fatalf("expected scroll momentum messages after release, total=%d before=%d", len(record.messages), beforeRelease)
	}
	if pad.visualEdgeWidth() != padEdgeWidth {
		t.Fatalf("expected edge width restored to %v, got %v", padEdgeWidth, pad.visualEdgeWidth())
	}

	// Inverted scroll preference reverses both right-edge and two-finger scroll directions.
	pad.invertScroll = true
	pad.press(point{388, 200}, now)
	now = now.Add(16 * time.Millisecond)
	pad.move(point{388, 220}, now)
	pad.release(now, false)
	if record.last().Type != "s" || record.last().DY != -20 {
		t.Fatalf("inverted edge scroll expected DY=-20, got %+v", record.last())
	}
	pad.twoFingers(point{3, -4}, false)
	if record.last().DX != -3 || record.last().DY != 4 {
		t.Fatalf("inverted two-finger scroll expected (-3, 4), got %+v", record.last())
	}

	// Swiping horizontally out of the right edge escapes edge-scroll into normal cursor move.
	pad.invertScroll = false
	pad.press(point{390, 200}, now)
	now = now.Add(16 * time.Millisecond)
	pad.move(point{360, 200}, now)
	pad.release(now, false)
	if pad.edge || record.last().Type != "m" || record.last().DX >= 0 {
		t.Fatalf("horizontal swipe from right edge must escape into cursor move, got edge=%v msg=%+v", pad.edge, record.last())
	}

	// Cardinal direction press highlights activeDir and release flashes flashDir (after coasting settles).
	pad.velocity = point{}
	pad.directions = true
	now = now.Add(2 * time.Second)
	usableW := pad.size.x - padEdgeWidth
	upPos := point{usableW / 2, 16}
	pad.press(upPos, now)
	if pad.activeDir != "up" {
		t.Fatalf("expected activeDir=up on press, got %q", pad.activeDir)
	}
	pad.release(now.Add(40*time.Millisecond), false)
	if pad.activeDir != "" || pad.flashDir != "up" || record.last().Key != "up" {
		t.Fatalf("expected flashDir=up and key=up on release, got active=%q flash=%q msg=%+v", pad.activeDir, pad.flashDir, record.last())
	}
}

func TestEdgeArrowCooldownAndBurst(t *testing.T) {
	pad, record := setupPad()
	now := time.Now()
	up := point{180, 16}
	tap := func(at time.Time) { pad.press(up, at); pad.release(at, false) }
	tap(now)
	pad.frame(now.Add(360 * time.Millisecond))
	if decodePreferences(nil).EdgeArrowsEnabled || record.last().Type != "mouse-click" {
		t.Fatal(record.messages)
	}
	pad.directions = true
	for _, pos := range []point{{15, 15}, {355, 485}, {180, 53}, {53, 250}, {380, 250}} {
		if pad.direction(pos) != "" {
			t.Fatal(pos)
		}
	}
	now = now.Add(time.Second)
	for range 3 {
		tap(now)
		if record.last().Key != "up" || pad.burstUntil != now.Add(1200*time.Millisecond) {
			t.Fatal(record.messages)
		}
		now = now.Add(100 * time.Millisecond)
	}
	pad.press(up, now)
	pad.move(point{188, 16}, now.Add(100*time.Millisecond))
	now = now.Add(200 * time.Millisecond)
	pad.release(now, false)
	if !pad.burstUntil.IsZero() {
		t.Fatal("swipe retained burst")
	}
	tap(now.Add(749 * time.Millisecond))
	if record.last().Key == "up" && len(record.messages) > 0 && pad.released.IsZero() {
		t.Fatal("cooldown tap should queue delayed left click, not arrow key", record.messages)
	}
	pad.frame(now.Add(749*time.Millisecond + doubleTapWindow + 10*time.Millisecond))
	if record.last().Type != "mouse-click" || record.last().Button != "left" {
		t.Fatal(record.messages)
	}
	tap(now.Add(1200 * time.Millisecond))
	if record.last().Key != "up" {
		t.Fatal(record.messages)
	}
}

func TestEdgeArrowInertiaAndBrake(t *testing.T) {
	for _, scroll := range []bool{false, true} {
		pad, record := setupPad()
		pad.directions = true
		now := time.Now()
		x, cooldown := 180., 750*time.Millisecond
		if scroll {
			x, cooldown = 390, 600*time.Millisecond
		}
		pad.press(point{x, 100}, now)
		now = now.Add(20 * time.Millisecond)
		pad.move(point{x, 180}, now)
		pad.release(now, false)
		if !pad.frame(now.Add(16 * time.Millisecond)) {
			t.Fatal("expected inertia")
		}
		now = now.Add(300 * time.Millisecond)
		pad.frame(now)
		if pad.coolUntil != now.Add(cooldown) {
			t.Fatal("cooldown did not restart after inertia", pad.coolUntil.Sub(now))
		}
		now = now.Add(time.Second)
		pad.velocity = point{500, 0}
		before := len(record.messages)
		pad.press(point{180, 16}, now)
		pad.release(now, false)
		if len(record.messages) != before || pad.coolUntil != now.Add(350*time.Millisecond) {
			t.Fatal("braking emitted a tap or wrong cooldown")
		}
	}
}

func TestEdgeArrowAfterDrag(t *testing.T) {
	pad, record := setupPad()
	pad.directions = true
	now := time.Now()
	center := point{180, 250}
	pad.press(center, now)
	pad.release(now, false)
	pad.press(center, now.Add(100*time.Millisecond))
	pad.move(point{180, 280}, now.Add(300*time.Millisecond))
	now = now.Add(500 * time.Millisecond)
	pad.release(now, false)
	if record.last().Type != "mouse-up" {
		t.Fatal(record.messages)
	}
	pad.press(point{180, 16}, now.Add(700*time.Millisecond))
	pad.release(now.Add(780*time.Millisecond), false)
	pad.frame(now.Add(780*time.Millisecond + doubleTapWindow + 10*time.Millisecond))
	if record.last().Type != "mouse-click" || record.last().Button != "left" {
		t.Fatal("tap began during drag cooldown", record.messages)
	}
}

func TestDoubleTapDragAfterLowSpeedGlideAndTolerance(t *testing.T) {
	t.Run("low speed residual glide does not block double tap drag", func(t *testing.T) {
		for _, scroll := range []bool{false, true} {
			pad, record := setupPad()
			now := time.Now()
			if scroll {
				pad.scrollVelocity = point{0, 80}
			} else {
				pad.velocity = point{85, 0}
			}
			center := point{180, 250}
			pad.press(center, now)
			if pad.braking {
				t.Fatal("low-speed residual glide (<120px/s) must not set braking")
			}
			pad.release(now.Add(40*time.Millisecond), false)
			if pad.released.IsZero() {
				t.Fatal("first tap after low-speed glide must arm double-tap window")
			}
			pad.press(center, now.Add(140*time.Millisecond))
			if !pad.second {
				t.Fatal("expected second tap armed for drag")
			}
			pad.move(point{180, 290}, now.Add(220*time.Millisecond))
			pad.release(now.Add(280*time.Millisecond), false)

			got := record.snapshot()
			if len(got) < 3 || got[0].Type != "mouse-down" || got[1].Type != "m" || got[len(got)-1].Type != "mouse-up" {
				t.Fatalf("expected mouse-down -> m -> mouse-up, got %+v", got)
			}
		}
	})

	t.Run("350ms and 36px double tap drag tolerance", func(t *testing.T) {
		pad, record := setupPad()
		now := time.Now()
		first := point{180, 250}
		// 32px drift and 330ms gap (within 36px / 350ms)
		second := point{212, 250}
		pad.press(first, now)
		pad.release(now.Add(30*time.Millisecond), false)
		pad.press(second, now.Add(360*time.Millisecond))
		if !pad.second {
			t.Fatal("expected double-tap recognized at 330ms / 32px")
		}
		pad.hold(now.Add(510 * time.Millisecond))
		if !pad.dragging {
			t.Fatal("expected hold on second tap to start dragging")
		}
		pad.move(point{240, 270}, now.Add(560*time.Millisecond))
		pad.release(now.Add(600*time.Millisecond), false)

		got := record.snapshot()
		if len(got) < 3 || got[0].Type != "mouse-down" || got[1].Type != "m" || got[len(got)-1].Type != "mouse-up" {
			t.Fatalf("expected mouse-down -> m -> mouse-up within tolerance, got %+v", got)
		}
	})

	t.Run("double tap drag inside direction zone during cooldown", func(t *testing.T) {
		pad, record := setupPad()
		pad.directions = true
		now := time.Now()
		// Swipe to trigger moveCooldown (pause briefly before release so no high-speed flick inertia remains).
		pad.press(point{180, 200}, now)
		pad.move(point{180, 220}, now.Add(40*time.Millisecond))
		pad.release(now.Add(130*time.Millisecond), false)
		record.mu.Lock()
		record.messages = nil
		record.mu.Unlock()

		// Double-tap & drag inside top arrow zone while cooling down.
		topZone := point{180, 16}
		pad.press(topZone, now.Add(200*time.Millisecond))
		pad.release(now.Add(240*time.Millisecond), false)
		if pad.released.IsZero() {
			t.Fatal("cooldown tap in direction zone must enter delayed double-tap window")
		}
		pad.press(point{184, 18}, now.Add(360*time.Millisecond))
		pad.move(point{184, 52}, now.Add(440*time.Millisecond))
		pad.release(now.Add(500*time.Millisecond), false)

		got := record.snapshot()
		if len(got) < 3 || got[0].Type != "mouse-down" || got[1].Type != "m" || got[len(got)-1].Type != "mouse-up" {
			t.Fatalf("expected mouse-down -> m -> mouse-up in direction cooldown zone, got %+v", got)
		}
	})

	t.Run("app switch state error resets pad without blocking next long press", func(t *testing.T) {
		pad, record := setupPad()
		pad.SystemSwitcherSupported = true
		now := time.Now()
		center := point{180, 250}
		pad.press(center, now)
		pad.hold(now.Add(appSwitchHoldDelay))
		if !pad.SystemSwitcherActive || !pad.switching {
			t.Fatal("expected active system switcher")
		}
		id := record.last().ID
		if !pad.handleSwitchState(id, "error", "busy") {
			t.Fatal("expected handleSwitchState to return true for active error")
		}
		if pad.SystemSwitcherActive || pad.switching || pad.SwitchCancelActive {
			t.Fatal("expected switcher state completely reset on error")
		}
		pad.release(now.Add(appSwitchHoldDelay+50*time.Millisecond), false)

		// Next long-press must work cleanly without getting stuck.
		next := now.Add(time.Second)
		pad.press(center, next)
		pad.hold(next.Add(appSwitchHoldDelay))
		if !pad.SystemSwitcherActive {
			t.Fatal("subsequent long-press must not be blocked after error reset")
		}
		pad.release(next.Add(appSwitchHoldDelay+50*time.Millisecond), false)
	})
}

func TestAntiFlyOff120HzMicroBrushAndSmoothing(t *testing.T) {
	t.Run("120Hz 6pt/5ms single-frame micro-brush stays calm and never coasts", func(t *testing.T) {
		pad, record := setupPad()
		pad.size, pad.screen = point{315 + padEdgeWidth, 460}, point{1920, 1080}
		now := time.Unix(70_000, 0)
		pad.press(point{160, 220}, now)
		now = now.Add(5 * time.Millisecond)
		pad.move(point{166, 220}, now)
		pad.release(now.Add(5*time.Millisecond), false)

		if pad.velocity.length() != 0 || pad.frame(now.Add(20*time.Millisecond)) {
			t.Fatalf("micro-brush must not enter inertial coasting: vel=%+v", pad.velocity)
		}
		var totalDX float64
		for _, m := range record.snapshot() {
			totalDX += m.DX
		}
		if totalDX > 12 {
			t.Fatalf("120Hz 6pt micro-brush jumped too far: totalDX=%v msgs=%+v", totalDX, record.snapshot())
		}
	})

	t.Run("short 18pt rapid 120Hz flick (<28pt travel) must not coast", func(t *testing.T) {
		pad, record := setupPad()
		pad.size, pad.screen = point{315 + padEdgeWidth, 460}, point{1920, 1080}
		now := time.Unix(71_000, 0)
		pad.press(point{100, 220}, now)
		for step := 1; step <= 3; step++ {
			now = now.Add(8 * time.Millisecond)
			pad.move(point{100 + float64(step*6), 220}, now)
		}
		countAtLift := len(record.snapshot())
		pad.release(now.Add(6*time.Millisecond), false)
		if pad.velocity.length() != 0 || pad.frame(now.Add(22*time.Millisecond)) {
			t.Fatalf("18pt short flick must not coast: vel=%+v travel=%v", pad.velocity, pad.travelDist)
		}
		if len(record.snapshot()) != countAtLift {
			t.Fatalf("unexpected coast moves emitted: before=%d after=%d", countAtLift, len(record.snapshot()))
		}
	})

	t.Run("fast >=28pt swipe paused >=50ms before lift does not coast", func(t *testing.T) {
		pad, _ := setupPad()
		pad.size, pad.screen = point{315 + padEdgeWidth, 460}, point{1920, 1080}
		now := time.Unix(72_000, 0)
		pad.press(point{60, 220}, now)
		for step := 1; step <= 4; step++ {
			now = now.Add(16 * time.Millisecond)
			pad.move(point{60 + float64(step*16), 220}, now)
		}
		pad.release(now.Add(55*time.Millisecond), false)
		if pad.velocity.length() != 0 {
			t.Fatalf("paused release must not coast: vel=%+v", pad.velocity)
		}
	})
}

func TestThreeFingerDragAndDragOptions(t *testing.T) {
	t.Run("three-finger drag emits mouse-down, smoothed move, mouse-up with zero inertia and mouse-action hook", func(t *testing.T) {
		pad, record := setupPad()
		mouseActions := 0
		pad.onMouseAction = func() { mouseActions++ }
		now := time.Unix(80_000, 0)

		pad.threeFingerDrag("begin", point{}, now)
		if !pad.threeFingerDragging || !pad.dragging {
			t.Fatal("expected threeFingerDragging and dragging active on begin")
		}
		if last := record.last(); last.Type != "mouse-down" || last.Button != "left" {
			t.Fatalf("expected mouse-down left on begin, got %+v", last)
		}
		if !slices.Contains(record.feedback, "medium") {
			t.Fatalf("expected medium haptic on begin, got %v", record.feedback)
		}

		for step := 1; step <= 4; step++ {
			now = now.Add(16 * time.Millisecond)
			pad.threeFingerDrag("move", point{18, 6}, now)
		}
		if pad.velocity.length() != 0 || pad.smoothVel.length() != 0 {
			t.Fatalf("three-finger drag must never accumulate coast velocity: vel=%+v smooth=%+v", pad.velocity, pad.smoothVel)
		}

		pad.threeFingerDrag("end", point{}, now.Add(8*time.Millisecond))
		if pad.threeFingerDragging || pad.dragging {
			t.Fatal("expected dragging flags cleared on end")
		}
		if last := record.last(); last.Type != "mouse-up" || last.Button != "left" {
			t.Fatalf("expected mouse-up left on end, got %+v", last)
		}
		if mouseActions != 1 {
			t.Fatalf("expected onMouseAction called once on end, got %d", mouseActions)
		}
		// No inertia after release.
		countAfterEnd := len(record.snapshot())
		pad.frame(now.Add(24 * time.Millisecond))
		if len(record.snapshot()) != countAfterEnd {
			t.Fatalf("three-finger drag end must not coast: %+v", record.snapshot())
		}
	})

	t.Run("disabling threeFingerDrag blocks begin and safely releases active drag", func(t *testing.T) {
		pad, record := setupPad()
		now := time.Unix(81_000, 0)

		pad.threeFingerDrag("begin", point{}, now)
		pad.threeFingerDrag("move", point{12, 0}, now.Add(16*time.Millisecond))
		// Runtime disable while dragging must immediately send mouse-up.
		pad.setDragOptions(false, true, now.Add(32*time.Millisecond))
		if pad.threeFingerDragging || pad.dragging {
			t.Fatal("disabling threeFingerDrag mid-drag must clear dragging state")
		}
		if last := record.last(); last.Type != "mouse-up" || last.Button != "left" {
			t.Fatalf("expected safety mouse-up when disabled mid-drag, got %+v", last)
		}

		// Subsequent begin/move is ignored while disabled.
		before := len(record.snapshot())
		pad.threeFingerDrag("begin", point{}, now.Add(500*time.Millisecond))
		pad.threeFingerDrag("move", point{20, 0}, now.Add(516*time.Millisecond))
		if pad.threeFingerDragging || len(record.snapshot()) != before {
			t.Fatalf("disabled threeFingerDrag must not trigger drag: active=%v msgs=%+v", pad.threeFingerDragging, record.snapshot())
		}
	})

	t.Run("disabling doubleTapDrag prevents drag on hold/move while preserving left double-click", func(t *testing.T) {
		pad, record := setupPad()
		now := time.Unix(82_000, 0)
		pad.setDragOptions(true, false, now)

		// Double-tap hold must NOT start drag.
		pad.press(point{160, 200}, now)
		pad.release(now.Add(40*time.Millisecond), false)
		pad.press(point{160, 200}, now.Add(120*time.Millisecond))
		pad.hold(now.Add(320 * time.Millisecond))
		if pad.dragging {
			t.Fatal("doubleTapDrag=false must not start drag on hold")
		}
		// Moving on second tap moves cursor normally without mouse-down.
		pad.move(point{190, 200}, now.Add(340*time.Millisecond))
		pad.release(now.Add(380*time.Millisecond), false)
		for _, m := range record.snapshot() {
			if m.Type == "mouse-down" || m.Type == "mouse-up" {
				t.Fatalf("doubleTapDrag=false must never send mouse-down/up, got %+v", record.snapshot())
			}
		}

		// Quick double-tap STILL emits mouse-click left count=2.
		record.mu.Lock()
		record.messages = nil
		record.mu.Unlock()
		t2 := now.Add(time.Second)
		pad.press(point{160, 200}, t2)
		pad.release(t2.Add(30*time.Millisecond), false)
		pad.press(point{161, 200}, t2.Add(110*time.Millisecond))
		pad.release(t2.Add(150*time.Millisecond), false)
		if got := record.snapshot(); len(got) != 1 || got[0].Type != "mouse-click" || got[0].Button != "left" || got[0].Count != 2 {
			t.Fatalf("doubleTapDrag=false must still allow left double-click, got %+v", got)
		}
	})

	t.Run("staggered landing: PointerPress -> synthetic cancel move -> PointerCancel -> threeFingerDrag begin/move/end has zero top-left jump", func(t *testing.T) {
		pad, record := setupPad()
		now := time.Unix(83_000, 0)

		// Finger 1 lands on pad; 15ms later native 3-finger recognizer cancels underlying touch.
		// Simulate MyGo fingers.cancel() emitting a synthetic PointerMove to (-12, -120) (window origin 0,0)
		// immediately before PointerCancel.
		pad.press(point{200, 260}, now)
		tCancel := now.Add(15 * time.Millisecond)
		pad.move(point{-12, -120}, tCancel)
		pad.move(point{-1e6, -1e6}, tCancel)
		pad.release(tCancel, true)

		if len(record.snapshot()) != 0 {
			t.Fatalf("synthetic cancel moves must not emit any top-left jump: %+v", record.snapshot())
		}
		if pad.down {
			t.Fatal("expected pad.down=false after PointerCancel")
		}

		// Native 3-finger begin arrives while pad.down==false; must cleanly send mouse-down(left).
		tBegin := tCancel.Add(2 * time.Millisecond)
		pad.residual = point{-0.7, -0.8}
		pad.threeFingerDrag("begin", point{}, tBegin)
		if !pad.threeFingerDragging || !pad.dragging {
			t.Fatal("expected threeFingerDragging active even when pad.down==false")
		}
		if pad.residual != (point{}) {
			t.Fatalf("expected residual cleared on begin, got %+v", pad.residual)
		}
		if got := record.snapshot(); len(got) != 1 || got[0].Type != "mouse-down" || got[0].Button != "left" {
			t.Fatalf("expected clean mouse-down(left) on begin, got %+v", got)
		}

		// Single-frame outlier jump > 80pt (e.g. touch set churn) must be ignored.
		pad.threeFingerDrag("move", point{-120, -95}, tBegin.Add(8*time.Millisecond))
		if len(record.snapshot()) != 1 {
			t.Fatalf("outlier >80pt three-finger step must be ignored, got %+v", record.snapshot())
		}

		// Normal rightward/downward drag emits positive m deltas, then end sends mouse-up(left).
		pad.threeFingerDrag("move", point{18, 10}, tBegin.Add(24*time.Millisecond))
		pad.threeFingerDrag("move", point{22, 12}, tBegin.Add(40*time.Millisecond))
		pad.threeFingerDrag("end", point{}, tBegin.Add(56*time.Millisecond))

		got := record.snapshot()
		if len(got) < 4 {
			t.Fatalf("expected mouse-down + moves + mouse-up, got %+v", got)
		}
		if got[0].Type != "mouse-down" || got[0].Button != "left" {
			t.Fatalf("first command must be mouse-down left, got %+v", got[0])
		}
		if got[len(got)-1].Type != "mouse-up" || got[len(got)-1].Button != "left" {
			t.Fatalf("last command must be mouse-up left, got %+v", got[len(got)-1])
		}
		for _, m := range got[1 : len(got)-1] {
			if m.Type != "m" || m.DX < 0 || m.DY < 0 {
				t.Fatalf("unexpected jump or non-move during rightward/downward drag: %+v", got)
			}
		}
	})

	t.Run("trailing PointerCancel arriving right after threeFingerDrag begin does not kill active drag", func(t *testing.T) {
		pad, record := setupPad()
		now := time.Unix(84_000, 0)

		pad.press(point{180, 240}, now)
		// threeFingerDrag begin arrives while pad.down==true.
		tBegin := now.Add(12 * time.Millisecond)
		pad.threeFingerDrag("begin", point{}, tBegin)
		if !pad.threeFingerDragging {
			t.Fatal("expected threeFingerDragging active")
		}
		// 5ms later the PointerCancel caused by cancelsTouchesInView arrives.
		pad.release(tBegin.Add(5*time.Millisecond), true)
		if !pad.threeFingerDragging || !pad.dragging {
			t.Fatal("trailing PointerCancel from cancelsTouchesInView must not abort three-finger drag")
		}
		// Drag continues normally and ends cleanly.
		pad.threeFingerDrag("move", point{20, 0}, tBegin.Add(20*time.Millisecond))
		pad.threeFingerDrag("end", point{}, tBegin.Add(36*time.Millisecond))

		got := record.snapshot()
		if len(got) != 3 || got[0].Type != "mouse-down" || got[1].Type != "m" || got[1].DX <= 0 || got[2].Type != "mouse-up" {
			t.Fatalf("expected mouse-down -> m(DX>0) -> mouse-up, got %+v", got)
		}
	})
}

func TestFullscreenPortraitEdgeScrollMomentumEscapeAndMirror(t *testing.T) {
	newFullscreenPad := func(edgeScroll, edgeLeft bool) (*pad, *recorder) {
		record := new(recorder)
		p := &pad{
			size:                 point{390, 520},
			screen:               point{1920, 1200},
			fullscreenCanvas:     true,
			fullscreenEdgeScroll: edgeScroll,
			fullscreenEdgeLeft:   edgeLeft,
			disallowHoldSwitcher: true,
			zoomScale:            1,
			edgeWidth:            padEdgeWidth,
			send:                 record.send,
			haptic:               record,
		}
		return p, record
	}

	t.Run("portrait right-edge vertical drag emits scroll with inertia and zero cursor move", func(t *testing.T) {
		p, rec := newFullscreenPad(true, false)
		now := time.Unix(90_000, 0)
		// Press inside right-edge 32pt strip (x = 374 > 390-32=358).
		p.press(point{374, 200}, now)
		if !p.edge {
			t.Fatal("expected press in portrait desktop right-edge zone to arm edge scroll")
		}
		y := 200.0
		for range 10 {
			now = now.Add(16 * time.Millisecond)
			y += 14
			p.move(point{374, y}, now)
			p.frame(now)
		}
		if !p.edgeScrolling() {
			t.Fatal("expected edgeScrolling() true during vertical drag")
		}
		for _, m := range rec.snapshot() {
			if m.Type != "s" || m.DY <= 0 {
				t.Fatalf("expected only positive scroll commands, got %+v", m)
			}
		}
		// Fast release produces decaying scroll momentum.
		before := len(rec.snapshot())
		p.release(now, false)
		for range 25 {
			now = now.Add(16 * time.Millisecond)
			p.frame(now)
		}
		if len(rec.snapshot()) <= before {
			t.Fatalf("expected scroll inertia after fast portrait edge flick: before=%d total=%d", before, len(rec.snapshot()))
		}
	})

	t.Run("horizontal swipe inward from right edge escapes into normal cursor move", func(t *testing.T) {
		p, rec := newFullscreenPad(true, false)
		now := time.Unix(91_000, 0)
		p.press(point{376, 200}, now)
		p.move(point{344, 202}, now.Add(16*time.Millisecond))
		p.release(now.Add(32*time.Millisecond), false)
		if p.edge {
			t.Fatal("horizontal swipe out of right edge must exit edge scroll")
		}
		if last := rec.last(); last.Type != "m" || last.DX >= 0 {
			t.Fatalf("expected leftward cursor move after escaping right edge, got %+v", last)
		}
	})

	t.Run("center drag moves cursor and double-tap near right edge still drags instead of edge scrolling", func(t *testing.T) {
		p, rec := newFullscreenPad(true, false)
		now := time.Unix(92_000, 0)
		// Center touch -> normal cursor move.
		p.press(point{180, 260}, now)
		if p.edge {
			t.Fatal("center touch must not arm edge scroll")
		}
		p.move(point{210, 260}, now.Add(16*time.Millisecond))
		p.release(now.Add(32*time.Millisecond), false)
		if rec.last().Type != "m" {
			t.Fatalf("expected cursor move in center, got %+v", rec.last())
		}

		// Double-tap-drag near right edge -> left-button drag, NOT edge scroll.
		rec.messages = nil
		t1 := now.Add(500 * time.Millisecond)
		p.press(point{372, 240}, t1)
		p.release(t1.Add(60*time.Millisecond), false)
		t2 := t1.Add(120 * time.Millisecond)
		p.press(point{372, 240}, t2)
		if p.edge {
			t.Fatal("second tap of double-tap near right edge must not arm edge scroll")
		}
		p.move(point{372, 264}, t2.Add(20*time.Millisecond))
		if !p.dragging {
			t.Fatal("expected double-tap-drag to engage dragging near right edge")
		}
		p.release(t2.Add(40*time.Millisecond), false)
	})

	t.Run("left-handed mirror moves edge scroll strip to left edge and landscape disables it", func(t *testing.T) {
		p, rec := newFullscreenPad(true, true)
		now := time.Unix(93_000, 0)
		p.press(point{16, 220}, now)
		if !p.edge {
			t.Fatal("left-handed mirror must arm edge scroll on left edge")
		}
		p.move(point{16, 248}, now.Add(16*time.Millisecond))
		p.release(now.Add(32*time.Millisecond), false)
		if rec.last().Type != "s" || rec.last().DY <= 0 {
			t.Fatalf("expected scroll from left edge in mirror mode, got %+v", rec.last())
		}

		// Landscape (fullscreenEdgeScroll=false) does not capture right edge as scroll.
		land, landRec := newFullscreenPad(false, false)
		land.press(point{378, 220}, now)
		if land.edge {
			t.Fatal("landscape desktop must not arm portrait edge scroll")
		}
		land.move(point{378, 248}, now.Add(16*time.Millisecond))
		land.release(now.Add(32*time.Millisecond), false)
		if landRec.last().Type != "m" {
			t.Fatalf("expected normal cursor move in landscape, got %+v", landRec.last())
		}
	})
}

func TestPortraitDesktopRightEdgeScrollParityWithTrackpad(t *testing.T) {
	newTrackpad := func(invert bool) (*pad, *recorder) {
		rec := new(recorder)
		return &pad{
			size:         point{390, 520},
			screen:       point{1920, 1200},
			invertScroll: invert,
			edgeWidth:    padEdgeWidth,
			send:         rec.send,
			haptic:       rec,
		}, rec
	}
	newDesktop := func(invert, left bool) (*pad, *recorder) {
		rec := new(recorder)
		return &pad{
			size:                 point{390, 520},
			screen:               point{1920, 1200},
			invertScroll:         invert,
			fullscreenCanvas:     true,
			fullscreenEdgeScroll: true,
			fullscreenEdgeLeft:   left,
			disallowHoldSwitcher: true,
			zoomScale:            1,
			edgeWidth:            padEdgeWidth,
			send:                 rec.send,
			haptic:               rec,
		}, rec
	}

	sumScroll := func(msgs []command) (total float64, moveCount int) {
		for _, m := range msgs {
			switch m.Type {
			case "s":
				total += m.DY
			case "m":
				moveCount++
			}
		}
		return total, moveCount
	}

	t.Run("1:1 parity on straight downward flick and 120Hz inertia", func(t *testing.T) {
		for _, dt := range []time.Duration{16 * time.Millisecond, 8 * time.Millisecond} {
			tp, tpRec := newTrackpad(false)
			dp, dpRec := newDesktop(false, false)
			now := time.Unix(95_000, 0)

			// Identical 100pt downward flick near the right edge.
			tp.press(point{378, 120}, now)
			dp.press(point{378, 120}, now)
			y := 120.0
			for range 10 {
				now = now.Add(dt)
				y += 10
				tp.move(point{378, y}, now)
				dp.move(point{378, y}, now)
				tp.frame(now)
				dp.frame(now)
			}
			tpDrag, tpMoves := sumScroll(tpRec.snapshot())
			dpDrag, dpMoves := sumScroll(dpRec.snapshot())
			if tpMoves != 0 || dpMoves != 0 {
				t.Fatalf("dt=%v expected zero cursor moves: tp=%d dp=%d", dt, tpMoves, dpMoves)
			}
			if tpDrag != 100 || dpDrag != tpDrag {
				t.Fatalf("dt=%v drag scroll mismatch: trackpad=%v desktop=%v want=100", dt, tpDrag, dpDrag)
			}

			tp.release(now, false)
			dp.release(now, false)
			for range 60 {
				now = now.Add(dt)
				tpMore := tp.frame(now)
				dpMore := dp.frame(now)
				if tpMore != dpMore {
					t.Fatalf("dt=%v frame continuation diverged: tp=%v dp=%v", dt, tpMore, dpMore)
				}
			}
			tpTotal, _ := sumScroll(tpRec.snapshot())
			dpTotal, _ := sumScroll(dpRec.snapshot())
			if tpTotal <= tpDrag {
				t.Fatalf("dt=%v expected scroll inertia after fast flick: drag=%v total=%v", dt, tpDrag, tpTotal)
			}
			if dpTotal != tpTotal {
				t.Fatalf("dt=%v inertia parity mismatch: trackpad=%v desktop=%v", dt, tpTotal, dpTotal)
			}
		}
	})

	t.Run("one-handed thumb arc and liftoff wobble stay locked with 1:1 parity", func(t *testing.T) {
		tp, tpRec := newTrackpad(false)
		dp, dpRec := newDesktop(false, false)
		now := time.Unix(96_000, 0)

		// Realistic right-thumb arc: initial inward contact roll (-2.5, +1.5)
		// that previously triggered fullscreenDeadzonePt=2.5 + |dx|>|dy| escape!
		steps := []point{
			{-2.5, 1.5},
			{-3.0, 3.0},
			{-2.5, 12.0},
			{-2.5, 14.0},
			{-2.0, 14.0},
			{-2.0, 14.0},
			{-1.5, 14.0},
			{-1.5, 14.0},
			{-1.0, 13.5},
			{-0.6, 0.0}, // 1-frame horizontal liftoff wobble right before finger up
		}

		pos := point{378, 140}
		tp.press(pos, now)
		dp.press(pos, now)
		for _, d := range steps {
			now = now.Add(8 * time.Millisecond)
			pos = point{pos.x + d.x, pos.y + d.y}
			tp.move(pos, now)
			dp.move(pos, now)
			tp.frame(now)
			dp.frame(now)
		}
		if !tp.edgeScrolling() || !dp.edgeScrolling() {
			t.Fatalf("expected both pads locked in edgeScrolling after thumb arc: tp=%v dp=%v", tp.edgeScrolling(), dp.edgeScrolling())
		}
		tpDrag, tpMoves := sumScroll(tpRec.snapshot())
		dpDrag, dpMoves := sumScroll(dpRec.snapshot())
		if tpMoves != 0 || dpMoves != 0 {
			t.Fatalf("thumb arc must never hijack into cursor move: tpMoves=%d dpMoves=%d", tpMoves, dpMoves)
		}
		if tpDrag != 100 || dpDrag != tpDrag {
			t.Fatalf("thumb arc drag scroll mismatch: trackpad=%v desktop=%v want=100", tpDrag, dpDrag)
		}

		tp.release(now, false)
		dp.release(now, false)
		for range 50 {
			now = now.Add(16 * time.Millisecond)
			tp.frame(now)
			dp.frame(now)
		}
		tpTotal, _ := sumScroll(tpRec.snapshot())
		dpTotal, _ := sumScroll(dpRec.snapshot())
		if dpTotal <= dpDrag {
			t.Fatalf("expected liftoff wobble not to kill inertia: drag=%v total=%v", dpDrag, dpTotal)
		}
		if dpTotal != tpTotal {
			t.Fatalf("thumb arc inertia mismatch: trackpad=%v desktop=%v", tpTotal, dpTotal)
		}
	})

	t.Run("comfortable 44pt hit zone, top-edge start, and outward bezel roll", func(t *testing.T) {
		dp, dpRec := newDesktop(false, false)
		now := time.Unix(97_000, 0)

		// Touch 40pt inside right edge (390-40=350, previously missed 32pt strip)
		// and near top edge (y=2, previously excluded by 8pt PadY).
		dp.press(point{350, 2}, now)
		if !dp.edge {
			t.Fatal("expected press at x=350 (40pt from right edge) and y=2 to arm portrait edge scroll")
		}
		// Thumb rolls outward (+5pt toward right bezel) before sliding down.
		now = now.Add(16 * time.Millisecond)
		dp.move(point{355, 3}, now)
		if !dp.edge {
			t.Fatal("outward bezel roll must not escape edge scroll")
		}
		now = now.Add(16 * time.Millisecond)
		dp.move(point{354, 18}, now)
		if !dp.edgeScrolling() {
			t.Fatal("expected edgeScrolling after downward movement following outward roll")
		}
		dp.release(now, false)
		total, moves := sumScroll(dpRec.snapshot())
		if moves != 0 || total != 16 {
			t.Fatalf("expected pure scroll total=16 with 0 moves, got total=%v moves=%d", total, moves)
		}
	})

	t.Run("slow 120Hz sub-pixel accumulation and inverted scroll parity", func(t *testing.T) {
		for _, invert := range []bool{false, true} {
			tp, tpRec := newTrackpad(invert)
			dp, dpRec := newDesktop(invert, false)
			now := time.Unix(98_000, 0)
			tp.press(point{378, 100}, now)
			dp.press(point{378, 100}, now)
			y := 100.0
			for range 25 {
				now = now.Add(8 * time.Millisecond)
				y += 0.4 // 25 * 0.4 = 10.0pt total; macOS rounds <0.5 to 0 without residual accumulation
				tp.move(point{378, y}, now)
				dp.move(point{378, y}, now)
			}
			tp.release(now, false)
			dp.release(now, false)

			want := 10.0
			if invert {
				want = -10.0
			}
			tpTotal, tpMoves := sumScroll(tpRec.snapshot())
			dpTotal, dpMoves := sumScroll(dpRec.snapshot())
			if tpMoves != 0 || dpMoves != 0 {
				t.Fatalf("invert=%v unexpected cursor moves: tp=%d dp=%d", invert, tpMoves, dpMoves)
			}
			if tpTotal != want || dpTotal != want {
				t.Fatalf("invert=%v sub-pixel scroll mismatch: trackpad=%v desktop=%v want=%v", invert, tpTotal, dpTotal, want)
			}
			for _, m := range dpRec.snapshot() {
				if m.Type == "s" && m.DY != math.Trunc(m.DY) {
					t.Fatalf("expected integer scroll pixels for macOS parity, got %+v", m)
				}
			}
		}
	})
}

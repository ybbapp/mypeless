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
	swipe := func(width float64, delta point, duration time.Duration) (point, bool) {
		pad, record := setupPad()
		pad.size, pad.screen = point{width + padEdgeWidth, 460}, point{1920, 1080}
		now := time.Now()
		pad.press(point{}, now)
		now = now.Add(duration)
		pad.move(delta, now)
		pixels := point{record.last().DX + pad.residual.x, record.last().DY + pad.residual.y}
		pad.release(now, false)
		return pixels, pad.frame(now.Add(16 * time.Millisecond))
	}
	slow, coast := swipe(315, point{5, 5}, 250*time.Millisecond)
	if coast || slow.x/slow.y < 1.1 || slow.x/slow.y > 1.25 {
		t.Fatal(slow, coast)
	}
	narrow, narrowCoast := swipe(315, point{8, 0}, 20*time.Millisecond)
	wide, wideCoast := swipe(800, point{8, 0}, 20*time.Millisecond)
	vertical, _ := swipe(315, point{0, 8}, 20*time.Millisecond)
	wideVertical, _ := swipe(800, point{0, 8}, 20*time.Millisecond)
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
	pad.frame(now.Add(16 * time.Millisecond))
	if len(record.messages) != 2 {
		t.Fatal(record.messages)
	}
	for _, msg := range record.messages {
		if length := math.Hypot(msg.DX, msg.DY); length > 400 || length < 398 {
			t.Fatal(msg)
		}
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

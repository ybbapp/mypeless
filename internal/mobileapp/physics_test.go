package mobileapp

import (
	"math"
	"slices"
	"testing"
	"time"
)

type recorder struct {
	messages []command
	feedback []string
}

func (record *recorder) Light()               { record.feedback = append(record.feedback, "light") }
func (record *recorder) Medium()              { record.feedback = append(record.feedback, "medium") }
func (record *recorder) Selection()           { record.feedback = append(record.feedback, "selection") }
func (record *recorder) Success()             { record.feedback = append(record.feedback, "success") }
func (record *recorder) send(message command) { record.messages = append(record.messages, message) }
func (record *recorder) last() command {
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
	now := time.Now()
	for pos, name := range map[point]string{{200, 98}: "up", {200, 402}: "down", {48, 250}: "left", {352, 250}: "right"} {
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
	pad.press(point{}, now)
	pad.move(point{90, 0}, now.Add(time.Second))
	pad.release(now, false)
	if record.last().PID != 3 || !slices.Equal(record.feedback, []string{"medium", "selection", "selection"}) {
		t.Fatal(record)
	}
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
	usableW := pad.size.x - padEdgeWidth
	upPos := point{usableW / 2, pad.size.y/2 - min(usableW, pad.size.y)*0.34}
	pad.press(upPos, now)
	if pad.activeDir != "up" {
		t.Fatalf("expected activeDir=up on press, got %q", pad.activeDir)
	}
	pad.release(now.Add(40*time.Millisecond), false)
	if pad.activeDir != "" || pad.flashDir != "up" || record.last().Key != "up" {
		t.Fatalf("expected flashDir=up and key=up on release, got active=%q flash=%q msg=%+v", pad.activeDir, pad.flashDir, record.last())
	}
}

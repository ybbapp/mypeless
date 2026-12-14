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
	pad, record := setupPad()
	now := time.Now()
	for _, width := range []float64{2000, 4000} {
		pad.screen.x = width
		pad.press(point{}, now)
		pad.move(point{300, 0}, now.Add(150*time.Millisecond))
		pad.release(now, true)
		if record.last().DX != width*1.2 {
			t.Fatal(record.messages)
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
	pad.move(point{330, 30}, now.Add(20*time.Millisecond))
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

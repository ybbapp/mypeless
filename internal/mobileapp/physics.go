package mobileapp

import (
	"math"
	"time"
)

type HapticDriver interface {
	Light()
	Medium()
	Selection()
	Success()
}

type point struct{ x, y float64 }

func (pos point) sub(other point) point { return point{pos.x - other.x, pos.y - other.y} }
func (pos point) length() float64       { return math.Hypot(pos.x, pos.y) }

const (
	// Let repeated swipes settle before interpreting a new touch as a direction.
	moveCooldown         = 750 * time.Millisecond
	scrollCooldown       = 600 * time.Millisecond
	brakeCooldown        = 350 * time.Millisecond
	arrowBurst           = 1200 * time.Millisecond
	padEdgeWidth         = 28
	padEdgeExpandedWidth = 72
)

type pad struct {
	size, screen, start, last, residual, velocity           point
	scrollVelocity                                          point
	effectiveSpeed                                          float64
	edgeWidth                                               float64
	directions, invertScroll                                bool
	coolUntil, burstUntil                                   time.Time
	down, moved, edge, second, dragging, switching, braking bool
	activeDir, flashDir                                     string
	pressed, movedAt, released, ticked, edgeTick            time.Time
	flashUntil, twoFingerScrollUntil                        time.Time
	tap                                                     point
	apps                                                    []application
	index, notch                                            int
	send                                                    func(command) bool
	haptic                                                  HapticDriver
}

func (pad *pad) edgeScrolling() bool { return pad.down && pad.edge && pad.moved }

func (pad *pad) scrollSign() float64 {
	if pad.invertScroll {
		return -1
	}
	return 1
}

func (pad *pad) visualEdgeWidth() float64 {
	if pad.edgeWidth < padEdgeWidth {
		return padEdgeWidth
	}
	return pad.edgeWidth
}

func smooth(speed, low, high float64) float64 {
	part := min(1, max(0, (speed-low)/(high-low)))
	return part * part * (3 - 2*part)
}

func gain(speed float64) float64 {
	return .065 + .135*smooth(speed, 0, 160) + .48*smooth(speed, 160, 540) + .92*smooth(speed, 540, 1200)
}

func (pad *pad) movePixels(delta point) {
	delta.x += pad.residual.x
	delta.y += pad.residual.y
	if magnitude := delta.length(); magnitude > 400 {
		delta = point{delta.x * 400 / magnitude, delta.y * 400 / magnitude}
	}
	whole := point{math.Trunc(delta.x), math.Trunc(delta.y)}
	pad.residual = delta.sub(whole)
	if whole != (point{}) {
		pad.send(command{Type: "m", DX: whole.x, DY: whole.y})
	}
}

func (pad *pad) press(pos point, now time.Time) {
	pad.braking = pad.velocity.length() > 0 || pad.scrollVelocity.length() > 0
	pad.velocity = point{}
	pad.scrollVelocity = point{}
	pad.effectiveSpeed = 0
	pad.second = !pad.released.IsZero() && now.Sub(pad.released) < 300*time.Millisecond && pos.sub(pad.tap).length() < 22
	if !pad.second {
		pad.flushTap()
	}
	pad.released = time.Time{}
	pad.down, pad.moved, pad.edge = true, false, pos.x > pad.size.x-padEdgeWidth
	pad.activeDir = ""
	if pad.directions && !pad.edge && !pad.second && !pad.braking && !now.Before(pad.coolUntil) {
		pad.activeDir = pad.direction(pos)
	}
	pad.start, pad.last, pad.pressed, pad.movedAt = pos, pos, now, now
}

func (pad *pad) startDrag() {
	pad.dragging = true
	pad.send(command{Type: "mouse-down", Button: "left"})
	pad.haptic.Medium()
}

func (pad *pad) hold(now time.Time) {
	if !pad.down || pad.moved || pad.switching || pad.dragging || pad.edge {
		return
	}
	if pad.second && now.Sub(pad.pressed) >= 140*time.Millisecond {
		pad.startDrag()
	} else if !pad.second && now.Sub(pad.pressed) >= 450*time.Millisecond && len(pad.apps) > 0 {
		pad.switching = true
		pad.index, pad.notch = 0, 0
		for index, app := range pad.apps {
			if app.Active {
				pad.index = index
			}
		}
		pad.haptic.Medium()
	}
}

func (pad *pad) move(pos point, now time.Time) {
	if !pad.down {
		return
	}
	pad.hold(now)
	travel := pos.sub(pad.start)
	if pad.switching {
		target := int(math.Round(travel.x / 44))
		for target != pad.notch {
			step := 1
			if target < pad.notch {
				step = -1
			}
			pad.notch += step
			pad.index = (pad.index + step + len(pad.apps)) % len(pad.apps)
			pad.haptic.Selection()
		}
		return
	}
	distance := travel.length()
	if distance >= 8 {
		pad.burstUntil = time.Time{}
	}
	if !pad.moved && (distance < 4 || (pad.activeDir != "" && distance < 6)) {
		return
	}
	pad.activeDir = ""
	if !pad.moved && pad.edge && math.Abs(travel.x) > math.Abs(travel.y) {
		// Swiping horizontally out of the right edge transitions smoothly into cursor move.
		pad.edge = false
	}
	if pad.second && !pad.dragging && !pad.edge {
		pad.startDrag()
	}
	delta := pos.sub(pad.last)
	seconds := max(.004, now.Sub(pad.movedAt).Seconds())
	pad.last, pad.movedAt, pad.moved = pos, now, true
	if pad.edge {
		sign := pad.scrollSign()
		dy := delta.y * sign
		if dy != 0 {
			pad.send(command{Type: "s", DY: dy})
		}
		pad.scrollVelocity = point{0, dy / seconds}
		return
	}
	width, height := max(1, pad.size.x-padEdgeWidth), max(1, pad.size.y)
	narrowness := min(1.65, max(1, height/width))
	pad.effectiveSpeed = math.Hypot(delta.x*narrowness, delta.y) / seconds
	densityX, densityY := pad.screen.x/width, max(1, pad.screen.y)/height
	mismatch := min(2.8, max(1, densityX/densityY))
	maxBoost := min(2.35, math.Pow(mismatch, .78))
	boost := 1 + (maxBoost-1)*(.18+.82*smooth(pad.effectiveSpeed, 45, 360))
	const referenceDensity = 1200.0 / 500
	factor := gain(pad.effectiveSpeed) * (.85*densityY + .15*referenceDensity)
	pixels := point{delta.x * factor * boost, delta.y * factor}
	pad.movePixels(pixels)
	pad.velocity = point{pixels.x / seconds, pixels.y / seconds}
}

func (pad *pad) coolArrows(now time.Time, duration time.Duration) {
	pad.burstUntil = time.Time{}
	pad.coolUntil = now.Add(duration)
}

func (pad *pad) direction(pos point) string {
	w, h := pad.size.x-padEdgeWidth, pad.size.y
	if h < 140 || pos.x < 0 || pos.y < 0 || pos.x > w || pos.y > h {
		return ""
	}
	if pos.x >= .22*w && pos.x <= .78*w {
		depth := min(.18*h, 52)
		if pos.y <= depth {
			return "up"
		}
		if h-pos.y <= depth {
			return "down"
		}
	}
	if pos.y >= .22*h && pos.y <= .78*h {
		depth := min(.18*w, 52)
		if pos.x <= depth {
			return "left"
		}
		if w-pos.x <= depth {
			return "right"
		}
	}
	return ""
}

func (pad *pad) release(now time.Time, cancel bool) {
	if !pad.down {
		return
	}
	pad.down = false
	switch {
	case pad.moved && pad.edge:
		pad.coolArrows(now, scrollCooldown)
	case pad.dragging || pad.switching || (pad.moved && !now.Before(pad.burstUntil)):
		pad.coolArrows(now, moveCooldown)
	case pad.braking:
		pad.coolArrows(now, brakeCooldown)
	}
	key := pad.activeDir
	pad.activeDir = ""
	switch {
	case pad.dragging:
		pad.send(command{Type: "mouse-up", Button: "left"})
	case cancel:
	case pad.switching:
		app := pad.apps[pad.index]
		pad.send(command{Type: "activate-app", PID: app.PID, BundleID: app.BundleID})
	case pad.moved && pad.edge:
		if now.Sub(pad.movedAt) < 70*time.Millisecond && math.Abs(pad.scrollVelocity.y) > 260 {
			pad.ticked = now
			return
		}
		pad.scrollVelocity = point{}
	case pad.moved:
		if !now.Before(pad.burstUntil) && now.Sub(pad.movedAt) < 70*time.Millisecond && pad.effectiveSpeed > 450 {
			pad.ticked = now
			return
		}
	case !pad.braking && now.Sub(pad.pressed) < 320*time.Millisecond:
		if key != "" && now.Sub(pad.pressed) < 240*time.Millisecond && pad.send(command{Type: "key", Key: key}) {
			pad.burstUntil = now.Add(arrowBurst)
			pad.haptic.Selection()
			pad.flashDir = key
			pad.flashUntil = now.Add(160 * time.Millisecond)
		} else if pad.second {
			pad.send(command{Type: "mouse-click", Button: "left", Count: 2})
			pad.haptic.Medium()
		} else if pad.directions && pad.pressed.Before(pad.coolUntil) && pad.direction(pad.start) != "" {
			pad.send(command{Type: "mouse-click", Button: "left", Count: 1})
			pad.haptic.Light()
		} else {
			pad.tap, pad.released = pad.start, now
			pad.haptic.Light()
		}
	}
	pad.velocity = point{}
	pad.scrollVelocity = point{}
	pad.dragging, pad.switching = false, false
}

func (pad *pad) twoFingers(delta point, tap bool) {
	pad.velocity = point{}
	pad.scrollVelocity = point{}
	pad.released = time.Time{}
	if tap {
		pad.send(command{Type: "mouse-click", Button: "right", Count: 1})
		pad.haptic.Medium()
	} else {
		sign := pad.scrollSign()
		pad.send(command{Type: "s", DX: delta.x * sign, DY: delta.y * sign})
	}
}

func (pad *pad) flushTap() {
	if !pad.released.IsZero() {
		pad.send(command{Type: "mouse-click", Button: "left", Count: 1})
		pad.released = time.Time{}
	}
}

func (pad *pad) stepEdgeWidth(now time.Time) bool {
	if pad.edgeWidth < padEdgeWidth {
		pad.edgeWidth = padEdgeWidth
	}
	target := float64(padEdgeWidth)
	if pad.edgeScrolling() {
		target = padEdgeExpandedWidth
	}
	if math.Abs(target-pad.edgeWidth) < 0.5 {
		pad.edgeWidth = target
		pad.edgeTick = time.Time{}
		return false
	}
	dt := 16 * time.Millisecond
	if !pad.edgeTick.IsZero() {
		dt = min(50*time.Millisecond, max(4*time.Millisecond, now.Sub(pad.edgeTick)))
	}
	pad.edgeTick = now
	alpha := 1 - math.Exp(-dt.Seconds()/0.055)
	pad.edgeWidth += (target - pad.edgeWidth) * alpha
	if math.Abs(target-pad.edgeWidth) < 0.5 {
		pad.edgeWidth = target
		pad.edgeTick = time.Time{}
		return false
	}
	return true
}

func (pad *pad) frame(now time.Time) bool {
	animatingEdge := pad.stepEdgeWidth(now)
	hudActive := false
	if pad.flashDir != "" {
		if now.Before(pad.flashUntil) {
			hudActive = true
		} else {
			pad.flashDir = ""
		}
	}
	if !pad.twoFingerScrollUntil.IsZero() {
		if now.Before(pad.twoFingerScrollUntil) {
			hudActive = true
		} else {
			pad.twoFingerScrollUntil = time.Time{}
		}
	}
	if !pad.released.IsZero() {
		if now.Sub(pad.released) < 300*time.Millisecond {
			return true
		}
		pad.flushTap()
	}
	if pad.down {
		pad.hold(now)
		return animatingEdge || hudActive || (!pad.moved && !pad.dragging && !pad.switching)
	}
	if pad.scrollVelocity.length() > 0 {
		seconds := now.Sub(pad.ticked).Seconds()
		if seconds > .15 || pad.scrollVelocity.length() < 18 {
			pad.scrollVelocity = point{}
			pad.coolArrows(now, scrollCooldown)
			return animatingEdge || hudActive
		}
		decay := math.Exp(-seconds * 9.5)
		dy := pad.scrollVelocity.y * (1 - decay) / 9.5
		if math.Abs(dy) >= 0.8 {
			pad.send(command{Type: "s", DY: math.Round(dy*100) / 100})
		}
		pad.scrollVelocity = point{pad.scrollVelocity.x * decay, pad.scrollVelocity.y * decay}
		pad.ticked = now
		return true
	}
	seconds := now.Sub(pad.ticked).Seconds()
	if seconds > .15 || pad.velocity.length() < 12 {
		if pad.velocity.length() > 0 {
			pad.coolArrows(now, moveCooldown)
		}
		pad.velocity = point{}
		return animatingEdge || hudActive
	}
	decay := math.Exp(-seconds * 14)
	pad.movePixels(point{pad.velocity.x * (1 - decay) / 14, pad.velocity.y * (1 - decay) / 14})
	pad.velocity = point{pad.velocity.x * decay, pad.velocity.y * decay}
	pad.ticked = now
	return true
}

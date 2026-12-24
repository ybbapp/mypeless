package hotkey

import (
	"sync"
	"sync/atomic"
	"time"
)

type MouseShakeDetector struct {
	Window               time.Duration
	MinReversals         int
	MinDistance          float64
	active               bool
	lastX                float64
	lastAt               time.Time
	direction, reversals int
	distance             float64
}

func (d *MouseShakeDetector) SetActive(active bool) {
	d.active = active
	if !active {
		d.reset()
	}
}
func (d *MouseShakeDetector) reset() {
	d.lastAt = time.Time{}
	d.direction = 0
	d.reversals = 0
	d.distance = 0
}
func (d *MouseShakeDetector) Move(x float64, at time.Time) bool {
	if !d.active {
		return false
	}
	window := d.Window
	if window <= 0 {
		window = 450 * time.Millisecond
	}
	minRev := d.MinReversals
	if minRev <= 0 {
		minRev = 3
	}
	minDist := d.MinDistance
	if minDist <= 0 {
		minDist = 240
	}
	if d.lastAt.IsZero() || at.Sub(d.lastAt) < 0 || at.Sub(d.lastAt) > window {
		d.lastX, d.lastAt = x, at
		d.direction, d.reversals, d.distance = 0, 0, 0
		return false
	}
	dx := x - d.lastX
	d.lastX, d.lastAt = x, at
	if dx == 0 || absShake(dx) > minDist {
		return false
	}
	dir := 1
	if dx < 0 {
		dir = -1
	}
	d.distance += absShake(dx)
	if d.direction != 0 && dir != d.direction {
		d.reversals++
	}
	d.direction = dir
	if d.reversals >= minRev && d.distance >= minDist {
		d.reset()
		d.lastX, d.lastAt = x, at
		return true
	}
	return false
}
func absShake(v float64) float64 {
	if v < 0 {
		return -v
	}
	return v
}

var (
	mouseShakeActive atomic.Bool
	mouseShakeMu     sync.Mutex
	mouseShakeDet    MouseShakeDetector
	mouseShakeFn     func()
	quickCaptureFn   func()
	lastShakeFiredAt time.Time
)

const mouseShakeCooldown = 800 * time.Millisecond

// SetMouseShakeActive enables or disables mouse shake and Option+double-click
// detection. When false, mouse events pass through with a single atomic load.
func SetMouseShakeActive(active bool) {
	mouseShakeActive.Store(active)
	mouseShakeMu.Lock()
	mouseShakeDet.SetActive(active)
	if !active {
		lastShakeFiredAt = time.Time{}
	}
	mouseShakeMu.Unlock()
}

// MouseShakeActive reports whether mouse shake detection is currently armed.
func MouseShakeActive() bool {
	return mouseShakeActive.Load()
}

// SetMouseShakeHandler registers the callback fired when a shake is detected
// during active recording.
func SetMouseShakeHandler(fn func()) {
	mouseShakeMu.Lock()
	mouseShakeFn = fn
	mouseShakeMu.Unlock()
}

// SetQuickCaptureHandler registers the callback fired on Option+double-click
// during active recording.
func SetQuickCaptureHandler(fn func()) {
	mouseShakeMu.Lock()
	quickCaptureFn = fn
	mouseShakeMu.Unlock()
}

// ProcessMouseMove feeds a mouse move event into the shake detector when armed.
// It returns true if a shake triggered.
func ProcessMouseMove(x float64, at time.Time) bool {
	if !mouseShakeActive.Load() {
		return false
	}
	mouseShakeMu.Lock()
	if !mouseShakeActive.Load() {
		mouseShakeMu.Unlock()
		return false
	}
	triggered := mouseShakeDet.Move(x, at)
	var fn func()
	if triggered {
		if !lastShakeFiredAt.IsZero() && at.Sub(lastShakeFiredAt) < mouseShakeCooldown {
			triggered = false
		} else {
			lastShakeFiredAt = at
			fn = mouseShakeFn
		}
	}
	mouseShakeMu.Unlock()
	if triggered && fn != nil {
		go fn()
	}
	return triggered
}

// ProcessOptionDoubleClick triggers the quick-capture handler when armed,
// Option is held, and clickState >= 2. It never consumes the click event.
func ProcessOptionDoubleClick(clickState int64, optionHeld bool) bool {
	if !mouseShakeActive.Load() || !optionHeld || clickState < 2 {
		return false
	}
	mouseShakeMu.Lock()
	fn := quickCaptureFn
	mouseShakeMu.Unlock()
	if fn != nil {
		go fn()
	}
	return fn != nil
}

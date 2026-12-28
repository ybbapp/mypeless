package hotkey

import (
	"math"
	"sync"
	"sync/atomic"
	"time"
)

const (
	defaultShakeWindow    = 420 * time.Millisecond
	defaultShakeMinStroke = 28.0
	defaultShakeMinRev    = 3
	defaultShakeMinDist   = 260.0
	defaultShakeMaxStep   = 400.0
	mouseShakeCooldown    = 500 * time.Millisecond
)

type shakeStroke struct {
	at   time.Time
	dist float64
}

// MouseShakeDetector detects deliberate rapid back-and-forth cursor shakes
// using a true 2D sliding time window and minimum per-stroke displacement.
type MouseShakeDetector struct {
	Window       time.Duration
	MinStroke    float64
	MinReversals int
	MinDistance  float64
	MaxStep      float64

	active bool
	lastX  float64
	lastY  float64
	lastAt time.Time

	hasDir bool
	dirX   float64
	dirY   float64

	swingX    float64
	swingY    float64
	swingDist float64

	revX    float64
	revY    float64
	revDist float64

	strokes      []shakeStroke
	initialDist  float64
	initialAt    time.Time
	hasInitialAt bool
}

func (d *MouseShakeDetector) SetActive(active bool) {
	d.active = active
	if !active {
		d.reset()
	}
}

func (d *MouseShakeDetector) reset() {
	d.lastAt = time.Time{}
	d.hasDir = false
	d.dirX, d.dirY = 0, 0
	d.swingX, d.swingY, d.swingDist = 0, 0, 0
	d.revX, d.revY, d.revDist = 0, 0, 0
	d.strokes = d.strokes[:0]
	d.initialDist = 0
	d.initialAt = time.Time{}
	d.hasInitialAt = false
}

// Move feeds a 1D horizontal mouse coordinate (legacy convenience wrapper).
func (d *MouseShakeDetector) Move(x float64, at time.Time) bool {
	return d.Move2D(x, 0, at)
}

// Move2D feeds a 2D mouse move sample into the sliding-window detector.
// It returns true when a deliberate shake gesture triggers.
func (d *MouseShakeDetector) Move2D(x, y float64, at time.Time) bool {
	if !d.active {
		return false
	}
	window := d.Window
	if window <= 0 {
		window = defaultShakeWindow
	}
	minStroke := d.MinStroke
	if minStroke <= 0 {
		minStroke = defaultShakeMinStroke
	}
	minRev := d.MinReversals
	if minRev <= 0 {
		minRev = defaultShakeMinRev
	}
	minDist := d.MinDistance
	if minDist <= 0 {
		minDist = defaultShakeMinDist
	}
	maxStep := d.MaxStep
	if maxStep <= 0 {
		maxStep = defaultShakeMaxStep
	}

	if d.lastAt.IsZero() || at.Sub(d.lastAt) < 0 || at.Sub(d.lastAt) > window {
		d.reset()
		d.lastX, d.lastY, d.lastAt = x, y, at
		return false
	}

	d.prune(at, window)

	dx := x - d.lastX
	dy := y - d.lastY
	d.lastX, d.lastY, d.lastAt = x, y, at

	step := math.Hypot(dx, dy)
	if step == 0 {
		return false
	}
	// Clamp extreme macOS acceleration spikes instead of dropping the frame.
	if step > maxStep {
		scale := maxStep / step
		dx *= scale
		dy *= scale
		step = maxStep
	}

	if !d.hasDir {
		d.swingX += dx
		d.swingY += dy
		d.swingDist += step
		mag := math.Hypot(d.swingX, d.swingY)
		if mag >= minStroke {
			d.hasDir = true
			d.dirX = d.swingX / mag
			d.dirY = d.swingY / mag
			d.initialDist = d.swingDist
			d.initialAt = at
			d.hasInitialAt = true
		}
		return false
	}

	dot := (dx*d.dirX + dy*d.dirY) / step
	if dot < -0.5 {
		// Moving meaningfully opposite (>120 deg) to the committed swing direction.
		d.revX += dx
		d.revY += dy
		d.revDist += step
		revMag := math.Hypot(d.revX, d.revY)
		if revMag >= minStroke {
			d.strokes = append(d.strokes, shakeStroke{at: at, dist: d.revDist})
			d.dirX = d.revX / revMag
			d.dirY = d.revY / revMag
			d.swingX = d.revX
			d.swingY = d.revY
			d.swingDist = d.revDist
			d.revX, d.revY, d.revDist = 0, 0, 0

			total := d.windowDistance(at, window)
			if len(d.strokes) >= minRev && total >= minDist {
				lx, ly := d.lastX, d.lastY
				d.reset()
				d.lastX, d.lastY, d.lastAt = lx, ly, at
				return true
			}
		}
		return false
	}

	if dot > 0.2 {
		// Continuing along the active swing direction: discard tiny back-tremors.
		d.revX, d.revY, d.revDist = 0, 0, 0
		d.swingX += dx
		d.swingY += dy
		d.swingDist += step
		if len(d.strokes) == 0 {
			d.initialDist = d.swingDist
			d.initialAt = at
		} else {
			d.strokes[len(d.strokes)-1].dist += step
		}
	}
	return false
}

func (d *MouseShakeDetector) prune(at time.Time, window time.Duration) {
	if d.hasInitialAt && at.Sub(d.initialAt) > window {
		d.initialDist = 0
		d.hasInitialAt = false
	}
	cut := 0
	for cut < len(d.strokes) && at.Sub(d.strokes[cut].at) > window {
		cut++
	}
	if cut > 0 {
		copy(d.strokes, d.strokes[cut:])
		d.strokes = d.strokes[:len(d.strokes)-cut]
	}
}

func (d *MouseShakeDetector) windowDistance(at time.Time, window time.Duration) float64 {
	total := 0.0
	if d.hasInitialAt && at.Sub(d.initialAt) <= window {
		total += d.initialDist
	}
	for _, s := range d.strokes {
		total += s.dist
	}
	return total
}

var (
	mouseShakeActive    atomic.Bool
	mouseShakeSuspended atomic.Bool
	mouseShakeMu        sync.Mutex
	mouseShakeDet       MouseShakeDetector
	mouseShakeFn        func()
	quickCaptureFn      func()
	shakeCooldownUntil  time.Time

	escInterceptorMu   sync.RWMutex
	visualSelectEscFn  func() bool
	swallowVisualEscUp atomic.Bool
)

// SetMouseShakeActive enables or disables mouse shake and Option+double-click
// detection. When false, mouse events pass through with a single atomic load.
func SetMouseShakeActive(active bool) {
	mouseShakeActive.Store(active)
	mouseShakeMu.Lock()
	mouseShakeDet.SetActive(active && !mouseShakeSuspended.Load())
	if !active {
		mouseShakeSuspended.Store(false)
		shakeCooldownUntil = time.Time{}
	}
	mouseShakeMu.Unlock()
}

// SetMouseShakeSuspended temporarily pauses shake detection while the visual
// selection overlay is open. Resuming clears the sliding window and applies a
// 500ms cooldown so closing the overlay never immediately re-triggers a shake.
func SetMouseShakeSuspended(suspended bool) {
	mouseShakeSuspended.Store(suspended)
	mouseShakeMu.Lock()
	if suspended {
		mouseShakeDet.reset()
		mouseShakeDet.SetActive(false)
	} else {
		mouseShakeDet.reset()
		mouseShakeDet.SetActive(mouseShakeActive.Load())
		shakeCooldownUntil = time.Now().Add(mouseShakeCooldown)
	}
	mouseShakeMu.Unlock()
}

// MouseShakeActive reports whether mouse shake detection is currently armed.
func MouseShakeActive() bool {
	return mouseShakeActive.Load()
}

// MouseShakeSuspended reports whether shake detection is temporarily suspended
// (for example, while the box-selection overlay is visible).
func MouseShakeSuspended() bool {
	return mouseShakeSuspended.Load()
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

// SetVisualSelectEscInterceptor registers a highest-priority callback invoked
// when Escape is pressed at the OS event tap. If the callback returns true,
// the Escape key event is swallowed and will NOT cancel an active recording.
func SetVisualSelectEscInterceptor(fn func() bool) {
	escInterceptorMu.Lock()
	visualSelectEscFn = fn
	if fn == nil {
		swallowVisualEscUp.Store(false)
	}
	escInterceptorMu.Unlock()
}

// handleVisualSelectEsc checks the highest-priority visual selection Escape
// interceptor before the normal hotkey matcher runs. It returns true when the
// key event must be swallowed.
func handleVisualSelectEsc(keyCode uint16, action keyAction) bool {
	if keyCode != escape {
		return false
	}
	if action == keyUp {
		return swallowVisualEscUp.CompareAndSwap(true, false)
	}
	if action != keyDown {
		return false
	}
	escInterceptorMu.RLock()
	fn := visualSelectEscFn
	escInterceptorMu.RUnlock()
	if fn == nil {
		return false
	}
	if fn() {
		swallowVisualEscUp.Store(true)
		return true
	}
	return false
}

// ProcessMouseMove feeds a 1D mouse move event into the shake detector when armed.
// It returns true if a shake triggered.
func ProcessMouseMove(x float64, at time.Time) bool {
	return ProcessMouseMove2D(x, 0, at)
}

// ProcessMouseMove2D feeds a 2D mouse move event into the shake detector when
// armed and not suspended. It returns true if a shake triggered.
func ProcessMouseMove2D(x, y float64, at time.Time) bool {
	if !mouseShakeActive.Load() || mouseShakeSuspended.Load() {
		return false
	}
	mouseShakeMu.Lock()
	if !mouseShakeActive.Load() || mouseShakeSuspended.Load() {
		mouseShakeMu.Unlock()
		return false
	}
	triggered := mouseShakeDet.Move2D(x, y, at)
	var fn func()
	if triggered {
		if !shakeCooldownUntil.IsZero() && at.Before(shakeCooldownUntil) {
			triggered = false
		} else {
			shakeCooldownUntil = at.Add(mouseShakeCooldown)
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
	if !mouseShakeActive.Load() || mouseShakeSuspended.Load() || !optionHeld || clickState < 2 {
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

package hotkey

import "time"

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

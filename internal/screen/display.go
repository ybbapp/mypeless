package screen

import (
	"math"
	"time"
)

type displayInfo struct {
	ID     uint32
	Bounds rect // global display coordinates (top-left origin, logical points)
}

func pointInRect(x, y float64, r rect) bool {
	return x >= r.X && x < r.X+r.Width && y >= r.Y && y < r.Y+r.Height
}

func distToRect(x, y float64, r rect) float64 {
	cx := min(r.X+r.Width, max(r.X, x))
	cy := min(r.Y+r.Height, max(r.Y, y))
	return math.Hypot(x-cx, y-cy)
}

// insetDepth reports how far inside r (in points) the point (x, y) lies.
func insetDepth(x, y float64, r rect) float64 {
	return min(min(x-r.X, r.X+r.Width-x), min(y-r.Y, r.Y+r.Height-y))
}

// displayForCursor returns the active display containing (x, y), falling back
// to the nearest display when the cursor sits on a boundary pixel.
func displayForCursor(displays []displayInfo, x, y float64, fallbackID uint32) (displayInfo, bool) {
	if len(displays) == 0 {
		return displayInfo{}, false
	}
	for _, d := range displays {
		if pointInRect(x, y, d.Bounds) {
			return d, true
		}
	}
	best := displays[0]
	bestDist := distToRect(x, y, best.Bounds)
	for _, d := range displays[1:] {
		dist := distToRect(x, y, d.Bounds)
		if dist < bestDist || (dist == bestDist && d.ID == fallbackID) {
			best, bestDist = d, dist
		}
	}
	return best, true
}

const (
	displaySwitchInsetPts = 4.0
	displaySwitchDwell    = 150 * time.Millisecond
)

// displayTracker adds light anti-flicker hysteresis when switching displays:
// deliberate sweeps (>= 4pt inside the new screen) switch immediately, while
// accidental 1-3pt border grazes wait 150ms before switching.
type displayTracker struct {
	currentID uint32
	pendingID uint32
	pendingAt time.Time
}

func (t *displayTracker) Reset(id uint32) {
	t.currentID = id
	t.pendingID = 0
	t.pendingAt = time.Time{}
}

func (t *displayTracker) Update(displays []displayInfo, cursorX, cursorY float64, now time.Time) (displayInfo, bool) {
	target, ok := displayForCursor(displays, cursorX, cursorY, t.currentID)
	if !ok {
		return displayInfo{}, false
	}
	if t.currentID == 0 {
		t.currentID = target.ID
		return target, false
	}
	if target.ID == t.currentID {
		t.pendingID = 0
		t.pendingAt = time.Time{}
		return target, false
	}
	// If the current display disappeared (unplugged), switch immediately.
	currentAlive := false
	for _, d := range displays {
		if d.ID == t.currentID {
			currentAlive = true
			break
		}
	}
	if !currentAlive || insetDepth(cursorX, cursorY, target.Bounds) >= displaySwitchInsetPts {
		t.Reset(target.ID)
		return target, true
	}
	if t.pendingID != target.ID {
		t.pendingID = target.ID
		t.pendingAt = now
		return displayInfo{}, false
	}
	if now.Sub(t.pendingAt) >= displaySwitchDwell {
		t.Reset(target.ID)
		return target, true
	}
	return displayInfo{}, false
}

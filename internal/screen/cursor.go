package screen

import (
	"math"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
)

const (
	defaultCursorEmitInterval       = 16 * time.Millisecond // ~60 Hz max (matches video/UI cadence)
	defaultCursorShapeDebounce      = 25 * time.Millisecond
	defaultCursorShapeStableSamples = 2
	cursorPosEpsilon                = 0.0004
)

// normalizeCursorPos maps a global CoreGraphics pointer coordinate into
// normalized [0, 1] display space, reporting whether the cursor lies inside
// displayBounds.
func normalizeCursorPos(globalX, globalY float64, displayBounds rect) (nx, ny float64, visible bool) {
	if displayBounds.Width <= 0 || displayBounds.Height <= 0 {
		return 0, 0, false
	}
	rawX := (globalX - displayBounds.X) / displayBounds.Width
	rawY := (globalY - displayBounds.Y) / displayBounds.Height
	visible = rawX >= 0 && rawX <= 1 && rawY >= 0 && rawY <= 1
	nx = min(1, max(0, rawX))
	ny = min(1, max(0, rawY))
	return nx, ny, visible
}

// normalizedLens converts a pixel-space lensLayout into normalized [0, 1]
// source (capture) and destination (output) coordinates.
func normalizedLens(layout lensLayout, capW, capH, outW, outH int) *domain.ScreenCursorLens {
	if !layout.Active || capW <= 0 || capH <= 0 || outW <= 0 || outH <= 0 {
		return nil
	}
	cw, ch := float64(capW), float64(capH)
	ow, oh := float64(outW), float64(outH)
	return &domain.ScreenCursorLens{
		SrcX: layout.Source.X / cw,
		SrcY: layout.Source.Y / ch,
		SrcW: layout.Source.Width / cw,
		SrcH: layout.Source.Height / ch,
		DstX: layout.Dest.X / ow,
		DstY: layout.Dest.Y / oh,
		DstW: layout.Dest.Width / ow,
		DstH: layout.Dest.Height / oh,
	}
}

func cloneCursorLens(l *domain.ScreenCursorLens) *domain.ScreenCursorLens {
	if l == nil {
		return nil
	}
	cp := *l
	return &cp
}

func sameLens(a, b *domain.ScreenCursorLens) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	return math.Abs(a.SrcX-b.SrcX) < cursorPosEpsilon &&
		math.Abs(a.SrcY-b.SrcY) < cursorPosEpsilon &&
		math.Abs(a.SrcW-b.SrcW) < cursorPosEpsilon &&
		math.Abs(a.SrcH-b.SrcH) < cursorPosEpsilon &&
		math.Abs(a.DstX-b.DstX) < cursorPosEpsilon &&
		math.Abs(a.DstY-b.DstY) < cursorPosEpsilon &&
		math.Abs(a.DstW-b.DstW) < cursorPosEpsilon &&
		math.Abs(a.DstH-b.DstH) < cursorPosEpsilon
}

// cursorEmitter throttles and deduplicates separated cursor updates so the
// control DataChannel stays quiet when the pointer is idle while still delivering
// immediate visibility/display transitions and debounced shape changes.
type cursorEmitter struct {
	minInterval        time.Duration
	shapeDebounce      time.Duration
	shapeStableSamples int

	hasLast bool
	last    domain.ScreenCursorState
	lastAt  time.Time

	hasPendingShape bool
	pendingShape    domain.ScreenCursorShape
	pendingSince    time.Time
	pendingCount    int
}

func (e *cursorEmitter) reset() {
	e.hasLast = false
	e.last = domain.ScreenCursorState{}
	e.lastAt = time.Time{}
	e.clearPendingShape()
}

func (e *cursorEmitter) clearPendingShape() {
	e.hasPendingShape = false
	e.pendingShape = ""
	e.pendingSince = time.Time{}
	e.pendingCount = 0
}

func (e *cursorEmitter) debounceShape(raw domain.ScreenCursorShape, now time.Time) domain.ScreenCursorShape {
	if raw == e.last.Shape {
		e.clearPendingShape()
		return e.last.Shape
	}
	debounce := e.shapeDebounce
	if debounce <= 0 {
		debounce = defaultCursorShapeDebounce
	}
	minSamples := e.shapeStableSamples
	if minSamples <= 0 {
		minSamples = defaultCursorShapeStableSamples
	}
	if !e.hasPendingShape || e.pendingShape != raw {
		e.hasPendingShape = true
		e.pendingShape = raw
		e.pendingSince = now
		e.pendingCount = 1
	} else {
		e.pendingCount++
	}
	if e.pendingCount >= minSamples && now.Sub(e.pendingSince) >= debounce {
		e.clearPendingShape()
		return raw
	}
	return e.last.Shape
}

func (e *cursorEmitter) shouldEmit(next domain.ScreenCursorState, now time.Time) bool {
	next.Shape = domain.NormalizeScreenCursorShape(next.Shape)
	next.Lens = cloneCursorLens(next.Lens)
	if !e.hasLast {
		e.hasLast = true
		e.last = next
		e.lastAt = now
		e.clearPendingShape()
		return true
	}
	// Debounce transient shape oscillations; Visible, DisplayID, and Lens stay 0ms immediate.
	next.Shape = e.debounceShape(next.Shape, now)

	stateChanged := next.DisplayID != e.last.DisplayID ||
		next.Visible != e.last.Visible ||
		next.Shape != e.last.Shape ||
		!sameLens(next.Lens, e.last.Lens)
	posChanged := math.Abs(next.X-e.last.X) >= cursorPosEpsilon ||
		math.Abs(next.Y-e.last.Y) >= cursorPosEpsilon

	if !stateChanged && !posChanged {
		return false
	}
	interval := e.minInterval
	if interval <= 0 {
		interval = defaultCursorEmitInterval
	}
	// Always flush discrete transitions immediately; throttle pure motion.
	if !stateChanged && now.Sub(e.lastAt) < interval {
		return false
	}
	e.last = next
	e.lastAt = now
	return true
}

// preserveStreamStatus copies session-scoped stream flags onto a freshly
// computed adaptive status so tier switches and display changes never clear
// CursorSep while SCStream still hides the hardware cursor.
func preserveStreamStatus(next, prev domain.ScreenStreamStatus, cursorSep bool) domain.ScreenStreamStatus {
	next.Zoom = prev.Zoom
	next.FollowCursor = prev.FollowCursor
	next.CursorSep = cursorSep
	if len(next.Displays) == 0 && len(prev.Displays) > 0 {
		next.Displays = prev.Displays
	}
	return next
}

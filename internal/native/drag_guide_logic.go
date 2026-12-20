package native

import (
	"math"

	"github.com/ybbapp/mypeless/internal/domain"
)

const (
	dragGuideDefaultWidth  = 460.0
	dragGuideMinWidth      = 360.0
	dragGuideMaxWidth      = 560.0
	dragGuideDefaultHeight = 126.0
	dragGuideSidebarOffset = 230.0
	dragGuideOverlapY      = 8.0
	dragGuideScreenMargin  = 12.0
	dragGuideFallbackBot   = 72.0
	dragGuideMinWinW       = 320.0
	dragGuideMinWinH       = 240.0
)

// DragGuideRect is a rectangle in points (X, Y, W, H).
type DragGuideRect struct {
	X, Y, W, H float64
}

func (r DragGuideRect) maxX() float64 { return r.X + r.W }
func (r DragGuideRect) maxY() float64 { return r.Y + r.H }
func (r DragGuideRect) area() float64 {
	if r.W <= 0 || r.H <= 0 {
		return 0
	}
	return r.W * r.H
}

// DragGuideWindow describes an onscreen window returned by CGWindowListCopyWindowInfo.
type DragGuideWindow struct {
	Layer  int
	Alpha  float64
	Bounds DragGuideRect
}

// DragGuideState identifies the current phase of the floating drag guide.
type DragGuideState int

const (
	DragGuidePending DragGuideState = iota
	DragGuideDragging
	DragGuideGranted
	DragGuideFallback
)

func (s DragGuideState) String() string {
	switch s {
	case DragGuidePending:
		return "pending"
	case DragGuideDragging:
		return "dragging"
	case DragGuideGranted:
		return "granted"
	case DragGuideFallback:
		return "fallback"
	default:
		return "unknown"
	}
}

// DragGuideEvent drives transitions on DragGuideStateMachine.
type DragGuideEvent int

const (
	DragGuideEventWindowFound DragGuideEvent = iota
	DragGuideEventWindowLost
	DragGuideEventDragStart
	DragGuideEventDragEnd
	DragGuideEventGrant
)

// DragGuideStateMachine tracks pending, dragging, granted, and fallback states.
type DragGuideStateMachine struct {
	state     DragGuideState
	hasWindow bool
}

// NewDragGuideStateMachine creates a state machine starting in pending when a
// target System Settings window is visible, or fallback otherwise.
func NewDragGuideStateMachine(hasWindow bool) *DragGuideStateMachine {
	initial := DragGuideFallback
	if hasWindow {
		initial = DragGuidePending
	}
	return &DragGuideStateMachine{
		state:     initial,
		hasWindow: hasWindow,
	}
}

// State returns the current state.
func (m *DragGuideStateMachine) State() DragGuideState {
	if m == nil {
		return DragGuideFallback
	}
	return m.state
}

// HasWindow reports whether a System Settings window is currently tracked.
func (m *DragGuideStateMachine) HasWindow() bool {
	if m == nil {
		return false
	}
	return m.hasWindow
}

// Transition applies ev and returns the resulting state.
func (m *DragGuideStateMachine) Transition(ev DragGuideEvent) DragGuideState {
	if m == nil {
		return DragGuideFallback
	}
	if m.state == DragGuideGranted {
		return DragGuideGranted
	}
	switch ev {
	case DragGuideEventGrant:
		m.state = DragGuideGranted
	case DragGuideEventWindowFound:
		m.hasWindow = true
		if m.state == DragGuideFallback {
			m.state = DragGuidePending
		}
	case DragGuideEventWindowLost:
		m.hasWindow = false
		if m.state == DragGuidePending {
			m.state = DragGuideFallback
		}
	case DragGuideEventDragStart:
		if m.state == DragGuidePending || m.state == DragGuideFallback {
			m.state = DragGuideDragging
		}
	case DragGuideEventDragEnd:
		if m.state == DragGuideDragging {
			if m.hasWindow {
				m.state = DragGuidePending
			} else {
				m.state = DragGuideFallback
			}
		}
	}
	return m.state
}

// ShouldIgnoreMouse reports whether the floating panel should pass mouse events
// through to System Settings underneath.
func (m *DragGuideStateMachine) ShouldIgnoreMouse() bool {
	return m != nil && m.state == DragGuideDragging
}

// ShouldAnimateArrow reports whether the upward guide arrow should breathe.
func (m *DragGuideStateMachine) ShouldAnimateArrow() bool {
	return m != nil && (m.state == DragGuidePending || m.state == DragGuideFallback)
}

// CanDrag reports whether dragging the app card is allowed.
func (m *DragGuideStateMachine) CanDrag() bool {
	return m != nil && m.state != DragGuideGranted
}

// PermissionDragGuideOptions configures the floating drag-to-authorize panel.
type PermissionDragGuideOptions struct {
	Permission     domain.Permission
	AppPath        string
	AppName        string
	Title          string
	Hint           string
	GrantedTitle   string
	BackLabel      string
	FallbackLabel  string
	HighlightTerms []string
	OnGranted      func()
	OnOpenSettings func() error
	CheckGranted   func() bool
}

// flipRect converts a CGWindowList rect (origin at primary screen top-left,
// Y growing downward) into AppKit coordinates (origin at primary screen
// bottom-left, Y growing upward) using the primary screen's full height.
func flipRect(cg DragGuideRect, mainScreenHeight float64) DragGuideRect {
	return DragGuideRect{
		X: cg.X,
		Y: mainScreenHeight - cg.Y - cg.H,
		W: cg.W,
		H: cg.H,
	}
}

func rectIntersectionArea(a, b DragGuideRect) float64 {
	left := math.Max(a.X, b.X)
	right := math.Min(a.maxX(), b.maxX())
	bottom := math.Max(a.Y, b.Y)
	top := math.Min(a.maxY(), b.maxY())
	if right <= left || top <= bottom {
		return 0
	}
	return (right - left) * (top - bottom)
}

// screenOf returns the visible screen frame with the largest overlap area with r.
// If r does not overlap any screen, the first visible frame (primary screen) is returned.
func screenOf(r DragGuideRect, visible []DragGuideRect) DragGuideRect {
	if len(visible) == 0 {
		return DragGuideRect{}
	}
	best := visible[0]
	bestArea := rectIntersectionArea(r, best)
	for _, s := range visible[1:] {
		if a := rectIntersectionArea(r, s); a > bestArea {
			best = s
			bestArea = a
		}
	}
	return best
}

// mainSettingsWindow selects the largest visible top-level window matching
// layer == 0, alpha > 0, width > 320, and height > 240.
func mainSettingsWindow(windows []DragGuideWindow) (DragGuideRect, bool) {
	var best DragGuideRect
	var bestArea float64
	found := false
	for _, w := range windows {
		if w.Layer != 0 || w.Alpha <= 0 || w.Bounds.W <= dragGuideMinWinW || w.Bounds.H <= dragGuideMinWinH {
			continue
		}
		if a := w.Bounds.area(); !found || a > bestArea {
			best = w.Bounds
			bestArea = a
			found = true
		}
	}
	return best, found
}

// dragGuideWidth computes the panel width, aligned to the System Settings
// content area when visible and clamped to [360, 560] and the screen margins.
func dragGuideWidth(settings DragGuideRect, screen DragGuideRect, hasSettings bool) float64 {
	w := dragGuideDefaultWidth
	if hasSettings {
		contentW := settings.W - dragGuideSidebarOffset
		w = clampFloat(contentW, dragGuideMinWidth, dragGuideMaxWidth)
	}
	if screen.W > 0 {
		maxAvail := screen.W - 2*dragGuideScreenMargin
		if maxAvail > 0 && w > maxAvail {
			w = maxAvail
		}
	}
	return w
}

// dragGuideFrame computes the panel's AppKit frame. When hasSettings is true it
// centers on the content area (skipping the 230pt sidebar) and overlaps the
// System Settings bottom edge upward by 8pt; otherwise it falls back to the
// horizontal center of screen, 72pt above its bottom edge. All results are
// clamped within screen's 12pt safe margin when screen has positive dimensions.
func dragGuideFrame(settings DragGuideRect, hasSettings bool, screen DragGuideRect, height float64) DragGuideRect {
	if height <= 0 {
		height = dragGuideDefaultHeight
	}
	w := dragGuideWidth(settings, screen, hasSettings)
	var x, y float64
	if hasSettings {
		contentX := settings.X + dragGuideSidebarOffset
		contentW := settings.W - dragGuideSidebarOffset
		x = contentX + (contentW-w)/2
		y = settings.Y - height + dragGuideOverlapY
	} else {
		x = screen.X + (screen.W-w)/2
		y = screen.Y + dragGuideFallbackBot
	}
	if screen.W > 0 {
		minX := screen.X + dragGuideScreenMargin
		maxX := screen.maxX() - dragGuideScreenMargin - w
		if maxX < minX {
			x = minX
		} else {
			x = clampFloat(x, minX, maxX)
		}
	}
	if screen.H > 0 {
		minY := screen.Y + dragGuideScreenMargin
		maxY := screen.maxY() - dragGuideScreenMargin - height
		if maxY < minY {
			y = minY
		} else {
			y = clampFloat(y, minY, maxY)
		}
	}
	return DragGuideRect{X: x, Y: y, W: w, H: height}
}

func clampFloat(v, minV, maxV float64) float64 {
	if v < minV {
		return minV
	}
	if v > maxV {
		return maxV
	}
	return v
}

package mobileapp

import (
	"fmt"
	"math"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/i18n"
)

const (
	vpadMoveThresholdPt     = 5.0
	vpadHoldThreshold       = 90 * time.Millisecond
	vpadFadeInDuration      = 120 * time.Millisecond
	vpadLingerDuration      = 750 * time.Millisecond
	vpadFadeOutDuration     = 260 * time.Millisecond
	vpadReanchorDistancePt  = 40.0
	vpadMinStageW           = 180.0
	vpadMinStageH           = 120.0
	vpadEdgeGlideBandPt     = 22.0
	vpadEdgeGlideMinAlpha   = 0.50
	vpadEdgeGlideMinSpeed   = 220.0
	vpadEdgeGlideMaxSpeed   = 900.0
	vpadEdgeGlideHeightFrac = 0.42
	vpadCursorInsetPt       = 14.0
	vpadCursorDotRadiusPt   = 2.5
	vpadCursorHaloRadiusPt  = 5.0
	vpadIntroMaxMoves       = 2
	vpadIntroMaxAge         = 10 * time.Second
)

type virtualTrackpadPhase int

const (
	vpadIdle virtualTrackpadPhase = iota
	vpadArmed
	vpadVisible
	vpadLinger
	vpadFading
)

type virtualTrackpadMode int

const (
	vpadModePointer virtualTrackpadMode = iota
	vpadModeDrag
	vpadModeScroll
	vpadModePinch
)

// virtualTrackpadState manages the ephemeral full-screen virtual trackpad
// overlay: anti-flash arming, fade-in/linger/fade-out lifecycle, relay
// continuity, smooth re-anchoring, gesture micro-feedback, and drag Edge-Glide.
type virtualTrackpadState struct {
	phase virtualTrackpadPhase
	mode  virtualTrackpadMode

	alpha        float32
	fadeStartVal float32
	phaseAt      time.Time
	armedAt      time.Time
	lastStepAt   time.Time

	anchor       ui.Point
	anchorStart  ui.Point
	targetAnchor ui.Point
	reanchorAt   time.Time
	reanchoring  bool

	pressPos   ui.Point
	finger     ui.Point
	fingerDown bool
	hasAnchor  bool
	stageSize  ui.Size
	isTablet   bool

	scrollOffset float32
	pinchBase    float64
	pinchZoom    float64

	// Edge-Glide intensities [0, 1] for left(0), right(1), top(2), bottom(3).
	edgeGlide [4]float32

	// Session intro state: outlines the touch zone briefly on new sessions
	// (first 2 valid single-finger swipes within 10s, or the 1st swipe before
	// any completed move), then stays quietly hidden while keeping Edge-Glide active.
	introMoves     int
	sessionStartAt time.Time
	introCompleted bool
	introCounted   bool
	showPadChrome  bool
}

func (v *virtualTrackpadState) beginSession(now time.Time) {
	*v = virtualTrackpadState{
		sessionStartAt: now,
	}
}

func (v *virtualTrackpadState) reset() {
	introMoves := v.introMoves
	sessionStartAt := v.sessionStartAt
	introCompleted := v.introCompleted
	if introMoves >= vpadIntroMaxMoves {
		introCompleted = true
	}
	*v = virtualTrackpadState{
		introMoves:     introMoves,
		sessionStartAt: sessionStartAt,
		introCompleted: introCompleted,
	}
}

func (v *virtualTrackpadState) canShowIntro(now time.Time) bool {
	if v.introCompleted {
		return false
	}
	if v.sessionStartAt.IsZero() {
		v.sessionStartAt = now
	}
	if v.introMoves == 0 {
		return true
	}
	if v.introMoves < vpadIntroMaxMoves && now.Sub(v.sessionStartAt) <= vpadIntroMaxAge {
		return true
	}
	v.introCompleted = true
	return false
}

func (v *virtualTrackpadState) recordIntroMove() {
	if v.introCounted {
		return
	}
	v.introCounted = true
	v.introMoves++
}

func clampFloat32(v, lo, hi float32) float32 {
	if hi < lo {
		return lo
	}
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func clamp01Float32(v float32) float32 {
	return clampFloat32(v, 0, 1)
}

func easeOutCubic(t float32) float32 {
	t = clamp01Float32(t)
	inv := 1 - t
	return 1 - inv*inv*inv
}

func smoothstep01(t float32) float32 {
	t = clamp01Float32(t)
	return t * t * (3 - 2*t)
}

// resolveVirtualTrackpadRect computes the adaptive size and safe-area-clamped
// bounds of the virtual trackpad anchored at anchor inside stage.
// Returns an empty rect when the stage is too small (e.g. keyboard open).
func resolveVirtualTrackpadRect(stage ui.Rect, anchor ui.Point, isTablet bool) ui.Rect {
	if stage.W < vpadMinStageW || stage.H < vpadMinStageH {
		return ui.Rect{}
	}

	var w, h, margin float32
	if isTablet && stage.W >= 680 {
		w = clampFloat32(stage.W*0.34, 320, 400)
		h = clampFloat32(w*0.62, 195, 245)
		margin = 16
		if stage.H < 300 {
			margin = 10
		}
	} else {
		w = clampFloat32(stage.W*0.56, 190, 290)
		h = clampFloat32(stage.H*0.58, 125, 185)
		w = min(w, stage.W-24)
		h = min(h, stage.H-24)
		margin = 10
	}

	maxW := stage.W - 2*margin
	maxH := stage.H - 2*margin
	if maxW <= 0 || maxH <= 0 {
		return ui.Rect{}
	}
	w = min(w, maxW)
	h = min(h, maxH)
	if w <= 0 || h <= 0 {
		return ui.Rect{}
	}

	x := clampFloat32(anchor.X-w/2, stage.X+margin, stage.X+stage.W-margin-w)
	y := clampFloat32(anchor.Y-h/2, stage.Y+margin, stage.Y+stage.H-margin-h)
	return ui.Rect{X: x, Y: y, W: w, H: h}
}

// resolveVirtualTrackpadCursorPoint projects normalized Mac cursor coordinates
// (nx, ny in [0, 1]) into the inset interior (14pt per side) of padRect.
func resolveVirtualTrackpadCursorPoint(padRect ui.Rect, nx, ny float64) (ui.Point, bool) {
	if padRect.W <= vpadCursorInsetPt*2 || padRect.H <= vpadCursorInsetPt*2 {
		return ui.Point{}, false
	}
	cx := min(1.0, max(0.0, nx))
	cy := min(1.0, max(0.0, ny))
	innerW := float64(padRect.W) - vpadCursorInsetPt*2
	innerH := float64(padRect.H) - vpadCursorInsetPt*2
	return ui.Point{
		X: padRect.X + float32(vpadCursorInsetPt+cx*innerW),
		Y: padRect.Y + float32(vpadCursorInsetPt+cy*innerH),
	}, true
}

// pointToRectDistance returns the Euclidean distance from pt to rect (0 when inside).
func pointToRectDistance(pt ui.Point, r ui.Rect) float64 {
	if r.W <= 0 || r.H <= 0 {
		return math.Inf(1)
	}
	dx := 0.0
	if pt.X < r.X {
		dx = float64(r.X - pt.X)
	} else if pt.X > r.X+r.W {
		dx = float64(pt.X - (r.X + r.W))
	}
	dy := 0.0
	if pt.Y < r.Y {
		dy = float64(r.Y - pt.Y)
	} else if pt.Y > r.Y+r.H {
		dy = float64(pt.Y - (r.Y + r.H))
	}
	return math.Hypot(dx, dy)
}

// computeEdgeGlide returns normalized quadratic ease-in push vector (vxUnit, vyUnit)
// in [-1, 1] and per-edge glow intensities [left, right, top, bottom] when finger
// enters the inner 22pt edge band or pushes past the virtual trackpad border.
func computeEdgeGlide(finger ui.Point, padRect ui.Rect) (vxUnit, vyUnit float64, edges [4]float32) {
	if padRect.W <= 0 || padRect.H <= 0 {
		return 0, 0, edges
	}
	band := min(vpadEdgeGlideBandPt, float64(min(padRect.W, padRect.H))*0.35)
	if band <= 0 {
		return 0, 0, edges
	}

	leftDist := float64(finger.X - padRect.X)
	rightDist := float64((padRect.X + padRect.W) - finger.X)
	topDist := float64(finger.Y - padRect.Y)
	bottomDist := float64((padRect.Y + padRect.H) - finger.Y)

	if leftDist < band {
		depth := min(1.0, max(0.0, (band-leftDist)/band))
		ratio := depth * depth
		vxUnit = -ratio
		edges[0] = float32(ratio)
	} else if rightDist < band {
		depth := min(1.0, max(0.0, (band-rightDist)/band))
		ratio := depth * depth
		vxUnit = ratio
		edges[1] = float32(ratio)
	}

	if topDist < band {
		depth := min(1.0, max(0.0, (band-topDist)/band))
		ratio := depth * depth
		vyUnit = -ratio
		edges[2] = float32(ratio)
	} else if bottomDist < band {
		depth := min(1.0, max(0.0, (band-bottomDist)/band))
		ratio := depth * depth
		vyUnit = ratio
		edges[3] = float32(ratio)
	}

	return vxUnit, vyUnit, edges
}

func edgeGlideBaseSpeed(screenH, zoom float64) float64 {
	if screenH < 1 {
		screenH = 1
	}
	if zoom < 1 {
		zoom = 1
	}
	speed := screenH * vpadEdgeGlideHeightFrac / math.Pow(zoom, 0.35)
	return min(vpadEdgeGlideMaxSpeed, max(vpadEdgeGlideMinSpeed, speed))
}

func (v *virtualTrackpadState) recordStage(stage ui.Rect, isTablet bool) {
	if stage.W > 0 && stage.H > 0 {
		v.stageSize = ui.Size{Width: stage.W, Height: stage.H}
	}
	v.isTablet = isTablet
}

func (v *virtualTrackpadState) activateWithAnchor(pos ui.Point, stage ui.Rect, isTablet bool, mode virtualTrackpadMode, showChrome bool, now time.Time) {
	v.recordStage(stage, isTablet)
	localStage := ui.Rect{W: v.stageSize.Width, H: v.stageSize.Height}
	if showChrome && v.showPadChrome && v.hasAnchor && v.alpha > 0.05 {
		existing := resolveVirtualTrackpadRect(localStage, v.anchor, isTablet)
		if existing.W > 0 && pointToRectDistance(pos, existing) <= vpadReanchorDistancePt {
			// Retain existing pad in place for seamless relay without jump/flicker.
			v.reanchoring = false
		} else {
			// Smoothly glide anchor toward distant touch point.
			v.anchorStart = v.anchor
			v.targetAnchor = pos
			v.reanchorAt = now
			v.reanchoring = true
		}
	} else {
		v.anchor = pos
		v.hasAnchor = true
		v.reanchoring = false
	}
	v.showPadChrome = showChrome
	v.mode = mode
	v.finger = pos
	v.fingerDown = true
	v.fadeStartVal = v.alpha
	v.phase = vpadVisible
	v.phaseAt = now
	v.lastStepAt = now
	v.edgeGlide = [4]float32{}
}

func (v *virtualTrackpadState) onPointerPress(pos ui.Point, stage ui.Rect, isTablet, dragging bool, now time.Time) {
	v.recordStage(stage, isTablet)
	v.pressPos = pos
	v.finger = pos
	v.fingerDown = true
	v.armedAt = now
	v.lastStepAt = now
	v.edgeGlide = [4]float32{}
	v.introCounted = false

	mode := vpadModePointer
	if dragging {
		mode = vpadModeDrag
	}

	introAllowed := v.canShowIntro(now)
	if !introAllowed {
		v.showPadChrome = false
		v.anchor = pos
		v.hasAnchor = true
		v.reanchoring = false
		v.mode = mode
		if dragging {
			v.fadeStartVal = 0
			v.alpha = 0
			v.phase = vpadVisible
			v.phaseAt = now
		} else {
			v.alpha = 0
			v.fadeStartVal = 0
			v.phase = vpadIdle
			v.phaseAt = now
		}
		return
	}

	if v.showPadChrome && v.hasAnchor && v.alpha > 0.05 && (v.phase == vpadLinger || v.phase == vpadFading || v.phase == vpadVisible) {
		v.activateWithAnchor(pos, stage, isTablet, mode, true, now)
		v.recordIntroMove()
		return
	}

	if dragging {
		v.anchor = pos
		v.hasAnchor = true
		v.reanchoring = false
		v.showPadChrome = true
		v.mode = vpadModeDrag
		v.fadeStartVal = v.alpha
		v.phase = vpadVisible
		v.phaseAt = now
		v.recordIntroMove()
		return
	}

	// Fresh touch from idle during intro: arm without showing to prevent flash on quick taps.
	v.anchor = pos
	v.hasAnchor = true
	v.reanchoring = false
	v.showPadChrome = true
	v.mode = vpadModePointer
	v.alpha = 0
	v.fadeStartVal = 0
	v.phase = vpadArmed
	v.phaseAt = now
}

func (v *virtualTrackpadState) onPointerMove(pos ui.Point, stage ui.Rect, isTablet, dragging bool, now time.Time) {
	// Guard against synthetic touch-cancel moves emitted by the mobile engine.
	if pos.X <= -1e4 || pos.Y <= -1e4 {
		return
	}
	if pos.X <= 0 && pos.Y <= 0 && math.Hypot(float64(pos.X-v.finger.X), float64(pos.Y-v.finger.Y)) > 24 {
		return
	}
	v.recordStage(stage, isTablet)
	v.finger = pos

	if dragging {
		v.mode = vpadModeDrag
	}

	switch v.phase {
	case vpadArmed:
		dist := math.Hypot(float64(pos.X-v.pressPos.X), float64(pos.Y-v.pressPos.Y))
		if dist >= vpadMoveThresholdPt || dragging || now.Sub(v.armedAt) >= vpadHoldThreshold {
			v.showPadChrome = v.canShowIntro(now)
			if v.showPadChrome {
				v.recordIntroMove()
				v.fadeStartVal = v.alpha
				v.phase = vpadVisible
				v.phaseAt = now
				v.lastStepAt = now
			} else if dragging {
				v.mode = vpadModeDrag
				v.fadeStartVal = 0
				v.phase = vpadVisible
				v.phaseAt = now
				v.lastStepAt = now
			} else {
				v.phase = vpadIdle
				v.alpha = 0
			}
		}
	case vpadIdle:
		if dragging {
			if !v.hasAnchor {
				v.anchor = pos
				v.hasAnchor = true
			}
			v.reanchoring = false
			v.fingerDown = true
			v.mode = vpadModeDrag
			v.showPadChrome = v.canShowIntro(now)
			if v.showPadChrome {
				v.recordIntroMove()
			}
			v.fadeStartVal = 0
			v.phase = vpadVisible
			v.phaseAt = now
			v.lastStepAt = now
		}
	}
}

func (v *virtualTrackpadState) onPointerRelease(cancel bool, now time.Time) {
	v.fingerDown = false
	v.edgeGlide = [4]float32{}
	if !v.showPadChrome {
		v.reset()
		return
	}
	switch v.phase {
	case vpadArmed:
		// Quick tap (<90ms & <5pt): return silently to idle with zero flash.
		v.reset()
	case vpadVisible:
		if cancel && v.alpha < 0.05 {
			v.reset()
			return
		}
		v.phase = vpadLinger
		v.phaseAt = now
		v.mode = vpadModePointer
		v.scrollOffset = 0
	}
}

func (v *virtualTrackpadState) onTwoFingerScroll(localCenter ui.Point, _, dy float64, stage ui.Rect, isTablet bool, now time.Time) {
	if !v.canShowIntro(now) {
		return
	}
	if v.phase != vpadVisible || v.mode != vpadModeScroll || !v.hasAnchor || !v.showPadChrome {
		v.activateWithAnchor(localCenter, stage, isTablet, vpadModeScroll, true, now)
	} else {
		v.recordStage(stage, isTablet)
		v.finger = localCenter
		v.fingerDown = true
		v.edgeGlide = [4]float32{}
	}
	v.scrollOffset = clampFloat32(v.scrollOffset*0.82+float32(dy)*0.025, -1, 1)
}

func (v *virtualTrackpadState) onTwoFingerPinch(localCenter ui.Point, baseZoom, previewZoom float64, stage ui.Rect, isTablet bool, now time.Time) {
	if !v.canShowIntro(now) {
		return
	}
	if v.phase != vpadVisible || v.mode != vpadModePinch || !v.hasAnchor || !v.showPadChrome {
		v.activateWithAnchor(localCenter, stage, isTablet, vpadModePinch, true, now)
	} else {
		v.recordStage(stage, isTablet)
		v.finger = localCenter
		v.fingerDown = true
		v.edgeGlide = [4]float32{}
	}
	if baseZoom < 1 {
		baseZoom = 1
	}
	if previewZoom < 1 {
		previewZoom = 1
	}
	v.pinchBase = baseZoom
	v.pinchZoom = previewZoom
}

func (v *virtualTrackpadState) onTwoFingerEnd(cancel bool, now time.Time) {
	if v.mode != vpadModeScroll && v.mode != vpadModePinch {
		return
	}
	v.fingerDown = false
	v.edgeGlide = [4]float32{}
	if !v.showPadChrome {
		v.reset()
		return
	}
	if v.phase == vpadVisible {
		if cancel && v.alpha < 0.05 {
			v.reset()
			return
		}
		v.phase = vpadLinger
		v.phaseAt = now
		v.mode = vpadModePointer
		v.scrollOffset = 0
	}
}

func (v *virtualTrackpadState) onThreeFingerBegin(stage ui.Rect, isTablet bool, now time.Time) {
	v.recordStage(stage, isTablet)
	localStage := ui.Rect{W: v.stageSize.Width, H: v.stageSize.Height}
	showChrome := v.canShowIntro(now)
	if !v.hasAnchor || v.phase == vpadIdle || !showChrome {
		v.anchor = ui.Point{X: localStage.W / 2, Y: localStage.H / 2}
		v.hasAnchor = true
		v.reanchoring = false
	} else {
		// Reuse active or lingering anchor seamlessly.
		v.reanchoring = false
	}
	padRect := resolveVirtualTrackpadRect(localStage, v.anchor, isTablet)
	if padRect.W > 0 && padRect.H > 0 {
		v.finger = ui.Point{X: padRect.X + padRect.W/2, Y: padRect.Y + padRect.H/2}
	} else {
		v.finger = v.anchor
	}
	v.showPadChrome = showChrome
	v.mode = vpadModeDrag
	v.fingerDown = true
	v.fadeStartVal = v.alpha
	v.phase = vpadVisible
	v.phaseAt = now
	v.lastStepAt = now
	v.edgeGlide = [4]float32{}
}

func (v *virtualTrackpadState) onThreeFingerMove(delta point, stage ui.Rect, isTablet bool, now time.Time) {
	v.recordStage(stage, isTablet)
	if v.phase != vpadVisible {
		v.onThreeFingerBegin(stage, isTablet, now)
	}
	v.mode = vpadModeDrag
	v.fingerDown = true
	v.finger.X += float32(delta.x)
	v.finger.Y += float32(delta.y)
	localStage := ui.Rect{W: v.stageSize.Width, H: v.stageSize.Height}
	padRect := resolveVirtualTrackpadRect(localStage, v.anchor, isTablet)
	if padRect.W > 0 && padRect.H > 0 {
		// Allow pushing past the pad border to reach depth=1.0 while keeping
		// pullback responsive so braking out of Edge-Glide feels crisp.
		const overPush = float32(20)
		v.finger.X = clampFloat32(v.finger.X, padRect.X-overPush, padRect.X+padRect.W+overPush)
		v.finger.Y = clampFloat32(v.finger.Y, padRect.Y-overPush, padRect.Y+padRect.H+overPush)
	}
}

func (v *virtualTrackpadState) onThreeFingerEnd(now time.Time) {
	v.fingerDown = false
	v.edgeGlide = [4]float32{}
	if !v.showPadChrome {
		v.reset()
		return
	}
	if v.phase == vpadVisible {
		v.phase = vpadLinger
		v.phaseAt = now
		v.mode = vpadModePointer
	}
}

func (v *virtualTrackpadState) step(
	now time.Time,
	dragging bool,
	screenH, zoom float64,
	stage ui.Rect,
	isTablet bool,
	emitDelta func(dx, dy float64),
) (repaint, more bool) {
	v.recordStage(stage, isTablet)
	localStage := ui.Rect{W: v.stageSize.Width, H: v.stageSize.Height}

	switch v.phase {
	case vpadIdle:
		if dragging && v.fingerDown {
			// Double-tap-and-hold just entered drag mode after intro finished:
			// activate quiet Edge-Glide tracking without flashing the full pad box.
			if !v.hasAnchor {
				v.anchor = v.finger
				v.hasAnchor = true
			}
			v.reanchoring = false
			v.showPadChrome = v.canShowIntro(now)
			if v.showPadChrome {
				v.recordIntroMove()
			}
			v.mode = vpadModeDrag
			v.fadeStartVal = 0
			v.phase = vpadVisible
			v.phaseAt = now
			v.lastStepAt = now
		} else {
			v.alpha = 0
			v.edgeGlide = [4]float32{}
			return false, false
		}

	case vpadArmed:
		if dragging || now.Sub(v.armedAt) >= vpadHoldThreshold {
			v.showPadChrome = v.canShowIntro(now)
			if dragging {
				v.mode = vpadModeDrag
			}
			if v.showPadChrome {
				v.recordIntroMove()
				v.fadeStartVal = v.alpha
				v.phase = vpadVisible
				v.phaseAt = now
				v.lastStepAt = now
				repaint = true
			} else if dragging {
				v.fadeStartVal = 0
				v.phase = vpadVisible
				v.phaseAt = now
				v.lastStepAt = now
			} else {
				v.phase = vpadIdle
				v.alpha = 0
				return false, false
			}
		} else {
			return false, true
		}
	}

	switch v.phase {
	case vpadVisible:
		if dragging {
			v.mode = vpadModeDrag
		} else if v.mode == vpadModeDrag {
			if !v.showPadChrome {
				hadGlow := v.edgeGlide != [4]float32{}
				v.reset()
				return hadGlow, false
			}
			v.mode = vpadModePointer
		} else if !v.showPadChrome {
			v.reset()
			return false, false
		}

		if v.showPadChrome && v.reanchoring {
			t := clamp01Float32(float32(now.Sub(v.reanchorAt).Seconds() / vpadFadeInDuration.Seconds()))
			eased := easeOutCubic(t)
			v.anchor.X = v.anchorStart.X + (v.targetAnchor.X-v.anchorStart.X)*eased
			v.anchor.Y = v.anchorStart.Y + (v.targetAnchor.Y-v.anchorStart.Y)*eased
			if t >= 1 {
				v.anchor = v.targetAnchor
				v.reanchoring = false
			}
			repaint = true
		}

		prevAlpha := v.alpha
		t := clamp01Float32(float32(now.Sub(v.phaseAt).Seconds() / vpadFadeInDuration.Seconds()))
		v.alpha = v.fadeStartVal + (1-v.fadeStartVal)*easeOutCubic(t)
		if t >= 1 {
			v.alpha = 1
		}
		if v.showPadChrome && math.Abs(float64(v.alpha-prevAlpha)) > 1e-4 {
			repaint = true
		}

		prevEdges := v.edgeGlide
		v.edgeGlide = [4]float32{}
		gliding := false
		if dragging && v.fingerDown && v.alpha >= vpadEdgeGlideMinAlpha {
			padRect := resolveVirtualTrackpadRect(localStage, v.anchor, isTablet)
			if padRect.W > 0 && padRect.H > 0 {
				vxUnit, vyUnit, edges := computeEdgeGlide(v.finger, padRect)
				v.edgeGlide = edges
				if vxUnit != 0 || vyUnit != 0 {
					gliding = true
					dt := 16 * time.Millisecond
					if !v.lastStepAt.IsZero() {
						dt = min(50*time.Millisecond, max(4*time.Millisecond, now.Sub(v.lastStepAt)))
					}
					speed := edgeGlideBaseSpeed(screenH, zoom)
					dx := vxUnit * speed * dt.Seconds()
					dy := vyUnit * speed * dt.Seconds()
					if emitDelta != nil {
						emitDelta(dx, dy)
					}
					repaint = true
				}
			}
		}
		if v.edgeGlide != prevEdges {
			repaint = true
		}
		v.lastStepAt = now
		more = v.alpha < 1 || (v.showPadChrome && v.reanchoring) || gliding
		return repaint, more

	case vpadLinger:
		v.edgeGlide = [4]float32{}
		v.lastStepAt = now
		if now.Sub(v.phaseAt) >= vpadLingerDuration {
			v.fadeStartVal = v.alpha
			v.phase = vpadFading
			v.phaseAt = now
			return true, true
		}
		return false, true

	case vpadFading:
		v.edgeGlide = [4]float32{}
		v.lastStepAt = now
		t := clamp01Float32(float32(now.Sub(v.phaseAt).Seconds() / vpadFadeOutDuration.Seconds()))
		v.alpha = v.fadeStartVal * (1 - smoothstep01(t))
		if t >= 1 || v.alpha <= 0.001 {
			v.reset()
			return true, false
		}
		return true, true
	}

	return false, false
}

func (a *app) shouldHideVirtualTrackpad() bool {
	if !a.prefs.FullscreenVirtualTrackpad {
		return true
	}
	if !a.desktop.open || !a.hasControl() || a.reconnecting || a.desktop.notice != "" {
		return true
	}
	if a.blackout || a.settings {
		return true
	}
	if a.keyboardOpen != nil && a.keyboardOpen.Peek() {
		return true
	}
	if a.composerModeValue() == "keyboard" {
		return true
	}
	if a.pad.switching || a.pad.SwitchCancelActive {
		return true
	}
	// Never interfere when the user is operating the dedicated bottom trackpad
	// or scrolling along the portrait desktop edge rail.
	if a.pad.down && (!a.pad.fullscreenCanvas || a.pad.edge) {
		return true
	}
	return false
}

func (a *app) vpadStageRect() ui.Rect {
	if a.desktop.surface != nil {
		b := a.desktop.surface.Bounds()
		if b.W > 0 && b.H > 0 {
			return ui.Rect{W: b.W, H: b.H}
		}
	}
	if a.desktop.vpad.stageSize.Width > 0 && a.desktop.vpad.stageSize.Height > 0 {
		return ui.Rect{W: a.desktop.vpad.stageSize.Width, H: a.desktop.vpad.stageSize.Height}
	}
	if a.desktop.viewportW > 0 && a.desktop.viewportH > 0 {
		return ui.Rect{W: a.desktop.viewportW, H: a.desktop.viewportH}
	}
	return ui.Rect{}
}

func (a *app) vpadLocalFromWindow(cx, cy float64) ui.Point {
	pt := ui.Point{X: float32(cx), Y: float32(cy)}
	if a.desktop.surface != nil {
		b := a.desktop.surface.Bounds()
		if b.W > 0 && b.H > 0 {
			pt.X -= b.X
			pt.Y -= b.Y
		}
	}
	return pt
}

func (a *app) stepVirtualTrackpad(now time.Time) (repaint, more bool) {
	v := &a.desktop.vpad
	if a.shouldHideVirtualTrackpad() {
		if v.phase != vpadIdle || v.alpha > 0 {
			v.reset()
			return true, false
		}
		return false, false
	}
	dragging := a.pad.dragging || a.pad.threeFingerDragging
	stage := a.vpadStageRect()
	return v.step(now, dragging, a.pad.screen.y, max(1, a.desktop.zoom), stage, a.desktop.isTablet(), func(dx, dy float64) {
		a.pad.movePixels(point{dx, dy})
	})
}

// drawVirtualTrackpadOverlay paints the restrained, zero-BackdropBlur ephemeral
// virtual trackpad in the same Metal pass as the remote desktop frame.
func (a *app) drawVirtualTrackpadOverlay(p *ui.Painter, ctx *ui.Context, r ui.Rect) bool {
	if a.shouldHideVirtualTrackpad() {
		return false
	}
	v := &a.desktop.vpad
	alpha := v.alpha
	if alpha <= 0.005 || !v.hasAnchor {
		return false
	}
	isTablet := a.desktop.isTablet()
	localPad := resolveVirtualTrackpadRect(ui.Rect{W: r.W, H: r.H}, v.anchor, isTablet)
	if localPad.W <= 0 || localPad.H <= 0 {
		return false
	}

	padRect := ui.Rect{
		X: r.X + localPad.X,
		Y: r.Y + localPad.Y,
		W: localPad.W,
		H: localPad.H,
	}

	// Subtle pinch breathing (±10% max, strictly clamped within stage r).
	if v.mode == vpadModePinch && v.pinchBase > 0 && v.pinchZoom > 0 {
		ratio := float32(v.pinchZoom / v.pinchBase)
		scale := clampFloat32(1+(ratio-1)*0.18, 0.90, 1.10)
		newW := min(r.W-12, padRect.W*scale)
		newH := min(r.H-12, padRect.H*scale)
		cx := padRect.X + padRect.W/2
		cy := padRect.Y + padRect.H/2
		padRect.X = clampFloat32(cx-newW/2, r.X+6, r.X+r.W-6-newW)
		padRect.Y = clampFloat32(cy-newH/2, r.Y+6, r.Y+r.H-6-newH)
		padRect.W = newW
		padRect.H = newH
	}

	radius := float32(18)
	if !isTablet || r.W < 680 {
		radius = 14
	}

	drawEdgeGlows := func() bool {
		barSpanV := max(float32(8), padRect.H-2*radius)
		barSpanH := max(float32(8), padRect.W-2*radius)
		drawn := false
		if intensity := v.edgeGlide[0]; intensity > 0.01 {
			p.Fill(ui.Rect{X: padRect.X + 1, Y: padRect.Y + radius, W: 6, H: barSpanV}, s.Hex("#60A5FA").Alpha(0.18*intensity*alpha), 3)
			p.Fill(ui.Rect{X: padRect.X + 2, Y: padRect.Y + radius, W: 3, H: barSpanV}, s.Hex("#60A5FA").Alpha(0.55*intensity*alpha), 1.5)
			drawn = true
		}
		if intensity := v.edgeGlide[1]; intensity > 0.01 {
			p.Fill(ui.Rect{X: padRect.X + padRect.W - 7, Y: padRect.Y + radius, W: 6, H: barSpanV}, s.Hex("#60A5FA").Alpha(0.18*intensity*alpha), 3)
			p.Fill(ui.Rect{X: padRect.X + padRect.W - 5, Y: padRect.Y + radius, W: 3, H: barSpanV}, s.Hex("#60A5FA").Alpha(0.55*intensity*alpha), 1.5)
			drawn = true
		}
		if intensity := v.edgeGlide[2]; intensity > 0.01 {
			p.Fill(ui.Rect{X: padRect.X + radius, Y: padRect.Y + 1, W: barSpanH, H: 6}, s.Hex("#60A5FA").Alpha(0.18*intensity*alpha), 3)
			p.Fill(ui.Rect{X: padRect.X + radius, Y: padRect.Y + 2, W: barSpanH, H: 3}, s.Hex("#60A5FA").Alpha(0.55*intensity*alpha), 1.5)
			drawn = true
		}
		if intensity := v.edgeGlide[3]; intensity > 0.01 {
			p.Fill(ui.Rect{X: padRect.X + radius, Y: padRect.Y + padRect.H - 7, W: barSpanH, H: 6}, s.Hex("#60A5FA").Alpha(0.18*intensity*alpha), 3)
			p.Fill(ui.Rect{X: padRect.X + radius, Y: padRect.Y + padRect.H - 5, W: barSpanH, H: 3}, s.Hex("#60A5FA").Alpha(0.55*intensity*alpha), 1.5)
			drawn = true
		}
		return drawn
	}

	// Quiet post-intro mode: hide the translucent trackpad rectangle completely
	// and render ONLY a restrained soft blue edge glow when Edge-Glide engages.
	if !v.showPadChrome {
		if v.mode != vpadModeDrag {
			return false
		}
		return drawEdgeGlows()
	}

	// 1. Subtle translucent film + hairline border (readable on both light & dark desktops).
	p.Fill(padRect, s.Hex("#080E1A").Alpha(0.10*alpha), radius)
	p.Fill(padRect, s.Hex("#F8FAFC").Alpha(0.03*alpha), radius)
	if v.mode == vpadModeDrag {
		p.Fill(padRect, s.Hex("#1E3A8A").Alpha(0.08*alpha), radius)
	}

	borderCol := s.Hex("#F8FAFC").Alpha(0.18 * alpha)
	cornerCol := s.Hex("#F8FAFC").Alpha(0.36 * alpha)
	if v.mode == vpadModeDrag {
		borderCol = s.Hex("#60A5FA").Alpha(0.46 * alpha)
		cornerCol = s.Hex("#93C5FD").Alpha(0.50 * alpha)
	} else if v.mode == vpadModeScroll || v.mode == vpadModePinch {
		borderCol = s.Hex("#93C5FD").Alpha(0.32 * alpha)
		cornerCol = s.Hex("#BFDBFE").Alpha(0.42 * alpha)
	}
	p.Border(padRect, borderCol, 1, radius)

	// Four L-shaped corner brackets (10pt arms, 1.5px stroke).
	inset := float32(8)
	arm := float32(10)
	x0, y0 := padRect.X+inset, padRect.Y+inset
	x1, y1 := padRect.X+padRect.W-inset, padRect.Y+padRect.H-inset
	p.Line(x0, y0, x0+arm, y0, 1.5, cornerCol)
	p.Line(x0, y0, x0, y0+arm, 1.5, cornerCol)
	p.Line(x1-arm, y0, x1, y0, 1.5, cornerCol)
	p.Line(x1, y0, x1, y0+arm, 1.5, cornerCol)
	p.Line(x0, y1, x0+arm, y1, 1.5, cornerCol)
	p.Line(x0, y1-arm, x0, y1, 1.5, cornerCol)
	p.Line(x1-arm, y1, x1, y1, 1.5, cornerCol)
	p.Line(x1, y1-arm, x1, y1, 1.5, cornerCol)

	// Sparse 3x2 reference dots for spatial anchoring.
	dotCol := s.Hex("#F8FAFC").Alpha(0.10 * alpha)
	for _, fx := range [3]float32{0.25, 0.50, 0.75} {
		for _, fy := range [2]float32{0.35, 0.65} {
			dx := padRect.X + padRect.W*fx
			dy := padRect.Y + padRect.H*fy
			p.Fill(ui.Rect{X: dx - 1.2, Y: dy - 1.2, W: 2.4, H: 2.4}, dotCol, 1.2)
		}
	}

	// 2. Subtle relative Mac cursor position indicator dot (2.5pt core + 5pt halo).
	if nx, ny, visible := a.desktop.cursor.displayPos(); visible {
		if pt, ok := resolveVirtualTrackpadCursorPoint(padRect, nx, ny); ok {
			base := s.Hex("#E2E8F0")
			if v.mode == vpadModeDrag {
				base = s.Hex("#93C5FD")
			}
			hr := float32(vpadCursorHaloRadiusPt)
			dr := float32(vpadCursorDotRadiusPt)
			p.Fill(ui.Rect{X: pt.X - hr, Y: pt.Y - hr, W: hr * 2, H: hr * 2}, base.Alpha(0.10*alpha), hr)
			p.Fill(ui.Rect{X: pt.X - dr, Y: pt.Y - dr, W: dr * 2, H: dr * 2}, base.Alpha(0.28*alpha), dr)
		}
	}

	// 3. Real-time fingertip contact halo.
	if v.fingerDown && (v.mode == vpadModePointer || v.mode == vpadModeDrag) {
		fx := clampFloat32(r.X+v.finger.X, r.X+4, r.X+r.W-4)
		fy := clampFloat32(r.Y+v.finger.Y, r.Y+4, r.Y+r.H-4)
		inside := fx >= padRect.X && fx <= padRect.X+padRect.W && fy >= padRect.Y && fy <= padRect.Y+padRect.H
		strength := float32(1.0)
		if !inside {
			strength = 0.65
		}
		fr := float32(11)
		ring := ui.Rect{X: fx - fr, Y: fy - fr, W: fr * 2, H: fr * 2}
		if v.mode == vpadModeDrag {
			p.Fill(ring, s.Hex("#60A5FA").Alpha(0.16*strength*alpha), fr)
			p.Border(ring, s.Hex("#60A5FA").Alpha(0.40*strength*alpha), 1.2, fr)
		} else {
			p.Fill(ring, s.Hex("#F8FAFC").Alpha(0.09*strength*alpha), fr)
			p.Border(ring, s.Hex("#F8FAFC").Alpha(0.22*strength*alpha), 1.2, fr)
		}
	}

	// 4. Gesture state micro-feedback (drag / two-finger scroll / pinch zoom).
	if v.mode == vpadModeScroll && padRect.H >= 80 {
		trackH := min(float32(48), padRect.H-36)
		trackX := padRect.X + padRect.W - 11
		trackY := padRect.Y + (padRect.H-trackH)/2
		p.Fill(ui.Rect{X: trackX, Y: trackY, W: 3, H: trackH}, s.Hex("#F8FAFC").Alpha(0.14*alpha), 1.5)
		thumbH := min(float32(16), trackH*0.4)
		maxShift := (trackH - thumbH) / 2
		thumbY := trackY + (trackH-thumbH)/2 + clampFloat32(v.scrollOffset, -1, 1)*maxShift
		p.Fill(ui.Rect{X: trackX, Y: thumbY, W: 3, H: thumbH}, s.Hex("#93C5FD").Alpha(0.55*alpha), 1.5)
	}

	if ctx != nil && v.mode != vpadModePointer {
		lang := mobileLocale(ctx)
		var badge string
		switch v.mode {
		case vpadModeDrag:
			badge = i18n.T(lang, "mobile.vtrackpad.dragging")
		case vpadModeScroll:
			badge = i18n.T(lang, "mobile.vtrackpad.scrolling")
		case vpadModePinch:
			z := a.desktop.pinchPreviewZoom
			if z <= 0 {
				z = v.pinchZoom
			}
			if z <= 0 {
				z = a.displayZoomLevel()
			}
			badge = i18n.T(lang, "mobile.vtrackpad.zoom", fmt.Sprintf("%.2g", z))
		}
		if badge != "" && padRect.W > 60 {
			layout := ctx.ShapeText(badge, s.Of(s.FontSize(10.5), s.FontWeight(s.Semibold), s.MaxLines(1)), padRect.W-36)
			pillW := layout.Width + 14
			pillH := layout.Height + 6
			pill := ui.Rect{
				X: padRect.X + (padRect.W-pillW)/2,
				Y: padRect.Y + 8,
				W: pillW,
				H: pillH,
			}
			pillBg := s.Hex("#0F172A").Alpha(0.36 * alpha)
			textCol := s.Hex("#F8FAFC").Alpha(0.84 * alpha)
			if v.mode == vpadModeDrag {
				pillBg = s.Hex("#1E3A8A").Alpha(0.42 * alpha)
				textCol = s.Hex("#BFDBFE").Alpha(0.92 * alpha)
			}
			p.Fill(pill, pillBg, pillH/2)
			p.Text(layout, pill.X+(pill.W-layout.Width)/2, pill.Y+(pill.H-layout.Height)/2, textCol)
		}
	}

	// 5. Edge-Glide soft blue glow bars along active drag borders.
	drawEdgeGlows()

	return true
}

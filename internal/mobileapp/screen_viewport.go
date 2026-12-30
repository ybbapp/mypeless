package mobileapp

import (
	"math"
	"time"

	"github.com/egoist/mygo/ui"
)

const (
	viewportPanThreshold            = 1.01
	viewportSnapToOne               = 1.12
	viewportMaxScale                = 4.0
	viewportMaxFitScale             = 8.0
	viewportComfortMaxScale         = 4.5
	comfortMacPtPerPhonePtPortrait  = 1.60
	comfortMacPtPerPhonePtLandscape = 1.65
	fitZoomMinThreshold             = 1.15
	fitZoomFallbackScale            = 2.2
	fitZoomDeviationThreshold       = 0.08
	fitZoomRoundEpsilon             = 1e-4
	cursorFollowDeadzone            = 0.002
	cursorComfortBoxMargin          = 0.25
)

// liveStageRect returns the currently mounted stage size (from surface bounds
// or the latest Draw rect for that mounted surface), without falling back to
// stale trackpad history or the full window dimensions.
func (v *desktopView) liveStageRect() (ui.Rect, bool) {
	if v.surface != nil {
		b := v.surface.Bounds()
		if b.W > 0 && b.H > 0 {
			return ui.Rect{W: b.W, H: b.H}, true
		}
		if v.lastDrawStage.W > 0 && v.lastDrawStage.H > 0 {
			return ui.Rect{W: v.lastDrawStage.W, H: v.lastDrawStage.H}, true
		}
	}
	return ui.Rect{}, false
}

func (v *desktopView) stageRect() ui.Rect {
	if live, ok := v.liveStageRect(); ok {
		return live
	}
	if v.vpad.stageSize.Width > 0 && v.vpad.stageSize.Height > 0 {
		return ui.Rect{W: v.vpad.stageSize.Width, H: v.vpad.stageSize.Height}
	}
	if v.viewportW > 0 && v.viewportH > 0 {
		return ui.Rect{W: v.viewportW, H: v.viewportH}
	}
	return ui.Rect{}
}

func (v *desktopView) macLogicalSizeForComfort() (float64, float64) {
	for _, d := range v.state.Displays {
		if d.Active {
			if d.LogicalWidth > 0 && d.LogicalHeight > 0 {
				return float64(d.LogicalWidth), float64(d.LogicalHeight)
			}
			if d.Width > 0 && d.Height > 0 {
				w, h := float64(d.Width), float64(d.Height)
				if max(w, h) > 2200 {
					w /= 2
					h /= 2
				}
				return w, h
			}
		}
	}
	fw, fh := v.frameSize()
	if fw > 0 && fh > 0 {
		w, h := float64(fw), float64(fh)
		if max(w, h) > 2200 {
			w /= 2
			h /= 2
		}
		return w, h
	}
	return 0, 0
}

// comfortZoomLevelForStage computes a zero-letterbox zoom ratio that also keeps
// Mac text comfortably readable on phones (~8pt phone text for 13pt Mac text).
// Tablets stay on geometric fill with a 2.2x fallback when already near full-bleed.
func (v *desktopView) comfortZoomLevelForStage(stage ui.Rect, macLogicalW, macLogicalH float64) float64 {
	frameW, frameH := v.frameSize()
	if frameW <= 0 && macLogicalW > 0 && macLogicalH > 0 {
		frameW, frameH = int(math.Round(macLogicalW)), int(math.Round(macLogicalH))
	}
	if stage.W <= 0 || stage.H <= 0 || frameW <= 0 || frameH <= 0 {
		return fitZoomFallbackScale
	}
	contain := containImageRect(stage, frameW, frameH)
	if contain.W <= 0 || contain.H <= 0 {
		return fitZoomFallbackScale
	}
	fill := max(float64(stage.W)/float64(contain.W), float64(stage.H)/float64(contain.H))
	if math.IsNaN(fill) || math.IsInf(fill, 0) {
		return fitZoomFallbackScale
	}
	if v.isLargeScreen() {
		if fill <= fitZoomMinThreshold {
			return fitZoomFallbackScale
		}
		if fill > viewportMaxFitScale {
			return viewportMaxFitScale
		}
		rounded := math.Ceil((fill+fitZoomRoundEpsilon)*100) / 100
		return min(viewportMaxFitScale, rounded)
	}

	// Use device orientation (viewportW/H) rather than stage aspect so opening
	// the keyboard in portrait never changes target reading density.
	landscape := v.isLandscape()
	if v.viewportW <= 0 || v.viewportH <= 0 {
		landscape = stage.W > stage.H
	}
	density := comfortMacPtPerPhonePtPortrait
	if landscape {
		density = comfortMacPtPerPhonePtLandscape
	}

	target := fill
	if macLogicalW <= 0 || math.IsNaN(macLogicalW) || math.IsInf(macLogicalW, 0) {
		w := float64(frameW)
		if max(frameW, frameH) > 2200 {
			w /= 2
		}
		macLogicalW = w
	}
	if macLogicalW > 0 && !math.IsNaN(macLogicalW) && !math.IsInf(macLogicalW, 0) {
		comfort := macLogicalW / (float64(contain.W) * density)
		if !math.IsNaN(comfort) && !math.IsInf(comfort, 0) {
			maxCap := max(viewportComfortMaxScale, fill)
			comfort = min(maxCap, comfort)
			target = max(target, comfort)
		}
	}
	if target > viewportMaxFitScale {
		return viewportMaxFitScale
	}
	if target <= 1 {
		return 1
	}
	// Round up so float32 frame scaling never leaves a 1-3px letterbox seam.
	rounded := math.Ceil((target+fitZoomRoundEpsilon)*100) / 100
	if rounded > viewportMaxFitScale {
		return viewportMaxFitScale
	}
	return rounded
}

func (v *desktopView) fitScreenZoomLevelForStage(stage ui.Rect) float64 {
	macW, macH := v.macLogicalSizeForComfort()
	return v.comfortZoomLevelForStage(stage, macW, macH)
}

// fitScreenZoomLevel computes the zero-letterbox comfort zoom ratio for the
// current stage, falling back to 2.2 when the stage or frame size is missing
// (or on large screens when the frame already nearly matches the stage aspect).
func (v *desktopView) fitScreenZoomLevel() float64 {
	return v.fitScreenZoomLevelForStage(v.stageRect())
}

func (v *desktopView) ensureViewportBadge() *ui.Signal[int] {
	if v.viewportBadge == nil {
		v.viewportBadge = ui.NewSignal(v.viewportBadgeLevel())
	}
	return v.viewportBadge
}

func (v *desktopView) saveViewportForResume() {
	if !v.open || (v.viewScale <= viewportPanThreshold && !v.viewFitMode) {
		return
	}
	snap := &savedDesktopViewport{
		scale:        v.viewScale,
		offsetX:      v.viewOffsetX,
		offsetY:      v.viewOffsetY,
		followCursor: v.followCursor,
		fitMode:      v.viewFitMode,
	}
	if v.cursor.HasRemote {
		snap.cursorX = v.cursor.PredX
		snap.cursorY = v.cursor.PredY
		snap.hasCursor = true
	} else if v.hasResumeCursor {
		snap.cursorX = v.resumeCursorX
		snap.cursorY = v.resumeCursorY
		snap.hasCursor = true
	}
	v.savedViewport = snap
}

func (v *desktopView) clearSavedViewport() {
	v.savedViewport = nil
	v.hasResumeCursor = false
	v.resumeCursorX, v.resumeCursorY = 0, 0
}

func (a *app) restoreViewport(saved *savedDesktopViewport) {
	if saved == nil {
		return
	}
	v := &a.desktop
	v.followCursor = saved.followCursor
	if saved.hasCursor && !v.cursor.HasRemote {
		v.resumeCursorX, v.resumeCursorY = saved.cursorX, saved.cursorY
		v.hasResumeCursor = true
	}
	stage, hasLiveStage := v.liveStageRect()
	frameW, frameH := v.frameSize()
	if saved.fitMode && !a.prefs.ScreenZoomCustom {
		v.viewFitMode = true
		target := saved.scale
		if hasLiveStage && frameW > 0 && frameH > 0 {
			target = v.fitScreenZoomLevelForStage(stage)
			v.lastFitStage = ui.Rect{W: stage.W, H: stage.H}
			v.lastFitFrameW, v.lastFitFrameH = frameW, frameH
		} else {
			if target <= viewportPanThreshold {
				target = fitZoomFallbackScale
			}
			v.lastFitStage = ui.Rect{}
			v.lastFitFrameW, v.lastFitFrameH = 0, 0
		}
		x, y := saved.offsetX, saved.offsetY
		if hasLiveStage {
			x, y = v.clampedViewOffset(stage, target, x, y)
		}
		v.setViewport(target, x, y)
		if hasLiveStage && v.followCursor {
			if v.cursor.HasRemote {
				v.keepCursorInComfortBox(stage, v.cursor.PredX, v.cursor.PredY)
			} else if v.hasResumeCursor {
				v.keepCursorInComfortBox(stage, v.resumeCursorX, v.resumeCursorY)
			}
		}
		return
	}
	target := min(viewportMaxFitScale, max(1, saved.scale))
	if target <= viewportPanThreshold {
		return
	}
	v.viewFitMode = false
	v.lastFitStage = ui.Rect{}
	v.lastFitFrameW, v.lastFitFrameH = 0, 0
	x, y := saved.offsetX, saved.offsetY
	if hasLiveStage {
		x, y = v.clampedViewOffset(stage, target, x, y)
		v.lastCursorStage = ui.Rect{W: stage.W, H: stage.H}
	} else {
		v.lastCursorStage = ui.Rect{}
	}
	v.setViewport(target, x, y)
	if hasLiveStage && v.followCursor {
		if v.cursor.HasRemote {
			v.keepCursorInComfortBox(stage, v.cursor.PredX, v.cursor.PredY)
		} else if v.hasResumeCursor {
			v.keepCursorInComfortBox(stage, v.resumeCursorX, v.resumeCursorY)
		}
	}
}

func (v *desktopView) resetViewport() {
	v.cancelFallbackPinch()
	v.followCursor = false
	v.viewFitMode = false
	v.lastFitStage = ui.Rect{}
	v.lastCursorStage = ui.Rect{}
	v.lastFitFrameW, v.lastFitFrameH = 0, 0
	v.hasResumeCursor = false
	v.resumeCursorX, v.resumeCursorY = 0, 0
	v.setViewport(1, 0, 0)
}

func (a *app) resetDesktopViewport() {
	now := a.currentTime()
	a.twoFinger.end(now, true)
	if a.desktop.open && a.pad.down {
		a.pad.release(now, true)
	}
	a.gestureGen++
	a.desktop.resetViewport()
}

func (v *desktopView) viewportBadgeLevel() int {
	if v.viewScale > viewportPanThreshold || math.Abs(float64(v.viewOffsetX)) > 1 || math.Abs(float64(v.viewOffsetY)) > 1 {
		return int(math.Round(max(1, v.viewScale) * 10))
	}
	return 0
}

func (v *desktopView) setViewport(scale float64, x, y float32) {
	v.viewScale, v.viewOffsetX, v.viewOffsetY = scale, x, y
	if v.viewportBadge != nil {
		lvl := v.viewportBadgeLevel()
		if v.viewportBadge.Peek() != lvl {
			v.viewportBadge.Set(lvl)
		}
	}
	if v.surface != nil && !v.inStageDraw {
		v.surface.Repaint()
	}
}

func (v *desktopView) clampedViewOffset(stage ui.Rect, scale float64, x, y float32) (float32, float32) {
	w, h := v.frameSize()
	frame := containImageRect(stage, w, h)
	// Keep any aspect-ratio bars centered until the enlarged frame fills that axis.
	xLimit := max(0, (frame.W*float32(scale)-stage.W)/2)
	yLimit := max(0, (frame.H*float32(scale)-stage.H)/2)
	return min(xLimit, max(-xLimit, x)), min(yLimit, max(-yLimit, y))
}

func (v *desktopView) centeredViewOffset(stage ui.Rect, scale, nx, ny float64) (float32, float32) {
	nx = min(1, max(0, nx))
	ny = min(1, max(0, ny))
	w, h := v.frameSize()
	frame := containImageRect(stage, w, h)
	fw := frame.W * float32(scale)
	fh := frame.H * float32(scale)
	targetX := -float32(nx-0.5) * fw
	targetY := -float32(ny-0.5) * fh
	return v.clampedViewOffset(stage, scale, targetX, targetY)
}

func (v *desktopView) centerViewportOnCursor(stage ui.Rect, nx, ny float64) {
	if v.viewScale <= viewportPanThreshold || stage.W <= 0 || stage.H <= 0 {
		return
	}
	x, y := v.centeredViewOffset(stage, v.viewScale, nx, ny)
	v.setViewport(v.viewScale, x, y)
}

// keepCursorInComfortBox keeps the enlarged viewport completely still while the
// cursor stays inside the central comfort box (25% inset on each edge of stage),
// pushes only by the minimal overflow past a comfort-box edge, and recenters if
// the cursor jumps outside the visible stage. It reports whether the viewport
// offset changed.
func (v *desktopView) keepCursorInComfortBox(stage ui.Rect, nx, ny float64) bool {
	if v.viewScale <= viewportPanThreshold || stage.W <= 0 || stage.H <= 0 {
		return false
	}
	curX, curY := v.clampedViewOffset(stage, v.viewScale, v.viewOffsetX, v.viewOffsetY)
	frame := v.viewportFrameRect(stage)
	px, py := cursorScreenPoint(frame, nx, ny, nil)
	if px < stage.X || px > stage.X+stage.W || py < stage.Y || py > stage.Y+stage.H {
		nextX, nextY := v.centeredViewOffset(stage, v.viewScale, nx, ny)
		if nextX == v.viewOffsetX && nextY == v.viewOffsetY {
			return false
		}
		v.setViewport(v.viewScale, nextX, nextY)
		return true
	}
	minX := stage.X + cursorComfortBoxMargin*stage.W
	maxX := stage.X + (1-cursorComfortBoxMargin)*stage.W
	minY := stage.Y + cursorComfortBoxMargin*stage.H
	maxY := stage.Y + (1-cursorComfortBoxMargin)*stage.H
	var dx, dy float32
	if px < minX {
		dx = minX - px
	} else if px > maxX {
		dx = maxX - px
	}
	if py < minY {
		dy = minY - py
	} else if py > maxY {
		dy = maxY - py
	}
	if dx == 0 && dy == 0 {
		return false
	}
	nextX, nextY := v.clampedViewOffset(stage, v.viewScale, curX+dx, curY+dy)
	if nextX == v.viewOffsetX && nextY == v.viewOffsetY {
		return false
	}
	v.setViewport(v.viewScale, nextX, nextY)
	return true
}

func (a *app) setLocalZoomCentered(scale float64) {
	a.setLocalZoomCenteredWithLimit(scale, viewportMaxScale)
}

func (a *app) setLocalZoomCenteredWithLimit(scale, maxScale float64) {
	v := &a.desktop
	if v.notice != "" {
		return
	}
	target := min(maxScale, max(1, scale))
	if target <= viewportPanThreshold {
		v.userDismissedAutoZoom = true
		a.resetDesktopViewport()
		a.maybeSyncAutoZoomQuality()
		a.refresh()
		return
	}
	now := a.currentTime()
	a.twoFinger.end(now, true)
	if v.open && a.pad.down {
		a.pad.release(now, true)
	}
	a.gestureGen++
	v.cancelFallbackPinch()
	v.followCursor = true
	v.viewFitMode = false
	v.userDismissedAutoZoom = false
	v.lastFitStage = ui.Rect{}
	v.lastFitFrameW, v.lastFitFrameH = 0, 0
	nx, ny := 0.5, 0.5
	if v.cursor.HasRemote {
		nx, ny = v.cursor.PredX, v.cursor.PredY
	}
	x, y := v.centeredViewOffset(a.vpadStageRect(), target, nx, ny)
	v.setViewport(target, x, y)
	a.maybeSyncAutoZoomQuality()
	a.refresh()
}

func (a *app) canAutoEnableComfortZoom() bool {
	v := &a.desktop
	return v.open &&
		!v.isLargeScreen() &&
		!a.prefs.ScreenZoomCustom &&
		!v.userDismissedAutoZoom &&
		!v.viewFitMode &&
		v.viewScale <= viewportPanThreshold &&
		v.notice == "" &&
		v.savedViewport == nil &&
		!a.twoFinger.isPinching() &&
		v.pinchIdleCancel == nil
}

func (a *app) maybeAutoEnableComfortZoomForStage(stage ui.Rect) bool {
	if !a.canAutoEnableComfortZoom() {
		return false
	}
	v := &a.desktop
	frameW, frameH := v.frameSize()
	if stage.W <= 0 || stage.H <= 0 || frameW <= 0 || frameH <= 0 {
		return false
	}
	normStage := ui.Rect{W: stage.W, H: stage.H}
	target := v.fitScreenZoomLevelForStage(normStage)
	if target <= viewportPanThreshold {
		return false
	}
	v.viewFitMode = true
	v.followCursor = true
	v.lastFitStage = normStage
	v.lastFitFrameW, v.lastFitFrameH = frameW, frameH
	nx, ny := 0.5, 0.5
	if v.cursor.HasRemote {
		nx, ny = v.cursor.PredX, v.cursor.PredY
		v.hasResumeCursor = false
	} else if v.hasResumeCursor {
		nx, ny = v.resumeCursorX, v.resumeCursorY
	}
	x, y := v.centeredViewOffset(stage, target, nx, ny)
	v.setViewport(target, x, y)
	a.maybeSyncAutoZoomQuality()
	return true
}

func (a *app) syncFitViewport() bool {
	stage, ok := a.desktop.liveStageRect()
	if !ok {
		return false
	}
	if a.maybeAutoEnableComfortZoomForStage(stage) {
		return true
	}
	return a.syncFitViewportForStage(stage)
}

func (a *app) syncFitViewportForStage(stage ui.Rect) bool {
	v := &a.desktop
	if !v.open || !v.viewFitMode || a.prefs.ScreenZoomCustom || v.viewScale <= viewportPanThreshold {
		return false
	}
	if stage.W <= 0 || stage.H <= 0 || a.twoFinger.isPinching() || v.pinchIdleCancel != nil {
		return false
	}
	frameW, frameH := v.frameSize()
	normStage := ui.Rect{W: stage.W, H: stage.H}
	target := v.fitScreenZoomLevelForStage(normStage)
	scaleChanged := math.Abs(target-v.viewScale) > 0.005
	geomChanged := normStage != v.lastFitStage || frameW != v.lastFitFrameW || frameH != v.lastFitFrameH
	if !scaleChanged && !geomChanged {
		return false
	}
	v.lastFitStage = normStage
	v.lastFitFrameW, v.lastFitFrameH = frameW, frameH
	nextX, nextY := v.clampedViewOffset(stage, target, v.viewOffsetX, v.viewOffsetY)
	v.setViewport(target, nextX, nextY)
	if v.cursor.HasRemote {
		v.hasResumeCursor = false
		v.keepCursorInComfortBox(stage, v.cursor.PredX, v.cursor.PredY)
	} else if v.hasResumeCursor {
		v.keepCursorInComfortBox(stage, v.resumeCursorX, v.resumeCursorY)
	}
	a.maybeSyncAutoZoomQuality()
	return true
}

// syncViewportForStage auto-enables comfort zoom on phones when eligible and
// aligns either fit-screen zoom (recomputing comfort fill ratio) or custom zoom
// (keeping scale strictly unchanged while clamping offsets and keeping the
// followed cursor inside the visible comfort box) when stage size changes.
func (a *app) syncViewportForStage(stage ui.Rect) bool {
	if a.maybeAutoEnableComfortZoomForStage(stage) {
		return true
	}
	if a.syncFitViewportForStage(stage) {
		return true
	}
	v := &a.desktop
	if !v.open || v.viewFitMode || v.viewScale <= viewportPanThreshold || stage.W <= 0 || stage.H <= 0 {
		return false
	}
	if a.twoFinger.isPinching() || v.pinchIdleCancel != nil {
		return false
	}
	normStage := ui.Rect{W: stage.W, H: stage.H}
	if normStage == v.lastCursorStage {
		return false
	}
	v.lastCursorStage = normStage
	nextX, nextY := v.clampedViewOffset(stage, v.viewScale, v.viewOffsetX, v.viewOffsetY)
	changed := nextX != v.viewOffsetX || nextY != v.viewOffsetY
	if changed {
		v.setViewport(v.viewScale, nextX, nextY)
	}
	if v.followCursor {
		if v.cursor.HasRemote {
			v.hasResumeCursor = false
			if v.keepCursorInComfortBox(stage, v.cursor.PredX, v.cursor.PredY) {
				changed = true
			}
		} else if v.hasResumeCursor {
			if v.keepCursorInComfortBox(stage, v.resumeCursorX, v.resumeCursorY) {
				changed = true
			}
		}
	}
	return changed
}

func (v *desktopView) viewportFrameRect(stage ui.Rect) ui.Rect {
	scale := max(1, v.viewScale)
	x, y := v.clampedViewOffset(stage, scale, v.viewOffsetX, v.viewOffsetY)
	w, h := v.frameSize()
	frame := containImageRect(stage, w, h)
	frame.W *= float32(scale)
	frame.H *= float32(scale)
	center := stage.Center()
	frame.X, frame.Y = center.X-frame.W/2+x, center.Y-frame.H/2+y
	return frame
}

func (v *desktopView) panViewport(stage ui.Rect, dx, dy float64) {
	v.followCursor = false
	x, y := v.clampedViewOffset(stage, v.viewScale, v.viewOffsetX, v.viewOffsetY)
	x, y = v.clampedViewOffset(stage, v.viewScale, x+float32(dx), y+float32(dy))
	v.setViewport(v.viewScale, x, y)
}

func (v *desktopView) scaleViewport(stage ui.Rect, from, to ui.Point, scale float64) {
	maxScale := viewportMaxScale
	fitTarget := 0.0
	if v.viewFitMode {
		fitTarget = v.fitScreenZoomLevelForStage(stage)
		maxScale = max(maxScale, fitTarget)
	} else if v.viewScale > viewportMaxScale {
		maxScale = min(viewportMaxFitScale, max(viewportMaxScale, v.viewScale))
	}
	scale = min(maxScale, max(1, scale))
	oldScale := max(1, v.viewScale)
	oldX, oldY := v.clampedViewOffset(stage, oldScale, v.viewOffsetX, v.viewOffsetY)
	center := stage.Center()
	factor := float32(scale / oldScale)
	// The pixel under the previous midpoint follows the new midpoint.
	x := (oldX+center.X-from.X)*factor + to.X - center.X
	y := (oldY+center.Y-from.Y)*factor + to.Y - center.Y
	x, y = v.clampedViewOffset(stage, scale, x, y)
	v.followCursor = scale > viewportPanThreshold
	if scale <= viewportPanThreshold {
		v.viewFitMode = false
	} else if v.viewFitMode && math.Abs(scale-fitTarget) > fitZoomDeviationThreshold {
		v.viewFitMode = false
	}
	v.setViewport(scale, x, y)
}

func (v *desktopView) finishViewportPinch() {
	if v.viewScale <= viewportSnapToOne {
		v.userDismissedAutoZoom = true
		v.clearSavedViewport()
		v.resetViewport()
	} else {
		v.cancelFallbackPinch()
	}
}

func (v *desktopView) cancelFallbackPinch() {
	if v.pinchIdleCancel != nil {
		v.pinchIdleCancel()
		v.pinchIdleCancel = nil
	}
}

func (a *app) handlePinchFallback(p ui.Pinch, now time.Time) {
	scale := float64(p.Scale)
	v := &a.desktop
	if scale <= 0 || math.IsNaN(scale) || math.IsInf(scale, 0) || !v.open || v.notice != "" ||
		a.twoFinger.isActive() || a.pad.threeFingerDragging || !a.connected || !a.hasControl() || a.reconnecting || a.blackout || a.settings {
		return
	}
	a.gestureGen++
	a.pad.release(now, true)
	stage := a.vpadStageRect()
	center := ui.Point{X: p.X, Y: p.Y}
	previous := center
	if v.pinchIdleCancel != nil {
		previous = v.pinchCenter
		v.cancelFallbackPinch()
	}
	v.pinchCenter = center
	v.vpad.reset()
	v.scaleViewport(stage, previous, center, max(1, v.viewScale)*scale)
	a.maybeSyncAutoZoomQuality()
	if schedule := a.blurAfterFn(nil); schedule != nil {
		v.pinchIdleCancel = schedule(160*time.Millisecond, func() {
			v.pinchIdleCancel = nil
			v.finishViewportPinch()
			a.maybeSyncAutoZoomQuality()
		})
	}
}

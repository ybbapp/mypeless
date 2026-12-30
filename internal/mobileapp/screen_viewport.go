package mobileapp

import (
	"math"
	"time"

	"github.com/egoist/mygo/ui"
)

const (
	viewportPanThreshold   = 1.01
	viewportSnapToOne      = 1.12
	cursorFollowDeadzone   = 0.002
	cursorComfortBoxMargin = 0.25
)

func (v *desktopView) ensureViewportBadge() *ui.Signal[int] {
	if v.viewportBadge == nil {
		v.viewportBadge = ui.NewSignal(v.viewportBadgeLevel())
	}
	return v.viewportBadge
}

func (v *desktopView) resetViewport() {
	v.cancelFallbackPinch()
	v.followCursor = false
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
		v.viewportBadge.Set(v.viewportBadgeLevel())
	}
	if v.surface != nil {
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
	v := &a.desktop
	if v.notice != "" {
		return
	}
	target := min(4, max(1, scale))
	if target <= viewportPanThreshold {
		a.resetDesktopViewport()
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
	nx, ny := 0.5, 0.5
	if v.cursor.HasRemote {
		nx, ny = v.cursor.PredX, v.cursor.PredY
	}
	x, y := v.centeredViewOffset(a.vpadStageRect(), target, nx, ny)
	v.setViewport(target, x, y)
	a.refresh()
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
	scale = min(4, max(1, scale))
	oldScale := max(1, v.viewScale)
	oldX, oldY := v.clampedViewOffset(stage, oldScale, v.viewOffsetX, v.viewOffsetY)
	center := stage.Center()
	factor := float32(scale / oldScale)
	// The pixel under the previous midpoint follows the new midpoint.
	x := (oldX+center.X-from.X)*factor + to.X - center.X
	y := (oldY+center.Y-from.Y)*factor + to.Y - center.Y
	x, y = v.clampedViewOffset(stage, scale, x, y)
	v.followCursor = scale > viewportPanThreshold
	v.setViewport(scale, x, y)
}

func (v *desktopView) finishViewportPinch() {
	if v.viewScale <= viewportSnapToOne {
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
	if schedule := a.blurAfterFn(nil); schedule != nil {
		v.pinchIdleCancel = schedule(160*time.Millisecond, func() {
			v.pinchIdleCancel = nil
			v.finishViewportPinch()
		})
	}
}

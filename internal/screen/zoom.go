package screen

import (
	"math"
	"time"
)

type rect struct{ X, Y, Width, Height float64 }

type zoomCamera struct {
	width, height, zoom float64
	follow              bool
	centerX, centerY    float64
	applied             rect
}

func (camera *zoomCamera) setZoom(zoom float64, follow bool) {
	if math.IsNaN(zoom) {
		zoom = 1
	}
	zoom = min(4, max(1, zoom))
	if camera.zoom != zoom {
		camera.applied = rect{}
	}
	camera.zoom, camera.follow = zoom, follow
}

func (camera *zoomCamera) cropped() bool { return camera.zoom > 1.01 }

func (camera *zoomCamera) Update(cursorX, cursorY float64, dt time.Duration) (rect, bool) {
	first := camera.applied.Width == 0
	if !camera.cropped() {
		camera.applied = rect{0, 0, camera.width, camera.height}
		return camera.applied, first
	}
	width, height := camera.width/camera.zoom, camera.height/camera.zoom
	cursorX = min(camera.width, max(0, cursorX))
	cursorY = min(camera.height, max(0, cursorY))
	clamp := func(value, view, display float64) float64 {
		return min(display-view/2, max(view/2, value))
	}
	if first {
		camera.centerX = clamp(cursorX, width, camera.width)
		camera.centerY = clamp(cursorY, height, camera.height)
	} else if camera.follow && dt > 0 {
		target := func(center, cursor, view, display float64) float64 {
			margin := 0.2 * view
			return clamp(min(cursor+margin, max(cursor-margin, center)), view, display)
		}
		deltaX := target(camera.centerX, cursorX, width, camera.width) - camera.centerX
		deltaY := target(camera.centerY, cursorY, height, camera.height) - camera.centerY
		distance := math.Hypot(deltaX/width, deltaY/height)
		alpha := 1 - math.Exp(-dt.Seconds()*max(1, distance*2)/0.07)
		camera.centerX += alpha * deltaX
		camera.centerY += alpha * deltaY
	}
	next := rect{camera.centerX - width/2, camera.centerY - height/2, width, height}
	if !first && math.Hypot(next.X-camera.applied.X, next.Y-camera.applied.Y) < 1.5 {
		return camera.applied, false
	}
	camera.applied = next
	return next, true
}

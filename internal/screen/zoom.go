package screen

import (
	"math"
	"time"
)

type rect struct{ X, Y, Width, Height float64 }

// lensLayout describes the composited full-desktop backdrop plus floating
// cursor-magnifier lens in pixel coordinates (top-left origin).
type lensLayout struct {
	Active     bool
	Source     rect    // crop rectangle in capture pixel space
	Dest       rect    // floating lens rectangle in output pixel space
	Radius     float64 // rounded-corner radius in output pixels
	Border     float64 // luminous rim thickness in output pixels
	ShadowBlur float64 // drop-shadow blur radius in output pixels
}

type zoomCamera struct {
	width, height, zoom float64
	follow              bool
	centerX, centerY    float64
	initialized         bool
}

func (camera *zoomCamera) setZoom(zoom float64, follow bool) {
	if math.IsNaN(zoom) {
		zoom = 1
	}
	zoom = min(4, max(1, zoom))
	if camera.zoom != zoom {
		camera.initialized = false
	}
	camera.zoom, camera.follow = zoom, follow
}

func (camera *zoomCamera) cropped() bool { return camera.zoom > 1.01 }

// captureSize picks the ScreenCaptureKit capture dimensions. At 1x full screen
// it matches the encoder size directly; when the magnifier lens is active it
// captures the full display at crisp Retina/2K source resolution so the
// magnified lens patch renders 1:1 readable text without blurry upscaling.
func captureSize(displayW, displayH, outW, outH int, zoomed bool) (int, int) {
	if !zoomed || outW <= 0 || outH <= 0 {
		return outW, outH
	}
	longestDisplay := max(displayW, displayH, 1)
	longestOut := max(outW, outH, 1)
	// Target ~2x encoder long edge (or Retina 2x logical display), capped at
	// 2560 (or 3200 when output is already 1920+ for iPad Retina clarity).
	capLong := 2560
	if longestOut >= 1920 {
		capLong = 3200
	}
	targetLong := min(capLong, max(longestOut*2, min(longestDisplay*2, capLong)))
	targetLong = max(targetLong, longestOut)
	scale := func(size int) int {
		v := int(math.Round(float64(size) * float64(targetLong) / float64(longestOut)))
		return max(2, v&^1)
	}
	return scale(outW), scale(outH)
}

func clampCenter(value, view, total float64) float64 {
	half := view / 2
	if half >= total/2 {
		return total / 2
	}
	return min(total-half, max(half, value))
}

// lensGeometry computes the floating magnifier dimensions and logical source
// span in display points for the current zoom level.
func (camera *zoomCamera) lensGeometry(outW, outH int) (dstW, dstH, margin, srcWOpts, srcHOpts float64, ok bool) {
	if !camera.cropped() || camera.width <= 0 || camera.height <= 0 || outW <= 0 || outH <= 0 {
		return 0, 0, 0, 0, 0, false
	}
	fw, fh := float64(outW), float64(outH)

	// Generous floating lens footprint (58%-64% width) so UI text inside the
	// lens is clearly legible on a phone screen while ~40% of the full desktop
	// remains visible around it for spatial orientation.
	t := min(1, max(0, (camera.zoom-1.0)/2.0))
	lensWFrac := 0.50 + 0.14*t
	lensHFrac := 0.54 + 0.14*t
	dstW = math.Round(fw * lensWFrac)
	dstH = math.Round(fh * lensHFrac)
	margin = max(12.0, math.Round(min(fw, fh)*0.025))
	dstW = min(dstW, max(2, fw-2*margin))
	dstH = min(dstH, max(2, fh-2*margin))

	// Readability-capped source span in display logical points:
	// Keeps net magnification >= zoom while preventing wide 2.5K/4K monitors
	// from shrinking UI text to unreadable sizes on a phone screen.
	nomSrcW := (camera.width * lensWFrac) / camera.zoom
	maxReadablePts := 460.0 - 120.0*min(1, max(0, (camera.zoom-2.2)/0.8))
	minSrcW := min(220.0, camera.width*0.5)
	maxSrcW := camera.width * 0.85
	srcWOpts = min(maxSrcW, max(minSrcW, min(nomSrcW, maxReadablePts)))
	srcHOpts = srcWOpts * (dstH / dstW)
	if maxSrcH := camera.height * 0.85; srcHOpts > maxSrcH {
		srcHOpts = maxSrcH
		srcWOpts = srcHOpts * (dstW / dstH)
	}
	return dstW, dstH, margin, srcWOpts, srcHOpts, true
}

const zoomSettleEpsilonPts = 0.75

// needsSettle reports whether the camera center still lags behind the clamped
// cursor position and needs follow-up frames to finish centering after the
// cursor stops moving on an otherwise static desktop.
func (camera *zoomCamera) needsSettle(cursorX, cursorY float64, outW, outH int) bool {
	if !camera.follow || !camera.initialized {
		return false
	}
	_, _, _, srcWOpts, srcHOpts, ok := camera.lensGeometry(outW, outH)
	if !ok {
		return false
	}
	cursorX = min(camera.width, max(0, cursorX))
	cursorY = min(camera.height, max(0, cursorY))
	targetX := clampCenter(cursorX, srcWOpts, camera.width)
	targetY := clampCenter(cursorY, srcHOpts, camera.height)
	return math.Hypot(targetX-camera.centerX, targetY-camera.centerY) > zoomSettleEpsilonPts
}

// ComputeLens calculates the readable source crop centered as closely as
// possible on the cursor and the centered floating magnifier rectangle over
// the full-desktop background.
func (camera *zoomCamera) ComputeLens(cursorX, cursorY float64, capW, capH, outW, outH int, dt time.Duration) lensLayout {
	if capW <= 0 || capH <= 0 {
		return lensLayout{}
	}
	dstW, dstH, margin, srcWOpts, srcHOpts, ok := camera.lensGeometry(outW, outH)
	if !ok {
		return lensLayout{}
	}
	fw, fh := float64(outW), float64(outH)
	cw, ch := float64(capW), float64(capH)

	cursorX = min(camera.width, max(0, cursorX))
	cursorY = min(camera.height, max(0, cursorY))
	targetX := clampCenter(cursorX, srcWOpts, camera.width)
	targetY := clampCenter(cursorY, srcHOpts, camera.height)

	if !camera.initialized {
		camera.centerX = targetX
		camera.centerY = targetY
		camera.initialized = true
	} else if camera.follow && dt > 0 {
		deltaX := targetX - camera.centerX
		deltaY := targetY - camera.centerY
		if math.Hypot(deltaX, deltaY) <= zoomSettleEpsilonPts {
			camera.centerX = targetX
			camera.centerY = targetY
		} else {
			// Track directly toward the cursor center (no sticky deadzone):
			// gentle on tiny fine-aiming nudges, brisk on larger cursor moves,
			// and converging all the way to dead-center when settling.
			normDist := math.Hypot(deltaX/srcWOpts, deltaY/srcHOpts)
			tau := 0.055
			if normDist < 0.04 {
				tau = 0.095
			}
			alpha := 1 - math.Exp(-dt.Seconds()*max(1, normDist*3.2)/tau)
			camera.centerX = clampCenter(camera.centerX+alpha*deltaX, srcWOpts, camera.width)
			camera.centerY = clampCenter(camera.centerY+alpha*deltaY, srcHOpts, camera.height)
			if math.Hypot(targetX-camera.centerX, targetY-camera.centerY) <= zoomSettleEpsilonPts {
				camera.centerX = targetX
				camera.centerY = targetY
			}
		}
	} else {
		camera.centerX = clampCenter(camera.centerX, srcWOpts, camera.width)
		camera.centerY = clampCenter(camera.centerY, srcHOpts, camera.height)
	}

	// Map logical source rectangle to capture pixel coordinates.
	scaleX, scaleY := cw/camera.width, ch/camera.height
	srcW, srcH := srcWOpts*scaleX, srcHOpts*scaleY
	srcX := min(cw-srcW, max(0, (camera.centerX-srcWOpts/2)*scaleX))
	srcY := min(ch-srcH, max(0, (camera.centerY-srcHOpts/2)*scaleY))

	// Anchor floating lens smoothly over the tracked cursor position on the
	// full-desktop backdrop, clamped safely inside frame margins.
	dstCX := clampCenter((camera.centerX/camera.width)*fw, dstW+2*margin, fw)
	dstCY := clampCenter((camera.centerY/camera.height)*fh, dstH+2*margin, fh)
	dstX := math.Round(dstCX - dstW/2)
	dstY := math.Round(dstCY - dstH/2)

	radius := max(12.0, math.Round(min(dstW, dstH)*0.045))
	border := max(2.0, math.Round(min(fw, fh)*0.0035))
	shadowBlur := max(12.0, math.Round(min(fw, fh)*0.025))

	return lensLayout{
		Active:     true,
		Source:     rect{X: srcX, Y: srcY, Width: srcW, Height: srcH},
		Dest:       rect{X: dstX, Y: dstY, Width: dstW, Height: dstH},
		Radius:     radius,
		Border:     border,
		ShadowBlur: shadowBlur,
	}
}

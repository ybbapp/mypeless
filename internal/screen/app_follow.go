package screen

// appWindowInfo describes an on-screen window returned by CoreGraphics
// (ordered front-to-back in global display logical points).
type appWindowInfo struct {
	PID    int
	Layer  int
	Alpha  float64
	Bounds rect
}

func rectOverlapArea(a, b rect) float64 {
	left := max(a.X, b.X)
	top := max(a.Y, b.Y)
	right := min(a.X+a.Width, b.X+b.Width)
	bottom := min(a.Y+a.Height, b.Y+b.Height)
	if right <= left || bottom <= top {
		return 0
	}
	return (right - left) * (bottom - top)
}

func rectIntersection(a, b rect) (rect, bool) {
	left := max(a.X, b.X)
	top := max(a.Y, b.Y)
	right := min(a.X+a.Width, b.X+b.Width)
	bottom := min(a.Y+a.Height, b.Y+b.Height)
	if right <= left || bottom <= top {
		return rect{}, false
	}
	return rect{X: left, Y: top, Width: right - left, Height: bottom - top}, true
}

// findAppWindowOnDisplays returns the display hosting pid's frontmost normal
// visible window, along with that window's bounds. Windows are assumed to be
// ordered front-to-back (as returned by CGWindowListCopyWindowInfo).
func findAppWindowOnDisplays(pid int, windows []appWindowInfo, displays []displayInfo) (displayInfo, rect, bool) {
	if pid <= 0 || len(windows) == 0 || len(displays) == 0 {
		return displayInfo{}, rect{}, false
	}
	for _, w := range windows {
		if w.PID != pid || w.Layer != 0 || w.Alpha <= 0 {
			continue
		}
		if w.Bounds.Width <= 1 || w.Bounds.Height <= 1 {
			continue
		}
		// Prefer the display containing the window center.
		cx := w.Bounds.X + w.Bounds.Width/2
		cy := w.Bounds.Y + w.Bounds.Height/2
		for _, d := range displays {
			if pointInRect(cx, cy, d.Bounds) {
				return d, w.Bounds, true
			}
		}
		// Fall back to the display with the largest overlap area.
		var bestDisplay displayInfo
		bestArea := 0.0
		for _, d := range displays {
			if area := rectOverlapArea(w.Bounds, d.Bounds); area > bestArea {
				bestArea = area
				bestDisplay = d
			}
		}
		if bestArea > 0 {
			return bestDisplay, w.Bounds, true
		}
	}
	return displayInfo{}, rect{}, false
}

// cursorTargetForWindow picks a safe cursor landing point near the center of
// the window's visible intersection with the target display.
func cursorTargetForWindow(win, disp rect) (float64, float64) {
	if inter, ok := rectIntersection(win, disp); ok {
		return inter.X + inter.Width/2, inter.Y + inter.Height/2
	}
	return disp.X + disp.Width/2, disp.Y + disp.Height/2
}

// shouldFollowAppDisplay decides whether activating pid should switch the
// streamed display and warp the pointer into pid's foreground window.
func shouldFollowAppDisplay(currentDisplayID uint32, displays []displayInfo, pid int, windows []appWindowInfo) (targetID uint32, cursorX, cursorY float64, follow bool) {
	if len(displays) < 2 || pid <= 0 {
		return currentDisplayID, 0, 0, false
	}
	disp, win, ok := findAppWindowOnDisplays(pid, windows, displays)
	if !ok || disp.ID == currentDisplayID {
		return currentDisplayID, 0, 0, false
	}
	cx, cy := cursorTargetForWindow(win, disp.Bounds)
	return disp.ID, cx, cy, true
}

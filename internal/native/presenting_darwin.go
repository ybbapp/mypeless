package native

import (
	"math"

	"github.com/ebitengine/purego/objc"
)

// IsFullScreenOrPresenting uses only on-screen window metadata. Window titles
// and pixels, which would require Screen Recording permission, are unnecessary.
func IsFullScreenOrPresenting() bool {
	windows, err := loadWindowOrder()
	if err != nil {
		return false
	}
	displays, err := loadMouse()
	if err != nil {
		return false
	}
	var ids [64]uint32
	var count uint32
	if displays.displays(uint32(len(ids)), &ids[0], &count) != 0 || count == 0 {
		return false
	}
	if _, err := loadMacAPI(); err != nil {
		return false
	}
	defer autoreleasePool()()
	app := send[objc.ID](workspace(), "frontmostApplication")
	pid := send[int32](app, "processIdentifier")
	if pid <= 0 {
		return false
	}
	const onScreenWithoutDesktop = 1 | 16
	list := windows.copyList(onScreenWithoutDesktop, 0)
	if list == 0 {
		return false
	}
	defer windows.release(list)
	screens := make([]displayRect, 0, count)
	for _, id := range ids[:count] {
		screens = append(screens, displays.bounds(id))
	}
	for i := range send[int](objc.ID(list), "count") {
		window := send[objc.ID](objc.ID(list), "objectAtIndex:", i)
		owner := send[objc.ID](window, "objectForKey:", nsString("kCGWindowOwnerPID"))
		if send[int32](owner, "intValue") != pid {
			continue
		}
		bounds := send[objc.ID](window, "objectForKey:", nsString("kCGWindowBounds"))
		value := func(key string) float64 {
			return send[float64](send[objc.ID](bounds, "objectForKey:", nsString(key)), "doubleValue")
		}
		frame := displayRect{value("X"), value("Y"), value("Width"), value("Height")}
		for _, screen := range screens {
			if coversDisplay(frame, screen) {
				return true
			}
		}
	}
	return false
}

// A maximized window leaves space for the menu bar. A slideshow can occupy
// a secondary display and use a higher window layer than a document window.
func coversDisplay(window, screen displayRect) bool {
	return screen.Width > 0 && screen.Height > 0 &&
		math.Abs(window.X-screen.X) <= 1 &&
		math.Abs(window.Y-screen.Y) <= 1 &&
		math.Abs(window.Width-screen.Width) <= 1 &&
		math.Abs(window.Height-screen.Height) <= 1
}

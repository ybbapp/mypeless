//go:build darwin

package screen

import (
	"sync"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

var windowInfoAPI struct {
	copyList func(uint32, uint32) uintptr
	release  func(uintptr)
}

var loadWindowInfoAPI = sync.OnceValue(func() error {
	cg, err := framework("CoreGraphics")
	if err != nil {
		return err
	}
	cf, err := framework("CoreFoundation")
	if err != nil {
		return err
	}
	purego.RegisterLibFunc(&windowInfoAPI.copyList, cg, "CGWindowListCopyWindowInfo")
	purego.RegisterLibFunc(&windowInfoAPI.release, cf, "CFRelease")
	return nil
})

func nsStr(s string) objc.ID {
	return send[objc.ID](class("NSString"), "stringWithUTF8String:", s)
}

func dictFloat(dict objc.ID, key objc.ID) (float64, bool) {
	num := send[objc.ID](dict, "objectForKey:", key)
	if num == 0 {
		return 0, false
	}
	return send[float64](num, "doubleValue"), true
}

// listOnScreenWindows queries CoreGraphics for visible non-desktop windows in
// front-to-back order. Uses CGWindowListCopyWindowInfo so no extra macOS
// permission prompt is triggered beyond existing Screen Recording access.
func listOnScreenWindows() []appWindowInfo {
	if err := loadWindowInfoAPI(); err != nil {
		return nil
	}
	defer autoreleasePool()()
	// kCGWindowListOptionOnScreenOnly (1) | kCGWindowListExcludeDesktopElements (16)
	const opts = uint32(1 | 16)
	arr := windowInfoAPI.copyList(opts, 0)
	if arr == 0 {
		return nil
	}
	defer windowInfoAPI.release(arr)

	list := objc.ID(arr)
	count := send[int](list, "count")
	if count <= 0 {
		return nil
	}

	pidKey := nsStr("kCGWindowOwnerPID")
	layerKey := nsStr("kCGWindowLayer")
	alphaKey := nsStr("kCGWindowAlpha")
	boundsKey := nsStr("kCGWindowBounds")
	xKey := nsStr("X")
	yKey := nsStr("Y")
	wKey := nsStr("Width")
	hKey := nsStr("Height")

	out := make([]appWindowInfo, 0, min(count, 32))
	for i := range count {
		dict := send[objc.ID](list, "objectAtIndex:", i)
		if dict == 0 {
			continue
		}
		pidNum := send[objc.ID](dict, "objectForKey:", pidKey)
		if pidNum == 0 {
			continue
		}
		pid := send[int](pidNum, "intValue")
		if pid <= 0 {
			continue
		}
		layer := 0
		if layerNum := send[objc.ID](dict, "objectForKey:", layerKey); layerNum != 0 {
			layer = send[int](layerNum, "intValue")
		}
		alpha := 1.0
		if alphaNum := send[objc.ID](dict, "objectForKey:", alphaKey); alphaNum != 0 {
			alpha = send[float64](alphaNum, "doubleValue")
		}
		boundsDict := send[objc.ID](dict, "objectForKey:", boundsKey)
		if boundsDict == 0 {
			continue
		}
		x, okX := dictFloat(boundsDict, xKey)
		y, okY := dictFloat(boundsDict, yKey)
		w, okW := dictFloat(boundsDict, wKey)
		h, okH := dictFloat(boundsDict, hKey)
		if !okX || !okY || !okW || !okH {
			continue
		}
		out = append(out, appWindowInfo{
			PID:    pid,
			Layer:  layer,
			Alpha:  alpha,
			Bounds: rect{X: x, Y: y, Width: w, Height: h},
		})
	}
	return out
}

// FocusAppDisplay checks whether pid's foreground window sits on a different
// physical display than the current stream. If so, it smoothly moves the
// cursor into that window's visible center, switches the active stream display,
// and pushes updated screen state to the client.
func (service *streamer) FocusAppDisplay(pid int) (bool, uint32, error) {
	if pid <= 0 {
		return false, 0, nil
	}
	service.mu.Lock()
	run := service.current
	if run == nil {
		service.mu.Unlock()
		return false, 0, nil
	}
	currentID := run.displayID
	service.mu.Unlock()

	if loadGraphics() != nil {
		return false, currentID, nil
	}
	displays := activeDisplays()
	if len(displays) < 2 {
		return false, currentID, nil
	}
	windows := listOnScreenWindows()
	targetID, cx, cy, follow := shouldFollowAppDisplay(currentID, displays, pid, windows)
	if !follow {
		return false, currentID, nil
	}

	if loadDisplayCtrl() == nil && displayCtrl.warpCursor != nil {
		_ = displayCtrl.warpCursor(cgPoint{X: cx, Y: cy})
	}
	run.tracker.Reset(targetID)
	run.switchDisplay(targetID)
	return true, targetID, nil
}

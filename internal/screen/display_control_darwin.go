package screen

import (
	"errors"
	"fmt"
	"log"
	"slices"
	"sync"

	"github.com/ebitengine/purego"
	"github.com/ybbapp/mypeless/internal/domain"
)

const (
	cgConfigureForSession uint32 = 1
	cgEventTapHID         uint32 = 0
	cgEventMouseMoved     uint32 = 5
	cgEventSourceUserData uint32 = 42
	cgEventSourceStateHID int32  = 1
)

var displayCtrl struct {
	beginConfig    func(*uintptr) int32
	completeConfig func(uintptr, uint32) int32
	cancelConfig   func(uintptr) int32
	setEnabled     func(uintptr, uint32, bool) int32
	isBuiltin      func(uint32) bool
	warpCursor     func(cgPoint) int32
	createSource   func(int32) uintptr
	createMouse    func(uintptr, uint32, cgPoint, uint32) uintptr
	setInt         func(uintptr, uint32, int64)
	postEvent      func(uint32, uintptr)
	cfRelease      func(uintptr)
}

var loadDisplayCtrl = sync.OnceValue(func() error {
	if err := loadGraphics(); err != nil {
		return err
	}
	handle, err := framework("CoreGraphics")
	if err != nil {
		return err
	}
	cf, err := framework("CoreFoundation")
	if err != nil {
		return err
	}
	purego.RegisterLibFunc(&displayCtrl.beginConfig, handle, "CGBeginDisplayConfiguration")
	purego.RegisterLibFunc(&displayCtrl.completeConfig, handle, "CGCompleteDisplayConfiguration")
	purego.RegisterLibFunc(&displayCtrl.cancelConfig, handle, "CGCancelDisplayConfiguration")
	purego.RegisterLibFunc(&displayCtrl.isBuiltin, handle, "CGDisplayIsBuiltin")
	purego.RegisterLibFunc(&displayCtrl.warpCursor, handle, "CGWarpMouseCursorPosition")
	purego.RegisterLibFunc(&displayCtrl.createSource, handle, "CGEventSourceCreate")
	purego.RegisterLibFunc(&displayCtrl.createMouse, handle, "CGEventCreateMouseEvent")
	purego.RegisterLibFunc(&displayCtrl.setInt, handle, "CGEventSetIntegerValueField")
	purego.RegisterLibFunc(&displayCtrl.postEvent, handle, "CGEventPost")
	purego.RegisterLibFunc(&displayCtrl.cfRelease, cf, "CFRelease")
	// CGSConfigureDisplayEnabled is an undocumented private CoreGraphics /
	// SkyLight symbol used for session-scoped soft-disconnection of physical displays.
	if _, symErr := purego.Dlsym(handle, "CGSConfigureDisplayEnabled"); symErr == nil {
		purego.RegisterLibFunc(&displayCtrl.setEnabled, handle, "CGSConfigureDisplayEnabled")
	} else if sl, slErr := purego.Dlopen("/System/Library/PrivateFrameworks/SkyLight.framework/SkyLight", purego.RTLD_NOW|purego.RTLD_GLOBAL); slErr == nil {
		if _, slSymErr := purego.Dlsym(sl, "SLSConfigureDisplayEnabled"); slSymErr == nil {
			purego.RegisterLibFunc(&displayCtrl.setEnabled, sl, "SLSConfigureDisplayEnabled")
		}
	}
	return nil
})

func warpAndWakeCursor(x, y float64) {
	if loadDisplayCtrl() != nil || displayCtrl.warpCursor == nil {
		return
	}
	pos := cgPoint{X: x, Y: y}
	if displayCtrl.warpCursor(pos) != 0 {
		return
	}
	if displayCtrl.createMouse == nil || displayCtrl.postEvent == nil || displayCtrl.cfRelease == nil {
		return
	}
	var src uintptr
	if displayCtrl.createSource != nil {
		src = displayCtrl.createSource(cgEventSourceStateHID)
		if src != 0 {
			defer displayCtrl.cfRelease(src)
		}
	}
	ev := displayCtrl.createMouse(src, cgEventMouseMoved, pos, 0)
	if ev == 0 {
		return
	}
	defer displayCtrl.cfRelease(ev)
	if displayCtrl.setInt != nil {
		displayCtrl.setInt(ev, cgEventSourceUserData, domain.InjectedEventMarker)
	}
	displayCtrl.postEvent(cgEventTapHID, ev)
}

func (service *streamer) listDisplaysLocked(activeID uint32) []domain.ScreenDisplay {
	if loadGraphics() != nil {
		return nil
	}
	_ = loadDisplayCtrl()
	mainID := graphics.main()
	online := activeDisplays()
	slices.SortFunc(online, func(a, b displayInfo) int {
		if a.Bounds.X != b.Bounds.X {
			if a.Bounds.X < b.Bounds.X {
				return -1
			}
			return 1
		}
		if a.ID < b.ID {
			return -1
		}
		if a.ID > b.ID {
			return 1
		}
		return 0
	})
	seen := make(map[uint32]bool, len(online))
	out := make([]domain.ScreenDisplay, 0, len(online)+len(service.disabledDisplays))
	for i, d := range online {
		seen[d.ID] = true
		builtin := displayCtrl.isBuiltin != nil && displayCtrl.isBuiltin(d.ID)
		name := fmt.Sprintf("屏%d", i+1)
		if builtin {
			name = "内屏"
		}
		pw, ph := displayPixelSize(d.ID, int(d.Bounds.Width), int(d.Bounds.Height))
		var lw, lh int
		if d.Bounds.Width > 0 && d.Bounds.Height > 0 {
			lw, lh = int(d.Bounds.Width), int(d.Bounds.Height)
		}
		out = append(out, domain.ScreenDisplay{
			ID:            d.ID,
			Name:          name,
			Main:          d.ID == mainID,
			Builtin:       builtin,
			Enabled:       true,
			Active:        activeID != 0 && d.ID == activeID,
			Width:         pw,
			Height:        ph,
			LogicalWidth:  lw,
			LogicalHeight: lh,
		})
	}
	for id, saved := range service.disabledDisplays {
		if seen[id] {
			delete(service.disabledDisplays, id)
			continue
		}
		saved.Enabled = false
		saved.Active = false
		out = append(out, saved)
	}
	// Keep numbering clean if a non-builtin display was restored or disabled.
	extIdx := 1
	for i := range out {
		if !out[i].Builtin {
			out[i].Name = fmt.Sprintf("屏%d", extIdx)
			extIdx++
		}
	}
	return out
}

func (service *streamer) ListDisplays() []domain.ScreenDisplay {
	service.mu.Lock()
	defer service.mu.Unlock()
	var activeID uint32
	if service.current != nil {
		activeID = service.current.displayID
	}
	return service.listDisplaysLocked(activeID)
}

func applyDisplayEnabledTransaction(changes map[uint32]bool) error {
	if len(changes) == 0 {
		return nil
	}
	if err := loadDisplayCtrl(); err != nil {
		return err
	}
	if displayCtrl.setEnabled == nil {
		return errors.New("screen: display toggle unsupported")
	}
	var cfg uintptr
	if code := displayCtrl.beginConfig(&cfg); code != 0 || cfg == 0 {
		return fmt.Errorf("CGBeginDisplayConfiguration: %d", code)
	}
	for id, enabled := range changes {
		if code := displayCtrl.setEnabled(cfg, id, enabled); code != 0 {
			displayCtrl.cancelConfig(cfg)
			return fmt.Errorf("CGSConfigureDisplayEnabled(%d, %v): %d", id, enabled, code)
		}
	}
	if code := displayCtrl.completeConfig(cfg, cgConfigureForSession); code != 0 {
		return fmt.Errorf("CGCompleteDisplayConfiguration: %d", code)
	}
	return nil
}

// SelectDisplay switches the active screen stream to targetID (re-enabling it
// first if it was temporarily disabled) and moves the cursor to its center so
// cursor-based multi-display tracking stays locked onto the chosen screen.
func (service *streamer) SelectDisplay(targetID uint32) error {
	if targetID == 0 {
		return nil
	}
	service.mu.Lock()
	if _, wasDisabled := service.disabledDisplays[targetID]; wasDisabled {
		if err := applyDisplayEnabledTransaction(map[uint32]bool{targetID: true}); err != nil {
			service.mu.Unlock()
			return err
		}
		delete(service.disabledDisplays, targetID)
	}
	run := service.current
	service.mu.Unlock()

	if loadDisplayCtrl() == nil {
		b := graphics.bounds(targetID)
		if b.Width > 0 && b.Height > 0 {
			warpAndWakeCursor(b.X+b.Width/2, b.Y+b.Height/2)
		}
	}
	if run != nil {
		run.tracker.Reset(targetID)
		if run.displayID != targetID {
			run.switchDisplay(targetID)
		} else {
			service.publishStatusWithDisplays(run)
		}
	}
	return nil
}

// SoloDisplay temporarily disconnects all physical displays except keepID for
// the current session so macOS consolidates all windows onto keepID.
func (service *streamer) SoloDisplay(keepID uint32) error {
	service.mu.Lock()
	run := service.current
	if keepID == 0 && run != nil {
		keepID = run.displayID
	}
	if keepID == 0 {
		service.mu.Unlock()
		return nil
	}
	displays := service.listDisplaysLocked(keepID)
	// Ensure keepID exists and at least one other enabled display exists.
	var keepFound bool
	changes := make(map[uint32]bool)
	toRecord := make(map[uint32]domain.ScreenDisplay)
	for _, d := range displays {
		if d.ID == keepID {
			keepFound = true
			if !d.Enabled {
				changes[d.ID] = true
			}
			continue
		}
		if d.Enabled {
			changes[d.ID] = false
			toRecord[d.ID] = d
		}
	}
	if !keepFound || len(changes) == 0 {
		service.mu.Unlock()
		return nil
	}
	if err := applyDisplayEnabledTransaction(changes); err != nil {
		service.mu.Unlock()
		log.Printf("screen: solo display %d failed: %v", keepID, err)
		return err
	}
	if service.disabledDisplays == nil {
		service.disabledDisplays = make(map[uint32]domain.ScreenDisplay)
	}
	delete(service.disabledDisplays, keepID)
	for id, info := range toRecord {
		info.Enabled = false
		info.Active = false
		service.disabledDisplays[id] = info
	}
	service.ensureWakeObserverLocked()
	service.mu.Unlock()

	if run != nil {
		run.tracker.Reset(keepID)
		if run.displayID != keepID {
			run.switchDisplay(keepID)
		} else {
			service.publishStatusWithDisplays(run)
		}
	}
	return nil
}

// RestoreAllDisplays re-enables every physical display that Mypeless
// temporarily disabled during this session.
func (service *streamer) RestoreAllDisplays() error {
	service.mu.Lock()
	if len(service.disabledDisplays) == 0 {
		service.mu.Unlock()
		return nil
	}
	changes := make(map[uint32]bool, len(service.disabledDisplays))
	for id := range service.disabledDisplays {
		changes[id] = true
	}
	err := applyDisplayEnabledTransaction(changes)
	if err == nil {
		clear(service.disabledDisplays)
		service.stopWakeObserverLocked()
	}
	run := service.current
	service.mu.Unlock()
	if err != nil {
		log.Printf("screen: restore displays failed: %v", err)
		return err
	}
	if run != nil {
		service.publishStatusWithDisplays(run)
	}
	return nil
}

func (service *streamer) publishStatusWithDisplays(run *capture) {
	service.mu.Lock()
	if service.current != run {
		service.mu.Unlock()
		return
	}
	displays := service.listDisplaysLocked(run.displayID)
	service.mu.Unlock()

	run.frames.Lock()
	if run.closed {
		run.frames.Unlock()
		return
	}
	run.status.Displays = displays
	st := run.status
	run.frames.Unlock()
	run.onStatus(st)
}

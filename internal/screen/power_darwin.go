//go:build darwin

package screen

import (
	"fmt"
	"log"
	"sync"
	"time"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
	"github.com/ybbapp/mypeless/internal/domain"
)

// kIOPMUserActiveLocal declares local user activity so macOS wakes sleeping
// displays immediately without requiring a physical keystroke or mouse nudge.
const (
	kIOPMUserActiveLocal                          uint32 = 0
	kIOPMAssertionLevelOn                         uint32 = 255
	kIOPMAssertionTypePreventUserIdleDisplaySleep        = "PreventUserIdleDisplaySleep"
	kCFStringEncodingUTF8                         uint32 = 0x08000100
)

var powerAPI struct {
	declareActivity func(uintptr, uint32, *uint32) int32
	createAssertion func(uintptr, uint32, uintptr, *uint32) int32
	releaseAssert   func(uint32) int32
	displayIsAsleep func(uint32) uint32
	cfStrCreate     func(uintptr, string, uint32) uintptr
	cfRelease       func(uintptr)
	observerClass   objc.ID
}

var wakeObservers sync.Map

var loadPowerAPI = sync.OnceValue(func() error {
	iokit, err := framework("IOKit")
	if err != nil {
		return err
	}
	cf, err := framework("CoreFoundation")
	if err != nil {
		return err
	}
	// Ensure AppKit is loaded for NSWorkspace.
	_, _ = framework("AppKit")
	purego.RegisterLibFunc(&powerAPI.declareActivity, iokit, "IOPMAssertionDeclareUserActivity")
	purego.RegisterLibFunc(&powerAPI.createAssertion, iokit, "IOPMAssertionCreateWithName")
	purego.RegisterLibFunc(&powerAPI.releaseAssert, iokit, "IOPMAssertionRelease")
	purego.RegisterLibFunc(&powerAPI.cfStrCreate, cf, "CFStringCreateWithCString")
	purego.RegisterLibFunc(&powerAPI.cfRelease, cf, "CFRelease")
	if cg, cgErr := framework("CoreGraphics"); cgErr == nil {
		if _, symErr := purego.Dlsym(cg, "CGDisplayIsAsleep"); symErr == nil {
			purego.RegisterLibFunc(&powerAPI.displayIsAsleep, cg, "CGDisplayIsAsleep")
		}
	}
	cls, err := objc.RegisterClass(
		"MypelessWakeObserver",
		objc.GetClass("NSObject"),
		nil,
		nil,
		[]objc.MethodDef{
			{
				Cmd: objc.RegisterName("handleDidWake:"),
				Fn: func(self objc.ID, _ objc.SEL, note objc.ID) {
					if cb, ok := wakeObservers.Load(self); ok {
						if fn, ok := cb.(func()); ok && fn != nil {
							go fn()
						}
					}
				},
			},
		},
	)
	if err != nil {
		return err
	}
	powerAPI.observerClass = objc.ID(cls)
	return nil
})

func declareDisplayWakeWithID(reason string, prevID uint32) (uint32, error) {
	if err := loadPowerAPI(); err != nil {
		return prevID, err
	}
	if reason == "" {
		reason = "Mypeless remote desktop active"
	}
	cfReason := powerAPI.cfStrCreate(0, reason, kCFStringEncodingUTF8)
	if cfReason == 0 {
		return prevID, fmt.Errorf("screen: CFStringCreateWithCString failed")
	}
	defer powerAPI.cfRelease(cfReason)
	assertionID := prevID
	if code := powerAPI.declareActivity(cfReason, kIOPMUserActiveLocal, &assertionID); code != 0 {
		return prevID, fmt.Errorf("screen: IOPMAssertionDeclareUserActivity: %d", code)
	}
	return assertionID, nil
}

func createDisplaySleepAssertion(reason string) (uint32, error) {
	if err := loadPowerAPI(); err != nil {
		return 0, err
	}
	if reason == "" {
		reason = "Mypeless remote desktop active"
	}
	cfType := powerAPI.cfStrCreate(0, kIOPMAssertionTypePreventUserIdleDisplaySleep, kCFStringEncodingUTF8)
	if cfType == 0 {
		return 0, fmt.Errorf("screen: CFStringCreateWithCString(type) failed")
	}
	defer powerAPI.cfRelease(cfType)
	cfName := powerAPI.cfStrCreate(0, reason, kCFStringEncodingUTF8)
	if cfName == 0 {
		return 0, fmt.Errorf("screen: CFStringCreateWithCString(name) failed")
	}
	defer powerAPI.cfRelease(cfName)
	var id uint32
	if code := powerAPI.createAssertion(cfType, kIOPMAssertionLevelOn, cfName, &id); code != 0 {
		return 0, fmt.Errorf("screen: IOPMAssertionCreateWithName: %d", code)
	}
	return id, nil
}

func releaseDisplaySleepAssertion(id uint32) error {
	if id == 0 {
		return nil
	}
	if err := loadPowerAPI(); err != nil {
		return err
	}
	if code := powerAPI.releaseAssert(id); code != 0 {
		return fmt.Errorf("screen: IOPMAssertionRelease(%d): %d", id, code)
	}
	return nil
}

func isAnyDisplayAsleep() bool {
	if loadPowerAPI() != nil || powerAPI.displayIsAsleep == nil {
		return false
	}
	if loadGraphics() != nil {
		return false
	}
	mainID := graphics.main()
	if mainID != 0 && powerAPI.displayIsAsleep(mainID) != 0 {
		return true
	}
	for _, d := range activeDisplays() {
		if d.ID != 0 && d.ID != mainID && powerAPI.displayIsAsleep(d.ID) != 0 {
			return true
		}
	}
	return false
}

func (service *streamer) initSleepAssertionLocked() {
	if service.sleepAssertion.create == nil {
		service.sleepAssertion.create = createDisplaySleepAssertion
		service.sleepAssertion.release = releaseDisplaySleepAssertion
	}
}

func (service *streamer) acquireSleepAssertionLocked() {
	service.initSleepAssertionLocked()
	if err := service.sleepAssertion.Acquire("Mypeless remote desktop active"); err != nil {
		log.Printf("screen: PreventUserIdleDisplaySleep acquire failed: %v", err)
	}
}

func (service *streamer) releaseSleepAssertionLocked() {
	if err := service.sleepAssertion.Release(); err != nil {
		log.Printf("screen: PreventUserIdleDisplaySleep release failed: %v", err)
	}
}

// startWakeObserver registers for NSWorkspace.didWakeNotification on the
// shared workspace notification center. Call the returned stop func to clean up.
func startWakeObserver(callback func()) (func(), error) {
	if callback == nil {
		return func() {}, nil
	}
	if err := loadPowerAPI(); err != nil {
		return nil, err
	}
	defer autoreleasePool()()
	ws := send[objc.ID](class("NSWorkspace"), "sharedWorkspace")
	if ws == 0 {
		return nil, fmt.Errorf("screen: NSWorkspace unavailable")
	}
	nc := send[objc.ID](ws, "notificationCenter")
	if nc == 0 {
		return nil, fmt.Errorf("screen: NSWorkspace notificationCenter unavailable")
	}
	obs := send[objc.ID](powerAPI.observerClass, "new")
	if obs == 0 {
		return nil, fmt.Errorf("screen: failed to allocate wake observer")
	}
	wakeObservers.Store(obs, callback)
	noteName := nsStr("NSWorkspaceDidWakeNotification")
	send[objc.ID](nc, "addObserver:selector:name:object:", obs, objc.RegisterName("handleDidWake:"), noteName, objc.ID(0))
	var once sync.Once
	return func() {
		once.Do(func() {
			wakeObservers.Delete(obs)
			defer autoreleasePool()()
			send[objc.ID](nc, "removeObserver:", obs)
			release(obs)
		})
	}, nil
}

func (service *streamer) ensureWakeObserverLocked() {
	if service.stopWake != nil {
		return
	}
	stop, err := startWakeObserver(func() {
		service.mu.Lock()
		hasActive := service.current != nil
		service.mu.Unlock()
		_ = service.HandleSystemWake(hasActive)
	})
	if err != nil {
		log.Printf("screen: wake observer unavailable: %v", err)
		return
	}
	service.stopWake = stop
}

func (service *streamer) stopWakeObserverLocked() {
	if service.stopWake == nil || service.current != nil || len(service.disabledDisplays) > 0 {
		return
	}
	stop := service.stopWake
	service.stopWake = nil
	go stop()
}

// WakeDisplay declares user activity via IOKit to wake sleeping displays.
// Calls are rate-limited when the display is awake, and bypass the cooldown
// when the display is actually asleep. The returned assertionID is reused
// across consecutive declarations per Apple guidance.
func (service *streamer) WakeDisplay() error {
	asleep := isAnyDisplayAsleep()
	if !service.wakeLimiter.allowWithAsleep(asleep) {
		return nil
	}
	return service.declareWake()
}

func (service *streamer) wakeDisplayForce() error {
	_ = service.wakeLimiter.allowWithAsleep(true)
	return service.declareWake()
}

func (service *streamer) declareWake() error {
	service.activityMu.Lock()
	prevID := service.activityID
	service.activityMu.Unlock()
	nextID, err := declareDisplayWakeWithID("Mypeless remote desktop active", prevID)
	if err != nil {
		return err
	}
	service.activityMu.Lock()
	service.activityID = nextID
	service.activityMu.Unlock()
	return nil
}

// HandleSystemWake re-validates online displays and reconciles any
// session-scoped soft-disconnected displays after macOS wakes from sleep.
func (service *streamer) HandleSystemWake(hasActiveSession bool) error {
	service.mu.Lock()
	var disabledCopy map[uint32]domain.ScreenDisplay
	if len(service.disabledDisplays) > 0 {
		disabledCopy = make(map[uint32]domain.ScreenDisplay, len(service.disabledDisplays))
		for id, d := range service.disabledDisplays {
			disabledCopy[id] = d
		}
	}
	ws := wakeState{
		disabled: disabledCopy,
	}
	run := service.current
	if run != nil {
		ws.current = run.displayID
	}
	service.mu.Unlock()

	err := ws.handleSystemWake(hasActiveSession, wakeRecoveryDeps{
		listOnline: func() []displayInfo {
			if loadGraphics() != nil {
				return nil
			}
			return activeDisplays()
		},
		mainDisplayID: func() uint32 {
			if loadGraphics() != nil {
				return 0
			}
			return graphics.main()
		},
		applyEnabled: applyDisplayEnabledTransaction,
		switchDisplay: func(targetID uint32) {
			if run != nil {
				run.tracker.Reset(targetID)
				run.switchDisplay(targetID)
			}
		},
		refreshAndKeyframe: func() {
			if run != nil {
				service.mu.Lock()
				if service.current == run {
					run.policy.resetGrace(time.Now())
				}
				service.mu.Unlock()
				service.publishStatusWithDisplays(run)
				run.pending.Store(true)
				run.flushKeyframe()
			}
		},
		onWakeRestoreError: func(restoreErr error) {
			log.Printf("screen: wake restore displays failed: %v", restoreErr)
		},
	})

	service.mu.Lock()
	if len(disabledCopy) > 0 {
		for id := range disabledCopy {
			if _, stillDisabled := ws.disabled[id]; !stillDisabled {
				delete(service.disabledDisplays, id)
			}
		}
	}
	service.stopWakeObserverLocked()
	service.mu.Unlock()
	return err
}

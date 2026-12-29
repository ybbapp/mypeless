package hotkey

import (
	"context"
	"os"
	"runtime"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ybbapp/mypeless/internal/domain"
)

const (
	cgLeftMouseDown   = 1
	cgRightMouseDown  = 3
	cgRightMouseUp    = 4
	cgRightMouseDrag  = 7
	cgMouseMoved      = 5
	cgKeyDown         = 10
	cgKeyUp           = 11
	cgFlagsChanged    = 12
	cgTapTimeout      = 0xfffffffe
	cgTapUserInput    = 0xffffffff
	cgMouseClickState = 1
	cgAutoRepeat      = 8
	cgKeyCode         = 9
	cgSourcePID       = 41
	cgSourceUserData  = 42
	cgMaskShift       = 1 << 17
	cgMaskControl     = 1 << 18
	cgMaskAlternate   = 1 << 19
	cgMaskCommand     = 1 << 20
	cgMaskSecondaryFn = 1 << 23
)

type cgPoint struct{ X, Y float64 }

type tapAPI struct {
	valid    func(uintptr) bool
	create   func(uint32, uint32, uint32, uint64, uintptr, uintptr) uintptr
	enable   func(uintptr, bool)
	enabled  func(uintptr) bool
	flags    func(uintptr) uint64
	field    func(uintptr, uint32) int64
	location func(uintptr) cgPoint

	source       func(uintptr, uintptr, int) uintptr
	invalidate   func(uintptr)
	defaultMode  uintptr
	release      func(uintptr)
	current      func() uintptr
	addSource    func(uintptr, uintptr, uintptr)
	removeSource func(uintptr, uintptr, uintptr)
	runInMode    func(uintptr, float64, bool) int32
	stopLoop     func(uintptr)
}

var loadTap = sync.OnceValues(func() (*tapAPI, error) {
	const frameworks = "/System/Library/Frameworks/"
	cg, err := purego.Dlopen(frameworks+"CoreGraphics.framework/CoreGraphics", purego.RTLD_LAZY|purego.RTLD_LOCAL)
	if err != nil {
		return nil, err
	}
	cf, err := purego.Dlopen(frameworks+"CoreFoundation.framework/CoreFoundation", purego.RTLD_LAZY|purego.RTLD_LOCAL)
	if err != nil {
		return nil, err
	}
	mode, err := purego.Dlsym(cf, "kCFRunLoopDefaultMode")
	if err != nil {
		return nil, err
	}
	a := &tapAPI{defaultMode: **(**uintptr)(unsafe.Pointer(&mode))}
	purego.RegisterLibFunc(&a.valid, cf, "CFMachPortIsValid")
	purego.RegisterLibFunc(&a.create, cg, "CGEventTapCreate")
	purego.RegisterLibFunc(&a.enable, cg, "CGEventTapEnable")
	purego.RegisterLibFunc(&a.enabled, cg, "CGEventTapIsEnabled")
	purego.RegisterLibFunc(&a.flags, cg, "CGEventGetFlags")
	purego.RegisterLibFunc(&a.field, cg, "CGEventGetIntegerValueField")
	purego.RegisterLibFunc(&a.location, cg, "CGEventGetLocation")
	purego.RegisterLibFunc(&a.source, cf, "CFMachPortCreateRunLoopSource")
	purego.RegisterLibFunc(&a.invalidate, cf, "CFMachPortInvalidate")
	purego.RegisterLibFunc(&a.release, cf, "CFRelease")
	purego.RegisterLibFunc(&a.current, cf, "CFRunLoopGetCurrent")
	purego.RegisterLibFunc(&a.addSource, cf, "CFRunLoopAddSource")
	purego.RegisterLibFunc(&a.removeSource, cf, "CFRunLoopRemoveSource")
	purego.RegisterLibFunc(&a.runInMode, cf, "CFRunLoopRunInMode")
	purego.RegisterLibFunc(&a.stopLoop, cf, "CFRunLoopStop")
	return a, nil
})

type macTap struct {
	api    *tapAPI
	handle func(keyEvent) bool
	reset  func()
	quit   chan struct{}
	done   chan struct{}

	mu   sync.Mutex
	port uintptr
	loop uintptr

	swallowRight bool // accessed on the tap thread
}

var (
	taps       sync.Map
	tapIDs     atomic.Uintptr
	tapHandler = sync.OnceValue(func() uintptr { return purego.NewCallback(onCGEvent) })
)

func openEventTap(ctx context.Context, handle func(keyEvent) bool, reset func()) (eventTap, error) {
	a, err := loadTap()
	if err != nil {
		return nil, err
	}
	t := &macTap{api: a, handle: handle, reset: reset, quit: make(chan struct{}), done: make(chan struct{})}
	ready := make(chan error, 1)
	go t.run(ready)
	select {
	case err := <-ready:
		if err != nil {
			<-t.done
			return nil, err
		}
		return t, nil
	case <-ctx.Done():
		t.stop()
		return nil, ctx.Err()
	}
}

func (t *macTap) run(ready chan<- error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	defer close(t.done)

	a := t.api
	id := tapIDs.Add(1)
	taps.Store(id, t)
	defer taps.Delete(id)

	const eventMask = 1<<cgLeftMouseDown | 1<<cgRightMouseDown | 1<<cgRightMouseUp | 1<<cgRightMouseDrag | 1<<cgMouseMoved | 1<<cgKeyDown | 1<<cgKeyUp | 1<<cgFlagsChanged
	const session = 1
	port := a.create(session, 0, 0, eventMask, tapHandler(), id)
	if port == 0 {
		ready <- domain.TapCreateFailed
		return
	}
	defer a.release(port)
	defer a.invalidate(port)
	source := a.source(0, port, 0)
	if source == 0 {
		ready <- domain.TapSourceFailed
		return
	}
	defer a.release(source)
	mode := a.defaultMode

	loop := a.current()
	if loop == 0 || mode == 0 {
		ready <- domain.TapSourceFailed
		return
	}
	a.addSource(loop, source, mode)
	defer a.removeSource(loop, source, mode)
	a.enable(port, true)
	defer a.enable(port, false)
	if !a.valid(port) || !a.enabled(port) {
		ready <- domain.TapDisabled
		return
	}

	t.mu.Lock()
	t.port, t.loop = port, loop
	t.mu.Unlock()
	defer func() {
		t.mu.Lock()
		t.port, t.loop = 0, 0
		t.mu.Unlock()
	}()

	ready <- nil
	for {
		select {
		case <-t.quit:
			return
		default:
		}
		// Bound the wait in case Stop arrives just before entering the loop.
		const runFinished = 1
		if a.runInMode(mode, 0.25, false) == runFinished {
			t.reset()
			return
		}
	}
}

func (t *macTap) check() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.port == 0 || !t.api.valid(t.port) {
		return domain.TapLoopExited
	}
	if !t.api.enabled(t.port) {
		return domain.TapDisabled
	}
	return nil
}

func (t *macTap) stop() {
	close(t.quit)
	t.mu.Lock()
	if t.loop != 0 {
		t.api.stopLoop(t.loop)
	}
	t.mu.Unlock()
	<-t.done
}

var ownPID = int64(os.Getpid())

func isSelfInjectedEvent(a *tapAPI, event uintptr) bool {
	if event == 0 {
		return true
	}
	return a.field(event, cgSourceUserData) == domain.InjectedEventMarker ||
		a.field(event, cgSourcePID) == ownPID
}

// If the press exited selection, consume the rest of that same click even
// after the panel goes away. A later right-click belongs to the target app.
func (t *macTap) handleVisualSelectRightClick(kind uint32) bool {
	switch kind {
	case cgRightMouseDown:
		t.swallowRight = cancelVisualSelect()
	case cgRightMouseUp:
		swallow := t.swallowRight
		t.swallowRight = false
		return swallow
	}
	return t.swallowRight
}

func onCGEvent(_ uintptr, kind uint32, event, id uintptr) uintptr {
	value, ok := taps.Load(id)
	if !ok {
		return event
	}
	t := value.(*macTap)
	var action keyAction
	switch kind {
	case cgTapTimeout, cgTapUserInput:
		t.reset()
		t.mu.Lock()
		if t.port != 0 {
			t.api.enable(t.port, true)
		}
		t.mu.Unlock()
		return event
	case cgMouseMoved:
		if MouseShakeActive() && !MouseShakeSuspended() && t.api.location != nil {
			pt := t.api.location(event)
			ProcessMouseMove2D(pt.X, pt.Y, time.Now())
		}
		return event
	case cgLeftMouseDown:
		if MouseShakeActive() && !MouseShakeSuspended() {
			flags := t.api.flags(event)
			if flags&cgMaskAlternate != 0 && t.api.field(event, cgMouseClickState) == 2 {
				ProcessOptionDoubleClick(2, true)
			}
		}
		return event
	case cgRightMouseDown, cgRightMouseUp, cgRightMouseDrag:
		if !isSelfInjectedEvent(t.api, event) && t.handleVisualSelectRightClick(kind) {
			return 0
		}
		return event
	case cgKeyDown:
		action = keyDown
	case cgKeyUp:
		action = keyUp
	case cgFlagsChanged:
		action = flagsChanged
	default:
		return event
	}
	a := t.api
	if isSelfInjectedEvent(a, event) {
		return event
	}
	keyCode := uint16(a.field(event, cgKeyCode))
	// Highest-priority Esc interception: when the visual selection overlay is
	// open, swallow Esc here so it only closes the overlay and never cancels
	// the active voice recording.
	if handleVisualSelectEsc(keyCode, action) {
		return 0
	}
	flags := a.flags(event)
	if t.handle(keyEvent{
		action: action, key: keyCode,
		mods: macModifiers(flags), sides: sides(flags & 0x207f),
		repeat: action == keyDown && a.field(event, cgAutoRepeat) != 0,
		at:     time.Now(),
	}) {
		return 0
	}
	return event
}

func macModifiers(flags uint64) modifiers {
	var mods modifiers
	for _, entry := range [...]struct {
		mask uint64
		mod  modifiers
	}{
		{cgMaskCommand, command}, {cgMaskControl, control}, {cgMaskAlternate, option},
		{cgMaskShift, shift}, {cgMaskSecondaryFn, fn},
	} {
		if flags&entry.mask != 0 {
			mods |= entry.mod
		}
	}
	return mods
}

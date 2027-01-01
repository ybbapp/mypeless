package native

import (
	"context"
	"errors"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf16"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
	"github.com/ybbapp/mypeless/internal/domain"
)

var _ domain.RemoteDesktop = (*bridge)(nil)
var _ domain.RemoteModifierController = (*bridge)(nil)
var _ domain.RemoteVolumeReader = (*bridge)(nil)
var _ domain.ScreenGeometryDesktop = (*bridge)(nil)
var errRemote = errors.New("invalid remote input")
var errEvent = errors.New("could not create remote event")

type point struct{ X, Y float64 }
type displayRect struct{ X, Y, Width, Height float64 }

type mouseAPI struct {
	create      func(uintptr) uintptr
	location    func(uintptr) point
	mouse       func(uintptr, uint32, point, uint32) uintptr
	setInt      func(uintptr, uint32, int64)
	scroll      func(uintptr, uint32, uint32, int32, int32, int32) uintptr
	displays    func(uint32, *uint32, *uint32) int32
	bounds      func(uint32) displayRect
	mainDisplay func() uint32
	warp        func(point) int32
}

var loadMouse = sync.OnceValues(func() (*mouseAPI, error) {
	cg, err := loadFramework("CoreGraphics")
	if err != nil {
		return nil, err
	}
	api := new(mouseAPI)
	purego.RegisterLibFunc(&api.create, cg, "CGEventCreate")
	purego.RegisterLibFunc(&api.location, cg, "CGEventGetLocation")
	purego.RegisterLibFunc(&api.mouse, cg, "CGEventCreateMouseEvent")
	purego.RegisterLibFunc(&api.setInt, cg, "CGEventSetIntegerValueField")
	purego.RegisterLibFunc(&api.scroll, cg, "CGEventCreateScrollWheelEvent2")
	purego.RegisterLibFunc(&api.displays, cg, "CGGetActiveDisplayList")
	purego.RegisterLibFunc(&api.bounds, cg, "CGDisplayBounds")
	purego.RegisterLibFunc(&api.mainDisplay, cg, "CGMainDisplayID")
	purego.RegisterLibFunc(&api.warp, cg, "CGWarpMouseCursorPosition")
	return api, nil
})

type mouseState struct {
	mu                  sync.Mutex
	api                 *mouseAPI
	source              uintptr
	fracX, fracY        float64
	needsCursorWake     atomic.Bool
	leftDown, rightDown bool
	modMu               sync.Mutex
	heldMods            uint64
	heldModList         []domain.RemoteModifier
}

func (desk *macDesktop) ensureMouseSourceLocked() uintptr {
	if desk.mouse.source != 0 {
		return desk.mouse.source
	}
	if desk.api == nil || desk.api.createSource == nil {
		return 0
	}
	source := desk.api.createSource(cgEventSourceStateHIDSystem)
	if source == 0 {
		source = desk.api.createSource(cgEventSourceStateCombinedSession)
	}
	desk.mouse.source = source
	return source
}

func (desk *macDesktop) isScreenLocked() bool {
	if desk.screenLockedFn != nil {
		return desk.screenLockedFn()
	}
	return isSessionScreenLocked(desk.api)
}

func (desk *macDesktop) isSecureInput() bool {
	if desk.secureInputFn != nil {
		return desk.secureInputFn()
	}
	if desk.api != nil && desk.secureInputEnabled() {
		return true
	}
	return desk.isFocusedSecureField()
}

func (desk *macDesktop) isFocusedSecureField() bool {
	a := desk.api
	if a == nil || a.axTrusted == nil || a.axCreateApp == nil || a.axCopy == nil ||
		a.release == nil || a.typeID == nil || a.stringTypeID == nil || !a.axTrusted() {
		return false
	}
	defer autoreleasePool()()
	app := send[objc.ID](workspace(), "frontmostApplication")
	if app == 0 {
		return false
	}
	pid := send[int32](app, "processIdentifier")
	if pid <= 0 {
		return false
	}
	appRef := a.axCreateApp(pid)
	if appRef == 0 {
		return false
	}
	defer a.release(appRef)
	if a.axTimeout != nil {
		a.axTimeout(appRef, 0.1)
	}
	elem, status := a.copyAX(appRef, "AXFocusedUIElement")
	if status != 0 || elem == 0 {
		return false
	}
	defer a.release(elem)
	if a.axTimeout != nil {
		a.axTimeout(elem, 0.1)
	}
	if subrole, _ := a.axStringPresent(elem, axSubrole); subrole == axSecureTextField {
		return true
	}
	if role, _ := a.axStringPresent(elem, axRole); role == axSecureTextField {
		return true
	}
	return false
}

func (b *bridge) remote(ctx context.Context) (*macDesktop, error) {
	backend, err := b.backend(ctx)
	if err != nil {
		return nil, err
	}
	desk, ok := backend.(*macDesktop)
	if !ok {
		return nil, errors.ErrUnsupported
	}
	if !desk.api.axTrusted() {
		desk.mouse.mu.Lock()
		desk.mouse.leftDown, desk.mouse.rightDown = false, false
		desk.mouse.mu.Unlock()
		desk.clearHeldModifiers()
		return nil, domain.ErrPermissionRequired
	}
	return desk, nil
}

func (b *bridge) withMouse(ctx context.Context, run func(*macDesktop, *mouseAPI) error) error {
	desk, err := b.remote(ctx)
	if err != nil {
		return err
	}
	desk.mouse.mu.Lock()
	defer desk.mouse.mu.Unlock()
	if desk.mouse.api == nil {
		desk.mouse.api, err = loadMouse()
		if err != nil {
			return err
		}
	}
	return run(desk, desk.mouse.api)
}

func clampDelta(dx, dy, limit float64) (point, error) {
	if math.IsNaN(dx) || math.IsNaN(dy) || math.IsInf(dx, 0) || math.IsInf(dy, 0) {
		return point{}, errRemote
	}
	return point{max(-limit, min(dx, limit)), max(-limit, min(dy, limit))}, nil
}

func (api *mouseAPI) constrain(pos point) (point, error) {
	var ids [64]uint32
	var count uint32
	if api.displays(uint32(len(ids)), &ids[0], &count) != 0 || count == 0 {
		return point{}, errEvent
	}
	var nearest point
	best := math.Inf(1)
	for _, id := range ids[:count] {
		rect := api.bounds(id)
		candidate := point{
			max(rect.X, min(pos.X, rect.X+rect.Width-1)),
			max(rect.Y, min(pos.Y, rect.Y+rect.Height-1)),
		}
		if candidate == pos {
			return pos, nil
		}
		if distance := math.Hypot(candidate.X-pos.X, candidate.Y-pos.Y); distance < best {
			nearest, best = candidate, distance
		}
	}
	return nearest, nil
}

func (desk *macDesktop) postMouse(api *mouseAPI, kind, button uint32, click int64, delta point) error {
	current := api.create(0)
	if current == 0 {
		return errEvent
	}
	pos := api.location(current)
	desk.api.release(current)
	var intDX, intDY int64
	if kind >= 5 {
		totalX := desk.mouse.fracX + delta.X
		totalY := desk.mouse.fracY + delta.Y
		intDX = int64(math.Round(totalX))
		intDY = int64(math.Round(totalY))
		desk.mouse.fracX = totalX - float64(intDX)
		desk.mouse.fracY = totalY - float64(intDY)
		if intDX == 0 && intDY == 0 {
			if !desk.mouse.needsCursorWake.Swap(false) {
				return nil
			}
			// First mouse move after keyboard injection must carry a non-zero
			// delta so WindowServer unhides the cursor cleanly, matching the
			// direction of the user's incoming nudge rather than stale residue.
			dirX, dirY := delta.X, delta.Y
			if dirX == 0 && dirY == 0 {
				dirX, dirY = totalX, totalY
			}
			if dirY != 0 && dirX == 0 {
				if dirY < 0 {
					intDY = -1
				} else {
					intDY = 1
				}
			} else if dirX < 0 {
				intDX = -1
			} else {
				intDX = 1
			}
			desk.mouse.fracX = 0
			desk.mouse.fracY = 0
		} else {
			desk.mouse.needsCursorWake.Store(false)
		}
		var err error
		pos, err = api.constrain(point{pos.X + float64(intDX), pos.Y + float64(intDY)})
		if err != nil {
			return err
		}
	}
	source := desk.ensureMouseSourceLocked()
	event := api.mouse(source, kind, pos, button)
	if event == 0 {
		return errEvent
	}
	defer desk.api.release(event)
	if kind >= 5 {
		api.setInt(event, 4, intDX)
		api.setInt(event, 5, intDY)
	} else {
		api.setInt(event, 1, click)
	}
	api.setInt(event, cgEventSourceUserData, domain.InjectedEventMarker)
	if held := desk.heldModifiersMask(); held != 0 && desk.api.setFlags != nil {
		desk.api.setFlags(event, desk.physicalFlags()|held)
	}
	desk.api.postEvent(cgEventTapHID, event)
	return nil
}

func (desk *macDesktop) postWarpWake(api *mouseAPI, pos point) error {
	source := desk.ensureMouseSourceLocked()
	event := api.mouse(source, 5, pos, 0)
	if event == 0 {
		return errEvent
	}
	defer desk.api.release(event)
	api.setInt(event, cgEventSourceUserData, domain.InjectedEventMarker)
	if held := desk.heldModifiersMask(); held != 0 && desk.api.setFlags != nil {
		desk.api.setFlags(event, desk.physicalFlags()|held)
	}
	desk.api.postEvent(cgEventTapHID, event)
	return nil
}

func (b *bridge) MoveMouse(ctx context.Context, dx, dy float64) error {
	return b.withMouse(ctx, func(desk *macDesktop, api *mouseAPI) error {
		delta, err := clampDelta(dx, dy, 400)
		if err != nil {
			return err
		}
		kind, button := uint32(5), uint32(0)
		if desk.mouse.leftDown {
			kind = 6
		} else if desk.mouse.rightDown {
			kind, button = 7, 1
		}
		return desk.postMouse(api, kind, button, 0, delta)
	})
}

func (b *bridge) DisplayRects(ctx context.Context) ([]domain.DisplayRect, error) {
	var rects []domain.DisplayRect
	err := b.withMouse(ctx, func(_ *macDesktop, api *mouseAPI) error {
		var ids [64]uint32
		var count uint32
		if api.displays(uint32(len(ids)), &ids[0], &count) != 0 || count == 0 {
			return errEvent
		}
		mainID := api.mainDisplay()
		rects = make([]domain.DisplayRect, 0, count)
		for _, id := range ids[:count] {
			r := api.bounds(id)
			rects = append(rects, domain.DisplayRect{
				X:       r.X,
				Y:       r.Y,
				Width:   r.Width,
				Height:  r.Height,
				Primary: id == mainID,
			})
		}
		return nil
	})
	return rects, err
}

func (b *bridge) CursorPos(ctx context.Context) (float64, float64, error) {
	var pos point
	err := b.withMouse(ctx, func(desk *macDesktop, api *mouseAPI) error {
		current := api.create(0)
		if current == 0 {
			return errEvent
		}
		pos = api.location(current)
		desk.api.release(current)
		return nil
	})
	return pos.X, pos.Y, err
}

func (b *bridge) WarpCursor(ctx context.Context, x, y float64) error {
	if math.IsNaN(x) || math.IsNaN(y) || math.IsInf(x, 0) || math.IsInf(y, 0) {
		return errRemote
	}
	return b.withMouse(ctx, func(desk *macDesktop, api *mouseAPI) error {
		pos, err := api.constrain(point{X: x, Y: y})
		if err != nil {
			return err
		}
		if api.warp(pos) != 0 {
			return errEvent
		}
		desk.mouse.fracX = 0
		desk.mouse.fracY = 0
		desk.mouse.needsCursorWake.Store(false)
		return desk.postWarpWake(api, pos)
	})
}

func (b *bridge) ScrollWheel(ctx context.Context, dx, dy float64) error {
	return b.withMouse(ctx, func(desk *macDesktop, api *mouseAPI) error {
		delta, err := clampDelta(dx, dy, 300)
		if err != nil {
			return err
		}
		source := desk.ensureMouseSourceLocked()
		event := api.scroll(source, 0, 2, int32(math.Round(delta.Y)), int32(math.Round(delta.X)), 0)
		if event == 0 {
			return errEvent
		}
		defer desk.api.release(event)
		api.setInt(event, cgEventSourceUserData, domain.InjectedEventMarker)
		if held := desk.heldModifiersMask(); held != 0 && desk.api.setFlags != nil {
			desk.api.setFlags(event, desk.physicalFlags()|held)
		}
		desk.api.postEvent(cgEventTapHID, event)
		return nil
	})
}

func (desk *macDesktop) setButton(api *mouseAPI, button domain.RemoteMouseButton, down bool, click int64) error {
	pressed, index := &desk.mouse.leftDown, uint32(0)
	if button == domain.RemoteRight {
		pressed, index = &desk.mouse.rightDown, 1
	} else if button != domain.RemoteLeft {
		return errRemote
	}
	if *pressed == down {
		return nil
	}
	kind := 1 + 2*index
	if !down {
		kind++
	}
	if err := desk.postMouse(api, kind, index, click, point{}); err != nil {
		return err
	}
	*pressed = down
	return nil
}

func (b *bridge) MouseClick(ctx context.Context, button domain.RemoteMouseButton, count int) error {
	return b.withMouse(ctx, func(desk *macDesktop, api *mouseAPI) error {
		if count < 1 || count > 2 || desk.mouse.leftDown || desk.mouse.rightDown {
			return errRemote
		}
		for click := int64(1); click <= int64(count); click++ {
			if err := desk.setButton(api, button, true, click); err != nil {
				return err
			}
			if err := desk.setButton(api, button, false, click); err != nil {
				return err
			}
		}
		return nil
	})
}

func (b *bridge) MouseDown(ctx context.Context, button domain.RemoteMouseButton) error {
	return b.withMouse(ctx, func(desk *macDesktop, api *mouseAPI) error { return desk.setButton(api, button, true, 1) })
}

func (b *bridge) MouseUp(ctx context.Context, button domain.RemoteMouseButton) error {
	return b.withMouse(ctx, func(desk *macDesktop, api *mouseAPI) error { return desk.setButton(api, button, false, 1) })
}

func (b *bridge) ReleaseMouseButtons(ctx context.Context) error {
	return b.withMouse(ctx, func(desk *macDesktop, api *mouseAPI) error {
		err := errors.Join(desk.setButton(api, domain.RemoteLeft, false, 1), desk.setButton(api, domain.RemoteRight, false, 1))
		desk.mouse.leftDown, desk.mouse.rightDown = false, false
		return err
	})
}

var keyCodes = map[string]uint16{
	"a": 0, "s": 1, "d": 2, "f": 3, "h": 4, "g": 5, "z": 6, "x": 7, "c": 8, "v": 9, "b": 11, "q": 12, "w": 13, "e": 14, "r": 15, "y": 16, "t": 17,
	"1": 18, "2": 19, "3": 20, "4": 21, "6": 22, "5": 23, "=": 24, "9": 25, "7": 26, "-": 27, "8": 28, "0": 29,
	"]": 30, "o": 31, "u": 32, "[": 33, "i": 34, "p": 35, "enter": 36, "l": 37, "j": 38, "'": 39, "k": 40, ";": 41, "\\": 42, ",": 43, "/": 44, "n": 45, "m": 46, ".": 47, "tab": 48, "space": 49, "`": 50, "backspace": 51, "escape": 53,
	"home": 115, "pageup": 116, "delete": 117, "end": 119, "pagedown": 121, "left": 123, "right": 124, "down": 125, "up": 126,
}
var modifierMasks = map[domain.RemoteModifier]uint64{"cmd": 1 << 20, "opt": 1 << 19, "ctrl": 1 << 18, "shift": 1 << 17}

const (
	cgFlagMaskDeviceLeftCtrl  uint64 = 0x01 // NX_DEVICELCTLKEYMASK
	cgFlagMaskDeviceLeftShift uint64 = 0x02 // NX_DEVICELSHIFTKEYMASK
	cgFlagMaskDeviceLeftOpt   uint64 = 0x20 // NX_DEVICELALTKEYMASK
	cgFlagMaskAllDeviceMods   uint64 = 0x01 | 0x02 | 0x04 | 0x08 | 0x10 | 0x20 | 0x40 | 0x2000
	cgFlagMaskAllManagedMods  uint64 = cgFlagMaskModifiers | cgFlagMaskAllDeviceMods

	keyCodeLeftShift uint16 = 56
	keyCodeLeftOpt   uint16 = 58
	keyCodeLeftCtrl  uint16 = 59
)

type remoteModifierSpec struct {
	mod        domain.RemoteModifier
	keyCode    uint16
	stdMask    uint64
	deviceMask uint64
}

func (s remoteModifierSpec) fullMask() uint64 {
	return s.stdMask | s.deviceMask
}

var remoteModifierOrder = [...]remoteModifierSpec{
	{mod: domain.RemoteCmd, keyCode: keyCodeLeftCmd, stdMask: cgFlagMaskCommand, deviceMask: cgFlagMaskDeviceLeftCmd},
	{mod: domain.RemoteOpt, keyCode: keyCodeLeftOpt, stdMask: cgFlagMaskOption, deviceMask: cgFlagMaskDeviceLeftOpt},
	{mod: domain.RemoteCtrl, keyCode: keyCodeLeftCtrl, stdMask: cgFlagMaskControl, deviceMask: cgFlagMaskDeviceLeftCtrl},
	{mod: domain.RemoteShift, keyCode: keyCodeLeftShift, stdMask: cgFlagMaskShift, deviceMask: cgFlagMaskDeviceLeftShift},
}

func remoteModifierSpecByMod(mod domain.RemoteModifier) (remoteModifierSpec, bool) {
	for _, spec := range remoteModifierOrder {
		if spec.mod == mod {
			return spec, true
		}
	}
	return remoteModifierSpec{}, false
}

func normalizeRemoteModifiers(mods []domain.RemoteModifier) (uint64, []domain.RemoteModifier, error) {
	var mask uint64
	for _, mod := range mods {
		spec, ok := remoteModifierSpecByMod(mod)
		if !ok {
			return 0, nil, errRemote
		}
		mask |= spec.fullMask()
	}
	ordered := make([]domain.RemoteModifier, 0, len(remoteModifierOrder))
	for _, spec := range remoteModifierOrder {
		if mask&spec.stdMask != 0 {
			ordered = append(ordered, spec.mod)
		}
	}
	return mask, ordered, nil
}

func (desk *macDesktop) physicalFlags() uint64 {
	if desk.api == nil || desk.api.sourceFlagsState == nil {
		return 0
	}
	return desk.api.sourceFlagsState(cgEventSourceStateHIDSystem)
}

func (desk *macDesktop) createModifierSource() uintptr {
	if desk.api == nil || desk.api.createSource == nil {
		return 0
	}
	source := desk.api.createSource(cgEventSourceStateCombinedSession)
	if source == 0 {
		source = desk.api.createSource(cgEventSourceStatePrivate)
	}
	return source
}

func (desk *macDesktop) postFlagsChanged(source uintptr, keyCode uint16, down bool, flags uint64) error {
	ev := desk.api.createKey(source, keyCode, down)
	if ev == 0 {
		return errEvent
	}
	defer desk.api.release(ev)
	if desk.api.setEventType != nil {
		desk.api.setEventType(ev, cgEventFlagsChanged)
	}
	if desk.api.setFlags != nil {
		desk.api.setFlags(ev, flags)
	}
	if desk.api.setInt != nil {
		desk.api.setInt(ev, cgEventSourceUserData, domain.InjectedEventMarker)
	}
	desk.api.postEvent(cgEventTapHID, ev)
	desk.mouse.needsCursorWake.Store(true)
	return nil
}

func (desk *macDesktop) heldModifiersMask() uint64 {
	desk.mouse.modMu.Lock()
	mask := desk.mouse.heldMods
	desk.mouse.modMu.Unlock()
	return mask
}

func (desk *macDesktop) clearHeldModifiers() {
	desk.mouse.modMu.Lock()
	desk.mouse.heldMods = 0
	desk.mouse.heldModList = nil
	desk.mouse.modMu.Unlock()
}

func (desk *macDesktop) syncHeldModifiersLocked(mask uint64) {
	desk.mouse.heldMods = mask
	if mask == 0 {
		desk.mouse.heldModList = nil
		return
	}
	list := make([]domain.RemoteModifier, 0, len(remoteModifierOrder))
	for _, spec := range remoteModifierOrder {
		if mask&spec.stdMask != 0 {
			list = append(list, spec.mod)
		}
	}
	desk.mouse.heldModList = list
}

func (desk *macDesktop) cloneHeldModifiersLocked() []domain.RemoteModifier {
	if len(desk.mouse.heldModList) == 0 {
		return []domain.RemoteModifier{}
	}
	return slices.Clone(desk.mouse.heldModList)
}

func (b *bridge) SetRemoteModifiers(ctx context.Context, mods []domain.RemoteModifier) ([]domain.RemoteModifier, error) {
	desk, err := b.remote(ctx)
	if err != nil {
		return nil, err
	}
	if desk.appSwitch != nil && desk.appSwitch.Active() {
		return nil, domain.ErrBusy
	}
	targetMask, _, err := normalizeRemoteModifiers(mods)
	if err != nil {
		return nil, err
	}

	desk.mouse.modMu.Lock()
	defer desk.mouse.modMu.Unlock()

	if desk.mouse.heldMods == targetMask {
		return desk.cloneHeldModifiersLocked(), nil
	}

	nonManaged := desk.physicalFlags() &^ cgFlagMaskAllManagedMods
	source := desk.createModifierSource()
	if source != 0 {
		defer desk.api.release(source)
	}

	currentMask := desk.mouse.heldMods
	// Release removed modifiers first (reverse canonical order).
	for i := len(remoteModifierOrder) - 1; i >= 0; i-- {
		spec := remoteModifierOrder[i]
		if currentMask&spec.stdMask != 0 && targetMask&spec.stdMask == 0 {
			nextMask := currentMask &^ spec.fullMask()
			if err := desk.postFlagsChanged(source, spec.keyCode, false, nonManaged|nextMask); err != nil {
				desk.syncHeldModifiersLocked(currentMask)
				return desk.cloneHeldModifiersLocked(), err
			}
			currentMask = nextMask
		}
	}
	// Press newly added modifiers in canonical order.
	for _, spec := range remoteModifierOrder {
		if currentMask&spec.stdMask == 0 && targetMask&spec.stdMask != 0 {
			nextMask := currentMask | spec.fullMask()
			if err := desk.postFlagsChanged(source, spec.keyCode, true, nonManaged|nextMask); err != nil {
				desk.syncHeldModifiersLocked(currentMask)
				return desk.cloneHeldModifiersLocked(), err
			}
			currentMask = nextMask
		}
	}
	desk.syncHeldModifiersLocked(currentMask)
	return desk.cloneHeldModifiersLocked(), nil
}

// ReleaseRemoteModifiers idempotently releases all remotely held modifiers.
// It ignores caller context cancellation and clears local state even when
// Accessibility permission has been revoked so cleanup can never block or stick.
func (b *bridge) ReleaseRemoteModifiers(_ context.Context) error {
	backend, err := b.platform()
	if err != nil {
		return nil
	}
	desk, ok := backend.(*macDesktop)
	if !ok {
		return nil
	}

	desk.mouse.modMu.Lock()
	defer desk.mouse.modMu.Unlock()

	if desk.mouse.heldMods == 0 {
		desk.mouse.heldModList = nil
		return nil
	}
	if !desk.api.axTrusted() {
		desk.mouse.heldMods = 0
		desk.mouse.heldModList = nil
		return nil
	}

	nonManaged := desk.physicalFlags() &^ cgFlagMaskAllManagedMods
	source := desk.createModifierSource()
	if source != 0 {
		defer desk.api.release(source)
	}

	currentMask := desk.mouse.heldMods
	var releaseErr error
	for i := len(remoteModifierOrder) - 1; i >= 0; i-- {
		spec := remoteModifierOrder[i]
		if currentMask&spec.stdMask != 0 {
			nextMask := currentMask &^ spec.fullMask()
			if err := desk.postFlagsChanged(source, spec.keyCode, false, nonManaged|nextMask); err != nil {
				releaseErr = errors.Join(releaseErr, err)
			}
			currentMask = nextMask
		}
	}
	desk.mouse.heldMods = 0
	desk.mouse.heldModList = nil
	return releaseErr
}

func (b *bridge) PressKey(ctx context.Context, key string, mods []domain.RemoteModifier) error {
	desk, err := b.remote(ctx)
	if err != nil {
		return err
	}
	code, ok := keyCodes[key]
	if !ok {
		return errRemote
	}
	var flags uint64
	for _, mod := range mods {
		mask := modifierMasks[mod]
		if mask == 0 || flags&mask != 0 {
			return errRemote
		}
		flags |= mask
	}
	flags |= desk.heldModifiersMask()
	if err := desk.postKeyWithTap(cgEventTapHID, 0, code, flags, nil); err != nil {
		if desk.secureInputEnabled() && isSecureInputDiagnosticErr(err) {
			return errors.Join(domain.ErrSecureInput, err)
		}
		return err
	}
	return nil
}

var shiftedASCIIKeys = map[rune]string{
	'!': "1", '@': "2", '#': "3", '$': "4", '%': "5",
	'^': "6", '&': "7", '*': "8", '(': "9", ')': "0",
	'_': "-", '+': "=", '{': "[", '}': "]", '|': "\\",
	':': ";", '"': "'", '<': ",", '>': ".", '?': "/",
	'~': "`",
}

func asciiKeySpec(r rune) (code uint16, shift bool, ok bool) {
	switch {
	case r == ' ':
		code, ok = keyCodes["space"]
		return code, false, ok
	case r == '\n' || r == '\r':
		code, ok = keyCodes["enter"]
		return code, false, ok
	case r == '\t':
		code, ok = keyCodes["tab"]
		return code, false, ok
	case r >= 'A' && r <= 'Z':
		code, ok = keyCodes[string(r-'A'+'a')]
		return code, true, ok
	case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
		code, ok = keyCodes[string(r)]
		return code, false, ok
	case r >= 0x21 && r <= 0x7e:
		if base, shifted := shiftedASCIIKeys[r]; shifted {
			code, ok = keyCodes[base]
			return code, true, ok
		}
		code, ok = keyCodes[string(r)]
		return code, false, ok
	default:
		return 0, false, false
	}
}

func (desk *macDesktop) typeRemoteText(ctx context.Context, text string) error {
	const maxUnicodeUnits = 20
	held := desk.heldModifiersMask()
	hardwareKeysChecked := false
	useHardwareKeys := false
	shouldUseHardwareKeys := func() bool {
		if !hardwareKeysChecked {
			hardwareKeysChecked = true
			useHardwareKeys = desk.isScreenLocked() || held != 0 || desk.isSecureInput()
		}
		return useHardwareKeys
	}
	var unicodeBuf []rune
	flushUnicode := func() error {
		if len(unicodeBuf) == 0 {
			return nil
		}
		units := utf16.Encode(unicodeBuf)
		unicodeBuf = unicodeBuf[:0]
		for len(units) != 0 {
			if err := ctx.Err(); err != nil {
				return err
			}
			n := min(maxUnicodeUnits, len(units))
			if units[n-1] >= 0xd800 && units[n-1] <= 0xdbff {
				n--
			}
			if err := desk.postKeyWithTap(cgEventTapHID, 0, 0, held, units[:n]); err != nil {
				if desk.secureInputEnabled() && isSecureInputDiagnosticErr(err) {
					return errors.Join(domain.ErrSecureInput, err)
				}
				return err
			}
			units = units[n:]
		}
		return nil
	}

	runes := []rune(text)
	for i := 0; i < len(runes); i++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		r := runes[i]
		if r == '\r' && i+1 < len(runes) && runes[i+1] == '\n' {
			continue
		}
		isControlKey := r == '\n' || r == '\r' || r == '\t'
		if isControlKey || (r >= 0x20 && r <= 0x7e && shouldUseHardwareKeys()) {
			if code, shift, ok := asciiKeySpec(r); ok {
				if err := flushUnicode(); err != nil {
					return err
				}
				flags := held
				if shift {
					flags |= cgFlagMaskShift
				}
				if err := desk.postKeyWithTap(cgEventTapHID, 0, code, flags, nil); err != nil {
					if desk.secureInputEnabled() && isSecureInputDiagnosticErr(err) {
						return errors.Join(domain.ErrSecureInput, err)
					}
					return err
				}
				continue
			}
		}
		unicodeBuf = append(unicodeBuf, r)
	}
	return flushUnicode()
}

func (b *bridge) TypeRemoteText(ctx context.Context, text string) error {
	if !domain.ValidRemoteText(text) {
		return errRemote
	}
	b.inject.Lock()
	defer b.inject.Unlock()

	desk, err := b.remote(ctx)
	if err != nil {
		return err
	}
	return desk.typeRemoteText(ctx, text)
}

const defaultFilePasteRestoreWait = 600 * time.Millisecond

type fileClipboardDesktop interface {
	desktop
	clipboardWriteFile(path, mime string, expected *int) (*int, error)
}

type frontmostBundleReader interface {
	frontmostBundleID() string
}

func (d *macDesktop) frontmostBundleID() string {
	defer autoreleasePool()()
	app := send[objc.ID](workspace(), "frontmostApplication")
	if app == 0 {
		return ""
	}
	return goString(send[objc.ID](app, "bundleIdentifier"))
}

func (b *bridge) filePasteDesktop(ctx context.Context) (fileClipboardDesktop, error) {
	backend, err := b.backend(ctx)
	if err != nil {
		return nil, err
	}
	if desk, ok := backend.(*macDesktop); ok {
		if !desk.api.axTrusted() {
			desk.mouse.mu.Lock()
			desk.mouse.leftDown, desk.mouse.rightDown = false, false
			desk.mouse.mu.Unlock()
			desk.clearHeldModifiers()
			return nil, domain.ErrPermissionRequired
		}
		return desk, nil
	}
	desk, ok := backend.(fileClipboardDesktop)
	if !ok {
		return nil, errors.ErrUnsupported
	}
	if desk.permission(domain.PermissionAccessibility) != domain.PermissionGranted {
		return nil, domain.ErrPermissionRequired
	}
	return desk, nil
}

func (b *bridge) PasteFile(ctx context.Context, path, mime string) (err error) {
	b.inject.Lock()
	defer b.inject.Unlock()
	return b.pasteFileLocked(ctx, path, mime, nil)
}
func (b *bridge) pasteFileLocked(ctx context.Context, path, mime string, check func() bool) (err error) {
	if path == "" || strings.ContainsRune(path, 0) || !filepath.IsAbs(path) {
		return errRemote
	}
	cleaned := filepath.Clean(path)
	info, statErr := os.Stat(cleaned)
	if statErr != nil || !info.Mode().IsRegular() {
		return errRemote
	}

	desk, err := b.filePasteDesktop(ctx)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	var bundleID string
	if reader, ok := desk.(frontmostBundleReader); ok {
		bundleID = reader.frontmostBundleID()
	} else if app, appErr := desk.activeApp(false); appErr == nil {
		bundleID = app.BundleID
	}
	isTerminal := isTerminalAllowlistBundle(bundleID)

	if isTerminal && !b.lastFilePasteAt.IsZero() {
		spacing := b.getTerminalFilePasteSpacing()
		if rem := spacing - b.now().Sub(b.lastFilePasteAt); rem > 0 {
			if !b.sleepCtx(ctx, rem) {
				return ctx.Err()
			}
		}
	}

	if check != nil && !check() {
		return errRemote
	}
	snapshot, err := desk.clipboardSnapshot()
	if err != nil {
		return err
	}
	expected := &snapshot.change
	if previous := b.restore; previous != nil && snapshot.change == previous.change {
		snapshot.items = previous.snapshot.items
	}

	change, err := desk.clipboardWriteFile(cleaned, mime, expected)
	if change != nil && b.restore != nil {
		b.restore.timer.Stop()
		b.restore = nil
	}
	if change != nil {
		defer func() {
			if err != nil {
				err = errors.Join(err, desk.clipboardRestore(snapshot, *change))
			} else {
				delay := max(b.pasteDelay, defaultFilePasteRestoreWait)
				if isTerminal {
					delay = max(delay, b.getTerminalImageRestoreWait())
				}
				b.scheduleClipboardRestoreAfter(desk, snapshot, *change, delay)
			}
		}()
	}
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if check != nil && (!check() || change == nil || desk.clipboardChange() != *change) {
		return errRemote
	}
	if err := desk.paste(0); err != nil {
		return err
	}
	if isTerminal {
		b.lastFilePasteAt = b.now()
	}
	return nil
}

// macOS IOKit/hidsystem/ev_keymap.h NX_KEYTYPE_* constants for
// NSEventTypeSystemDefined (14) subtype NX_SUBTYPE_AUX_CONTROL_BUTTONS (8).
const (
	nxKeyTypeSoundUp        = 0
	nxKeyTypeSoundDown      = 1
	nxKeyTypeBrightnessUp   = 2
	nxKeyTypeBrightnessDown = 3
	nxKeyTypeMute           = 7
	nxKeyTypePlay           = 16
	nxKeyTypeNext           = 17
	nxKeyTypePrevious       = 18
)

var mediaCodes = map[domain.RemoteMediaAction]int{
	domain.RemotePlayPause:      nxKeyTypePlay,
	domain.RemoteVolumeUp:       nxKeyTypeSoundUp,
	domain.RemoteVolumeDown:     nxKeyTypeSoundDown,
	domain.RemoteMute:           nxKeyTypeMute,
	domain.RemoteMediaNext:      nxKeyTypeNext,
	domain.RemoteMediaPrev:      nxKeyTypePrevious,
	domain.RemoteBrightnessUp:   nxKeyTypeBrightnessUp,
	domain.RemoteBrightnessDown: nxKeyTypeBrightnessDown,
}

func (b *bridge) SendMediaKey(ctx context.Context, action domain.RemoteMediaAction) error {
	desk, err := b.remote(ctx)
	if err != nil {
		return err
	}
	code, ok := mediaCodes[action]
	if !ok {
		return errRemote
	}
	defer autoreleasePool()()
	for _, flags := range []int{0xa00, 0xb00} {
		event := send[objc.ID](class("NSEvent"),
			"otherEventWithType:location:modifierFlags:timestamp:windowNumber:context:subtype:data1:data2:",
			14, point{}, flags, float64(0), 0, 0, int16(8), code<<16|flags, -1)
		cg := send[uintptr](event, "CGEvent")
		if cg == 0 {
			return errEvent
		}
		if desk.api.setInt != nil {
			desk.api.setInt(cg, cgEventSourceUserData, domain.InjectedEventMarker)
		}
		desk.api.postEvent(cgEventTapHID, cg)
	}
	return nil
}

const (
	audioSystemObject            uint32 = 1
	audioScopeGlobal             uint32 = 0x676c6f62 // 'glob'
	audioScopeOutput             uint32 = 0x6f757470 // 'outp'
	audioElementMain             uint32 = 0
	audioPropDefaultOutputDevice uint32 = 0x644f7574 // 'dOut'
	audioPropVirtualMainVolume   uint32 = 0x766d7663 // 'vmvc'
	audioPropVolumeScalar        uint32 = 0x766f6c6d // 'volm'
	audioPropMute                uint32 = 0x6d757465 // 'mute'
)

type audioPropertyAddress struct {
	selector uint32
	scope    uint32
	element  uint32
}

type audioVolumeAPI struct {
	getProperty func(uint32, *audioPropertyAddress, uint32, unsafe.Pointer, *uint32, unsafe.Pointer) int32
}

var loadAudioVolume = sync.OnceValues(func() (*audioVolumeAPI, error) {
	ca, err := loadFramework("CoreAudio")
	if err != nil {
		return nil, err
	}
	// Load AudioToolbox so the VirtualMainVolume HAL property is registered.
	_, _ = loadFramework("AudioToolbox")
	api := new(audioVolumeAPI)
	purego.RegisterLibFunc(&api.getProperty, ca, "AudioObjectGetPropertyData")
	return api, nil
})

func (api *audioVolumeAPI) getUint32(object, selector, scope, element uint32) (uint32, bool) {
	var value uint32
	size := uint32(unsafe.Sizeof(value))
	addr := audioPropertyAddress{selector: selector, scope: scope, element: element}
	if api.getProperty(object, &addr, 0, nil, &size, unsafe.Pointer(&value)) != 0 || size < uint32(unsafe.Sizeof(value)) {
		return 0, false
	}
	return value, true
}

func (api *audioVolumeAPI) getFloat32(object, selector, scope, element uint32) (float32, bool) {
	var value float32
	size := uint32(unsafe.Sizeof(value))
	addr := audioPropertyAddress{selector: selector, scope: scope, element: element}
	if api.getProperty(object, &addr, 0, nil, &size, unsafe.Pointer(&value)) != 0 || size < uint32(unsafe.Sizeof(value)) {
		return 0, false
	}
	return value, true
}

func (api *audioVolumeAPI) readSystemVolume() (domain.RemoteVolumeStatus, error) {
	if api == nil || api.getProperty == nil {
		return domain.RemoteVolumeStatus{}, errors.ErrUnsupported
	}
	deviceID, ok := api.getUint32(audioSystemObject, audioPropDefaultOutputDevice, audioScopeGlobal, audioElementMain)
	if !ok || deviceID == 0 {
		return domain.RemoteVolumeStatus{}, errors.ErrUnsupported
	}
	vol, ok := api.getFloat32(deviceID, audioPropVirtualMainVolume, audioScopeOutput, audioElementMain)
	if !ok {
		for _, elem := range []uint32{audioElementMain, 1, 2} {
			if v, valid := api.getFloat32(deviceID, audioPropVolumeScalar, audioScopeOutput, elem); valid {
				vol, ok = v, true
				break
			}
		}
	}
	if !ok {
		return domain.RemoteVolumeStatus{}, errors.ErrUnsupported
	}
	level := float64(vol)
	if math.IsNaN(level) || math.IsInf(level, 0) {
		return domain.RemoteVolumeStatus{}, errors.ErrUnsupported
	}
	level = max(0, min(1, level))

	muted := false
	if m, ok := api.getUint32(deviceID, audioPropMute, audioScopeOutput, audioElementMain); ok {
		muted = m != 0
	} else if m, ok := api.getUint32(deviceID, audioPropMute, audioScopeOutput, 1); ok {
		muted = m != 0
	}
	return domain.RemoteVolumeStatus{Level: level, Muted: muted}, nil
}

func (b *bridge) SystemVolume(ctx context.Context) (domain.RemoteVolumeStatus, error) {
	if err := ctx.Err(); err != nil {
		return domain.RemoteVolumeStatus{}, err
	}
	api, err := loadAudioVolume()
	if err != nil {
		return domain.RemoteVolumeStatus{}, errors.ErrUnsupported
	}
	return api.readSystemVolume()
}

type windowOrderAPI struct {
	copyList func(uint32, uint32) uintptr
	release  func(uintptr)
}

var loadWindowOrder = sync.OnceValues(func() (*windowOrderAPI, error) {
	cg, err := loadFramework("CoreGraphics")
	if err != nil {
		return nil, err
	}
	cf, err := loadFramework("CoreFoundation")
	if err != nil {
		return nil, err
	}
	api := new(windowOrderAPI)
	purego.RegisterLibFunc(&api.copyList, cg, "CGWindowListCopyWindowInfo")
	purego.RegisterLibFunc(&api.release, cf, "CFRelease")
	return api, nil
})

type appOrderTracker struct {
	mu      sync.Mutex
	seq     uint64
	lastPID int
	mru     map[int]uint64
}

func (t *appOrderTracker) touch(pid int) {
	if pid <= 0 {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.mru == nil {
		t.mru = make(map[int]uint64)
	}
	if t.lastPID == pid && t.mru[pid] > 0 {
		return
	}
	t.seq++
	t.mru[pid] = t.seq
	t.lastPID = pid
}

func (t *appOrderTracker) snapshotAndPrune(items []domain.RemoteAppInfo) map[int]uint64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.mru == nil {
		t.mru = make(map[int]uint64)
	}
	alive := make(map[int]struct{}, len(items))
	activePID := 0
	for _, item := range items {
		alive[item.PID] = struct{}{}
		if item.Active {
			activePID = item.PID
		}
	}
	if activePID > 0 && (t.lastPID != activePID || t.mru[activePID] == 0) {
		t.seq++
		t.mru[activePID] = t.seq
		t.lastPID = activePID
	}
	for pid := range t.mru {
		if _, ok := alive[pid]; !ok {
			delete(t.mru, pid)
			if t.lastPID == pid {
				t.lastPID = 0
			}
		}
	}
	out := make(map[int]uint64, len(t.mru))
	for pid, seq := range t.mru {
		out[pid] = seq
	}
	return out
}

var macAppOrder appOrderTracker

func windowZOrderPIDs() map[int]int {
	api, err := loadWindowOrder()
	if err != nil {
		return nil
	}
	// kCGWindowListOptionOnScreenOnly (1) | kCGWindowListExcludeDesktopElements (16)
	const opts = uint32(1 | 16)
	arr := api.copyList(opts, 0)
	if arr == 0 {
		return nil
	}
	defer api.release(arr)

	list := objc.ID(arr)
	count := send[int](list, "count")
	order := make(map[int]int, min(count, 32))
	layerKey := nsString("kCGWindowLayer")
	pidKey := nsString("kCGWindowOwnerPID")
	rank := 0
	for i := range count {
		dict := send[objc.ID](list, "objectAtIndex:", i)
		if dict == 0 {
			continue
		}
		layerNum := send[objc.ID](dict, "objectForKey:", layerKey)
		if layerNum != 0 && send[int](layerNum, "intValue") != 0 {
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
		if _, exists := order[pid]; !exists {
			order[pid] = rank
			rank++
		}
	}
	return order
}

func sortRunningApps(items []domain.RemoteAppInfo, mru map[int]uint64, zOrder map[int]int) {
	slices.SortFunc(items, func(first, second domain.RemoteAppInfo) int {
		if first.Active != second.Active {
			if first.Active {
				return -1
			}
			return 1
		}
		firstMRU, secondMRU := mru[first.PID], mru[second.PID]
		if firstMRU != secondMRU {
			if firstMRU > secondMRU {
				return -1
			}
			return 1
		}
		firstZ, hasFirstZ := zOrder[first.PID]
		secondZ, hasSecondZ := zOrder[second.PID]
		if hasFirstZ != hasSecondZ {
			if hasFirstZ {
				return -1
			}
			return 1
		}
		if hasFirstZ && firstZ != secondZ {
			return firstZ - secondZ
		}
		if diff := strings.Compare(strings.ToLower(first.Name), strings.ToLower(second.Name)); diff != 0 {
			return diff
		}
		if diff := strings.Compare(first.BundleID, second.BundleID); diff != 0 {
			return diff
		}
		return first.PID - second.PID
	})
}

func runningApps() ([]domain.RemoteAppInfo, map[int]objc.ID) {
	apps := send[objc.ID](workspace(), "runningApplications")
	items := []domain.RemoteAppInfo{}
	objects := map[int]objc.ID{}
	for index := range send[int](apps, "count") {
		app := send[objc.ID](apps, "objectAtIndex:", index)
		if send[int](app, "activationPolicy") != 0 || send[bool](app, "isTerminated") {
			continue
		}
		pid := int(send[int32](app, "processIdentifier"))
		if pid <= 0 {
			continue
		}
		objects[pid] = app
		items = append(items, domain.RemoteAppInfo{
			PID:      pid,
			BundleID: goString(send[objc.ID](app, "bundleIdentifier")),
			Name:     goString(send[objc.ID](app, "localizedName")),
			Active:   send[bool](app, "isActive"),
		})
	}
	mru := macAppOrder.snapshotAndPrune(items)
	zOrder := windowZOrderPIDs()
	sortRunningApps(items, mru, zOrder)
	return items, objects
}

func (b *bridge) ListRunningApps(ctx context.Context) ([]domain.RemoteAppInfo, error) {
	if _, err := b.backend(ctx); err != nil {
		return nil, err
	}
	defer autoreleasePool()()
	items, _ := runningApps()
	return items[:min(30, len(items))], nil
}

func appPID(items []domain.RemoteAppInfo, pid int, bundle string) int {
	fallback := 0
	for _, item := range items {
		if item.PID == pid {
			if bundle != "" && item.BundleID != bundle {
				return 0
			}
			return pid
		}
		if fallback == 0 && bundle != "" && item.BundleID == bundle {
			fallback = item.PID
		}
	}
	return fallback
}

func (b *bridge) ActivateApp(ctx context.Context, pid int, bundle string) error {
	backend, err := b.backend(ctx)
	if err != nil {
		return err
	}
	desk, ok := backend.(*macDesktop)
	if !ok {
		return errors.ErrUnsupported
	}
	defer autoreleasePool()()
	items, objects := runningApps()
	pid = appPID(items, pid, bundle)
	app := objects[pid]
	if app == 0 {
		return domain.ErrNotFound
	}
	if send[bool](app, "isHidden") {
		send[bool](app, "unhide")
	}
	if url := uniqueBundleURL(app, objects); url != 0 {
		send[objc.ID](workspace(), "openApplicationAtURL:configuration:completionHandler:", url, activationConfig(), objc.ID(0))
		macAppOrder.touch(pid)
		return nil
	}
	if !desk.api.activateAX(int32(pid)) && !send[bool](app, "activateWithOptions:", 1<<0|1<<1) {
		return domain.ErrTargetChanged
	}
	macAppOrder.touch(pid)
	return nil
}

func (b *bridge) ActivateProcess(ctx context.Context, pid int) error {
	if pid <= 0 {
		return domain.ErrInvalidConfig
	}
	backend, err := b.backend(ctx)
	if err != nil {
		return err
	}
	desk, ok := backend.(*macDesktop)
	if !ok {
		return errors.ErrUnsupported
	}
	defer autoreleasePool()()
	app := send[objc.ID](class("NSRunningApplication"), "runningApplicationWithProcessIdentifier:", int32(pid))
	if app == 0 || send[bool](app, "isTerminated") {
		return domain.ErrNotFound
	}
	if send[bool](app, "isHidden") {
		send[bool](app, "unhide")
	}
	axOK := desk.api.activateAX(int32(pid))
	appOK := send[bool](app, "activateWithOptions:", 1<<0|1<<1)
	if !axOK && !appOK {
		return domain.ErrTargetChanged
	}
	macAppOrder.touch(pid)
	return nil
}

func activationConfig() objc.ID {
	config := send[objc.ID](class("NSWorkspaceOpenConfiguration"), "configuration")
	send[objc.ID](config, "setActivates:", true)
	send[objc.ID](config, "setCreatesNewApplicationInstance:", false)
	send[objc.ID](config, "setHidesOthers:", false)
	send[objc.ID](config, "setAllowsRunningApplicationSubstitution:", false)
	send[objc.ID](config, "setPromptsUserIfNeeded:", false)
	return config
}

func uniqueBundleURL(app objc.ID, objects map[int]objc.ID) objc.ID {
	url := send[objc.ID](app, "bundleURL")
	if url == 0 {
		return 0
	}
	for _, other := range objects {
		if other != app && send[bool](url, "isEqual:", send[objc.ID](other, "bundleURL")) {
			return 0
		}
	}
	return url
}

func (api *macAPI) activateAX(pid int32) bool {
	if !api.axTrusted() {
		return false
	}
	app := api.axCreateApp(pid)
	if app == 0 {
		return false
	}
	defer api.release(app)
	api.axTimeout(app, 0.3)
	if api.axSet(app, nsString("AXFrontmost"), api.cfTrue) != 0 {
		return false
	}
	if window, status := api.copyAX(app, "AXMainWindow"); status == 0 && window != 0 {
		defer api.release(window)
		api.axTimeout(window, 0.3)
		api.axPerform(window, nsString("AXRaise"))
	}
	return true
}

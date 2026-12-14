package native

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"syscall"
	"unicode/utf16"
	"unsafe"

	"github.com/ybbapp/mypeless/internal/domain"
)

var (
	user32                               = syscall.NewLazyDLL("user32.dll")
	kernel32                             = syscall.NewLazyDLL("kernel32.dll")
	sendInput                            = user32.NewProc("SendInput")
	monitorCallback                      = syscall.NewCallback(collectMonitor)
	threadDPI                            = user32.NewProc("SetThreadDpiAwarenessContext")
	_               domain.RemoteDesktop = (*bridge)(nil)
)

type winInput struct {
	kind  uint32
	mouse struct {
		horizontal, vertical int32
		data, flags, time    uint32
		extra                uintptr
	}
}

type winKeyboard struct {
	vk, scan    uint16
	flags, time uint32
	extra       uintptr
}

func sendWinInput(events []winInput) error {
	if len(events) == 0 {
		return nil
	}
	count, _, err := sendInput.Call(uintptr(len(events)), uintptr(unsafe.Pointer(&events[0])), unsafe.Sizeof(events[0]))
	if int(count) != len(events) {
		return fmt.Errorf("SendInput accepted %d/%d: %w", count, len(events), err)
	}
	return nil
}

func winMouse(flags uint32, horizontal, vertical, data int32) error {
	var event winInput
	event.mouse.horizontal, event.mouse.vertical = horizontal, vertical
	event.mouse.data, event.mouse.flags = uint32(data), flags
	return sendWinInput([]winInput{event})
}

func keyboardEvent(vk, scan uint16, flags uint32) winInput {
	event := winInput{kind: 1}
	*(*winKeyboard)(unsafe.Pointer(&event.mouse)) = winKeyboard{vk: vk, scan: scan, flags: flags}
	return event
}

func sendKeys(keys ...uint16) error {
	events := make([]winInput, 0, len(keys)*2)
	for _, key := range keys {
		var flags uint32
		if key >= 33 && key <= 46 || key >= 0xad && key <= 0xb3 {
			flags = 1
		}
		events = append(events, keyboardEvent(key, 0, flags))
	}
	for index := len(keys) - 1; index >= 0; index-- {
		up := events[index]
		(*winKeyboard)(unsafe.Pointer(&up.mouse)).flags |= 2
		events = append(events, up)
	}
	return sendWinInput(events)
}

func (*winDesktop) typeText(_ int, units []uint16) error {
	events := make([]winInput, 0, 2*len(units))
	for _, unit := range units {
		events = append(events, keyboardEvent(0, unit, 4), keyboardEvent(0, unit, 6))
	}
	return sendWinInput(events)
}

func (host *bridge) PressKey(ctx context.Context, key string, mods []domain.RemoteModifier) error {
	keys, err := winChord(key, mods)
	if err != nil {
		return err
	}
	host.inject.Lock()
	defer host.inject.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	return sendKeys(keys...)
}

func (host *bridge) TypeRemoteText(ctx context.Context, text string) error {
	if !domain.ValidRemoteText(text) {
		return domain.ErrInvalidConfig
	}
	host.inject.Lock()
	defer host.inject.Unlock()
	desk, err := host.backend(ctx)
	if err != nil {
		return err
	}
	return desk.typeText(0, utf16.Encode([]rune(text)))
}

func (*bridge) SendMediaKey(ctx context.Context, action domain.RemoteMediaAction) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	code := map[domain.RemoteMediaAction]uint16{domain.RemotePlayPause: 0xb3, domain.RemoteVolumeUp: 0xaf, domain.RemoteVolumeDown: 0xae, domain.RemoteMute: 0xad}[action]
	if code == 0 {
		return domain.ErrInvalidConfig
	}
	return sendKeys(code)
}

type winRect struct{ left, top, right, bottom int32 }

func collectMonitor(monitor, dc uintptr, rect *winRect, displays *[]ScreenRect) uintptr {
	var info struct {
		size         uint32
		bounds, work winRect
		flags        uint32
	}
	info.size = uint32(unsafe.Sizeof(info))
	ok, _, _ := user32.NewProc("GetMonitorInfoW").Call(monitor, uintptr(unsafe.Pointer(&info)))
	if ok == 0 {
		return 0
	}
	*displays = append(*displays, ScreenRect{float64(rect.left), float64(rect.top), float64(rect.right - rect.left), float64(rect.bottom - rect.top), info.flags&1 != 0})
	return 1
}

func physicalPixels() func() {
	runtime.LockOSThread()
	var previous uintptr
	if threadDPI.Find() == nil {
		previous, _, _ = threadDPI.Call(^uintptr(3))
	}
	return func() {
		if previous != 0 {
			threadDPI.Call(previous)
		}
		runtime.UnlockOSThread()
	}
}

func (*bridge) DisplayRects(ctx context.Context) ([]ScreenRect, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	defer physicalPixels()()
	var displays []ScreenRect
	ok, _, err := user32.NewProc("EnumDisplayMonitors").Call(0, 0, monitorCallback, uintptr(unsafe.Pointer(&displays)))
	if ok == 0 || len(displays) == 0 {
		return nil, fmt.Errorf("EnumDisplayMonitors: %w", err)
	}
	return displays, nil
}

func (*bridge) CursorPos(ctx context.Context) (float64, float64, error) {
	if err := ctx.Err(); err != nil {
		return 0, 0, err
	}
	defer physicalPixels()()
	var pos [2]int32
	ok, _, err := user32.NewProc("GetCursorPos").Call(uintptr(unsafe.Pointer(&pos)))
	if ok == 0 {
		return 0, 0, err
	}
	return float64(pos[0]), float64(pos[1]), nil
}

func (host *bridge) WarpCursor(ctx context.Context, horizontal, vertical float64) error {
	displays, err := host.DisplayRects(ctx)
	if err != nil {
		return err
	}
	return host.withPointer(ctx, func(pointer *winPointer) error {
		return pointer.warp(displays, horizontal, vertical)
	})
}

func (host *bridge) MoveMouse(ctx context.Context, dx, dy float64) error {
	return host.withPointer(ctx, func(pointer *winPointer) error {
		displays, err := host.DisplayRects(ctx)
		if err != nil {
			return err
		}
		currentX, currentY, err := host.CursorPos(ctx)
		if err != nil {
			return err
		}
		return pointer.move(displays, currentX, currentY, dx, dy)
	})
}

func (host *bridge) withPointer(ctx context.Context, run func(*winPointer) error) error {
	backend, err := host.backend(ctx)
	if err != nil {
		return err
	}
	desk, ok := backend.(*winDesktop)
	if !ok {
		return errors.ErrUnsupported
	}
	desk.pointerMu.Lock()
	defer desk.pointerMu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	return run(&desk.pointer)
}

func (host *bridge) ScrollWheel(ctx context.Context, dx, dy float64) error {
	return host.withPointer(ctx, func(pointer *winPointer) error { return pointer.scroll(dx, dy) })
}
func (host *bridge) MouseClick(ctx context.Context, button domain.RemoteMouseButton, count int) error {
	return host.withPointer(ctx, func(pointer *winPointer) error {
		if count < 1 || count > 2 || pointer.held[0] || pointer.held[1] {
			return domain.ErrInvalidConfig
		}
		for range count {
			if err := pointer.button(button, true); err != nil {
				return err
			}
			if err := pointer.button(button, false); err != nil {
				return err
			}
		}
		return nil
	})
}
func (host *bridge) MouseDown(ctx context.Context, button domain.RemoteMouseButton) error {
	return host.withPointer(ctx, func(pointer *winPointer) error { return pointer.button(button, true) })
}
func (host *bridge) MouseUp(ctx context.Context, button domain.RemoteMouseButton) error {
	return host.withPointer(ctx, func(pointer *winPointer) error { return pointer.button(button, false) })
}
func (host *bridge) ReleaseMouseButtons(ctx context.Context) error {
	return host.withPointer(context.WithoutCancel(ctx), (*winPointer).release)
}

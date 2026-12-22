package native

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"unsafe"

	"github.com/ybbapp/mypeless/internal/domain"
)

type winDesktop struct {
	pointerMu sync.Mutex
	pointer   winPointer
	appsMu    sync.Mutex
	recent    winRecent
}

var (
	_ domain.NativeBridge = (*bridge)(nil)
	_ softNewlineTyper    = (*winDesktop)(nil)
)

func newDesktop() (desktop, error) { return &winDesktop{pointer: winPointer{send: winMouse}}, nil }

func windowProcess(window uintptr) uint32 {
	var pid uint32
	user32.NewProc("GetWindowThreadProcessId").Call(window, uintptr(unsafe.Pointer(&pid)))
	return pid
}

func windowInfo(window uintptr) domain.ActiveAppContext {
	pid := windowProcess(window)
	var title [512]uint16
	user32.NewProc("GetWindowTextW").Call(window, uintptr(unsafe.Pointer(&title[0])), uintptr(len(title)))
	name := syscall.UTF16ToString(title[:])
	app := domain.ActiveAppContext{ProcessID: int(pid), WindowTitle: name, AppName: name, TargetToken: strconv.FormatUint(uint64(window), 16)}
	handle, _, _ := kernel32.NewProc("OpenProcess").Call(0x1000, 0, uintptr(pid))
	if handle != 0 {
		defer syscall.CloseHandle(syscall.Handle(handle))
		var path [1024]uint16
		size := uint32(len(path))
		ok, _, _ := kernel32.NewProc("QueryFullProcessImageNameW").Call(handle, 0, uintptr(unsafe.Pointer(&path[0])), uintptr(unsafe.Pointer(&size)))
		if ok != 0 {
			file := filepath.Base(syscall.UTF16ToString(path[:size]))
			app.BundleID = strings.ToLower(file)
			app.AppName = strings.TrimSuffix(file, filepath.Ext(file))
		}
	}
	return app
}

func foregroundWindow() uintptr {
	window, _, _ := user32.NewProc("GetForegroundWindow").Call()
	return window
}

func (*winDesktop) activeApp(bool) (domain.ActiveAppContext, error) {
	window := foregroundWindow()
	if window == 0 {
		return domain.ActiveAppContext{}, domain.ErrTargetChanged
	}
	app := windowInfo(window)
	if app.ProcessID == 0 {
		return app, domain.ErrTargetChanged
	}
	return app, nil
}

func (desk *winDesktop) selectedText(target domain.ActiveAppContext) (string, error) {
	if _, err := liveTarget(desk, target); err != nil {
		return "", err
	}
	var info struct {
		size, flags                               uint32
		active, focus, capture, menu, move, caret uintptr
		rect                                      winRect
	}
	info.size = uint32(unsafe.Sizeof(info))
	ok, _, err := user32.NewProc("GetGUIThreadInfo").Call(0, uintptr(unsafe.Pointer(&info)))
	if ok == 0 {
		return "", err
	}
	var class [64]uint16
	user32.NewProc("GetClassNameW").Call(info.focus, uintptr(unsafe.Pointer(&class[0])), 64)
	style, _, _ := user32.NewProc("GetWindowLongW").Call(info.focus, ^uintptr(15))
	if !strings.EqualFold(syscall.UTF16ToString(class[:]), "Edit") || style&0x20 != 0 {
		return "", nil
	}
	var start, end uint32
	var result uintptr
	message := user32.NewProc("SendMessageTimeoutW")
	ok, _, err = message.Call(info.focus, 0xb0, uintptr(unsafe.Pointer(&start)), uintptr(unsafe.Pointer(&end)), 2, 150, uintptr(unsafe.Pointer(&result)))
	if ok == 0 {
		return "", err
	}
	if end <= start || end > 1<<20 {
		return "", nil
	}
	text := make([]uint16, end+1)
	ok, _, err = message.Call(info.focus, 13, uintptr(len(text)), uintptr(unsafe.Pointer(&text[0])), 2, 150, uintptr(unsafe.Pointer(&result)))
	if ok == 0 {
		return "", err
	}
	if result < uintptr(end) {
		return "", domain.ErrTargetChanged
	}
	if _, err := liveTarget(desk, target); err != nil {
		return "", err
	}
	return syscall.UTF16ToString(text[start:end]), nil
}

func (desk *winDesktop) prepare(req domain.InjectionRequest) error {
	if req.Mode == domain.InjectReplaceSelection && req.Target.SelectedText != "" {
		selection, err := desk.selectedText(req.Target)
		if err != nil || selection != req.Target.SelectedText {
			return domain.ErrTargetChanged
		}
	}
	_, err := liveTarget(desk, req.Target)
	return err
}

func (*winDesktop) typeSoftNewline(int) error { return sendKeys(0x10, 0x0D) }

func (*winDesktop) paste(int) error { return sendKeys(0x11, 'V') }

type winList struct {
	foreground uintptr
	windows    map[int]uintptr
	apps       []domain.RemoteAppInfo
}

var enumWindowCallback = syscall.NewCallback(func(window uintptr, list *winList) uintptr {
	visible, _, _ := user32.NewProc("IsWindowVisible").Call(window)
	if visible == 0 {
		return 1
	}
	style, _, _ := user32.NewProc("GetWindowLongW").Call(window, ^uintptr(19))
	length, _, _ := user32.NewProc("GetWindowTextLengthW").Call(window)
	if style&0x80 != 0 || length == 0 {
		return 1
	}
	pid := int(windowProcess(window))
	if pid == 0 || list.windows[pid] != 0 {
		return 1
	}
	app := windowInfo(window)
	if app.ProcessID != pid || app.WindowTitle == "" {
		return 1
	}
	list.windows[pid] = window
	list.apps = append(list.apps, domain.RemoteAppInfo{PID: pid, BundleID: app.BundleID, Name: app.AppName, Active: window == list.foreground})
	return 1
})

func (host *bridge) running(ctx context.Context) (*winList, error) {
	backend, err := host.backend(ctx)
	if err != nil {
		return nil, err
	}
	desk, ok := backend.(*winDesktop)
	if !ok {
		return nil, errors.ErrUnsupported
	}
	desk.appsMu.Lock()
	defer desk.appsMu.Unlock()
	list := &winList{foreground: foregroundWindow(), windows: make(map[int]uintptr)}
	success, _, err := user32.NewProc("EnumWindows").Call(enumWindowCallback, uintptr(unsafe.Pointer(list)))
	if success == 0 {
		return nil, fmt.Errorf("EnumWindows: %w", err)
	}
	desk.recent.order(list.apps)
	return list, ctx.Err()
}

func (host *bridge) ListRunningApps(ctx context.Context) ([]domain.RemoteAppInfo, error) {
	list, err := host.running(ctx)
	if err != nil {
		return nil, err
	}
	return list.apps, nil
}

func (host *bridge) ActivateApp(ctx context.Context, pid int, bundle string) error {
	list, err := host.running(ctx)
	if err != nil {
		return err
	}
	var target int
	for _, app := range list.apps {
		if app.PID == pid {
			if bundle != "" && app.BundleID != bundle {
				return domain.ErrTargetChanged
			}
			target = pid
			break
		}
		if target == 0 && bundle != "" && bundle == app.BundleID {
			target = app.PID
		}
	}
	window := list.windows[target]
	if window == 0 || int(windowProcess(window)) != target {
		return domain.ErrNotFound
	}
	minimized, _, _ := user32.NewProc("IsIconic").Call(window)
	if minimized != 0 {
		user32.NewProc("ShowWindow").Call(window, 9)
	}
	ok, _, _ := user32.NewProc("SetForegroundWindow").Call(window)
	if ok == 0 {
		return errors.New("Windows refused foreground activation")
	}
	return nil
}

func (host *bridge) ActivateProcess(ctx context.Context, pid int) error {
	if pid <= 0 {
		return domain.ErrInvalidConfig
	}
	return host.ActivateApp(ctx, pid, "")
}

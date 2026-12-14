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
	"time"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
	"github.com/ybbapp/mypeless/internal/domain"
)

var _ domain.RemoteDesktop = (*bridge)(nil)
var errRemote = errors.New("invalid remote input")
var errEvent = errors.New("could not create remote event")

type point struct{ X, Y float64 }
type displayRect struct{ X, Y, Width, Height float64 }

type mouseAPI struct {
	create   func(uintptr) uintptr
	location func(uintptr) point
	mouse    func(uintptr, uint32, point, uint32) uintptr
	setInt   func(uintptr, uint32, int64)
	scroll   func(uintptr, uint32, uint32, int32, int32, int32) uintptr
	displays func(uint32, *uint32, *uint32) int32
	bounds   func(uint32) displayRect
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
	return api, nil
})

type mouseState struct {
	mu                  sync.Mutex
	api                 *mouseAPI
	leftDown, rightDown bool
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
	if kind >= 5 {
		var err error
		pos, err = api.constrain(point{pos.X + delta.X, pos.Y + delta.Y})
		if err != nil {
			return err
		}
	}
	event := api.mouse(0, kind, pos, button)
	if event == 0 {
		return errEvent
	}
	defer desk.api.release(event)
	if kind >= 5 {
		api.setInt(event, 4, int64(math.Round(delta.X)))
		api.setInt(event, 5, int64(math.Round(delta.Y)))
	} else {
		api.setInt(event, 1, click)
	}
	desk.api.postEvent(0, event)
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

func (b *bridge) ScrollWheel(ctx context.Context, dx, dy float64) error {
	return b.withMouse(ctx, func(desk *macDesktop, api *mouseAPI) error {
		delta, err := clampDelta(dx, dy, 300)
		if err != nil {
			return err
		}
		event := api.scroll(0, 0, 2, int32(math.Round(delta.Y)), int32(math.Round(delta.X)), 0)
		if event == 0 {
			return errEvent
		}
		defer desk.api.release(event)
		desk.api.postEvent(0, event)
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
	return desk.postKey(0, code, flags, nil)
}

func (b *bridge) TypeRemoteText(ctx context.Context, text string) error {
	if _, err := b.remote(ctx); err != nil {
		return err
	}
	if !domain.ValidRemoteText(text) {
		return errRemote
	}
	_, err := b.InjectText(ctx, domain.InjectionRequest{Text: text, Mode: domain.InjectAtCursor, Method: domain.OutputAuto, ProtectClipboard: true})
	return err
}

func (b *bridge) PasteFile(ctx context.Context, path, mime string) (err error) {
	if path == "" || strings.ContainsRune(path, 0) || !filepath.IsAbs(path) {
		return errRemote
	}
	cleaned := filepath.Clean(path)
	info, statErr := os.Stat(cleaned)
	if statErr != nil || !info.Mode().IsRegular() {
		return errRemote
	}

	b.inject.Lock()
	defer b.inject.Unlock()

	desk, err := b.remote(ctx)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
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
				delay := max(b.pasteDelay, 600*time.Millisecond)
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
	return desk.paste(0)
}

var mediaCodes = map[domain.RemoteMediaAction]int{"play-pause": 16, "vol-up": 0, "vol-down": 1, "mute": 7}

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
		desk.api.postEvent(0, cg)
	}
	return nil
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
	slices.SortFunc(items, func(first, second domain.RemoteAppInfo) int {
		if diff := strings.Compare(strings.ToLower(first.Name), strings.ToLower(second.Name)); diff != 0 {
			return diff
		}
		if diff := strings.Compare(first.BundleID, second.BundleID); diff != 0 {
			return diff
		}
		return first.PID - second.PID
	})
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
		return nil
	}
	if !desk.api.activateAX(int32(pid)) && !send[bool](app, "activateWithOptions:", 1<<0|1<<1) {
		return domain.ErrTargetChanged
	}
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

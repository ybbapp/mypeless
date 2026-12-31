//go:build darwin

package native

import (
	"context"
	"errors"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"
	"unicode/utf16"
	"unsafe"

	"github.com/ebitengine/purego/objc"
	"github.com/ybbapp/mypeless/internal/domain"
)

func TestMouseBindings(t *testing.T) {
	if _, err := loadMouse(); err != nil {
		t.Fatal(err)
	}
}

func TestConstrainOffsetDisplays(t *testing.T) {
	displays := []displayRect{{-100, 0, 100, 100}, {0, 50, 100, 50}}
	api := mouseAPI{
		displays: func(_ uint32, first, count *uint32) int32 {
			*first, *count = 1, 2
			return 0
		},
		bounds: func(id uint32) displayRect { return displays[id] },
	}
	for pos, want := range map[point]point{
		{2, 10}:   {-1, 10},
		{40, 48}:  {40, 50},
		{20, 60}:  {20, 60},
		{110, 20}: {99, 50},
	} {
		if got, err := api.constrain(pos); err != nil || got != want {
			t.Fatalf("constrain(%v) = %v, %v; want %v", pos, got, err, want)
		}
	}
}

func TestRemoteEvents(t *testing.T) {
	ctx := t.Context()
	var events []uint32
	var clicks []int64
	var position point
	var wheels [3]int32
	var flags uint64
	var key uint16
	desk := &macDesktop{api: &macAPI{
		axTrusted: func() bool { return true },
		release:   func(uintptr) {},
		postEvent: func(uint32, uintptr) {},
		createKey: func(_ uintptr, code uint16, _ bool) uintptr { key = code; return 1 },
		setFlags:  func(_ uintptr, mask uint64) { flags = mask },
	}}
	desk.mouse.api = &mouseAPI{
		create: func(uintptr) uintptr { return 1 }, location: func(uintptr) point { return point{50, 50} },
		displays: func(_ uint32, _ *uint32, count *uint32) int32 { *count = 1; return 0 }, bounds: func(uint32) displayRect { return displayRect{-100, 0, 200, 100} },
		mouse: func(_ uintptr, kind uint32, pos point, _ uint32) uintptr {
			events = append(events, kind)
			position = pos
			return 1
		},
		setInt: func(_ uintptr, field uint32, value int64) {
			if field == 1 {
				clicks = append(clicks, value)
			}
		},
		scroll: func(_ uintptr, units, count uint32, vertical, horizontal, third int32) uintptr {
			if units != 0 || count != 2 {
				t.Fatal(units, count)
			}
			wheels = [3]int32{vertical, horizontal, third}
			return 1
		},
	}
	bridge := &bridge{platform: func() (desktop, error) { return desk, nil }}
	for _, err := range []error{
		bridge.MouseClick(ctx, "left", 2),
		bridge.MouseDown(ctx, "right"), bridge.MoveMouse(ctx, 1, 2),
		bridge.MouseDown(ctx, "left"), bridge.MoveMouse(ctx, 5, 10),
		bridge.ReleaseMouseButtons(ctx), bridge.ReleaseMouseButtons(ctx),
		bridge.MoveMouse(ctx, -999, 999), bridge.ScrollWheel(ctx, -2.5, 500),
		bridge.PressKey(ctx, "left", []domain.RemoteModifier{"cmd", "ctrl"}),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}
	if !slices.Equal(events, []uint32{1, 2, 1, 2, 3, 7, 1, 6, 2, 4, 5}) ||
		!slices.Equal(clicks, []int64{1, 1, 2, 2, 1, 1, 1, 1}) || position != (point{-100, 99}) ||
		wheels != ([3]int32{300, -3, 0}) || flags != 1<<20|1<<18 || key != 123 {
		t.Fatal(events, clicks, position, wheels, flags, key)
	}
	for _, err := range []error{
		bridge.MouseClick(ctx, "left", 3), bridge.MouseDown(ctx, "middle"),
		bridge.MoveMouse(ctx, 0, math.NaN()), bridge.ScrollWheel(ctx, math.Inf(1), 0),
		bridge.PressKey(ctx, "F1", nil), bridge.PressKey(ctx, "z", []domain.RemoteModifier{"bad"}),
		bridge.SendMediaKey(ctx, "bad"), bridge.TypeRemoteText(ctx, "\xff"),
		bridge.TypeRemoteText(ctx, "a\x00"), bridge.TypeRemoteText(ctx, strings.Repeat("字", 513)),
	} {
		if err == nil {
			t.Fatal("accepted invalid input")
		}
	}
	if err := bridge.MouseDown(ctx, "right"); err != nil {
		t.Fatal(err)
	}
	desk.api.axTrusted = func() bool { return false }
	if bridge.ReleaseMouseButtons(ctx) != domain.ErrPermissionRequired || desk.mouse.rightDown {
		t.Fatal("drag survived AX revocation")
	}
	if bridge.MouseDown(ctx, "left") != domain.ErrPermissionRequired {
		t.Fatal("missing AX guard")
	}
}

func TestRemoteAppPID(t *testing.T) {
	items := []domain.RemoteAppInfo{{PID: 4, BundleID: "a"}, {PID: 5, BundleID: "b"}}
	if appPID(items, 4, "b") != 0 || appPID(items, 6, "b") != 5 || appPID(items, 4, "") != 4 {
		t.Fatal("unsafe PID selection")
	}
}

func TestActivationConfig(t *testing.T) {
	if _, err := loadMacAPI(); err != nil {
		t.Fatal(err)
	}
	defer autoreleasePool()()
	config := activationConfig()
	if !send[bool](config, "activates") {
		t.Fatal("activation disabled")
	}
	for _, key := range []string{"createsNewApplicationInstance", "hidesOthers", "allowsRunningApplicationSubstitution", "promptsUserIfNeeded"} {
		if send[bool](config, key) {
			t.Fatalf("unexpected %s", key)
		}
	}
}

func TestActivateAX(t *testing.T) {
	bindings, err := loadMacAPI()
	if err != nil {
		t.Fatal(err)
	}
	defer autoreleasePool()()
	api := &macAPI{axTrusted: func() bool { return false }}
	if api.activateAX(42) {
		t.Fatal("activated without permission")
	}
	var calls []string
	var released []uintptr
	api.axTrusted = func() bool { return true }
	api.axCreateApp = func(pid int32) uintptr { return uintptr(pid) }
	api.axTimeout = func(uintptr, float32) int32 { return 0 }
	api.release = func(ref uintptr) { released = append(released, ref) }
	api.cfTrue = bindings.cfTrue
	api.axSet = func(app uintptr, key objc.ID, value uintptr) int32 {
		if app != 42 || value == 0 || value != bindings.cfTrue {
			t.Fatal(app, value)
		}
		calls = append(calls, goString(key))
		return 0
	}
	api.axCopy = func(app uintptr, key objc.ID, window *uintptr) int32 {
		calls = append(calls, goString(key))
		*window = 43
		return 0
	}
	api.axPerform = func(window uintptr, action objc.ID) int32 {
		if window != 43 {
			t.Fatal(window)
		}
		calls = append(calls, goString(action))
		return 0
	}
	if !api.activateAX(42) || !slices.Equal(calls, []string{"AXFrontmost", "AXMainWindow", "AXRaise"}) || !slices.Equal(released, []uintptr{43, 42}) {
		t.Fatal(calls, released)
	}
}

func TestActivateProcessValidation(t *testing.T) {
	ctx := t.Context()
	b := &bridge{platform: func() (desktop, error) { return &macDesktop{api: &macAPI{axTrusted: func() bool { return false }}}, nil }}
	if err := b.ActivateProcess(ctx, 0); !errors.Is(err, domain.ErrInvalidConfig) {
		t.Fatalf("ActivateProcess(0) = %v, want ErrInvalidConfig", err)
	}
	if err := b.ActivateProcess(ctx, -1); !errors.Is(err, domain.ErrInvalidConfig) {
		t.Fatalf("ActivateProcess(-1) = %v, want ErrInvalidConfig", err)
	}
	if err := b.ActivateProcess(ctx, 99999999); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("ActivateProcess(missing) = %v, want ErrNotFound", err)
	}
}

func TestAppOrderTrackerAndSorting(t *testing.T) {
	var tracker appOrderTracker
	// Initial snapshot with Finder active.
	apps := []domain.RemoteAppInfo{
		{PID: 10, Name: "Safari", BundleID: "com.apple.Safari"},
		{PID: 20, Name: "Finder", BundleID: "com.apple.finder", Active: true},
		{PID: 30, Name: "Code", BundleID: "com.microsoft.VSCode"},
		{PID: 40, Name: "Alacritty", BundleID: "org.alacritty"},
	}
	mru := tracker.snapshotAndPrune(apps)
	if mru[20] == 0 {
		t.Fatalf("expected active Finder to be recorded in MRU: %v", mru)
	}

	// Switch to Safari, then Code -> MRU order should be Code > Safari > Finder.
	tracker.touch(10)
	tracker.touch(30)
	// Repeated touch on same PID should be a no-op.
	seqBefore := tracker.seq
	tracker.touch(30)
	if tracker.seq != seqBefore {
		t.Fatalf("repeated touch incremented seq: %d -> %d", seqBefore, tracker.seq)
	}

	// Now Code is active, Alacritty has z-order ahead of a new Notes app.
	apps = []domain.RemoteAppInfo{
		{PID: 10, Name: "Safari", BundleID: "com.apple.Safari"},
		{PID: 20, Name: "Finder", BundleID: "com.apple.finder"},
		{PID: 30, Name: "Code", BundleID: "com.microsoft.VSCode", Active: true},
		{PID: 40, Name: "Alacritty", BundleID: "org.alacritty"},
		{PID: 50, Name: "Notes", BundleID: "com.apple.Notes"},
		{PID: 60, Name: "Calendar", BundleID: "com.apple.iCal"},
	}
	mru = tracker.snapshotAndPrune(apps)
	zOrder := map[int]int{
		30: 0,
		40: 1,
		50: 2,
	}
	sortRunningApps(apps, mru, zOrder)
	gotPIDs := make([]int, len(apps))
	for i, a := range apps {
		gotPIDs[i] = a.PID
	}
	// Expected:
	// 1. Code (Active + highest MRU)
	// 2. Safari (2nd highest MRU)
	// 3. Finder (3rd highest MRU)
	// 4. Alacritty (no MRU, zOrder 1)
	// 5. Notes (no MRU, zOrder 2)
	// 6. Calendar (no MRU, no zOrder -> alphabetical fallback)
	wantPIDs := []int{30, 10, 20, 40, 50, 60}
	if !slices.Equal(gotPIDs, wantPIDs) {
		t.Fatalf("sortRunningApps order = %v, want %v", gotPIDs, wantPIDs)
	}

	// Prune terminated PID 10 (Safari) and verify it is removed from tracker.
	remaining := []domain.RemoteAppInfo{
		{PID: 20, Name: "Finder", BundleID: "com.apple.finder", Active: true},
	}
	pruned := tracker.snapshotAndPrune(remaining)
	if _, exists := pruned[10]; exists {
		t.Fatalf("expected terminated PID 10 to be pruned: %v", pruned)
	}
	if pruned[20] <= mru[30] {
		t.Fatalf("expected newly active Finder MRU (%d) > old Code MRU (%d)", pruned[20], mru[30])
	}
}

func TestWindowZOrderBindings(t *testing.T) {
	if _, err := loadWindowOrder(); err != nil {
		t.Fatal(err)
	}
	defer autoreleasePool()()
	order := windowZOrderPIDs()
	for pid, rank := range order {
		if pid <= 0 || rank < 0 {
			t.Fatalf("invalid window z-order entry: pid=%d rank=%d", pid, rank)
		}
	}
}

func TestRemoteModifiers(t *testing.T) {
	ctx := t.Context()

	type postedEvent struct {
		tap       uint32
		kind      string // "key", "mouse", "scroll"
		mouseKind uint32
		keyCode   uint16
		down      bool
		evType    uint32
		flags     uint64
		userData  int64
	}

	nextRef := uintptr(100)
	live := map[uintptr]*postedEvent{}
	var posted []postedEvent
	var physicalFlags uint64
	trusted := true
	sourceRef := uintptr(999)
	sourceReleased := 0

	desk := &macDesktop{api: &macAPI{
		axTrusted: func() bool { return trusted },
		createSource: func(stateID int32) uintptr {
			if stateID == cgEventSourceStateCombinedSession {
				return sourceRef
			}
			return 0
		},
		sourceFlagsState: func(int32) uint64 { return physicalFlags },
		createKey: func(_ uintptr, code uint16, down bool) uintptr {
			nextRef++
			live[nextRef] = &postedEvent{kind: "key", keyCode: code, down: down}
			return nextRef
		},
		setEventType: func(ev uintptr, kind uint32) {
			if e := live[ev]; e != nil {
				e.evType = kind
			}
		},
		setFlags: func(ev uintptr, flags uint64) {
			if e := live[ev]; e != nil {
				e.flags = flags
			}
		},
		setInt: func(ev uintptr, field uint32, value int64) {
			if e := live[ev]; e != nil && field == cgEventSourceUserData {
				e.userData = value
			}
		},
		postEvent: func(tap uint32, ev uintptr) {
			if e := live[ev]; e != nil {
				cp := *e
				cp.tap = tap
				posted = append(posted, cp)
			}
		},
		release: func(ref uintptr) {
			if ref == sourceRef {
				sourceReleased++
			}
			delete(live, ref)
		},
	}}
	desk.mouse.api = &mouseAPI{
		create: func(uintptr) uintptr { return 1 }, location: func(uintptr) point { return point{50, 50} },
		displays: func(_ uint32, _ *uint32, count *uint32) int32 { *count = 1; return 0 },
		bounds:   func(uint32) displayRect { return displayRect{0, 0, 200, 100} },
		mouse: func(_ uintptr, kind uint32, _ point, _ uint32) uintptr {
			nextRef++
			live[nextRef] = &postedEvent{kind: "mouse", mouseKind: kind}
			return nextRef
		},
		setInt: func(ev uintptr, field uint32, value int64) {
			if e := live[ev]; e != nil && field == cgEventSourceUserData {
				e.userData = value
			}
		},
		scroll: func(_ uintptr, _, _ uint32, _, _, _ int32) uintptr {
			nextRef++
			live[nextRef] = &postedEvent{kind: "scroll"}
			return nextRef
		},
	}

	b := &bridge{platform: func() (desktop, error) { return desk, nil }}
	const (
		capsLockFlag uint64 = 1 << 16
		cmdMask             = cgFlagMaskCommand | cgFlagMaskDeviceLeftCmd
		optMask             = cgFlagMaskOption | cgFlagMaskDeviceLeftOpt
		ctrlMask            = cgFlagMaskControl | cgFlagMaskDeviceLeftCtrl
		shiftMask           = cgFlagMaskShift | cgFlagMaskDeviceLeftShift
	)

	// 1. Single modifier press (cmd) preserves non-managed physical flags (e.g. CapsLock).
	physicalFlags = capsLockFlag
	got, err := b.SetRemoteModifiers(ctx, []domain.RemoteModifier{domain.RemoteCmd})
	if err != nil || !slices.Equal(got, []domain.RemoteModifier{domain.RemoteCmd}) {
		t.Fatalf("SetRemoteModifiers([cmd]) = %v, %v", got, err)
	}
	if len(posted) != 1 {
		t.Fatalf("expected 1 event, got %d: %+v", len(posted), posted)
	}
	ev := posted[0]
	if ev.tap != cgEventTapHID || ev.keyCode != keyCodeLeftCmd || !ev.down ||
		ev.evType != cgEventFlagsChanged || ev.flags != (capsLockFlag|cmdMask) ||
		ev.userData != domain.InjectedEventMarker {
		t.Fatalf("unexpected cmd down event: %+v", ev)
	}
	if sourceReleased == 0 {
		t.Fatal("event source was not released")
	}

	// 2. Mouse click, drag, and scroll wheel inject held modifiers + physical flags.
	posted = nil
	physicalFlags = capsLockFlag | cmdMask
	if err := b.MouseClick(ctx, domain.RemoteLeft, 1); err != nil {
		t.Fatal(err)
	}
	if err := b.MouseDown(ctx, domain.RemoteLeft); err != nil {
		t.Fatal(err)
	}
	if err := b.MoveMouse(ctx, 10, 5); err != nil {
		t.Fatal(err)
	}
	if err := b.MouseUp(ctx, domain.RemoteLeft); err != nil {
		t.Fatal(err)
	}
	if err := b.ScrollWheel(ctx, 0, -10); err != nil {
		t.Fatal(err)
	}
	if len(posted) != 6 {
		t.Fatalf("expected 6 mouse/scroll events, got %d: %+v", len(posted), posted)
	}
	for i, e := range posted {
		if e.flags != (capsLockFlag | cmdMask) {
			t.Fatalf("event %d (%s) flags = %#x, want %#x", i, e.kind, e.flags, capsLockFlag|cmdMask)
		}
	}

	// 3. PressKey merges explicit mods with held mods without duplicate error.
	posted = nil
	if err := b.PressKey(ctx, "c", nil); err != nil {
		t.Fatalf("PressKey(c, nil) with cmd held: %v", err)
	}
	if err := b.PressKey(ctx, "c", []domain.RemoteModifier{domain.RemoteCmd}); err != nil {
		t.Fatalf("PressKey(c, [cmd]) with cmd held: %v", err)
	}
	if err := b.PressKey(ctx, "c", []domain.RemoteModifier{domain.RemoteShift}); err != nil {
		t.Fatalf("PressKey(c, [shift]) with cmd held: %v", err)
	}
	if err := b.PressKey(ctx, "c", []domain.RemoteModifier{domain.RemoteShift, domain.RemoteShift}); err == nil {
		t.Fatal("PressKey accepted explicit duplicate modifier")
	}
	if len(posted) != 6 {
		t.Fatalf("expected 6 key events, got %d", len(posted))
	}
	if posted[0].flags != cmdMask || posted[2].flags != cmdMask || posted[4].flags != (cgFlagMaskShift|cmdMask) {
		t.Fatalf("unexpected PressKey merged flags: %#x, %#x, %#x", posted[0].flags, posted[2].flags, posted[4].flags)
	}

	// 4. Multi-key combo + deduplication & canonical order (cmd, opt, ctrl, shift).
	posted = nil
	physicalFlags = cmdMask // simulate HID state reflecting previous synthetic cmd
	got, err = b.SetRemoteModifiers(ctx, []domain.RemoteModifier{domain.RemoteShift, domain.RemoteCtrl, domain.RemoteCmd, domain.RemoteShift})
	if err != nil || !slices.Equal(got, []domain.RemoteModifier{domain.RemoteCmd, domain.RemoteCtrl, domain.RemoteShift}) {
		t.Fatalf("SetRemoteModifiers combo = %v, %v", got, err)
	}
	if len(posted) != 2 {
		t.Fatalf("expected 2 incremental press events (ctrl, shift), got %d: %+v", len(posted), posted)
	}
	if posted[0].keyCode != keyCodeLeftCtrl || !posted[0].down || posted[0].flags != (cmdMask|ctrlMask) {
		t.Fatalf("unexpected ctrl press event: %+v", posted[0])
	}
	if posted[1].keyCode != keyCodeLeftShift || !posted[1].down || posted[1].flags != (cmdMask|ctrlMask|shiftMask) {
		t.Fatalf("unexpected shift press event: %+v", posted[1])
	}

	// Idempotent call emits no events.
	posted = nil
	got, err = b.SetRemoteModifiers(ctx, []domain.RemoteModifier{domain.RemoteShift, domain.RemoteCmd, domain.RemoteCtrl})
	if err != nil || !slices.Equal(got, []domain.RemoteModifier{domain.RemoteCmd, domain.RemoteCtrl, domain.RemoteShift}) || len(posted) != 0 {
		t.Fatalf("idempotent SetRemoteModifiers = %v, %v, events=%d", got, err, len(posted))
	}

	// Invalid modifier rejected without modifying state.
	if _, err := b.SetRemoteModifiers(ctx, []domain.RemoteModifier{"meta"}); err == nil {
		t.Fatal("accepted invalid modifier")
	}

	// Transition from [cmd, ctrl, shift] -> [opt] releases shift, ctrl, cmd then presses opt.
	posted = nil
	physicalFlags = cmdMask | ctrlMask | shiftMask
	got, err = b.SetRemoteModifiers(ctx, []domain.RemoteModifier{domain.RemoteOpt})
	if err != nil || !slices.Equal(got, []domain.RemoteModifier{domain.RemoteOpt}) {
		t.Fatalf("transition to [opt] = %v, %v", got, err)
	}
	if len(posted) != 4 {
		t.Fatalf("expected 4 transition events, got %d: %+v", len(posted), posted)
	}
	if posted[0].keyCode != keyCodeLeftShift || posted[0].down || posted[0].flags != (cmdMask|ctrlMask) ||
		posted[1].keyCode != keyCodeLeftCtrl || posted[1].down || posted[1].flags != cmdMask ||
		posted[2].keyCode != keyCodeLeftCmd || posted[2].down || posted[2].flags != 0 ||
		posted[3].keyCode != keyCodeLeftOpt || !posted[3].down || posted[3].flags != optMask {
		t.Fatalf("unexpected transition sequence: %+v", posted)
	}

	// 5. Idempotent ReleaseRemoteModifiers (even with cancelled ctx).
	posted = nil
	canceledCtx, cancel := context.WithCancel(ctx)
	cancel()
	if err := b.ReleaseRemoteModifiers(canceledCtx); err != nil {
		t.Fatalf("ReleaseRemoteModifiers: %v", err)
	}
	if len(posted) != 1 || posted[0].keyCode != keyCodeLeftOpt || posted[0].down || posted[0].flags != 0 {
		t.Fatalf("unexpected release event: %+v", posted)
	}
	posted = nil
	if err := b.ReleaseRemoteModifiers(ctx); err != nil || len(posted) != 0 {
		t.Fatalf("second ReleaseRemoteModifiers = %v, events=%d", err, len(posted))
	}

	// 6. Permission revocation clears held state on both SetRemoteModifiers and ReleaseRemoteModifiers.
	if _, err := b.SetRemoteModifiers(ctx, []domain.RemoteModifier{domain.RemoteCmd}); err != nil {
		t.Fatal(err)
	}
	trusted = false
	posted = nil
	if got, err := b.SetRemoteModifiers(ctx, []domain.RemoteModifier{domain.RemoteShift}); !errors.Is(err, domain.ErrPermissionRequired) || got != nil {
		t.Fatalf("SetRemoteModifiers without AX = %v, %v", got, err)
	}
	if desk.heldModifiersMask() != 0 {
		t.Fatalf("heldMods not cleared after AX revocation: %#x", desk.heldModifiersMask())
	}

	// Re-grant, hold cmd, revoke AX, verify ReleaseRemoteModifiers clears state without error or events.
	trusted = true
	if _, err := b.SetRemoteModifiers(ctx, []domain.RemoteModifier{domain.RemoteCmd}); err != nil {
		t.Fatal(err)
	}
	trusted = false
	posted = nil
	if err := b.ReleaseRemoteModifiers(ctx); err != nil {
		t.Fatalf("ReleaseRemoteModifiers without AX should not error, got %v", err)
	}
	if len(posted) != 0 || desk.heldModifiersMask() != 0 {
		t.Fatalf("ReleaseRemoteModifiers without AX posted=%d held=%#x", len(posted), desk.heldModifiersMask())
	}
}

func TestAudioVolumeBindingsAndReadSystemVolume(t *testing.T) {
	if _, err := loadAudioVolume(); err != nil {
		t.Fatalf("loadAudioVolume failed: %v", err)
	}

	b := &bridge{}
	canceledCtx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := b.SystemVolume(canceledCtx); !errors.Is(err, context.Canceled) {
		t.Fatalf("SystemVolume(canceled) = %v, want context.Canceled", err)
	}
	if status, err := b.SystemVolume(t.Context()); err == nil {
		if status.Level < 0 || status.Level > 1 || math.IsNaN(status.Level) {
			t.Fatalf("SystemVolume returned out-of-range level: %+v", status)
		}
	} else if !errors.Is(err, errors.ErrUnsupported) {
		t.Fatalf("SystemVolume returned unexpected error: %v", err)
	}

	// Fake CoreAudio property reader covering VirtualMainVolume, fallback scalar, mute, clamping, and errors.
	makeAPI := func(deviceID uint32, props map[audioPropertyAddress]any) *audioVolumeAPI {
		return &audioVolumeAPI{
			getProperty: func(obj uint32, addr *audioPropertyAddress, _ uint32, _ unsafe.Pointer, size *uint32, out unsafe.Pointer) int32 {
				if obj == audioSystemObject && addr.selector == audioPropDefaultOutputDevice && addr.scope == audioScopeGlobal {
					if deviceID == 0 {
						return -1
					}
					*(*uint32)(out) = deviceID
					*size = 4
					return 0
				}
				if obj != deviceID {
					return -1
				}
				val, ok := props[*addr]
				if !ok {
					return -1
				}
				switch v := val.(type) {
				case float32:
					*(*float32)(out) = v
					*size = 4
					return 0
				case uint32:
					*(*uint32)(out) = v
					*size = 4
					return 0
				default:
					return -1
				}
			},
		}
	}

	// 1. VirtualMainVolume + Mute.
	api := makeAPI(42, map[audioPropertyAddress]any{
		{selector: audioPropVirtualMainVolume, scope: audioScopeOutput, element: audioElementMain}: float32(0.625),
		{selector: audioPropMute, scope: audioScopeOutput, element: audioElementMain}:              uint32(1),
	})
	st, err := api.readSystemVolume()
	if err != nil || math.Abs(st.Level-0.625) > 1e-6 || !st.Muted {
		t.Fatalf("VirtualMainVolume read = %+v, %v", st, err)
	}

	// 2. Fallback to per-channel VolumeScalar when VirtualMainVolume is unsupported, mute property absent -> Muted: false.
	api = makeAPI(7, map[audioPropertyAddress]any{
		{selector: audioPropVolumeScalar, scope: audioScopeOutput, element: 1}: float32(0.4),
	})
	st, err = api.readSystemVolume()
	if err != nil || math.Abs(st.Level-0.4) > 1e-6 || st.Muted {
		t.Fatalf("VolumeScalar fallback = %+v, %v", st, err)
	}

	// 3. Out-of-range volume clamps into [0, 1]; NaN returns ErrUnsupported.
	api = makeAPI(7, map[audioPropertyAddress]any{
		{selector: audioPropVirtualMainVolume, scope: audioScopeOutput, element: audioElementMain}: float32(1.4),
	})
	st, err = api.readSystemVolume()
	if err != nil || st.Level != 1 {
		t.Fatalf("clamped high volume = %+v, %v", st, err)
	}
	api = makeAPI(7, map[audioPropertyAddress]any{
		{selector: audioPropVirtualMainVolume, scope: audioScopeOutput, element: audioElementMain}: float32(math.NaN()),
	})
	if _, err := api.readSystemVolume(); !errors.Is(err, errors.ErrUnsupported) {
		t.Fatalf("NaN volume err = %v, want ErrUnsupported", err)
	}

	// 4. Missing output device or unsupported volume property returns ErrUnsupported.
	if _, err := makeAPI(0, nil).readSystemVolume(); !errors.Is(err, errors.ErrUnsupported) {
		t.Fatalf("missing device err = %v, want ErrUnsupported", err)
	}
	if _, err := makeAPI(7, map[audioPropertyAddress]any{}).readSystemVolume(); !errors.Is(err, errors.ErrUnsupported) {
		t.Fatalf("unsupported volume err = %v, want ErrUnsupported", err)
	}
}

func TestSessionScreenLockBinding(t *testing.T) {
	api, err := loadSessionAPI()
	if err != nil {
		t.Fatalf("loadSessionAPI() failed: %v", err)
	}
	if api.copyCurrentDictionary == nil {
		t.Fatal("expected CGSessionCopyCurrentDictionary binding")
	}
}

func TestASCIIKeySpecMapping(t *testing.T) {
	tests := []struct {
		r     rune
		code  uint16
		shift bool
		ok    bool
	}{
		{'a', 0, false, true},
		{'A', 0, true, true},
		{'z', 6, false, true},
		{'Z', 6, true, true},
		{'1', 18, false, true},
		{'!', 18, true, true},
		{'@', 19, true, true},
		{'_', 27, true, true},
		{'+', 24, true, true},
		{':', 41, true, true},
		{'"', 39, true, true},
		{'?', 44, true, true},
		{'~', 50, true, true},
		{' ', 49, false, true},
		{'\n', 36, false, true},
		{'\r', 36, false, true},
		{'\t', 48, false, true},
		{'-', 27, false, true},
		{'/', 44, false, true},
		{'中', 0, false, false},
		{'😀', 0, false, false},
	}
	for _, tc := range tests {
		code, shift, ok := asciiKeySpec(tc.r)
		if ok != tc.ok || code != tc.code || shift != tc.shift {
			t.Fatalf("asciiKeySpec(%q) = (code=%d shift=%v ok=%v), want (code=%d shift=%v ok=%v)",
				tc.r, code, shift, ok, tc.code, tc.shift, tc.ok)
		}
	}
}

func TestTypeRemoteTextBypassesSecureFieldAndUsesHIDTap(t *testing.T) {
	ctx := t.Context()
	type keyEv struct {
		tap      uint32
		code     uint16
		down     bool
		flags    uint64
		userData int64
		unicode  []uint16
	}
	nextRef := uintptr(200)
	live := map[uintptr]*keyEv{}
	var posted []keyEv
	var pressKeyTaps []uint32
	locked := false
	secureInput := false
	failCreateKey := false
	held := cgFlagMaskCommand | cgFlagMaskDeviceLeftCmd

	desk := &macDesktop{
		api: &macAPI{
			axTrusted:          func() bool { return true },
			isSecureEventInput: func() bool { return secureInput },
			release:            func(ref uintptr) { delete(live, ref) },
			createKey: func(_ uintptr, code uint16, down bool) uintptr {
				if failCreateKey {
					return 0
				}
				nextRef++
				live[nextRef] = &keyEv{code: code, down: down}
				return nextRef
			},
			setFlags: func(ev uintptr, flags uint64) {
				if e := live[ev]; e != nil {
					e.flags = flags
				}
			},
			setInt: func(ev uintptr, field uint32, val int64) {
				if e := live[ev]; e != nil && field == cgEventSourceUserData {
					e.userData = val
				}
			},
			setUnicode: func(ev uintptr, n uintptr, ptr *uint16) {
				if e := live[ev]; e != nil && n > 0 && ptr != nil {
					e.unicode = append([]uint16(nil), unsafe.Slice(ptr, int(n))...)
				}
			},
			postEvent: func(tap uint32, ev uintptr) {
				if e := live[ev]; e != nil {
					cp := *e
					cp.tap = tap
					posted = append(posted, cp)
					pressKeyTaps = append(pressKeyTaps, tap)
				}
			},
		},
		screenLockedFn: func() bool { return locked },
	}
	_ = pressKeyTaps
	desk.mouse.heldMods = held
	b := &bridge{platform: func() (desktop, error) { return desk, nil }}

	assertHardwareAb1Bang := func(label string, wantHeld uint64) {
		t.Helper()
		posted = nil
		if err := b.TypeRemoteText(ctx, "Ab1!"); err != nil {
			t.Fatalf("%s TypeRemoteText(Ab1!) err = %v", label, err)
		}
		if len(posted) != 8 {
			t.Fatalf("%s posted %d events, want 8: %+v", label, len(posted), posted)
		}
		for i, e := range posted {
			if e.tap != cgEventTapHID {
				t.Fatalf("%s event[%d] tap=%d, want kCGHIDEventTap (%d)", label, i, e.tap, cgEventTapHID)
			}
			if e.userData != domain.InjectedEventMarker {
				t.Fatalf("%s event[%d] userData=%#x, want %#x", label, i, e.userData, domain.InjectedEventMarker)
			}
			if len(e.unicode) != 0 {
				t.Fatalf("%s event[%d] unexpectedly used unicode string: %+v", label, i, e)
			}
		}
		if posted[0].code != 0 || posted[0].flags != (wantHeld|cgFlagMaskShift) ||
			posted[2].code != 11 || posted[2].flags != wantHeld ||
			posted[4].code != 18 || posted[4].flags != wantHeld ||
			posted[6].code != 18 || posted[6].flags != (wantHeld|cgFlagMaskShift) {
			t.Fatalf("%s unexpected hardware keyCodes: %+v", label, posted)
		}
	}

	// 1. Normal mode (unlocked, non-secure, held == 0): printable ASCII goes through
	// virtualKey=0 + CGEventKeyboardSetUnicodeString so macOS Chinese IME does not
	// intercept Latin letters as Pinyin; only \n/\r/\t use hardware keyCodes after flush.
	desk.mouse.heldMods = 0
	locked = false
	secureInput = false
	for _, sample := range []string{"hello", "a", "Hello 世界 123!"} {
		posted = nil
		if err := b.TypeRemoteText(ctx, sample); err != nil {
			t.Fatalf("normal TypeRemoteText(%q) failed: %v", sample, err)
		}
		if len(posted) != 2 {
			t.Fatalf("normal TypeRemoteText(%q) posted %d events, want 2: %+v", sample, len(posted), posted)
		}
		wantUnits := utf16.Encode([]rune(sample))
		for i, e := range posted {
			if e.tap != cgEventTapHID || e.code != 0 || e.flags != 0 ||
				e.userData != domain.InjectedEventMarker || !slices.Equal(e.unicode, wantUnits) {
				t.Fatalf("normal TypeRemoteText(%q) event[%d] = %+v, want tap=HID code=0 flags=0 unicode=%v",
					sample, i, e, wantUnits)
			}
		}
	}
	if !desk.mouse.needsCursorWake.Load() {
		t.Fatal("expected TypeRemoteText to set needsCursorWake")
	}

	// Mixed printable ASCII + Chinese + \n/\t/\r\n: flush Unicode before hardware Return/Tab.
	posted = nil
	if err := b.TypeRemoteText(ctx, "hi\nworld\t!"); err != nil {
		t.Fatalf("normal mixed control TypeRemoteText failed: %v", err)
	}
	if len(posted) != 10 {
		t.Fatalf("normal mixed control posted %d events, want 10: %+v", len(posted), posted)
	}
	if posted[0].code != 0 || !slices.Equal(posted[0].unicode, utf16.Encode([]rune("hi"))) ||
		posted[2].code != 36 || len(posted[2].unicode) != 0 ||
		posted[4].code != 0 || !slices.Equal(posted[4].unicode, utf16.Encode([]rune("world"))) ||
		posted[6].code != 48 || len(posted[6].unicode) != 0 ||
		posted[8].code != 0 || !slices.Equal(posted[8].unicode, utf16.Encode([]rune("!"))) {
		t.Fatalf("unexpected normal mixed control sequence: %+v", posted)
	}

	posted = nil
	if err := b.TypeRemoteText(ctx, "aA!\r\n中😀"); err != nil {
		t.Fatalf("normal CRLF TypeRemoteText failed: %v", err)
	}
	if len(posted) != 6 {
		t.Fatalf("normal CRLF posted %d events, want 6: %+v", len(posted), posted)
	}
	if posted[0].code != 0 || posted[0].flags != 0 || !slices.Equal(posted[0].unicode, utf16.Encode([]rune("aA!"))) ||
		posted[2].code != 36 || len(posted[2].unicode) != 0 ||
		posted[4].code != 0 || posted[4].flags != 0 || !slices.Equal(posted[4].unicode, utf16.Encode([]rune("中😀"))) {
		t.Fatalf("unexpected normal CRLF sequence: %+v", posted)
	}

	// Mixed ASCII + CJK longer than maxUnicodeUnits (20) splits into bounded Unicode chunks.
	posted = nil
	longMixed := strings.Repeat("a中", 12) // 24 UTF-16 units
	if err := b.TypeRemoteText(ctx, longMixed); err != nil {
		t.Fatalf("long mixed TypeRemoteText failed: %v", err)
	}
	if len(posted) != 4 {
		t.Fatalf("long mixed posted %d events, want 4: %+v", len(posted), posted)
	}
	allUnits := utf16.Encode([]rune(longMixed))
	if !slices.Equal(posted[0].unicode, allUnits[:20]) || !slices.Equal(posted[2].unicode, allUnits[20:]) {
		t.Fatalf("unexpected long mixed chunking: %+v, %+v", posted[0].unicode, posted[2].unicode)
	}

	// 2. Held modifier mode (held != 0): ASCII uses hardware virtual keyCodes + held flags.
	desk.mouse.heldMods = held
	posted = nil
	if err := b.TypeRemoteText(ctx, "a"); err != nil {
		t.Fatalf("held TypeRemoteText(a) failed: %v", err)
	}
	if len(posted) != 2 || posted[0].code != 0 || posted[0].flags != held || len(posted[0].unicode) != 0 {
		t.Fatalf("held TypeRemoteText(a) = %+v, want hardware code=0 flags=%#x unicode=nil", posted, held)
	}
	posted = nil
	if err := b.TypeRemoteText(ctx, "aA!\r\n中😀"); err != nil {
		t.Fatalf("held TypeRemoteText failed: %v", err)
	}
	// Expect down+up for: 'a', 'A', '!', '\n', and Unicode chunk "中😀" => 10 events.
	if len(posted) != 10 {
		t.Fatalf("held posted %d events, want 10: %+v", len(posted), posted)
	}
	for i, e := range posted {
		if e.tap != cgEventTapHID {
			t.Fatalf("event[%d] tap=%d, want kCGHIDEventTap (%d)", i, e.tap, cgEventTapHID)
		}
		if e.userData != domain.InjectedEventMarker {
			t.Fatalf("event[%d] userData=%#x, want %#x", i, e.userData, domain.InjectedEventMarker)
		}
	}
	if posted[0].code != 0 || posted[0].flags != held || len(posted[0].unicode) != 0 {
		t.Fatalf("'a' event = %+v, want code=0 flags=%#x unicode=nil", posted[0], held)
	}
	if posted[2].code != 0 || posted[2].flags != (held|cgFlagMaskShift) || len(posted[2].unicode) != 0 {
		t.Fatalf("'A' event = %+v, want code=0 flags=%#x unicode=nil", posted[2], held|cgFlagMaskShift)
	}
	if posted[4].code != 18 || posted[4].flags != (held|cgFlagMaskShift) || len(posted[4].unicode) != 0 {
		t.Fatalf("'!' event = %+v, want code=18 flags=%#x unicode=nil", posted[4], held|cgFlagMaskShift)
	}
	if posted[6].code != 36 || posted[6].flags != held || len(posted[6].unicode) != 0 {
		t.Fatalf("CRLF event = %+v, want single Enter code=36 unicode=nil", posted[6])
	}
	wantUnicode := utf16.Encode([]rune("中😀"))
	if posted[8].code != 0 || !slices.Equal(posted[8].unicode, wantUnicode) {
		t.Fatalf("Unicode event = %+v, want code=0 units=%v", posted[8], wantUnicode)
	}

	// 3. Dictation InjectText STILL rejects AXSecureTextField with ErrSecureField,
	// whereas TypeRemoteText does NOT route through InjectText / ErrSecureField.
	dictationBridge, _ := newVerifyingTestBridge(pasteTarget{pid: 42, secureField: true})
	if _, err := dictationBridge.InjectText(ctx, domain.InjectionRequest{Text: "secret", Method: domain.OutputAuto}); !errors.Is(err, domain.ErrSecureField) {
		t.Fatalf("dictation InjectText on secure field = %v, want ErrSecureField", err)
	}

	// 4. Secure input modes (Carbon IsSecureEventInputEnabled and AXSecureTextField hook)
	// preserve hardware virtual keyCodes + Shift on kCGHIDEventTap even when held == 0.
	desk.mouse.heldMods = 0
	locked = false
	secureInput = true
	assertHardwareAb1Bang("carbon secure input", 0)
	secureInput = false
	desk.secureInputFn = func() bool { return true }
	assertHardwareAb1Bang("secureInputFn hook", 0)
	desk.secureInputFn = nil

	// 5. Locked screen preserves hardware virtual keyCodes on kCGHIDEventTap (both held == 0 and held != 0).
	locked = true
	assertHardwareAb1Bang("locked (no mods)", 0)

	desk.mouse.heldMods = held
	posted = nil
	pressKeyTaps = nil
	if err := b.TypeRemoteText(ctx, "Pa1!"); err != nil {
		t.Fatalf("locked TypeRemoteText err = %v, want nil (attempt via HID tap)", err)
	}
	if len(posted) != 8 {
		t.Fatalf("locked TypeRemoteText posted %d events, want 8: %+v", len(posted), posted)
	}
	for i, e := range posted {
		if e.tap != cgEventTapHID {
			t.Fatalf("locked TypeRemoteText event[%d] tap=%d, want kCGHIDEventTap (%d)", i, e.tap, cgEventTapHID)
		}
	}
	if posted[0].code != 35 || posted[0].flags != (held|cgFlagMaskShift) ||
		posted[2].code != 0 || posted[2].flags != held ||
		posted[4].code != 18 || posted[4].flags != held ||
		posted[6].code != 18 || posted[6].flags != (held|cgFlagMaskShift) {
		t.Fatalf("unexpected locked TypeRemoteText virtual keyCodes: %+v", posted)
	}

	posted = nil
	pressKeyTaps = nil
	for _, k := range []string{"backspace", "enter", "left"} {
		if err := b.PressKey(ctx, k, nil); err != nil {
			t.Fatalf("locked PressKey(%q) err = %v, want nil", k, err)
		}
	}
	if len(posted) != 6 || len(pressKeyTaps) != 6 {
		t.Fatalf("locked PressKey posted %d events, want 6: %+v", len(posted), posted)
	}
	for i, tap := range pressKeyTaps {
		if tap != cgEventTapHID {
			t.Fatalf("locked PressKey event[%d] tap=%d, want kCGHIDEventTap (%d)", i, tap, cgEventTapHID)
		}
	}
	if posted[0].code != 51 || posted[2].code != 36 || posted[4].code != 123 {
		t.Fatalf("unexpected locked PressKey codes: %+v", posted)
	}

	// 6. Event creation failure while IsSecureEventInputEnabled wraps ErrSecureInput ONLY (not ErrScreenLocked).
	locked = true
	secureInput = true
	failCreateKey = true
	if err := b.TypeRemoteText(ctx, "a"); !errors.Is(err, domain.ErrSecureInput) || errors.Is(err, domain.ErrScreenLocked) {
		t.Fatalf("secure input failure (locked) err = %v, want ErrSecureInput only", err)
	}
	if err := b.PressKey(ctx, "enter", nil); !errors.Is(err, domain.ErrSecureInput) || errors.Is(err, domain.ErrScreenLocked) {
		t.Fatalf("PressKey secure input failure (locked) err = %v, want ErrSecureInput only", err)
	}
	// Also verify unlocked + secureInput failure.
	locked = false
	if err := b.TypeRemoteText(ctx, "a"); !errors.Is(err, domain.ErrSecureInput) || errors.Is(err, domain.ErrScreenLocked) {
		t.Fatalf("secure input failure (unlocked) err = %v, want ErrSecureInput only", err)
	}
}

func TestSendMediaKeyBrightnessAndTrackControls(t *testing.T) {
	if _, err := loadMacAPI(); err != nil {
		t.Fatal(err)
	}
	wantCodes := map[domain.RemoteMediaAction]int{
		domain.RemoteVolumeUp:       nxKeyTypeSoundUp,
		domain.RemoteVolumeDown:     nxKeyTypeSoundDown,
		domain.RemoteBrightnessUp:   nxKeyTypeBrightnessUp,
		domain.RemoteBrightnessDown: nxKeyTypeBrightnessDown,
		domain.RemoteMute:           nxKeyTypeMute,
		domain.RemotePlayPause:      nxKeyTypePlay,
		domain.RemoteMediaNext:      nxKeyTypeNext,
		domain.RemoteMediaPrev:      nxKeyTypePrevious,
	}
	for action, want := range wantCodes {
		if got, ok := mediaCodes[action]; !ok || got != want {
			t.Fatalf("mediaCodes[%q] = (%d, %v), want (%d, true)", action, got, ok, want)
		}
	}

	trusted := true
	var postedCount int
	var markedCount int
	desk := &macDesktop{api: &macAPI{
		axTrusted: func() bool { return trusted },
		setInt: func(_ uintptr, field uint32, val int64) {
			if field == cgEventSourceUserData && val == domain.InjectedEventMarker {
				markedCount++
			}
		},
		postEvent: func(tap uint32, cg uintptr) {
			if tap == 0 && cg != 0 {
				postedCount++
			}
		},
	}}
	b := &bridge{platform: func() (desktop, error) { return desk, nil }}
	ctx := t.Context()

	for _, action := range []domain.RemoteMediaAction{
		domain.RemoteBrightnessDown,
		domain.RemoteBrightnessUp,
		domain.RemoteMediaPrev,
		domain.RemotePlayPause,
		domain.RemoteMediaNext,
		domain.RemoteMute,
	} {
		postedCount = 0
		markedCount = 0
		if err := b.SendMediaKey(ctx, action); err != nil {
			t.Fatalf("SendMediaKey(%q) error = %v", action, err)
		}
		if postedCount != 2 || markedCount != 2 {
			t.Fatalf("SendMediaKey(%q) posted=%d marked=%d, want 2 down+up events with InjectedEventMarker", action, postedCount, markedCount)
		}
	}

	if err := b.SendMediaKey(ctx, "unsupported_key"); err == nil {
		t.Fatal("SendMediaKey accepted invalid action")
	}

	trusted = false
	if err := b.SendMediaKey(ctx, domain.RemoteBrightnessUp); !errors.Is(err, domain.ErrPermissionRequired) {
		t.Fatalf("SendMediaKey without AX = %v, want ErrPermissionRequired", err)
	}
}

func TestMouseSubpixelAccumulationPersistentSourceAndWarpWake(t *testing.T) {
	ctx := t.Context()
	type mouseEv struct {
		source   uintptr
		tap      uint32
		kind     uint32
		pos      point
		dx, dy   int64
		userData int64
	}
	const wantSource uintptr = 0x501
	var sourceCalls int
	var posted []mouseEv
	var warped []point
	nextRef := uintptr(300)
	live := map[uintptr]*mouseEv{}
	cursor := point{100, 100}

	desk := &macDesktop{api: &macAPI{
		axTrusted: func() bool { return true },
		createSource: func(state int32) uintptr {
			sourceCalls++
			if state == cgEventSourceStateHIDSystem {
				return wantSource
			}
			return 0
		},
		release: func(ref uintptr) { delete(live, ref) },
		postEvent: func(tap uint32, ev uintptr) {
			if e := live[ev]; e != nil {
				cp := *e
				cp.tap = tap
				posted = append(posted, cp)
			}
		},
	}}
	desk.mouse.api = &mouseAPI{
		create:   func(uintptr) uintptr { return 1 },
		location: func(uintptr) point { return cursor },
		displays: func(_ uint32, _ *uint32, count *uint32) int32 { *count = 1; return 0 },
		bounds:   func(uint32) displayRect { return displayRect{0, 0, 500, 500} },
		mouse: func(src uintptr, kind uint32, pos point, _ uint32) uintptr {
			nextRef++
			live[nextRef] = &mouseEv{source: src, kind: kind, pos: pos}
			return nextRef
		},
		setInt: func(ev uintptr, field uint32, val int64) {
			e := live[ev]
			if e == nil {
				return
			}
			switch field {
			case 4:
				e.dx = val
			case 5:
				e.dy = val
			case cgEventSourceUserData:
				e.userData = val
			}
		},
		warp: func(pos point) int32 {
			warped = append(warped, pos)
			cursor = pos
			return 0
		},
	}
	b := &bridge{platform: func() (desktop, error) { return desk, nil }}

	// 1. Subpixel moves accumulate across calls before emitting a (1,1) event.
	if err := b.MoveMouse(ctx, 0.2, 0.2); err != nil {
		t.Fatal(err)
	}
	if err := b.MoveMouse(ctx, 0.2, 0.2); err != nil {
		t.Fatal(err)
	}
	if len(posted) != 0 {
		t.Fatalf("expected subpixel moves <0.5 to accumulate silently, got %+v", posted)
	}
	if err := b.MoveMouse(ctx, 0.2, 0.2); err != nil {
		t.Fatal(err)
	}
	if len(posted) != 1 || posted[0].dx != 1 || posted[0].dy != 1 || posted[0].source != wantSource || posted[0].tap != cgEventTapHID {
		t.Fatalf("unexpected accumulated move event: %+v", posted)
	}

	// 2. First subpixel move after keyboard injection must emit a non-zero wake move.
	posted = nil
	desk.mouse.needsCursorWake.Store(true)
	if err := b.MoveMouse(ctx, 0.2, 0); err != nil {
		t.Fatal(err)
	}
	if len(posted) != 1 || posted[0].dx != 1 || posted[0].userData != domain.InjectedEventMarker || posted[0].source != wantSource {
		t.Fatalf("expected non-zero wake move after typing, got %+v", posted)
	}
	if desk.mouse.needsCursorWake.Load() {
		t.Fatal("expected needsCursorWake cleared after wake move")
	}

	// 3. WarpCursor resets subpixel residual and immediately posts kCGEventMouseMoved with marker.
	posted = nil
	desk.mouse.fracX, desk.mouse.fracY = 0.4, 0.4
	if err := b.WarpCursor(ctx, 250, 300); err != nil {
		t.Fatal(err)
	}
	if len(warped) != 1 || warped[0] != (point{250, 300}) {
		t.Fatalf("warped = %+v, want [{250 300}]", warped)
	}
	if len(posted) != 1 || posted[0].kind != 5 || posted[0].pos != (point{250, 300}) ||
		posted[0].userData != domain.InjectedEventMarker || posted[0].source != wantSource || posted[0].tap != cgEventTapHID {
		t.Fatalf("expected warp wake mouseMoved event, got %+v", posted)
	}
	if desk.mouse.fracX != 0 || desk.mouse.fracY != 0 {
		t.Fatalf("expected subpixel remainder reset on warp, got (%v, %v)", desk.mouse.fracX, desk.mouse.fracY)
	}

	// 4. Persistent CGEventSource created exactly once across all calls.
	if sourceCalls != 1 {
		t.Fatalf("expected persistent CGEventSource created once, got %d", sourceCalls)
	}
}

type pasteFileFakeDesktop struct {
	fakeDesktop
	writeTimes []time.Time
	pasteTimes []time.Time
	files      []string
}

func (f *pasteFileFakeDesktop) frontmostBundleID() string {
	return f.app.BundleID
}

func (f *pasteFileFakeDesktop) clipboardWriteFile(path, mime string, expected *int) (*int, error) {
	if expected != nil && f.board.change != *expected {
		return nil, errClipboardChanged
	}
	f.board.change++
	f.files = append(f.files, path)
	f.writeTimes = append(f.writeTimes, time.Now())
	f.board.items = [][]clipboardFlavor{{{kind: fileURLType, data: []byte("file://" + path)}}}
	ch := f.board.change
	return &ch, nil
}

func (f *pasteFileFakeDesktop) paste(_ int) error {
	f.pastes++
	f.pasteTimes = append(f.pasteTimes, time.Now())
	return f.pasteErr
}

func TestPasteFileTerminalRestoreDelayAndSpacing(t *testing.T) {
	dir := t.TempDir()
	file1 := filepath.Join(dir, "photo1.png")
	file2 := filepath.Join(dir, "photo2.png")
	if err := os.WriteFile(file1, []byte("png1"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file2, []byte("png2"), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Run("terminal holds clipboard restore for 1200ms and spaces back-to-back drops", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			desk := &pasteFileFakeDesktop{
				fakeDesktop: fakeDesktop{
					app:    domain.ActiveAppContext{ProcessID: 42, BundleID: "dev.herdr.app"},
					access: domain.PermissionGranted,
					board: clipboardSnapshot{
						change: 1,
						items:  [][]clipboardFlavor{{{kind: plainTextType, data: []byte("ORIGINAL")}}},
					},
				},
			}
			b := &bridge{
				platform:   func() (desktop, error) { return desk, nil },
				pasteDelay: 250 * time.Millisecond,
			}

			if err := b.PasteFile(context.Background(), file1, "image/png"); err != nil {
				t.Fatalf("first PasteFile failed: %v", err)
			}
			// Simulate rapid second drop 40ms later.
			time.Sleep(40 * time.Millisecond)
			if err := b.PasteFile(context.Background(), file2, "image/png"); err != nil {
				t.Fatalf("second PasteFile failed: %v", err)
			}
			if len(desk.writeTimes) != 2 || len(desk.pasteTimes) != 2 {
				t.Fatalf("expected 2 file writes and 2 pastes, got writes=%d pastes=%d", len(desk.writeTimes), len(desk.pasteTimes))
			}
			if spacing := desk.writeTimes[1].Sub(desk.pasteTimes[0]); spacing < defaultTerminalFilePasteSpacing {
				t.Fatalf("terminal back-to-back PasteFile spacing = %v, want >= %v", spacing, defaultTerminalFilePasteSpacing)
			}

			// Must NOT restore at 600ms or 1199ms after second paste.
			time.Sleep(600 * time.Millisecond)
			synctest.Wait()
			b.inject.Lock()
			r600 := desk.restoreCalls
			b.inject.Unlock()
			if r600 != 0 {
				t.Fatalf("terminal PasteFile restored too early at 600ms (calls=%d)", r600)
			}

			time.Sleep(599 * time.Millisecond) // total 1199ms
			synctest.Wait()
			b.inject.Lock()
			r1199 := desk.restoreCalls
			b.inject.Unlock()
			if r1199 != 0 {
				t.Fatalf("terminal PasteFile restored too early at 1199ms (calls=%d)", r1199)
			}

			// Must restore ORIGINAL clipboard at 1200ms.
			time.Sleep(1 * time.Millisecond)
			synctest.Wait()
			b.inject.Lock()
			r1200 := desk.restoreCalls
			restored := string(desk.board.items[0][0].data)
			b.inject.Unlock()
			if r1200 != 1 || restored != "ORIGINAL" {
				t.Fatalf("expected restore to ORIGINAL at 1200ms, got calls=%d text=%q", r1200, restored)
			}
		})
	})

	t.Run("non-terminal keeps 600ms restore delay and zero spacing", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			desk := &pasteFileFakeDesktop{
				fakeDesktop: fakeDesktop{
					app:    domain.ActiveAppContext{ProcessID: 42, BundleID: "com.apple.Notes"},
					access: domain.PermissionGranted,
					board: clipboardSnapshot{
						change: 1,
						items:  [][]clipboardFlavor{{{kind: plainTextType, data: []byte("ORIGINAL")}}},
					},
				},
			}
			b := &bridge{
				platform:   func() (desktop, error) { return desk, nil },
				pasteDelay: 250 * time.Millisecond,
			}

			if err := b.PasteFile(context.Background(), file1, "image/png"); err != nil {
				t.Fatalf("first PasteFile failed: %v", err)
			}
			if err := b.PasteFile(context.Background(), file2, "image/png"); err != nil {
				t.Fatalf("second PasteFile failed: %v", err)
			}
			if spacing := desk.writeTimes[1].Sub(desk.pasteTimes[0]); spacing != 0 {
				t.Fatalf("non-terminal PasteFile spacing = %v, want 0", spacing)
			}

			time.Sleep(599 * time.Millisecond)
			synctest.Wait()
			b.inject.Lock()
			r599 := desk.restoreCalls
			b.inject.Unlock()
			if r599 != 0 {
				t.Fatalf("non-terminal PasteFile restored too early at 599ms (calls=%d)", r599)
			}

			time.Sleep(1 * time.Millisecond) // total 600ms
			synctest.Wait()
			b.inject.Lock()
			r600 := desk.restoreCalls
			restored := string(desk.board.items[0][0].data)
			b.inject.Unlock()
			if r600 != 1 || restored != "ORIGINAL" {
				t.Fatalf("expected non-terminal restore to ORIGINAL at 600ms, got calls=%d text=%q", r600, restored)
			}
		})
	})
}

//go:build darwin

package native

import (
	"context"
	"errors"
	"math"
	"slices"
	"strings"
	"testing"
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

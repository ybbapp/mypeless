//go:build darwin

package native

import (
	"errors"
	"math"
	"slices"
	"strings"
	"testing"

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

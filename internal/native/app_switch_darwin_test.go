//go:build darwin

package native

import (
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
)

type recordedCGEvent struct {
	handle    uintptr
	source    uintptr
	keyCode   uint16
	down      bool
	eventType uint32
	flags     uint64
	marker    int64
	tap       uint32
}

type fakeAppSwitchAPI struct {
	mu           sync.Mutex
	trusted      bool
	postAllowed  bool
	hwFlags      uint64
	flagsFunc    func() uint64
	onPost       func(recordedCGEvent)
	failSource   bool
	sourceStates []int32
	failKeyCode  uint16
	failKeyCalls map[int]bool
	createCalls  int
	nextHandle   uintptr
	liveObjects  map[uintptr]*recordedCGEvent
	liveSources  map[uintptr]bool
	posted       []recordedCGEvent
	released     []uintptr
}

func newFakeAppSwitchAPI() *fakeAppSwitchAPI {
	return &fakeAppSwitchAPI{
		trusted:     true,
		postAllowed: true,
		nextHandle:  0x100,
		liveObjects: make(map[uintptr]*recordedCGEvent),
		liveSources: make(map[uintptr]bool),
	}
}

func (f *fakeAppSwitchAPI) axTrusted() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.trusted
}

func (f *fakeAppSwitchAPI) preflightPost() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.postAllowed
}

func (f *fakeAppSwitchAPI) createSource(stateID int32) uintptr {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sourceStates = append(f.sourceStates, stateID)
	if f.failSource {
		return 0
	}
	f.nextHandle++
	h := f.nextHandle
	f.liveSources[h] = true
	return h
}

func (f *fakeAppSwitchAPI) sourceFlagsState(_ int32) uint64 {
	f.mu.Lock()
	fn := f.flagsFunc
	flags := f.hwFlags
	f.mu.Unlock()
	if fn != nil {
		return fn()
	}
	return flags
}

func (f *fakeAppSwitchAPI) setHWFlags(flags uint64) {
	f.mu.Lock()
	f.hwFlags = flags
	f.mu.Unlock()
}

func (f *fakeAppSwitchAPI) createKey(source uintptr, keyCode uint16, down bool) uintptr {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.createCalls++
	if f.failKeyCode != 0 && keyCode == f.failKeyCode {
		return 0
	}
	if f.failKeyCalls != nil && f.failKeyCalls[f.createCalls] {
		return 0
	}
	f.nextHandle++
	h := f.nextHandle
	kind := cgEventKeyDown
	if !down {
		kind = cgEventKeyUp
	}
	// Simulate macOS occasionally creating keyDown/keyUp for modifiers so we verify SetType fixes it.
	f.liveObjects[h] = &recordedCGEvent{
		handle:    h,
		source:    source,
		keyCode:   keyCode,
		down:      down,
		eventType: kind,
	}
	return h
}

func (f *fakeAppSwitchAPI) getEventType(ev uintptr) uint32 {
	f.mu.Lock()
	defer f.mu.Unlock()
	if obj := f.liveObjects[ev]; obj != nil {
		return obj.eventType
	}
	return 0
}

func (f *fakeAppSwitchAPI) setEventType(ev uintptr, kind uint32) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if obj := f.liveObjects[ev]; obj != nil {
		obj.eventType = kind
	}
}

func (f *fakeAppSwitchAPI) setFlags(ev uintptr, flags uint64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if obj := f.liveObjects[ev]; obj != nil {
		obj.flags = flags
	}
}

func (f *fakeAppSwitchAPI) setInt(ev uintptr, field uint32, value int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if field == cgEventSourceUserData {
		if obj := f.liveObjects[ev]; obj != nil {
			obj.marker = value
		}
	}
}

func (f *fakeAppSwitchAPI) postEvent(tap uint32, ev uintptr) {
	f.mu.Lock()
	var cp recordedCGEvent
	var ok bool
	if obj := f.liveObjects[ev]; obj != nil {
		cp = *obj
		cp.tap = tap
		f.posted = append(f.posted, cp)
		ok = true
	}
	fn := f.onPost
	f.mu.Unlock()
	if ok && fn != nil {
		fn(cp)
	}
}

func (f *fakeAppSwitchAPI) release(ref uintptr) {
	if ref == 0 {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.released = append(f.released, ref)
	delete(f.liveObjects, ref)
	delete(f.liveSources, ref)
}

func (f *fakeAppSwitchAPI) leakCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.liveObjects) + len(f.liveSources)
}

func (f *fakeAppSwitchAPI) snapshotPosted() []recordedCGEvent {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.posted)
}

type fakeTimer struct {
	clock    *fakeClock
	deadline time.Time
	fn       func()
	active   bool
}

func (t *fakeTimer) Stop() bool {
	t.clock.mu.Lock()
	defer t.clock.mu.Unlock()
	was := t.active
	t.active = false
	return was
}

func (t *fakeTimer) Reset(d time.Duration) bool {
	t.clock.mu.Lock()
	defer t.clock.mu.Unlock()
	was := t.active
	t.deadline = t.clock.now.Add(d)
	t.active = true
	return was
}

type fakeClock struct {
	mu      sync.Mutex
	now     time.Time
	timers  []*fakeTimer
	sleeps  []time.Duration
	onSleep func(time.Duration)
}

func newFakeClock() *fakeClock {
	return &fakeClock{now: time.Unix(1_700_000_000, 0)}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) AfterFunc(d time.Duration, fn func()) appSwitchTimer {
	c.mu.Lock()
	defer c.mu.Unlock()
	t := &fakeTimer{clock: c, deadline: c.now.Add(d), fn: fn, active: true}
	c.timers = append(c.timers, t)
	return t
}

func (c *fakeClock) Sleep(d time.Duration) {
	c.mu.Lock()
	c.sleeps = append(c.sleeps, d)
	fn := c.onSleep
	c.mu.Unlock()
	if fn != nil {
		fn(d)
	}
}

func (c *fakeClock) snapshotSleeps() []time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.sleeps)
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	target := c.now.Add(d)
	c.mu.Unlock()

	for {
		c.mu.Lock()
		var next *fakeTimer
		for _, t := range c.timers {
			if t.active && !t.deadline.After(target) {
				if next == nil || t.deadline.Before(next.deadline) {
					next = t
				}
			}
		}
		if next == nil {
			c.now = target
			c.mu.Unlock()
			return
		}
		c.now = next.deadline
		next.active = false
		fn := next.fn
		c.mu.Unlock()
		fn()
	}
}

func TestAppSwitchMacBindingsLoaded(t *testing.T) {
	a, err := loadMacAPI()
	if err != nil {
		t.Fatal(err)
	}
	if a.preflightPost == nil || a.createSource == nil || a.sourceFlagsState == nil || a.getEventType == nil || a.setEventType == nil {
		t.Fatal("expected CoreGraphics app-switcher bindings to be loaded")
	}
}

func TestAppSwitchBeginStepCommitSequence(t *testing.T) {
	api := newFakeAppSwitchAPI()
	clock := newFakeClock()
	sw := newAppSwitcher(api, clock)

	if !sw.Available() {
		t.Fatal("expected switcher available")
	}
	if err := sw.Begin(); err != nil {
		t.Fatalf("Begin failed: %v", err)
	}
	if !sw.Active() {
		t.Fatal("expected active after Begin")
	}
	// Watchdogs must be armed before Cmd down was posted.
	if len(clock.timers) != 2 {
		t.Fatalf("expected 2 watchdog timers armed on Begin, got %d", len(clock.timers))
	}
	if err := sw.Step(2); err != nil {
		t.Fatalf("Step(+2) failed: %v", err)
	}
	if err := sw.Step(-1); err != nil {
		t.Fatalf("Step(-1) failed: %v", err)
	}
	if err := sw.Commit(); err != nil {
		t.Fatalf("Commit failed: %v", err)
	}
	if sw.Active() {
		t.Fatal("expected inactive after Commit")
	}
	if leaks := api.leakCount(); leaks != 0 {
		t.Fatalf("expected 0 leaked CF objects, got %d", leaks)
	}

	got := api.snapshotPosted()
	cmd := cgFlagMaskLeftCmd
	arrowCmd := cgFlagMaskArrowCmd
	type wantEv struct {
		key   uint16
		kind  uint32
		flags uint64
	}
	want := []wantEv{
		// Begin: Cmd down + Tab down/up with LeftCmd device bit
		{keyCodeLeftCmd, cgEventFlagsChanged, cmd},
		{keyCodeTab, cgEventKeyDown, cmd},
		{keyCodeTab, cgEventKeyUp, cmd},
		// Step(+2): RightArrow down/up x2 with Command held (no Shift toggling)
		{keyCodeRightArrow, cgEventKeyDown, arrowCmd},
		{keyCodeRightArrow, cgEventKeyUp, arrowCmd},
		{keyCodeRightArrow, cgEventKeyDown, arrowCmd},
		{keyCodeRightArrow, cgEventKeyUp, arrowCmd},
		// Step(-1): LeftArrow down/up with Command held (no Shift toggling)
		{keyCodeLeftArrow, cgEventKeyDown, arrowCmd},
		{keyCodeLeftArrow, cgEventKeyUp, arrowCmd},
		// Commit: Cmd release with flags 0
		{keyCodeLeftCmd, cgEventFlagsChanged, 0},
	}
	if len(got) != len(want) {
		t.Fatalf("posted %d events, want %d: %+v", len(got), len(want), got)
	}
	if !slices.Equal(api.sourceStates, []int32{cgEventSourceStateCombinedSession}) {
		t.Fatalf("sourceStates = %v, want [%d]", api.sourceStates, cgEventSourceStateCombinedSession)
	}
	wantSleeps := []time.Duration{
		// Begin: cmdDown->tabDown, tabDown->tabUp, begin settle
		appSwitchKeyPressDelay,
		appSwitchKeyPressDelay,
		appSwitchBeginSettleDelay,
		// Step(+2): down->up, gap, down->up
		appSwitchStepHoldDelay,
		appSwitchStepGapDelay,
		appSwitchStepHoldDelay,
		// Step(-1): down->up
		appSwitchStepHoldDelay,
		// Commit: post-release residual self-check
		appSwitchReleaseVerifyDelay,
	}
	if gotSleeps := clock.snapshotSleeps(); !slices.Equal(gotSleeps, wantSleeps) {
		t.Fatalf("sleeps = %v, want %v", gotSleeps, wantSleeps)
	}
	if got[len(got)-1].handle <= got[len(got)-2].handle {
		t.Fatalf("expected fresh Cmd release handle > last step handle, got release=%#x prev=%#x",
			got[len(got)-1].handle, got[len(got)-2].handle)
	}
	src := got[0].source
	if src == 0 {
		t.Fatal("expected non-zero shared CGEventSource")
	}
	for i, w := range want {
		ev := got[i]
		if ev.source != src {
			t.Fatalf("event[%d] source=%#x, want shared %#x", i, ev.source, src)
		}
		if ev.tap != cgEventTapHID {
			t.Fatalf("event[%d] tap=%d, want %d", i, ev.tap, cgEventTapHID)
		}
		if ev.marker != domain.InjectedEventMarker {
			t.Fatalf("event[%d] marker=%#x, want %#x", i, ev.marker, domain.InjectedEventMarker)
		}
		if ev.keyCode != w.key || ev.eventType != w.kind || ev.flags != w.flags {
			t.Fatalf("event[%d] = (key=%d, type=%d, flags=%#x), want (%d, %d, %#x)",
				i, ev.keyCode, ev.eventType, ev.flags, w.key, w.kind, w.flags)
		}
	}
}

func TestAppSwitchCancelAndEscapeFailureStillReleasesCmd(t *testing.T) {
	t.Run("normal cancel emits Esc then Cmd release and is idempotent", func(t *testing.T) {
		api := newFakeAppSwitchAPI()
		clock := newFakeClock()
		sw := newAppSwitcher(api, clock)

		if err := sw.Begin(); err != nil {
			t.Fatal(err)
		}
		if err := sw.Cancel(); err != nil {
			t.Fatal(err)
		}
		// Second cancel must be a complete no-op.
		if err := sw.Cancel(); err != nil {
			t.Fatal(err)
		}
		if sw.Active() || api.leakCount() != 0 {
			t.Fatalf("active=%v leaks=%d", sw.Active(), api.leakCount())
		}
		got := api.snapshotPosted()
		// 3 events for Begin + 2 Esc + 1 Cmd release = 6
		if len(got) != 6 {
			t.Fatalf("got %d events, want 6: %+v", len(got), got)
		}
		if got[3].keyCode != keyCodeEscape || got[3].eventType != cgEventKeyDown || got[3].flags != cgFlagMaskLeftCmd ||
			got[4].keyCode != keyCodeEscape || got[4].eventType != cgEventKeyUp || got[4].flags != cgFlagMaskLeftCmd ||
			got[5].keyCode != keyCodeLeftCmd || got[5].eventType != cgEventFlagsChanged || got[5].flags != 0 {
			t.Fatalf("unexpected cancel tail: %+v", got[3:])
		}
	})

	t.Run("Esc creation failure still unconditionally releases Cmd", func(t *testing.T) {
		api := newFakeAppSwitchAPI()
		clock := newFakeClock()
		sw := newAppSwitcher(api, clock)

		if err := sw.Begin(); err != nil {
			t.Fatal(err)
		}
		api.failKeyCode = keyCodeEscape
		if err := sw.Cancel(); err != nil {
			t.Fatal(err)
		}
		if sw.Active() || api.leakCount() != 0 {
			t.Fatalf("active=%v leaks=%d", sw.Active(), api.leakCount())
		}
		got := api.snapshotPosted()
		if len(got) != 4 {
			t.Fatalf("expected 3 Begin + 1 Cmd release, got %d: %+v", len(got), got)
		}
		last := got[len(got)-1]
		if last.keyCode != keyCodeLeftCmd || last.eventType != cgEventFlagsChanged || last.flags != 0 {
			t.Fatalf("Cmd was not released when Esc failed: %+v", last)
		}
	})
}

func TestAppSwitchWatchdogInactivityAndHardLimit(t *testing.T) {
	t.Run("1.5s inactivity watchdog renewed by keepalive then fires on silence", func(t *testing.T) {
		api := newFakeAppSwitchAPI()
		clock := newFakeClock()
		sw := newAppSwitcher(api, clock)
		var reasons []string
		sw.SetAutoCancelHandler(func(reason string) { reasons = append(reasons, reason) })

		if err := sw.Begin(); err != nil {
			t.Fatal(err)
		}
		// Renew every 1s for 3s -> must stay active.
		for range 3 {
			clock.Advance(time.Second)
			if !sw.Active() {
				t.Fatal("expired too early before 1.5s")
			}
			if err := sw.Keepalive(); err != nil {
				t.Fatalf("Keepalive failed: %v", err)
			}
		}
		// Now go silent for 1.5s -> must auto-cancel with Esc + Cmd release.
		clock.Advance(1500 * time.Millisecond)
		if sw.Active() {
			t.Fatal("expected inactivity watchdog to cancel after 1.5s")
		}
		if !slices.Equal(reasons, []string{"timeout"}) {
			t.Fatalf("reasons = %v, want [timeout]", reasons)
		}
		if api.leakCount() != 0 {
			t.Fatalf("leaks = %d", api.leakCount())
		}
		// Further renewals/commits after expiry must fail.
		if err := sw.Keepalive(); !errors.Is(err, errAppSwitchNotActive) {
			t.Fatalf("expected errAppSwitchNotActive after timeout, got %v", err)
		}
		if err := sw.Commit(); !errors.Is(err, errAppSwitchNotActive) {
			t.Fatalf("expected errAppSwitchNotActive on late Commit, got %v", err)
		}
		got := api.snapshotPosted()
		last := got[len(got)-1]
		if last.keyCode != keyCodeLeftCmd || last.flags != 0 {
			t.Fatalf("expected Cmd released on timeout, got %+v", last)
		}
	})

	t.Run("30s hard limit fires even with continuous keepalives", func(t *testing.T) {
		api := newFakeAppSwitchAPI()
		clock := newFakeClock()
		sw := newAppSwitcher(api, clock)
		var reasons []string
		sw.SetAutoCancelHandler(func(reason string) { reasons = append(reasons, reason) })

		if err := sw.Begin(); err != nil {
			t.Fatal(err)
		}
		// Keep sending keepalives every 250ms past 30s.
		for elapsed := 250 * time.Millisecond; elapsed < 30*time.Second; elapsed += 250 * time.Millisecond {
			clock.Advance(250 * time.Millisecond)
			if err := sw.Keepalive(); err != nil {
				t.Fatalf("Keepalive at %s failed: %v", elapsed, err)
			}
		}
		clock.Advance(250 * time.Millisecond)
		if sw.Active() {
			t.Fatal("expected 30s hard limit to force cancel")
		}
		if !slices.Equal(reasons, []string{"hard_timeout"}) {
			t.Fatalf("reasons = %v, want [hard_timeout]", reasons)
		}
		if api.leakCount() != 0 {
			t.Fatalf("leaks = %d", api.leakCount())
		}
	})
}

func TestAppSwitchPermissionsConflictsAndPostKeyShield(t *testing.T) {
	api := newFakeAppSwitchAPI()
	clock := newFakeClock()
	sw := newAppSwitcher(api, clock)

	// Missing AX permission.
	api.trusted = false
	if sw.Available() || !errors.Is(sw.Begin(), domain.ErrPermissionRequired) {
		t.Fatal("expected AX permission error")
	}
	api.trusted = true

	// Missing PostEvent permission.
	api.postAllowed = false
	if sw.Available() || !errors.Is(sw.Begin(), domain.ErrPermissionRequired) {
		t.Fatal("expected PostEvent permission error")
	}
	api.postAllowed = true

	// Physical modifier already held -> conflict rejected.
	api.hwFlags = cgFlagMaskCommand
	if !errors.Is(sw.Begin(), domain.ErrBusy) || len(api.snapshotPosted()) != 0 {
		t.Fatal("expected physical modifier conflict to reject Begin without posting")
	}
	api.hwFlags = 0

	// Preserve non-Command physical modifier (e.g. Option pressed mid-switch) on Commit.
	if err := sw.Begin(); err != nil {
		t.Fatal(err)
	}
	api.hwFlags = cgFlagMaskCommand | cgFlagMaskOption
	if err := sw.Commit(); err != nil {
		t.Fatal(err)
	}
	posted := api.snapshotPosted()
	if last := posted[len(posted)-1]; last.keyCode != keyCodeLeftCmd || last.flags != cgFlagMaskOption {
		t.Fatalf("expected release to preserve physical Option flag, got %+v", last)
	}
	api.hwFlags = 0

	// Mid-step allocation failure in negative step releases Cmd cleanly.
	if err := sw.Begin(); err != nil {
		t.Fatal(err)
	}
	api.failKeyCalls = map[int]bool{api.createCalls + 2: true} // fail LeftArrow keyUp
	if err := sw.Step(-1); err == nil {
		t.Fatal("expected Step(-1) to fail on allocation error")
	}
	if sw.Active() || api.leakCount() != 0 {
		t.Fatalf("active=%v leaks=%d after allocation failure", sw.Active(), api.leakCount())
	}

	// Verify macDesktop.postKey / paste / typeText are shielded while appSwitch is active.
	var keyPosted int
	desk := &macDesktop{
		appSwitch: sw,
		api: &macAPI{
			axTrusted: func() bool { return true },
			createKey: func(uintptr, uint16, bool) uintptr { return 1 },
			setFlags:  func(uintptr, uint64) {},
			setInt:    func(uintptr, uint32, int64) {},
			postEvent: func(uint32, uintptr) { keyPosted++ },
			postToPID: func(int32, uintptr) { keyPosted++ },
			release:   func(uintptr) {},
		},
	}
	api.failKeyCalls = nil
	if err := sw.Begin(); err != nil {
		t.Fatal(err)
	}
	if err := desk.paste(0); !errors.Is(err, domain.ErrBusy) {
		t.Fatalf("expected paste blocked during app switch, got %v", err)
	}
	if err := desk.typeText(0, []uint16{'a'}); !errors.Is(err, domain.ErrBusy) {
		t.Fatalf("expected typeText blocked during app switch, got %v", err)
	}
	if keyPosted != 0 {
		t.Fatalf("expected 0 keys posted while shielded, got %d", keyPosted)
	}
	if err := sw.Cancel(); err != nil {
		t.Fatal(err)
	}
	if err := desk.paste(0); err != nil || keyPosted != 2 {
		t.Fatalf("expected paste to resume after Cancel, err=%v keyPosted=%d", err, keyPosted)
	}
}

func TestAppSwitchCancelReleaseFreshEventAndStickyCmdRecovery(t *testing.T) {
	t.Run("cancel uses fresh release event, leaks nothing, and allows immediate re-Begin", func(t *testing.T) {
		api := newFakeAppSwitchAPI()
		clock := newFakeClock()
		sw := newAppSwitcher(api, clock)

		if err := sw.Begin(); err != nil {
			t.Fatalf("first Begin failed: %v", err)
		}
		if err := sw.Cancel(); err != nil {
			t.Fatalf("Cancel failed: %v", err)
		}
		if api.leakCount() != 0 {
			t.Fatalf("expected 0 leaked CF objects after Cancel, got %d", api.leakCount())
		}

		got := api.snapshotPosted()
		if len(got) != 6 {
			t.Fatalf("posted %d events, want 6: %+v", len(got), got)
		}
		cmdDown := got[0]
		escUp := got[4]
		cmdRelease := got[5]
		if cmdRelease.keyCode != keyCodeLeftCmd || cmdRelease.eventType != cgEventFlagsChanged || cmdRelease.flags != 0 {
			t.Fatalf("unexpected release event: %+v", cmdRelease)
		}
		if cmdRelease.handle <= escUp.handle || cmdRelease.handle <= cmdDown.handle {
			t.Fatalf("expected fresh release handle > escUp (%#x) and cmdDown (%#x), got %#x",
				escUp.handle, cmdDown.handle, cmdRelease.handle)
		}

		wantSleeps := []time.Duration{
			appSwitchKeyPressDelay,
			appSwitchKeyPressDelay,
			appSwitchBeginSettleDelay,
			appSwitchCancelKeyDelay,
			appSwitchCancelKeyDelay,
			appSwitchReleaseVerifyDelay,
		}
		if gotSleeps := clock.snapshotSleeps(); !slices.Equal(gotSleeps, wantSleeps) {
			t.Fatalf("sleeps = %v, want %v", gotSleeps, wantSleeps)
		}

		if err := sw.Begin(); err != nil {
			t.Fatalf("immediate second Begin failed: %v", err)
		}
		if err := sw.Commit(); err != nil {
			t.Fatalf("second Commit failed: %v", err)
		}
		if api.leakCount() != 0 {
			t.Fatalf("expected 0 leaks after second session, got %d", api.leakCount())
		}
	})

	t.Run("residual Command after Cancel triggers fresh retry and unblocks next Begin", func(t *testing.T) {
		api := newFakeAppSwitchAPI()
		clock := newFakeClock()
		sw := newAppSwitcher(api, clock)

		releasePosts := 0
		api.onPost = func(ev recordedCGEvent) {
			if ev.keyCode == keyCodeLeftCmd && ev.eventType == cgEventFlagsChanged {
				if ev.flags&cgFlagMaskCommand != 0 {
					api.setHWFlags(cgFlagMaskCommand)
					return
				}
				releasePosts++
				// Simulate WindowServer dropping/ignoring the first release after Cmd+Esc,
				// then clearing Command on the follow-up fresh retry.
				if releasePosts >= 2 {
					api.setHWFlags(0)
				}
			}
		}

		if err := sw.Begin(); err != nil {
			t.Fatalf("Begin #1 failed: %v", err)
		}
		if err := sw.Cancel(); err != nil {
			t.Fatalf("Cancel #1 failed: %v", err)
		}
		if releasePosts != 2 {
			t.Fatalf("expected 2 release posts (initial + residual retry), got %d", releasePosts)
		}
		if api.leakCount() != 0 {
			t.Fatalf("expected 0 leaks after residual retry, got %d", api.leakCount())
		}

		got := api.snapshotPosted()
		// 3 Begin + 2 Esc + 2 Cmd release = 7
		if len(got) != 7 {
			t.Fatalf("posted %d events, want 7: %+v", len(got), got)
		}
		escUp := got[4]
		firstRelease := got[5]
		retryRelease := got[6]
		if firstRelease.handle <= escUp.handle || retryRelease.handle <= firstRelease.handle {
			t.Fatalf("expected strictly increasing fresh handles: escUp=%#x first=%#x retry=%#x",
				escUp.handle, firstRelease.handle, retryRelease.handle)
		}
		if firstRelease.keyCode != keyCodeLeftCmd || firstRelease.eventType != cgEventFlagsChanged || firstRelease.flags != 0 ||
			retryRelease.keyCode != keyCodeLeftCmd || retryRelease.eventType != cgEventFlagsChanged || retryRelease.flags != 0 {
			t.Fatalf("unexpected release events: first=%+v retry=%+v", firstRelease, retryRelease)
		}

		// Subsequent Begin must succeed immediately because Command was cleared.
		if err := sw.Begin(); err != nil {
			t.Fatalf("Begin #2 after Cancel failed: %v", err)
		}
		if err := sw.Commit(); err != nil {
			t.Fatalf("Commit #2 failed: %v", err)
		}
		if api.leakCount() != 0 {
			t.Fatalf("expected 0 leaks after Begin #2 + Commit #2, got %d", api.leakCount())
		}
	})

	t.Run("fresh release allocation failure falls back to pre-allocated event without leak", func(t *testing.T) {
		api := newFakeAppSwitchAPI()
		clock := newFakeClock()
		sw := newAppSwitcher(api, clock)

		if err := sw.Begin(); err != nil {
			t.Fatalf("Begin failed: %v", err)
		}
		// Calls 1..4 happened in Begin; calls 5..6 are escDown/escUp; call 7 is fresh release.
		api.failKeyCalls = map[int]bool{7: true}
		if err := sw.Cancel(); err != nil {
			t.Fatalf("Cancel failed: %v", err)
		}
		if sw.Active() || api.leakCount() != 0 {
			t.Fatalf("active=%v leaks=%d", sw.Active(), api.leakCount())
		}
		got := api.snapshotPosted()
		if len(got) != 6 {
			t.Fatalf("posted %d events, want 6: %+v", len(got), got)
		}
		cmdDown := got[0]
		fallbackRelease := got[5]
		if fallbackRelease.keyCode != keyCodeLeftCmd || fallbackRelease.eventType != cgEventFlagsChanged || fallbackRelease.flags != 0 {
			t.Fatalf("unexpected fallback release: %+v", fallbackRelease)
		}
		if fallbackRelease.handle >= cmdDown.handle {
			t.Fatalf("expected pre-allocated fallback handle < cmdDown (%#x), got %#x", cmdDown.handle, fallbackRelease.handle)
		}
	})
}

func TestAppSwitchBeginConflictPollTransientVsPhysical(t *testing.T) {
	t.Run("transient synthetic modifier clearing after 10ms allows Begin", func(t *testing.T) {
		api := newFakeAppSwitchAPI()
		clock := newFakeClock()
		sw := newAppSwitcher(api, clock)

		api.setHWFlags(cgFlagMaskCommand)
		pollSleeps := 0
		clock.onSleep = func(d time.Duration) {
			if d == appSwitchConflictPollDelay {
				pollSleeps++
				if pollSleeps == 1 {
					api.setHWFlags(0)
				}
			}
		}

		if err := sw.Begin(); err != nil {
			t.Fatalf("expected Begin to succeed after transient flag cleared, got %v", err)
		}
		if pollSleeps != 1 {
			t.Fatalf("expected 1 conflict poll sleep, got %d", pollSleeps)
		}
		if err := sw.Cancel(); err != nil {
			t.Fatalf("Cancel failed: %v", err)
		}
		if api.leakCount() != 0 {
			t.Fatalf("leaks = %d", api.leakCount())
		}
	})

	t.Run("transient synthetic modifier clearing on 3rd poll (30ms) still allows Begin", func(t *testing.T) {
		api := newFakeAppSwitchAPI()
		clock := newFakeClock()
		sw := newAppSwitcher(api, clock)

		api.setHWFlags(cgFlagMaskCommand)
		pollSleeps := 0
		clock.onSleep = func(d time.Duration) {
			if d == appSwitchConflictPollDelay {
				pollSleeps++
				if pollSleeps == appSwitchConflictPollMax {
					api.setHWFlags(0)
				}
			}
		}

		if err := sw.Begin(); err != nil {
			t.Fatalf("expected Begin to succeed on final poll, got %v", err)
		}
		if pollSleeps != appSwitchConflictPollMax {
			t.Fatalf("expected %d conflict poll sleeps, got %d", appSwitchConflictPollMax, pollSleeps)
		}
		if err := sw.Commit(); err != nil {
			t.Fatalf("Commit failed: %v", err)
		}
		if api.leakCount() != 0 {
			t.Fatalf("leaks = %d", api.leakCount())
		}
	})

	t.Run("real physical modifier still held after 30ms returns errAppSwitchConflict", func(t *testing.T) {
		api := newFakeAppSwitchAPI()
		clock := newFakeClock()
		sw := newAppSwitcher(api, clock)

		api.setHWFlags(cgFlagMaskCommand)
		err := sw.Begin()
		if !errors.Is(err, errAppSwitchConflict) || !errors.Is(err, domain.ErrBusy) {
			t.Fatalf("expected errAppSwitchConflict, got %v", err)
		}
		if sw.Active() {
			t.Fatal("switcher must remain inactive on physical conflict")
		}
		if len(api.snapshotPosted()) != 0 {
			t.Fatalf("expected 0 posted events on conflict, got %d", len(api.snapshotPosted()))
		}
		wantSleeps := []time.Duration{
			appSwitchConflictPollDelay,
			appSwitchConflictPollDelay,
			appSwitchConflictPollDelay,
		}
		if gotSleeps := clock.snapshotSleeps(); !slices.Equal(gotSleeps, wantSleeps) {
			t.Fatalf("sleeps = %v, want %v", gotSleeps, wantSleeps)
		}
	})
}

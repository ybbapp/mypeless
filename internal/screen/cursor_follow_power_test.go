package screen

import (
	"errors"
	"math"
	"testing"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
)

func TestAppFollowDisplay(t *testing.T) {
	displays := []displayInfo{
		{ID: 1, Bounds: rect{X: 0, Y: 0, Width: 1728, Height: 1117}},
		{ID: 2, Bounds: rect{X: 1728, Y: 0, Width: 2560, Height: 1440}},
	}

	// Window on display 2 -> follow and warp cursor to window center.
	windows := []appWindowInfo{
		{PID: 99, Layer: 0, Alpha: 1, Bounds: rect{X: 200, Y: 100, Width: 800, Height: 600}},
		{PID: 42, Layer: 1, Alpha: 1, Bounds: rect{X: 100, Y: 100, Width: 400, Height: 400}},   // ignored layer != 0
		{PID: 42, Layer: 0, Alpha: 0, Bounds: rect{X: 100, Y: 100, Width: 400, Height: 400}},   // ignored invisible
		{PID: 42, Layer: 0, Alpha: 1, Bounds: rect{X: 2000, Y: 200, Width: 1000, Height: 600}}, // frontmost normal window
		{PID: 42, Layer: 0, Alpha: 1, Bounds: rect{X: 300, Y: 200, Width: 400, Height: 400}},   // behind frontmost window
	}
	targetID, cx, cy, follow := shouldFollowAppDisplay(1, displays, 42, windows)
	if !follow || targetID != 2 || cx != 2500 || cy != 500 {
		t.Fatalf("got follow=%v target=%d cursor=(%.1f,%.1f), want follow=true target=2 (2500,500)", follow, targetID, cx, cy)
	}

	// Window already on current display -> no switch.
	if _, _, _, follow := shouldFollowAppDisplay(2, displays, 42, windows); follow {
		t.Fatal("expected no switch when target window is already on current display")
	}

	// Single display -> no switch.
	if _, _, _, follow := shouldFollowAppDisplay(1, displays[:1], 42, windows); follow {
		t.Fatal("expected no switch on single display")
	}

	// No visible window for PID -> no switch.
	if _, _, _, follow := shouldFollowAppDisplay(1, displays, 777, windows); follow {
		t.Fatal("expected no switch when PID has no visible window")
	}

	// Partially off-screen window -> cursor clamped inside intersection with target display.
	partial := []appWindowInfo{
		{PID: 55, Layer: 0, Alpha: 1, Bounds: rect{X: 3800, Y: 100, Width: 1000, Height: 400}},
	}
	targetID, cx, cy, follow = shouldFollowAppDisplay(1, displays, 55, partial)
	if !follow || targetID != 2 || cx != 4044 || cy != 300 {
		t.Fatalf("partial window got follow=%v target=%d cursor=(%.1f,%.1f), want (4044,300)", follow, targetID, cx, cy)
	}
}

func TestWakeRecoveryReconciliation(t *testing.T) {
	main := displayInfo{ID: 1, Bounds: rect{X: 0, Y: 0, Width: 1728, Height: 1117}}
	ext := displayInfo{ID: 2, Bounds: rect{X: 1728, Y: 0, Width: 2560, Height: 1440}}

	t.Run("restore disabled displays when no active session", func(t *testing.T) {
		ws := wakeState{
			disabled: map[uint32]domain.ScreenDisplay{
				2: {ID: 2, Name: "屏1", Enabled: false},
			},
		}
		var restored map[uint32]bool
		err := ws.handleSystemWake(false, wakeRecoveryDeps{
			listOnline:   func() []displayInfo { return []displayInfo{main} },
			applyEnabled: func(changes map[uint32]bool) error { restored = changes; return nil },
		})
		if err != nil {
			t.Fatal(err)
		}
		if !restored[2] || len(ws.disabled) != 0 {
			t.Fatalf("expected display 2 restored and cleared, got restored=%v disabled=%v", restored, ws.disabled)
		}
	})

	t.Run("prune displays macOS already brought back online", func(t *testing.T) {
		ws := wakeState{
			disabled: map[uint32]domain.ScreenDisplay{
				2: {ID: 2, Name: "屏1", Enabled: false},
			},
		}
		called := false
		err := ws.handleSystemWake(false, wakeRecoveryDeps{
			listOnline:   func() []displayInfo { return []displayInfo{main, ext} },
			applyEnabled: func(map[uint32]bool) error { called = true; return nil },
		})
		if err != nil || called || len(ws.disabled) != 0 {
			t.Fatalf("expected prune without transaction, err=%v called=%v disabled=%v", err, called, ws.disabled)
		}
	})

	t.Run("active session keeps disabled display and switches if active unplugged", func(t *testing.T) {
		ws := wakeState{
			current: 3,
			disabled: map[uint32]domain.ScreenDisplay{
				2: {ID: 2, Name: "屏1", Enabled: false},
			},
		}
		var switchedTo uint32
		applyCalled := false
		err := ws.handleSystemWake(true, wakeRecoveryDeps{
			listOnline:    func() []displayInfo { return []displayInfo{main} },
			mainDisplayID: func() uint32 { return 1 },
			applyEnabled:  func(map[uint32]bool) error { applyCalled = true; return nil },
			switchDisplay: func(target uint32) { switchedTo = target },
		})
		if err != nil || applyCalled || switchedTo != 1 || len(ws.disabled) != 1 {
			t.Fatalf("err=%v applyCalled=%v switchedTo=%d disabled=%v", err, applyCalled, switchedTo, ws.disabled)
		}
	})

	t.Run("active session refreshes and requests keyframe when display survives", func(t *testing.T) {
		ws := wakeState{current: 1}
		refreshed := false
		err := ws.handleSystemWake(true, wakeRecoveryDeps{
			listOnline:         func() []displayInfo { return []displayInfo{main, ext} },
			mainDisplayID:      func() uint32 { return 1 },
			refreshAndKeyframe: func() { refreshed = true },
		})
		if err != nil || !refreshed {
			t.Fatalf("expected refresh+keyframe, err=%v refreshed=%v", err, refreshed)
		}
	})

	t.Run("restore failure preserves disabled record", func(t *testing.T) {
		boom := errors.New("display config failed")
		ws := wakeState{
			disabled: map[uint32]domain.ScreenDisplay{
				2: {ID: 2, Name: "屏1", Enabled: false},
			},
		}
		var reported error
		err := ws.handleSystemWake(false, wakeRecoveryDeps{
			listOnline:         func() []displayInfo { return []displayInfo{main} },
			applyEnabled:       func(map[uint32]bool) error { return boom },
			onWakeRestoreError: func(e error) { reported = e },
		})
		if !errors.Is(err, boom) || !errors.Is(reported, boom) || len(ws.disabled) != 1 {
			t.Fatalf("expected preserved state on error, err=%v reported=%v disabled=%v", err, reported, ws.disabled)
		}
	})
}

func TestWakeRateLimiter(t *testing.T) {
	now := time.Unix(100, 0)
	lim := wakeRateLimiter{
		interval: 10 * time.Second,
		now:      func() time.Time { return now },
	}
	if !lim.allow() {
		t.Fatal("first wake assertion should be allowed")
	}
	now = now.Add(3 * time.Second)
	if lim.allow() {
		t.Fatal("wake assertion within interval should be suppressed")
	}
	now = now.Add(8 * time.Second)
	if !lim.allow() {
		t.Fatal("wake assertion after interval should be allowed")
	}
}

func TestCursorNormalizationAndEmitter(t *testing.T) {
	b := rect{X: 100, Y: 200, Width: 1000, Height: 500}
	nx, ny, vis := normalizeCursorPos(600, 450, b)
	if !vis || math.Abs(nx-0.5) > 1e-6 || math.Abs(ny-0.5) > 1e-6 {
		t.Fatalf("got (%.4f, %.4f, %v)", nx, ny, vis)
	}
	nx, ny, vis = normalizeCursorPos(50, 800, b)
	if vis || nx != 0 || ny != 1 {
		t.Fatalf("out of bounds got (%.4f, %.4f, %v)", nx, ny, vis)
	}

	lens := normalizedLens(lensLayout{
		Active: true,
		Source: rect{X: 250, Y: 100, Width: 500, Height: 300},
		Dest:   rect{X: 100, Y: 50, Width: 600, Height: 400},
	}, 2000, 1000, 1000, 500)
	if lens == nil || math.Abs(lens.SrcX-0.125) > 1e-6 || math.Abs(lens.DstW-0.6) > 1e-6 {
		t.Fatalf("unexpected lens: %+v", lens)
	}

	var emitter cursorEmitter
	t0 := time.Unix(200, 0)
	s0 := domain.ScreenCursorState{DisplayID: 1, X: 0.5, Y: 0.5, Visible: true, Shape: "unknown"}
	if !emitter.shouldEmit(s0, t0) {
		t.Fatal("initial state must emit")
	}
	if emitter.last.Shape != domain.ScreenCursorArrow {
		t.Fatalf("unknown shape should normalize to arrow, got %q", emitter.last.Shape)
	}
	// Duplicate position within epsilon suppressed.
	if emitter.shouldEmit(domain.ScreenCursorState{DisplayID: 1, X: 0.5001, Y: 0.5, Visible: true, Shape: domain.ScreenCursorArrow}, t0.Add(20*time.Millisecond)) {
		t.Fatal("micro movement below epsilon should be deduplicated")
	}
	// Significant motion throttled inside minInterval.
	if emitter.shouldEmit(domain.ScreenCursorState{DisplayID: 1, X: 0.6, Y: 0.5, Visible: true, Shape: domain.ScreenCursorArrow}, t0.Add(2*time.Millisecond)) {
		t.Fatal("pure motion inside interval should be throttled")
	}
	// Single transient shape change is debounced inside 25ms.
	if emitter.shouldEmit(domain.ScreenCursorState{DisplayID: 1, X: 0.6, Y: 0.5, Visible: true, Shape: domain.ScreenCursorIBeam}, t0.Add(2*time.Millisecond)) {
		t.Fatal("single transient shape change should be debounced")
	}
	// Visibility change flushes immediately even inside minInterval.
	if !emitter.shouldEmit(domain.ScreenCursorState{DisplayID: 1, X: 0.6, Y: 0.5, Visible: false, Shape: domain.ScreenCursorArrow}, t0.Add(4*time.Millisecond)) {
		t.Fatal("visibility change should flush immediately")
	}
	// Stable shape change across >=2 samples and >=25ms commits and flushes immediately.
	if emitter.shouldEmit(domain.ScreenCursorState{DisplayID: 1, X: 0.6, Y: 0.5, Visible: false, Shape: domain.ScreenCursorIBeam}, t0.Add(10*time.Millisecond)) {
		t.Fatal("first ibeam sample should wait for debounce")
	}
	if !emitter.shouldEmit(domain.ScreenCursorState{DisplayID: 1, X: 0.6, Y: 0.5, Visible: false, Shape: domain.ScreenCursorIBeam}, t0.Add(36*time.Millisecond)) {
		t.Fatal("stable shape change after debounce should flush immediately")
	}
	// Motion after minInterval emits with committed shape.
	if !emitter.shouldEmit(domain.ScreenCursorState{DisplayID: 1, X: 0.7, Y: 0.5, Visible: false, Shape: domain.ScreenCursorIBeam}, t0.Add(50*time.Millisecond)) {
		t.Fatal("motion after interval should emit")
	}
}

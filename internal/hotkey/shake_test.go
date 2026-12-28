package hotkey

import (
	"sync/atomic"
	"testing"
	"time"
)

func TestMouseShakeDetectorAndGating(t *testing.T) {
	t0 := time.Now()
	var d MouseShakeDetector
	// Inactive detector must never fire.
	for i := 0; i < 6; i++ {
		x := 100.0
		if i%2 == 1 {
			x = 220.0
		}
		if d.Move(x, t0.Add(time.Duration(i)*40*time.Millisecond)) {
			t.Fatal("inactive detector should not trigger")
		}
	}

	// Active detector triggers on horizontal reversals with sufficient distance.
	d.SetActive(true)
	triggered := false
	for i := 0; i < 6; i++ {
		x := 100.0
		if i%2 == 1 {
			x = 220.0
		}
		if d.Move(x, t0.Add(time.Duration(i)*40*time.Millisecond)) {
			triggered = true
			break
		}
	}
	if !triggered {
		t.Fatal("expected active shake detector to trigger")
	}

	// Global gating helper test.
	SetMouseShakeActive(false)
	defer SetMouseShakeActive(false)
	var shakeCount atomic.Int32
	var quickCount atomic.Int32
	SetMouseShakeHandler(func() { shakeCount.Add(1) })
	SetQuickCaptureHandler(func() { quickCount.Add(1) })
	defer SetMouseShakeHandler(nil)
	defer SetQuickCaptureHandler(nil)

	if ProcessOptionDoubleClick(2, true) {
		t.Fatal("quick capture must not trigger when inactive")
	}
	if ProcessMouseMove(100, t0) || ProcessMouseMove(220, t0.Add(30*time.Millisecond)) {
		t.Fatal("mouse move must not trigger when inactive")
	}

	SetMouseShakeActive(true)
	if ProcessOptionDoubleClick(2, false) {
		t.Fatal("plain double-click without Option must not trigger quick capture")
	}
	if !ProcessOptionDoubleClick(2, true) {
		t.Fatal("Option+double-click while active should trigger quick capture")
	}
	time.Sleep(20 * time.Millisecond)
	if quickCount.Load() != 1 {
		t.Fatalf("expected quickCount=1, got %d", quickCount.Load())
	}
}

func TestMouseShake2DSlidingWindowAndNoiseRejection(t *testing.T) {
	t0 := time.Unix(1000, 0)

	t.Run("slow movement across window never triggers", func(t *testing.T) {
		var d MouseShakeDetector
		d.SetActive(true)
		// Continuous 60Hz-like moves spanning 1.5s with reversals spaced 250ms apart
		// (each adjacent gap < 420ms, but total span exceeds true 420ms sliding window).
		x := 100.0
		at := t0
		for swing := 0; swing < 6; swing++ {
			dir := 1.0
			if swing%2 == 1 {
				dir = -1.0
			}
			for step := 0; step < 10; step++ {
				x += dir * 12.0
				at = at.Add(25 * time.Millisecond)
				if d.Move2D(x, 100, at) {
					t.Fatalf("slow movement should not trigger (swing=%d step=%d elapsed=%v)", swing, step, at.Sub(t0))
				}
			}
		}
	})

	t.Run("micro jitter 0.5pt to 3pt never triggers", func(t *testing.T) {
		var d MouseShakeDetector
		d.SetActive(true)
		x := 100.0
		at := t0
		for i := 0; i < 40; i++ {
			x += 10
			at = at.Add(10 * time.Millisecond)
			if d.Move2D(x, 200, at) {
				t.Fatal("forward move should not trigger")
			}
			// Tiny back-tremor (< 28pt min stroke).
			x -= 1.5
			at = at.Add(10 * time.Millisecond)
			if d.Move2D(x, 200.5, at) {
				t.Fatal("micro-jitter must not count as reversal")
			}
		}
	})

	t.Run("fast flick over 240pt triggers cleanly", func(t *testing.T) {
		var d MouseShakeDetector
		d.SetActive(true)
		pts := []struct {
			x, y float64
			ms   time.Duration
		}{
			{100, 100, 0},
			{420, 110, 40},  // +320pt (>240pt, previously dropped!)
			{90, 105, 80},   // -330pt (rev 1)
			{410, 115, 120}, // +320pt (rev 2)
			{100, 100, 160}, // -310pt (rev 3)
		}
		triggered := false
		for _, p := range pts {
			if d.Move2D(p.x, p.y, t0.Add(p.ms*time.Millisecond)) {
				triggered = true
				break
			}
		}
		if !triggered {
			t.Fatal("expected fast flick >240pt shake to trigger")
		}
	})

	t.Run("suspend blocks shake and quick capture", func(t *testing.T) {
		SetMouseShakeActive(true)
		defer SetMouseShakeActive(false)
		SetMouseShakeSuspended(true)
		defer SetMouseShakeSuspended(false)
		if !MouseShakeSuspended() {
			t.Fatal("expected MouseShakeSuspended() == true")
		}
		if ProcessOptionDoubleClick(2, true) {
			t.Fatal("quick capture must be blocked while suspended")
		}
		now := time.Now()
		for i := 0; i < 6; i++ {
			x := 100.0
			if i%2 == 1 {
				x = 300.0
			}
			if ProcessMouseMove2D(x, 100, now.Add(time.Duration(i)*30*time.Millisecond)) {
				t.Fatal("shake must be blocked while suspended")
			}
		}
	})

	t.Run("resume applies 500ms cooldown", func(t *testing.T) {
		SetMouseShakeActive(true)
		defer SetMouseShakeActive(false)
		SetMouseShakeSuspended(true)
		SetMouseShakeSuspended(false)
		now := time.Now()
		for i := 0; i < 6; i++ {
			x := 100.0
			if i%2 == 1 {
				x = 300.0
			}
			if ProcessMouseMove2D(x, 100, now.Add(time.Duration(i)*25*time.Millisecond)) {
				t.Fatal("shake immediately after resume should be suppressed by 500ms cooldown")
			}
		}
	})
}

func TestVisualSelectEscInterceptorPriority(t *testing.T) {
	overlayOpen := true
	var closedCount atomic.Int32
	SetVisualSelectEscInterceptor(func() bool {
		if !overlayOpen {
			return false
		}
		overlayOpen = false
		closedCount.Add(1)
		return true
	})
	defer SetVisualSelectEscInterceptor(nil)

	// First Esc closes the selection overlay and is swallowed (does NOT reach matcher).
	if !handleVisualSelectEsc(escape, keyDown) {
		t.Fatal("expected first Esc keyDown to be intercepted and swallowed")
	}
	if closedCount.Load() != 1 {
		t.Fatalf("expected interceptor to run once, got %d", closedCount.Load())
	}
	// Matching keyUp is swallowed cleanly.
	if !handleVisualSelectEsc(escape, keyUp) {
		t.Fatal("expected matching Esc keyUp to be swallowed")
	}

	// Second Esc (overlay now closed) passes through to cancel recording.
	if handleVisualSelectEsc(escape, keyDown) {
		t.Fatal("expected second Esc to pass through once overlay is closed")
	}
	if closedCount.Load() != 1 {
		t.Fatalf("expected interceptor not to fire again, got %d", closedCount.Load())
	}
}

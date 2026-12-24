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

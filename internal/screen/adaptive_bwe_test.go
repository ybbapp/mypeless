package screen

import (
	"testing"
	"time"
)

func TestAdaptiveBWEQuietDesktopIsFrozen(t *testing.T) {
	p := newAdaptive()
	now := time.Now()
	p.applyBWE(now, 20_000_000, 30)
	if p.applyBWE(now.Add(50*time.Millisecond), 100_000, 0) {
		t.Fatal("quiet desktop changed BWE")
	}
}

func TestAdaptiveBWEConvergesDownAndUp(t *testing.T) {
	p := newAdaptive()
	now := time.Now()
	p.applyBWE(now, 20_000_000, 30)
	if !p.applyBWE(now.Add(50*time.Millisecond), 8_000_000, 30) || p.bitrateScale >= 1 {
		t.Fatal("expected congestion reduction")
	}
	if !p.applyBWE(now.Add(100*time.Millisecond), 20_000_000, 30) || p.bitrateScale <= 0.55 {
		t.Fatal("expected recovery")
	}
}

func TestAdaptiveBWEIgnoresInvalidAndStatic(t *testing.T) {
	p := newAdaptive()
	now := time.Now()
	if p.applyBWE(now, 0, 30) || p.applyBWE(now, -500_000, 30) {
		t.Fatal("expected <=0 BWE to be ignored")
	}
	if p.bweBitrate != 0 || p.bweReference != 0 {
		t.Fatalf("invalid BWE mutated state: %+v", p)
	}
	// Static / keepalive cadence (<4 fps) must not anchor bweReference on first frame.
	for _, fps := range []float64{0, 0.5, 3.5} {
		if p.applyBWE(now, 900_000, fps) {
			t.Fatalf("static fps=%.1f unexpectedly applied BWE", fps)
		}
		if p.bweBitrate != 0 || p.bweReference != 0 {
			t.Fatalf("static fps=%.1f anchored BWE reference: %+v", fps, p)
		}
	}
	// Once anchored on active stream, <4 fps must still refuse to cut bitrate.
	p.applyBWE(now, 20_000_000, 30)
	for _, fps := range []float64{0, 0.5, 3.5} {
		if p.applyBWE(now.Add(50*time.Millisecond), 1_000_000, fps) {
			t.Fatalf("static fps=%.1f reduced BWE after anchor", fps)
		}
	}
	if p.bitrateScale != 1.0 {
		t.Fatalf("expected bitrateScale=1.0, got %.2f", p.bitrateScale)
	}
}

func TestAdaptiveBWEManualFloor(t *testing.T) {
	p := newAdaptive()
	p.applyMaxEdge(2560)
	now := time.Now()
	p.applyBWE(now, 20_000_000, 30)
	for i := 1; i <= 10; i++ {
		p.applyBWE(now.Add(time.Duration(i)*50*time.Millisecond), 800_000, 30)
	}
	if p.bitrateScale < 0.70 {
		t.Fatalf("manual preset BWE floor violated: got %.2f", p.bitrateScale)
	}
}

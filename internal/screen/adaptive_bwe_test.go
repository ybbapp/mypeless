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

func TestAdaptiveBWEColdStartLowSampleDoesNotLockReference(t *testing.T) {
	p := newAdaptive()
	now := time.Now()
	tierBase := tiers[p.tier].hevc

	// Cold-start low sample must not pin bweReference to 900 kbps.
	if p.applyBWE(now, 900_000, 30) {
		t.Fatal("first cold-start sample should not immediately change bitrateScale")
	}
	if p.bweReference < tierBase {
		t.Fatalf("expected bweReference >= tier base %d, got %d", tierBase, p.bweReference)
	}
	if p.bitrateScale != 1.0 {
		t.Fatalf("expected bitrateScale=1.0 after first sample, got %.2f", p.bitrateScale)
	}

	// Healthy follow-up sample keeps bitrateScale at 1.0 and advances baseline cleanly.
	if p.applyBWE(now.Add(50*time.Millisecond), 6_000_000, 30) {
		t.Fatalf("healthy sample after cold-start low sample should not dip scale, got %.2f", p.bitrateScale)
	}
	if p.bitrateScale != 1.0 {
		t.Fatalf("expected bitrateScale=1.0 on healthy follow-up, got %.2f", p.bitrateScale)
	}

	// Real congestion below bweReference smoothly narrows bitrateScale.
	if !p.applyBWE(now.Add(100*time.Millisecond), 2_000_000, 30) || p.bitrateScale >= 1.0 || p.bitrateScale < 0.55 {
		t.Fatalf("expected congestion reduction in [0.55, 1.0), got %.2f", p.bitrateScale)
	}
	reduced := p.bitrateScale

	// Clear link smoothly recovers all the way back to 1.0.
	for i := 1; i <= 5; i++ {
		p.applyBWE(now.Add(time.Duration(100+i*50)*time.Millisecond), 10_000_000, 30)
	}
	if p.bitrateScale <= reduced || p.bitrateScale < 0.99 {
		t.Fatalf("expected recovery to 1.0 from %.2f, got %.2f", reduced, p.bitrateScale)
	}
}

func TestAdaptiveBWEPersistentLowStartupReducesBitrate(t *testing.T) {
	p := newAdaptive()
	now := time.Now()
	if p.applyBWE(now, 900_000, 30) {
		t.Fatal("first sample should not change bitrateScale")
	}
	if !p.applyBWE(now.Add(50*time.Millisecond), 900_000, 30) {
		t.Fatal("persistent low BWE should reduce bitrateScale")
	}
	if p.bitrateScale != 0.55 {
		t.Fatalf("expected auto floor 0.55 under persistent low BWE, got %.2f", p.bitrateScale)
	}
}

func TestAdaptiveBWEClampsOutlierEstimate(t *testing.T) {
	p := newAdaptive()
	now := time.Now()
	p.applyBWE(now, 200_000_000, 30)
	if p.bweReference != adaptiveMaxBWE || p.bweBitrate != adaptiveMaxBWE {
		t.Fatalf("expected outlier clamped to %d, got ref=%d bitrate=%d", adaptiveMaxBWE, p.bweReference, p.bweBitrate)
	}
}

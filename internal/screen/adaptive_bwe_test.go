package screen

import (
	"testing"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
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

func TestAdaptiveBWEUpgradeGraceNoFalseBrake(t *testing.T) {
	p := newAdaptive()
	p.applyMaxEdgeWithMode(2560, false) // auto high-DPI phone: tier 3 -> ceiling 4
	p.tier = 2                          // start from T2 (5.5M)
	now := time.Now()
	recordActive := func(at time.Time) {
		for frame := range 40 {
			p.sent.record(at.Add(-time.Duration(frame) * time.Second / 20))
		}
	}

	// Anchor BWE at 7 Mbps during T2 (above 5.5M, below T3's 10M refFloor).
	p.applyBWE(now, 7_000_000, 30)
	if p.bitrateScale != 1.0 {
		t.Fatalf("expected scale=1.0 before upgrade, got %.2f", p.bitrateScale)
	}

	// Clean reports upgrade T2 -> T3 (10M) and open the upgrade grace window.
	recordActive(now)
	p.step(now, domain.ScreenClientStats{FPS: 45, RTTMs: 8})
	atUp := now.Add(2 * time.Second)
	recordActive(atUp)
	if act := p.step(atUp, domain.ScreenClientStats{FPS: 45, RTTMs: 8}); act != adaptiveTierChanged || p.tier != 3 {
		t.Fatalf("expected upgrade T2->T3, got act=%v tier=%d", act, p.tier)
	}

	// Inside the 1.8s upgrade grace window, GCC is still at the pre-upgrade 7-8 Mbps
	// because it hasn't probed the new 10M tier yet. Must NOT false-brake bitrateScale!
	for i, bps := range []int{7_000_000, 7_200_000, 8_000_000, 9_200_000} {
		sampleAt := atUp.Add(time.Duration(i+1) * 300 * time.Millisecond)
		if p.applyBWE(sampleAt, bps, 30) {
			t.Fatalf("step %d (bps=%d): unexpected false brake during upgrade grace, scale=%.2f", i, bps, p.bitrateScale)
		}
		if p.bitrateScale != 1.0 {
			t.Fatalf("step %d: expected bitrateScale=1.0 during upgrade grace, got %.2f", i, p.bitrateScale)
		}
	}

	// Once GCC climbs past T3 refFloor (10M), normal tracking resumes seamlessly.
	if p.applyBWE(atUp.Add(2*time.Second), 14_000_000, 30) || p.bitrateScale != 1.0 {
		t.Fatalf("expected clean scale=1.0 after probe climb, got %.2f", p.bitrateScale)
	}
}

func TestAdaptiveBWEUpgradeGraceStillProtectsRealCongestion(t *testing.T) {
	p := newAdaptive()
	p.applyMaxEdgeWithMode(2560, false)
	p.tier = 2
	now := time.Now()
	p.applyBWE(now, 7_000_000, 30)

	// Upgrade to T3 (opens grace window).
	p.tier = 3
	p.bitrateScale = 1.0
	p.graceUntil = now.Add(adaptiveGraceWindow)

	// Sharp real congestion drop (7M -> 3M, < 75% of 7M) must STILL brake even in grace!
	if !p.applyBWE(now.Add(400*time.Millisecond), 3_000_000, 30) {
		t.Fatal("expected real congestion drop during upgrade grace to reduce bitrateScale")
	}
	if p.bitrateScale >= 0.99 || p.bitrateScale < 0.55 {
		t.Fatalf("expected bounded congestion trim in [0.55, 0.99), got %.2f", p.bitrateScale)
	}
}

func TestAdaptiveAutoTabletUnlocksTier5AndKeepsRetryCooldown(t *testing.T) {
	p := newAdaptive()
	if !p.applyMaxEdgeWithMode(3200, false) {
		t.Fatal("expected auto tablet 3200 to update adaptive caps")
	}
	if p.isManual() {
		t.Fatal("auto tablet 3200 must keep isManual()==false")
	}
	if p.tier != 3 || p.ceiling != 5 {
		t.Fatalf("expected auto tablet init tier=3 ceiling=5, got tier=%d ceiling=%d", p.tier, p.ceiling)
	}
	now := time.Now()
	recordActive := func(at time.Time) {
		for frame := range 40 {
			p.sent.record(at.Add(-time.Duration(frame) * time.Second / 20))
		}
	}
	// Clean LAN climbs T3 -> T4 -> T5.
	for sec := 0; sec <= 10; sec++ {
		at := now.Add(time.Duration(sec) * time.Second)
		recordActive(at)
		p.step(at, domain.ScreenClientStats{FPS: 60, RTTMs: 6})
	}
	if p.tier != 5 {
		t.Fatalf("expected auto tablet to climb to tier 5 on clean LAN, got tier=%d", p.tier)
	}
	// Severe congestion drops T5 -> T4 and enforces 10s retry cooldown.
	dropAt := now.Add(15 * time.Second)
	recordActive(dropAt)
	if act := p.step(dropAt, domain.ScreenClientStats{FPS: 20, Dropped: 5, RTTMs: 130}); act != adaptiveTierChanged || p.tier != 4 {
		t.Fatalf("expected downgrade T5->T4 on severe congestion, got act=%v tier=%d", act, p.tier)
	}
	for sec := 1; sec <= 9; sec++ {
		at := dropAt.Add(time.Duration(sec) * time.Second)
		recordActive(at)
		p.step(at, domain.ScreenClientStats{FPS: 60, RTTMs: 6})
		if p.tier != 4 {
			t.Fatalf("tier bounced back to %d before 10s cooldown at t+%ds", p.tier, sec)
		}
	}
	at10 := dropAt.Add(adaptiveTierRetryCooldown)
	recordActive(at10)
	if act := p.step(at10, domain.ScreenClientStats{FPS: 60, RTTMs: 6}); act != adaptiveTierChanged || p.tier != 5 {
		t.Fatalf("expected upgrade T4->T5 once 10s cooldown expired, got act=%v tier=%d", act, p.tier)
	}
}

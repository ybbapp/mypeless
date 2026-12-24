package screen

import (
	"testing"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
)

func (policy *adaptive) ForceTier(tier int) { policy.tier = tier }

func TestTiers(t *testing.T) {
	policy := newAdaptive()
	if policy.tier != 2 {
		t.Fatal(policy)
	}
	for index, want := range [][4]int{{960, 24, 1500000, 2400000}, {1280, 30, 3000000, 4500000}, {1600, 45, 5500000, 8000000}, {1920, 60, 10000000, 15000000}, {2560, 60, 18000000, 26000000}, {3200, 60, 26000000, 36000000}} {
		policy.ForceTier(index)
		landscape := policy.status(domain.ScreenCodecHEVC, 3200, 2000)
		portrait := policy.status(domain.ScreenCodecH264, 2000, 3200)
		if landscape.Width != want[0] || landscape.Height != want[0]*5/8 || portrait.Height != landscape.Width || portrait.Width != landscape.Height || landscape.FPS != want[1] || bitrate(landscape) != want[2] || bitrate(portrait) != want[3] {
			t.Fatal(landscape, portrait)
		}
		small := policy.status(domain.ScreenCodecHEVC, 601, 479)
		if small.Width != 600 || small.Height != 478 {
			t.Fatal(small)
		}
	}
	// Large Retina screen request (e.g. iPad) starts straight at Tier 3 (1920@60)
	// and upgrades to Tier 4 (2560@60 @ 18 Mbps HEVC) on clean LAN.
	ipad := newAdaptive()
	if !ipad.applyMaxEdge(2560) || ipad.tier != 3 || ipad.ceiling != 4 {
		t.Fatalf("unexpected iPad adaptive init: %+v", ipad)
	}
	baseNow := time.Now()
	for sec := 0; sec <= 4; sec++ {
		ipad.update(baseNow.Add(time.Duration(sec)*time.Second), domain.ScreenClientStats{FPS: 5, RTTMs: 6})
	}
	if ipad.tier != 4 {
		t.Fatalf("expected iPad upgrade to tier 4 (2560@60), got %d", ipad.tier)
	}
	st := ipad.status(domain.ScreenCodecHEVC, 3024, 1964)
	if st.Width != 2560 || st.FPS != 60 || bitrate(st) != 18000000 {
		t.Fatalf("unexpected iPad Retina tier 4 status: %+v bitrate=%d", st, bitrate(st))
	}
	// Ultra / Native preset (3200px) unlocks Tier 5 immediately.
	ultra := newAdaptive()
	if !ultra.applyMaxEdge(3200) || ultra.tier != 5 || ultra.ceiling != 5 {
		t.Fatalf("unexpected ultra adaptive init: %+v", ultra)
	}
	ust := ultra.status(domain.ScreenCodecHEVC, 3024, 1964)
	if ust.Width != 3024 || ust.Height != 1964 || ust.FPS != 60 || bitrate(ust) != 26000000 {
		t.Fatalf("unexpected ultra native status: %+v bitrate=%d", ust, bitrate(ust))
	}
	now := time.Now()
	if !skipFrame(now, now.Add(time.Millisecond), 60, false) || !skipFrame(now, now.Add(time.Second), 60, true) || skipFrame(now, now.Add(time.Second/60), 60, false) {
		t.Fatal("frame pacing")
	}
}

func TestAdaptive(t *testing.T) {
	policy := newAdaptive()
	now := time.Now()
	update := func(second int, stats domain.ScreenClientStats, want bool) {
		t.Helper()
		if policy.update(now.Add(time.Duration(second)*time.Second), stats) != want {
			t.Fatal(second, policy)
		}
	}
	good := domain.ScreenClientStats{FPS: 45, RTTMs: 12}
	// Single stray drop must NOT falsely downgrade; >=3 drops lowers tier.
	update(0, domain.ScreenClientStats{FPS: 45, Dropped: 1, RTTMs: 12}, false)
	update(1, domain.ScreenClientStats{FPS: 45, Dropped: 3, RTTMs: 12}, true)
	// Cooldown prevents immediate second downgrade.
	update(2, domain.ScreenClientStats{FPS: 30, RTTMs: 95}, false)
	// Severe decode lag under active stream lowers tier once cooldown passes.
	for frame := range 40 {
		policy.sent.record(now.Add(4*time.Second - time.Duration(frame)*time.Second/20))
	}
	update(4, domain.ScreenClientStats{FPS: 8}, true)
	if policy.tier != 0 {
		t.Fatalf("expected tier 0, got %d", policy.tier)
	}
	// Quiet desktop on clean LAN upgrades back up cleanly every 4s.
	for second := 8; second <= 24; second++ {
		policy.update(now.Add(time.Duration(second)*time.Second), domain.ScreenClientStats{FPS: 2, RTTMs: 8})
	}
	if policy.tier != 3 {
		t.Fatalf("expected quiet-desktop LAN recovery to tier 3, got %d", policy.tier)
	}
	update(25, good, false)
	for index := range 3 {
		if policy.loss(now.Add(29*time.Second)) != (index == 2) {
			t.Fatal(policy)
		}
	}
	if policy.tier != 2 || policy.loss(now.Add(31*time.Second)) {
		t.Fatal(policy)
	}
}

func TestStaticScreenAndPacing(t *testing.T) {
	now := time.Now()
	policy := newAdaptive()
	for frame := range 30 {
		if policy.update(now, domain.ScreenClientStats{}) {
			t.Fatal("low source FPS caused downgrade", frame)
		}
		policy.sent.record(now)
	}
	for _, fps := range []float64{-1, 8.0, 15} {
		if policy.update(now, domain.ScreenClientStats{FPS: fps}) {
			t.Fatal(fps)
		}
	}
	if !policy.update(now, domain.ScreenClientStats{FPS: 6.0}) || policy.sent.fps(now.Add(2*time.Second)) != 0 {
		t.Fatal("bad congestion threshold or window")
	}
	if policy.update(now.Add(5*time.Second), domain.ScreenClientStats{}) || !policy.update(now.Add(6*time.Second), domain.ScreenClientStats{FPS: -1, RTTMs: 91}) {
		t.Fatal("static screen RTT")
	}
	if skipFrame(now, now.Add(38*time.Millisecond), 24, false) || !skipFrame(now, now.Add(30*time.Millisecond), 24, false) {
		t.Fatal("SCK jitter tolerance")
	}
}

func TestH264Limits(t *testing.T) {
	for _, test := range []struct{ level, tier, blocks int }{{30, 0, 1620}, {31, 1, 3600}, {32, 2, 5120}, {40, 3, 8192}, {42, 3, 12000}} {
		policy := newAdaptive()
		policy.limitH264(test.level)
		now := time.Now()
		for second := range 12 {
			policy.update(now.Add(time.Duration(second)*time.Second), domain.ScreenClientStats{FPS: 60, RTTMs: 5})
		}
		status := policy.status(domain.ScreenCodecH264, 2560, 1600)
		if status.Tier != test.tier || ((status.Width+15)/16)*((status.Height+15)/16) > test.blocks {
			t.Fatal(test, status)
		}
		wide := policy.status(domain.ScreenCodecH264, 1920, 1080)
		if test.level == 31 && wide.Width != 1280 || test.level == 42 && wide.Width != 1920 {
			t.Fatal(wide)
		}
	}
}

func TestContinuousBitrateAdjustment(t *testing.T) {
	policy := newAdaptive()
	policy.setDisplayHz(120)
	policy.applyMaxEdge(3200)
	st := policy.status(domain.ScreenCodecHEVC, 3024, 1964)
	if st.FPS != 60 || policy.targetBitrate(st) != bitrate(st) {
		t.Fatalf("expected steady 60fps Ultra status, got status=%+v bps=%d", st, policy.targetBitrate(st))
	}

	now := time.Now()
	// Mild single drop trims bitrate in-place WITHOUT changing resolution tier.
	if act := policy.step(now, domain.ScreenClientStats{FPS: 60, Dropped: 1, RTTMs: 12}); act != adaptiveBitrateOnly {
		t.Fatalf("expected in-place bitrate trim, got %v", act)
	}
	if policy.tier != 5 || policy.bitrateScale >= 1.0 {
		t.Fatalf("expected tier preserved at 5 with reduced scale, got tier=%d scale=%.2f", policy.tier, policy.bitrateScale)
	}
	// Clean reports recover bitrateScale smoothly back to 1.0.
	for i := 1; i <= 3; i++ {
		policy.step(now.Add(time.Duration(i)*time.Second), domain.ScreenClientStats{FPS: 60, Dropped: 0, RTTMs: 8})
	}
	if policy.bitrateScale < 0.99 {
		t.Fatalf("expected bitrateScale recovered to 1.0, got %.2f", policy.bitrateScale)
	}
}

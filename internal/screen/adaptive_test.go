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
	recordActive := func(at time.Time) {
		for frame := range 40 {
			policy.sent.record(at.Add(-time.Duration(frame) * time.Second / 20))
		}
	}
	update := func(second int, stats domain.ScreenClientStats, want bool) {
		t.Helper()
		at := now.Add(time.Duration(second) * time.Second)
		if policy.update(at, stats) != want {
			t.Fatal(second, policy)
		}
	}
	good := domain.ScreenClientStats{FPS: 45, RTTMs: 12}
	recordActive(now)
	// Single stray drop must NOT falsely downgrade; >=3 drops lowers tier.
	update(0, domain.ScreenClientStats{FPS: 45, Dropped: 1, RTTMs: 12}, false)
	recordActive(now.Add(1 * time.Second))
	update(1, domain.ScreenClientStats{FPS: 45, Dropped: 3, RTTMs: 12}, true)
	// Cooldown prevents immediate second downgrade.
	recordActive(now.Add(2 * time.Second))
	update(2, domain.ScreenClientStats{FPS: 30, RTTMs: 95}, false)
	// Severe decode lag under active stream lowers tier once cooldown passes.
	recordActive(now.Add(4 * time.Second))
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
	// Static / idle cadence (<4 fps) must ignore transient RTT spikes and stray drops.
	staticAt := now.Add(6 * time.Second)
	policy.sent.record(staticAt.Add(-500 * time.Millisecond)) // 0.5 fps keepalive
	if act := policy.step(staticAt, domain.ScreenClientStats{FPS: 0.5, RTTMs: 120, Dropped: 1}); act != adaptiveNone {
		t.Fatalf("static keepalive must ignore RTT/drop spike, got %v tier=%d scale=%.2f", act, policy.tier, policy.bitrateScale)
	}
	if act := policy.step(staticAt.Add(time.Second), domain.ScreenClientStats{FPS: -1, RTTMs: 91, Dropped: 3}); act != adaptiveNone {
		t.Fatalf("static screen RTT/drop spike must not downgrade, got %v tier=%d scale=%.2f", act, policy.tier, policy.bitrateScale)
	}
	if skipFrame(now, now.Add(38*time.Millisecond), 24, false) || !skipFrame(now, now.Add(30*time.Millisecond), 24, false) {
		t.Fatal("SCK jitter tolerance")
	}
}

func TestAdaptiveGraceWindow(t *testing.T) {
	policy := newAdaptive()
	policy.tier = 3
	now := time.Now()
	policy.resetGrace(now)
	recordActive := func(at time.Time) {
		for frame := range 40 {
			policy.sent.record(at.Add(-time.Duration(frame) * time.Second / 20))
		}
	}
	// Mild/moderate drops and jitter inside the 1.8s grace window hold steady.
	at0 := now
	recordActive(at0)
	if act := policy.step(at0, domain.ScreenClientStats{FPS: 20, Dropped: 2, RTTMs: 90}); act != adaptiveNone {
		t.Fatalf("grace window mild jitter must hold steady, got %v", act)
	}
	for range 5 {
		if policy.loss(at0) {
			t.Fatal("grace window must ignore PLI tier downgrade")
		}
	}
	if policy.tier != 3 || policy.bitrateScale != 1.0 {
		t.Fatalf("expected tier=3 scale=1.0 during mild grace jitter, got tier=%d scale=%.2f", policy.tier, policy.bitrateScale)
	}
	// Extreme congestion inside grace trims bitrate smoothly in-place without changing tier.
	at1 := now.Add(time.Second)
	recordActive(at1)
	if act := policy.step(at1, domain.ScreenClientStats{FPS: 5, Dropped: 5, RTTMs: 180}); act != adaptiveBitrateOnly {
		t.Fatalf("grace window extreme congestion should trim bitrate only, got %v", act)
	}
	if policy.tier != 3 || policy.bitrateScale >= 1.0 || policy.bitrateScale < 0.75 {
		t.Fatalf("expected tier preserved at 3 with bounded bitrate trim, got tier=%d scale=%.2f", policy.tier, policy.bitrateScale)
	}
	// Static cadence (<4 fps) during grace ignores even extreme RTT/drop.
	staticP := newAdaptive()
	staticP.tier = 3
	staticP.resetGrace(now)
	staticP.sent.record(now.Add(-500 * time.Millisecond))
	if act := staticP.step(now.Add(500*time.Millisecond), domain.ScreenClientStats{FPS: 0.5, Dropped: 8, RTTMs: 250}); act != adaptiveNone {
		t.Fatalf("static cadence during grace must hold steady, got %v", act)
	}
	// After 1.8s grace expires, severe congestion downgrades tier immediately.
	after := now.Add(1900 * time.Millisecond)
	recordActive(after)
	if act := policy.step(after, domain.ScreenClientStats{FPS: 5, Dropped: 5, RTTMs: 150}); act != adaptiveTierChanged || policy.tier != 2 {
		t.Fatalf("expected downgrade after 1.8s grace window, got act=%v tier=%d", act, policy.tier)
	}
}

func TestAdaptiveAutoVsManualMaxEdge(t *testing.T) {
	// Auto mode with screen-derived 2560px cap keeps isManual()==false so
	// congestion responds promptly and can lower bitrate down to 0.55.
	auto := newAdaptive()
	if !auto.applyMaxEdgeWithMode(2560, false) {
		t.Fatal("expected auto applyMaxEdgeWithMode(2560, false) to raise tier/ceiling")
	}
	if auto.isManual() {
		t.Fatal("auto mode must not set isManual()==true")
	}
	if auto.tier != 3 || auto.ceiling != 4 {
		t.Fatalf("expected auto iPad init tier=3 ceiling=4, got tier=%d ceiling=%d", auto.tier, auto.ceiling)
	}
	now := time.Now()
	for frame := range 40 {
		auto.sent.record(now.Add(-time.Duration(frame) * time.Second / 20))
	}
	if act := auto.step(now, domain.ScreenClientStats{FPS: 45, Dropped: 1, RTTMs: 70}); act != adaptiveBitrateOnly {
		t.Fatalf("expected auto mode to trim bitrate on mild drop/RTT, got %v", act)
	}

	// Explicit manual preset preserves isManual()==true anti-downgrade resilience.
	manual := newAdaptive()
	if !manual.applyMaxEdgeWithMode(2560, true) || !manual.isManual() {
		t.Fatalf("expected manual mode to set isManual()==true, got %+v", manual)
	}
}

func TestAdaptiveStaticKeepaliveProtection(t *testing.T) {
	policy := newAdaptive()
	policy.tier = 4
	policy.ceiling = 4
	base := time.Now()
	// 0.5 fps keepalive (1 frame every 2s) and low-motion 3 fps (<4 fps).
	for _, gap := range []time.Duration{2 * time.Second, 350 * time.Millisecond} {
		p := newAdaptive()
		p.tier = 4
		p.ceiling = 4
		at := base
		if gap == 2*time.Second {
			p.sent.record(at.Add(-200 * time.Millisecond))
		} else {
			for i := range 6 {
				p.sent.record(at.Add(-time.Duration(i) * gap))
			}
		}
		if fps := p.sent.fps(at); fps >= adaptiveStaticFPS {
			t.Fatalf("expected sentFPS < 4, got %.2f", fps)
		}
		for i, stats := range []domain.ScreenClientStats{
			{FPS: 0.5, RTTMs: 150},
			{FPS: 0.5, RTTMs: 95, Dropped: 1},
			{FPS: 1, RTTMs: 70, Dropped: 2},
			{FPS: 0.5, RTTMs: 200, Dropped: 3},
		} {
			if act := p.step(at.Add(time.Duration(i)*time.Second), stats); act != adaptiveNone {
				t.Fatalf("gap=%v stats=%+v triggered %v", gap, stats, act)
			}
		}
		if p.tier != 4 || p.bitrateScale != 1.0 {
			t.Fatalf("gap=%v expected tier=4 scale=1.0, got tier=%d scale=%.2f", gap, p.tier, p.bitrateScale)
		}
	}
}

func TestAdaptiveManualPresetResilience(t *testing.T) {
	policy := newAdaptive()
	policy.applyMaxEdge(2560)
	policy.tier = 4
	now := time.Now()
	recordActive := func(at time.Time) {
		for frame := range 40 {
			policy.sent.record(at.Add(-time.Duration(frame) * time.Second / 20))
		}
	}
	// Single stray drop and moderate RTT jitter do not touch manual preset.
	recordActive(now)
	if act := policy.step(now, domain.ScreenClientStats{FPS: 45, Dropped: 1, RTTMs: 75}); act != adaptiveNone {
		t.Fatalf("manual preset should ignore mild jitter, got %v", act)
	}
	// First severe congestion trims bitrate in-place without dropping tier.
	at1 := now.Add(time.Second)
	recordActive(at1)
	if act := policy.step(at1, domain.ScreenClientStats{FPS: 45, Dropped: 4, RTTMs: 120}); act != adaptiveBitrateOnly || policy.tier != 4 {
		t.Fatalf("first severe report in manual mode should trim bitrate only, got act=%v tier=%d", act, policy.tier)
	}
	// Second consecutive severe report falls back one tier as safety net.
	at2 := now.Add(2 * time.Second)
	recordActive(at2)
	if act := policy.step(at2, domain.ScreenClientStats{FPS: 45, Dropped: 4, RTTMs: 120}); act != adaptiveTierChanged || policy.tier != 3 {
		t.Fatalf("sustained severe congestion in manual mode should drop tier, got act=%v tier=%d", act, policy.tier)
	}
	// Clean reports rapidly recover bitrate and climb back to tier 4.
	at3 := now.Add(3 * time.Second)
	recordActive(at3)
	if act := policy.step(at3, domain.ScreenClientStats{FPS: 45, RTTMs: 8}); act != adaptiveBitrateOnly || policy.bitrateScale < 0.99 {
		t.Fatalf("expected rapid bitrate recovery, got act=%v scale=%.2f", act, policy.bitrateScale)
	}
	at4 := now.Add(4 * time.Second)
	recordActive(at4)
	policy.step(at4, domain.ScreenClientStats{FPS: 45, RTTMs: 8})
	at5 := now.Add(5 * time.Second)
	recordActive(at5)
	if act := policy.step(at5, domain.ScreenClientStats{FPS: 45, RTTMs: 8}); act != adaptiveTierChanged || policy.tier != 4 {
		t.Fatalf("expected manual preset recovery to tier 4, got act=%v tier=%d", act, policy.tier)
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
	recordActive := func(p *adaptive, at time.Time) {
		for frame := range 40 {
			p.sent.record(at.Add(-time.Duration(frame) * time.Second / 20))
		}
	}
	// Manual preset ignores a single stray drop; Dropped>=2 trims bitrate in-place WITHOUT changing tier.
	recordActive(&policy, now)
	if act := policy.step(now, domain.ScreenClientStats{FPS: 60, Dropped: 1, RTTMs: 12}); act != adaptiveNone {
		t.Fatalf("manual preset should ignore single stray drop, got %v", act)
	}
	if act := policy.step(now, domain.ScreenClientStats{FPS: 60, Dropped: 2, RTTMs: 12}); act != adaptiveBitrateOnly {
		t.Fatalf("expected in-place bitrate trim, got %v", act)
	}
	if policy.tier != 5 || policy.bitrateScale >= 1.0 {
		t.Fatalf("expected tier preserved at 5 with reduced scale, got tier=%d scale=%.2f", policy.tier, policy.bitrateScale)
	}
	// Clean reports recover bitrateScale smoothly back to 1.0.
	for i := 1; i <= 3; i++ {
		at := now.Add(time.Duration(i) * time.Second)
		recordActive(&policy, at)
		policy.step(at, domain.ScreenClientStats{FPS: 60, Dropped: 0, RTTMs: 8})
	}
	if policy.bitrateScale < 0.99 {
		t.Fatalf("expected bitrateScale recovered to 1.0, got %.2f", policy.bitrateScale)
	}

	// Auto mode trims bitrate in-place on a single drop under active stream.
	auto := newAdaptive()
	auto.tier = 3
	recordActive(&auto, now)
	if act := auto.step(now, domain.ScreenClientStats{FPS: 60, Dropped: 1, RTTMs: 12}); act != adaptiveBitrateOnly || auto.tier != 3 || auto.bitrateScale >= 1.0 {
		t.Fatalf("expected auto in-place bitrate trim, got act=%v tier=%d scale=%.2f", act, auto.tier, auto.bitrateScale)
	}
}

func TestAdaptiveTierRetryCooldown(t *testing.T) {
	policy := newAdaptive()
	policy.tier = 3
	now := time.Now()
	recordActive := func(at time.Time) {
		for frame := range 40 {
			policy.sent.record(at.Add(-time.Duration(frame) * time.Second / 20))
		}
	}
	// Drop 3 -> 2 under severe congestion at t=0.
	recordActive(now)
	if act := policy.step(now, domain.ScreenClientStats{FPS: 45, Dropped: 4, RTTMs: 120}); act != adaptiveTierChanged || policy.tier != 2 {
		t.Fatalf("expected downgrade 3->2, got act=%v tier=%d", act, policy.tier)
	}
	// Clean reports at t=1..9 recover bitrateScale to 1.0 but must not bounce back to tier 3 early.
	for sec := 1; sec <= 9; sec++ {
		at := now.Add(time.Duration(sec) * time.Second)
		recordActive(at)
		policy.step(at, domain.ScreenClientStats{FPS: 45, Dropped: 0, RTTMs: 8})
		if policy.tier != 2 {
			t.Fatalf("tier bounced back to %d too early at t=%ds (cooldown=%s)", policy.tier, sec, adaptiveTierRetryCooldown)
		}
	}
	if policy.bitrateScale < 0.99 {
		t.Fatalf("expected bitrateScale recovered to 1.0 during cooldown, got %.2f", policy.bitrateScale)
	}
	// Once cooldown expires at t=10, clean LAN upgrades cleanly back to tier 3.
	at10 := now.Add(adaptiveTierRetryCooldown)
	recordActive(at10)
	if act := policy.step(at10, domain.ScreenClientStats{FPS: 45, Dropped: 0, RTTMs: 8}); act != adaptiveTierChanged || policy.tier != 3 {
		t.Fatalf("expected upgrade 2->3 after cooldown, got act=%v tier=%d", act, policy.tier)
	}
}

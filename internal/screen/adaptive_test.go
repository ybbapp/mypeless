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
	for index, want := range [][4]int{{720, 12, 600000, 1000000}, {960, 18, 1000000, 1600000}, {1280, 24, 1800000, 2800000}, {1600, 30, 3000000, 4500000}} {
		policy.ForceTier(index)
		landscape := policy.status(domain.ScreenCodecHEVC, 2560, 1600)
		portrait := policy.status(domain.ScreenCodecH264, 1600, 2560)
		if landscape.Width != want[0] || landscape.Height != want[0]*5/8 || portrait.Height != landscape.Width || portrait.Width != landscape.Height || landscape.FPS != want[1] || bitrate(landscape) != want[2] || bitrate(portrait) != want[3] {
			t.Fatal(landscape, portrait)
		}
		small := policy.status(domain.ScreenCodecHEVC, 601, 479)
		if small.Width != 600 || small.Height != 478 {
			t.Fatal(small)
		}
	}
	now := time.Now()
	if !skipFrame(now, now.Add(time.Millisecond), 24, false) || !skipFrame(now, now.Add(time.Second), 24, true) || skipFrame(now, now.Add(time.Second/24), 24, false) {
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
	good := domain.ScreenClientStats{FPS: 24, RTTMs: 20}
	update(0, domain.ScreenClientStats{FPS: 24, Dropped: 1}, true)
	update(1, domain.ScreenClientStats{FPS: 24, RTTMs: 81}, false)
	for frame := range 36 {
		policy.sent.record(now.Add(3*time.Second - time.Duration(frame)*time.Second/18))
	}
	update(3, domain.ScreenClientStats{FPS: 11}, true)
	update(6, domain.ScreenClientStats{FPS: 0}, false)
	update(7, good, false)
	update(8, domain.ScreenClientStats{FPS: 12, RTTMs: 35}, false)
	update(9, good, false)
	for second := 13; second <= 39; second++ {
		update(second, good, second == 21 || second == 30 || second == 39)
	}
	if policy.tier != 3 {
		t.Fatal(policy)
	}
	update(40, domain.ScreenClientStats{FPS: 30}, false)
	for index := range 3 {
		if policy.loss(now.Add(44*time.Second)) != (index == 2) {
			t.Fatal(policy)
		}
	}
	if policy.tier != 2 || policy.loss(now.Add(46*time.Second)) {
		t.Fatal(policy)
	}
}

func TestStaticScreenAndPacing(t *testing.T) {
	now := time.Now()
	policy := newAdaptive()
	for frame := range 8 {
		if policy.update(now, domain.ScreenClientStats{}) {
			t.Fatal("low source FPS caused downgrade", frame)
		}
		policy.sent.record(now)
	}
	for _, fps := range []float64{-1, 2.6, 4} {
		if policy.update(now, domain.ScreenClientStats{FPS: fps}) {
			t.Fatal(fps)
		}
	}
	if !policy.update(now, domain.ScreenClientStats{FPS: 2.5}) || policy.sent.fps(now.Add(2*time.Second)) != 0 {
		t.Fatal("bad congestion threshold or window")
	}
	if policy.update(now.Add(5*time.Second), domain.ScreenClientStats{}) || !policy.update(now.Add(6*time.Second), domain.ScreenClientStats{FPS: -1, RTTMs: 81}) {
		t.Fatal("static screen RTT")
	}
	if skipFrame(now, now.Add(38*time.Millisecond), 24, false) || !skipFrame(now, now.Add(30*time.Millisecond), 24, false) {
		t.Fatal("SCK jitter tolerance")
	}
}

func TestH264Limits(t *testing.T) {
	for _, test := range []struct{ level, tier, blocks int }{{30, 1, 1620}, {31, 2, 3600}, {32, 2, 5120}, {40, 3, 8192}} {
		policy := newAdaptive()
		policy.limitH264(test.level)
		now := time.Now()
		for second := range 20 {
			policy.update(now.Add(time.Duration(second)*time.Second), domain.ScreenClientStats{FPS: 30})
		}
		status := policy.status(domain.ScreenCodecH264, 2560, 1600)
		if status.Tier != test.tier || ((status.Width+15)/16)*((status.Height+15)/16) > test.blocks {
			t.Fatal(test, status)
		}
		wide := policy.status(domain.ScreenCodecH264, 1920, 1080)
		if test.level == 31 && wide.Width != 1280 || test.level == 40 && wide.Width != 1600 {
			t.Fatal(wide)
		}
	}
}

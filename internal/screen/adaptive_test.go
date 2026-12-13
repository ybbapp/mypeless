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

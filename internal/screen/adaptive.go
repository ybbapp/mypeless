package screen

import (
	"sync"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
)

var tiers = [...]struct{ edge, fps, hevc, h264 int }{
	{720, 12, 600000, 1000000},
	{960, 18, 1000000, 1600000},
	{1280, 24, 1800000, 2800000},
	{1600, 30, 3000000, 4500000},
}

type adaptive struct {
	tier, ceiling, blocks              int
	sent                               *frameWindow
	changed, stable, lastReport, burst time.Time
	losses                             int
}

type frameWindow struct {
	mu    sync.Mutex
	times [96]time.Time
	next  int
}

func (window *frameWindow) record(now time.Time) {
	window.mu.Lock()
	defer window.mu.Unlock()
	window.times[window.next] = now
	window.next = (window.next + 1) % len(window.times)
}

func (window *frameWindow) fps(now time.Time) float64 {
	window.mu.Lock()
	defer window.mu.Unlock()
	count := 0
	for _, stamp := range window.times {
		if !stamp.IsZero() && now.Sub(stamp) < 2*time.Second {
			count++
		}
	}
	return float64(count) / 2
}

func newAdaptive() adaptive { return adaptive{tier: 2, ceiling: len(tiers) - 1, sent: &frameWindow{}} }

func (policy *adaptive) limitH264(level int) {
	switch {
	case level >= 40:
		return
	case level >= 32:
		policy.ceiling, policy.blocks = 2, 5120
	case level == 31:
		policy.ceiling, policy.blocks = 2, 3600
	case level == 30:
		policy.ceiling, policy.blocks = 1, 1620
	case level >= 22:
		policy.ceiling, policy.blocks = 0, 1620
	case level == 21:
		policy.ceiling, policy.blocks = 0, 792
	case level >= 12:
		policy.ceiling, policy.blocks = 0, 396
	case level == 11:
		policy.ceiling, policy.blocks = 0, 3000/tiers[0].fps
	default:
		policy.ceiling, policy.blocks = 0, 99
	}
	policy.tier = min(policy.tier, policy.ceiling)
}

func (policy *adaptive) status(codec domain.ScreenCodec, width, height int) domain.ScreenStreamStatus {
	tier := tiers[policy.tier]
	longest := max(width, height, 1)
	edge := min(tier.edge, longest)
	scale := func(size int) int { return max(2, (size*edge/longest)&^1) }
	for policy.blocks > 0 && ((scale(width)+15)/16)*((scale(height)+15)/16) > policy.blocks {
		edge -= 2
	}
	return domain.ScreenStreamStatus{Active: true, Codec: codec, Width: scale(width), Height: scale(height), FPS: tier.fps, Tier: policy.tier}
}

func bitrate(status domain.ScreenStreamStatus) int {
	tier := tiers[status.Tier]
	if status.Codec == domain.ScreenCodecHEVC {
		return tier.hevc
	}
	return tier.h264
}

func (policy *adaptive) lower(now time.Time) bool {
	policy.stable = time.Time{}
	if policy.tier == 0 || now.Sub(policy.changed) < 3*time.Second {
		return false
	}
	policy.tier--
	policy.changed = now
	return true
}

func (policy *adaptive) loss(now time.Time) bool {
	policy.stable = time.Time{}
	if now.Sub(policy.burst) > time.Second {
		policy.burst, policy.losses = now, 0
	}
	policy.losses++
	return policy.losses >= 3 && policy.lower(now)
}

func (policy *adaptive) update(now time.Time, stats domain.ScreenClientStats) bool {
	target := float64(tiers[policy.tier].fps)
	if now.Sub(policy.lastReport) > 3*time.Second {
		policy.stable = time.Time{}
	}
	policy.lastReport = now
	sentFPS := policy.sent.fps(now)
	if stats.Dropped > 0 || stats.RTTMs > 80 || (sentFPS >= 4 && stats.FPS >= 0 && stats.FPS < sentFPS*.65) {
		return policy.lower(now)
	}
	if stats.RTTMs >= 35 || stats.FPS < target*.85 || policy.tier >= policy.ceiling {
		policy.stable = time.Time{}
		return false
	}
	if policy.stable.IsZero() {
		policy.stable = now
	}
	if now.Sub(policy.stable) < 8*time.Second {
		return false
	}
	policy.tier++
	policy.changed, policy.stable = now, time.Time{}
	return true
}

func skipFrame(last, now time.Time, fps int, busy bool) bool {
	return busy || now.Sub(last) < 800*time.Millisecond/time.Duration(fps)
}

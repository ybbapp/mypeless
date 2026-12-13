package screen

import (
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
	tier                               int
	changed, stable, lastReport, burst time.Time
	losses                             int
}

func newAdaptive() adaptive { return adaptive{tier: 2} }

func (policy *adaptive) status(codec domain.ScreenCodec, width, height int) domain.ScreenStreamStatus {
	tier := tiers[policy.tier]
	longest := max(width, height, 1)
	scale := func(size int) int { return max(2, (size*min(tier.edge, longest)/longest)&^1) }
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
	if stats.Dropped > 0 || stats.RTTMs > 80 || stats.FPS < target*.65 {
		return policy.lower(now)
	}
	if stats.RTTMs >= 35 || stats.FPS < target*.85 || policy.tier == len(tiers)-1 {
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
	return busy || now.Sub(last) < time.Second/time.Duration(fps)
}

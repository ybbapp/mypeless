package screen

import (
	"sync"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
)

var tiers = [...]struct{ edge, fps, hevc, h264 int }{
	{960, 24, 1500000, 2400000},
	{1280, 30, 3000000, 4500000},
	{1600, 45, 5500000, 8000000},
	{1920, 60, 10000000, 15000000},
	{2560, 60, 18000000, 26000000},
	{3200, 60, 26000000, 36000000},
}

type adaptive struct {
	tier, ceiling, h264Ceiling, blocks int
	displayHz                          int
	bitrateScale                       float64
	sent                               *frameWindow
	changed, stable, lastReport, burst time.Time
	losses                             int
<<<<<<< HEAD
	bweBitrate                         int
	bweReference                       int
	bweAt                              time.Time
}

// applyBWE folds a GCC estimate into the continuous bitrate scale. Estimates
// are smoothed and bounded so a quiet desktop cannot be mistaken for loss of
// capacity while still allowing congestion to reduce bitrate quickly.
func (policy *adaptive) applyBWE(now time.Time, estimate int, sentFPS float64) bool {
	if estimate <= 0 {
		return false
	}
	if sentFPS < 1 && policy.bweBitrate > 0 && estimate < policy.bweBitrate/2 {
		return false
	}
	const minBWE = 800_000
	estimate = max(minBWE, estimate)
	if policy.bweBitrate == 0 {
		policy.bweBitrate, policy.bweReference, policy.bweAt = estimate, estimate, now
		return false
	}
	previous := policy.bweBitrate
	if estimate < previous {
		estimate = max(estimate, previous*80/100)
	} else {
		estimate = min(estimate, previous+max(200_000, previous/5))
	}
	policy.bweBitrate, policy.bweAt = estimate, now
	base := max(1, policy.bweReference)
	scale := float64(estimate) / float64(base)
	scale = min(1.0, max(0.55, scale))
	if abs(scale-policy.bitrateScale) < 0.02 {
		return false
	}
	policy.bitrateScale = scale
	return true
}

func abs(value float64) float64 {
	if value < 0 {
		return -value
	}
	return value
=======
	clientZeroCopy                     bool
	clientRefreshHz                    int
	fpsCap                             int
>>>>>>> feat/zerocopy-120hz-hevc10
}

type frameWindow struct {
	mu    sync.Mutex
	times [160]time.Time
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

func newAdaptive() adaptive {
	return adaptive{
		tier:         2,
		ceiling:      3, // default phone ceiling (1920@60); large screens unlock tier 4/5
		h264Ceiling:  len(tiers) - 1,
		bitrateScale: 1.0,
		sent:         &frameWindow{},
		fpsCap:       60,
	}
}

func (policy *adaptive) setClientVideoCaps(zeroCopy bool, maxRefreshHz int) {
	policy.clientZeroCopy = zeroCopy
	policy.clientRefreshHz = maxRefreshHz
	policy.fpsCap = 60
	if zeroCopy && maxRefreshHz >= 90 {
		policy.fpsCap = min(120, maxRefreshHz)
	}
}

func (policy *adaptive) allowedFPS() int {
	if policy.fpsCap < 60 {
		return 60
	}
	return policy.fpsCap
}

func (policy *adaptive) setDisplayHz(hz int) {
	if hz > 0 {
		policy.displayHz = hz
	}
}

// applyMaxEdge adjusts the adaptive ceiling (and initial starting tier) for
// quality presets and large Retina displays while respecting any H.264 profile
// level cap.
func (policy *adaptive) applyMaxEdge(maxEdge int) bool {
	if maxEdge <= 0 {
		return false
	}
	wantCeiling := 3
	wantFloor := 2
	switch {
	case maxEdge >= 3000:
		wantCeiling = len(tiers) - 1 // Tier 5: up to 3200px native Retina @ 60fps @ 26 Mbps HEVC
		wantFloor = len(tiers) - 1   // User-selected Ultra/Native starts straight at top tier
	case maxEdge >= 2400:
		wantCeiling = 4 // Tier 4: 2560px @ 60fps @ 18 Mbps HEVC
		wantFloor = 3   // Start straight at 1920px @ 60fps and climb quickly to 2560px
	case maxEdge >= 1800:
		wantCeiling = 3
	case maxEdge >= 1400:
		wantCeiling = 2
	default:
		wantCeiling = 1
	}
	if policy.h264Ceiling < wantCeiling {
		wantCeiling = policy.h264Ceiling
	}
	prevTier, prevCeiling := policy.tier, policy.ceiling
	policy.ceiling = wantCeiling
	if policy.tier > policy.ceiling {
		policy.tier = policy.ceiling
	} else if maxEdge >= 2400 && policy.tier < min(wantFloor, policy.ceiling) {
		policy.tier = min(wantFloor, policy.ceiling)
	}
	return policy.tier != prevTier || policy.ceiling != prevCeiling
}

func (policy *adaptive) limitH264(level int) {
	switch {
	case level >= 52:
		policy.h264Ceiling = len(tiers) - 1
		return
	case level >= 51:
		policy.h264Ceiling = 4
		return
	case level >= 42:
		policy.h264Ceiling = 3
	case level >= 40:
		policy.h264Ceiling, policy.blocks = 3, 8192
	case level >= 32:
		policy.h264Ceiling, policy.blocks = 2, 5120
	case level == 31:
		policy.h264Ceiling, policy.blocks = 1, 3600
	case level == 30:
		policy.h264Ceiling, policy.blocks = 0, 1620
	case level >= 22:
		policy.h264Ceiling, policy.blocks = 0, 1620
	case level == 21:
		policy.h264Ceiling, policy.blocks = 0, 792
	case level >= 12:
		policy.h264Ceiling, policy.blocks = 0, 396
	case level == 11:
		policy.h264Ceiling, policy.blocks = 0, 3000/tiers[0].fps
	default:
		policy.h264Ceiling, policy.blocks = 0, 99
	}
	policy.ceiling = min(policy.ceiling, policy.h264Ceiling)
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
	fps := tier.fps
	if policy.allowedFPS() < fps {
		fps = policy.allowedFPS()
	}
	return domain.ScreenStreamStatus{Active: true, Codec: codec, Width: scale(width), Height: scale(height), FPS: fps, Tier: policy.tier}
}

func bitrate(status domain.ScreenStreamStatus) int {
	tier := tiers[status.Tier]
	if status.Codec == domain.ScreenCodecHEVC {
		return tier.hevc
	}
	return tier.h264
}

func (policy *adaptive) targetBitrate(status domain.ScreenStreamStatus) int {
	base := bitrate(status)
	scale := policy.bitrateScale
	if scale <= 0 {
		scale = 1.0
	}
	bps := int(float64(base) * scale)
	if status.FPS > 60 {
		bps = bps * 5 / 4
	}
	return max(800_000, bps)
}

type adaptiveAction int

const (
	adaptiveNone adaptiveAction = iota
	adaptiveBitrateOnly
	adaptiveTierChanged
)

func (policy *adaptive) lower(now time.Time) bool {
	policy.stable = time.Time{}
	if policy.tier == 0 || now.Sub(policy.changed) < 3*time.Second {
		return false
	}
	policy.tier--
	policy.bitrateScale = 0.90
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
	return policy.step(now, stats) == adaptiveTierChanged
}

// step distinguishes continuous in-place bitrate adjustments (no encoder
// rebuild or resolution flash) from full tier changes.
func (policy *adaptive) step(now time.Time, stats domain.ScreenClientStats) adaptiveAction {
	if policy.bitrateScale <= 0 {
		policy.bitrateScale = 1.0
	}
	if now.Sub(policy.lastReport) > 3*time.Second {
		policy.stable = time.Time{}
	}
	policy.lastReport = now
	sentFPS := policy.sent.fps(now)
	if stats.Dropped >= 3 || stats.RTTMs > 90 || (sentFPS >= 15 && stats.FPS >= 0 && stats.FPS < sentFPS*.45) {
		if policy.lower(now) {
			return adaptiveTierChanged
		}
		return adaptiveNone
	}
	// Mild Wi-Fi jitter: trim bitrate smoothly in-place without flashing resolution.
	mildLag := sentFPS >= 15 && stats.FPS >= 0 && stats.FPS < sentFPS*.65
	if stats.Dropped >= 1 || stats.RTTMs >= 65 || mildLag {
		policy.stable = time.Time{}
		next := max(0.55, policy.bitrateScale*0.85)
		if next < policy.bitrateScale-0.02 {
			policy.bitrateScale = next
			return adaptiveBitrateOnly
		}
		return adaptiveNone
	}
	// ScreenCaptureKit is event-driven: quiet desktops often send <4 fps.
	// Allow upgrading whenever LAN RTT is low, zero frames dropped, and the
	// client keeps up with the actual sent cadence.
	keepingUp := sentFPS < 4 || (stats.FPS >= 0 && stats.FPS >= sentFPS*.85)
	if stats.Dropped > 0 || stats.RTTMs >= 50 || !keepingUp {
		policy.stable = time.Time{}
		return adaptiveNone
	}
	// Recover continuous bitrate scale smoothly before stepping up resolution.
	if policy.bitrateScale < 0.99 {
		policy.bitrateScale = min(1.0, policy.bitrateScale+0.15)
		return adaptiveBitrateOnly
	}
	if policy.tier >= policy.ceiling {
		policy.stable = time.Time{}
		return adaptiveNone
	}
	if policy.stable.IsZero() {
		policy.stable = now
	}
	if now.Sub(policy.stable) < 2*time.Second {
		return adaptiveNone
	}
	policy.tier++
	policy.bitrateScale = 1.0
	policy.changed, policy.stable = now, time.Time{}
	return adaptiveTierChanged
}

func skipFrame(last, now time.Time, fps int, busy bool) bool {
	return busy || now.Sub(last) < 800*time.Millisecond/time.Duration(fps)
}

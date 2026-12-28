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

const (
	adaptiveGraceWindow       = 1800 * time.Millisecond
	adaptiveStaticFPS         = 4.0
	adaptiveTierRetryCooldown = 10 * time.Second
	adaptiveMinBWE            = 800_000
	adaptiveMaxBWE            = 40_000_000
)

type adaptive struct {
	tier, ceiling, h264Ceiling, blocks int
	displayHz                          int
	manualMaxEdge                      int
	severeStreak                       int
	bitrateScale                       float64
	sent                               *frameWindow
	changed, stable, lastReport, burst time.Time
	graceUntil                         time.Time
	lastLoweredTier                    int
	lastLoweredAt                      time.Time
	losses                             int
	bweBitrate                         int
	bweReference                       int
	bweAt                              time.Time
	clientZeroCopy                     bool
	clientRefreshHz                    int
	fpsCap                             int
}

func (policy *adaptive) resetGrace(now time.Time) {
	policy.changed = now
	policy.graceUntil = now.Add(adaptiveGraceWindow)
	policy.stable = time.Time{}
	policy.lastReport = now
	policy.severeStreak = 0
	policy.lastLoweredTier = 0
	policy.lastLoweredAt = time.Time{}
}

func (policy *adaptive) inGrace(now time.Time) bool {
	return !policy.graceUntil.IsZero() && now.Before(policy.graceUntil)
}

func (policy *adaptive) isManual() bool {
	return policy.manualMaxEdge > 0
}

// applyBWE folds a GCC estimate into the continuous bitrate scale. Estimates
// are smoothed and bounded so a quiet desktop cannot be mistaken for loss of
// capacity while still allowing congestion to reduce bitrate quickly.
func (policy *adaptive) applyBWE(now time.Time, estimate int, sentFPS float64) bool {
	if estimate <= 0 {
		return false
	}
	if sentFPS < adaptiveStaticFPS {
		return false
	}
	raw := min(adaptiveMaxBWE, max(adaptiveMinBWE, estimate))
	refFloor := tiers[policy.tier].hevc
	if policy.bweBitrate == 0 {
		policy.bweBitrate = raw
		policy.bweReference = max(refFloor, raw)
		policy.bweAt = now
		return false
	}
	previous := policy.bweBitrate
	if raw < previous {
		estimate = max(raw, previous*80/100)
	} else {
		estimate = min(raw, previous+max(200_000, previous/5))
		if policy.bitrateScale >= 0.99 && raw >= max(policy.bweReference, refFloor) {
			estimate = max(estimate, min(raw, max(policy.bweReference, refFloor)))
		}
	}
	policy.bweBitrate, policy.bweAt = estimate, now
	// Right after a tier upgrade (inside the grace window), refFloor jumps to
	// the new tier's bitrate before GCC has probed up from the previous tier's
	// lower sending cadence. Avoid false bitrate braking on steady or climbing
	// estimates while still protecting against genuine congestion drops.
	if policy.inGrace(now) && raw < refFloor {
		anchor := max(previous, policy.bweReference)
		policy.bweReference = max(policy.bweReference, estimate)
		if raw >= anchor*75/100 {
			return false
		}
	} else {
		policy.bweReference = max(policy.bweReference, refFloor, estimate)
	}
	base := max(1, policy.bweReference)
	scale := float64(estimate) / float64(base)
	if scale < policy.bitrateScale && raw >= base {
		scale = policy.bitrateScale
	}
	minScale := 0.55
	if policy.isManual() {
		minScale = 0.70
	}
	scale = min(1.0, max(minScale, scale))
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
// level cap. Callers that want explicit manual-lock anti-downgrade behavior
// should use applyMaxEdge (default manual=true); automatic screen-derived caps
// should pass manual=false via applyMaxEdgeWithMode.
func (policy *adaptive) applyMaxEdge(maxEdge int) bool {
	return policy.applyMaxEdgeWithMode(maxEdge, true)
}

func (policy *adaptive) applyMaxEdgeWithMode(maxEdge int, manual bool) bool {
	if maxEdge <= 0 {
		return false
	}
	if manual {
		policy.manualMaxEdge = maxEdge
	} else {
		policy.manualMaxEdge = 0
	}
	policy.severeStreak = 0
	policy.lastLoweredTier = 0
	policy.lastLoweredAt = time.Time{}
	wantCeiling := 3
	wantFloor := 2
	switch {
	case maxEdge >= 3000:
		wantCeiling = len(tiers) - 1 // Tier 5: up to 3200px native Retina @ 60fps @ 26 Mbps HEVC
		if manual {
			wantFloor = len(tiers) - 1 // User-selected Ultra/Native starts straight at top tier
		} else {
			wantFloor = 3 // Auto tablet mode starts cleanly at 1920@60 and climbs to 2560/3200 on good LAN
		}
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
	policy.severeStreak = 0
	if policy.tier == 0 || policy.inGrace(now) || now.Sub(policy.changed) < adaptiveGraceWindow {
		return false
	}
	policy.lastLoweredTier = policy.tier
	policy.lastLoweredAt = now
	policy.tier--
	policy.bitrateScale = 0.90
	policy.changed = now
	return true
}

func (policy *adaptive) loss(now time.Time) bool {
	policy.stable = time.Time{}
	if policy.inGrace(now) {
		return false
	}
	if now.Sub(policy.burst) > time.Second {
		policy.burst, policy.losses = now, 0
	}
	policy.losses++
	threshold := 3
	if policy.isManual() {
		threshold = 5
	}
	return policy.losses >= threshold && policy.lower(now)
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
		policy.severeStreak = 0
	}
	policy.lastReport = now
	sentFPS := policy.sent.fps(now)
	staticCadence := sentFPS < adaptiveStaticFPS
	// During startup/switch/wake/profile grace window, hold tier steady so the
	// encoder, WebRTC, and BWE stabilize without spurious resolution flashes.
	// On active extreme congestion (bufferbloat guard), still allow a smooth
	// small in-place bitrate trim while leaving static/keepalive frames untouched.
	if policy.inGrace(now) {
		policy.stable = time.Time{}
		policy.severeStreak = 0
		if !staticCadence && (stats.Dropped >= 5 || stats.RTTMs >= 160) {
			next := max(0.75, policy.bitrateScale*0.90)
			if next < policy.bitrateScale-0.02 {
				policy.bitrateScale = next
				return adaptiveBitrateOnly
			}
		}
		return adaptiveNone
	}
	severe := !staticCadence && (stats.Dropped >= 3 || stats.RTTMs > 90 || (sentFPS >= 15 && stats.FPS >= 0 && stats.FPS < sentFPS*.45))
	if severe {
		if policy.isManual() {
			policy.severeStreak++
			if policy.severeStreak < 2 {
				policy.stable = time.Time{}
				next := max(0.65, policy.bitrateScale*0.85)
				if next < policy.bitrateScale-0.02 {
					policy.bitrateScale = next
					return adaptiveBitrateOnly
				}
				return adaptiveNone
			}
		}
		if policy.lower(now) {
			return adaptiveTierChanged
		}
		return adaptiveNone
	}
	policy.severeStreak = 0
	// Mild Wi-Fi jitter: trim bitrate smoothly in-place without flashing resolution.
	// On low-motion / static / lock-screen keepalive (<4 fps), ignore transient RTT
	// and stray drop spikes so waking or unlocking never crushes image quality.
	mildLag := sentFPS >= 15 && stats.FPS >= 0 && stats.FPS < sentFPS*.65
	var mild bool
	if !staticCadence {
		if policy.isManual() {
			mild = stats.Dropped >= 2 || stats.RTTMs >= 80 || mildLag
		} else {
			mild = stats.Dropped >= 1 || stats.RTTMs >= 65 || mildLag
		}
	}
	if mild {
		policy.stable = time.Time{}
		floor, factor := 0.55, 0.85
		if policy.isManual() {
			floor, factor = 0.70, 0.90
		}
		next := max(floor, policy.bitrateScale*factor)
		if next < policy.bitrateScale-0.02 {
			policy.bitrateScale = next
			return adaptiveBitrateOnly
		}
		return adaptiveNone
	}
	// ScreenCaptureKit is event-driven: quiet desktops often send <4 fps.
	// Allow upgrading whenever LAN RTT is low, zero frames dropped, and the
	// client keeps up with the actual sent cadence.
	keepingUp := sentFPS < adaptiveStaticFPS || (stats.FPS >= 0 && stats.FPS >= sentFPS*.85)
	if stats.Dropped > 0 || stats.RTTMs >= 50 || !keepingUp {
		policy.stable = time.Time{}
		return adaptiveNone
	}
	// Recover continuous bitrate scale smoothly before stepping up resolution.
	if policy.bitrateScale < 0.99 {
		stepUp := 0.15
		if policy.isManual() {
			stepUp = 0.30
		}
		policy.bitrateScale = min(1.0, policy.bitrateScale+stepUp)
		return adaptiveBitrateOnly
	}
	if policy.tier >= policy.ceiling {
		policy.stable = time.Time{}
		return adaptiveNone
	}
	if policy.stable.IsZero() {
		policy.stable = now
	}
	requiredStable := 2 * time.Second
	if policy.isManual() {
		requiredStable = time.Second
	}
	if now.Sub(policy.stable) < requiredStable {
		return adaptiveNone
	}
	if !policy.isManual() && policy.lastLoweredTier == policy.tier+1 && !policy.lastLoweredAt.IsZero() && now.Sub(policy.lastLoweredAt) < adaptiveTierRetryCooldown {
		return adaptiveNone
	}
	policy.tier++
	policy.bitrateScale = 1.0
	policy.changed, policy.stable = now, time.Time{}
	policy.graceUntil = now.Add(adaptiveGraceWindow)
	if policy.tier >= policy.lastLoweredTier {
		policy.lastLoweredTier = 0
		policy.lastLoweredAt = time.Time{}
	}
	return adaptiveTierChanged
}

func skipFrame(last, now time.Time, fps int, busy bool) bool {
	return busy || now.Sub(last) < 800*time.Millisecond/time.Duration(fps)
}

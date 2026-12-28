package mobileapp

import (
	"math"
	"sync/atomic"
	"time"
)

const screenRenderEWMAAlpha = 0.25

// screenLiveMetrics is an immutable snapshot of real-time remote screen
// latency, throughput, and rendering telemetry exposed to the mobile HUD.
type screenLiveMetrics struct {
	RTTMs          int
	RTTPeakMs      int
	RenderMs       float64
	RenderFPS      float64
	TargetFPS      int
	StaticScreen   bool
	RxBitrateMbps  float64
	Width          int
	Height         int
	Tier           int
	Codec          string
	Transport      string
	UDPActive      bool
	ZeroCopyActive bool
	Dropped        int
	TotalDropped   int64
	FirstFrameMs   int64
}

type screenTelemetry struct {
	latest         atomic.Pointer[screenLiveMetrics]
	startAtUnixNs  atomic.Int64
	firstFrameMs   atomic.Int64
	hasFirstFrame  atomic.Bool
	rxBytes        atomic.Int64
	totalDropped   atomic.Int64
	rttPeakMs      atomic.Int64
	renderMsBits   atomic.Uint64
	presentMsBits  atomic.Uint64
	onMetrics      atomic.Pointer[func(screenLiveMetrics)]
}

func (t *screenTelemetry) markStart(now time.Time) {
	if t == nil {
		return
	}
	if !now.IsZero() {
		t.startAtUnixNs.Store(now.UnixNano())
	}
}

func (t *screenTelemetry) recordRxBytes(n int) {
	if t == nil || n <= 0 {
		return
	}
	t.rxBytes.Add(int64(n))
}

func (t *screenTelemetry) swapRxBytes() int64 {
	if t == nil {
		return 0
	}
	return t.rxBytes.Swap(0)
}

func (t *screenTelemetry) recordFirstFrame(now time.Time) {
	if t == nil || t.hasFirstFrame.Swap(true) {
		return
	}
	startNs := t.startAtUnixNs.Load()
	if startNs <= 0 || now.IsZero() {
		return
	}
	elapsedMs := (now.UnixNano() - startNs) / int64(time.Millisecond)
	if elapsedMs < 0 {
		elapsedMs = 0
	}
	t.firstFrameMs.Store(elapsedMs)
}

func (t *screenTelemetry) recordDecodeDuration(d time.Duration) {
	if t == nil || d < 0 {
		return
	}
	updateEWMA(&t.renderMsBits, float64(d)/float64(time.Millisecond), screenRenderEWMAAlpha)
}

func (t *screenTelemetry) recordPresentDuration(d time.Duration) {
	if t == nil || d < 0 {
		return
	}
	updateEWMA(&t.presentMsBits, float64(d)/float64(time.Millisecond), screenRenderEWMAAlpha)
}

func updateEWMA(dst *atomic.Uint64, sample, alpha float64) {
	if math.IsNaN(sample) || math.IsInf(sample, 0) || sample < 0 {
		return
	}
	for {
		oldBits := dst.Load()
		old := math.Float64frombits(oldBits)
		var next float64
		if old <= 0 {
			next = sample
		} else {
			next = old*(1-alpha) + sample*alpha
		}
		if dst.CompareAndSwap(oldBits, math.Float64bits(next)) {
			return
		}
	}
}

func (t *screenTelemetry) renderMs() float64 {
	if t == nil {
		return 0
	}
	dec := math.Float64frombits(t.renderMsBits.Load())
	pres := math.Float64frombits(t.presentMsBits.Load())
	return dec + pres
}

func (t *screenTelemetry) publish(snap screenLiveMetrics) {
	if t == nil {
		return
	}
	if snap.RTTMs > 0 {
		for {
			peak := t.rttPeakMs.Load()
			if int64(snap.RTTMs) <= peak || t.rttPeakMs.CompareAndSwap(peak, int64(snap.RTTMs)) {
				break
			}
		}
	}
	if peak := int(t.rttPeakMs.Load()); peak > snap.RTTPeakMs {
		snap.RTTPeakMs = peak
	}
	if snap.Dropped > 0 {
		snap.TotalDropped = t.totalDropped.Add(int64(snap.Dropped))
	} else {
		snap.TotalDropped = t.totalDropped.Load()
	}
	if t.hasFirstFrame.Load() {
		snap.FirstFrameMs = t.firstFrameMs.Load()
	}
	snap.RenderMs = t.renderMs()
	cp := snap
	t.latest.Store(&cp)
	if cbPtr := t.onMetrics.Load(); cbPtr != nil && *cbPtr != nil {
		(*cbPtr)(cp)
	}
}

func (t *screenTelemetry) snapshot() screenLiveMetrics {
	if t == nil {
		return screenLiveMetrics{}
	}
	if ptr := t.latest.Load(); ptr != nil {
		snap := *ptr
		snap.RenderMs = t.renderMs()
		snap.TotalDropped = t.totalDropped.Load()
		if peak := int(t.rttPeakMs.Load()); peak > snap.RTTPeakMs {
			snap.RTTPeakMs = peak
		}
		if t.hasFirstFrame.Load() {
			snap.FirstFrameMs = t.firstFrameMs.Load()
		}
		return snap
	}
	return screenLiveMetrics{
		RTTPeakMs:    int(t.rttPeakMs.Load()),
		RenderMs:     t.renderMs(),
		TotalDropped: t.totalDropped.Load(),
		FirstFrameMs: t.firstFrameMs.Load(),
	}
}

func (a *app) currentScreenLiveMetrics() screenLiveMetrics {
	if a == nil {
		return screenLiveMetrics{}
	}
	st := a.desktop.state
	var snap screenLiveMetrics
	if f := a.desktop.feed; f != nil {
		snap = f.telemetry.snapshot()
		snap.UDPActive = f.udpActive.Load()
	}
	if snap.Width <= 0 {
		snap.Width = st.Width
	}
	if snap.Height <= 0 {
		snap.Height = st.Height
	}
	snap.Tier = st.Tier
	snap.Codec = st.Codec
	snap.TargetFPS = st.FPS
	snap.Transport = st.Transport
	if snap.Transport == "" {
		snap.Transport = normalizeScreenTransport(a.prefs.ScreenTransport)
	}
	return snap
}

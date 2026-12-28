package mobileapp

import (
	"sync/atomic"
	"testing"
	"time"
)

func TestScreenTelemetryMetricsAndReadOnlyAccessor(t *testing.T) {
	a := newApp(nil, nil)
	f := newScreenFeed()
	f.tickInterval = 15 * time.Millisecond
	t0 := time.Now().Add(-120 * time.Millisecond)
	f.telemetry.markStart(t0)
	f.seedDimensions(screenState{
		Active:    true,
		Codec:     "hevc",
		Width:     1920,
		Height:    1080,
		FPS:       60,
		Tier:      3,
		Transport: screenTransportWebRTC,
	})
	a.desktop.feed = f
	a.desktop.state = screenState{
		Active:    true,
		Codec:     "hevc",
		Width:     1920,
		Height:    1080,
		FPS:       60,
		Tier:      3,
		Transport: screenTransportWebRTC,
	}

	var callbackCount atomic.Int32
	var lastCb atomic.Pointer[screenLiveMetrics]
	cb := func(m screenLiveMetrics) {
		callbackCount.Add(1)
		cp := m
		lastCb.Store(&cp)
	}
	f.telemetry.onMetrics.Store(&cb)

	startRev := a.revision.Peek()
	dec := &stallingDecoder{closed: make(chan struct{})}
	woke := make(chan struct{}, 2)
	go f.run(dec, func(command) bool { return true }, func() int { return 18 }, func() {
		f.telemetry.recordPresentDuration(2 * time.Millisecond)
		select {
		case woke <- struct{}{}:
		default:
		}
	}, func() {})
	defer func() { close(f.done); <-dec.closed }()

	f.dropped.Add(2)
	payload := make([]byte, 12500) // 100 kbit
	copy(payload, []byte{0, 0, 0, 1, 0x65, 1})
	f.frames <- accessUnit{data: payload, hevc: false, width: 1920, height: 1080}

	select {
	case <-woke:
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for initial decoded frame")
	}

	deadline := time.Now().Add(time.Second)
	for callbackCount.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if callbackCount.Load() == 0 {
		t.Fatal("expected onMetrics callback from screenFeed ticker")
	}
	if a.revision.Peek() != startRev {
		t.Fatalf("screenFeed telemetry ticker must never call a.refresh(): startRev=%d now=%d", startRev, a.revision.Peek())
	}

	m := a.currentScreenLiveMetrics()
	if m.RTTMs != 18 || m.RTTPeakMs < 18 {
		t.Fatalf("expected RTTMs=18 RTTPeakMs>=18, got %+v", m)
	}
	if m.TotalDropped < 2 {
		t.Fatalf("expected TotalDropped>=2, got %+v", m)
	}
	if m.FirstFrameMs < 50 {
		t.Fatalf("expected FirstFrameMs recorded from markStart, got %+v", m)
	}
	if m.RenderMs <= 0 {
		t.Fatalf("expected RenderMs EWMA > 0, got %+v", m)
	}
	if m.RxBitrateMbps <= 0 {
		t.Fatalf("expected RxBitrateMbps > 0, got %+v", m)
	}
	if m.Codec != "hevc" || m.Tier != 3 || m.TargetFPS != 60 || m.Transport != screenTransportWebRTC {
		t.Fatalf("unexpected state metadata in metrics: %+v", m)
	}
}

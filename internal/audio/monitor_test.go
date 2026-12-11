package audio

import (
	"context"
	"testing"
	"time"
)

type fakeMonitorCapture struct {
	accept  func([]float32)
	started bool
	stopped bool
}

func (f *fakeMonitorCapture) start() error {
	f.started = true
	return nil
}

func (f *fakeMonitorCapture) stop() error {
	f.stopped = true
	return nil
}

func TestLevelMonitorStreamsAndStopsCleanly(t *testing.T) {
	var capInst *fakeMonitorCapture
	mon := &LevelMonitor{
		open: func(_ context.Context, _ string, accept func([]float32)) (capture, error) {
			capInst = &fakeMonitorCapture{accept: accept}
			return capInst, nil
		},
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	ch, err := mon.Start(ctx, "")
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if capInst == nil || !capInst.started {
		t.Fatal("expected capture started")
	}

	capInst.accept([]float32{0.5, -0.5, 0.5, -0.5})
	select {
	case lvl := <-ch:
		if lvl < 0.4 || lvl > 0.6 {
			t.Fatalf("unexpected level: %v", lvl)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for level")
	}

	mon.Stop()
	if !capInst.stopped {
		t.Fatal("expected capture stopped")
	}
	select {
	case _, open := <-ch:
		if open {
			t.Fatal("expected channel closed after Stop")
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for channel close")
	}
}

func TestIsContinuityDeviceDetection(t *testing.T) {
	if !isContinuityDevice(0, "uid-1", "“鱼@iPhoneSE”的麦克风") {
		t.Fatal("expected iPhone name detected as Continuity")
	}
	if !isContinuityDevice(transportContinuityWireless, "uid-2", "External Mic") {
		t.Fatal("expected Continuity wireless transport detected")
	}
	if isContinuityDevice(0, "BuiltInMicrophoneDevice", "MacBook Pro Microphone") {
		t.Fatal("expected built-in mic not flagged as Continuity")
	}
}

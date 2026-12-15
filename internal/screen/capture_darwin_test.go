package screen

import "testing"

func TestStreamConfiguration(t *testing.T) {
	if err := loadCapture(); err != nil {
		t.Fatal(err)
	}
	defer autoreleasePool()()
	policy := newAdaptive()
	status := policy.status("hevc", 1920, 1080)
	config := configureStream(status, rect{}, false)
	defer release(config)
	interval := send[cmTime](config, "minimumFrameInterval")
	if interval.Value != 1 || interval.Scale != 24 || interval.Flags != 1 || interval.Epoch != 0 || send[int](config, "width") != 1280 || send[int](config, "height") != 720 {
		t.Fatal(interval)
	}
}

func TestSourceRectRoundTrip(t *testing.T) {
	if err := loadCapture(); err != nil {
		t.Fatal(err)
	}
	defer autoreleasePool()()
	policy := newAdaptive()
	want := cgRect{123.25, 77.875, 800.5, 450.125}
	config := configureStream(policy.status("hevc", 1920, 1080), rect(want), true)
	defer release(config)
	if got := send[cgRect](config, "sourceRect"); got != want || !send[bool](config, "scalesToFit") {
		t.Fatalf("sourceRect = %+v, want %+v with scalesToFit", got, want)
	}
}

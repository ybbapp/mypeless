package screen

import "testing"

func TestStreamConfiguration(t *testing.T) {
	if err := loadCapture(); err != nil {
		t.Fatal(err)
	}
	defer autoreleasePool()()
	policy := newAdaptive()
	status := policy.status("hevc", 1920, 1080)
	config := configureStream(status)
	defer release(config)
	interval := send[cmTime](config, "minimumFrameInterval")
	if interval.Value != 1 || interval.Scale != 24 || interval.Flags != 1 || interval.Epoch != 0 || send[int](config, "width") != 1280 || send[int](config, "height") != 720 {
		t.Fatal(interval)
	}
}

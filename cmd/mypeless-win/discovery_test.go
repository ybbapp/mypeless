package main

import (
	"slices"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/phonemic"
)

type fakeWinDiscovery struct {
	active bool
	nearby []phonemic.NearbyDevice
}

func (f *fakeWinDiscovery) DiscoveryActive() bool { return f.active }

func (f *fakeWinDiscovery) SetDiscoveryActive(active bool) {
	f.active = active
	if !active {
		f.nearby = nil
	}
}

func (f *fakeWinDiscovery) NearbyDevices() []phonemic.NearbyDevice {
	if !f.active {
		return nil
	}
	return slices.Clone(f.nearby)
}

func TestWindowsDiscoveryPanel(t *testing.T) {
	svc := &fakeWinDiscovery{}
	var (
		active *ui.Signal[bool]
		nearby *ui.Signal[[]phonemic.NearbyDevice]
	)
	view := ui.NewTester(func() {
		active = ui.NewSignal(svc.DiscoveryActive())
		nearby = ui.NewSignalFunc(svc.NearbyDevices(), nil)
		discoveryPanel(svc, active, nearby)
	}, 440, 520)

	if !view.HasText("查找设备 / Find devices") || view.HasText("停止查找 / Stop") {
		t.Fatalf("unexpected initial discovery panel texts: %v", view.Texts())
	}

	if err := view.Click("查找设备 / Find devices"); err != nil {
		t.Fatal(err)
	}
	view.Frame()
	if !svc.active || !view.HasText("停止查找 / Stop") || !view.HasText("暂未发现附近设备") {
		t.Fatalf("expected active empty discovery state: active=%v texts=%v", svc.active, view.Texts())
	}

	svc.nearby = []phonemic.NearbyDevice{
		{ID: "desktop:rid:1", Name: "MacBook-Pro", Platform: "macos", Role: "desktop", Addresses: []string{"192.168.1.10"}, Port: 19421},
		{ID: "0123456789abcdef", Name: "iPhone 16", Platform: "ios", Role: "mobile", Addresses: []string{"192.168.1.88"}},
	}
	nearby.Set(svc.NearbyDevices())
	view.Frame()
	if !view.HasText("MacBook-Pro · macOS · 未配对 / Not paired") ||
		!view.HasText("192.168.1.10:19421") ||
		!view.HasText("iPhone 16 · iOS · 未配对 / Not paired") {
		t.Fatalf("expected nearby devices rendered, got: %v", view.Texts())
	}

	if err := view.Click("停止查找 / Stop"); err != nil {
		t.Fatal(err)
	}
	view.Frame()
	if svc.active || !view.HasText("查找设备 / Find devices") || view.HasText("MacBook-Pro") {
		t.Fatalf("expected stopped state, active=%v texts=%v", svc.active, view.Texts())
	}
}

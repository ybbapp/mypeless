package audio

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
)

func TestIsVirtualDeviceDetection(t *testing.T) {
	if !isVirtualDevice(0, "EQMOutputExport", "eqMac Export ") {
		t.Fatal("expected eqMac Export detected as virtual")
	}
	if !isVirtualDevice(transportVirtual, "uid-v", "Some Loopback") {
		t.Fatal("expected CoreAudio virtual transport detected as virtual")
	}
	if isVirtualDevice(0, "BuiltInMicrophoneDevice", "MacBook Pro Microphone") {
		t.Fatal("expected built-in mic not flagged as virtual")
	}
}

func TestMergeContinuityReportPrioritizesAndDeduplicates(t *testing.T) {
	btOn := true
	wifiOn := true
	report := mergeContinuityReport(
		time.Unix(100, 0),
		&btOn,
		&wifiOn,
		[]domain.AudioDevice{
			{ID: "EQMOutputExport", Name: "eqMac Export ", Virtual: true},
			{ID: "FE938218-0003", Name: "“鱼@iPhoneSE”的麦克风", Default: true, Continuity: true},
		},
		[]ContinuityDevice{
			{ID: "FE938218-0003", Name: "“鱼@iPhoneSE”的麦克风", Model: "iPhone Mic", Status: ContinuityReady, Transport: "continuity", Connected: true},
		},
		nil,
		[]ContinuityDevice{
			{ID: "usb:iPhone", Name: "鱼@iPhone", Model: "iPhone", Status: ContinuityUSBConnected, Transport: "usb", Connected: true},
		},
		[]ContinuityDevice{
			{ID: "bt:1", Name: "鱼@iPhoneSE", Model: "iPhone", Status: ContinuityKnownNearby, Transport: "bluetooth"},
			{ID: "bt:2", Name: "鱼@iPhone", Model: "iPhone", Status: ContinuityKnownNearby, Transport: "bluetooth"},
			{ID: "bt:3", Name: "鱼@iPad", Model: "iPad", Status: ContinuityKnownNearby, Transport: "bluetooth"},
		},
	)

	if report.PhysicalMicCount != 1 || report.VirtualMicCount != 1 {
		t.Fatalf("counts = (phys:%d, virt:%d), want (1, 1)", report.PhysicalMicCount, report.VirtualMicCount)
	}
	if !report.HasReadyContinuity() {
		t.Fatal("expected HasReadyContinuity=true")
	}
	if len(report.Devices) != 3 {
		t.Fatalf("len(Devices) = %d, want 3 (deduplicated): %+v", len(report.Devices), report.Devices)
	}
	if report.Devices[0].Status != ContinuityReady || report.Devices[0].ID != "FE938218-0003" {
		t.Fatalf("first device = %+v, want Ready iPhoneSE", report.Devices[0])
	}
	if report.Devices[1].Status != ContinuityUSBConnected || report.Devices[1].Name != "鱼@iPhone" {
		t.Fatalf("second device = %+v, want USBConnected iPhone", report.Devices[1])
	}
	if report.Devices[2].Status != ContinuityKnownNearby || report.Devices[2].Name != "鱼@iPad" {
		t.Fatalf("third device = %+v, want KnownNearby iPad", report.Devices[2])
	}
}

func TestParseIORegUSBAppleDevices(t *testing.T) {
	sample := `
    +-o iPhone@01100000  <class IOUSBHostDevice>
      |   "USB Product Name" = "iPhone"
      |   "USB Vendor Name" = "Apple Inc."
    +-o Keyboard@01200000  <class IOUSBHostDevice>
      |   "USB Product Name" = "USB Keyboard"
`
	devs := parseIORegUSBAppleDevices(sample)
	if len(devs) != 1 || devs[0].Name != "iPhone" || devs[0].Status != ContinuityUSBConnected {
		t.Fatalf("unexpected parsed USB devices: %+v", devs)
	}
}

func TestParseSystemProfilerBluetooth(t *testing.T) {
	sample := []byte(`{
		"SPBluetoothDataType": [{
			"controller_properties": {"controller_state": "attrib_on"},
			"device_connected": [
				{"Keyboard K380": {"device_address": "AA:BB"}},
				{"鱼@iPhone": {"device_address": "28:49:E9:65:DC:DC"}}
			],
			"device_not_connected": [
				{"鱼@iPad": {"device_address": "94:3F:D6:F3:57:90", "device_rssi": "-65"}},
				{"鱼@AirPods Pro": {"device_address": "50:F3:51:D9:6A:82"}}
			]
		}]
	}`)
	btOn, devs := parseSystemProfilerBluetooth(sample)
	if btOn == nil || !*btOn {
		t.Fatalf("btOn = %v, want true", btOn)
	}
	if len(devs) != 2 {
		t.Fatalf("len(devs) = %d, want 2: %+v", len(devs), devs)
	}
	if devs[0].Name != "鱼@iPhone" || !devs[0].Connected || devs[0].Model != "iPhone" {
		t.Fatalf("devs[0] = %+v, want connected iPhone", devs[0])
	}
	if devs[1].Name != "鱼@iPad" || devs[1].Connected || devs[1].Model != "iPad" {
		t.Fatalf("devs[1] = %+v, want known nearby iPad", devs[1])
	}
}

func TestScanContinuityDevicesLive(t *testing.T) {
	if os.Getenv("MYPELESS_LIVE_AUDIO_TEST") != "1" {
		t.Skip("set MYPELESS_LIVE_AUDIO_TEST=1 to probe local macOS Continuity hardware")
	}
	report, err := ScanContinuityDevices(context.Background())
	if err != nil {
		t.Fatalf("ScanContinuityDevices: %v", err)
	}
	t.Logf("BT=%v WiFi=%v PhysMics=%d VirtMics=%d Devices=%+v",
		ptrBool(report.BluetoothOn), ptrBool(report.WiFiOn),
		report.PhysicalMicCount, report.VirtualMicCount, report.Devices)
}

func ptrBool(b *bool) string {
	if b == nil {
		return "unknown"
	}
	if *b {
		return "on"
	}
	return "off"
}

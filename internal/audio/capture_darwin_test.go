package audio

import "testing"

func TestCoreAudioBindingsLoadWithoutOpeningDevice(t *testing.T) {
	if _, err := getCoreAudio(); err != nil {
		t.Fatal(err)
	}
	if inputCallback() == 0 {
		t.Fatal("input callback trampoline was not created")
	}
}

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

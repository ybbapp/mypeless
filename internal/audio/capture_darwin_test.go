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

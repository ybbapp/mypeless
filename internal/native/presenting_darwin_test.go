package native

import "testing"

func TestPresentationCoverage(t *testing.T) {
	screen := displayRect{-1920, 0, 1920, 1080}
	if !coversDisplay(screen, screen) {
		t.Fatal("secondary display")
	}
	for _, window := range []displayRect{{0, 0, 1920, 1080}, {-1920, 24, 1920, 1056}, {-1920, 0, 960, 1080}, {}} {
		if coversDisplay(window, screen) {
			t.Fatal(window)
		}
	}
}

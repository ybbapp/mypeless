//go:build darwin

package screen

import (
	"testing"

	"github.com/ybbapp/mypeless/internal/domain"
)

func TestCursorShapeTrackerKeepsLastOnNil(t *testing.T) {
	var tracker cursorShapeTracker

	// Initial transient nil cursor defaults to arrow.
	if got := tracker.resolve(false, ""); got != domain.ScreenCursorArrow {
		t.Fatalf("initial nil cursor = %s, want arrow", got)
	}

	// Seeing ibeam updates the last valid shape.
	if got := tracker.resolve(true, domain.ScreenCursorIBeam); got != domain.ScreenCursorIBeam {
		t.Fatalf("resolve(true, ibeam) = %s, want ibeam", got)
	}

	// Transient cur == 0 must preserve ibeam instead of resetting to arrow.
	if got := tracker.resolve(false, ""); got != domain.ScreenCursorIBeam {
		t.Fatalf("transient nil cursor after ibeam = %s, want ibeam", got)
	}

	// Updating to pointer replaces last valid shape, and subsequent nil preserves pointer.
	if got := tracker.resolve(true, domain.ScreenCursorPointer); got != domain.ScreenCursorPointer {
		t.Fatalf("resolve(true, pointer) = %s, want pointer", got)
	}
	if got := tracker.resolve(false, ""); got != domain.ScreenCursorPointer {
		t.Fatalf("transient nil cursor after pointer = %s, want pointer", got)
	}
}

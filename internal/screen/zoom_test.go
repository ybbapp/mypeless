package screen

import (
	"math"
	"testing"
	"time"
)

func TestZoomCameraLensLayoutAndReadability(t *testing.T) {
	// 1. Fullscreen (1x) disables the magnifier lens completely.
	cam := zoomCamera{width: 1920, height: 1080}
	cam.setZoom(1, false)
	if layout := cam.ComputeLens(500, 300, 1280, 720, 1280, 720, 0); layout.Active {
		t.Fatalf("expected inactive lens at 1x, got %+v", layout)
	}

	// 2. Standard 2.2x magnifier over 1920x1080 desktop keeps generous full-desktop
	// backdrop (~40% visible) and caps readable logical span <= 460pt.
	cam.setZoom(2.2, true)
	layout := cam.ComputeLens(960, 540, 2560, 1440, 1280, 720, 0)
	if !layout.Active {
		t.Fatal("expected active lens at 2.2x")
	}
	if layout.Dest.Width < 700 || layout.Dest.Width > 820 || layout.Dest.Height < 420 || layout.Dest.Height > 480 {
		t.Fatalf("unexpected 2.2x lens footprint: %+v", layout.Dest)
	}
	logicalSpanW := layout.Source.Width * (cam.width / 2560)
	if logicalSpanW > 465 || logicalSpanW < 220 {
		t.Fatalf("expected readable logical span <=460pt, got %.1fpt", logicalSpanW)
	}
	// Preserve aspect ratio between source crop and destination lens (zero stretching).
	srcAspect := layout.Source.Width / layout.Source.Height
	dstAspect := layout.Dest.Width / layout.Dest.Height
	if math.Abs(srcAspect-dstAspect) > 0.03 {
		t.Fatalf("aspect mismatch: src=%.3f dst=%.3f", srcAspect, dstAspect)
	}

	// 3. Large 2560x1440 monitor still enforces readable logical span cap (auto-boosts magnification).
	wide := zoomCamera{width: 2560, height: 1440}
	wide.setZoom(2.2, true)
	wideLayout := wide.ComputeLens(1280, 720, 2560, 1440, 1280, 720, 0)
	if wideLayout.Source.Width > 465 {
		t.Fatalf("2560pt display should cap logical span <=460pt for phone legibility, got %.1fpt", wideLayout.Source.Width)
	}

	// 4. Cursor-centered follow: tracks directly toward cursor without a sticky
	// off-center deadzone, glides the floating lens with the cursor over the
	// backdrop, and converges cleanly until needsSettle() becomes false.
	before := layout
	small := cam.ComputeLens(980, 550, 2560, 1440, 1280, 720, 33*time.Millisecond)
	if small.Source.X <= before.Source.X || small.Source.Y <= before.Source.Y {
		t.Fatalf("small move should smoothly recenter toward cursor: before=%+v after=%+v", before, small)
	}
	if !cam.needsSettle(980, 550, 1280, 720) {
		t.Fatal("expected needsSettle=true while camera still catching up to cursor")
	}
	// Run settle ticks for a large cursor jump and confirm both exact centering
	// inside the lens AND floating lens following toward the right/bottom side.
	var settled lensLayout
	for range 20 {
		settled = cam.ComputeLens(1400, 700, 2560, 1440, 1280, 720, 33*time.Millisecond)
	}
	if cam.needsSettle(1400, 700, 1280, 720) {
		t.Fatalf("expected camera settled on cursor, center=(%.2f,%.2f)", cam.centerX, cam.centerY)
	}
	if math.Abs(cam.centerX-1400) > 0.8 || math.Abs(cam.centerY-700) > 0.8 {
		t.Fatalf("expected cursor centered in lens at (1400,700), got (%.2f,%.2f)", cam.centerX, cam.centerY)
	}
	if settled.Dest.X <= before.Dest.X || settled.Dest.Y <= before.Dest.Y {
		t.Fatalf("expected floating lens to follow cursor position: before=%+v settled=%+v", before.Dest, settled.Dest)
	}
	srcCenterX := settled.Source.X + settled.Source.Width/2
	srcCenterY := settled.Source.Y + settled.Source.Height/2
	wantCapX := 1400.0 * (2560.0 / 1920.0)
	wantCapY := 700.0 * (1440.0 / 1080.0)
	if math.Abs(srcCenterX-wantCapX) > 2 || math.Abs(srcCenterY-wantCapY) > 2 {
		t.Fatalf("expected source crop centered on cursor (%.1f,%.1f), got (%.1f,%.1f)", wantCapX, wantCapY, srcCenterX, srcCenterY)
	}

	// 5. Corner clamping keeps source in bounds and keeps floating lens safely
	// inside frame margins while anchored toward the active corner.
	for _, corner := range []struct{ x, y float64 }{{0, 0}, {1920, 0}, {0, 1080}, {1920, 1080}} {
		c := zoomCamera{width: 1920, height: 1080}
		c.setZoom(3.0, true)
		l := c.ComputeLens(corner.x, corner.y, 2560, 1440, 1280, 720, 0)
		if l.Source.X < 0 || l.Source.Y < 0 || l.Source.X+l.Source.Width > 2560.5 || l.Source.Y+l.Source.Height > 1440.5 {
			t.Fatalf("corner %+v source out of bounds: %+v", corner, l.Source)
		}
		if l.Dest.X < 12 || l.Dest.Y < 12 || l.Dest.X+l.Dest.Width > 1268 || l.Dest.Y+l.Dest.Height > 708 {
			t.Fatalf("corner %+v dest clipped frame margin: %+v", corner, l.Dest)
		}
	}
}

func TestCaptureSizeForLens(t *testing.T) {
	// At 1x, capture equals encoder output directly.
	if w, h := captureSize(1920, 1080, 1280, 720, false); w != 1280 || h != 720 {
		t.Fatalf("1x capture = %dx%d, want 1280x720", w, h)
	}
	// When zoomed, capture upgrades to crisp Retina/2K source capped at 2560 even dims.
	w, h := captureSize(1920, 1080, 1280, 720, true)
	if w != 2560 || h != 1440 || w%2 != 0 || h%2 != 0 {
		t.Fatalf("zoomed capture = %dx%d, want 2560x1440", w, h)
	}
}

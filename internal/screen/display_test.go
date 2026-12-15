package screen

import (
	"testing"
	"time"
)

func TestDisplayForCursorAndTracker(t *testing.T) {
	displays := []displayInfo{
		{ID: 1, Bounds: rect{X: 0, Y: 0, Width: 1728, Height: 1117}},
		{ID: 2, Bounds: rect{X: 1728, Y: -100, Width: 2560, Height: 1440}},
		{ID: 3, Bounds: rect{X: -1080, Y: 0, Width: 1080, Height: 1920}}, // vertical left monitor
	}

	// Direct hit on each monitor.
	for _, tc := range []struct {
		x, y   float64
		wantID uint32
	}{
		{500, 500, 1},
		{2400, 400, 2},
		{-500, 900, 3},
		{1728, 500, 2},  // exact left edge of right monitor
		{4288, 1340, 2}, // right/bottom boundary clamps to nearest
	} {
		got, ok := displayForCursor(displays, tc.x, tc.y, 1)
		if !ok || got.ID != tc.wantID {
			t.Fatalf("cursor (%.0f,%.0f) -> (%v, %+v), want ID=%d", tc.x, tc.y, ok, got, tc.wantID)
		}
	}

	// Anti-flicker hysteresis: 1pt border graze waits 150ms, deliberate sweep switches immediately.
	var tracker displayTracker
	tracker.Reset(1)
	t0 := time.Unix(1000, 0)

	// Grazing 2pt into display 2 does not switch immediately.
	if _, switched := tracker.Update(displays, 1730, 500, t0); switched {
		t.Fatal("2pt border graze should not switch immediately")
	}
	if _, switched := tracker.Update(displays, 1730, 500, t0.Add(100*time.Millisecond)); switched {
		t.Fatal("2pt border graze should wait 150ms")
	}
	// Dwelling >= 150ms confirms the switch.
	if got, switched := tracker.Update(displays, 1730, 500, t0.Add(160*time.Millisecond)); !switched || got.ID != 2 {
		t.Fatalf("expected switch to display 2 after dwell, got switched=%v %+v", switched, got)
	}

	// Sweeping deep (>= 4pt) into vertical display 3 switches immediately.
	if got, switched := tracker.Update(displays, -200, 600, t0.Add(200*time.Millisecond)); !switched || got.ID != 3 {
		t.Fatalf("expected immediate switch to display 3, got switched=%v %+v", switched, got)
	}

	// Unplugging active display 3 immediately falls back to surviving display.
	remaining := displays[:2]
	if got, switched := tracker.Update(remaining, 1, 500, t0.Add(250*time.Millisecond)); !switched || got.ID != 1 {
		t.Fatalf("expected immediate fallback when active display disappears, got switched=%v %+v", switched, got)
	}
}

package native

import (
	"math"
	"testing"
)

func TestFlipRectAndScreenOf(t *testing.T) {
	// Real measurement from macOS 27.0.1 multi-display setup:
	// Left portrait display: 1080x1920 at X=-1080
	// Primary landscape display: 1920x1080 at X=0, Y=0
	mainHeight := 1080.0
	primary := DragGuideRect{X: 0, Y: 0, W: 1920, H: 1080}
	leftPortrait := DragGuideRect{X: -1080, Y: -840, W: 1080, H: 1920}
	screens := []DragGuideRect{primary, leftPortrait}

	t.Run("primary display window", func(t *testing.T) {
		cg := DragGuideRect{X: 400, Y: 200, W: 740, H: 616}
		got := flipRect(cg, mainHeight)
		want := DragGuideRect{X: 400, Y: 264, W: 740, H: 616}
		if got != want {
			t.Fatalf("flipRect = %+v, want %+v", got, want)
		}
		if s := screenOf(got, screens); s != primary {
			t.Fatalf("screenOf = %+v, want primary %+v", s, primary)
		}
	})

	t.Run("negative X portrait display measured window", func(t *testing.T) {
		cg := DragGuideRect{X: -1080, Y: 661, W: 740, H: 616}
		got := flipRect(cg, mainHeight)
		want := DragGuideRect{X: -1080, Y: -197, W: 740, H: 616}
		if got != want {
			t.Fatalf("flipRect = %+v, want %+v", got, want)
		}
		if s := screenOf(got, screens); s != leftPortrait {
			t.Fatalf("screenOf = %+v, want leftPortrait %+v", s, leftPortrait)
		}
	})

	t.Run("no overlap falls back to primary screen", func(t *testing.T) {
		offscreen := DragGuideRect{X: 5000, Y: 5000, W: 400, H: 300}
		if s := screenOf(offscreen, screens); s != primary {
			t.Fatalf("screenOf = %+v, want primary %+v", s, primary)
		}
	})
}

func TestMainSettingsWindowFiltering(t *testing.T) {
	windows := []DragGuideWindow{
		// Wrong layer
		{Layer: 25, Alpha: 1, Bounds: DragGuideRect{X: 0, Y: 0, W: 1200, H: 900}},
		// Hidden / zero alpha
		{Layer: 0, Alpha: 0, Bounds: DragGuideRect{X: 0, Y: 0, W: 1200, H: 900}},
		// Too narrow
		{Layer: 0, Alpha: 1, Bounds: DragGuideRect{X: 0, Y: 0, W: 320, H: 500}},
		// Too short
		{Layer: 0, Alpha: 1, Bounds: DragGuideRect{X: 0, Y: 0, W: 600, H: 240}},
		// Valid smaller sheet
		{Layer: 0, Alpha: 1, Bounds: DragGuideRect{X: 200, Y: 200, W: 400, H: 300}},
		// Valid main window (largest area)
		{Layer: 0, Alpha: 1, Bounds: DragGuideRect{X: -1080, Y: 661, W: 740, H: 616}},
	}
	got, ok := mainSettingsWindow(windows)
	if !ok {
		t.Fatal("expected valid window")
	}
	want := DragGuideRect{X: -1080, Y: 661, W: 740, H: 616}
	if got != want {
		t.Fatalf("mainSettingsWindow = %+v, want %+v", got, want)
	}

	if _, ok := mainSettingsWindow(windows[:4]); ok {
		t.Fatal("expected no valid window when all entries are filtered out")
	}
}

func TestDragGuideFrame(t *testing.T) {
	t.Run("aligned to content area and overlapping bottom by 8pt", func(t *testing.T) {
		screen := DragGuideRect{X: 0, Y: 25, W: 1920, H: 1030}
		settings := DragGuideRect{X: 400, Y: 264, W: 740, H: 616}
		got := dragGuideFrame(settings, true, screen, 126)
		// contentW = 740 - 230 = 510 (within [360, 560])
		want := DragGuideRect{
			X: 400 + 230,
			Y: 264 - 126 + 8,
			W: 510,
			H: 126,
		}
		if got != want {
			t.Fatalf("dragGuideFrame = %+v, want %+v", got, want)
		}
	})

	t.Run("width clamped to min 360 and max 560", func(t *testing.T) {
		screen := DragGuideRect{X: 0, Y: 0, W: 1920, H: 1080}
		narrow := dragGuideFrame(DragGuideRect{X: 300, Y: 300, W: 420, H: 500}, true, screen, 126)
		if narrow.W != 360 {
			t.Fatalf("narrow width = %v, want 360", narrow.W)
		}
		wide := dragGuideFrame(DragGuideRect{X: 100, Y: 300, W: 1200, H: 700}, true, screen, 126)
		if wide.W != 560 {
			t.Fatalf("wide width = %v, want 560", wide.W)
		}
		// Centered inside content area (1200-230 = 970 -> left offset (970-560)/2 = 205).
		wantWideX := 100.0 + 230.0 + 205.0
		if math.Abs(wide.X-wantWideX) > 0.001 {
			t.Fatalf("wide.X = %v, want %v", wide.X, wantWideX)
		}
	})

	t.Run("edge clamping near bottom and right on negative X screen", func(t *testing.T) {
		leftPortrait := DragGuideRect{X: -1080, Y: -840, W: 1080, H: 1920}
		settings := DragGuideRect{X: -500, Y: -800, W: 740, H: 616}
		got := dragGuideFrame(settings, true, leftPortrait, 126)
		if got.Y != leftPortrait.Y+12 {
			t.Fatalf("clamped Y = %v, want %v", got.Y, leftPortrait.Y+12)
		}
		maxRight := leftPortrait.maxX() - 12
		if got.maxX() > maxRight+0.001 {
			t.Fatalf("clamped maxX = %v exceeds %v", got.maxX(), maxRight)
		}
	})

	t.Run("negative X portrait measured window stays inside screen", func(t *testing.T) {
		leftPortrait := DragGuideRect{X: -1080, Y: -840, W: 1080, H: 1920}
		settings := flipRect(DragGuideRect{X: -1080, Y: 661, W: 740, H: 616}, 1080)
		got := dragGuideFrame(settings, true, leftPortrait, 126)
		if got.X != -850 || got.Y != -315 || got.W != 510 || got.H != 126 {
			t.Fatalf("measured frame = %+v, want {X:-850 Y:-315 W:510 H:126}", got)
		}
		if got.X < leftPortrait.X+12 || got.maxX() > leftPortrait.maxX()-12 || got.Y < leftPortrait.Y+12 || got.maxY() > leftPortrait.maxY()-12 {
			t.Fatalf("frame %+v outside screen safe bounds %+v", got, leftPortrait)
		}
	})

	t.Run("fallback centered horizontally 72pt above bottom", func(t *testing.T) {
		primary := DragGuideRect{X: 0, Y: 0, W: 1920, H: 1080}
		got := dragGuideFrame(DragGuideRect{}, false, primary, 126)
		want := DragGuideRect{
			X: (1920 - 460) / 2,
			Y: 72,
			W: 460,
			H: 126,
		}
		if got != want {
			t.Fatalf("fallback frame = %+v, want %+v", got, want)
		}
	})

	t.Run("tiny screen clamps width within margins", func(t *testing.T) {
		tiny := DragGuideRect{X: 0, Y: 0, W: 340, H: 400}
		got := dragGuideFrame(DragGuideRect{}, false, tiny, 126)
		if got.W != 316 || got.X != 12 {
			t.Fatalf("tiny screen frame = %+v, want W=316 X=12", got)
		}
	})
}

func TestDragGuideStateMachine(t *testing.T) {
	sm := NewDragGuideStateMachine(false)
	if sm.State() != DragGuideFallback {
		t.Fatalf("initial = %v, want fallback", sm.State())
	}
	if !sm.ShouldAnimateArrow() || sm.ShouldIgnoreMouse() || !sm.CanDrag() {
		t.Fatalf("unexpected fallback flags: animate=%v ignore=%v canDrag=%v",
			sm.ShouldAnimateArrow(), sm.ShouldIgnoreMouse(), sm.CanDrag())
	}

	// Dragging in fallback returns to fallback if window still missing.
	if st := sm.Transition(DragGuideEventDragStart); st != DragGuideDragging {
		t.Fatalf("after drag start = %v, want dragging", st)
	}
	if !sm.ShouldIgnoreMouse() || sm.ShouldAnimateArrow() {
		t.Fatal("dragging must ignore mouse and stop arrow animation")
	}
	if st := sm.Transition(DragGuideEventDragEnd); st != DragGuideFallback {
		t.Fatalf("after drag end without window = %v, want fallback", st)
	}

	// Window found -> pending.
	if st := sm.Transition(DragGuideEventWindowFound); st != DragGuidePending {
		t.Fatalf("after window found = %v, want pending", st)
	}

	// Window lost during drag -> returns to fallback on drag end.
	sm.Transition(DragGuideEventDragStart)
	if st := sm.Transition(DragGuideEventWindowLost); st != DragGuideDragging {
		t.Fatalf("window lost during drag = %v, want stay dragging", st)
	}
	if st := sm.Transition(DragGuideEventDragEnd); st != DragGuideFallback {
		t.Fatalf("after drag end post window lost = %v, want fallback", st)
	}

	// Window found again -> pending -> drag -> end -> pending.
	sm.Transition(DragGuideEventWindowFound)
	sm.Transition(DragGuideEventDragStart)
	if st := sm.Transition(DragGuideEventDragEnd); st != DragGuidePending {
		t.Fatalf("after drag end with window = %v, want pending", st)
	}

	// Grant is terminal.
	if st := sm.Transition(DragGuideEventGrant); st != DragGuideGranted {
		t.Fatalf("after grant = %v, want granted", st)
	}
	if sm.ShouldAnimateArrow() || sm.ShouldIgnoreMouse() || sm.CanDrag() {
		t.Fatal("granted must stop animation, restore mouse, and disable drag")
	}
	if st := sm.Transition(DragGuideEventDragStart); st != DragGuideGranted {
		t.Fatalf("grant must be terminal, got %v", st)
	}
	if st := sm.Transition(DragGuideEventWindowLost); st != DragGuideGranted {
		t.Fatalf("grant must be terminal on window lost, got %v", st)
	}
}

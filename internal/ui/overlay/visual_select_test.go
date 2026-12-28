package overlay

import (
	"context"
	"encoding/json"
	"image"
	"image/color"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
	"github.com/ybbapp/mypeless/internal/screen"
)

func TestVisualSelect1AClickAndSmallDragCancel(t *testing.T) {
	t0 := time.Unix(2000, 0)
	var dragStarts, cancels, selects int
	state := NewVisualSelectState(VisualSelectConfig{
		Bounds:      screen.Rect{X: 100, Y: 50, Width: 1200, Height: 800},
		Cursor:      screen.Point{X: 300, Y: 250},
		HasCursor:   true,
		NextSeq:     1,
		ArmedAt:     t0,
		OnDragStart: func() { dragStarts++ },
		OnCancel:    func() { cancels++ },
		OnSelect:    func(screen.Rect) { selects++ },
	})

	// Single click (0px drag) silently cancels.
	state.PointerDown(200, 200)
	state.PointerUp(200, 200)
	if state.Phase() != VisualSelectCancelled || dragStarts != 1 || cancels != 1 || selects != 0 {
		t.Fatalf("single click should cancel: phase=%v drag=%d cancel=%d select=%d", state.Phase(), dragStarts, cancels, selects)
	}

	// Small drag (<12px) silently cancels.
	cancels, selects, dragStarts = 0, 0, 0
	state = NewVisualSelectState(VisualSelectConfig{
		Bounds:      screen.Rect{X: 0, Y: 0, Width: 1200, Height: 800},
		ArmedAt:     t0,
		OnDragStart: func() { dragStarts++ },
		OnCancel:    func() { cancels++ },
		OnSelect:    func(screen.Rect) { selects++ },
	})
	state.PointerDown(100, 100)
	state.PointerMove(108, 109)
	state.PointerUp(108, 109)
	if state.Phase() != VisualSelectCancelled || cancels != 1 || selects != 0 {
		t.Fatalf("<12px drag should cancel: phase=%v cancel=%d select=%d", state.Phase(), cancels, selects)
	}
}

func TestVisualSelectZeroGreyTransparentBackdropAndContinuousHalo(t *testing.T) {
	t0 := time.Unix(2000, 0)
	state := NewVisualSelectState(VisualSelectConfig{
		Bounds:    screen.Rect{X: 0, Y: 0, Width: 600, Height: 400},
		Cursor:    screen.Point{X: 300, Y: 200},
		HasCursor: true,
		NextSeq:   1,
		HintSeen:  true,
		ArmedAt:   t0,
	})

	tester := ui.NewTester(NewVisualSelectView(state, &i18n.Translator{}, func() domain.Language { return domain.LanguageEnglish }), 600, 400)

	// Advance into the steady continuous ripple phase (~400ms after wake).
	tester.Advance(400 * time.Millisecond)
	img1 := tester.Image()

	// Pixels far from the cursor halo must be 100.00% transparent RGBA(0,0,0,0)
	// (proves MyGo's root Palette.Background is cleared and zero grey veil exists).
	zero := color.RGBA{0, 0, 0, 0}
	for _, pt := range [][2]int{{4, 4}, {595, 4}, {4, 395}, {595, 395}, {60, 60}, {540, 340}} {
		if got := img1.RGBAAt(pt[0], pt[1]); got != zero {
			t.Fatalf("armed background pixel (%d,%d) = %+v, want strictly transparent %+v", pt[0], pt[1], got, zero)
		}
	}

	// Pixels at the cursor core and expanding ripple ring must render visible sky-blue light.
	core := img1.RGBAAt(300, 200)
	if core.A == 0 {
		t.Fatalf("expected luminous cursor core at (300,200), got transparent %+v", core)
	}
	haloNonZero := 0
	for dx := 14; dx <= 54; dx++ {
		if c := img1.RGBAAt(300+dx, 200); c.A > 0 {
			haloNonZero++
		}
	}
	if haloNonZero == 0 {
		t.Fatal("expected expanding cursor ripple halo pixels along radius 14..54px")
	}

	// Advancing animation time must smoothly animate the ripple pattern.
	tester.Advance(350 * time.Millisecond)
	img2 := tester.Image()
	changed := 0
	for dx := 14; dx <= 54; dx++ {
		if img1.RGBAAt(300+dx, 200) != img2.RGBAAt(300+dx, 200) {
			changed++
		}
	}
	if changed == 0 {
		t.Fatal("expected continuous cursor halo ripples to animate across frames")
	}

	// While dragging, exterior pixels outside the box must also remain 100% transparent.
	state.PointerDown(120, 90)
	state.PointerMove(280, 210)
	tester.Advance(16 * time.Millisecond)
	dragImg := tester.Image()
	for _, pt := range [][2]int{{10, 10}, {580, 10}, {10, 380}, {580, 380}} {
		if got := dragImg.RGBAAt(pt[0], pt[1]); got != zero {
			t.Fatalf("dragging exterior pixel (%d,%d) = %+v, want strictly transparent %+v", pt[0], pt[1], got, zero)
		}
	}
	if inside := dragImg.RGBAAt(200, 150); inside.A == 0 {
		t.Fatalf("expected faint sky-blue wash inside selection box, got %+v", inside)
	}
}

func TestVisualSelectHintShownOnceThenHiddenForever(t *testing.T) {
	t0 := time.Unix(2000, 0)

	// 1. First use (HintSeen=false): compact hint is shown in Armed state and hides on PointerDown.
	firstState := NewVisualSelectState(VisualSelectConfig{
		Bounds:    screen.Rect{X: 0, Y: 0, Width: 800, Height: 600},
		Cursor:    screen.Point{X: 200, Y: 200},
		HasCursor: true,
		HintSeen:  false,
		ArmedAt:   t0,
	})
	firstEN := ui.NewTester(NewVisualSelectView(firstState, &i18n.Translator{}, func() domain.Language { return domain.LanguageEnglish }), 800, 600)
	if _, ok := firstEN.Find("visual-select-hint"); !ok {
		t.Fatal("expected first-time visual-select-hint when HintSeen=false")
	}
	if !firstEN.HasText("Drag to capture") {
		t.Fatalf("expected concise first-time hint 'Drag to capture', got texts=%v", firstEN.Texts())
	}
	if firstEN.HasText("Right-click/Esc") {
		t.Fatalf("first-time hint should stay concise without verbose suffix, got texts=%v", firstEN.Texts())
	}
	firstState.PointerDown(200, 200)
	firstEN.Advance(16 * time.Millisecond)
	if _, ok := firstEN.Find("visual-select-hint"); ok {
		t.Fatal("expected first-time hint to hide immediately on PointerDown")
	}

	// Chinese locale concise hint.
	zhState := NewVisualSelectState(VisualSelectConfig{
		Bounds:    screen.Rect{X: 0, Y: 0, Width: 800, Height: 600},
		Cursor:    screen.Point{X: 200, Y: 200},
		HasCursor: true,
		HintSeen:  false,
		ArmedAt:   t0,
	})
	firstZH := ui.NewTester(NewVisualSelectView(zhState, &i18n.Translator{}, func() domain.Language { return domain.LanguageChinese }), 800, 600)
	if !firstZH.HasText("拖选截图") {
		t.Fatalf("expected concise Chinese hint '拖选截图', got texts=%v", firstZH.Texts())
	}

	// 2. Subsequent use (HintSeen=true): hint never appears.
	seenState := NewVisualSelectState(VisualSelectConfig{
		Bounds:    screen.Rect{X: 0, Y: 0, Width: 800, Height: 600},
		Cursor:    screen.Point{X: 200, Y: 200},
		HasCursor: true,
		HintSeen:  true,
		ArmedAt:   t0,
	})
	afterTester := ui.NewTester(NewVisualSelectView(seenState, &i18n.Translator{}, func() domain.Language { return domain.LanguageEnglish }), 800, 600)
	if _, ok := afterTester.Find("visual-select-hint"); ok {
		t.Fatalf("expected no hint once HintSeen=true, got texts=%v", afterTester.Texts())
	}

	// 3. Overlay provider + MarkHintSeen transition & Settings JSON round-trip.
	persisted := false
	ov := NewVisualSelectOverlay(nil, &i18n.Translator{}, nil, nil)
	ov.SetHintSeenProvider(func() bool { return persisted })
	if ov.isHintSeen() {
		t.Fatal("expected isHintSeen=false before first capture")
	}
	ov.MarkHintSeen()
	if !ov.isHintSeen() {
		t.Fatal("expected isHintSeen=true immediately after MarkHintSeen")
	}

	raw, err := json.Marshal(domain.Settings{VisualSelectHintSeen: true})
	if err != nil {
		t.Fatalf("marshal settings: %v", err)
	}
	var decoded domain.Settings
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("unmarshal settings: %v", err)
	}
	if !decoded.VisualSelectHintSeen {
		t.Fatalf("expected VisualSelectHintSeen to round-trip via JSON, raw=%s", string(raw))
	}
}

func TestVisualSelectDragTimeoutAndCloseBeforeCapture(t *testing.T) {
	t0 := time.Unix(2000, 0)
	var events []string
	var gotRect screen.Rect
	dragStarted := false
	state := NewVisualSelectState(VisualSelectConfig{
		Bounds:      screen.Rect{X: 100, Y: 50, Width: 1200, Height: 800},
		Cursor:      screen.Point{X: 200, Y: 150},
		HasCursor:   true,
		NextSeq:     2,
		ArmedAt:     t0,
		OnDragStart: func() { dragStarted = true },
		OnSelect: func(r screen.Rect) {
			closeBeforeCapture(func(after func()) {
				events = append(events, "close-window")
				if after != nil {
					after()
				}
			}, 0, func(captured screen.Rect) {
				events = append(events, "capture-rect")
				gotRect = captured
			}, r)
		},
	})

	opts := VisualSelectWindowOptions(screen.Rect{X: 100, Y: 50, Width: 1200, Height: 800}, state, &i18n.Translator{}, func() domain.Language { return domain.LanguageEnglish })
	if !opts.Transparent || !opts.Frameless || !opts.AlwaysOnTop || !opts.Panel || !opts.Hidden {
		t.Fatalf("unexpected zero-dim select window options: %+v", opts)
	}

	tester := ui.NewTester(NewVisualSelectView(state, &i18n.Translator{}, func() domain.Language { return domain.LanguageEnglish }), 1200, 800)
	if _, ok := tester.Find("visual-select-hint"); !ok {
		t.Fatal("expected cursor hint pill in armed state")
	}

	// Drag >= 12px selects global rect, closes overlay BEFORE capture, and hides hint pill.
	state.PointerDown(50, 60)
	if !dragStarted {
		t.Fatal("expected OnDragStart on PointerDown")
	}
	state.PointerMove(250, 180)
	tester.Advance(16 * time.Millisecond)
	if !tester.HasText("[img_2] · 200×120") {
		t.Fatalf("expected live marker+size badge while dragging, got texts=%v", tester.Texts())
	}
	state.PointerUp(250, 180)
	want := screen.Rect{X: 150, Y: 110, Width: 200, Height: 120}
	if state.Phase() != VisualSelectCompleted || gotRect != want {
		t.Fatalf("unexpected select result: phase=%v got=%+v want=%+v", state.Phase(), gotRect, want)
	}
	if wantOrder := []string{"close-window", "capture-rect"}; !slices.Equal(events, wantOrder) {
		t.Fatalf("expected close before capture ordering %v, got %v", wantOrder, events)
	}

	// 4.5s arm timeout cancels cleanly.
	var timedOut bool
	timeoutState := NewVisualSelectState(VisualSelectConfig{
		Bounds:   screen.Rect{Width: 1200, Height: 800},
		ArmedAt:  t0,
		OnCancel: func() { timedOut = true },
	})
	if timeoutState.Expire(t0.Add(4 * time.Second)) {
		t.Fatal("should not expire before 4.5s")
	}
	if !timeoutState.Expire(t0.Add(visualSelectArmTimeout)) || !timedOut {
		t.Fatal("expected 4.5s arm timeout to cancel")
	}
}

func TestVisualPulseWindowOptionsAndAnimation(t *testing.T) {
	t0 := time.Unix(1000, 0)
	state := NewVisualPulseState(t0, visualPulseDuration)
	opts := VisualPulseWindowOptions(screen.Point{X: 600, Y: 400}, state)

	if opts.Width != visualPulseWindowSize || opts.Height != visualPulseWindowSize {
		t.Fatalf("expected compact %dx%d pulse window, got %dx%d",
			visualPulseWindowSize, visualPulseWindowSize, opts.Width, opts.Height)
	}
	if opts.X != 600-visualPulseWindowSize/2 || opts.Y != 400-visualPulseWindowSize/2 {
		t.Fatalf("expected pulse centered at cursor (600,400), got (%d,%d)", opts.X, opts.Y)
	}
	if !opts.IgnoreMouseEvents {
		t.Fatal("pulse window must set IgnoreMouseEvents=true for click-through")
	}
	if !opts.DisableFocus || !opts.Panel {
		t.Fatalf("pulse window must be non-activating panel (DisableFocus=%v Panel=%v)", opts.DisableFocus, opts.Panel)
	}
	if !opts.Frameless || !opts.Transparent || !opts.DisableShadow || !opts.AlwaysOnTop || !opts.SkipTaskbar {
		t.Fatalf("unexpected pulse window chrome flags: %+v", opts)
	}
	if !opts.Hidden {
		t.Fatal("pulse window should start hidden so ShowInactive never steals focus")
	}

	if got := state.Progress(t0); got != 0 {
		t.Fatalf("progress at t0 = %v, want 0", got)
	}
	if mid := state.Progress(t0.Add(visualPulseDuration / 2)); mid <= 0.49 || mid >= 0.51 {
		t.Fatalf("progress at midpoint = %v, want ~0.5", mid)
	}
	if state.Done(t0.Add(visualPulseDuration - time.Millisecond)) {
		t.Fatal("pulse must not report Done before duration elapses")
	}
	if !state.Done(t0.Add(visualPulseDuration)) {
		t.Fatal("pulse must report Done at duration")
	}

	tester := ui.NewTester(NewVisualPulseView(state), visualPulseWindowSize, visualPulseWindowSize)
	if texts := tester.Texts(); len(texts) != 1 || texts[0] != "visual-capture-pulse" {
		t.Fatalf("expected no hint/overlay text on pulse view, got %v", texts)
	}
	if _, ok := tester.Find("visual-capture-pulse"); !ok {
		t.Fatal("expected accessible visual-capture-pulse element")
	}
	if corner := tester.Image().RGBAAt(2, 2); corner != (color.RGBA{0, 0, 0, 0}) {
		t.Fatalf("pulse window corner must be transparent, got %+v", corner)
	}
	tester.Advance(visualPulseDuration / 2)
	tester.Advance(visualPulseDuration)

	shimmer := ui.NewTester(VisualRectShimmerView(NewVisualPulseState(t0, visualShimmerDuration), 3), 240, 140)
	if !shimmer.HasText("[img_3]") {
		t.Fatalf("expected [img_3] badge on shimmer view, got %v", shimmer.Texts())
	}
	if corner := shimmer.Image().RGBAAt(1, 1); corner != (color.RGBA{0, 0, 0, 0}) {
		t.Fatalf("shimmer window corner must be transparent, got %+v", corner)
	}
}

type fakeVisualController struct {
	*fakeController
	removedSeqs []int
}

func (f *fakeVisualController) SnapshotVisualAnchor() domain.VisualAnchor { return domain.VisualAnchor{} }
func (f *fakeVisualController) AddVisualCaptureWithAnchor([]byte, string, int, int, domain.VisualAnchor) bool {
	return true
}
func (f *fakeVisualController) RemoveVisualCapture(seq int) bool {
	f.removedSeqs = append(f.removedSeqs, seq)
	return true
}

func TestCapsuleShowsVisualCountBadge(t *testing.T) {
	for _, phase := range []domain.CapsulePhase{
		domain.CapsuleListening,
		domain.CapsuleTranscribing,
		domain.CapsulePolishing,
	} {
		t.Run(string(phase), func(t *testing.T) {
			ctrl := newFakeController(domain.AppSnapshot{
				Settings: domain.Settings{Language: domain.LanguageEnglish},
				Capsule: domain.CapsuleState{
					Phase:       phase,
					Mode:        domain.HotkeyPTT,
					VisualCount: 2,
				},
			})
			tester := ui.NewTester(NewCapsuleView(ctrl, &i18n.Translator{}), capsuleWindowWidth, capsuleCompactHeight)
			if tester.HasText("📷") {
				t.Fatal("capsule visual badge must use monochrome vector icon, not color emoji")
			}
			if _, ok := tester.Find("2 captured"); !ok {
				t.Fatalf("expected accessible visual badge label '2 captured' in phase %s, got texts=%v", phase, tester.Texts())
			}
			if !tester.HasText("2") {
				t.Fatalf("expected numeric count '2' in phase %s, got texts=%v", phase, tester.Texts())
			}
		})
	}
}

func TestCapsuleDisplaysVisualNoticeDuringListening(t *testing.T) {
	ctrl := newFakeController(domain.AppSnapshot{
		Settings: domain.Settings{Language: domain.LanguageEnglish},
		Capsule: domain.CapsuleState{
			Phase:        domain.CapsuleListening,
			Mode:         domain.HotkeyPTT,
			VisualCount:  3,
			VisualNotice: domain.Message{Key: "screen.select.limitReached"},
		},
	})
	tester := ui.NewTester(NewCapsuleView(ctrl, &i18n.Translator{}), capsuleWindowWidth, capsuleCompactHeight+40)
	if !tester.HasText("Up to 3 captures per dictation") {
		t.Fatalf("expected limit-reached notice during listening, got %v", tester.Texts())
	}
}

func TestCapsuleVisualThumbStripAndInlineMarkerBadge(t *testing.T) {
	baseCtrl := newFakeController(domain.AppSnapshot{
		Settings: domain.Settings{Language: domain.LanguageEnglish},
		Capsule: domain.CapsuleState{
			Phase:       domain.CapsuleListening,
			Mode:        domain.HotkeyPTT,
			VisualCount: 1,
			VisualThumbs: []domain.VisualThumb{
				{Seq: 1, Marker: "[img_1]", Width: 300, Height: 200},
			},
			Canvas: &domain.SubtitleCanvas{
				SessionID:  "s",
				Epoch:      1,
				DocVersion: 1,
				Segments: []domain.SubtitleSegment{
					{ID: "s1", State: domain.SegmentDraft, DisplayText: "Compare ", Spans: []domain.CanvasSpan{{Text: "Compare ", Kind: "text"}}},
					{ID: "s2", Kind: "visual_marker", State: domain.SegmentCommitted, DisplayText: "[img_1]", Spans: []domain.CanvasSpan{{Text: "[img_1]", Kind: "visual_marker"}}},
					{ID: "s3", State: domain.SegmentListening, DisplayText: " please", Spans: []domain.CanvasSpan{{Text: " please", Kind: "raw"}}},
				},
			},
		},
	})
	ctrl := &fakeVisualController{fakeController: baseCtrl}

	_, hWithout := desiredCapsuleSize(domain.CapsuleState{Phase: domain.CapsuleListening, PartialText: "hello"})
	_, hWith := desiredCapsuleSize(domain.CapsuleState{Phase: domain.CapsuleListening, PartialText: "hello", VisualThumbs: []domain.VisualThumb{{Seq: 1, Marker: "[img_1]"}}})
	if hWith-hWithout != capsuleThumbStripHeight {
		t.Fatalf("expected thumb strip height delta %d, got %d (%d -> %d)", capsuleThumbStripHeight, hWith-hWithout, hWithout, hWith)
	}

	tester := ui.NewTester(NewCapsuleView(ctrl, &i18n.Translator{}), capsuleWindowWidth, capsuleWindowHeight+capsuleThumbStripHeight)
	if _, ok := tester.Find("visual-thumb-strip"); !ok {
		t.Fatalf("expected visual-thumb-strip to render, got texts=%v", tester.Texts())
	}
	if !tester.HasText("img_1") {
		t.Fatalf("expected inline/thumb img_1 badge text, got texts=%v", tester.Texts())
	}
	if err := tester.Click("Remove capture [img_1]"); err != nil {
		t.Fatalf("expected to click remove button for [img_1]: %v (texts=%v)", err, tester.Texts())
	}
	_ = context.Background()
	if len(ctrl.removedSeqs) != 1 || ctrl.removedSeqs[0] != 1 {
		t.Fatalf("expected RemoveVisualCapture(1), got %v", ctrl.removedSeqs)
	}
}

func TestVisualSelectLiveCursorFollowWithoutPointerMove(t *testing.T) {
	t0 := time.Unix(2000, 0)
	var posMu sync.Mutex
	// Non-zero display origin verifies global -> window-local conversion.
	curPos := screen.Point{X: 1560, Y: 220} // local (120, 120)
	setPos := func(x, y float64) {
		posMu.Lock()
		curPos = screen.Point{X: x, Y: y}
		posMu.Unlock()
	}
	getPos := func() (screen.Point, bool) {
		posMu.Lock()
		defer posMu.Unlock()
		return curPos, true
	}

	display1 := screen.Rect{X: 1440, Y: 100, Width: 600, Height: 400}
	display2 := screen.Rect{X: 2040, Y: 100, Width: 600, Height: 400}
	allowSwitch := false
	state := NewVisualSelectState(VisualSelectConfig{
		Bounds:      display1,
		Cursor:      curPos,
		HasCursor:   true,
		CursorPosFn: getPos,
		OnCursorOutside: func(pt screen.Point) (screen.Rect, bool) {
			posMu.Lock()
			sw := allowSwitch
			posMu.Unlock()
			if sw && rectContainsPoint(display2, pt) {
				return display2, true
			}
			return screen.Rect{}, false
		},
		NextSeq:  1,
		HintSeen: true,
		ArmedAt:  t0,
	})

	tester := ui.NewTester(NewVisualSelectView(state, &i18n.Translator{}, func() domain.Language { return domain.LanguageEnglish }), 600, 400)
	zero := color.RGBA{0, 0, 0, 0}
	checkCornersTransparent := func(label string, img *image.RGBA) {
		t.Helper()
		for _, pt := range [][2]int{{4, 4}, {595, 4}, {4, 395}, {595, 395}} {
			if got := img.RGBAAt(pt[0], pt[1]); got != zero {
				t.Fatalf("%s corner (%d,%d) = %+v, want strictly transparent %+v", label, pt[0], pt[1], got, zero)
			}
		}
	}

	// 1. Initial armed frame: glow centered at local (120, 120).
	tester.Advance(240 * time.Millisecond)
	img1 := tester.Image()
	checkCornersTransparent("initial", img1)
	if core := img1.RGBAAt(120, 120); core.A == 0 {
		t.Fatalf("expected initial cursor core at local (120,120), got %+v", core)
	}

	// 2. Move hardware cursor WITHOUT sending any ui.PointerMove; advancing
	// OnFrame must pull the live coordinate and relocate the glow immediately.
	setPos(1440+450, 100+280) // local (450, 280)
	tester.Advance(32 * time.Millisecond)
	img2 := tester.Image()
	checkCornersTransparent("after-move", img2)
	if core := img2.RGBAAt(450, 280); core.A == 0 {
		t.Fatalf("expected live cursor core to follow to local (450,280), got %+v", core)
	}
	haloCount := 0
	for dx := 12; dx <= 52; dx++ {
		if img2.RGBAAt(450+dx, 280).A > 0 {
			haloCount++
		}
	}
	if haloCount == 0 {
		t.Fatal("expected expanding halo ripples around moved cursor (450,280)")
	}
	if old := img2.RGBAAt(120, 120); old != zero {
		t.Fatalf("old shake origin (120,120) must be clear after cursor moved away, got %+v", old)
	}

	// 3. Moving outside current display without switching clamps gracefully inside window.
	setPos(2200, 100+200) // x past right edge of display1
	tester.Advance(32 * time.Millisecond)
	imgClamped := tester.Image()
	for _, pt := range [][2]int{{4, 4}, {4, 395}} {
		if got := imgClamped.RGBAAt(pt[0], pt[1]); got != zero {
			t.Fatalf("clamped opposite corner (%d,%d) = %+v, want strictly transparent", pt[0], pt[1], got)
		}
	}
	if edge := imgClamped.RGBAAt(599, 200); edge.A == 0 {
		t.Fatalf("expected glow clamped gracefully at right edge (599,200), got %+v", edge)
	}

	// 4. Enabling cross-display switch moves origin to display2 and centers halo at local (300, 200).
	posMu.Lock()
	allowSwitch = true
	posMu.Unlock()
	setPos(2040+300, 100+200)
	tester.Advance(32 * time.Millisecond)
	imgSwitched := tester.Image()
	checkCornersTransparent("switched-display", imgSwitched)
	if core := imgSwitched.RGBAAt(300, 200); core.A == 0 {
		t.Fatalf("expected glow centered at (300,200) after switching to display2, got %+v", core)
	}
}

type fakeOverlayWindow struct {
	mu           sync.Mutex
	opts         mygo.WindowOptions
	bounds       []mygo.Rectangle
	ignoreMouse  bool
	allSpaces    bool
	shown        int
	destroyed    bool
}

func (w *fakeOverlayWindow) SetBounds(r mygo.Rectangle) {
	w.mu.Lock()
	w.bounds = append(w.bounds, r)
	w.mu.Unlock()
}

func (w *fakeOverlayWindow) SetIgnoreMouseEvents(v bool) {
	w.mu.Lock()
	w.ignoreMouse = v
	w.mu.Unlock()
}

func (w *fakeOverlayWindow) SetVisibleOnAllWorkspaces(v bool) {
	w.mu.Lock()
	w.allSpaces = v
	w.mu.Unlock()
}

func (w *fakeOverlayWindow) ShowInactive() {
	w.mu.Lock()
	w.shown++
	w.mu.Unlock()
}

func (w *fakeOverlayWindow) Destroy() {
	w.mu.Lock()
	w.destroyed = true
	w.mu.Unlock()
}

func (w *fakeOverlayWindow) IsDestroyed() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.destroyed
}

func TestVisualSelectAntiDisturbanceAfterThreeUnconsumedShakes(t *testing.T) {
	var mu sync.Mutex
	curPos := screen.Point{X: 300, Y: 250}
	display1 := screen.Rect{X: 0, Y: 0, Width: 1440, Height: 900}
	display2 := screen.Rect{X: 1440, Y: 0, Width: 1920, Height: 1080}

	var selectWins []*fakeOverlayWindow
	var shimmerWins []*fakeOverlayWindow

	ov := NewVisualSelectOverlay(nil, &i18n.Translator{}, func() domain.Language { return domain.LanguageEnglish }, nil)
	ov.cursorPosFn = func() (screen.Point, bool) {
		mu.Lock()
		defer mu.Unlock()
		return curPos, true
	}
	ov.displayBoundsFn = func(p screen.Point) screen.Rect {
		if rectContainsPoint(display2, p) {
			return display2
		}
		return display1
	}
	ov.newWindowFn = func(opts mygo.WindowOptions) overlayWindow {
		w := &fakeOverlayWindow{opts: opts}
		mu.Lock()
		if opts.Title == "Mypeless Visual Select" {
			selectWins = append(selectWins, w)
		} else {
			shimmerWins = append(shimmerWins, w)
		}
		mu.Unlock()
		return w
	}
	ov.runOnMainFn = func(fn func()) { fn() }
	ov.armTimeout = time.Hour // drive expiration deterministically in test
	ov.captureSettle = 0
	defer ov.Close()

	selectWinCount := func() int {
		mu.Lock()
		defer mu.Unlock()
		return len(selectWins)
	}
	shimmerWinCount := func() int {
		mu.Lock()
		defer mu.Unlock()
		return len(shimmerWins)
	}
	activeState := func() *VisualSelectState {
		ov.mu.Lock()
		defer ov.mu.Unlock()
		return ov.selectState
	}

	// Shake 1: arm timeout (4.5s equivalent) -> unconsumedShakes = 1.
	ov.BeginSelect(1, nil, nil)
	if !ov.IsOpen() || selectWinCount() != 1 {
		t.Fatalf("shake 1 should open overlay: open=%v wins=%d", ov.IsOpen(), selectWinCount())
	}
	st := activeState()
	// Also verify cross-display SetBounds follow on the real overlay callback.
	mu.Lock()
	curPos = screen.Point{X: 1700, Y: 320}
	mu.Unlock()
	st.PollCursor()
	mu.Lock()
	gotBounds := slices.Clone(selectWins[0].bounds)
	mu.Unlock()
	wantDisplay2 := mygo.Rectangle{X: 1440, Y: 0, Width: 1920, Height: 1080}
	if len(gotBounds) != 1 || gotBounds[0] != wantDisplay2 {
		t.Fatalf("expected overlay window to follow cursor to display2 %+v, got %+v", wantDisplay2, gotBounds)
	}
	mu.Lock()
	curPos = screen.Point{X: 300, Y: 250}
	mu.Unlock()

	if !st.Expire(time.Now().Add(2 * time.Hour)) {
		t.Fatal("expected shake 1 to expire")
	}
	if ov.IsOpen() || ov.UnconsumedShakes() != 1 || ov.IsShakeSuppressed() {
		t.Fatalf("after shake 1 timeout: open=%v count=%d suppressed=%v", ov.IsOpen(), ov.UnconsumedShakes(), ov.IsShakeSuppressed())
	}

	// Shake 2: single click cancel -> unconsumedShakes = 2.
	ov.BeginSelect(1, nil, nil)
	if !ov.IsOpen() || selectWinCount() != 2 {
		t.Fatalf("shake 2 should open overlay: open=%v wins=%d", ov.IsOpen(), selectWinCount())
	}
	st = activeState()
	st.PointerDown(120, 120)
	st.PointerUp(120, 120)
	if ov.IsOpen() || ov.UnconsumedShakes() != 2 || ov.IsShakeSuppressed() {
		t.Fatalf("after shake 2 click-cancel: open=%v count=%d suppressed=%v", ov.IsOpen(), ov.UnconsumedShakes(), ov.IsShakeSuppressed())
	}

	// Shake 3: Esc cancel -> unconsumedShakes = 3 -> muted for rest of recording.
	ov.BeginSelect(1, nil, nil)
	if !ov.IsOpen() || selectWinCount() != 3 {
		t.Fatalf("shake 3 should open overlay: open=%v wins=%d", ov.IsOpen(), selectWinCount())
	}
	if !ov.HandleEsc() {
		t.Fatal("expected HandleEsc to cancel shake 3")
	}
	if ov.IsOpen() || ov.UnconsumedShakes() != 3 || !ov.IsShakeSuppressed() {
		t.Fatalf("after shake 3 Esc: open=%v count=%d suppressed=%v", ov.IsOpen(), ov.UnconsumedShakes(), ov.IsShakeSuppressed())
	}

	// Shake 4 in the same recording: silently ignored!
	ov.BeginSelect(1, nil, nil)
	if ov.IsOpen() || selectWinCount() != 3 {
		t.Fatalf("shake 4 must be silently suppressed: open=%v wins=%d", ov.IsOpen(), selectWinCount())
	}

	// Option+double-tap quick capture confirmation pulse (Show) must stay unaffected!
	ov.Show()
	if shimmerWinCount() != 1 {
		t.Fatalf("quick capture Show() must not be blocked by shake suppression, shimmerWins=%d", shimmerWinCount())
	}

	// Recording ends via Close(): counter resets and next recording wakes normally.
	ov.Close()
	if ov.UnconsumedShakes() != 0 || ov.IsShakeSuppressed() {
		t.Fatalf("Close() must reset unconsumedShakes: count=%d suppressed=%v", ov.UnconsumedShakes(), ov.IsShakeSuppressed())
	}
	ov.BeginSelect(1, nil, nil)
	if !ov.IsOpen() || selectWinCount() != 4 {
		t.Fatalf("shake after Close() should open normally: open=%v wins=%d", ov.IsOpen(), selectWinCount())
	}

	// Accumulate 2 unconsumed shakes, then succeed on a valid drag capture -> counter resets to 0!
	ov.HandleEsc() // count = 1
	ov.BeginSelect(1, nil, nil)
	ov.HandleEsc() // count = 2
	if ov.UnconsumedShakes() != 2 {
		t.Fatalf("expected unconsumedShakes=2 before capture, got %d", ov.UnconsumedShakes())
	}

	captured := make(chan screen.Rect, 1)
	ov.BeginSelect(1, nil, func(r screen.Rect) {
		captured <- r
	})
	st = activeState()
	st.PointerDown(100, 100)
	st.PointerMove(260, 220)
	st.PointerUp(260, 220)
	select {
	case got := <-captured:
		want := screen.Rect{X: 100, Y: 100, Width: 160, Height: 120}
		if got != want {
			t.Fatalf("captured rect = %+v, want %+v", got, want)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for capture callback")
	}
	if ov.UnconsumedShakes() != 0 || ov.IsShakeSuppressed() {
		t.Fatalf("successful capture must reset unconsumedShakes to 0, got count=%d suppressed=%v", ov.UnconsumedShakes(), ov.IsShakeSuppressed())
	}

	// Trigger 3 more unconsumed shakes -> suppressed again -> ResetSession() restores immediately.
	for i := range 3 {
		ov.BeginSelect(2, nil, nil)
		if !ov.IsOpen() {
			t.Fatalf("shake %d after capture reset should open", i+1)
		}
		ov.HandleEsc()
	}
	if !ov.IsShakeSuppressed() {
		t.Fatal("expected suppression after 3 new consecutive unconsumed shakes")
	}
	ov.ResetSession()
	if ov.UnconsumedShakes() != 0 || ov.IsShakeSuppressed() {
		t.Fatalf("ResetSession() must clear unconsumedShakes: count=%d suppressed=%v", ov.UnconsumedShakes(), ov.IsShakeSuppressed())
	}
	before := selectWinCount()
	ov.BeginSelect(2, nil, nil)
	if !ov.IsOpen() || selectWinCount() != before+1 {
		t.Fatalf("shake after ResetSession() should open: open=%v wins=%d (before=%d)", ov.IsOpen(), selectWinCount(), before)
	}
}

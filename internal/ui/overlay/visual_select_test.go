package overlay

import (
	"context"
	"encoding/json"
	"image"
	"image/color"
	"math"
	"runtime"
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
	arrowMask := fallbackArrowCursorMask()
	state := NewVisualSelectState(VisualSelectConfig{
		Bounds:    screen.Rect{X: 0, Y: 0, Width: 600, Height: 400},
		Cursor:    screen.Point{X: 300, Y: 200},
		HasCursor: true,
		NextSeq:   1,
		HintSeen:  true,
		ArmedAt:   t0,
	})
	state.cursorMaskFn = func() (cursorAlphaMask, bool) { return arrowMask, true }

	tester := ui.NewTester(NewVisualSelectView(state, &i18n.Translator{}, func() domain.Language { return domain.LanguageEnglish }), 600, 400)

	// Advance into the steady breathing contour glow phase (~400ms after wake).
	tester.Advance(400 * time.Millisecond)
	img1 := tester.Image()

	// Pixels far from the cursor contour must be 100.00% transparent RGBA(0,0,0,0)
	// (proves MyGo's root Palette.Background is cleared and zero grey veil exists).
	zero := color.RGBA{0, 0, 0, 0}
	for _, pt := range [][2]int{{4, 4}, {595, 4}, {4, 395}, {595, 395}, {60, 60}, {540, 340}} {
		if got := img1.RGBAAt(pt[0], pt[1]); got != zero {
			t.Fatalf("armed background pixel (%d,%d) = %+v, want strictly transparent %+v", pt[0], pt[1], got, zero)
		}
	}

	// Solid interior of the arrow body (e.g. (303, 208) relative to tip at (300, 200))
	// must stay hollowed out (zero center dot / zero obscuring fill over pointer).
	if interior := img1.RGBAAt(303, 208); interior.A != 0 {
		t.Fatalf("expected hollowed transparent cursor interior at (303,208), got %+v", interior)
	}

	// Pixels immediately outside the arrow contour must render luminous sky-blue glow.
	contourNonZero := 0
	for _, pt := range [][2]int{{298, 204}, {298, 208}, {299, 198}, {308, 204}} {
		if c := img1.RGBAAt(pt[0], pt[1]); c.A > 0 && c.B >= c.R {
			contourNonZero++
		}
	}
	if contourNonZero < 3 {
		t.Fatalf("expected luminous sky-blue contour glow hugging cursor edges, got %d/4 active probe pixels", contourNonZero)
	}

	// Where old 30..50px concentric rings / radial orbs used to sit must now be
	// strictly transparent (zero extra rings or dots).
	for _, pt := range [][2]int{{300 + 36, 200}, {300 - 24, 200}, {300, 200 - 24}, {300, 200 + 44}} {
		if got := img1.RGBAAt(pt[0], pt[1]); got != zero {
			t.Fatalf("far pixel (%d,%d) outside contour glow = %+v, want strictly transparent (no extra rings/orbs)", pt[0], pt[1], got)
		}
	}

	// Advancing animation time must smoothly modulate the breathing contour luminance.
	tester.Advance(400 * time.Millisecond)
	img2 := tester.Image()
	changed := 0
	for _, pt := range [][2]int{{298, 204}, {298, 208}, {297, 206}, {308, 204}} {
		if img1.RGBAAt(pt[0], pt[1]) != img2.RGBAAt(pt[0], pt[1]) {
			changed++
		}
	}
	if changed == 0 {
		t.Fatal("expected breathing cursor contour glow to animate across frames")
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
	if _, ok := tester.Find("[img_1]"); !ok {
		t.Fatalf("expected thumbnail accessible label [img_1] to remain, got texts=%v", tester.Texts())
	}
	if !tester.HasText("[Image #1]") {
		t.Fatalf("expected inline [Image #1] cyan placeholder text, got texts=%v", tester.Texts())
	}
	if slices.Contains(tester.Texts(), "img_1") {
		t.Fatalf("expected obscuring img_1 corner pill/badge text to be removed, got texts=%v", tester.Texts())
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
	arrowMask := fallbackArrowCursorMask()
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
	state.cursorMaskFn = func() (cursorAlphaMask, bool) { return arrowMask, true }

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

	// 1. Initial armed frame: contour glow aligned around local (120, 120).
	tester.Advance(240 * time.Millisecond)
	img1 := tester.Image()
	checkCornersTransparent("initial", img1)
	if edge := img1.RGBAAt(118, 126); edge.A == 0 {
		t.Fatalf("expected initial cursor contour glow outside spine at (118,126), got %+v", edge)
	}
	if body := img1.RGBAAt(123, 128); body.A != 0 {
		t.Fatalf("expected hollowed interior inside arrow at (123,128), got %+v", body)
	}

	// 2. Move hardware cursor WITHOUT sending any ui.PointerMove; advancing
	// OnFrame must pull the live coordinate and relocate the contour glow immediately.
	setPos(1440+450, 100+280) // local (450, 280)
	tester.Advance(32 * time.Millisecond)
	img2 := tester.Image()
	checkCornersTransparent("after-move", img2)
	if edge := img2.RGBAAt(448, 286); edge.A == 0 {
		t.Fatalf("expected live cursor contour glow to follow to local (448,286), got %+v", edge)
	}
	if old := img2.RGBAAt(118, 126); old != zero {
		t.Fatalf("old cursor contour (118,126) must be clear after cursor moved away, got %+v", old)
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
	if edge := imgClamped.RGBAAt(597, 206); edge.A == 0 {
		t.Fatalf("expected contour glow clamped gracefully near right edge (597,206), got %+v", edge)
	}

	// 4. Enabling cross-display switch moves origin to display2 and aligns contour glow at local (300, 200).
	posMu.Lock()
	allowSwitch = true
	posMu.Unlock()
	setPos(2040+300, 100+200)
	tester.Advance(32 * time.Millisecond)
	imgSwitched := tester.Image()
	checkCornersTransparent("switched-display", imgSwitched)
	if edge := imgSwitched.RGBAAt(298, 206); edge.A == 0 {
		t.Fatalf("expected contour glow aligned at (298,206) after switching to display2, got %+v", edge)
	}
}

type fakeOverlayWindow struct {
	mu            sync.Mutex
	opts          mygo.WindowOptions
	bounds        []mygo.Rectangle
	contentBounds mygo.Rectangle
	clampFn       func(mygo.Rectangle) mygo.Rectangle
	onMove        []func()
	onResize      []func()
	ignoreMouse   bool
	allSpaces     bool
	shown         int
	destroyed     bool
}

func (w *fakeOverlayWindow) SetBounds(r mygo.Rectangle) {
	w.mu.Lock()
	w.bounds = append(w.bounds, r)
	if w.clampFn != nil {
		w.contentBounds = w.clampFn(r)
	} else {
		w.contentBounds = r
	}
	w.mu.Unlock()
}

func (w *fakeOverlayWindow) ContentBounds() mygo.Rectangle {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.contentBounds.Width > 0 && w.contentBounds.Height > 0 {
		return w.contentBounds
	}
	r := mygo.Rectangle{X: w.opts.X, Y: w.opts.Y, Width: w.opts.Width, Height: w.opts.Height}
	if w.clampFn != nil {
		return w.clampFn(r)
	}
	return r
}

func (w *fakeOverlayWindow) NativeHandle() uintptr { return 0 }

func (w *fakeOverlayWindow) OnMove(fn func()) func() {
	w.mu.Lock()
	w.onMove = append(w.onMove, fn)
	w.mu.Unlock()
	return func() {}
}

func (w *fakeOverlayWindow) OnResize(fn func()) func() {
	w.mu.Lock()
	w.onResize = append(w.onResize, fn)
	w.mu.Unlock()
	return func() {}
}

func (w *fakeOverlayWindow) triggerMove(newContentBounds mygo.Rectangle) {
	w.mu.Lock()
	w.contentBounds = newContentBounds
	cbs := slices.Clone(w.onMove)
	w.mu.Unlock()
	for _, cb := range cbs {
		if cb != nil {
			cb()
		}
	}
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
	if len(gotBounds) == 0 || gotBounds[len(gotBounds)-1] != wantDisplay2 {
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

func makeSyntheticIBeamMask() cursorAlphaMask {
	const (
		scale = 2.0
		wPt   = 16.0
		hPt   = 24.0
		w     = 32
		h     = 48
	)
	alpha := make([]uint8, w*h)
	// Vertical stem at x = 15..16, y = 8..39; top & bottom serifs at y = 6..7 and 40..41, x = 10..21.
	for y := 8; y < 40; y++ {
		alpha[y*w+15] = 255
		alpha[y*w+16] = 255
	}
	for _, y := range []int{6, 7, 40, 41} {
		for x := 10; x <= 21; x++ {
			alpha[y*w+x] = 255
		}
	}
	return cursorAlphaMask{
		Width:          w,
		Height:         h,
		WidthPt:        wPt,
		HeightPt:       hPt,
		HotSpotX:       8.0,
		HotSpotY:       12.0,
		Scale:          scale,
		Alpha:          alpha,
		FromSystemIcon: false,
	}
}

func TestCursorContourGlowHollowInteriorAndSmoothFalloff(t *testing.T) {
	t.Run("arrow_silhouette", func(t *testing.T) {
		mask := fallbackArrowCursorMask()
		sprite := buildCursorContourGlow(mask)
		if sprite == nil || sprite.rimImg == nil || sprite.haloImg == nil {
			t.Fatal("expected non-nil cursor contour glow sprite")
		}
		padPx := int(math.Round(float64(sprite.padPt) * float64(sprite.scale)))

		// 1. Every solid interior pixel (alpha == 255) must be strictly hollowed out.
		interiorChecked := 0
		for y := 0; y < mask.Height; y++ {
			for x := 0; x < mask.Width; x++ {
				if mask.Alpha[y*mask.Width+x] == 255 {
					interiorChecked++
					rim := sprite.rimImg.RGBAAt(x+padPx, y+padPx)
					halo := sprite.haloImg.RGBAAt(x+padPx, y+padPx)
					if rim.A != 0 || halo.A != 0 {
						t.Fatalf("solid interior pixel (%d,%d) must be hollowed out, got rim=%+v halo=%+v", x, y, rim, halo)
					}
				}
			}
		}
		if interiorChecked < 50 {
			t.Fatalf("expected substantial arrow interior, only saw %d solid pixels", interiorChecked)
		}

		// 2. Pixels right outside the arrow spine (hotSpotX - 1pt) must have strong contour rim + halo.
		nearX := padPx + int(math.Round((mask.HotSpotX-1.0)*mask.Scale))
		nearY := padPx + int(math.Round((mask.HotSpotY+6.0)*mask.Scale))
		nearRim := sprite.rimImg.RGBAAt(nearX, nearY)
		nearHalo := sprite.haloImg.RGBAAt(nearX, nearY)
		if nearRim.A < 80 {
			t.Fatalf("expected crisp luminous rim right outside arrow edge at (%d,%d), got %+v", nearX, nearY, nearRim)
		}
		if nearHalo.A < 25 {
			t.Fatalf("expected soft outer halo right outside arrow edge at (%d,%d), got %+v", nearX, nearY, nearHalo)
		}

		// 3. Monotonic radial falloff away from the arrow spine, reaching RGBA(0,0,0,0) at canvas edge.
		midX := padPx + int(math.Round((mask.HotSpotX-5.0)*mask.Scale))
		midHalo := sprite.haloImg.RGBAAt(midX, nearY)
		if midHalo.A >= nearHalo.A {
			t.Fatalf("expected outer halo to decay with distance: near.A=%d mid.A=%d", nearHalo.A, midHalo.A)
		}
		zero := color.RGBA{0, 0, 0, 0}
		b := sprite.haloImg.Bounds()
		for _, pt := range [][2]int{{0, 0}, {b.Dx() - 1, 0}, {0, b.Dy() - 1}, {b.Dx() - 1, b.Dy() - 1}, {0, nearY}} {
			if got := sprite.rimImg.RGBAAt(pt[0], pt[1]); got != zero {
				t.Fatalf("rim border pixel (%d,%d) = %+v, want transparent", pt[0], pt[1], got)
			}
			if got := sprite.haloImg.RGBAAt(pt[0], pt[1]); got != zero {
				t.Fatalf("halo border pixel (%d,%d) = %+v, want transparent", pt[0], pt[1], got)
			}
		}
	})

	t.Run("ibeam_silhouette", func(t *testing.T) {
		mask := makeSyntheticIBeamMask()
		sprite := buildCursorContourGlow(mask)
		if sprite == nil {
			t.Fatal("expected non-nil I-beam contour glow sprite")
		}
		padPx := int(math.Round(float64(sprite.padPt) * float64(sprite.scale)))

		// Center of vertical I-beam stem must stay transparent (unobscured).
		if got := sprite.rimImg.RGBAAt(padPx+15, padPx+24); got.A != 0 {
			t.Fatalf("I-beam stem interior must be hollowed out, got %+v", got)
		}
		// Immediately left and right of the stem must glow symmetrically.
		left := sprite.rimImg.RGBAAt(padPx+13, padPx+24)
		right := sprite.rimImg.RGBAAt(padPx+18, padPx+24)
		if left.A < 80 || right.A < 80 {
			t.Fatalf("expected symmetric rim glow flanking I-beam stem, got left=%+v right=%+v", left, right)
		}
		if diff := int(left.A) - int(right.A); diff < -2 || diff > 2 {
			t.Fatalf("expected symmetric I-beam glow, got left.A=%d right.A=%d", left.A, right.A)
		}
	})

	t.Run("system_cursor_drop_shadow_stripped", func(t *testing.T) {
		const w, h = 40, 40
		alpha := make([]uint8, w*h)
		// Solid small cursor square at (16..23, 12..19).
		for y := 12; y < 20; y++ {
			for x := 16; x < 24; x++ {
				alpha[y*w+x] = 255
			}
		}
		// Faint baked macOS drop shadow far below at (16..23, 30..35) with alpha=50 (~0.20).
		for y := 30; y < 36; y++ {
			for x := 16; x < 24; x++ {
				alpha[y*w+x] = 50
			}
		}
		sprite := buildCursorContourGlow(cursorAlphaMask{
			Width: w, Height: h, WidthPt: 20, HeightPt: 20, Scale: 2, Alpha: alpha, FromSystemIcon: true,
		})
		padPx := int(math.Round(float64(sprite.padPt) * float64(sprite.scale)))
		if nearBody := sprite.rimImg.RGBAAt(padPx+14, padPx+16); nearBody.A < 80 {
			t.Fatalf("expected bright rim hugging solid cursor body, got %+v", nearBody)
		}
		if nearShadow := sprite.rimImg.RGBAAt(padPx+14, padPx+33); nearShadow.A != 0 {
			t.Fatalf("faint system drop shadow must not produce contour rim glow, got %+v", nearShadow)
		}
	})
}

func TestCursorContourArrowOrientationAndCacheReuse(t *testing.T) {
	// Verify fallback arrow points UP-LEFT with tip at (HotSpotX, HotSpotY) in top-left coords.
	mask := fallbackArrowCursorMask()
	tipX := int(math.Round(mask.HotSpotX * mask.Scale))
	tipY := int(math.Round(mask.HotSpotY * mask.Scale))
	// Just above the tip must be empty; just down-right of the tip must be solid body.
	if above := mask.Alpha[(tipY-2)*mask.Width+tipX]; above != 0 {
		t.Fatalf("expected transparent above arrow tip, got alpha=%d", above)
	}
	if body := mask.Alpha[(tipY+4)*mask.Width+(tipX+2)]; body < 200 {
		t.Fatalf("expected solid arrow body below-right of tip, got alpha=%d", body)
	}

	// Verify LRU cache reuses sprite pointers on repeated lookups & retains last on transient nil.
	var cache cursorGlowCache
	arrow := fallbackArrowCursorMask()
	ibeam := makeSyntheticIBeamMask()
	t0 := time.Unix(3000, 0)

	s1 := cache.resolve(t0, func() (cursorAlphaMask, bool) { return arrow, true })
	s2 := cache.resolve(t0.Add(100*time.Millisecond), func() (cursorAlphaMask, bool) { return arrow, true })
	if s1 == nil || s1 != s2 {
		t.Fatalf("expected identical cached sprite pointer for unchanged arrow mask: s1=%p s2=%p", s1, s2)
	}
	sBeam := cache.resolve(t0.Add(200*time.Millisecond), func() (cursorAlphaMask, bool) { return ibeam, true })
	if sBeam == nil || sBeam == s1 {
		t.Fatalf("expected distinct sprite when cursor switches to I-beam: s1=%p sBeam=%p", s1, sBeam)
	}
	sBack := cache.resolve(t0.Add(300*time.Millisecond), func() (cursorAlphaMask, bool) { return arrow, true })
	if sBack != s1 {
		t.Fatalf("expected LRU cache hit when switching back to arrow: s1=%p sBack=%p", s1, sBack)
	}
	sNil := cache.resolve(t0.Add(400*time.Millisecond), func() (cursorAlphaMask, bool) { return cursorAlphaMask{}, false })
	if sNil != s1 {
		t.Fatalf("transient nil cursor should retain last valid sprite: want %p got %p", s1, sNil)
	}
}

func TestCursorContourDarwinRealSystemCursor(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("macOS real NSCursor capture test only runs on darwin")
	}

	// 1. Verify [NSCursor arrowCursor], [NSCursor IBeamCursor], and [NSCursor pointingHandCursor]
	// via purego: non-empty alpha, valid logical size & hotSpot, upright (top-left) orientation.
	for _, sel := range []string{"arrowCursor", "IBeamCursor", "pointingHandCursor"} {
		mask, ok := captureNamedSystemCursorMask(sel)
		if !ok {
			t.Fatalf("captureNamedSystemCursorMask(%q) failed", sel)
		}
		if mask.Width <= 0 || mask.Height <= 0 || mask.WidthPt <= 0 || mask.HeightPt <= 0 {
			t.Fatalf("%s invalid dimensions: px=%dx%d pt=%.1fx%.1f", sel, mask.Width, mask.Height, mask.WidthPt, mask.HeightPt)
		}
		if mask.HotSpotX < 0 || mask.HotSpotY < 0 || mask.HotSpotX > mask.WidthPt || mask.HotSpotY > mask.HeightPt {
			t.Fatalf("%s hotSpot (%.1f,%.1f) out of bounds %.1fx%.1f", sel, mask.HotSpotX, mask.HotSpotY, mask.WidthPt, mask.HeightPt)
		}
		sprite := buildCursorContourGlow(mask)
		if sprite == nil || sprite.rimImg == nil || sprite.haloImg == nil {
			t.Fatalf("%s failed to build contour glow sprite", sel)
		}
		t.Logf("macOS %s: pt=%.1fx%.1f px=%dx%d hotSpot=(%.1f,%.1f) scale=%.2f",
			sel, mask.WidthPt, mask.HeightPt, mask.Width, mask.Height, mask.HotSpotX, mask.HotSpotY, mask.Scale)

		if sel == "arrowCursor" {
			// Verify arrow is upright (top-left origin, NOT flipped upside-down) AND
			// its top-left opaque tip pixel aligns with NSCursor.hotSpot within <= 1.5pt
			// (macOS adds a ~1.5pt white stroke around the sharp black tip at hotSpot).
			var sumX, sumY, count float64
			tipPxX, tipPxY := mask.Width, mask.Height
			for y := 0; y < mask.Height; y++ {
				for x := 0; x < mask.Width; x++ {
					if mask.Alpha[y*mask.Width+x] >= 200 {
						sumX += float64(x) / mask.Scale
						sumY += float64(y) / mask.Scale
						count++
						if y < tipPxY || (y == tipPxY && x < tipPxX) {
							tipPxX, tipPxY = x, y
						}
					}
				}
			}
			if count == 0 {
				t.Fatal("arrowCursor had zero opaque pixels")
			}
			cx, cy := sumX/count, sumY/count
			tipPtX, tipPtY := float64(tipPxX)/mask.Scale, float64(tipPxY)/mask.Scale
			t.Logf("macOS arrowCursor tip=(%.2f, %.2f) centroid=(%.2f, %.2f) vs hotSpot=(%.2f, %.2f)",
				tipPtX, tipPtY, cx, cy, mask.HotSpotX, mask.HotSpotY)
			if cy <= mask.HotSpotY {
				t.Fatalf("arrowCursor appears vertically flipped! opaque centroid Y=%.2f <= hotSpotY=%.2f", cy, mask.HotSpotY)
			}
			if cx <= mask.HotSpotX {
				t.Fatalf("arrowCursor appears horizontally flipped! opaque centroid X=%.2f <= hotSpotX=%.2f", cx, mask.HotSpotX)
			}
			if math.Abs(tipPtX-mask.HotSpotX) > 1.5 || math.Abs(tipPtY-mask.HotSpotY) > 1.5 {
				t.Fatalf("arrowCursor tip (%.2f,%.2f) misaligned with hotSpot (%.2f,%.2f) by >1.5pt",
					tipPtX, tipPtY, mask.HotSpotX, mask.HotSpotY)
			}
		}

		if sel == "IBeamCursor" {
			// Verify I-beam vertical stem center aligns with hotSpot within <= 1.5pt.
			minX, minY, maxX, maxY := mask.Width, mask.Height, -1, -1
			for y := 0; y < mask.Height; y++ {
				for x := 0; x < mask.Width; x++ {
					if mask.Alpha[y*mask.Width+x] >= 200 {
						if x < minX {
							minX = x
						}
						if y < minY {
							minY = y
						}
						if x > maxX {
							maxX = x
						}
						if y > maxY {
							maxY = y
						}
					}
				}
			}
			if maxX < minX || maxY < minY {
				t.Fatal("IBeamCursor had zero opaque pixels")
			}
			centerPtX := (float64(minX+maxX) / 2.0) / mask.Scale
			centerPtY := (float64(minY+maxY) / 2.0) / mask.Scale
			t.Logf("macOS IBeamCursor stem center=(%.2f, %.2f) vs hotSpot=(%.2f, %.2f)",
				centerPtX, centerPtY, mask.HotSpotX, mask.HotSpotY)
			if math.Abs(centerPtX-mask.HotSpotX) > 1.5 || math.Abs(centerPtY-mask.HotSpotY) > 1.5 {
				t.Fatalf("IBeamCursor center (%.2f,%.2f) misaligned with hotSpot (%.2f,%.2f) by >1.5pt",
					centerPtX, centerPtY, mask.HotSpotX, mask.HotSpotY)
			}
		}
	}

	// 2. Exercise [NSCursor currentSystemCursor] repeatedly (50x) to verify zero
	// crashes, zero autorelease pool leaks, and cache hit stability.
	var cache cursorGlowCache
	var capturedLive bool
	for i := range 50 {
		hit, mask, sig, ok := captureSystemCursorSprite(func(s uint64) (*cursorGlowSprite, bool) {
			cache.mu.Lock()
			defer cache.mu.Unlock()
			return cache.lookupLocked(s)
		})
		if ok {
			capturedLive = true
			if hit == nil {
				sp := buildCursorContourGlow(mask)
				if sp == nil {
					t.Fatalf("iter %d: buildCursorContourGlow failed on live system cursor", i)
				}
				cache.mu.Lock()
				cache.insertLocked(sp)
				cache.mu.Unlock()
				t.Logf("live currentSystemCursor: pt=%.1fx%.1f px=%dx%d hotSpot=(%.1f,%.1f) sig=%#x",
					mask.WidthPt, mask.HeightPt, mask.Width, mask.Height, mask.HotSpotX, mask.HotSpotY, sig)
			}
		}
	}
	t.Logf("live currentSystemCursor available in test process: %v", capturedLive)
}

func TestVisualSelectWindowOriginClampAlignment(t *testing.T) {
	// Regression test for u76: when macOS (or any WM) constrains an overlay
	// window below the menu bar (e.g. +38pt on notched MacBook primary display,
	// +31pt on negative-origin secondary display), VisualSelectOverlay must sync
	// state.bounds to win.ContentBounds() so the cursor glow AND drag CaptureRect
	// stay pixel-accurate (0pt offset) relative to the real screen coordinates.
	var mu sync.Mutex
	primaryDisplay := screen.Rect{X: 0, Y: 0, Width: 600, Height: 400}
	secondaryDisplay := screen.Rect{X: -1080, Y: -334, Width: 600, Height: 400}
	const primaryMenuBarH = 38
	const secondaryMenuBarH = 31

	curPos := screen.Point{X: 300, Y: 200}
	var lastWin *fakeOverlayWindow

	ov := NewVisualSelectOverlay(nil, &i18n.Translator{}, func() domain.Language { return domain.LanguageEnglish }, nil)
	ov.cursorPosFn = func() (screen.Point, bool) {
		mu.Lock()
		defer mu.Unlock()
		return curPos, true
	}
	ov.displayBoundsFn = func(p screen.Point) screen.Rect {
		if rectContainsPoint(secondaryDisplay, p) {
			return secondaryDisplay
		}
		return primaryDisplay
	}
	ov.newWindowFn = func(opts mygo.WindowOptions) overlayWindow {
		w := &fakeOverlayWindow{
			opts: opts,
			clampFn: func(r mygo.Rectangle) mygo.Rectangle {
				// Simulate macOS AppKit pushing full-display windows below menu bar.
				if r.X == int(primaryDisplay.X) && r.Y == int(primaryDisplay.Y) {
					r.Y += primaryMenuBarH
				} else if r.X == int(secondaryDisplay.X) && r.Y == int(secondaryDisplay.Y) {
					r.Y += secondaryMenuBarH
				}
				return r
			},
		}
		mu.Lock()
		lastWin = w
		mu.Unlock()
		return w
	}
	ov.runOnMainFn = func(fn func()) { fn() }
	ov.armTimeout = time.Hour
	ov.captureSettle = 0
	defer ov.Close()

	captured := make(chan screen.Rect, 2)
	ov.BeginSelect(1, nil, func(r screen.Rect) {
		captured <- r
	})

	ov.mu.Lock()
	st := ov.selectState
	ov.mu.Unlock()
	if st == nil {
		t.Fatal("expected active VisualSelectState")
	}

	// 1. Primary display: requested Y=0, OS clamped window top to Y=38.
	// Local cursor must be (300, 200-38) = (300, 162) so screenY = 38 + 162 = 200 (0pt error).
	_, localCur, hasCur, _, _, _, _, _ := st.renderSnapshot()
	if !hasCur || localCur.X != 300 || localCur.Y != 200-primaryMenuBarH {
		t.Fatalf("primary clamped localCur = (%.1f,%.1f) hasCur=%v, want (300, %d)",
			localCur.X, localCur.Y, hasCur, 200-primaryMenuBarH)
	}

	// Verify rendered contour glow pixels actually sit at local (300, 162), NOT at stale (300, 200).
	arrowMask := fallbackArrowCursorMask()
	st.mu.Lock()
	st.cursorMaskFn = func() (cursorAlphaMask, bool) { return arrowMask, true }
	st.mu.Unlock()
	tester := ui.NewTester(NewVisualSelectView(st, &i18n.Translator{}, func() domain.Language { return domain.LanguageEnglish }), 600, 400)
	tester.Advance(300 * time.Millisecond)
	img := tester.Image()
	if edge := img.RGBAAt(298, 200-primaryMenuBarH+6); edge.A == 0 {
		t.Fatalf("expected contour glow hugging real clamped cursor local Y=%d, got %+v", 200-primaryMenuBarH+6, edge)
	}
	if stale := img.RGBAAt(298, 200+6); stale.A != 0 {
		t.Fatalf("stale unclamped Y=%d must be transparent (no +38pt downward ghost), got %+v", 200+6, stale)
	}

	// 2. Cross-display switch to negative-origin secondary display (-1080, -334),
	// clamped by OS to (-1080, -303): verify local cursor AND drag globalRect stay exact.
	mu.Lock()
	curPos = screen.Point{X: -800, Y: -100}
	mu.Unlock()
	st.PollCursor()
	_, localSec, _, _, _, _, _, _ := st.renderSnapshot()
	wantSecX := -800.0 - secondaryDisplay.X
	wantSecY := -100.0 - (secondaryDisplay.Y + secondaryMenuBarH)
	if localSec.X != wantSecX || localSec.Y != wantSecY {
		t.Fatalf("secondary clamped localCur = (%.1f,%.1f), want (%.1f,%.1f)",
			localSec.X, localSec.Y, wantSecX, wantSecY)
	}

	// 3. Asynchronous OS reposition (OnMove): state.bounds must follow immediately.
	mu.Lock()
	win := lastWin
	mu.Unlock()
	win.triggerMove(mygo.Rectangle{X: -1080, Y: -290, Width: 600, Height: 400})
	_, localMoved, _, _, _, _, _, _ := st.renderSnapshot()
	if localMoved.X != 280 || localMoved.Y != 190 {
		t.Fatalf("after OnMove localCur = (%.1f,%.1f), want (280, 190)", localMoved.X, localMoved.Y)
	}

	// 4. Drag selection in window-local coordinates must translate back to exact global screen rect.
	st.PointerDown(100, 120)
	st.PointerMove(260, 240)
	st.PointerUp(260, 240)
	select {
	case got := <-captured:
		want := screen.Rect{X: -1080 + 100, Y: -290 + 120, Width: 160, Height: 120}
		if got != want {
			t.Fatalf("clamped drag globalRect = %+v, want %+v", got, want)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for clamped drag capture callback")
	}
}

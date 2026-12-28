package overlay

import (
	"context"
	"encoding/json"
	"image/color"
	"slices"
	"testing"
	"time"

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

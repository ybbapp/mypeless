package overlay

import (
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
	"github.com/ybbapp/mypeless/internal/screen"
)

func TestVisualSelectOverlayDragAndCancel(t *testing.T) {
	var selected screen.Rect
	var cancelled bool
	state := NewVisualSelectState(VisualSelectOptions{
		Bounds:     screen.Rect{X: 0, Y: 0, Width: 800, Height: 600},
		Cursor:     screen.Point{X: 400, Y: 300},
		Translator: &i18n.Translator{},
		OnSelect:   func(r screen.Rect) { selected = r },
		OnCancel:   func() { cancelled = true },
	})

	tester := ui.NewTester(NewVisualSelectView(state, &i18n.Translator{}, func() domain.Language { return domain.LanguageEnglish }), 800, 600)
	if !tester.HasText("Drag to capture for AI · Esc or right-click to cancel") {
		t.Fatalf("expected updated selection hint text, got %v", tester.Texts())
	}

	// Accidental tap / drag smaller than 12px must NOT cancel or exit the overlay.
	state.PointerDown(120, 120)
	if _, ok := state.PointerUp(124, 123); ok {
		t.Fatal("expected tiny drag not to complete selection")
	}
	if cancelled {
		t.Fatal("tiny accidental drag must not cancel overlay")
	}
	if !state.TooSmall() {
		t.Fatal("expected TooSmall hint state after tiny drag")
	}
	tester.Frame()
	if !tester.HasText("Drag a larger area · Esc or right-click to cancel") {
		t.Fatalf("expected too-small guidance text, got %v", tester.Texts())
	}

	// User can immediately drag a valid rectangle from (100,100) to (260,220) without re-shaking.
	state.PointerDown(100, 100)
	if state.TooSmall() {
		t.Fatal("new pointer down should clear TooSmall hint")
	}
	state.PointerMove(260, 100)
	state.PointerMove(260, 220)
	state.PointerMove(100, 220)
	rect, ok := state.PointerUp(100, 100)
	if !ok {
		t.Fatal("expected selection to complete on pointer up")
	}
	if rect.Width <= 160 || rect.Height <= 120 || selected != rect {
		t.Fatalf("unexpected selected rect: %+v (callback %+v)", rect, selected)
	}
	if cancelled {
		t.Fatal("did not expect cancel on valid drag")
	}

	// Cursor explicitly at (0, 0) must keep hasCursor=true (not jump to screen center).
	topLeft := NewVisualSelectState(VisualSelectOptions{
		Bounds:    screen.Rect{X: 0, Y: 0, Width: 800, Height: 600},
		Cursor:    screen.Point{X: 0, Y: 0},
		HasCursor: true,
	})
	_, cur, hasCur, _, _, _, _ := topLeft.renderSnapshot()
	if !hasCur || cur.X != 0 || cur.Y != 0 {
		t.Fatalf("expected explicit (0,0) cursor preserved, got hasCur=%v cur=%+v", hasCur, cur)
	}

	// Esc cancels a fresh selection.
	state.Reset(screen.Rect{X: 0, Y: 0, Width: 800, Height: 600}, screen.Point{X: 200, Y: 200})
	cancelled = false
	state.Cancel()
	if !cancelled {
		t.Fatal("expected cancel callback")
	}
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

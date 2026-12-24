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
	if !tester.HasText("Draw a circle or box") {
		t.Fatal("expected selection hint text to be visible")
	}

	// Drag a rectangle from (100,100) to (260,220).
	state.PointerDown(100, 100)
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

	// Esc cancels a fresh selection.
	state.Reset(screen.Rect{X: 0, Y: 0, Width: 800, Height: 600}, screen.Point{X: 200, Y: 200})
	cancelled = false
	state.Cancel()
	if !cancelled {
		t.Fatal("expected cancel callback")
	}
}

func TestCapsuleShowsVisualCountBadge(t *testing.T) {
	ctrl := newFakeController(domain.AppSnapshot{
		Settings: domain.Settings{Language: domain.LanguageEnglish},
		Capsule: domain.CapsuleState{
			Phase:       domain.CapsuleListening,
			Mode:        domain.HotkeyPTT,
			VisualCount: 2,
		},
	})
	tester := ui.NewTester(NewCapsuleView(ctrl, &i18n.Translator{}), capsuleWindowWidth, capsuleCompactHeight)
	if !tester.HasText("📷 2") {
		t.Fatal("expected capsule to display visual attachment count badge")
	}
}

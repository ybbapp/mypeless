package overlay

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
	"github.com/ybbapp/mypeless/internal/screen"
)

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

	// View renders cleanly with no blocking hint/overlay text (only the accessible element label).
	tester := ui.NewTester(NewVisualPulseView(state), visualPulseWindowSize, visualPulseWindowSize)
	if texts := tester.Texts(); len(texts) != 1 || texts[0] != "visual-capture-pulse" {
		t.Fatalf("expected no hint/overlay text on pulse view, got %v", texts)
	}
	if _, ok := tester.Find("visual-capture-pulse"); !ok {
		t.Fatal("expected accessible visual-capture-pulse element")
	}
	tester.Advance(visualPulseDuration / 2)
	tester.Advance(visualPulseDuration)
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

package overlay

import (
	"context"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
)

const screenshotOutputDir = "/tmp/mypeless-ui-overlay-screenshots"

func TestOverlayScreenshots(t *testing.T) {
	if err := os.MkdirAll(screenshotOutputDir, 0o755); err != nil {
		t.Fatalf("create screenshot dir: %v", err)
	}

	saveAndAssertPNG := func(name string, tester *ui.Tester) {
		t.Helper()
		img := tester.Image()
		b := img.Bounds()
		if b.Dx() <= 0 || b.Dy() <= 0 {
			t.Fatalf("%s: empty image bounds %v", name, b)
		}

		// Assert image is non-blank and has visual variance.
		first := img.RGBAAt(b.Min.X, b.Min.Y)
		nonTransparent := 0
		diffPixels := 0
		for y := b.Min.Y; y < b.Max.Y; y++ {
			for x := b.Min.X; x < b.Max.X; x++ {
				px := img.RGBAAt(x, y)
				if px.A > 0 {
					nonTransparent++
				}
				if px != first {
					diffPixels++
				}
			}
		}
		if nonTransparent == 0 || diffPixels < 100 {
			t.Fatalf("%s: image appears blank or flat (nonTransparent=%d diffPixels=%d)", name, nonTransparent, diffPixels)
		}

		path := filepath.Join(screenshotOutputDir, name+".png")
		f, err := os.Create(path)
		if err != nil {
			t.Fatalf("%s: create png: %v", name, err)
		}
		if err := png.Encode(f, img); err != nil {
			_ = f.Close()
			t.Fatalf("%s: encode png: %v", name, err)
		}
		if err := f.Close(); err != nil {
			t.Fatalf("%s: close png: %v", name, err)
		}

		// Verify encoded PNG decodes cleanly.
		rf, err := os.Open(path)
		if err != nil {
			t.Fatalf("%s: reopen png: %v", name, err)
		}
		defer rf.Close()
		cfg, err := png.DecodeConfig(rf)
		if err != nil {
			t.Fatalf("%s: decode png config: %v", name, err)
		}
		if cfg.Width != b.Dx() || cfg.Height != b.Dy() {
			t.Fatalf("%s: decoded size %dx%d != %dx%d", name, cfg.Width, cfg.Height, b.Dx(), b.Dy())
		}
		if _, err := rf.Seek(0, 0); err != nil {
			t.Fatalf("%s: seek png: %v", name, err)
		}
		if _, err := png.Decode(rf); err != nil && err != image.ErrFormat {
			t.Fatalf("%s: decode png: %v", name, err)
		}
	}

	// 1. Capsule screenshots: listening (dark & light), polishing, error.
	capSettings := domain.DefaultSettings()
	capSettings.Language = domain.LanguageEnglish
	capSettings.Theme = domain.ThemeDark
	capCtrl := newFakeController(domain.AppSnapshot{
		Settings: capSettings,
		Capsule: domain.CapsuleState{
			Phase:    domain.CapsuleListening,
			Mode:     domain.HotkeyPTT,
			Levels:   []float32{0.15, 0.35, 0.72, 0.95, 0.62, 0.44, 0.85, 0.52, 0.28, 0.66},
			Duration: 14 * time.Second,
		},
	})
	capTester := ui.NewTester(NewCapsuleView(capCtrl, &i18n.Translator{}), capsuleWindowWidth, capsuleWindowHeight)
	capTester.Advance(150 * time.Millisecond)
	saveAndAssertPNG("capsule-listening-dark", capTester)

	capCtrl.Publish(func(s *domain.AppSnapshot) {
		s.Settings.Theme = domain.ThemeLight
		s.Capsule.Mode = domain.HotkeyTranslate
		s.Capsule.Levels = []float32{0.25, 0.6, 0.9, 0.5, 0.8, 0.35, 0.7, 0.45}
	})
	waitUntil(t, capTester, time.Second, func() bool { return capTester.HasExactText("00:14") })
	capTester.Advance(150 * time.Millisecond)
	saveAndAssertPNG("capsule-listening-light", capTester)

	capCtrl.Publish(func(s *domain.AppSnapshot) {
		s.Settings.Theme = domain.ThemeDark
		s.Capsule = domain.CapsuleState{Phase: domain.CapsulePolishing}
	})
	waitUntil(t, capTester, time.Second, func() bool { return capTester.HasText("Polishing…") })
	capTester.Advance(120 * time.Millisecond)
	saveAndAssertPNG("capsule-polishing-dark", capTester)

	capCtrl.Publish(func(s *domain.AppSnapshot) {
		s.Capsule = domain.CapsuleState{
			Phase:   domain.CapsuleError,
			Message: domain.Message{Key: "capsule.errors.stt_invalid_key"},
		}
	})
	waitUntil(t, capTester, time.Second, func() bool { return capTester.HasText("Check STT key") })
	saveAndAssertPNG("capsule-error-dark", capTester)

	// 2. Ask screenshots: ready with selection, streaming, complete with actions, target-changed.
	askSettings := domain.DefaultSettings()
	askSettings.Language = domain.LanguageEnglish
	askSettings.Theme = domain.ThemeDark
	askCtrl := newFakeController(domain.AppSnapshot{
		Settings: askSettings,
		Ask: &domain.AskSession{
			ID:    "shot-1",
			Phase: domain.AskReady,
			Target: domain.ActiveAppContext{
				AppName:      "Xcode",
				SelectedText: "func renderWaveform(levels []float32) { // smooth interpolation across bars }",
			},
		},
	})
	askCtrl.actionFn = func(_ context.Context, req domain.AskActionRequest) (domain.InjectionResult, error) {
		if req.Action == domain.AskReplace {
			return domain.InjectionResult{Status: domain.OutputFailed}, domain.ErrTargetChanged
		}
		return domain.InjectionResult{Status: domain.OutputCopied}, nil
	}

	askTester := ui.NewTester(NewAskView(askCtrl, &i18n.Translator{}), askWindowWidth, askWindowHeight)
	askTester.Advance(60 * time.Millisecond)
	saveAndAssertPNG("ask-ready-selection-dark", askTester)

	askCtrl.Publish(func(s *domain.AppSnapshot) {
		s.Settings.Theme = domain.ThemeLight
		s.Ask.Phase = domain.AskStreaming
		s.Ask.Messages = []domain.AskMessage{
			{ID: "u1", Role: domain.AskRoleUser, Text: "Explain what this function does concisely."},
			{ID: "a1", Role: domain.AskRoleAssistant, Text: "This function takes normalized audio energy samples and smoothly interpolates bar heights across the waveform display…"},
		}
	})
	waitUntil(t, askTester, time.Second, func() bool {
		return askTester.HasText("Answering…")
	})
	askTester.Advance(60 * time.Millisecond)
	saveAndAssertPNG("ask-streaming-light", askTester)

	askCtrl.Publish(func(s *domain.AppSnapshot) {
		s.Settings.Theme = domain.ThemeDark
		s.Ask.Phase = domain.AskComplete
		s.Ask.Actions = []domain.AskAction{domain.AskCopy, domain.AskReplace, domain.AskInsert}
		s.Ask.Messages[1].Text = "This function renders an audio waveform from normalized energy levels, smoothing transitions across frames for a fluid visual meter."
	})
	waitUntil(t, askTester, time.Second, func() bool {
		return askTester.HasText("Replace selection")
	})
	askTester.Advance(60 * time.Millisecond)
	saveAndAssertPNG("ask-complete-actions-dark", askTester)

	if err := askTester.Click("Replace selection"); err != nil {
		t.Fatalf("click Replace selection for screenshot: %v", err)
	}
	waitUntil(t, askTester, time.Second, func() bool {
		return askTester.HasText("Target Changed Banner")
	})
	askTester.Advance(60 * time.Millisecond)
	saveAndAssertPNG("ask-target-changed-dark", askTester)
}

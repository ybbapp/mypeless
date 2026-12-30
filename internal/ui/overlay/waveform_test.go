package overlay

import (
	"image"
	"math"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
)

func TestWaveformDisplayLevelCurve(t *testing.T) {
	if got := displayWaveformLevel(float32(math.NaN())); got != 0 {
		t.Fatalf("NaN level = %v, want 0", got)
	}
	if got := displayWaveformLevel(-0.5); got != 0 {
		t.Fatalf("negative level = %v, want 0", got)
	}
	if got := displayWaveformLevel(0); got != 0 {
		t.Fatalf("silence level = %v, want 0", got)
	}
	if got := displayWaveformLevel(0.003); got != 0 {
		t.Fatalf("noise floor level (0.003) = %v, want 0", got)
	}
	quiet := displayWaveformLevel(0.025)
	mid := displayWaveformLevel(0.055)
	loud := displayWaveformLevel(0.42)
	peak := displayWaveformLevel(1.5)
	if quiet < 0.20 || mid <= quiet || mid < 0.35 || loud <= mid || loud >= 0.95 || peak != 1 {
		t.Fatalf("unexpected curve values: quiet=%.3f mid=%.3f loud=%.3f peak=%.3f", quiet, mid, loud, peak)
	}
}

func maxOpaqueBarHeight(img *image.RGBA, r ui.Rect) int {
	b := img.Bounds()
	minX := max(b.Min.X, int(r.X))
	maxX := min(b.Max.X, int(r.X+r.W))
	minY := max(b.Min.Y, int(r.Y))
	maxY := min(b.Max.Y, int(r.Y+r.H))
	maxSpan := 0
	for x := minX; x < maxX; x++ {
		top, bot := -1, -1
		for y := minY; y < maxY; y++ {
			c := img.RGBAAt(x, y)
			// Bars are colored warm coral/amber gradient over the dark pill surface (~20,22,29).
			if c.A > 180 && (int(c.R)-int(c.B) > 25 || int(c.G)-int(c.B) > 25) {
				if top < 0 {
					top = y
				}
				bot = y
			}
		}
		if top >= 0 {
			if span := bot - top + 1; span > maxSpan {
				maxSpan = span
			}
		}
	}
	return maxSpan
}

func TestWaveformViewReactsToRealisticPhoneMicLevelsAndPreparedChunks(t *testing.T) {
	settings := domain.DefaultSettings()
	settings.Language = domain.LanguageChinese
	settings.LiveStreaming = false
	settings.AutoPolish = true
	settings.Theme = domain.ThemeDark

	ctrl := newFakeController(domain.AppSnapshot{
		Settings: settings,
		Capsule: domain.CapsuleState{
			Phase:         domain.CapsuleListening,
			Mode:          domain.HotkeyPTT,
			Levels:        []float32{0.0, 0.0, 0.0, 0.0, 0.0, 0.0},
			Duration:      1 * time.Second,
			Language:      "zh",
			AudioSource:   "lan",
			STTRoute:      "local",
			MicDeviceName: "MEIZU 21 Pro",
		},
	})

	tester := ui.NewTesterWith(NewCapsuleView(ctrl, &i18n.Translator{}), capsuleWindowWidth, float32(capsuleCompactHeight), ui.TesterOptions{Dark: true})
	waitUntil(t, tester, time.Second, func() bool {
		return tester.HasExactText("00:01") && tester.HasText("MEIZU 21 Pro")
	})
	waveRect, ok := tester.Find("Waveform")
	if !ok {
		t.Fatal("Waveform element not found")
	}
	tester.Advance(200 * time.Millisecond)
	silentImg := cloneCapsuleRGBA(tester.Image())
	silentH := maxOpaqueBarHeight(silentImg, waveRect)

	// Realistic Android AudioRecord(VOICE_RECOGNITION) raw speech RMS (~0.025–0.055)
	// arriving while PauseChunker increments PreparedChunks to 1.
	ctrl.Publish(func(s *domain.AppSnapshot) {
		s.Capsule.Duration = 7 * time.Second
		s.Capsule.PreparedChunks = 1
		s.Capsule.PreparedChunkPulse = 1
		s.Capsule.Levels = []float32{
			0.022, 0.035, 0.052, 0.028, 0.048, 0.060, 0.030, 0.042,
			0.055, 0.026, 0.044, 0.050, 0.032, 0.046, 0.058, 0.038,
			0.025, 0.049, 0.053, 0.029, 0.041, 0.036,
		}
	})
	waitUntil(t, tester, time.Second, func() bool {
		_, hasDots := tester.AccessNamed("已后台预识 1 段")
		return hasDots && tester.HasExactText("00:07")
	})
	tester.Advance(260 * time.Millisecond)
	speechImg := cloneCapsuleRGBA(tester.Image())
	speechH := maxOpaqueBarHeight(speechImg, waveRect)
	if speechH < silentH+4 || speechH < 8 {
		t.Fatalf("expected realistic phone-mic speech RMS (0.022–0.060) to visibly raise waveform bars above silent baseline: silentH=%dpx speechH=%dpx rect=%+v", silentH, speechH, waveRect)
	}

	// Second level update with PreparedChunks still 1 must repaint waveform dynamically.
	ctrl.Publish(func(s *domain.AppSnapshot) {
		s.Capsule.Levels = []float32{
			0.058, 0.015, 0.012, 0.065, 0.018, 0.010, 0.062, 0.014,
			0.070, 0.016, 0.012, 0.060, 0.015, 0.018, 0.066, 0.011,
			0.055, 0.014, 0.016, 0.064, 0.012, 0.058,
		}
	})
	tester.Advance(260 * time.Millisecond)
	speech2Img := cloneCapsuleRGBA(tester.Image())
	waveDiffs := 0
	b := speechImg.Bounds()
	for y := max(b.Min.Y, int(waveRect.Y)); y < min(b.Max.Y, int(waveRect.Y+waveRect.H)); y++ {
		for x := max(b.Min.X, int(waveRect.X)); x < min(b.Max.X, int(waveRect.X+waveRect.W)); x++ {
			if speechImg.RGBAAt(x, y) != speech2Img.RGBAAt(x, y) {
				waveDiffs++
			}
		}
	}
	if waveDiffs < 40 {
		t.Fatalf("expected waveform bars to repaint noticeably on subsequent level updates, got %d pixel diffs", waveDiffs)
	}
}

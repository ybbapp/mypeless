package overlay

import (
	"image"
	"image/png"
	"math"
	"os"
	"path/filepath"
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

// countEmeraldBeadPixels counts bright emerald pixels inside the given sub-rect of a waveform.
func countEmeraldBeadPixels(img *image.RGBA, x0, x1 int, r ui.Rect) int {
	b := img.Bounds()
	minX := max(b.Min.X, x0)
	maxX := min(b.Max.X, x1)
	minY := max(b.Min.Y, int(r.Y))
	maxY := min(b.Max.Y, int(r.Y+r.H))
	hits := 0
	for y := minY; y < maxY; y++ {
		for x := minX; x < maxX; x++ {
			c := img.RGBAAt(x, y)
			// Emerald pause bead (#34D399 dark / #059669 light) has G markedly higher than R and B.
			if c.A > 160 && int(c.G)-int(c.R) > 35 && int(c.G) > 120 {
				hits++
			}
		}
	}
	return hits
}

func makeContourLevels(rms float32) []float32 {
	pattern := []float32{
		0.62, 0.88, 1.00, 0.74, 0.92, 1.05, 0.68, 0.86, 1.02,
		0.60, 0.95, 1.08, 0.78, 0.90, 1.04, 0.70, 0.84, 0.98,
		0.66, 0.92, 1.00, 0.76, 0.88, 0.96, 0.72, 0.64,
	}
	out := make([]float32, len(pattern))
	for i, w := range pattern {
		out[i] = rms * w
	}
	return out
}

func TestWaveformVisualAGCEqualizesAndroidAndIPhone(t *testing.T) {
	// 1. Direct AGC curve checks.
	var androidAGC waveformAGC
	androidAGC.reset()
	for range 20 {
		androidAGC.observe(0.030)
	}
	androidVal := androidAGC.apply(0.030)
	androidNoise := androidAGC.apply(0.002)
	if androidNoise != 0 {
		t.Fatalf("expected room noise 0.002 gated to 0 even after AGC boost, got %.4f (peak=%.4f gain=%.2f)", androidNoise, androidAGC.currentPeak(), androidAGC.gain())
	}

	var iphoneAGC waveformAGC
	iphoneAGC.reset()
	for range 20 {
		iphoneAGC.observe(0.150)
	}
	iphoneVal := iphoneAGC.apply(0.150)
	ratio := iphoneVal / androidVal
	if ratio > 1.25 || ratio < 0.85 {
		t.Fatalf("AGC speech ratio iPhone(0.15)/Android(0.03) = %.3f (iphone=%.3f android=%.3f), want <= 1.25", ratio, iphoneVal, androidVal)
	}

	// Loud peaks remain unclipped (< 0.90).
	for range 10 {
		iphoneAGC.observe(0.42)
	}
	if loud := iphoneAGC.apply(0.42); loud >= 0.90 || loud <= iphoneVal {
		t.Fatalf("expected unclipped loud peak in (%.3f, 0.90), got %.3f", iphoneVal, loud)
	}

	// Reset restores baseline peak.
	androidAGC.reset()
	if got := androidAGC.currentPeak(); got != waveformAGCDefaultPeak {
		t.Fatalf("after reset peak = %.4f, want %.4f", got, waveformAGCDefaultPeak)
	}

	// 2. Rendered capsule waveform bar-height ratio check (Android 0.03 vs iPhone 0.15).
	measureRenderedHeight := func(rms float32) int {
		settings := domain.DefaultSettings()
		settings.Language = domain.LanguageChinese
		settings.LiveStreaming = false
		settings.Theme = domain.ThemeDark
		ctrl := newFakeController(domain.AppSnapshot{
			Settings: settings,
			Capsule: domain.CapsuleState{
				Phase:    domain.CapsuleListening,
				Mode:     domain.HotkeyPTT,
				Levels:   makeContourLevels(rms),
				Duration: 4 * time.Second,
			},
		})
		tester := ui.NewTesterWith(NewCapsuleView(ctrl, &i18n.Translator{}), capsuleWindowWidth, float32(capsuleCompactHeight), ui.TesterOptions{Dark: true})
		waitUntil(t, tester, time.Second, func() bool { return tester.HasExactText("00:04") })
		waveRect, ok := tester.Find("Waveform")
		if !ok {
			t.Fatal("Waveform element not found")
		}
		if waveRect.W != waveformDefaultWidth {
			t.Fatalf("Waveform width = %.1f, want %.1f", waveRect.W, waveformDefaultWidth)
		}
		for i := range 18 {
			ctrl.Publish(func(s *domain.AppSnapshot) {
				s.Capsule.Levels = makeContourLevels(rms * (0.98 + 0.04*float32(i%2)))
			})
			tester.Advance(50 * time.Millisecond)
		}
		tester.Advance(220 * time.Millisecond)
		return maxOpaqueBarHeight(cloneCapsuleRGBA(tester.Image()), waveRect)
	}

	androidH := measureRenderedHeight(0.030)
	iphoneH := measureRenderedHeight(0.150)
	silenceH := measureRenderedHeight(0.002)
	if androidH < 10 || iphoneH < 10 {
		t.Fatalf("expected lively waveform bars for speech, got androidH=%dpx iphoneH=%dpx", androidH, iphoneH)
	}
	if barRatio := float64(iphoneH) / float64(androidH); barRatio > 1.35 || barRatio < 0.75 {
		t.Fatalf("rendered bar height ratio iPhone/Android = %.2f (iphoneH=%dpx androidH=%dpx), want <= 1.35", barRatio, iphoneH, androidH)
	}
	if silenceH >= androidH-4 {
		t.Fatalf("expected silence (0.002 RMS) much calmer than speech, got silenceH=%dpx androidH=%dpx", silenceH, androidH)
	}
}

func TestWaveformEmbeddedPauseBeadDriftAndReset(t *testing.T) {
	settings := domain.DefaultSettings()
	settings.Language = domain.LanguageChinese
	settings.LiveStreaming = false
	settings.HideCapsuleWhenIdle = false
	settings.Theme = domain.ThemeDark

	ctrl := newFakeController(domain.AppSnapshot{
		Settings: settings,
		Capsule: domain.CapsuleState{
			Phase:    domain.CapsuleListening,
			Mode:     domain.HotkeyPTT,
			Levels:   makeContourLevels(0.030),
			Duration: 3 * time.Second,
		},
	})
	tester := ui.NewTesterWith(NewCapsuleView(ctrl, &i18n.Translator{}), capsuleWindowWidth, float32(capsuleCompactHeight), ui.TesterOptions{Dark: true})
	waitUntil(t, tester, time.Second, func() bool { return tester.HasExactText("00:03") })
	waveRect, ok := tester.Find("Waveform")
	if !ok {
		t.Fatal("Waveform element not found")
	}

	leftEnd := int(waveRect.X + waveRect.W*0.35)
	midStart := int(waveRect.X + waveRect.W*0.35)
	midEnd := int(waveRect.X + waveRect.W*0.72)
	rightStart := int(waveRect.X + waveRect.W*0.78)
	rightEnd := int(waveRect.X + waveRect.W)

	// No emerald bead before any pause chunk pulse.
	tester.Advance(100 * time.Millisecond)
	if hits := countEmeraldBeadPixels(cloneCapsuleRGBA(tester.Image()), int(waveRect.X), rightEnd, waveRect); hits > 0 {
		t.Fatalf("expected 0 emerald pixels before pause pulse, got %d", hits)
	}

	// Trigger pause pulse -> emerald bead blooms near right edge (~0.92).
	ctrl.Publish(func(s *domain.AppSnapshot) {
		s.Capsule.PreparedChunks = 1
		s.Capsule.PreparedChunkPulse = 1
		s.Capsule.Duration = 6 * time.Second
	})
	waitUntil(t, tester, time.Second, func() bool { return tester.HasExactText("00:06") })
	tester.Advance(100 * time.Millisecond)
	if hits := countEmeraldBeadPixels(cloneCapsuleRGBA(tester.Image()), rightStart, rightEnd, waveRect); hits < 6 {
		t.Fatalf("expected freshly bloomed emerald bead on right edge, got %d hits", hits)
	}
	// Ensure standalone preparedChunks label / overflow text is completely gone.
	if _, hasDots := tester.AccessNamed("已后台预识 1 段"); hasDots {
		t.Fatal("standalone capsule.preparedChunksLabel must not be rendered")
	}

	// Advance ~1.1s -> bead drifts leftward into mid section.
	tester.Advance(1100 * time.Millisecond)
	midImg := cloneCapsuleRGBA(tester.Image())
	if hitsMid := countEmeraldBeadPixels(midImg, midStart, midEnd, waveRect); hitsMid < 5 {
		t.Fatalf("expected pause bead to drift into middle segment after 1.1s, got %d hits", hitsMid)
	}
	if hitsRight := countEmeraldBeadPixels(midImg, rightStart, rightEnd, waveRect); hitsRight > 2 {
		t.Fatalf("expected right edge cleared after bead drifted left, got %d hits", hitsRight)
	}

	// Advance past 2.4s lifetime -> bead fades out completely at left edge.
	tester.Advance(1600 * time.Millisecond)
	if hitsEnd := countEmeraldBeadPixels(cloneCapsuleRGBA(tester.Image()), int(waveRect.X), rightEnd, waveRect); hitsEnd > 0 {
		t.Fatalf("expected pause bead fully faded out after 2.4s drift, got %d hits (leftEnd=%d)", hitsEnd, leftEnd)
	}

	// Starting a new recording clears any lingering bead immediately.
	ctrl.Publish(func(s *domain.AppSnapshot) {
		s.Capsule.PreparedChunks = 2
		s.Capsule.PreparedChunkPulse = 2
	})
	tester.Advance(80 * time.Millisecond)
	if hits := countEmeraldBeadPixels(cloneCapsuleRGBA(tester.Image()), rightStart, rightEnd, waveRect); hits < 6 {
		t.Fatalf("expected second emerald bead spawned before reset, got %d hits", hits)
	}
	ctrl.Publish(func(s *domain.AppSnapshot) {
		s.Capsule = domain.CapsuleState{Phase: domain.CapsuleIdle}
	})
	waitUntil(t, tester, time.Second, func() bool { return tester.HasText("准备录音") })
	ctrl.Publish(func(s *domain.AppSnapshot) {
		s.Capsule = domain.CapsuleState{
			Phase:    domain.CapsuleListening,
			Mode:     domain.HotkeyPTT,
			Levels:   makeContourLevels(0.030),
			Duration: 0,
		}
	})
	waitUntil(t, tester, time.Second, func() bool { return tester.HasExactText("00:00") })
	tester.Advance(80 * time.Millisecond)
	if hits := countEmeraldBeadPixels(cloneCapsuleRGBA(tester.Image()), int(waveRect.X), rightEnd, waveRect); hits > 0 {
		t.Fatalf("expected stale pause beads cleared on new recording session, got %d hits", hits)
	}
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
	if waveRect.W != waveformDefaultWidth {
		t.Fatalf("expected widened waveform width %.1f, got %.1f", waveformDefaultWidth, waveRect.W)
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
		return tester.HasExactText("00:07")
	})
	if _, hasDots := tester.AccessNamed("已后台预识 1 段"); hasDots {
		t.Fatal("standalone capsule.preparedChunksLabel must not be rendered")
	}
	tester.Advance(260 * time.Millisecond)
	speechImg := cloneCapsuleRGBA(tester.Image())
	speechH := maxOpaqueBarHeight(speechImg, waveRect)
	if speechH < silentH+4 || speechH < 10 {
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

func saveWaveformShotPNG(t *testing.T, tester *ui.Tester, dir, name string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", dir, err)
	}
	img := tester.Image()
	b := img.Bounds()
	var maxEdgeA uint8
	for x := b.Min.X; x < b.Max.X; x++ {
		maxEdgeA = max(maxEdgeA, img.RGBAAt(x, b.Min.Y).A, img.RGBAAt(x, b.Max.Y-1).A)
	}
	for y := b.Min.Y; y < b.Max.Y; y++ {
		maxEdgeA = max(maxEdgeA, img.RGBAAt(b.Min.X, y).A, img.RGBAAt(b.Max.X-1, y).A)
	}
	if maxEdgeA > 4 {
		t.Fatalf("%s: clipped window edge (maxEdgeA=%d > 4)", name, maxEdgeA)
	}
	path := filepath.Join(dir, name)
	f, err := os.Create(path)
	if err != nil {
		t.Fatalf("create %s: %v", path, err)
	}
	if err := png.Encode(f, img); err != nil {
		_ = f.Close()
		t.Fatalf("encode %s: %v", path, err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("close %s: %v", path, err)
	}
}

func TestExportWaveformPolishScreenshots(t *testing.T) {
	dir := os.Getenv("WAVEFORM_POLISH_SHOTS")
	if dir == "" {
		t.Skip("set WAVEFORM_POLISH_SHOTS to export waveform polish screenshots")
	}

	makeCtrl := func(dark bool, rms float32, dur time.Duration, micName string) *fakeController {
		settings := domain.DefaultSettings()
		settings.Language = domain.LanguageChinese
		settings.LiveStreaming = false
		settings.AutoPolish = true
		if dark {
			settings.Theme = domain.ThemeDark
		} else {
			settings.Theme = domain.ThemeLight
		}
		return newFakeController(domain.AppSnapshot{
			Settings: settings,
			Capsule: domain.CapsuleState{
				Phase:         domain.CapsuleListening,
				Mode:          domain.HotkeyPTT,
				Levels:        makeContourLevels(rms),
				Duration:      dur,
				Language:      "zh",
				AudioSource:   "lan",
				STTRoute:      "local",
				MicDeviceName: micName,
			},
		})
	}

	pumpLevels := func(tester *ui.Tester, ctrl *fakeController, rms float32, frames int) {
		for i := range frames {
			ctrl.Publish(func(s *domain.AppSnapshot) {
				s.Capsule.Levels = makeContourLevels(rms * (0.94 + 0.12*float32(i%3)/2.0))
			})
			tester.Advance(50 * time.Millisecond)
		}
	}

	// 1. Dark mode, Android low RMS 0.03 + 1 drifting bead + 1 freshly bloomed emerald bead.
	{
		ctrl := makeCtrl(true, 0.030, 14*time.Second, "MEIZU 21 Pro")
		tester := ui.NewTesterWith(NewCapsuleView(ctrl, &i18n.Translator{}), capsuleWindowWidth, float32(capsuleCompactHeight), ui.TesterOptions{Dark: true})
		waitUntil(t, tester, time.Second, func() bool { return tester.HasExactText("00:14") })
		pumpLevels(tester, ctrl, 0.030, 12)
		ctrl.Publish(func(s *domain.AppSnapshot) {
			s.Capsule.PreparedChunks = 1
			s.Capsule.PreparedChunkPulse = 1
		})
		tester.Advance(80 * time.Millisecond)
		pumpLevels(tester, ctrl, 0.030, 18) // ~900ms drift for first bead
		ctrl.Publish(func(s *domain.AppSnapshot) {
			s.Capsule.PreparedChunks = 2
			s.Capsule.PreparedChunkPulse = 2
			s.Capsule.Duration = 16 * time.Second
		})
		waitUntil(t, tester, time.Second, func() bool { return tester.HasExactText("00:16") })
		tester.Advance(140 * time.Millisecond) // fresh bloom on right edge (~140ms)
		saveWaveformShotPNG(t, tester, dir, "01-capsule-waveform-android-rms003-dark.png")
	}

	// 2. Dark mode, iPhone high RMS 0.15 — verify balanced amplitude vs Android 0.03, no clipping.
	{
		ctrl := makeCtrl(true, 0.150, 16*time.Second, "iPhone 16 Pro")
		tester := ui.NewTesterWith(NewCapsuleView(ctrl, &i18n.Translator{}), capsuleWindowWidth, float32(capsuleCompactHeight), ui.TesterOptions{Dark: true})
		waitUntil(t, tester, time.Second, func() bool { return tester.HasExactText("00:16") })
		pumpLevels(tester, ctrl, 0.150, 18)
		tester.Advance(160 * time.Millisecond)
		saveWaveformShotPNG(t, tester, dir, "02-capsule-waveform-iphone-rms015-dark.png")
	}

	// 3. Light mode, waveform + drifting + freshly bloomed emerald pause beads.
	{
		ctrl := makeCtrl(false, 0.080, 12*time.Second, "iPhone 16 Pro")
		tester := ui.NewTesterWith(NewCapsuleView(ctrl, &i18n.Translator{}), capsuleWindowWidth, float32(capsuleCompactHeight), ui.TesterOptions{Dark: false})
		waitUntil(t, tester, time.Second, func() bool { return tester.HasExactText("00:12") })
		pumpLevels(tester, ctrl, 0.080, 10)
		ctrl.Publish(func(s *domain.AppSnapshot) {
			s.Capsule.PreparedChunks = 1
			s.Capsule.PreparedChunkPulse = 1
		})
		tester.Advance(80 * time.Millisecond)
		pumpLevels(tester, ctrl, 0.080, 18)
		ctrl.Publish(func(s *domain.AppSnapshot) {
			s.Capsule.PreparedChunks = 2
			s.Capsule.PreparedChunkPulse = 2
			s.Capsule.Duration = 14 * time.Second
		})
		waitUntil(t, tester, time.Second, func() bool { return tester.HasExactText("00:14") })
		tester.Advance(130 * time.Millisecond)
		saveWaveformShotPNG(t, tester, dir, "03-capsule-waveform-pause-dot-light.png")
	}

	// 4. Dark mode, silence room noise floor (0.002 RMS) stays calm without false amplification.
	{
		ctrl := makeCtrl(true, 0.002, 5*time.Second, "MEIZU 21 Pro")
		tester := ui.NewTesterWith(NewCapsuleView(ctrl, &i18n.Translator{}), capsuleWindowWidth, float32(capsuleCompactHeight), ui.TesterOptions{Dark: true})
		waitUntil(t, tester, time.Second, func() bool { return tester.HasExactText("00:05") })
		pumpLevels(tester, ctrl, 0.002, 16)
		tester.Advance(180 * time.Millisecond)
		saveWaveformShotPNG(t, tester, dir, "04-capsule-waveform-silence-idle-dark.png")
	}
}

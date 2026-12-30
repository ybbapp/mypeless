package overlay

import (
	"image"
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
)

const u100CapsuleShotDir = "/tmp/mypeless-u100-shots"

func cloneCapsuleRGBA(src *image.RGBA) *image.RGBA {
	dst := image.NewRGBA(src.Bounds())
	copy(dst.Pix, src.Pix)
	return dst
}

func countCapsulePixelDiffs(a, b *image.RGBA) int {
	ba := a.Bounds()
	diffs := 0
	for y := ba.Min.Y; y < ba.Max.Y; y++ {
		for x := ba.Min.X; x < ba.Max.X; x++ {
			if a.RGBAAt(x, y) != b.RGBAAt(x, y) {
				diffs++
			}
		}
	}
	return diffs
}

func saveCapsuleShotPNG(t *testing.T, tester *ui.Tester, name string) {
	t.Helper()
	if err := os.MkdirAll(u100CapsuleShotDir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", u100CapsuleShotDir, err)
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
	path := filepath.Join(u100CapsuleShotDir, name)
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

func TestPreparedDotsSpecAndOverflow(t *testing.T) {
	cases := []struct {
		count    int
		dots     int
		overflow string
	}{
		{0, 0, ""},
		{1, 1, ""},
		{2, 2, ""},
		{5, 5, ""},
		{6, 5, "·6"},
		{12, 5, "·12"},
	}
	for _, tc := range cases {
		dots, ov := preparedDotsSpec(tc.count)
		if dots != tc.dots || ov != tc.overflow {
			t.Fatalf("preparedDotsSpec(%d) = (%d, %q), want (%d, %q)", tc.count, dots, ov, tc.dots, tc.overflow)
		}
	}
}

func TestFinalRevealTimelineProgression(t *testing.T) {
	var tl *ui.Timeline
	var opacity, sweep *ui.Memo[float32]
	ui.NewTester(func() {
		tl, opacity, sweep = newFinalRevealTimeline()
	}, 120, 80)

	tl.Seek(0)
	if opacity.Get() > 0.10 || sweep.Get() != 0 {
		t.Fatalf("expected low start opacity and zero sweep at t=0, got op=%.3f sweep=%.3f", opacity.Get(), sweep.Get())
	}
	tl.Seek(95 * time.Millisecond)
	if opacity.Get() <= 0.30 || opacity.Get() >= 0.99 || sweep.Get() <= 0.20 || sweep.Get() >= 0.99 {
		t.Fatalf("expected mid-reveal progress at 95ms, got op=%.3f sweep=%.3f", opacity.Get(), sweep.Get())
	}
	tl.Seek(260 * time.Millisecond)
	if opacity.Get() != 1 || sweep.Get() != 1 {
		t.Fatalf("expected settled reveal at 260ms, got op=%.3f sweep=%.3f", opacity.Get(), sweep.Get())
	}
}

func TestCapsulePreparedChunkPulseCompactAndFinalReveal(t *testing.T) {
	baseGoroutines := runtime.NumGoroutine()
	waveLevels := []float32{0.18, 0.42, 0.78, 0.94, 0.68, 0.52, 0.88, 0.74, 0.40, 0.62, 0.85, 0.56, 0.34, 0.48}

	// 1. Default mode (LiveStreaming=false): stays 46px compact, triggers glowing micro-dots on PreparedChunkPulse.
	for _, dark := range []bool{true, false} {
		settings := domain.DefaultSettings()
		settings.Language = domain.LanguageChinese
		settings.AutoPolish = true
		settings.LiveStreaming = false
		settings.HideCapsuleWhenIdle = false
		if dark {
			settings.Theme = domain.ThemeDark
		} else {
			settings.Theme = domain.ThemeLight
		}

		ctrl := newFakeController(domain.AppSnapshot{
			Settings: settings,
			Capsule: domain.CapsuleState{
				Phase:       domain.CapsuleListening,
				Mode:        domain.HotkeyPTT,
				Levels:      waveLevels,
				Duration:    12 * time.Second,
				Language:    "zh-CN",
				AudioSource: "local",
				STTRoute:    "local",
			},
		})
		_, wantH := desiredCapsuleSize(ctrl.Snapshot().Capsule)
		if wantH != capsuleCompactHeight {
			t.Fatalf("expected compact capsule height %d in default mode, got %d", capsuleCompactHeight, wantH)
		}

		tester := ui.NewTesterWith(NewCapsuleView(ctrl, &i18n.Translator{}), capsuleWindowWidth, float32(capsuleCompactHeight), ui.TesterOptions{Dark: dark})
		waitUntil(t, tester, time.Second, func() bool { return tester.HasExactText("00:12") })

		// No prepared dots yet before first pause chunk.
		if _, found := tester.Find("已后台预识"); found {
			t.Fatal("prepared dots should stay hidden when PreparedChunks == 0")
		}

		// Publish 2 prepared chunks with pulse=2 -> dot indicator appears with accessible label, zero verbose text.
		ctrl.Publish(func(s *domain.AppSnapshot) {
			s.Capsule.PreparedChunks = 2
			s.Capsule.PreparedChunkPulse = 2
			s.Capsule.Duration = 16 * time.Second
		})
		waitUntil(t, tester, time.Second, func() bool {
			_, ok := tester.AccessNamed("已后台预识 2 段")
			return ok && tester.HasExactText("00:16")
		})
		if dotsRect, ok := tester.Find("已后台预识 2 段"); !ok || dotsRect.W > 56 {
			t.Fatalf("expected compact micro-dot indicator (width <= 56px), ok=%v rect=%+v", ok, dotsRect)
		}
		if tester.HasText("已后台识别") {
			t.Fatalf("compact pill must not render verbose engineering copy, texts=%v", tester.Texts())
		}
		if _, h := desiredCapsuleSize(ctrl.Snapshot().Capsule); h != capsuleCompactHeight {
			t.Fatalf("prepared chunks must preserve compact height %d, got %d", capsuleCompactHeight, h)
		}

		// Peak pulse frame (~110ms) vs settled frame (~700ms).
		tester.Advance(110 * time.Millisecond)
		peakImg := cloneCapsuleRGBA(tester.Image())
		if dark {
			saveCapsuleShotPNG(t, tester, "09-capsule-prepared-pulse-dark.png")
		} else {
			saveCapsuleShotPNG(t, tester, "10-capsule-prepared-pulse-light.png")
		}
		tester.Advance(650 * time.Millisecond)
		settledImg := cloneCapsuleRGBA(tester.Image())
		if diff := countCapsulePixelDiffs(peakImg, settledImg); diff < 25 {
			t.Fatalf("expected PreparedChunkPulse glow animation to visibly change pixels (dark=%v), got %d diffs", dark, diff)
		}

		// Overflow (>5 chunks) renders compact micro-tag without clipping.
		ctrl.Publish(func(s *domain.AppSnapshot) {
			s.Capsule.PreparedChunks = 7
			s.Capsule.PreparedChunkPulse = 7
		})
		waitUntil(t, tester, time.Second, func() bool {
			_, ok := tester.AccessNamed("已后台预识 7 段")
			return ok
		})
		tester.Advance(120 * time.Millisecond)
		assertCleanReactivity(t, tester)
	}

	// 2. Final-draft smooth reveal in CapsulePolishing (default non-streaming mode, dark + light).
	for _, dark := range []bool{true, false} {
		settings := domain.DefaultSettings()
		settings.Language = domain.LanguageChinese
		settings.AutoPolish = true
		settings.LiveStreaming = false
		settings.HideCapsuleWhenIdle = false
		if dark {
			settings.Theme = domain.ThemeDark
		} else {
			settings.Theme = domain.ThemeLight
		}

		ctrl := newFakeController(domain.AppSnapshot{
			Settings: settings,
			Capsule: domain.CapsuleState{
				Phase:      domain.CapsulePolishing,
				Mode:       domain.HotkeyPTT,
				Stage:      domain.StageAIWaiting,
				AIProvider: "codex",
				AIModel:    "gpt-6-luna",
			},
		})
		tester := ui.NewTesterWith(NewCapsuleView(ctrl, &i18n.Translator{}), capsuleWindowWidth, capsuleWindowHeight, ui.TesterOptions{Dark: dark})
		waitUntil(t, tester, time.Second, func() bool {
			return tester.HasText("等待 AI 响应")
		})

		// Polished final text arrives -> immediately present in tree (zero blocking of injection), smoothly revealed over ~230ms.
		ctrl.Publish(func(s *domain.AppSnapshot) {
			s.Capsule.Stage = domain.StageAIStreaming
			s.Capsule.PolishedText = "明天下午三点开产品评审会，重点确认语音输入动效和发布节奏。"
		})
		waitUntil(t, tester, time.Second, func() bool {
			return tester.HasText("明天下午三点开产品评审会")
		})
		imgStart := cloneCapsuleRGBA(tester.Image())

		tester.Advance(90 * time.Millisecond)
		imgMid := cloneCapsuleRGBA(tester.Image())
		if dark {
			saveCapsuleShotPNG(t, tester, "11-capsule-final-reveal-mid-dark.png")
		} else {
			saveCapsuleShotPNG(t, tester, "13-capsule-final-reveal-mid-light.png")
		}

		tester.Advance(190 * time.Millisecond)
		imgDone := cloneCapsuleRGBA(tester.Image())
		if dark {
			saveCapsuleShotPNG(t, tester, "12-capsule-final-reveal-done-dark.png")
		}
		if diff := countCapsulePixelDiffs(imgStart, imgDone); diff < 120 {
			t.Fatalf("expected final reveal fade+sweep to visibly progress from start to settled (dark=%v), got %d diffs", dark, diff)
		}
		if diff := countCapsulePixelDiffs(imgMid, imgDone); diff < 40 {
			t.Fatalf("expected mid-reveal sweep to settle cleanly by 280ms (dark=%v), got %d diffs", dark, diff)
		}

		// Transition back to idle cleanly with zero lingering animations.
		ctrl.Publish(func(s *domain.AppSnapshot) {
			s.Capsule = domain.CapsuleState{Phase: domain.CapsuleIdle}
		})
		waitUntil(t, tester, time.Second, func() bool {
			return tester.HasText("准备录音")
		})
		tester.Advance(200 * time.Millisecond)
		assertCleanReactivity(t, tester)
	}

	// 3. LiveStreaming=true hides prepared chunk dots and keeps Live Canvas behavior intact.
	{
		settings := domain.DefaultSettings()
		settings.Language = domain.LanguageChinese
		settings.AutoPolish = true
		settings.LiveStreaming = true
		ctrl := newFakeController(domain.AppSnapshot{
			Settings: settings,
			Capsule: domain.CapsuleState{
				Phase:              domain.CapsuleListening,
				Mode:               domain.HotkeyPTT,
				Levels:             waveLevels,
				Duration:           9 * time.Second,
				PreparedChunks:     2,
				PreparedChunkPulse: 2,
				PartialText:        "正在边说边写测试",
			},
		})
		tester := ui.NewTester(NewCapsuleView(ctrl, &i18n.Translator{}), capsuleWindowWidth, capsuleWindowHeight)
		waitUntil(t, tester, time.Second, func() bool {
			return tester.HasText("正在边说边写测试")
		})
		if _, found := tester.AccessNamed("已后台预识 2 段"); found {
			t.Fatal("prepared chunk dots must stay hidden when LiveStreaming=true")
		}
		assertCleanReactivity(t, tester)
	}

	if got := runtime.NumGoroutine(); got > baseGoroutines+12 {
		t.Fatalf("unexpected goroutine growth: before=%d after=%d", baseGoroutines, got)
	}
}

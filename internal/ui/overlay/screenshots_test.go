package overlay

import (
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

const screenshotOutputDir = "/tmp/mypeless-ui-shots"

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

	renderShot := func(name string, snap domain.AppSnapshot, h int, readyText string) {
		t.Helper()
		ctrl := newFakeController(snap)
		tester := ui.NewTester(NewCapsuleView(ctrl, &i18n.Translator{}), capsuleWindowWidth, float32(h))
		waitUntil(t, tester, time.Second, func() bool {
			return tester.HasText(readyText)
		})
		tester.Advance(180 * time.Millisecond)
		saveAndAssertPNG(name, tester)
		assertCleanReactivity(t, tester)
	}

	zhDark := domain.DefaultSettings()
	zhDark.Language = domain.LanguageChinese
	zhDark.Theme = domain.ThemeDark
	zhDark.HideCapsuleWhenIdle = false

	zhLight := zhDark
	zhLight.Theme = domain.ThemeLight

	enDark := domain.DefaultSettings()
	enDark.Language = domain.LanguageEnglish
	enDark.Theme = domain.ThemeDark
	enDark.HideCapsuleWhenIdle = false

	enLight := enDark
	enLight.Theme = domain.ThemeLight

	waveLevels := []float32{0.18, 0.34, 0.62, 0.88, 0.96, 0.70, 0.45, 0.82, 0.92, 0.64, 0.38, 0.76, 0.52, 0.30}

	// 1. Idle (Dark & Light)
	renderShot("capsule-idle-dark", domain.AppSnapshot{
		Settings: zhDark,
		Capsule:  domain.CapsuleState{Phase: domain.CapsuleIdle},
	}, capsuleCompactHeight, "准备录音")

	renderShot("capsule-idle-light", domain.AppSnapshot{
		Settings: enLight,
		Capsule:  domain.CapsuleState{Phase: domain.CapsuleIdle},
	}, capsuleCompactHeight, "Ready to record")

	// 2. Listening waveform compact (Dark & Light)
	renderShot("capsule-listening-dark", domain.AppSnapshot{
		Settings: zhDark,
		Capsule: domain.CapsuleState{
			Phase:       domain.CapsuleListening,
			Mode:        domain.HotkeyPTT,
			Levels:      waveLevels,
			Duration:    14 * time.Second,
			Language:    "zh-CN",
			AudioSource: "local",
			STTRoute:    "local",
		},
	}, capsuleCompactHeight, "00:14")

	renderShot("capsule-listening-light", domain.AppSnapshot{
		Settings: zhLight,
		Capsule: domain.CapsuleState{
			Phase:       domain.CapsuleListening,
			Mode:        domain.HotkeyTranslate,
			Levels:      waveLevels,
			Duration:    27 * time.Second,
			Language:    "auto",
			AudioSource: "lan",
			STTRoute:    "cloud",
		},
	}, capsuleCompactHeight, "00:27")

	// 3. Listening + Live Streaming Subtitles (Dark & Light)
	renderShot("capsule-listening-subtitle-dark", domain.AppSnapshot{
		Settings: zhDark,
		Capsule: domain.CapsuleState{
			Phase:       domain.CapsuleListening,
			Mode:        domain.HotkeyPTT,
			Levels:      waveLevels,
			Duration:    18 * time.Second,
			PartialText: "帮我整理一下今天下午的产品评审结论，重点标出 Mypeless 实时流式字幕和局域网手机麦的发布节奏。",
			Language:    "zh-CN",
			AudioSource: "lan",
			STTRoute:    "local",
		},
	}, capsuleWindowHeight, "实时流式字幕")

	renderShot("capsule-listening-subtitle-light", domain.AppSnapshot{
		Settings: enLight,
		Capsule: domain.CapsuleState{
			Phase:       domain.CapsuleListening,
			Mode:        domain.HotkeyPTT,
			Levels:      waveLevels,
			Duration:    22 * time.Second,
			PartialText: "Let's ship the refreshed Dynamic Island capsule with live streaming subtitles and direct LAN phone microphone support.",
			Language:    "auto",
			AudioSource: "local",
			STTRoute:    "cloud",
		},
	}, capsuleWindowHeight, "live streaming subtitles")

	// 4. Transcribing (retaining PartialText)
	renderShot("capsule-transcribing-dark", domain.AppSnapshot{
		Settings: zhDark,
		Capsule: domain.CapsuleState{
			Phase:       domain.CapsuleTranscribing,
			PartialText: "请确认所有数据均保留在局域网内，音频不出内网。",
			AudioSource: "lan",
			STTRoute:    "local",
		},
	}, capsuleWindowHeight, "正在转写…")

	// 5. Polishing + Space skip chip + draft preview (Dark & Light)
	renderShot("capsule-polishing-skip-dark", domain.AppSnapshot{
		Settings: zhDark,
		Capsule: domain.CapsuleState{
			Phase:         domain.CapsulePolishing,
			CanSkipPolish: true,
			PartialText:   "嗯就是说这个方案我们可以先发一版给大家试用看看具体的延迟和准确率",
		},
	}, capsuleWindowHeight, "跳过润色直接上屏")

	renderShot("capsule-polishing-skip-light", domain.AppSnapshot{
		Settings: enLight,
		Capsule: domain.CapsuleState{
			Phase:         domain.CapsulePolishing,
			CanSkipPolish: true,
			PartialText:   "um yeah let's ship this release today and collect feedback from the design team",
		},
	}, capsuleWindowHeight, "Skip polish")

	// 6. Success (Dark & Light) & Error (Dark)
	renderShot("capsule-success-dark", domain.AppSnapshot{
		Settings: zhDark,
		Capsule:  domain.CapsuleState{Phase: domain.CapsuleSuccess},
	}, capsuleCompactHeight, "已完成")

	renderShot("capsule-success-light", domain.AppSnapshot{
		Settings: enLight,
		Capsule:  domain.CapsuleState{Phase: domain.CapsuleSuccess},
	}, capsuleCompactHeight, "Done")

	// 7. Fast-path & Polish-skipped Success (Dark & Light)
	renderShot("capsule-fastpath-dark", domain.AppSnapshot{
		Settings: zhDark,
		Capsule: domain.CapsuleState{
			Phase:   domain.CapsuleSuccess,
			Message: domain.Message{Key: "capsule.fastPathSuccess"},
		},
	}, capsuleCompactHeight, "快速直出 · 无需润色")

	renderShot("capsule-fastpath-light", domain.AppSnapshot{
		Settings: enLight,
		Capsule: domain.CapsuleState{
			Phase:   domain.CapsuleSuccess,
			Message: domain.Message{Key: "capsule.fastPathSuccess"},
		},
	}, capsuleCompactHeight, "Fast path · No polish needed")

	renderShot("capsule-polish-skipped-dark", domain.AppSnapshot{
		Settings: zhDark,
		Capsule: domain.CapsuleState{
			Phase:   domain.CapsuleSuccess,
			Message: domain.Message{Key: "capsule.polishSkipped"},
		},
	}, capsuleCompactHeight, "已跳过润色 · 原文上屏")

	renderShot("capsule-error-dark", domain.AppSnapshot{
		Settings: enDark,
		Capsule: domain.CapsuleState{
			Phase:   domain.CapsuleError,
			Message: domain.Message{Key: "capsule.errors.stt_invalid_key"},
		},
	}, capsuleCompactHeight, "Check STT key")

	// 8. Manual-copy floating popover when target window switched (Dark & Light)
	renderShot("capsule-manual-copy-dark", domain.AppSnapshot{
		Settings: zhDark,
		Capsule: domain.CapsuleState{
			Phase:           domain.CapsuleSuccess,
			NeedsManualCopy: true,
			ResultText:      "刚才讨论的新版语音输入发布节奏已经整理好了，今天先把灵动岛浮窗、双击按住热键和局域网手机麦稳定版合并上线，明天再统一回归测试。",
		},
	}, capsuleManualCopyHeight, "窗口已切换 · 已存入历史")

	renderShot("capsule-manual-copy-light", domain.AppSnapshot{
		Settings: zhLight,
		Capsule: domain.CapsuleState{
			Phase:           domain.CapsuleSuccess,
			NeedsManualCopy: true,
			ResultText:      "刚才讨论的新版语音输入发布节奏已经整理好了，今天先把灵动岛浮窗、双击按住热键和局域网手机麦稳定版合并上线，明天再统一回归测试。",
		},
	}, capsuleManualCopyHeight, "窗口已切换 · 已存入历史")
}

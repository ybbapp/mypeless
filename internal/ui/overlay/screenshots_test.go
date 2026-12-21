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

	renderShot("capsule-live-revision", domain.AppSnapshot{
		Settings: zhDark,
		Capsule: domain.CapsuleState{
			Phase: domain.CapsuleListening, Mode: domain.HotkeyPTT, Levels: waveLevels,
			PartialText:  "帮我定后天上午十点的会议",
			LiveRevision: &domain.LiveRevision{Revision: 1, OldText: "明天下午三点", NewText: "后天上午十点"},
		},
	}, capsuleWindowHeight, "已更新")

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
			STTModel:    "Apple Speech",
		},
	}, capsuleWindowHeight, "局域网手机麦")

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
			STTModel:    "whisper-1",
		},
	}, capsuleWindowHeight, "streaming subtitles")

	// 3b. Listening + 3-Line Scrolled Subtitles + AI Model Badge (Dark & Light)
	zhDarkAI := zhDark
	zhDarkAI.AutoPolish = true
	zhLightAI := zhLight
	zhLightAI.AutoPolish = true
	enLightAI := enLight
	enLightAI.AutoPolish = true

	renderShot("capsule-listening-3line-scrolled-dark", domain.AppSnapshot{
		Settings: zhDarkAI,
		Capsule: domain.CapsuleState{
			Phase:       domain.CapsuleListening,
			Mode:        domain.HotkeyPTT,
			Levels:      waveLevels,
			Duration:    34 * time.Second,
			PartialText: "首先感谢大家参加今天的评审会，我们先同步一下上个迭代的语音识别延迟表现，接下来重点讨论新版 Mac 胶囊的三行按行滚动字幕体验，确保超长口述时前两行稳如磐石、只有新起一行时才整行向上滚动，并且右上角清晰展示当前正在使用的 AI 模型。",
			Language:    "zh-CN",
			AudioSource: "local",
			STTRoute:    "local",
			AIProvider:  "openai",
			AIModel:     "gpt-4o-mini",
			STTModel:    "Apple Speech",
		},
	}, capsuleWindowHeight, "GPT-4o Mini · OpenAI")

	renderShot("capsule-listening-3line-scrolled-light", domain.AppSnapshot{
		Settings: enLightAI,
		Capsule: domain.CapsuleState{
			Phase:       domain.CapsuleListening,
			Mode:        domain.HotkeyPTT,
			Levels:      waveLevels,
			Duration:    41 * time.Second,
			PartialText: "Thanks everyone for joining the design review today. We replaced character-by-character trimming with deterministic three-line scrolling so earlier lines stay rock solid while new words flow in smoothly at the bottom line.",
			Language:    "auto",
			AudioSource: "local",
			STTRoute:    "cloud",
			AIProvider:  "deepseek",
			AIModel:     "deepseek-chat",
			STTModel:    "whisper-1",
		},
	}, capsuleWindowHeight, "DeepSeek Chat · DeepSeek")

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
		Settings: zhDarkAI,
		Capsule: domain.CapsuleState{
			Phase:         domain.CapsulePolishing,
			CanSkipPolish: true,
			PartialText:   "嗯就是说这个方案我们可以先发一版给大家试用看看具体的延迟和准确率",
			AIProvider:    "openai",
			AIModel:       "gpt-4o-mini",
		},
	}, capsuleWindowHeight, "跳过润色直接上屏")

	renderShot("capsule-polishing-skip-light", domain.AppSnapshot{
		Settings: enLightAI,
		Capsule: domain.CapsuleState{
			Phase:         domain.CapsulePolishing,
			CanSkipPolish: true,
			PartialText:   "um yeah let's ship this release today and collect feedback from the design team",
			AIProvider:    "openai",
			AIModel:       "gpt-4o-mini",
		},
	}, capsuleWindowHeight, "Skip polish")

	// 5b. Polishing AI Streaming Output + 3-line rolling + Model Badge + Cursor (Dark & Light)
	renderShot("capsule-polishing-stream-dark", domain.AppSnapshot{
		Settings: zhDarkAI,
		Capsule: domain.CapsuleState{
			Phase:         domain.CapsulePolishing,
			Mode:          domain.HotkeyPTT,
			CanSkipPolish: true,
			PartialText:   "嗯就是说这个方案我们可以先灰度发布然后重点观察首字延迟和准确率没问题的话明天全量上线",
			PolishedText:  "本次发布安排如下：\n1. 今天下午先进行小范围灰度发布，重点观察首字延迟与识别准确率；\n2. 收集内部团队反馈并完成回归核查；\n3. 确认各项指标稳定后，明天上午推进全量上线",
			AIProvider:    "deepseek",
			AIModel:       "deepseek-chat",
		},
	}, capsuleWindowHeight, "AI 润色")

	renderShot("capsule-polishing-stream-light", domain.AppSnapshot{
		Settings: zhLightAI,
		Capsule: domain.CapsuleState{
			Phase:         domain.CapsulePolishing,
			Mode:          domain.HotkeyPTT,
			CanSkipPolish: true,
			PartialText:   "嗯就是说这个方案我们可以先灰度发布然后重点观察首字延迟和准确率没问题的话明天全量上线",
			PolishedText:  "本次发布安排如下：\n1. 今天下午先进行小范围灰度发布，重点观察首字延迟与识别准确率；\n2. 收集内部团队反馈并完成回归核查；\n3. 确认各项指标稳定后，明天上午推进全量上线",
			AIProvider:    "deepseek",
			AIModel:       "deepseek-chat",
		},
	}, capsuleWindowHeight, "AI 润色")

	// 5c. Translating AI Streaming Output + Long Model Name Ellipsis (Dark & Light)
	renderShot("capsule-translating-stream-dark", domain.AppSnapshot{
		Settings: zhDarkAI,
		Capsule: domain.CapsuleState{
			Phase:         domain.CapsulePolishing,
			Mode:          domain.HotkeyTranslate,
			CanSkipPolish: true,
			PartialText:   "这个方案我们可以今天先发灰度版本，收集大家对延迟和准确率的反馈。",
			PolishedText:  "We can roll out a staged release today to gather team feedback on latency, streaming polish responsiveness, and recognition accuracy.",
			AIProvider:    "openrouter",
			AIModel:       "anthropic/claude-3.7-sonnet-20250219-extended-thinking",
		},
	}, capsuleWindowHeight, "AI 翻译")

	renderShot("capsule-translating-stream-light", domain.AppSnapshot{
		Settings: enLightAI,
		Capsule: domain.CapsuleState{
			Phase:         domain.CapsulePolishing,
			Mode:          domain.HotkeyTranslate,
			CanSkipPolish: true,
			PartialText:   "We can roll out a staged release today.",
			PolishedText:  "We can roll out a staged release today and collect feedback on latency and accuracy.",
			AIProvider:    "openai",
			AIModel:       "gpt-4o-mini",
		},
	}, capsuleWindowHeight, "AI Translate")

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

	// 8. Sleek recovery bar (Dark & Light, both single-window and drifted original app)
	renderShot("capsule-manual-copy-dark", domain.AppSnapshot{
		Settings: zhDark,
		Capsule: domain.CapsuleState{
			Phase:             domain.CapsuleError,
			NeedsManualCopy:   true,
			CopiedToClipboard: true,
			ResultText:        "刚才讨论的新版语音输入发布节奏已经整理好了，今天先把灵动岛浮窗和恢复条打磨上线。",
		},
	}, capsuleManualCopyHeight, "已复制 · ⌘V 粘贴")

	renderShot("capsule-manual-copy-light", domain.AppSnapshot{
		Settings: zhLight,
		Capsule: domain.CapsuleState{
			Phase:             domain.CapsuleError,
			NeedsManualCopy:   true,
			CopiedToClipboard: true,
			FocusDrifted:      true,
			ReturnAppName:     "Herdr",
			ResultText:        "刚才讨论的新版语音输入发布节奏已经整理好了，今天先把灵动岛浮窗和恢复条打磨上线。",
		},
	}, capsuleManualCopyHeight, "插回 Herdr")

	// 9. Focus drifted during listening with one-click return pill (Dark & Light)
	renderShot("capsule-focus-drift-dark", domain.AppSnapshot{
		Settings: zhDark,
		Capsule: domain.CapsuleState{
			Phase:         domain.CapsuleListening,
			Mode:          domain.HotkeyPTT,
			Levels:        waveLevels,
			Duration:      16 * time.Second,
			Language:      "zh-CN",
			FocusDrifted:  true,
			ReturnAppName: "Herdr",
		},
	}, capsuleCompactHeight, "回到 Herdr")

	renderShot("capsule-focus-drift-light", domain.AppSnapshot{
		Settings: enLight,
		Capsule: domain.CapsuleState{
			Phase:         domain.CapsuleListening,
			Mode:          domain.HotkeyPTT,
			Levels:        waveLevels,
			Duration:      16 * time.Second,
			Language:      "en-US",
			FocusDrifted:  true,
			ReturnAppName: "Cursor",
		},
	}, capsuleCompactHeight, "Back to Cursor")
}

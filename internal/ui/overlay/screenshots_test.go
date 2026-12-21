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
	}, capsuleTypewriterMaxHeight, "GPT-4o Mini · OpenAI")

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
	}, capsuleTypewriterMaxHeight, "DeepSeek Chat · DeepSeek")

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

	// 5b. Polishing AI Streaming Output + Typewriter Paper + Model Badge + Cursor (Dark & Light)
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
	}, capsuleTypewriterMaxHeight, "AI 润色")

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
	}, capsuleTypewriterMaxHeight, "AI 润色")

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

const typewriterScreenshotDir = "/tmp/mypeless-typewriter-shots"

func TestTypewriterPaperScreenshots(t *testing.T) {
	if err := os.MkdirAll(typewriterScreenshotDir, 0o755); err != nil {
		t.Fatalf("create typewriter screenshot dir: %v", err)
	}

	saveShot := func(name string, tester *ui.Tester) {
		t.Helper()
		img := tester.Image()
		b := img.Bounds()
		if b.Dx() <= 0 || b.Dy() <= 0 {
			t.Fatalf("%s: empty image bounds %v", name, b)
		}
		// Verify transparent window perimeter (no hard-clipped shadows or layout overflow).
		var maxEdgeA uint8
		for x := b.Min.X; x < b.Max.X; x++ {
			maxEdgeA = max(maxEdgeA, img.RGBAAt(x, b.Min.Y).A, img.RGBAAt(x, b.Max.Y-1).A)
		}
		for y := b.Min.Y; y < b.Max.Y; y++ {
			maxEdgeA = max(maxEdgeA, img.RGBAAt(b.Min.X, y).A, img.RGBAAt(b.Max.X-1, y).A)
		}
		if maxEdgeA > 4 {
			t.Fatalf("%s: shadow or content clipped at window edge (maxEdgeA=%d > 4)", name, maxEdgeA)
		}

		path := filepath.Join(typewriterScreenshotDir, name+".png")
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
	}

	zhDark := domain.DefaultSettings()
	zhDark.Language = domain.LanguageChinese
	zhDark.Theme = domain.ThemeDark
	zhDark.AutoPolish = true
	zhDark.LiveCanvas = true
	zhDark.HideCapsuleWhenIdle = false

	zhLight := zhDark
	zhLight.Theme = domain.ThemeLight

	enLight := zhLight
	enLight.Language = domain.LanguageEnglish

	waveLevels := []float32{0.18, 0.34, 0.62, 0.88, 0.96, 0.70, 0.45, 0.82, 0.92, 0.64, 0.38, 0.76, 0.52, 0.30}

	longCanvas := &domain.SubtitleCanvas{
		SessionID:  "tw-shot-1",
		Epoch:      1,
		DocVersion: 12,
		Segments: []domain.SubtitleSegment{
			{
				ID:          "s1",
				DisplayText: "先同步一下今天的需求评审结论：我们为 Mypeless 的长段语音输入设计了「打字机纸页」悬浮窗。\n当口述不超过三行时，胶囊保持极简紧凑形态，不增加任何额外视觉负担。\n一旦内容超过三行，旧句子会像真实打字机的纸张一样，从底部三行滚筒区平滑送入上方纸页区。\n上方纸页区采用更柔和的纸张层级与 1.48 舒适行高，随着口述从下往上自然生长，窗口底部锚点始终稳稳固定。\n达到最大高度上限后，纸页区自动贴底滚动，也支持随时用滚轮向上翻阅前面已经产出的文字。\n如果用户发现前面某个词识别不准，点击纸页区就能直接原地修改，完全不会打断正在进行的录音。",
				State:       domain.SegmentEdited,
				Spans: []domain.CanvasSpan{
					{Text: "先同步一下今天的需求评审结论：我们为 ", Kind: "text"},
					{Text: "Mypeless", Kind: "term", Source: domain.TermSourceVocab},
					{Text: " 的长段语音输入设计了「打字机纸页」悬浮窗。\n当口述不超过三行时，胶囊保持极简紧凑形态，不增加任何额外视觉负担。\n一旦内容超过三行，旧句子会像真实打字机的纸张一样，从底部三行滚筒区平滑送入上方纸页区。\n上方纸页区采用更柔和的纸张层级与 1.48 舒适行高，随着口述从下往上自然生长，窗口底部锚点始终稳稳固定。\n达到最大高度上限后，纸页区自动贴底滚动，也支持随时用滚轮向上翻阅前面已经产出的文字。\n如果用户发现前面某个词识别不准，点击纸页区就能直接原地修改，完全不会打断正在进行的录音。", Kind: "text"},
				},
			},
			{
				ID:          "s2",
				DisplayText: "\n传给 Codex 和目标应用的始终是同一份连续统一的文稿，\n让你在连续说话两三分钟的时候，随时清楚如果现在立刻结束，\n最终会输出哪些完整且校准好的文字。",
				State:       domain.SegmentListening,
				Spans: []domain.CanvasSpan{
					{Text: "\n传给 ", Kind: "text"},
					{Text: "Codex", Kind: "term", Source: domain.TermSourceVocab},
					{Text: " 和目标应用的始终是同一份连续统一的文稿，\n让你在连续说话两三分钟的时候，随时清楚如果现在立刻结束，\n最终会输出哪些完整且校准好的文字。", Kind: "raw"},
				},
			},
		},
		AgentStatus: domain.AgentCanvasStatus{
			Busy:          false,
			Driver:        "codex",
			Model:         "gpt-6-luna",
			TurnCount:     3,
			ContextTokens: 1680,
			CacheHitPct:   95,
		},
	}

	// 1. Compact 3-line baseline (Dark) — zero paper sheet overhead.
	compactSnap := domain.AppSnapshot{
		Settings: zhDark,
		Capsule: domain.CapsuleState{
			Phase:       domain.CapsuleListening,
			Mode:        domain.HotkeyPTT,
			Levels:      waveLevels,
			Duration:    12 * time.Second,
			Language:    "zh-CN",
			AudioSource: "local",
			STTRoute:    "local",
			STTModel:    "Apple Speech",
			PartialText: "第一行短文本保持极简紧凑胶囊。\n第二行没有任何额外纸页高度。\n第三行结束后才平滑吐出纸页。",
		},
	}
	_, compactH := desiredCapsuleSize(compactSnap.Capsule)
	compactTester := ui.NewTesterWith(NewCapsuleView(newFakePaperController(compactSnap), &i18n.Translator{}), capsuleWindowWidth, float32(compactH), ui.TesterOptions{Dark: true})
	waitUntil(t, compactTester, time.Second, func() bool { return compactTester.HasText("第三行结束后才平滑吐出纸页。") })
	compactTester.Advance(120 * time.Millisecond)
	saveShot("01-typewriter-compact-3line-dark", compactTester)
	assertCleanReactivity(t, compactTester)

	// 2. Expanded Typewriter Paper (Dark, Live Canvas)
	darkPaperSnap := domain.AppSnapshot{
		Settings: zhDark,
		Capsule: domain.CapsuleState{
			Phase:       domain.CapsuleListening,
			Mode:        domain.HotkeyPTT,
			Levels:      waveLevels,
			Duration:    128 * time.Second,
			Language:    "zh-CN",
			AudioSource: "local",
			STTRoute:    "local",
			AIProvider:  "codex",
			AIModel:     "gpt-6-luna",
			Canvas:      longCanvas,
		},
	}
	_, paperH := desiredCapsuleSize(darkPaperSnap.Capsule)
	darkTester := ui.NewTesterWith(NewCapsuleView(newFakePaperController(darkPaperSnap), &i18n.Translator{}), capsuleWindowWidth, float32(paperH), ui.TesterOptions{Dark: true})
	waitUntil(t, darkTester, time.Second, func() bool {
		return darkTester.HasText("纸页 · 点击可编辑") && darkTester.HasText("最终会输出哪些完整且校准好的文字。")
	})
	darkTester.Advance(160 * time.Millisecond)
	saveShot("02-typewriter-paper-dark", darkTester)
	assertCleanReactivity(t, darkTester)

	// 3. Expanded Typewriter Paper (Light, Live Canvas)
	lightPaperSnap := darkPaperSnap
	lightPaperSnap.Settings = zhLight
	lightTester := ui.NewTesterWith(NewCapsuleView(newFakePaperController(lightPaperSnap), &i18n.Translator{}), capsuleWindowWidth, float32(paperH), ui.TesterOptions{Dark: false})
	waitUntil(t, lightTester, time.Second, func() bool {
		return lightTester.HasText("纸页 · 点击可编辑") && lightTester.HasText("最终会输出哪些完整且校准好的文字。")
	})
	lightTester.Advance(160 * time.Millisecond)
	saveShot("03-typewriter-paper-light", lightTester)
	assertCleanReactivity(t, lightTester)

	// 4. Scrolled-up Typewriter Paper showing "↓ 回到底部" (Dark)
	scrollRect, ok := darkTester.Find("编辑上文")
	if !ok {
		t.Fatalf("missing paper scroll view for scrolled screenshot")
	}
	darkTester.Scroll(ui.Point{X: scrollRect.X + scrollRect.W/2, Y: scrollRect.Y + scrollRect.H/2}, 0, -140)
	darkTester.Frame()
	waitUntil(t, darkTester, time.Second, func() bool { return darkTester.HasText("回到底部") })
	darkTester.Advance(100 * time.Millisecond)
	saveShot("04-typewriter-paper-scrolled-dark", darkTester)
	assertCleanReactivity(t, darkTester)

	// 5. Active Editing State (Dark)
	editDarkTester := ui.NewTesterWith(NewCapsuleView(newFakePaperController(darkPaperSnap), &i18n.Translator{}), capsuleWindowWidth, float32(paperH), ui.TesterOptions{Dark: true})
	waitUntil(t, editDarkTester, time.Second, func() bool { return editDarkTester.HasText("纸页 · 点击可编辑") })
	if err := editDarkTester.Click("编辑上文"); err != nil {
		t.Fatalf("enter dark edit mode: %v", err)
	}
	waitUntil(t, editDarkTester, time.Second, func() bool { return editDarkTester.HasText("编辑中 · 录音继续") && editDarkTester.HasText("完成") })
	editDarkTester.Advance(120 * time.Millisecond)
	saveShot("05-typewriter-paper-editing-dark", editDarkTester)
	assertCleanReactivity(t, editDarkTester)

	// 6. Active Editing State (Light)
	editLightTester := ui.NewTesterWith(NewCapsuleView(newFakePaperController(lightPaperSnap), &i18n.Translator{}), capsuleWindowWidth, float32(paperH), ui.TesterOptions{Dark: false})
	waitUntil(t, editLightTester, time.Second, func() bool { return editLightTester.HasText("纸页 · 点击可编辑") })
	if err := editLightTester.Click("编辑上文"); err != nil {
		t.Fatalf("enter light edit mode: %v", err)
	}
	waitUntil(t, editLightTester, time.Second, func() bool { return editLightTester.HasText("编辑中 · 录音继续") && editLightTester.HasText("完成") })
	editLightTester.Advance(120 * time.Millisecond)
	saveShot("06-typewriter-paper-editing-light", editLightTester)
	assertCleanReactivity(t, editLightTester)

	// 7. English Long Dictation (Light)
	enPaperSnap := domain.AppSnapshot{
		Settings: enLight,
		Capsule: domain.CapsuleState{
			Phase:       domain.CapsuleListening,
			Mode:        domain.HotkeyPTT,
			Levels:      waveLevels,
			Duration:    94 * time.Second,
			Language:    "en-US",
			AudioSource: "local",
			STTRoute:    "cloud",
			AIProvider:  "openai",
			AIModel:     "gpt-4o-mini",
			PartialText: "During longer two- or three-minute voice dictations, seeing only three lines makes it hard to remember what you already said.\nWith the typewriter paper capsule, short dictations stay compact while longer paragraphs feed smoothly upward out of the bottom three-line live carriage.\nThe window stays firmly anchored at the bottom edge so your eyes never lose the live line.\nClick anywhere on the upper paper sheet to make quick inline edits while your microphone keeps recording.\nEverything stays one unified document when sent to your editor or coding agent.",
		},
	}
	_, enPaperH := desiredCapsuleSize(enPaperSnap.Capsule)
	enTester := ui.NewTesterWith(NewCapsuleView(newFakePaperController(enPaperSnap), &i18n.Translator{}), capsuleWindowWidth, float32(enPaperH), ui.TesterOptions{Dark: false})
	waitUntil(t, enTester, time.Second, func() bool {
		return enTester.HasText("Paper · Click to edit") && enTester.HasText("coding agent.")
	})
	enTester.Advance(140 * time.Millisecond)
	saveShot("07-typewriter-paper-english-light", enTester)
	assertCleanReactivity(t, enTester)
}

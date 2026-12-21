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

const stageHUDShotDir = "/tmp/stage-hud-shots"

func TestCapsuleStageHUDTransitionsAndTimers(t *testing.T) {
	fixedNow := time.Date(2026, 12, 21, 9, 0, 0, 0, time.UTC)
	prevClock := stageWallClock
	stageWallClock = func() time.Time { return fixedNow }
	defer func() { stageWallClock = prevClock }()

	settings := domain.DefaultSettings()
	settings.Language = domain.LanguageChinese
	settings.Theme = domain.ThemeDark
	settings.AutoPolish = true

	ctrl := newFakeController(domain.AppSnapshot{
		Settings: settings,
		Capsule: domain.CapsuleState{
			Phase:          domain.CapsuleListening,
			Mode:           domain.HotkeyPTT,
			Stage:          domain.StageSTTConnecting,
			StageStartedAt: fixedNow,
			StageDetail:    "oMLX",
			Levels:         []float32{0.2, 0.5, 0.8, 0.4},
			Duration:       2 * time.Second,
			Language:       "zh-CN",
			AudioSource:    "local",
			STTRoute:       "local",
		},
	})

	tester := ui.NewTesterWith(
		NewCapsuleView(ctrl, &i18n.Translator{}),
		capsuleWindowWidth,
		capsuleWindowHeight,
		ui.TesterOptions{Dark: true},
	)

	// 1. Listening + StageSTTConnecting shows amber connecting pill with engine detail.
	waitUntil(t, tester, time.Second, func() bool {
		return tester.HasText("连接 oMLX…") && !tester.HasText("本机 · 本地识别")
	})

	// 2. Stage clears when connected -> normal route pill returns with zero distraction.
	ctrl.Publish(func(s *domain.AppSnapshot) {
		s.Capsule.Stage = domain.StageNone
		s.Capsule.StageStartedAt = time.Time{}
		s.Capsule.StageDetail = ""
	})
	waitUntil(t, tester, time.Second, func() bool {
		return tester.HasText("本机 · 本地识别") && !tester.HasText("连接 oMLX")
	})

	// 3. Listening + StageSTTWaiting -> shows amber waiting pill with elapsed seconds.
	ctrl.Publish(func(s *domain.AppSnapshot) {
		s.Capsule.Stage = domain.StageSTTWaiting
		s.Capsule.StageStartedAt = fixedNow.Add(-3200 * time.Millisecond)
		s.Capsule.StageDetail = "oMLX"
		s.Capsule.Duration = 6 * time.Second
	})
	waitUntil(t, tester, time.Second, func() bool {
		return tester.HasText("等待识别返回 · 3.2s")
	})

	// 4. Transcribing + StageSTTFinalizing: <0.8s hides timer, >=0.8s shows neutral, >=4.0s shows slow amber.
	ctrl.Publish(func(s *domain.AppSnapshot) {
		s.Capsule.Phase = domain.CapsuleTranscribing
		s.Capsule.Stage = domain.StageSTTFinalizing
		s.Capsule.StageStartedAt = fixedNow
		s.Capsule.StageDetail = "oMLX"
		s.Capsule.PartialText = "测试语音识别阶段提示和耗时统计"
	})
	waitUntil(t, tester, time.Second, func() bool {
		return tester.HasText("语音识别") && tester.HasText("oMLX") && !tester.HasText("0.") && !tester.HasText("响应较慢")
	})

	tester.Advance(1400 * time.Millisecond)
	waitUntil(t, tester, time.Second, func() bool {
		return tester.HasText("1.4s") && !tester.HasText("响应较慢")
	})

	tester.Advance(3000 * time.Millisecond)
	waitUntil(t, tester, time.Second, func() bool {
		return tester.HasText("4.4s · 响应较慢")
	})

	// 5. Fallback stage resets elapsed timer and updates label.
	ctrl.Publish(func(s *domain.AppSnapshot) {
		s.Capsule.Stage = domain.StageSTTFallback
		s.Capsule.StageStartedAt = fixedNow.Add(-2100 * time.Millisecond)
		s.Capsule.StageDetail = "oMLX"
	})
	waitUntil(t, tester, time.Second, func() bool {
		return tester.HasText("整段重识") && tester.HasText("2.1s")
	})

	// 6. AI waiting -> AI streaming -> Injecting.
	ctrl.Publish(func(s *domain.AppSnapshot) {
		s.Capsule.Phase = domain.CapsulePolishing
		s.Capsule.Stage = domain.StageAIWaiting
		s.Capsule.StageStartedAt = fixedNow.Add(-4600 * time.Millisecond)
		s.Capsule.StageDetail = "deepseek-chat"
		s.Capsule.CanSkipPolish = true
		s.Capsule.AIProvider = "deepseek"
		s.Capsule.AIModel = "deepseek-chat"
	})
	waitUntil(t, tester, time.Second, func() bool {
		return tester.HasText("等待 AI 响应") && tester.HasText("4.6s · 响应较慢") && tester.HasText("跳过润色直接上屏")
	})

	ctrl.Publish(func(s *domain.AppSnapshot) {
		s.Capsule.Stage = domain.StageAIStreaming
		s.Capsule.StageStartedAt = fixedNow.Add(-1500 * time.Millisecond)
		s.Capsule.PolishedText = "测试语音识别阶段提示与耗时统计。"
	})
	waitUntil(t, tester, time.Second, func() bool {
		return tester.HasText("AI 润色中") && tester.HasText("1.5s")
	})

	ctrl.Publish(func(s *domain.AppSnapshot) {
		s.Capsule.Phase = domain.CapsuleInjecting
		s.Capsule.Stage = domain.StageInjecting
		s.Capsule.StageStartedAt = fixedNow.Add(-1200 * time.Millisecond)
		s.Capsule.StageDetail = ""
	})
	waitUntil(t, tester, time.Second, func() bool {
		return tester.HasText("写入文本中") && tester.HasText("1.2s") && tester.HasText("写入")
	})

	// 7. English locale check for slow stage & step labels.
	ctrl.Publish(func(s *domain.AppSnapshot) {
		s.Settings.Language = domain.LanguageEnglish
		s.Capsule.Phase = domain.CapsuleTranscribing
		s.Capsule.Stage = domain.StageSTTFallback
		s.Capsule.StageStartedAt = fixedNow.Add(-5200 * time.Millisecond)
		s.Capsule.StageDetail = "Apple Speech"
	})
	waitUntil(t, tester, time.Second, func() bool {
		return tester.HasText("Re-transcribing") && tester.HasText("Apple Speech") && tester.HasText("5.2s · Slow")
	})

	assertCleanReactivity(t, tester)
}

func TestStageHUDScreenshots(t *testing.T) {
	if err := os.MkdirAll(stageHUDShotDir, 0o755); err != nil {
		t.Fatalf("create screenshot dir: %v", err)
	}

	fixedNow := time.Date(2026, 12, 21, 9, 30, 0, 0, time.UTC)
	prevClock := stageWallClock
	stageWallClock = func() time.Time { return fixedNow }
	defer func() { stageWallClock = prevClock }()

	zhDark := domain.DefaultSettings()
	zhDark.Language = domain.LanguageChinese
	zhDark.Theme = domain.ThemeDark
	zhDark.AutoPolish = true
	zhDark.HideCapsuleWhenIdle = false

	zhLight := zhDark
	zhLight.Theme = domain.ThemeLight

	enLight := zhLight
	enLight.Language = domain.LanguageEnglish

	waveLevels := []float32{0.18, 0.42, 0.78, 0.94, 0.68, 0.52, 0.88, 0.74, 0.40, 0.62, 0.85, 0.56, 0.34, 0.48}

	renderAndVerify := func(filename string, snap domain.AppSnapshot, h int, dark bool, readyText string) {
		t.Helper()
		ctrl := newFakeController(snap)
		tester := ui.NewTesterWith(
			NewCapsuleView(ctrl, &i18n.Translator{}),
			capsuleWindowWidth,
			float32(h),
			ui.TesterOptions{Dark: dark},
		)
		waitUntil(t, tester, time.Second, func() bool {
			return tester.HasText(readyText)
		})
		tester.Advance(100 * time.Millisecond)

		img := tester.Image()
		b := img.Bounds()
		if b.Dx() <= 0 || b.Dy() <= 0 {
			t.Fatalf("%s: empty bounds %v", filename, b)
		}

		// Verify transparent corners and zero edge clipping/overflow.
		corners := [][2]int{
			{b.Min.X + 2, b.Min.Y + 2},
			{b.Max.X - 3, b.Min.Y + 2},
			{b.Min.X + 2, b.Max.Y - 3},
			{b.Max.X - 3, b.Max.Y - 3},
		}
		for _, pt := range corners {
			if px := img.RGBAAt(pt[0], pt[1]); px.A != 0 {
				t.Fatalf("%s: corner (%d,%d) alpha=%d != 0", filename, pt[0], pt[1], px.A)
			}
		}
		var maxEdgeA uint8
		for x := b.Min.X; x < b.Max.X; x++ {
			maxEdgeA = max(maxEdgeA, img.RGBAAt(x, b.Min.Y).A, img.RGBAAt(x, b.Max.Y-1).A)
		}
		for y := b.Min.Y; y < b.Max.Y; y++ {
			maxEdgeA = max(maxEdgeA, img.RGBAAt(b.Min.X, y).A, img.RGBAAt(b.Max.X-1, y).A)
		}
		if maxEdgeA > 4 {
			t.Fatalf("%s: clipped/overflowed window edge (maxEdgeA=%d > 4)", filename, maxEdgeA)
		}

		path := filepath.Join(stageHUDShotDir, filename)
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
		rf, err := os.Open(path)
		if err != nil {
			t.Fatalf("reopen %s: %v", path, err)
		}
		defer rf.Close()
		if _, err := png.Decode(rf); err != nil && err != image.ErrFormat {
			t.Fatalf("decode %s: %v", path, err)
		}
		assertCleanReactivity(t, tester)
	}

	// 01: STT Finalizing (~2s, Dark, ZH)
	renderAndVerify("01-stt-finalizing-2s-dark.png", domain.AppSnapshot{
		Settings: zhDark,
		Capsule: domain.CapsuleState{
			Phase:          domain.CapsuleTranscribing,
			Mode:           domain.HotkeyPTT,
			Stage:          domain.StageSTTFinalizing,
			StageStartedAt: fixedNow.Add(-2000 * time.Millisecond),
			StageDetail:    "oMLX",
			PartialText:    "刚刚识别没马上出来，现在一眼就能看到当前正在本地语音识别收尾。",
			AudioSource:    "local",
			STTRoute:       "local",
			STTModel:       "Qwen3-ASR-1.7B-4bit",
		},
	}, capsuleWindowHeight, true, "语音识别")

	// 02: STT Fallback Slow (~5.2s, Light, ZH)
	renderAndVerify("02-stt-slow-5s-light.png", domain.AppSnapshot{
		Settings: zhLight,
		Capsule: domain.CapsuleState{
			Phase:          domain.CapsuleTranscribing,
			Mode:           domain.HotkeyPTT,
			Stage:          domain.StageSTTFallback,
			StageStartedAt: fixedNow.Add(-5100 * time.Millisecond),
			StageDetail:    "oMLX",
			PartialText:    "如果流式残稿触发了整段重识而且超过四秒，就能一眼看出是识别慢了。",
			AudioSource:    "local",
			STTRoute:       "local",
			STTModel:       "Qwen3-ASR-1.7B-4bit",
		},
	}, capsuleWindowHeight, false, "整段重识")

	// 03: AI Waiting Slow (~4.8s, Dark, ZH) with Space skip chip + draft
	renderAndVerify("03-ai-waiting-dark.png", domain.AppSnapshot{
		Settings: zhDark,
		Capsule: domain.CapsuleState{
			Phase:          domain.CapsulePolishing,
			Mode:           domain.HotkeyPTT,
			Stage:          domain.StageAIWaiting,
			StageStartedAt: fixedNow.Add(-4700 * time.Millisecond),
			StageDetail:    "deepseek-chat",
			CanSkipPolish:  true,
			PartialText:    "嗯就是说如果卡在等 AI 首字响应，用户可以立刻按空格跳过润色直接上屏。",
			AIProvider:     "deepseek",
			AIModel:        "deepseek-chat",
		},
	}, capsuleWindowHeight, true, "等待 AI 响应")

	// 04: AI Streaming (~1.6s, Light, ZH) with live polished text + cursor
	renderAndVerify("04-ai-streaming-light.png", domain.AppSnapshot{
		Settings: zhLight,
		Capsule: domain.CapsuleState{
			Phase:          domain.CapsulePolishing,
			Mode:           domain.HotkeyPTT,
			Stage:          domain.StageAIStreaming,
			StageStartedAt: fixedNow.Add(-1500 * time.Millisecond),
			StageDetail:    "deepseek-chat",
			CanSkipPolish:  true,
			PartialText:    "嗯就是说这个方案我们可以先灰度发布然后观察一下识别和润色延迟",
			PolishedText:   "这个方案可以先进行小范围灰度发布，重点观察语音识别与 AI 润色的各阶段耗时表现。",
			AIProvider:     "deepseek",
			AIModel:        "deepseek-chat",
		},
	}, capsuleWindowHeight, false, "AI 润色中")

	// 05: Injecting (~1.4s, Dark, ZH) with 3-step breadcrumb
	renderAndVerify("05-injecting-dark.png", domain.AppSnapshot{
		Settings: zhDark,
		Capsule: domain.CapsuleState{
			Phase:          domain.CapsuleInjecting,
			Mode:           domain.HotkeyPTT,
			Stage:          domain.StageInjecting,
			StageStartedAt: fixedNow.Add(-1300 * time.Millisecond),
		},
	}, capsuleCompactHeight, true, "写入文本中")

	// 06: Listening + STT Waiting (~3.2s, Dark, ZH)
	renderAndVerify("06-listening-stt-waiting-dark.png", domain.AppSnapshot{
		Settings: zhDark,
		Capsule: domain.CapsuleState{
			Phase:          domain.CapsuleListening,
			Mode:           domain.HotkeyPTT,
			Stage:          domain.StageSTTWaiting,
			StageStartedAt: fixedNow.Add(-3100 * time.Millisecond),
			StageDetail:    "oMLX",
			Levels:         waveLevels,
			Duration:       8 * time.Second,
			Language:       "zh-CN",
			AudioSource:    "local",
			STTRoute:       "local",
		},
	}, capsuleCompactHeight, true, "等待识别返回")

	// 07: Canvas Finalizing (~2.4s, Dark, ZH)
	zhDarkCodex := zhDark
	zhDarkCodex.LLM = domain.LLMConfig{Provider: string(domain.LLMCodex), Model: "gpt-5.3-codex"}
	renderAndVerify("07-canvas-finalizing-dark.png", domain.AppSnapshot{
		Settings: zhDarkCodex,
		Capsule: domain.CapsuleState{
			Phase:          domain.CapsulePolishing,
			Mode:           domain.HotkeyPTT,
			Stage:          domain.StageCanvasFinalizing,
			StageStartedAt: fixedNow.Add(-2300 * time.Millisecond),
			StageDetail:    "Codex",
			CanSkipPolish:  true,
			AIProvider:     string(domain.LLMCodex),
			AIModel:        "gpt-5.3-codex",
			Canvas: &domain.SubtitleCanvas{
				SessionID: "canvas-1",
				Epoch:     1,
				AgentStatus: domain.AgentCanvasStatus{
					Driver:        string(domain.LLMCodex),
					Model:         "gpt-5.3-codex",
					Busy:          true,
					LabelKey:      "capsule.canvasFinalizing",
					TurnCount:     2,
					ContextTokens: 1850,
					CacheHitPct:   84,
				},
				Segments: []domain.SubtitleSegment{
					{
						ID:          "s1",
						State:       domain.SegmentEdited,
						DisplayText: "松键后正在整理全文终稿，同时展示 Codex 会话指标。",
					},
				},
			},
		},
	}, capsuleWindowHeight, true, "整理终稿")

	// 08: English worst-case slow fallback (~5.2s, Light, EN)
	renderAndVerify("08-stt-slow-en-light.png", domain.AppSnapshot{
		Settings: enLight,
		Capsule: domain.CapsuleState{
			Phase:          domain.CapsuleTranscribing,
			Mode:           domain.HotkeyPTT,
			Stage:          domain.StageSTTFallback,
			StageStartedAt: fixedNow.Add(-5100 * time.Millisecond),
			StageDetail:    "Apple Speech",
			PartialText:    "Verifying that English slow re-transcribing badges fit cleanly with zero clipping.",
			AudioSource:    "local",
			STTRoute:       "local",
			STTModel:       "Apple Speech",
		},
	}, capsuleWindowHeight, false, "Re-transcribing")
}

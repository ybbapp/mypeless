package overlay

import (
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
)

const w19ScreenshotDir = "/tmp/w19-capsule-screenshots"

func TestWrapCanvasSpansMixedWidthsAndPreservesStyles(t *testing.T) {
	spans := []domain.CanvasSpan{
		{Text: "今天我们升级 ", Kind: "text"},
		{Text: "Mypeless", Kind: "term", Source: domain.TermSourceVocab},
		{Text: " 的 ", Kind: "text"},
		{Text: "会话", Kind: "correction", Original: "绘画", OpSeq: 1},
		{Text: " 引擎，支持 ", Kind: "text"},
		{Text: "sglang-omni", Kind: "term", Source: domain.TermSourceInferred},
		{Text: " 流式输出", Kind: "raw"},
	}
	lines := wrapCanvasSpans(spans, 26)
	if len(lines) < 2 {
		t.Fatalf("expected wrapping into multiple lines, got %d: %+v", len(lines), lines)
	}

	var joined strings.Builder
	foundTerm := false
	foundCorr := false
	for _, line := range lines {
		cols := 0
		for _, sp := range line {
			joined.WriteString(sp.Text)
			for _, r := range sp.Text {
				cols += visualRuneWidth(r)
			}
			if sp.Kind == "term" && sp.Text == "Mypeless" {
				foundTerm = true
			}
			if sp.Kind == "term" && sp.Text == "sglang-omni" {
				// Must not break English token across lines.
				if cols > 26 {
					t.Fatalf("line exceeded maxCols=26 (%d): %+v", cols, line)
				}
			}
			if sp.Kind == "correction" && sp.Text == "会话" && sp.Original == "绘画" {
				foundCorr = true
			}
		}
		if cols > 26 {
			t.Fatalf("line exceeded maxCols=26 (%d): %+v", cols, line)
		}
	}
	if !foundTerm {
		t.Fatalf("Mypeless term span lost or broken during wrap: %+v", lines)
	}
	if !foundCorr {
		t.Fatalf("correction span lost or broken during wrap: %+v", lines)
	}
}

func TestCorrectionHighlightTimingAndReduceMotion(t *testing.T) {
	// Normal motion: 0 -> 180ms ramp up, 180 -> 1200ms cubic ease-out, >=1200ms inactive.
	bg0, _, _, act0 := correctionHighlightState(0, false)
	bgPeak, fgPeak, ulPeak, actPeak := correctionHighlightState(180*time.Millisecond, false)
	bgMid, _, _, actMid := correctionHighlightState(690*time.Millisecond, false)
	bgDone, fgDone, ulDone, actDone := correctionHighlightState(1200*time.Millisecond, false)

	if !act0 || bg0 != 0 {
		t.Fatalf("t=0 unexpected: bg=%v act=%v", bg0, act0)
	}
	if !actPeak || bgPeak < 0.99 || fgPeak < 0.99 || ulPeak != 0 {
		t.Fatalf("t=180ms peak unexpected: bg=%v fg=%v ul=%v act=%v", bgPeak, fgPeak, ulPeak, actPeak)
	}
	if !actMid || bgMid <= 0 || bgMid >= bgPeak {
		t.Fatalf("t=690ms fade unexpected: bg=%v", bgMid)
	}
	if actDone || bgDone != 0 || fgDone != 0 || ulDone != 0 {
		t.Fatalf("t=1200ms should stop: bg=%v fg=%v ul=%v act=%v", bgDone, fgDone, ulDone, actDone)
	}

	// ReduceMotion: static 500ms underline only, then stopped.
	rbg, rfg, rul, ract := correctionHighlightState(100*time.Millisecond, true)
	if !ract || rbg != 0 || rfg != 0 || rul != 1 {
		t.Fatalf("reduced t=100ms unexpected: bg=%v fg=%v ul=%v act=%v", rbg, rfg, rul, ract)
	}
	rbg2, rfg2, rul2, ract2 := correctionHighlightState(500*time.Millisecond, true)
	if ract2 || rbg2 != 0 || rfg2 != 0 || rul2 != 0 {
		t.Fatalf("reduced t=500ms should stop: bg=%v fg=%v ul=%v act=%v", rbg2, rfg2, rul2, ract2)
	}
}

func saveW19Shot(t *testing.T, name string, tester *ui.Tester) {
	t.Helper()
	if err := os.MkdirAll(w19ScreenshotDir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", w19ScreenshotDir, err)
	}
	img := tester.Image()
	b := img.Bounds()
	if b.Dx() <= 0 || b.Dy() <= 0 {
		t.Fatalf("%s: empty image", name)
	}
	path := filepath.Join(w19ScreenshotDir, name)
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

func TestW19CanvasCapsuleFadeAndScreenshots(t *testing.T) {
	zhDark := domain.DefaultSettings()
	zhDark.Language = domain.LanguageChinese
	zhDark.Theme = domain.ThemeDark
	zhDark.AutoPolish = true
	zhDark.LiveCanvas = true
	zhDark.HideCapsuleWhenIdle = false

	zhLight := zhDark
	zhLight.Theme = domain.ThemeLight

	waveLevels := []float32{0.18, 0.34, 0.62, 0.88, 0.96, 0.70, 0.45, 0.82, 0.92, 0.64, 0.38, 0.76, 0.52, 0.30}

	// 1. Raw streaming state (dark)
	rawCtrl := newFakeController(domain.AppSnapshot{
		Settings: zhDark,
		Capsule: domain.CapsuleState{
			Phase:       domain.CapsuleListening,
			Mode:        domain.HotkeyPTT,
			Levels:      waveLevels,
			Duration:    6 * time.Second,
			Language:    "zh-CN",
			AudioSource: "local",
			STTRoute:    "local",
			STTModel:    "sglang-omni",
			Canvas: &domain.SubtitleCanvas{
				SessionID:  "s1",
				Epoch:      1,
				DocVersion: 2,
				Segments: []domain.SubtitleSegment{
					{
						ID:          "s1",
						RawText:     "呃我们正在测试 Mypeless 的实时绘画校准能力",
						DisplayText: "呃我们正在测试 Mypeless 的实时绘画校准能力",
						State:       domain.SegmentListening,
						Spans: []domain.CanvasSpan{
							{Text: "呃我们正在测试 Mypeless 的实时绘画校准能力", Kind: "raw"},
						},
					},
				},
			},
		},
	})
	rawTester := ui.NewTester(NewCapsuleView(rawCtrl, &i18n.Translator{}), capsuleWindowWidth, capsuleWindowHeight)
	waitUntil(t, rawTester, time.Second, func() bool { return rawTester.HasText("实时校准") })
	rawTester.Advance(100 * time.Millisecond)
	saveW19Shot(t, "01-capsule-raw-dark.png", rawTester)
	assertCleanReactivity(t, rawTester)

	// 2 & 3. Correction peak (t=120ms) and faded out (t=1300ms) with term underlines (dark)
	corrCtrl := newFakeController(domain.AppSnapshot{
		Settings: zhDark,
		Capsule: domain.CapsuleState{
			Phase:       domain.CapsuleListening,
			Mode:        domain.HotkeyPTT,
			Levels:      waveLevels,
			Duration:    12 * time.Second,
			Language:    "zh-CN",
			AudioSource: "local",
			STTRoute:    "local",
			AIProvider:  "codex",
			AIModel:     "gpt-6-luna",
			Canvas: &domain.SubtitleCanvas{
				SessionID:  "s1",
				Epoch:      1,
				DocVersion: 5,
				Segments: []domain.SubtitleSegment{
					{
						ID:          "s1",
						RawText:     "呃我们正在测试 Mypeless 的实时绘画校准能力",
						DisplayText: "我们正在测试 Mypeless 的实时会话校准能力",
						State:       domain.SegmentEdited,
						Spans: []domain.CanvasSpan{
							{Text: "我们正在测试 ", Kind: "text"},
							{Text: "Mypeless", Kind: "term", Source: domain.TermSourceVocab},
							{Text: " 的实时", Kind: "text"},
							{Text: "会话", Kind: "correction", Original: "绘画", OpSeq: 11},
							{Text: "校准能力。", Kind: "text"},
						},
					},
					{
						ID:          "s2",
						RawText:     "下一步接 sglang-omni",
						DisplayText: "下一步接 sglang-omni",
						State:       domain.SegmentListening,
						Spans: []domain.CanvasSpan{
							{Text: "下一步接 ", Kind: "raw"},
							{Text: "sglang-omni", Kind: "term", Source: domain.TermSourceInferred},
						},
					},
				},
				RecentDiffs: []domain.CanvasDiffEvent{
					{OpSeq: 11, Epoch: 1, SegID: "s1", Op: "replace", Kind: "correction", OldText: "绘画", NewText: "会话"},
				},
				AgentStatus: domain.AgentCanvasStatus{
					Busy:      false,
					Driver:    "codex",
					TargetSeg: "s1",
				},
			},
		},
	})
	corrTester := ui.NewTester(NewCapsuleView(corrCtrl, &i18n.Translator{}), capsuleWindowWidth, capsuleWindowHeight)
	waitUntil(t, corrTester, time.Second, func() bool { return corrTester.HasText("已校准：绘画 → 会话") })
	corrTester.Advance(120 * time.Millisecond)
	saveW19Shot(t, "02-capsule-correction-peak-dark.png", corrTester)
	assertCleanReactivity(t, corrTester)

	// Advance past 1.2s amber fade (and 1.6s cue fade) -> correction returns to plain text, terms stay underlined.
	corrTester.Advance(1180 * time.Millisecond)
	saveW19Shot(t, "03-capsule-correction-faded-dark.png", corrTester)
	corrTester.Advance(600 * time.Millisecond)
	if corrTester.HasText("已校准：绘画 → 会话") {
		t.Fatalf("correction cue should have faded out after 1.9s")
	}
	assertCleanReactivity(t, corrTester)

	// 4. Light theme: Mypeless, sglang-omni, AI proper nouns + top divider shimmer (Agent busy)
	lightCtrl := newFakeController(domain.AppSnapshot{
		Settings: zhLight,
		Capsule: domain.CapsuleState{
			Phase:       domain.CapsuleListening,
			Mode:        domain.HotkeyPTT,
			Levels:      waveLevels,
			Duration:    19 * time.Second,
			Language:    "zh-CN",
			AudioSource: "local",
			STTRoute:    "local",
			AIProvider:  "codex",
			AIModel:     "gpt-6-luna",
			Canvas: &domain.SubtitleCanvas{
				SessionID:  "s2",
				Epoch:      2,
				DocVersion: 8,
				Segments: []domain.SubtitleSegment{
					{
						ID:          "s1",
						RawText:     "今天把 Mypeless 接上了 sglang-omni 和 AI 实时字幕校准，中英文混排体验更稳。",
						DisplayText: "今天把 Mypeless 接上了 sglang-omni 和 AI 实时字幕校准，中英文混排体验更稳。",
						State:       domain.SegmentEdited,
						Spans: []domain.CanvasSpan{
							{Text: "今天把 ", Kind: "text"},
							{Text: "Mypeless", Kind: "term", Source: domain.TermSourceVocab},
							{Text: " 接上了 ", Kind: "text"},
							{Text: "sglang-omni", Kind: "term", Source: domain.TermSourceInferred},
							{Text: " 和 ", Kind: "text"},
							{Text: "AI", Kind: "term", Source: domain.TermSourceVocab},
							{Text: " 实时字幕校准，中英文混排体验更稳。", Kind: "text"},
						},
					},
				},
				AgentStatus: domain.AgentCanvasStatus{
					Busy:      true,
					Driver:    "codex",
					TargetSeg: "s1",
					LabelKey:  "capsule.canvasCalibrating",
				},
			},
		},
	})
	lightTester := ui.NewTester(NewCapsuleView(lightCtrl, &i18n.Translator{}), capsuleWindowWidth, capsuleWindowHeight)
	waitUntil(t, lightTester, time.Second, func() bool { return lightTester.HasText("润色中") })
	lightTester.Advance(420 * time.Millisecond)
	saveW19Shot(t, "04-capsule-terms-light.png", lightTester)
	assertCleanReactivity(t, lightTester)
}

func saveCodexHUDShot(t *testing.T, name string, tester *ui.Tester) {
	t.Helper()
	const dir = "/tmp/codex-hud-screenshots"
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", dir, err)
	}
	img := tester.Image()
	if img.Bounds().Dx() <= 0 || img.Bounds().Dy() <= 0 {
		t.Fatalf("%s: empty image", name)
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

func TestCodexHUDFormattingResetAndScreenshots(t *testing.T) {
	tr := &i18n.Translator{}

	// 1. Unit checks for HUD label formatting.
	base := domain.AppSnapshot{
		Settings: domain.Settings{
			Language: domain.LanguageChinese,
			LLM:      domain.LLMConfig{Provider: string(domain.LLMCodex)},
		},
		Capsule: domain.CapsuleState{
			Canvas: &domain.SubtitleCanvas{
				AgentStatus: domain.AgentCanvasStatus{
					Driver:        "codex",
					Model:         "GPT-6 Luna",
					TurnCount:     0,
					ContextTokens: 0,
					CacheHitPct:   -1,
				},
			},
		},
	}
	if lbl, canReset, active := formatCodexHUDLabel(tr, domain.LanguageChinese, base, 285); !active || canReset || lbl != "GPT-6 Luna · Codex" {
		t.Fatalf("turn 0 HUD = (%q, %v, %v), want (GPT-6 Luna · Codex, false, true)", lbl, canReset, active)
	}
	// Vendor-prefixed model ID is formatted cleanly without raw prefix.
	prefixed := base
	prefixed.Capsule.Canvas = &domain.SubtitleCanvas{
		AgentStatus: domain.AgentCanvasStatus{
			Driver:      "codex",
			Model:       "happeny/gpt-6-luna",
			CacheHitPct: -1,
		},
	}
	if lbl, _, _ := formatCodexHUDLabel(tr, domain.LanguageChinese, prefixed, 285); lbl != "GPT-6 Luna · Codex" {
		t.Fatalf("prefixed turn 0 HUD = %q, want GPT-6 Luna · Codex", lbl)
	}
	if lbl, _, _ := formatCodexHUDLabel(tr, domain.LanguageChinese, prefixed, 80); lbl != "GPT-6 Luna" {
		t.Fatalf("narrow turn 0 HUD = %q, want GPT-6 Luna", lbl)
	}

	base.Capsule.Canvas.AgentStatus.TurnCount = 1
	base.Capsule.Canvas.AgentStatus.ContextTokens = 920
	base.Capsule.Canvas.AgentStatus.CacheHitPct = -1
	if lbl, canReset, active := formatCodexHUDLabel(tr, domain.LanguageChinese, base, 285); !active || !canReset || lbl != "GPT-6 Luna · Codex · 1 轮 · 920" {
		t.Fatalf("turn 1 no-cache zh HUD = (%q, %v, %v)", lbl, canReset, active)
	}
	if lbl, canReset, active := formatCodexHUDLabel(tr, domain.LanguageEnglish, base, 285); !active || !canReset || lbl != "GPT-6 Luna · Codex · 1 turn · 920" {
		t.Fatalf("turn 1 no-cache en HUD = (%q, %v, %v)", lbl, canReset, active)
	}

	base.Capsule.Canvas.AgentStatus.TurnCount = 3
	base.Capsule.Canvas.AgentStatus.ContextTokens = 1400
	base.Capsule.Canvas.AgentStatus.CacheHitPct = 96
	// Tier 1 (wide): Model · Codex · turns · tokens · cache%
	if lbl, canReset, active := formatCodexHUDLabel(tr, domain.LanguageChinese, base, 285); !active || !canReset || lbl != "GPT-6 Luna · Codex · 3 轮 · 1.4k · 96%" {
		t.Fatalf("turn 3 wide HUD = (%q, %v, %v)", lbl, canReset, active)
	}
	// Tier 2 (slightly narrow): hides · Codex first while keeping turns/tokens/cache%
	if hud := formatCodexHUD(tr, domain.LanguageChinese, base, 190); hud.Provider != "" || hud.Full != "GPT-6 Luna · 3 轮 · 1.4k · 96%" {
		t.Fatalf("turn 3 medium HUD = %+v, want Provider=\"\" Full=\"GPT-6 Luna · 3 轮 · 1.4k · 96%%\"", hud)
	}
	// Tier 4 (very narrow): model name only
	if lbl, _, _ := formatCodexHUDLabel(tr, domain.LanguageChinese, base, 70); lbl != "GPT-6 Luna" {
		t.Fatalf("turn 3 ultra-narrow HUD = %q, want GPT-6 Luna", lbl)
	}

	// Tier 3 (narrow): Model · cache% (without · Codex or turns/tokens)
	for _, tc := range []struct {
		pct      int
		previous bool
		want     string
	}{
		{-1, false, "GPT-6 Luna"},
		{0, false, "GPT-6 Luna · 0%"},
		{92, true, "GPT-6 Luna · 上次 92%"},
	} {
		base.Capsule.Canvas.AgentStatus.CacheHitPct = tc.pct
		base.Capsule.Canvas.AgentStatus.PreviousUsage = tc.previous
		if got, _, _ := formatCodexHUDLabel(tr, domain.LanguageChinese, base, 120); got != tc.want {
			t.Fatalf("narrow HUD %q, want %q", got, tc.want)
		}
	}
	// At width 145 with no cache pct, dropping · Codex frees enough room to keep turns & tokens.
	base.Capsule.Canvas.AgentStatus.CacheHitPct = -1
	base.Capsule.Canvas.AgentStatus.PreviousUsage = false
	if got, _, _ := formatCodexHUDLabel(tr, domain.LanguageChinese, base, 145); got != "GPT-6 Luna · 3 轮 · 1.4k" {
		t.Fatalf("medium-narrow no-cache HUD %q, want %q", got, "GPT-6 Luna · 3 轮 · 1.4k")
	}
	if tr.T(domain.LanguageEnglish, "capsule.canvasCalibrating") != "Polishing" || tr.T(domain.LanguageEnglish, "capsule.canvasFinalizing") != "Finalizing" {
		t.Fatal("English activity labels")
	}
	// 2. Render Dark & Light capsules with real-looking transcript + proper noun underlines + HUD + Reset button.
	waveLevels := []float32{0.18, 0.34, 0.62, 0.88, 0.96, 0.70, 0.45, 0.82, 0.92, 0.64, 0.38, 0.76, 0.52, 0.30}
	makeSnap := func(theme domain.Theme) domain.AppSnapshot {
		s := domain.DefaultSettings()
		s.Language = domain.LanguageChinese
		s.Theme = theme
		s.AutoPolish = true
		s.LLM = domain.LLMConfig{Provider: string(domain.LLMCodex)}
		s.HideCapsuleWhenIdle = false
		return domain.AppSnapshot{
			Settings: s,
			Capsule: domain.CapsuleState{
				Phase:       domain.CapsuleListening,
				Mode:        domain.HotkeyPTT,
				Levels:      waveLevels,
				Duration:    14 * time.Second,
				Language:    "zh-CN",
				AudioSource: "local",
				STTRoute:    "local",
				AIProvider:  "codex",
				AIModel:     "GPT-6 Luna",
				Canvas: &domain.SubtitleCanvas{
					SessionID:  "hud-1",
					Epoch:      3,
					DocVersion: 7,
					Segments: []domain.SubtitleSegment{
						{
							ID:          "s1",
							RawText:     "今天继续优化 Mypeless 的 Codex 上下文复用策略和缓存命中率。",
							DisplayText: "今天继续优化 Mypeless 的 Codex 上下文复用策略和缓存命中率。",
							State:       domain.SegmentEdited,
							Spans: []domain.CanvasSpan{
								{Text: "今天继续优化 ", Kind: "text"},
								{Text: "Mypeless", Kind: "term", Source: domain.TermSourceVocab},
								{Text: " 的 ", Kind: "text"},
								{Text: "Codex", Kind: "term", Source: domain.TermSourceInferred},
								{Text: " 上下文复用策略和缓存命中率。", Kind: "text"},
							},
						},
					},
					AgentStatus: domain.AgentCanvasStatus{
						Busy:          true,
						Driver:        "codex",
						TargetSeg:     "s1",
						LabelKey:      "capsule.canvasCalibrating",
						Model:         "GPT-6 Luna",
						TurnCount:     3,
						ContextTokens: 1400,
						CacheHitPct:   96,
					},
				},
			},
		}
	}

	darkCtrl := newFakeController(makeSnap(domain.ThemeDark))
	darkTester := ui.NewTester(NewCapsuleView(darkCtrl, tr), capsuleWindowWidth, capsuleWindowHeight)
	waitUntil(t, darkTester, time.Second, func() bool {
		return darkTester.HasText("润色中") && darkTester.HasText("GPT-6 Luna · Codex · 3 轮 · 1.4k · 96%")
	})
	darkTester.Advance(300 * time.Millisecond)
	saveCodexHUDShot(t, "01-capsule-codex-hud-dark.png", darkTester)

	// Clicking the reset icon button triggers ResetCanvasSession().
	if err := darkTester.Click("重置上下文"); err != nil {
		t.Fatalf("click 重置上下文: %v", err)
	}
	waitUntil(t, darkTester, time.Second, func() bool {
		darkCtrl.mu.Lock()
		defer darkCtrl.mu.Unlock()
		return darkCtrl.resetCanvasCall == 1
	})
	assertCleanReactivity(t, darkTester)

	lightSnap := makeSnap(domain.ThemeLight)
	lightSnap.Capsule.Canvas.AgentStatus.LabelKey = "capsule.canvasFinalizing"
	lightCtrl := newFakeController(lightSnap)
	lightTester := ui.NewTester(NewCapsuleView(lightCtrl, tr), capsuleWindowWidth, capsuleWindowHeight)
	waitUntil(t, lightTester, time.Second, func() bool {
		return lightTester.HasText("整理中") && lightTester.HasText("GPT-6 Luna · Codex · 3 轮 · 1.4k · 96%")
	})
	lightTester.Advance(300 * time.Millisecond)
	saveCodexHUDShot(t, "02-capsule-codex-hud-light.png", lightTester)
	assertCleanReactivity(t, lightTester)

	// 3. English Polishing + PreviousUsage ("Last 92%") in dark theme.
	enSnap := makeSnap(domain.ThemeDark)
	enSnap.Settings.Language = domain.LanguageEnglish
	enSnap.Capsule.Language = "en-US"
	enSnap.Capsule.Canvas.Segments = []domain.SubtitleSegment{
		{
			ID:          "s1",
			RawText:     "We tuned Mypeless to reuse the Codex thread context with high cache hits.",
			DisplayText: "We tuned Mypeless to reuse the Codex thread context with high cache hits.",
			State:       domain.SegmentEdited,
			Spans: []domain.CanvasSpan{
				{Text: "We tuned ", Kind: "text"},
				{Text: "Mypeless", Kind: "term", Source: domain.TermSourceVocab},
				{Text: " to reuse the ", Kind: "text"},
				{Text: "Codex", Kind: "term", Source: domain.TermSourceInferred},
				{Text: " thread context with high cache hits.", Kind: "text"},
			},
		},
	}
	enSnap.Capsule.Canvas.AgentStatus.CacheHitPct = 92
	enSnap.Capsule.Canvas.AgentStatus.PreviousUsage = true
	enCtrl := newFakeController(enSnap)
	enTester := ui.NewTester(NewCapsuleView(enCtrl, tr), capsuleWindowWidth, capsuleWindowHeight)
	waitUntil(t, enTester, time.Second, func() bool {
		return enTester.HasText("Polishing") && enTester.HasText("GPT-6 Luna · Codex · 3 turns · 1.4k · Last 92%")
	})
	enTester.Advance(300 * time.Millisecond)
	saveCodexHUDShot(t, "03-capsule-codex-hud-en-prev-dark.png", enTester)
	assertCleanReactivity(t, enTester)

	// 4. Coexistence: Idle tag + amber correction cue + collapsed Codex HUD ("上次 92%") + reset button (light theme).
	cueSnap := makeSnap(domain.ThemeLight)
	cueSnap.Capsule.Canvas.AgentStatus.Busy = false
	cueSnap.Capsule.Canvas.AgentStatus.CacheHitPct = 92
	cueSnap.Capsule.Canvas.AgentStatus.PreviousUsage = true
	cueSnap.Capsule.Canvas.Segments = []domain.SubtitleSegment{
		{
			ID:          "s1",
			RawText:     "今天继续优化 Mypeless 的实时绘画缓存命中率。",
			DisplayText: "今天继续优化 Mypeless 的实时会话缓存命中率。",
			State:       domain.SegmentEdited,
			Spans: []domain.CanvasSpan{
				{Text: "今天继续优化 ", Kind: "text"},
				{Text: "Mypeless", Kind: "term", Source: domain.TermSourceVocab},
				{Text: " 的实时", Kind: "text"},
				{Text: "会话", Kind: "correction", Original: "绘画", OpSeq: 21},
				{Text: "缓存命中率。", Kind: "text"},
			},
		},
	}
	cueSnap.Capsule.Canvas.RecentDiffs = []domain.CanvasDiffEvent{
		{OpSeq: 21, Epoch: 3, SegID: "s1", Op: "replace", Kind: "correction", OldText: "绘画", NewText: "会话"},
	}
	cueCtrl := newFakeController(cueSnap)
	cueTester := ui.NewTester(NewCapsuleView(cueCtrl, tr), capsuleWindowWidth, capsuleWindowHeight)
	waitUntil(t, cueTester, time.Second, func() bool {
		return cueTester.HasText("实时校准") && cueTester.HasText("已校准：绘画 → 会话") && cueTester.HasText("GPT-6 Luna · 上次 92%")
	})
	cueTester.Advance(140 * time.Millisecond)
	saveCodexHUDShot(t, "04-capsule-codex-hud-cue-light.png", cueTester)
	assertCleanReactivity(t, cueTester)

	// 5. Long model name + high counters collapses cleanly without clipping (dark theme).
	longSnap := makeSnap(domain.ThemeDark)
	longSnap.Capsule.Canvas.AgentStatus.LabelKey = "capsule.canvasFinalizing"
	longSnap.Capsule.Canvas.AgentStatus.Model = "GPT-5.3 Codex Spark"
	longSnap.Capsule.Canvas.AgentStatus.TurnCount = 12
	longSnap.Capsule.Canvas.AgentStatus.ContextTokens = 12800
	longSnap.Capsule.Canvas.AgentStatus.CacheHitPct = 94
	longCtrl := newFakeController(longSnap)
	longTester := ui.NewTester(NewCapsuleView(longCtrl, tr), capsuleWindowWidth, capsuleWindowHeight)
	waitUntil(t, longTester, time.Second, func() bool {
		return longTester.HasText("整理中") && longTester.HasText("GPT-5.3 Codex Spark · Codex · 12 轮 · 12.8k · 94%")
	})
	longTester.Advance(300 * time.Millisecond)
	saveCodexHUDShot(t, "05-capsule-codex-hud-longmodel-dark.png", longTester)
	assertCleanReactivity(t, longTester)
}

package mobileapp

import (
	"strings"
	"testing"
	"time"
)

func TestCaptionPopQueueWordByWordAndRevision(t *testing.T) {
	var st captionState
	now := time.Unix(3000, 0)

	// 1. Initial listening update queues STT partialText (never shadowed by background polishedText)
	// and displays STT model during listening.
	st.receive(event{
		Type:         "caption",
		Phase:        "listening",
		PartialText:  "你好世界",
		PolishedText: "背景润色不应覆盖实时转写",
		STTModel:     "Apple Speech",
		AIModel:      "Qwen",
		AutoPolish:   true,
	}, now)
	if !st.visible || len(st.displayed) != 0 {
		t.Fatalf("expected queued start, visible=%v displayed=%q", st.visible, string(st.displayed))
	}
	if st.badgeLabel() != "● 实时转写" || st.modelLabel() != "Apple Speech" {
		t.Fatalf("listening must show STT badge/model, got badge=%q model=%q", st.badgeLabel(), st.modelLabel())
	}

	// First step pops immediately at now, then every 36ms for <=6 remaining runes.
	changed, more := st.step(now)
	if !changed || !more || string(st.displayed) != "你" {
		t.Fatalf("step 1: changed=%v more=%v displayed=%q", changed, more, string(st.displayed))
	}
	changed, _ = st.step(now.Add(20 * time.Millisecond))
	if changed || string(st.displayed) != "你" {
		t.Fatalf("must respect 36ms pop pacing, got %q", string(st.displayed))
	}
	now = now.Add(36 * time.Millisecond)
	changed, _ = st.step(now)
	if !changed || string(st.displayed) != "你好" {
		t.Fatalf("step 2 expected 你好, got %q", string(st.displayed))
	}

	// 2. ASR revises partial text ("你好世界" -> "你好明天"): preserves common prefix "你好" and queues "明天".
	st.receive(event{Type: "caption", Phase: "listening", PartialText: "你好明天"}, now)
	if string(st.displayed) != "你好" {
		t.Fatalf("expected common prefix preserved, got %q", string(st.displayed))
	}
	now = now.Add(36 * time.Millisecond)
	st.step(now)
	if string(st.displayed) != "你好明" {
		t.Fatalf("expected 你好明, got %q", string(st.displayed))
	}
	now = now.Add(36 * time.Millisecond)
	st.step(now)
	if string(st.displayed) != "你好明天" {
		t.Fatalf("expected 你好明天, got %q", string(st.displayed))
	}

	// 3. Cursor appears while streaming.
	if !strings.HasSuffix(st.displayText(), "▍") {
		t.Fatalf("expected blinking cursor during listening, got %q", st.displayText())
	}

	// 4. Success phase flushes final text immediately and holds for 3.5s even if idle arrives early.
	st.receive(event{Type: "caption", Phase: "success", PolishedText: "你好，明天！", AIModel: "Qwen"}, now)
	if !st.visible || string(st.displayed) != "你好，明天！" {
		t.Fatalf("expected immediate flush on success, got %q", string(st.displayed))
	}
	st.receive(event{Type: "caption", Phase: "idle"}, now.Add(500*time.Millisecond))
	if !st.visible {
		t.Fatal("idle must not dismiss held success caption before 3.5s hold expires")
	}
	changed, more = st.step(now.Add(captionSuccessHold))
	if !changed || more || st.visible {
		t.Fatalf("expected caption auto-hidden after hold, changed=%v more=%v visible=%v", changed, more, st.visible)
	}
}

func TestCaptionLineWrapMatchesMacOS(t *testing.T) {
	// Long Chinese + English sentence exceeding 3 lines wraps monotonically without dropping earlier lines.
	long := "第一句测试实时字幕换行效果，确保超过三行以后第四行平滑往上滚动，同时保持英文单词 MypelessKeyboard 完整不拆断，继续补充更多内容触发第四行与第五行展示。"
	lines := wrapCaptionLines(long, 42)
	if len(lines) < 4 {
		t.Fatalf("expected >=4 wrapped lines, got %d: %q", len(lines), lines)
	}
	joined := strings.Join(lines, "")
	if !strings.Contains(joined, "MypelessKeyboard") {
		t.Fatalf("expected English word intact across wrap, got %q", lines)
	}
	for _, line := range lines {
		if strings.Contains(line, "Mypeless") && !strings.Contains(line, "MypelessKeyboard") {
			t.Fatalf("English word was split across lines: %q", lines)
		}
	}
}

func TestCaptionModelLabelFormalAndNarrowCompact(t *testing.T) {
	now := time.Unix(4000, 0)

	// 1. Formal "Model · Provider" when space allows (no skip button).
	var st captionState
	st.receive(event{
		Type:          "caption",
		Phase:         "polishing",
		AIProvider:    "codex",
		AIModel:       "happeny/gpt-6-luna",
		CanSkipPolish: false,
	}, now)
	if got := st.modelLabel(); got != "✦ GPT-6 Luna · Codex" {
		t.Fatalf("wide mobile modelLabel = %q, want %q", got, "✦ GPT-6 Luna · Codex")
	}

	// 2. When skip-polish button narrows the header row, hide "· Provider" and preserve formal model name.
	st.receive(event{
		Type:          "caption",
		Phase:         "polishing",
		AIProvider:    "codex",
		AIModel:       "happeny/gpt-6-luna",
		CanSkipPolish: true,
	}, now)
	if got := st.modelLabel(); got != "✦ GPT-6 Luna" {
		t.Fatalf("narrow skip-row mobile modelLabel = %q, want %q", got, "✦ GPT-6 Luna")
	}

	// 3. Long provider+model exceeds default mobile budget -> auto-hides provider.
	st.receive(event{
		Type:          "caption",
		Phase:         "polishing",
		AIProvider:    "openrouter",
		AIModel:       "anthropic/claude-3.7-sonnet-20250219",
		CanSkipPolish: false,
	}, now)
	if got := st.modelLabel(); got != "✦ Claude 3.7 Sonnet" {
		t.Fatalf("long mobile modelLabel = %q, want %q", got, "✦ Claude 3.7 Sonnet")
	}

	// 4. Custom provider infers gateway prefix ("Happeny") when wide, hides when narrow.
	st.receive(event{
		Type:          "caption",
		Phase:         "polishing",
		AIProvider:    "custom",
		AIModel:       "happeny/gpt-6-luna",
		CanSkipPolish: false,
	}, now)
	if got := st.modelLabel(); got != "✦ GPT-6 Luna · Happeny" {
		t.Fatalf("custom prefixed mobile modelLabel = %q, want %q", got, "✦ GPT-6 Luna · Happeny")
	}
	if got := st.modelLabelForBudget(16); got != "✦ GPT-6 Luna" {
		t.Fatalf("tight budget mobile modelLabel = %q, want %q", got, "✦ GPT-6 Luna")
	}
}

func TestCaptionInPlaceRevisionDoesNotCollapseLines(t *testing.T) {
	var st captionState
	now := time.Unix(5000, 0)
	initial := "第一句测试实时字幕换行效果确保超过三行以后第四行平滑往上滚动继续补充更多文字内容"
	st.receive(event{Type: "caption", Phase: "listening", PartialText: initial}, now)
	// Advance until all initial runes are displayed.
	for i := 0; i < 200 && len(st.displayed) < len(st.target); i++ {
		now = now.Add(40 * time.Millisecond)
		st.step(now)
	}
	linesBefore := st.baseLinesForCols(28)
	if len(linesBefore) < 3 {
		t.Fatalf("expected >=3 lines before revision, got %d: %q", len(linesBefore), linesBefore)
	}

	// ASR inserts a comma near the start and appends new words: must revise in place
	// without rewinding displayed back to char 7 and collapsing lines to 1.
	revised := "第一句测试实时，字幕换行效果确保超过三行以后第四行平滑往上滚动继续补充更多文字内容并且保持稳定"
	st.receive(event{Type: "caption", Phase: "listening", PartialText: revised}, now)
	if len(st.displayed) < len([]rune(initial)) {
		t.Fatalf("ASR revision rewound displayed from %d to %d runes (%q)",
			len([]rune(initial)), len(st.displayed), string(st.displayed))
	}
	linesAfter := st.baseLinesForCols(28)
	if len(linesAfter) < len(linesBefore) {
		t.Fatalf("ASR revision collapsed lines from %d to %d: before=%q after=%q",
			len(linesBefore), len(linesAfter), linesBefore, linesAfter)
	}
}

func TestCaptionStreamingWordLookaheadNoLineTeleport(t *testing.T) {
	var st captionState
	now := time.Unix(6000, 0)
	// Line 0 fits 24 cols ("测试实时字幕稳定性 " = 19 cols); "MypelessKeyboard" (16 cols)
	// won't fit on line 0, so even its very first popped character 'M' must start on line 1.
	st.receive(event{Type: "caption", Phase: "listening", PartialText: "测试实时字幕稳定性 MypelessKeyboard 功能"}, now)
	var stableLine0 string
	for i := 0; i < 120 && len(st.displayed) < len(st.target); i++ {
		now = now.Add(40 * time.Millisecond)
		st.step(now)
		lines := st.baseLinesForCols(24)
		if len(lines) >= 2 {
			if stableLine0 == "" {
				stableLine0 = lines[0]
			} else if lines[0] != stableLine0 {
				t.Fatalf("earlier line reflowed during streaming pop: got %q want %q (displayed=%q)",
					lines[0], stableLine0, string(st.displayed))
			}
			if strings.Contains(lines[0], "M") {
				t.Fatalf("English word started on line 0 before wrapping to line 1: %q", lines)
			}
		}
	}
	if stableLine0 != "测试实时字幕稳定性" {
		t.Fatalf("expected stable line 0 = %q, got %q", "测试实时字幕稳定性", stableLine0)
	}
}

func TestCaptionBaseLinesUnaffectedByCursorBlinkAndWidthBudget(t *testing.T) {
	var st captionState
	now := time.Unix(7000, 0)
	st.receive(event{Type: "caption", Phase: "listening", PartialText: "实时字幕光标闪烁测试"}, now)
	for i := 0; i < 40 && len(st.displayed) < len(st.target); i++ {
		now = now.Add(40 * time.Millisecond)
		st.step(now)
	}
	onLines := st.baseLinesForCols(captionColsForWidth(340))
	if !st.isCursorVisible() {
		t.Fatal("expected cursor visible initially")
	}
	changed, _ := st.step(now.Add(captionCursorBlink))
	if !changed || st.isCursorVisible() {
		t.Fatal("expected cursor to blink off")
	}
	offLines := st.baseLinesForCols(captionColsForWidth(340))
	if strings.Join(onLines, "\n") != strings.Join(offLines, "\n") {
		t.Fatalf("cursor blink mutated base lines: on=%q off=%q", onLines, offLines)
	}
	if narrow, wide := captionColsForWidth(270), captionColsForWidth(340); narrow >= wide || narrow < captionMinCols || wide > captionMaxCols {
		t.Fatalf("unexpected width column budgets: narrow=%d wide=%d", narrow, wide)
	}
}

func TestCaptionPreparedChunksPulseAndOverflow(t *testing.T) {
	cases := []struct {
		count    int
		dots     int
		overflow string
	}{
		{0, 0, ""},
		{1, 1, ""},
		{3, 3, ""},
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

	var st captionState
	now := time.Unix(8000, 0)

	// Zero chunks stay hidden.
	st.receive(event{Type: "caption", Phase: "listening"}, now)
	if st.showPreparedDots() {
		t.Fatal("prepared dots must stay hidden when preparedChunks == 0")
	}

	// Receiving pulse=1 starts 560ms breathing pulse while listening.
	st.receive(event{Type: "caption", Phase: "listening", PreparedChunks: 2, PreparedChunkPulse: 1}, now)
	if !st.showPreparedDots() || st.preparedChunks != 2 {
		t.Fatalf("expected 2 prepared dots visible, got show=%v count=%d", st.showPreparedDots(), st.preparedChunks)
	}
	if p, pulsing := st.preparedPulseProgress(now); !pulsing || p != 0 {
		t.Fatalf("expected pulse start at t=0, got p=%.3f pulsing=%v", p, pulsing)
	}
	mid := now.Add(200 * time.Millisecond)
	changed, more := st.step(mid)
	if !changed || !more {
		t.Fatalf("expected active pulse frame at 200ms, changed=%v more=%v", changed, more)
	}
	if p, pulsing := st.preparedPulseProgress(mid); !pulsing || p <= 0.3 || p >= 0.4 {
		t.Fatalf("expected mid-pulse progress ~0.357, got p=%.3f pulsing=%v", p, pulsing)
	}

	// Settles cleanly after 560ms.
	end := now.Add(preparedChunkPulseDur + 10*time.Millisecond)
	changed, _ = st.step(end)
	if !changed {
		t.Fatal("expected settled transition repaint after pulse duration")
	}
	if _, pulsing := st.preparedPulseProgress(end); pulsing {
		t.Fatal("expected pulse to settle after 560ms")
	}

	// Same pulse does not re-trigger; incremented pulse restarts timer.
	st.receive(event{Type: "caption", Phase: "listening", PreparedChunks: 7, PreparedChunkPulse: 1}, end)
	if _, pulsing := st.preparedPulseProgress(end); pulsing {
		t.Fatal("unchanged pulse must not restart glow")
	}
	st.receive(event{Type: "caption", Phase: "listening", PreparedChunks: 7, PreparedChunkPulse: 2}, end)
	if _, pulsing := st.preparedPulseProgress(end); !pulsing {
		t.Fatal("incremented pulse must restart glow")
	}
	if lbl := st.preparedDotsLabel("zh"); lbl != "已后台预识 7 段" {
		t.Fatalf("unexpected zh label: %q", lbl)
	}
	if lbl := st.preparedDotsLabel("en"); lbl != "7 segments ready" {
		t.Fatalf("unexpected en label: %q", lbl)
	}

	// Leaving listening clears dots.
	st.receive(event{Type: "caption", Phase: "transcribing", PreparedChunks: 7, PreparedChunkPulse: 2}, end)
	if st.showPreparedDots() || st.preparedChunks != 0 {
		t.Fatalf("expected prepared dots cleared on transcribing, got show=%v count=%d", st.showPreparedDots(), st.preparedChunks)
	}
}

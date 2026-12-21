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
	lines := wrapCaptionLines(long, captionMaxCols)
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

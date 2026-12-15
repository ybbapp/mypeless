package mobileapp

import (
	"strings"
	"time"
)

const (
	captionSuccessHold   = 3500 * time.Millisecond
	captionCancelledHold = 1800 * time.Millisecond
	captionErrorHold     = 2800 * time.Millisecond
	captionCursorBlink   = 520 * time.Millisecond
)

type captionState struct {
	visible       bool
	phase         string
	mode          string
	sttModel      string
	aiModel       string
	aiProvider    string
	autoPolish    bool
	canSkipPolish bool
	hasPolished   bool
	target        []rune
	displayed     []rune
	nextStepAt    time.Time
	hideAt        time.Time
	cursorOn      bool
	cursorFlipAt  time.Time
}

func isCaptionStreaming(phase string) bool {
	return phase == "listening" || phase == "transcribing" || phase == "polishing" || phase == "injecting"
}

func isCaptionTerminal(phase string) bool {
	return phase == "success" || phase == "error" || phase == "cancelled"
}

func captionHoldDuration(phase string) time.Duration {
	switch phase {
	case "success":
		return captionSuccessHold
	case "cancelled":
		return captionCancelledHold
	case "error":
		return captionErrorHold
	default:
		return 0
	}
}

// computeCaptionPopStep mirrors web/stream/public/caption.js computePopStep
// so words/characters pop in smoothly one-by-one without lagging behind fast ASR.
func computeCaptionPopStep(remaining int) (count int, delay time.Duration) {
	switch {
	case remaining <= 0:
		return 0, 0
	case remaining <= 6:
		return 1, 36 * time.Millisecond
	case remaining <= 16:
		return 1, 24 * time.Millisecond
	case remaining <= 36:
		return 1, 16 * time.Millisecond
	case remaining <= 80:
		return 2, 16 * time.Millisecond
	default:
		n := (remaining + 17) / 18
		if n > remaining {
			n = remaining
		}
		return n, 16 * time.Millisecond
	}
}

func commonRunePrefix(a, b []rune) int {
	limit := min(len(a), len(b))
	i := 0
	for i < limit && a[i] == b[i] {
		i++
	}
	return i
}

func (c *captionState) reset() {
	*c = captionState{}
}

func (c *captionState) receive(msg event, now time.Time) {
	phase := strings.TrimSpace(msg.Phase)
	if phase == "" || phase == "idle" {
		if isCaptionTerminal(c.phase) && !c.hideAt.IsZero() && now.Before(c.hideAt) {
			return
		}
		c.reset()
		return
	}

	prevPhase := c.phase
	c.visible = true
	c.phase = phase
	c.mode = msg.Mode
	if msg.STTModel != "" {
		c.sttModel = msg.STTModel
	}
	if msg.AIModel != "" {
		c.aiModel = msg.AIModel
	}
	if msg.AIProvider != "" {
		c.aiProvider = msg.AIProvider
	}
	c.autoPolish = msg.AutoPolish
	c.canSkipPolish = msg.CanSkipPolish

	rawText := ""
	switch phase {
	case "listening", "transcribing":
		// Match Web caption.js: live listening/transcribing always streams STT partialText,
		// never shadowed by background live-polish draft text.
		rawText = msg.PartialText
	case "polishing":
		rawText = msg.PolishedText
		if rawText == "" {
			rawText = msg.PartialText
		}
	default:
		rawText = msg.PolishedText
		if rawText == "" {
			rawText = msg.PartialText
		}
	}
	rawText = strings.TrimSpace(rawText)
	c.hasPolished = strings.TrimSpace(msg.PolishedText) != ""

	if isCaptionTerminal(phase) {
		if rawText != "" {
			r := []rune(rawText)
			c.target = r
			c.displayed = append([]rune(nil), r...)
		} else {
			c.displayed = append([]rune(nil), c.target...)
		}
		c.nextStepAt = time.Time{}
		c.cursorOn = false
		c.cursorFlipAt = time.Time{}
		c.hideAt = now.Add(captionHoldDuration(phase))
		return
	}

	// Streaming phase (listening / transcribing / polishing / injecting).
	c.hideAt = time.Time{}
	if prevPhase != phase && (prevPhase == "" || isCaptionTerminal(prevPhase)) {
		c.displayed = nil
		c.target = nil
	}
	if c.cursorFlipAt.IsZero() {
		c.cursorOn = true
		c.cursorFlipAt = now.Add(captionCursorBlink)
	}

	// Keep existing recognized text visible during the brief polishing handoff before polishedText arrives.
	if rawText == "" && phase == "polishing" && len(c.target) > 0 {
		return
	}

	nextTarget := []rune(rawText)
	prefix := commonRunePrefix(c.displayed, nextTarget)
	if prefix < len(c.displayed) {
		c.displayed = c.displayed[:prefix]
	}
	c.target = nextTarget
	if len(c.displayed) < len(c.target) && c.nextStepAt.IsZero() {
		c.nextStepAt = now
	}
}

// step advances the word/character pop queue and cursor blink.
// Returns changed=true when visible UI changed, and more=true while animation frames are still needed.
func (c *captionState) step(now time.Time) (changed bool, more bool) {
	if !c.visible {
		return false, false
	}
	if !c.hideAt.IsZero() {
		if !now.Before(c.hideAt) {
			c.reset()
			return true, false
		}
		return false, true
	}

	pending := len(c.target) - len(c.displayed)
	if pending > 0 && !c.nextStepAt.IsZero() && !now.Before(c.nextStepAt) {
		count, delay := computeCaptionPopStep(pending)
		if count > 0 {
			end := min(len(c.target), len(c.displayed)+count)
			c.displayed = append(c.displayed, c.target[len(c.displayed):end]...)
			changed = true
		}
		if len(c.displayed) < len(c.target) {
			c.nextStepAt = now.Add(delay)
		} else {
			c.nextStepAt = time.Time{}
		}
	}

	streaming := c.phase == "listening" || c.phase == "transcribing" || c.phase == "polishing"
	if streaming && !c.cursorFlipAt.IsZero() && !now.Before(c.cursorFlipAt) {
		c.cursorOn = !c.cursorOn
		c.cursorFlipAt = now.Add(captionCursorBlink)
		changed = true
	}

	more = len(c.displayed) < len(c.target) || streaming || !c.hideAt.IsZero()
	return changed, more
}

func (c *captionState) displayText() string {
	text := string(c.displayed)
	if len(c.displayed) > 84 {
		text = "…" + string(c.displayed[len(c.displayed)-84:])
	}
	if text == "" {
		switch c.phase {
		case "listening":
			text = "正在聆听，请说话…"
		case "transcribing":
			text = "正在转写…"
		case "polishing":
			text = "AI 润色中…"
		case "injecting":
			text = "正在上屏…"
		case "cancelled":
			text = "已取消听写"
		case "error":
			text = "识别失败，请重试"
		}
	}
	if (c.phase == "listening" || c.phase == "transcribing" || c.phase == "polishing") && c.cursorOn {
		text += " ▍"
	}
	return text
}

func (c *captionState) badgeLabel() string {
	switch c.phase {
	case "listening":
		if len(c.target) == 0 {
			return "● 正在聆听"
		}
		return "● 实时转写"
	case "transcribing":
		return "● 语音识别中"
	case "polishing":
		if !c.hasPolished {
			return "✦ AI 润色思考中"
		}
		return "✦ AI 润色中"
	case "injecting":
		return "✓ 正在输入"
	case "success":
		if c.hasPolished {
			return "✓ 润色完成"
		}
		return "✓ 识别完成"
	case "cancelled":
		return "已取消"
	case "error":
		return "识别失败"
	default:
		return "● " + c.phase
	}
}

func (c *captionState) modelLabel() string {
	switch c.phase {
	case "listening", "transcribing":
		if c.sttModel != "" {
			return c.sttModel
		}
		if c.aiModel != "" {
			return "✦ " + c.aiModel
		}
		return ""
	case "polishing":
		if c.aiModel != "" {
			return "✦ " + c.aiModel
		}
		return c.sttModel
	default:
		if c.hasPolished && c.aiModel != "" {
			return "✦ " + c.aiModel
		}
		if c.sttModel != "" {
			return c.sttModel
		}
		if c.aiModel != "" {
			return "✦ " + c.aiModel
		}
		return ""
	}
}

package mobileapp

import (
	"fmt"
	"strings"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
)

const (
	captionSuccessHold       = 3500 * time.Millisecond
	captionCancelledHold     = 1800 * time.Millisecond
	captionErrorHold         = 2800 * time.Millisecond
	captionCursorBlink       = 520 * time.Millisecond
	preparedChunkMaxDots     = 5
	preparedChunkPulseDur    = 560 * time.Millisecond
	captionMaxLines          = 3
	captionMaxCols           = 96
	captionDefaultMobileCols = 36
	captionMinCols           = 18
	captionModelMaxCols      = 24
	captionModelSkipMaxCols  = 16
	captionLineH             = float32(23)
	captionLineGap           = float32(3)
	captionViewportH         = float32(captionMaxLines)*captionLineH + float32(captionMaxLines-1)*captionLineGap
)

type captionState struct {
	visible            bool
	phase              string
	mode               string
	sttModel           string
	aiModel            string
	aiProvider         string
	autoPolish         bool
	canSkipPolish      bool
	hasPolished        bool
	preparedChunks     int
	preparedChunkPulse int
	lastPulse          int
	pulseStartAt       time.Time
	lastStepNow        time.Time
	telemetry          *domain.CaptionTelemetry
	target             []rune
	displayed          []rune
	nextStepAt         time.Time
	hideAt             time.Time
	cursorOn           bool
	cursorFlipAt       time.Time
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
	c.lastStepNow = now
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
	if phase == "listening" {
		c.preparedChunks = max(0, msg.PreparedChunks)
		c.preparedChunkPulse = max(0, msg.PreparedChunkPulse)
		if c.preparedChunkPulse > c.lastPulse {
			c.lastPulse = c.preparedChunkPulse
			c.pulseStartAt = now
		} else if c.preparedChunkPulse == 0 {
			c.lastPulse = 0
			c.pulseStartAt = time.Time{}
		}
	} else {
		c.preparedChunks = 0
		c.preparedChunkPulse = 0
		c.lastPulse = 0
		c.pulseStartAt = time.Time{}
	}
	if msg.Telemetry != nil && !msg.Telemetry.IsEmpty() {
		tel := *msg.Telemetry
		c.telemetry = &tel
	}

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
		// In-place ASR revision (e.g. punctuation inserted or homophone corrected):
		// preserve displayed length instead of rewinding to `prefix`, which would
		// collapse scrolled multi-line subtitles back to line 1 and re-type them.
		keep := min(len(c.displayed), len(nextTarget))
		c.displayed = append(c.displayed[:0], nextTarget[:keep]...)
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

	c.lastStepNow = now
	pulsing := false
	if !c.pulseStartAt.IsZero() {
		elapsed := now.Sub(c.pulseStartAt)
		if elapsed >= 0 && elapsed < preparedChunkPulseDur {
			pulsing = true
			changed = true
		} else if elapsed >= preparedChunkPulseDur {
			c.pulseStartAt = time.Time{}
			changed = true
		}
	}

	streaming := c.phase == "listening" || c.phase == "transcribing" || c.phase == "polishing"
	if streaming && !c.cursorFlipAt.IsZero() && !now.Before(c.cursorFlipAt) {
		c.cursorOn = !c.cursorOn
		c.cursorFlipAt = now.Add(captionCursorBlink)
		changed = true
	}

	more = len(c.displayed) < len(c.target) || pulsing || streaming || !c.hideAt.IsZero()
	return changed, more
}

func preparedDotsSpec(count int) (dots int, overflow string) {
	if count <= 0 {
		return 0, ""
	}
	if count <= preparedChunkMaxDots {
		return count, ""
	}
	return preparedChunkMaxDots, fmt.Sprintf("·%d", count)
}

func preparedDotsWidth(count int) float32 {
	dots, overflow := preparedDotsSpec(count)
	if dots == 0 {
		return 0
	}
	w := float32(4) + float32(dots)*4.6 + float32(max(0, dots-1))*5.0 + float32(4)
	if overflow != "" {
		w += 18
		if count >= 10 {
			w += 5
		}
	}
	return w
}

func (c *captionState) showPreparedDots() bool {
	return c.phase == "listening" && c.preparedChunks > 0
}

func (c *captionState) preparedDotsLabel(lang domain.Language) string {
	return i18n.T(lang, "capsule.preparedChunksLabel", c.preparedChunks)
}

func (c *captionState) preparedPulseProgress(now time.Time) (float32, bool) {
	if c.pulseStartAt.IsZero() {
		return 1, false
	}
	if now.IsZero() {
		now = c.lastStepNow
	}
	elapsed := now.Sub(c.pulseStartAt)
	if elapsed >= 0 && elapsed < preparedChunkPulseDur {
		return float32(elapsed) / float32(preparedChunkPulseDur), true
	}
	return 1, false
}

func (c *captionState) baseText() string {
	text := string(c.displayed)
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
	return text
}

func (c *captionState) isCursorVisible() bool {
	return (c.phase == "listening" || c.phase == "transcribing" || c.phase == "polishing") && c.cursorOn
}

func (c *captionState) displayText() string {
	text := c.baseText()
	if c.isCursorVisible() {
		text += " ▍"
	}
	return text
}

func captionColsForWidth(widthPt float32) int {
	if widthPt <= 0 {
		return captionDefaultMobileCols
	}
	// Reserve 16pt for the inline cursor bar + right breathing margin, and budget
	// a conservative 8.5pt per visual column so wrapped lines never trigger
	// secondary soft-wrapping or ellipsis clipping. Wide iPad viewports scale up
	// to captionMaxCols (96) instead of capping at 42.
	cols := int((widthPt - 16) / 8.5)
	if cols < captionMinCols {
		return captionMinCols
	}
	if cols > captionMaxCols {
		return captionMaxCols
	}
	return cols
}

func (c *captionState) baseLinesForCols(maxCols int) []string {
	if maxCols <= 0 {
		maxCols = captionMaxCols
	}
	base := c.baseText()
	if len(c.displayed) > 0 && len(c.displayed) < len(c.target) && commonRunePrefix(c.displayed, c.target) == len(c.displayed) {
		return wrapCaptionLinesWithLookahead(base, string(c.target), maxCols)
	}
	return wrapCaptionLines(base, maxCols)
}

func (c *captionState) displayLines() []string {
	lines := c.baseLinesForCols(captionMaxCols)
	if len(lines) == 0 {
		return nil
	}
	if c.isCursorVisible() {
		lines[len(lines)-1] += " ▍"
	}
	return lines
}

func visualRuneWidth(r rune) int {
	switch {
	case r >= 0x1100 && r <= 0x115F,
		r >= 0x2E80 && r <= 0xA4CF && r != 0x303F,
		r >= 0xAC00 && r <= 0xD7A3,
		r >= 0xF900 && r <= 0xFAFF,
		r >= 0xFE10 && r <= 0xFE6F,
		r >= 0xFF00 && r <= 0xFF60,
		r >= 0xFFE0 && r <= 0xFFE6,
		r >= 0x1F300 && r <= 0x1FAFF,
		r >= 0x20000 && r <= 0x3FFFD:
		return 2
	default:
		return 1
	}
}

func wrapCaptionLines(raw string, maxCols int) []string {
	return wrapCaptionLinesWithLookahead(raw, raw, maxCols)
}

func wrapCaptionLinesWithLookahead(raw, target string, maxCols int) []string {
	normalized := strings.ReplaceAll(raw, "\r\n", "\n")
	normalized = strings.ReplaceAll(normalized, "\r", "\n")
	normTarget := strings.ReplaceAll(target, "\r\n", "\n")
	normTarget = strings.ReplaceAll(normTarget, "\r", "\n")
	paras := strings.Split(normalized, "\n")
	targetParas := strings.Split(normTarget, "\n")
	var allLines []string
	for idx, para := range paras {
		trimmed := strings.Trim(para, " \t")
		if trimmed == "" {
			continue
		}
		targetPara := trimmed
		if idx == len(paras)-1 && idx < len(targetParas) {
			tp := strings.TrimLeft(targetParas[idx], " \t")
			if strings.HasPrefix(tp, trimmed) {
				targetPara = tp
			}
		}
		allLines = append(allLines, wrapCaptionParagraphWithLookahead(trimmed, targetPara, maxCols)...)
	}
	return allLines
}

func wrapCaptionParagraphWithLookahead(para, targetPara string, maxCols int) []string {
	runes := []rune(para)
	targetRunes := []rune(targetPara)
	var lines []string
	var cur []rune
	curCols := 0
	pendingSpace := false

	flush := func() {
		if len(cur) > 0 {
			lines = append(lines, string(cur))
			cur = nil
		}
		curCols = 0
		pendingSpace = false
	}

	for i := 0; i < len(runes); {
		r := runes[i]
		if r == ' ' || r == '\t' {
			for i < len(runes) && (runes[i] == ' ' || runes[i] == '\t') {
				i++
			}
			if curCols > 0 {
				pendingSpace = true
			}
			continue
		}
		w := visualRuneWidth(r)
		if w > 1 {
			i++
			need := w
			if pendingSpace {
				need++
			}
			if maxCols > 0 && curCols > 0 && curCols+need > maxCols {
				flush()
			}
			if pendingSpace {
				cur = append(cur, ' ')
				curCols++
				pendingSpace = false
			}
			cur = append(cur, r)
			curCols += w
			continue
		}
		start := i
		for i < len(runes) && runes[i] != ' ' && runes[i] != '\t' && visualRuneWidth(runes[i]) == 1 {
			i++
		}
		token := runes[start:i]
		tokenW := len(token)
		// When streaming a partial ASCII word whose full spelling is already known
		// in targetRunes, budget the full word width up front so the first letters
		// start directly on the next line instead of teleporting mid-word.
		lookaheadW := tokenW
		if i == len(runes) && len(targetRunes) > len(runes) {
			j := i
			for j < len(targetRunes) && targetRunes[j] != ' ' && targetRunes[j] != '\t' && visualRuneWidth(targetRunes[j]) == 1 {
				j++
			}
			if j > i {
				lookaheadW = j - start
			}
		}
		if maxCols <= 0 {
			if pendingSpace {
				cur = append(cur, ' ')
				curCols++
				pendingSpace = false
			}
			cur = append(cur, token...)
			curCols += tokenW
			continue
		}
		if lookaheadW <= maxCols {
			spaceW := 0
			if pendingSpace {
				spaceW = 1
			}
			if curCols > 0 && curCols+spaceW+lookaheadW > maxCols {
				flush()
			}
			if pendingSpace {
				cur = append(cur, ' ')
				curCols++
				pendingSpace = false
			}
			cur = append(cur, token...)
			curCols += tokenW
			continue
		}
		if tokenW <= maxCols {
			spaceW := 0
			if pendingSpace {
				spaceW = 1
			}
			if curCols > 0 && curCols+spaceW+tokenW > maxCols {
				flush()
			}
			if pendingSpace {
				cur = append(cur, ' ')
				curCols++
				pendingSpace = false
			}
			cur = append(cur, token...)
			curCols += tokenW
			continue
		}
		if curCols > 0 {
			flush()
		}
		for k := 0; k < len(token); k += maxCols {
			end := min(k+maxCols, len(token))
			if end < len(token) {
				lines = append(lines, string(token[k:end]))
			} else {
				cur = append(cur[:0], token[k:end]...)
				curCols = end - k
			}
		}
	}
	flush()
	return lines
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

func captionVisualCols(s string) int {
	cols := 0
	for _, r := range s {
		cols += visualRuneWidth(r)
	}
	return cols
}

func (c *captionState) formatAIModelLabel(maxCols int) string {
	full := domain.FormatModelWithProvider(c.aiProvider, c.aiModel, "", true)
	if full == "" {
		return ""
	}
	compact := domain.FormatModelWithProvider(c.aiProvider, c.aiModel, "", false)
	showProvider := true
	if maxCols > 0 && full != compact && captionVisualCols("✦ "+full) > maxCols {
		showProvider = false
	}
	label := domain.FormatModelWithProvider(c.aiProvider, c.aiModel, "", showProvider)
	if label == "" {
		return ""
	}
	return "✦ " + label
}

func (c *captionState) modelLabelForBudget(maxCols int) string {
	switch c.phase {
	case "listening", "transcribing":
		if c.sttModel != "" {
			return c.sttModel
		}
		return c.formatAIModelLabel(maxCols)
	case "polishing":
		if lbl := c.formatAIModelLabel(maxCols); lbl != "" {
			return lbl
		}
		return c.sttModel
	default:
		if c.hasPolished {
			if lbl := c.formatAIModelLabel(maxCols); lbl != "" {
				return lbl
			}
		}
		if c.sttModel != "" {
			return c.sttModel
		}
		return c.formatAIModelLabel(maxCols)
	}
}

func (c *captionState) modelLabel() string {
	budget := captionModelMaxCols
	if c.canSkipPolish && c.phase == "polishing" {
		budget = captionModelSkipMaxCols
	}
	return c.modelLabelForBudget(budget)
}

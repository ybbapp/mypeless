package mobileapp

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/egoist/mygo"
	"github.com/ybbapp/mypeless/internal/buildinfo"
	"github.com/ybbapp/mypeless/internal/domain"
)

const (
	captionTelemetryPrefKey    = "mobile-caption-telemetry"
	mobileWarnLatencyMS        = int64(1500)
	mobileWarnRTF              = float32(0.6)
	captionTabletShortEdge     = float32(560)
	captionTabletWidthFallback = float32(700)
	captionOverlayMaxWidth     = float32(680)
	captionOverlayWidthRatio   = float32(0.82)
)

type mobileTelemetrySegment struct {
	text string
	warn bool
}

type captionTelemetryPref struct {
	Enabled bool `json:"enabled"`
}

func (remote *app) captionTelemetryEnabled() bool {
	return buildinfo.IsDebug() && !remote.captionTelemetryDisabled
}

func (remote *app) debugFooterText() string {
	var model string
	var memMB int
	var latMS int64
	if remote.captionTelemetryEnabled() {
		if tel := remote.captionAnim.telemetry; tel != nil && !tel.IsEmpty() {
			model = strings.TrimSpace(tel.STTModel)
			if model == "" {
				model = strings.TrimSpace(tel.STTEngine)
			}
			memMB = tel.STTMemMB
			latMS = tel.STTLatencyMS
			if latMS <= 0 {
				latMS = tel.STTFirstMS
			}
		}
	}
	if model == "" {
		model = strings.TrimSpace(remote.captionAnim.sttModel)
	}
	return buildinfo.FormatDebugFooter(model, memMB, latMS, currentMobileVersion())
}

func (remote *app) loadCaptionTelemetryPref(data []byte) {
	if len(data) == 0 {
		remote.captionTelemetryDisabled = false
		return
	}
	var p captionTelemetryPref
	if json.Unmarshal(data, &p) != nil {
		remote.captionTelemetryDisabled = false
		return
	}
	remote.captionTelemetryDisabled = !p.Enabled
}

func (remote *app) setCaptionTelemetryEnabled(enabled bool) {
	remote.captionTelemetryDisabled = !enabled
	if !enabled {
		remote.captionTelemetryExpanded = false
	}
	if remote.window != nil {
		data, _ := json.Marshal(captionTelemetryPref{Enabled: enabled})
		if mygo.Secrets.Set(captionTelemetryPrefKey, data) != nil {
			remote.status = "设置未能保存"
		}
	}
	remote.bumpCaption()
	remote.refresh()
}

func isCaptionTabletViewport(w, h float32) bool {
	if w > 0 && h > 0 {
		return min(w, h) >= captionTabletShortEdge
	}
	return w >= captionTabletWidthFallback
}

func captionCardMaxWidth(stageW float32) float32 {
	if stageW <= 0 {
		return captionOverlayMaxWidth
	}
	return min(captionOverlayMaxWidth, stageW*captionOverlayWidthRatio)
}

func captionFontSizeFor(isTablet bool) float32 {
	if isTablet {
		return 16
	}
	return 15.5
}

func captionLineHeightFor(isTablet bool) float32 {
	if isTablet {
		return 24
	}
	return captionLineH
}

// captionLineBudget returns the visible line count and whether scrolling is
// needed for the main captionBar:
//   - Phone portrait: dynamic 3..5 lines (expandable to 8 lines scrollable)
//   - iPad:           dynamic 4..6 lines (expandable to 10 lines scrollable)
func captionLineBudget(isTablet, expanded bool, contentLines int) (visibleLines int, scrollable bool) {
	minLines, maxCollapsed, maxExpanded := 3, 5, 8
	if isTablet {
		minLines, maxCollapsed, maxExpanded = 4, 6, 10
	}
	if contentLines < minLines {
		contentLines = minLines
	}
	if expanded {
		if contentLines > maxExpanded {
			return maxExpanded, true
		}
		return contentLines, true
	}
	if contentLines > maxCollapsed {
		return maxCollapsed, true
	}
	return contentLines, false
}

func captionOverlayMaxLines(isTablet bool, stageH float32) int {
	if isTablet || stageH >= 480 {
		return 4
	}
	return 3
}

func isMobileTelemetryWarn(latencyMS int64, rtf float32) bool {
	return latencyMS > mobileWarnLatencyMS || rtf > mobileWarnRTF
}

func formatMobileTelemetryMemMB(mb int) string {
	if mb <= 0 {
		return ""
	}
	if mb >= 1024 {
		return fmt.Sprintf("%.2f GB", float64(mb)/1024.0)
	}
	return fmt.Sprintf("%d MB", mb)
}

func formatMobileTelemetryModelShort(tel *domain.CaptionTelemetry, includeBackend bool) string {
	if tel == nil {
		return ""
	}
	name := strings.TrimSpace(tel.STTModel)
	if name != "" {
		if size, ok := strings.CutPrefix(name, "Qwen3-ASR-"); ok {
			size, _, _ = strings.Cut(size, "-")
			name = "Qwen3-ASR " + size
		}
	}
	if name == "" {
		name = strings.TrimSpace(tel.STTEngine)
	}
	if name == "" {
		return ""
	}
	if includeBackend {
		if b := strings.TrimSpace(tel.STTBackend); b != "" {
			return fmt.Sprintf("%s (%s)", name, b)
		}
	}
	return name
}

func formatMobileTelemetrySegments(phase string, tel *domain.CaptionTelemetry) []mobileTelemetrySegment {
	if tel == nil || tel.IsEmpty() {
		return nil
	}
	isStreaming := phase == "listening" || phase == "transcribing"
	var segs []mobileTelemetrySegment

	if label := formatMobileTelemetryModelShort(tel, isStreaming); label != "" {
		segs = append(segs, mobileTelemetrySegment{text: label})
	}

	latMS := tel.STTLatencyMS
	if latMS <= 0 && isStreaming {
		latMS = tel.STTFirstMS
	}
	if latMS > 0 {
		warn := isMobileTelemetryWarn(latMS, tel.STTRTF)
		if !isStreaming && tel.STTRTF > 0 {
			segs = append(segs, mobileTelemetrySegment{
				text: fmt.Sprintf("%dms (%.2f×)", latMS, tel.STTRTF),
				warn: warn,
			})
		} else {
			segs = append(segs, mobileTelemetrySegment{
				text: fmt.Sprintf("%dms", latMS),
				warn: warn,
			})
		}
	}

	if tel.STTMemMB > 0 {
		segs = append(segs, mobileTelemetrySegment{text: formatMobileTelemetryMemMB(tel.STTMemMB)})
	}

	if !isStreaming && tel.LLMLatencyMS > 0 {
		segs = append(segs, mobileTelemetrySegment{
			text: fmt.Sprintf("✦ %dms", tel.LLMLatencyMS),
			warn: tel.LLMLatencyMS > mobileWarnLatencyMS,
		})
	}

	return segs
}

func formatMobileTelemetryCompact(phase string, tel *domain.CaptionTelemetry) string {
	segs := formatMobileTelemetrySegments(phase, tel)
	if len(segs) == 0 {
		return ""
	}
	parts := make([]string, len(segs))
	for i, seg := range segs {
		parts[i] = seg.text
	}
	return strings.Join(parts, " · ")
}

func formatMobileTelemetryDetail(tel *domain.CaptionTelemetry) string {
	if tel == nil || tel.IsEmpty() {
		return ""
	}
	var parts []string
	if eng := strings.TrimSpace(tel.STTEngine); eng != "" {
		if b := strings.TrimSpace(tel.STTBackend); b != "" {
			parts = append(parts, fmt.Sprintf("%s (%s)", eng, b))
		} else {
			parts = append(parts, eng)
		}
	} else if b := strings.TrimSpace(tel.STTBackend); b != "" {
		parts = append(parts, b)
	}
	if host := strings.TrimSpace(tel.ComputeHost); host != "" {
		parts = append(parts, host)
	}
	if tel.AudioDurationMS > 0 {
		parts = append(parts, fmt.Sprintf("Audio %.1fs", float64(tel.AudioDurationMS)/1000.0))
	}
	if tel.STTRTF > 0 {
		parts = append(parts, fmt.Sprintf("RTF %.2f×", tel.STTRTF))
	}
	if tel.STTFirstMS > 0 {
		parts = append(parts, fmt.Sprintf("1st %dms", tel.STTFirstMS))
	}
	if tel.STTMemMB > 0 {
		mem := "Mem " + formatMobileTelemetryMemMB(tel.STTMemMB)
		if tel.STTMemPeakMB > tel.STTMemMB {
			mem += " (Peak " + formatMobileTelemetryMemMB(tel.STTMemPeakMB) + ")"
		}
		parts = append(parts, mem)
	}
	if tel.LLMTTFTMS > 0 && tel.LLMLatencyMS > 0 {
		parts = append(parts, fmt.Sprintf("LLM %d/%dms", tel.LLMTTFTMS, tel.LLMLatencyMS))
	} else if tel.LLMTTFTMS > 0 {
		parts = append(parts, fmt.Sprintf("TTFT %dms", tel.LLMTTFTMS))
	} else if tel.LLMLatencyMS > 0 {
		parts = append(parts, fmt.Sprintf("LLM %dms", tel.LLMLatencyMS))
	}
	if tel.LLMTokensPerSec > 0 {
		parts = append(parts, fmt.Sprintf("%.0f tok/s", tel.LLMTokensPerSec))
	}
	return strings.Join(parts, " · ")
}

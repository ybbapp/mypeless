package overlay

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/buildinfo"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
)

const (
	capsuleTelemetryBarH       = 21 // 1px hairline + 20px single-line micro-metrics row
	capsuleTelemetryDetailH    = 20
	telemetryWarnLatencyMS     = int64(1500)
	telemetryWarnRTF           = float32(0.6)
)

var (
	colorTelemetryMuted = style.LightDark(style.RGBA(15, 23, 42, 0.54), style.RGBA(248, 250, 252, 0.55))
	colorTelemetrySep   = style.LightDark(style.RGBA(15, 23, 42, 0.28), style.RGBA(248, 250, 252, 0.28))
	colorTelemetryWarn  = style.LightDark(style.RGBA(180, 83, 9, 0.85), style.RGBA(251, 191, 36, 0.82))
	colorTelemetryHover = style.LightDark(style.RGBA(15, 23, 42, 0.04), style.RGBA(255, 255, 255, 0.05))
)

type telemetrySegment struct {
	text string
	warn bool
}

func formatTelemetryMemMB(mb int) string {
	if mb <= 0 {
		return ""
	}
	if mb >= 1024 {
		return fmt.Sprintf("%.2f GB", float64(mb)/1024.0)
	}
	return fmt.Sprintf("%d MB", mb)
}

func resolveCapsuleMicDevice(cs domain.CapsuleState) string {
	if mic := domain.FormatMicDeviceName(cs.MicDeviceName); mic != "" {
		return mic
	}
	if cs.Telemetry != nil {
		return domain.FormatMicDeviceName(cs.Telemetry.MicDevice)
	}
	return ""
}

func truncateMicLabel(name string, maxCols int) string {
	if maxCols <= 0 || name == "" {
		return name
	}
	runes := []rune(name)
	cols := 0
	for i, r := range runes {
		w := visualRuneWidth(r)
		if cols+w > maxCols {
			if i == 0 {
				return string(runes[:1]) + "…"
			}
			return strings.TrimRight(string(runes[:i]), " ") + "…"
		}
		cols += w
	}
	return name
}

func formatCapsuleRouteBadge(tr *i18n.Translator, uiLang domain.Language, snap domain.AppSnapshot) (label string, localOnly bool) {
	audioSrc := strings.ToLower(strings.TrimSpace(snap.Capsule.AudioSource))
	sttRoute := strings.ToLower(strings.TrimSpace(snap.Capsule.STTRoute))

	if audioSrc == "" {
		audioSrc = "local"
	}
	if sttRoute == "" {
		if snap.Settings.STT.Provider == "" || snap.Settings.STT.Provider == domain.STTAppleSpeech || snap.Settings.STT.Provider == domain.STTSGLangOmni || snap.Settings.STT.Provider == domain.STTOMLX {
			sttRoute = "local"
		} else {
			sttRoute = "cloud"
		}
	}

	micLabel := truncateMicLabel(resolveCapsuleMicDevice(snap.Capsule), 24)
	if micLabel == "" {
		micLabel = tr.T(uiLang, "capsule.route.localMic")
		switch audioSrc {
		case "lan":
			micLabel = tr.T(uiLang, "capsule.route.lanMic")
		case "watch":
			micLabel = tr.T(uiLang, "capsule.route.watchMic")
		}
	}

	sttLabel := tr.T(uiLang, "capsule.route.localSTT")
	localOnly = true
	if sttRoute == "cloud" {
		sttLabel = tr.T(uiLang, "capsule.route.cloudSTT")
		localOnly = false
	}

	return micLabel + " · " + sttLabel, localOnly
}

func formatTelemetryModelShort(tel *domain.CaptionTelemetry, includeBackend bool) string {
	if tel == nil {
		return ""
	}
	name := domain.FormatDisplaySTTModel(tel.STTModel)
	if name == "" {
		name = domain.FormatDisplaySTTModel(tel.STTEngine)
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

func formatTelemetrySegments(phase domain.CapsulePhase, tel *domain.CaptionTelemetry) []telemetrySegment {
	if tel == nil || tel.IsEmpty() {
		return nil
	}
	isStreamingPhase := phase == domain.CapsuleListening || phase == domain.CapsuleTranscribing
	var segs []telemetrySegment

	if label := formatTelemetryModelShort(tel, isStreamingPhase); label != "" {
		segs = append(segs, telemetrySegment{text: label})
	}

	latMS := tel.STTLatencyMS
	if latMS <= 0 && isStreamingPhase {
		latMS = tel.STTFirstMS
	}
	if latMS > 0 {
		warn := latMS > telemetryWarnLatencyMS || tel.STTRTF > telemetryWarnRTF
		if !isStreamingPhase && tel.STTRTF > 0 {
			segs = append(segs, telemetrySegment{
				text: fmt.Sprintf("%dms (%.2f×)", latMS, tel.STTRTF),
				warn: warn,
			})
		} else {
			segs = append(segs, telemetrySegment{
				text: fmt.Sprintf("%dms", latMS),
				warn: warn,
			})
		}
	}

	if tel.STTMemMB > 0 {
		segs = append(segs, telemetrySegment{text: formatTelemetryMemMB(tel.STTMemMB)})
	}

	if !isStreamingPhase && tel.LLMLatencyMS > 0 {
		segs = append(segs, telemetrySegment{
			text: fmt.Sprintf("✦ %dms", tel.LLMLatencyMS),
			warn: tel.LLMLatencyMS > telemetryWarnLatencyMS,
		})
	}

	if !isStreamingPhase {
		if mic := truncateMicLabel(domain.FormatMicDeviceName(tel.MicDevice), 20); mic != "" {
			segs = append(segs, telemetrySegment{text: mic})
		}
	}

	if ver := strings.TrimLeft(strings.TrimSpace(buildinfo.Version), "vV"); ver != "" {
		segs = append(segs, telemetrySegment{text: ver})
	}
	if bt := strings.TrimSpace(buildinfo.BuildTime); bt != "" {
		segs = append(segs, telemetrySegment{text: bt})
	}

	return segs
}

func formatTelemetryDetailLine(tel *domain.CaptionTelemetry) string {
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
		mem := "Mem " + formatTelemetryMemMB(tel.STTMemMB)
		if tel.STTMemPeakMB > tel.STTMemMB {
			mem += " (Peak " + formatTelemetryMemMB(tel.STTMemPeakMB) + ")"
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
	if mic := domain.FormatMicDeviceName(tel.MicDevice); mic != "" {
		parts = append(parts, "Mic "+mic)
	}
	return strings.Join(parts, " · ")
}

func capsuleShowsTelemetryBar(cs domain.CapsuleState) bool {
	if buildinfo.IsRelease() || capsuleNeedsManualCopy(cs) || cs.Telemetry == nil || cs.Telemetry.IsEmpty() {
		return false
	}
	switch cs.Phase {
	case domain.CapsuleListening, domain.CapsuleTranscribing, domain.CapsulePolishing, domain.CapsuleInjecting, domain.CapsuleSuccess:
		return true
	default:
		return false
	}
}

func renderCapsuleTelemetryBar(tr *i18n.Translator, snapSig *ui.Signal[domain.AppSnapshot], lang func() domain.Language, expanded *ui.Signal[bool]) {
	if buildinfo.IsRelease() {
		return
	}
	visible := func() bool {
		if buildinfo.IsRelease() {
			return false
		}
		s := snapSig.Get()
		return s.Settings.CaptionTelemetryEnabled() && capsuleShowsTelemetryBar(s.Capsule)
	}
	ui.Show(visible, func() {
		// Subtle top hairline divider.
		ui.Box().Style(
			style.Height(1),
			style.Margin(0, 14),
			style.Background(colorDivider),
		)

		ui.ButtonBase().
			Label(func() string {
				return tr.T(lang(), "caption.telemetry.toggleDetails")
			}).
			OnClick(func() {
				expanded.Set(!expanded.Get())
			}).
			Style(
				style.Direction(style.Horizontal),
				style.Align(style.Center),
				style.Justify(style.Start),
				style.Height(20),
				style.Padding(0, 14),
				style.Gap(4),
				style.Cursor(style.CursorPointer),
				style.Hover(style.Background(colorTelemetryHover)),
				style.NoShrink(true),
			).
			Children(func() {
				ui.DynamicOn(func() string {
					cs := snapSig.Get().Capsule
					segs := formatTelemetrySegments(cs.Phase, cs.Telemetry)
					var b strings.Builder
					for i, seg := range segs {
						if i > 0 {
							b.WriteByte('|')
						}
						if seg.warn {
							b.WriteByte('!')
						}
						b.WriteString(seg.text)
					}
					return b.String()
				}, func(_ string) {
					cs := snapSig.Get().Capsule
					segs := formatTelemetrySegments(cs.Phase, cs.Telemetry)
					for i, seg := range segs {
						if i > 0 {
							ui.Text("·").Style(
								style.FontSize(10.5),
								style.TextColor(colorTelemetrySep),
								style.NoWrap(true),
								style.MaxLines(1),
								style.NoShrink(true),
							)
						}
						fg := colorTelemetryMuted
						if seg.warn {
							fg = colorTelemetryWarn
						}
						ui.Text(seg.text).Style(
							style.FontSize(10.5),
							style.FontWeight(style.Medium),
							style.FontFeatures("tnum"),
							style.TextColor(fg),
							style.NoWrap(true),
							style.MaxLines(1),
							style.NoShrink(true),
						)
					}
				})
			})

		ui.Show(expanded.Get, func() {
			ui.Row().
				Label(func() string { return tr.T(lang(), "caption.telemetry.details") }).
				Style(
					style.Direction(style.Horizontal),
					style.Align(style.Center),
					style.Height(capsuleTelemetryDetailH),
					style.Padding(0, 14, 2, 14),
					style.NoShrink(true),
				).
				Children(func() {
					ui.Text(func() string {
						return formatTelemetryDetailLine(snapSig.Get().Capsule.Telemetry)
					}).Style(
						style.FontSize(10),
						style.FontFeatures("tnum"),
						style.TextColor(colorTelemetryMuted),
						style.SingleLine(true),
						style.MaxLines(1),
						style.Ellipsis("…"),
					)
				})
		})
	})
}

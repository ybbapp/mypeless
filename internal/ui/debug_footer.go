package ui

import (
	"strings"

	"github.com/egoist/mygo/style"
	mygoui "github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/buildinfo"
	"github.com/ybbapp/mypeless/internal/domain"
)

const debugFooterHeight = 18

func desktopDebugFooterMicDevice(cs domain.CapsuleState) string {
	if mic := domain.FormatMicDeviceName(cs.MicDeviceName); mic != "" {
		return mic
	}
	if cs.Telemetry != nil {
		return domain.FormatMicDeviceName(cs.Telemetry.MicDevice)
	}
	return ""
}

func desktopDebugFooterText(snap domain.AppSnapshot, version string) string {
	var model string
	var memMB int
	var latMS int64
	if tel := snap.Capsule.Telemetry; tel != nil && !tel.IsEmpty() {
		model = domain.FormatDisplaySTTModel(tel.STTModel)
		if model == "" {
			model = domain.FormatDisplaySTTModel(tel.STTEngine)
		}
		memMB = tel.STTMemMB
		latMS = tel.STTLatencyMS
		if latMS <= 0 {
			latMS = tel.STTFirstMS
		}
	}
	base := buildinfo.FormatDebugFooter(model, memMB, latMS, version)
	mic := desktopDebugFooterMicDevice(snap.Capsule)
	if mic == "" {
		return base
	}
	if base == "" {
		return mic
	}
	// Place mic device right before version/buildTime when present.
	ver := strings.TrimLeft(strings.TrimSpace(version), "vV")
	if ver == "" {
		ver = strings.TrimLeft(strings.TrimSpace(buildinfo.Version), "vV")
	}
	bt := strings.TrimSpace(buildinfo.BuildTime)
	parts := strings.Split(base, " · ")
	insertAt := len(parts)
	for i, p := range parts {
		if (ver != "" && p == ver) || (bt != "" && p == bt) {
			insertAt = i
			break
		}
	}
	out := make([]string, 0, len(parts)+1)
	out = append(out, parts[:insertAt]...)
	out = append(out, mic)
	out = append(out, parts[insertAt:]...)
	return strings.Join(out, " · ")
}

func renderDebugFooter(s *appState) {
	text := func() string {
		return desktopDebugFooterText(s.snap.Get(), s.appVersion())
	}
	mygoui.Show(func() bool {
		return debugDiagnosticsEnabled(s.snap.Get().Settings) && text() != ""
	}, func() {
		mygoui.Row().
			Label("debug-footer").
			Style(
				style.Direction(style.Horizontal),
				style.Align(style.Center),
				style.Justify(style.Start),
				style.Height(debugFooterHeight),
				style.Width(style.Fill),
				style.Padding(0, 14),
				style.BorderWidth(1, 0, 0, 0),
				style.BorderColor(style.Palette.Border),
				style.Background(style.Palette.Surface),
				style.NoShrink(true),
			).
			Children(func() {
				mygoui.Text(text).Style(
					style.FontSize(10),
					style.FontFeatures("tnum"),
					style.TextColor(style.Palette.TextMuted.Alpha(0.65)),
					style.SingleLine(true),
					style.MaxLines(1),
					style.Ellipsis("…"),
				)
			})
	})
}

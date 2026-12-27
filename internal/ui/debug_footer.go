package ui

import (
	"strings"

	"github.com/egoist/mygo/style"
	mygoui "github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/buildinfo"
	"github.com/ybbapp/mypeless/internal/domain"
)

const debugFooterHeight = 18

func desktopDebugFooterText(snap domain.AppSnapshot, version string) string {
	var model string
	var memMB int
	var latMS int64
	if tel := snap.Capsule.Telemetry; tel != nil && !tel.IsEmpty() {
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
	return buildinfo.FormatDebugFooter(model, memMB, latMS, version)
}

func renderDebugFooter(s *appState) {
	if buildinfo.IsRelease() {
		return
	}
	text := func() string {
		return desktopDebugFooterText(s.snap.Get(), s.appVersion())
	}
	mygoui.Show(func() bool { return text() != "" }, func() {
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

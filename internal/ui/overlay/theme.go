// Package overlay implements Mypeless's native floating Capsule overlay.
package overlay

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
)

// Adaptive overlay colors and layered glass shadows defined once as package
// variables so styles track ThemeLight / ThemeDark / ThemeSystem automatically.
var (
	// Frosted glass pill surfaces (porcelain light / obsidian dark).
	colorPillBg         = style.LightDark(style.RGBA(255, 255, 255, 0.96), style.RGBA(20, 22, 29, 0.94))
	colorPillBorder     = style.LightDark(style.RGBA(15, 23, 42, 0.10), style.RGBA(255, 255, 255, 0.14))
	colorPillListenBdr  = style.LightDark(style.RGBA(239, 68, 68, 0.26), style.RGBA(244, 63, 94, 0.36))
	colorPillTransBdr   = style.LightDark(style.RGBA(99, 102, 241, 0.28), style.RGBA(129, 140, 248, 0.40))
	colorPillPolishBdr  = style.LightDark(style.RGBA(79, 70, 229, 0.28), style.RGBA(129, 140, 248, 0.38))
	colorPillErrorBg    = style.LightDark(style.RGBA(254, 244, 244, 0.97), style.RGBA(40, 17, 21, 0.95))
	colorPillErrorBdr   = style.LightDark(style.RGBA(239, 68, 68, 0.28), style.RGBA(248, 113, 113, 0.35))
	colorPillErrText    = style.LightDark(style.Hex("#B91C1C"), style.Hex("#FCA5A5"))
	colorPillErrIconBg  = style.LightDark(style.RGBA(239, 68, 68, 0.12), style.RGBA(248, 113, 113, 0.18))
	colorPillSuccBg     = style.LightDark(style.RGBA(242, 253, 246, 0.97), style.RGBA(14, 36, 24, 0.95))
	colorPillSuccBdr    = style.LightDark(style.RGBA(34, 197, 94, 0.28), style.RGBA(74, 222, 128, 0.34))
	colorPillSuccText   = style.LightDark(style.Hex("#15803D"), style.Hex("#86EFAC"))
	colorPillSuccIconBg = style.LightDark(style.RGBA(34, 197, 94, 0.14), style.RGBA(74, 222, 128, 0.18))
	colorPillFastBg     = style.LightDark(style.RGBA(239, 252, 251, 0.97), style.RGBA(12, 34, 38, 0.95))
	colorPillFastBdr    = style.LightDark(style.RGBA(20, 184, 166, 0.30), style.RGBA(45, 212, 191, 0.36))
	colorPillFastText   = style.LightDark(style.Hex("#0F766E"), style.Hex("#5EEAD4"))
	colorPillFastIconBg = style.LightDark(style.RGBA(20, 184, 166, 0.14), style.RGBA(45, 212, 191, 0.20))
	colorPillFastIconFg = style.LightDark(style.Hex("#0D9488"), style.Hex("#2DD4BF"))
	colorPillCancelBg   = style.LightDark(style.RGBA(248, 249, 251, 0.96), style.RGBA(26, 29, 37, 0.94))
	colorPillCancelBdr  = style.LightDark(style.RGBA(15, 23, 42, 0.10), style.RGBA(255, 255, 255, 0.12))

	// Recovery bar (calm neutral frosted glass, soft status accent).
	colorPillManualBg      = style.LightDark(style.RGBA(255, 255, 255, 0.97), style.RGBA(22, 24, 32, 0.95))
	colorPillManualBdr     = style.LightDark(style.RGBA(15, 23, 42, 0.12), style.RGBA(255, 255, 255, 0.14))
	colorRecoveryCheckBg   = style.LightDark(style.RGBA(16, 185, 129, 0.12), style.RGBA(52, 211, 153, 0.16))
	colorRecoveryCheckFg   = style.LightDark(style.Hex("#059669"), style.Hex("#6EE7B7"))
	colorManualIconFg      = style.LightDark(style.Hex("#D97706"), style.Hex("#FBBF24"))
	colorManualPreviewBg   = style.LightDark(style.RGBA(15, 23, 42, 0.032), style.RGBA(255, 255, 255, 0.05))
	colorManualPreviewBdr  = style.LightDark(style.RGBA(15, 23, 42, 0.065), style.RGBA(255, 255, 255, 0.085))
	colorPrimaryBtnBg      = style.LightDark(style.Hex("#2563EB"), style.Hex("#3B82F6"))
	colorPrimaryBtnHover   = style.LightDark(style.Hex("#1D4ED8"), style.Hex("#60A5FA"))
	colorPrimaryBtnPressed = style.LightDark(style.Hex("#1E40AF"), style.Hex("#2563EB"))
	colorPrimaryBtnText    = style.Hex("#FFFFFF")

	// Return-to-target-app pill shown when another window steals focus mid-dictation.
	colorReturnBtnBg      = style.LightDark(style.RGBA(37, 99, 235, 0.10), style.RGBA(96, 165, 250, 0.16))
	colorReturnBtnHover   = style.LightDark(style.RGBA(37, 99, 235, 0.16), style.RGBA(96, 165, 250, 0.24))
	colorReturnBtnPressed = style.LightDark(style.RGBA(37, 99, 235, 0.22), style.RGBA(96, 165, 250, 0.30))
	colorReturnBtnBorder  = style.LightDark(style.RGBA(37, 99, 235, 0.24), style.RGBA(96, 165, 250, 0.30))
	colorReturnBtnFg      = style.LightDark(style.Hex("#1D4ED8"), style.Hex("#93C5FD"))

	// Internal hairlines, keycaps, and subtle translucent pills.
	colorDivider      = style.LightDark(style.RGBA(15, 23, 42, 0.08), style.RGBA(255, 255, 255, 0.09))
	colorIdleMicBg    = style.LightDark(style.RGBA(37, 99, 235, 0.10), style.RGBA(96, 165, 250, 0.16))
	colorIdleMicFg    = style.LightDark(style.Hex("#2563EB"), style.Hex("#93C5FD"))
	colorChipBg       = style.LightDark(style.RGBA(15, 23, 42, 0.045), style.RGBA(255, 255, 255, 0.08))
	colorChipHover    = style.LightDark(style.RGBA(15, 23, 42, 0.09), style.RGBA(255, 255, 255, 0.15))
	colorChipPressed  = style.LightDark(style.RGBA(15, 23, 42, 0.13), style.RGBA(255, 255, 255, 0.21))
	colorChipBorder   = style.LightDark(style.RGBA(15, 23, 42, 0.10), style.RGBA(255, 255, 255, 0.13))
	colorKeycapBg     = style.LightDark(style.Hex("#F8FAFC"), style.RGBA(255, 255, 255, 0.12))
	colorKeycapBorder = style.LightDark(style.RGBA(15, 23, 42, 0.14), style.RGBA(255, 255, 255, 0.20))

	// Enterprise transparency route badge colors.
	colorRouteLocalBg  = style.LightDark(style.RGBA(16, 185, 129, 0.10), style.RGBA(52, 211, 153, 0.14))
	colorRouteLocalBdr = style.LightDark(style.RGBA(16, 185, 129, 0.22), style.RGBA(52, 211, 153, 0.26))
	colorRouteLocalFg  = style.LightDark(style.Hex("#047857"), style.Hex("#6EE7B7"))
	colorRouteCloudBg  = style.LightDark(style.RGBA(59, 130, 246, 0.09), style.RGBA(96, 165, 250, 0.14))
	colorRouteCloudBdr = style.LightDark(style.RGBA(59, 130, 246, 0.20), style.RGBA(96, 165, 250, 0.26))
	colorRouteCloudFg  = style.LightDark(style.Hex("#1D4ED8"), style.Hex("#93C5FD"))

	// Polishing skip chip, live transcript badges, AI streaming & model badges.
	colorSkipBg            = style.LightDark(style.RGBA(79, 70, 229, 0.09), style.RGBA(129, 140, 248, 0.16))
	colorSkipHover         = style.LightDark(style.RGBA(79, 70, 229, 0.15), style.RGBA(129, 140, 248, 0.24))
	colorSkipPressed       = style.LightDark(style.RGBA(79, 70, 229, 0.21), style.RGBA(129, 140, 248, 0.30))
	colorSkipBorder        = style.LightDark(style.RGBA(79, 70, 229, 0.22), style.RGBA(129, 140, 248, 0.32))
	colorSkipText          = style.LightDark(style.Hex("#4338CA"), style.Hex("#C7D2FE"))
	colorLiveTagBg         = style.LightDark(style.RGBA(239, 68, 68, 0.10), style.RGBA(244, 63, 94, 0.18))
	colorLiveTagText       = style.LightDark(style.Hex("#DC2626"), style.Hex("#FDA4AF"))
	colorDraftTagBg        = style.LightDark(style.RGBA(15, 23, 42, 0.055), style.RGBA(255, 255, 255, 0.085))
	colorDraftTagBdr       = style.LightDark(style.RGBA(15, 23, 42, 0.10), style.RGBA(255, 255, 255, 0.14))
	colorDraftTagText      = style.LightDark(style.Hex("#475569"), style.Hex("#CBD5E1"))
	colorAIStreamTagBg     = style.LightDark(style.RGBA(79, 70, 229, 0.12), style.RGBA(129, 140, 248, 0.22))
	colorAIStreamTagBdr    = style.LightDark(style.RGBA(79, 70, 229, 0.26), style.RGBA(129, 140, 248, 0.36))
	colorAIStreamTagFg     = style.LightDark(style.Hex("#4338CA"), style.Hex("#C7D2FE"))
	colorTranslateTagBg    = style.LightDark(style.RGBA(14, 165, 233, 0.12), style.RGBA(56, 189, 248, 0.20))
	colorTranslateTagBdr   = style.LightDark(style.RGBA(14, 165, 233, 0.26), style.RGBA(56, 189, 248, 0.34))
	colorTranslateTagFg    = style.LightDark(style.Hex("#0369A1"), style.Hex("#7DD3FC"))
	colorModelAIBg         = style.LightDark(style.RGBA(79, 70, 229, 0.075), style.RGBA(129, 140, 248, 0.14))
	colorModelAIBdr        = style.LightDark(style.RGBA(79, 70, 229, 0.18), style.RGBA(129, 140, 248, 0.25))
	colorModelAIFg         = style.LightDark(style.Hex("#4338CA"), style.Hex("#C7D2FE"))
	colorTextSoft          = style.LightDark(style.Hex("#334155"), style.Hex("#CBD5E1"))
	colorTranscriptOld     = style.LightDark(style.RGBA(15, 23, 42, 0.44), style.RGBA(248, 250, 252, 0.46))
	colorTranscriptSoftOld = style.LightDark(style.RGBA(51, 65, 85, 0.48), style.RGBA(203, 213, 225, 0.44))

	// Typewriter paper sheet tokens: warm porcelain archival paper in light mode
	// and lifted deep-slate paper with delicate top rim in dark mode.
	colorPaperBg           = style.LightDark(style.RGBA(248, 246, 240, 0.96), style.RGBA(29, 33, 45, 0.94))
	colorPaperEditBg       = style.LightDark(style.RGBA(255, 255, 255, 0.98), style.RGBA(24, 28, 39, 0.98))
	colorPaperBorder       = style.LightDark(style.RGBA(15, 23, 42, 0.085), style.RGBA(255, 255, 255, 0.095))
	colorPaperEditBorder   = style.LightDark(style.RGBA(37, 99, 235, 0.34), style.RGBA(96, 165, 250, 0.44))
	colorPaperTopHighlight = style.LightDark(style.RGBA(255, 255, 255, 0.90), style.RGBA(255, 255, 255, 0.08))
	colorPaperText         = style.LightDark(style.Hex("#334155"), style.Hex("#CBD5E1"))
	colorPaperMetaFg       = style.LightDark(style.RGBA(71, 85, 105, 0.78), style.RGBA(148, 163, 184, 0.80))
	colorPaperEditDot      = style.LightDark(style.Hex("#2563EB"), style.Hex("#60A5FA"))
	colorPaperEditFg       = style.LightDark(style.Hex("#1D4ED8"), style.Hex("#93C5FD"))
	colorPaperDoneBg       = style.LightDark(style.RGBA(37, 99, 235, 0.10), style.RGBA(96, 165, 250, 0.16))
	colorPaperDoneHover    = style.LightDark(style.RGBA(37, 99, 235, 0.16), style.RGBA(96, 165, 250, 0.24))
	colorPaperDonePressed  = style.LightDark(style.RGBA(37, 99, 235, 0.22), style.RGBA(96, 165, 250, 0.30))
	colorPaperDoneBorder   = style.LightDark(style.RGBA(37, 99, 235, 0.24), style.RGBA(96, 165, 250, 0.32))
	colorPaperDoneFg       = style.LightDark(style.Hex("#1D4ED8"), style.Hex("#93C5FD"))
	colorPaperJumpBg       = style.LightDark(style.RGBA(15, 23, 42, 0.055), style.RGBA(255, 255, 255, 0.085))
	colorPaperJumpHover    = style.LightDark(style.RGBA(15, 23, 42, 0.10), style.RGBA(255, 255, 255, 0.15))
	colorPaperJumpPressed  = style.LightDark(style.RGBA(15, 23, 42, 0.14), style.RGBA(255, 255, 255, 0.20))
	colorPaperJumpBorder   = style.LightDark(style.RGBA(15, 23, 42, 0.10), style.RGBA(255, 255, 255, 0.14))
	colorPaperJumpFg       = style.LightDark(style.Hex("#475569"), style.Hex("#CBD5E1"))
	colorPaperHairline     = style.LightDark(style.RGBA(15, 23, 42, 0.06), style.RGBA(255, 255, 255, 0.07))

	paperTopHighlightShadow = []style.BoxShadow{
		{X: 0, Y: 1, Blur: 0, Spread: 0, Color: colorPaperTopHighlight, Inset: true},
	}

	// Live subtitle canvas tokens (Ceramic Light / Obsidian Dark, contrast >= 4.5:1).
	colorCanvasRaw                 = style.LightDark(style.RGBA(51, 65, 85, 0.68), style.RGBA(203, 213, 225, 0.66))
	colorCanvasTextLight           = style.Hex("#0F172A")
	colorCanvasTextDark            = style.Hex("#F8FAFC")
	colorCanvasCorrBgLight         = style.RGBA(245, 158, 11, 0.16)
	colorCanvasCorrBgDark          = style.RGBA(251, 191, 36, 0.20)
	colorCanvasCorrFgLight         = style.Hex("#92400E")
	colorCanvasCorrFgDark          = style.Hex("#FDE68A")
	colorCanvasCorrUnderline       = style.LightDark(style.RGBA(217, 119, 6, 0.55), style.RGBA(251, 191, 36, 0.60))
	colorCanvasTermFg              = style.LightDark(style.Hex("#3730A3"), style.Hex("#C7D2FE"))
	colorCanvasTermLineVocab       = style.LightDark(style.RGBA(79, 70, 229, 0.28), style.RGBA(129, 140, 248, 0.34))
	colorCanvasTermLineInferred    = style.LightDark(style.RGBA(79, 70, 229, 0.20), style.RGBA(129, 140, 248, 0.22))
	colorCanvasShimmerAccent       = style.LightDark(style.Hex("#4F46E5"), style.Hex("#818CF8"))
	colorCanvasCueBg               = style.LightDark(style.RGBA(245, 158, 11, 0.11), style.RGBA(251, 191, 36, 0.15))
	colorCanvasCueBdr              = style.LightDark(style.RGBA(217, 119, 6, 0.24), style.RGBA(251, 191, 36, 0.30))
	colorCanvasCueFg               = style.LightDark(style.Hex("#92400E"), style.Hex("#FDE68A"))
	colorCanvasTagBg               = style.LightDark(style.RGBA(79, 70, 229, 0.09), style.RGBA(129, 140, 248, 0.16))
	colorCanvasTagBdr              = style.LightDark(style.RGBA(79, 70, 229, 0.22), style.RGBA(129, 140, 248, 0.32))
	colorCanvasTagFg               = style.LightDark(style.Hex("#3730A3"), style.Hex("#C7D2FE"))

	// Recording mode accents and waveform gradients.
	colorModePTT          = style.LightDark(style.Hex("#EF4444"), style.Hex("#FB7185"))
	colorModePTTStart     = style.LightDark(style.Hex("#F43F5E"), style.Hex("#FB7185"))
	colorModePTTEnd       = style.LightDark(style.Hex("#F97316"), style.Hex("#FBBF24"))
	colorModeTranslate    = style.LightDark(style.Hex("#6366F1"), style.Hex("#818CF8"))
	colorModeTransStart   = style.LightDark(style.Hex("#6366F1"), style.Hex("#818CF8"))
	colorModeTransEnd     = style.LightDark(style.Hex("#06B6D4"), style.Hex("#38BDF8"))
	colorPolishAccent     = style.LightDark(style.Hex("#4F46E5"), style.Hex("#A5B4FC"))
	colorPolishGlow       = style.LightDark(style.Hex("#818CF8"), style.Hex("#6366F1"))
	colorCancelBg         = style.LightDark(style.RGBA(15, 23, 42, 0.05), style.RGBA(255, 255, 255, 0.08))
	colorCancelHover      = style.LightDark(style.RGBA(239, 68, 68, 0.12), style.RGBA(248, 113, 113, 0.20))
	colorCancelPressed    = style.LightDark(style.RGBA(239, 68, 68, 0.18), style.RGBA(248, 113, 113, 0.28))
	colorCancelIcon       = style.LightDark(style.Hex("#64748B"), style.Hex("#94A3B8"))
	colorSpecularTopInset = style.LightDark(style.RGBA(255, 255, 255, 0.92), style.RGBA(255, 255, 255, 0.11))

	// Layered elevation + inner specular rim for macOS Dynamic Island craft.
	capsuleElevationShadows = []style.BoxShadow{
		{X: 0, Y: 1, Blur: 0, Spread: 0, Color: colorSpecularTopInset, Inset: true},
		{X: 0, Y: 1.5, Blur: 3.5, Spread: 0, Color: style.LightDark(style.RGBA(15, 23, 42, 0.08), style.RGBA(0, 0, 0, 0.24))},
		{X: 0, Y: 4, Blur: 11, Spread: -2, Color: style.LightDark(style.RGBA(15, 23, 42, 0.14), style.RGBA(0, 0, 0, 0.34))},
	}

	keycapShadow = style.BoxShadow{
		X: 0, Y: 1, Blur: 0, Spread: 0,
		Color: style.LightDark(style.RGBA(15, 23, 42, 0.09), style.RGBA(0, 0, 0, 0.45)),
	}
)

func overlayLightTheme() *ui.Theme {
	t := ui.LightTheme()
	// Keep the window root completely transparent so only the floating pill and its shadow render.
	t.Background = style.Transparent
	t.Surface = style.Hex("#F4F6FA")
	t.SurfaceHover = style.Hex("#E8ECF4")
	t.SurfacePressed = style.Hex("#DCE2EE")
	t.Border = style.Hex("#DFE4EE")
	t.Text = style.Hex("#0F172A")
	t.TextMuted = style.Hex("#64748B")
	t.Accent = style.Hex("#2563EB")
	t.AccentHover = style.Hex("#1D4ED8")
	t.AccentPressed = style.Hex("#1E40AF")
	t.AccentText = style.Hex("#FFFFFF")
	t.Danger = style.Hex("#DC2626")
	t.Warning = style.Hex("#D97706")
	t.Success = style.Hex("#16A34A")
	t.Radius = 12
	return t
}

func overlayDarkTheme() *ui.Theme {
	t := ui.DarkTheme()
	// Keep the window root completely transparent so only the floating pill and its shadow render.
	t.Background = style.Transparent
	t.Surface = style.Hex("#1A1D26")
	t.SurfaceHover = style.Hex("#242836")
	t.SurfacePressed = style.Hex("#2E3445")
	t.Border = style.Hex("#2C3140")
	t.Text = style.Hex("#F8FAFC")
	t.TextMuted = style.Hex("#94A3B8")
	t.Accent = style.Hex("#60A5FA")
	t.AccentHover = style.Hex("#93C5FD")
	t.AccentPressed = style.Hex("#3B82F6")
	t.AccentText = style.Hex("#FFFFFF")
	t.Danger = style.Hex("#F87171")
	t.Warning = style.Hex("#FBBF24")
	t.Success = style.Hex("#4ADE80")
	t.Radius = 12
	return t
}

func configureOverlayThemes(c *ui.Context) {
	c.SetThemes(overlayLightTheme(), overlayDarkTheme())
}

func applyOverlayTheme(c *ui.Context, theme domain.Theme) {
	switch theme {
	case domain.ThemeDark:
		c.SetTheme(overlayDarkTheme())
	case domain.ThemeLight:
		c.SetTheme(overlayLightTheme())
	default:
		c.SetTheme(nil)
	}
}

func modeAccentColor(mode domain.HotkeyMode) style.Color {
	switch mode {
	case domain.HotkeyTranslate:
		return colorModeTranslate
	default:
		return colorModePTT
	}
}

func modeGradientColors(mode domain.HotkeyMode) (start, end style.Color) {
	switch mode {
	case domain.HotkeyTranslate:
		return colorModeTransStart, colorModeTransEnd
	default:
		return colorModePTTStart, colorModePTTEnd
	}
}

func translatorOrDefault(tr *i18n.Translator) *i18n.Translator {
	if tr != nil {
		return tr
	}
	return &i18n.Translator{}
}

func translateMessage(tr *i18n.Translator, lang domain.Language, msg domain.Message, fallbackKey string) string {
	tr = translatorOrDefault(tr)
	if msg.Key != "" {
		return tr.T(lang, msg.Key, msg.Args...)
	}
	if fallbackKey != "" {
		return tr.T(lang, fallbackKey)
	}
	return ""
}

func formatDurationMMSS(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	totalSeconds := int(d.Seconds())
	minutes := totalSeconds / 60
	seconds := totalSeconds % 60
	return fmt.Sprintf("%02d:%02d", minutes, seconds)
}

func formatPrimaryHotkey(hotkeys domain.HotkeyConfig) string {
	if len(hotkeys.Bindings) == 0 {
		return "Fn"
	}
	binding := hotkeys.Bindings[0]
	for _, b := range hotkeys.Bindings {
		if b.Mode == domain.HotkeyPTT {
			binding = b
			break
		}
	}
	var parts []string
	for _, m := range binding.Modifiers {
		switch m {
		case domain.ModifierCommand:
			parts = append(parts, "⌘")
		case domain.ModifierControl:
			parts = append(parts, "⌃")
		case domain.ModifierOption:
			parts = append(parts, "⌥")
		case domain.ModifierShift:
			parts = append(parts, "⇧")
		case domain.ModifierFn:
			parts = append(parts, "Fn")
		default:
			parts = append(parts, string(m))
		}
	}
	if binding.Key != "" {
		switch binding.Key {
		case "AltLeft":
			parts = append(parts, "L⌥")
		case "AltRight":
			parts = append(parts, "R⌥")
		case "MetaLeft":
			parts = append(parts, "L⌘")
		case "MetaRight":
			parts = append(parts, "R⌘")
		case "ControlLeft":
			parts = append(parts, "L⌃")
		case "ControlRight":
			parts = append(parts, "R⌃")
		case "ShiftLeft":
			parts = append(parts, "L⇧")
		case "ShiftRight":
			parts = append(parts, "R⇧")
		default:
			key := strings.TrimPrefix(binding.Key, "Key")
			key = strings.TrimPrefix(key, "Digit")
			parts = append(parts, key)
		}
	}
	if len(parts) == 0 {
		return "Fn"
	}
	label := strings.Join(parts, "")
	if binding.DoubleTap {
		return "2× " + label
	}
	return label
}

func formatCapsuleLangBadge(tr *i18n.Translator, uiLang domain.Language, raw string) string {
	code := strings.ToLower(strings.TrimSpace(strings.ReplaceAll(raw, "_", "-")))
	switch code {
	case "", "auto":
		return tr.T(uiLang, "capsule.langAuto")
	case "zh", "zh-cn", "zh-hans":
		return "中文"
	case "zh-tw", "zh-hant":
		return "繁體"
	case "zh-hk", "yue":
		return "粤语"
	case "en", "en-us", "en-gb":
		return "EN"
	case "ja", "ja-jp":
		return "日本語"
	case "ko", "ko-kr":
		return "한국어"
	case "fr", "fr-fr":
		return "FR"
	case "de", "de-de":
		return "DE"
	case "es", "es-es":
		return "ES"
	default:
		base, _, _ := strings.Cut(code, "-")
		if base != "" {
			return strings.ToUpper(base)
		}
		return strings.ToUpper(code)
	}
}

// formatRouteBadge builds the concise enterprise transparency pill text
// (e.g. "本机 · 本地识别" / "局域网 · 本地识别" / "Local · Cloud") and reports
// whether the entire route stays off public cloud.
func formatRouteBadge(tr *i18n.Translator, uiLang domain.Language, snap domain.AppSnapshot) (label string, localOnly bool) {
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

	micLabel := tr.T(uiLang, "capsule.route.localMic")
	switch audioSrc {
	case "lan":
		micLabel = tr.T(uiLang, "capsule.route.lanMic")
	case "watch":
		micLabel = tr.T(uiLang, "capsule.route.watchMic")
	}

	sttLabel := tr.T(uiLang, "capsule.route.localSTT")
	localOnly = true
	if sttRoute == "cloud" {
		sttLabel = tr.T(uiLang, "capsule.route.cloudSTT")
		localOnly = false
	}

	return micLabel + " · " + sttLabel, localOnly
}

const (
	capsuleTranscriptMaxLines = 3
	capsuleTranscriptMaxCols  = 60
	capsuleTranscriptLineH    = 20
	capsuleTranscriptLineGap  = 2
)

// transcriptWindow holds the deterministic visible lines for the rolling
// subtitle viewport and reports whether older lines have scrolled off the top.
type transcriptWindow struct {
	Lines    []string
	Scrolled bool
}

func visualRuneWidth(r rune) int {
	switch {
	case r <= 0x7F:
		return 1
	case r >= 0x0080 && r <= 0x024F:
		return 1
	case r == '‘' || r == '’' || r == '“' || r == '”' || r == '·' || r == '–':
		return 1
	default:
		return 2
	}
}

// wrapTranscriptLines wraps raw transcript or streaming AI text from the
// beginning using visual column widths (wide/CJK = 2, ASCII/Latin = 1),
// preserves explicit newlines, and avoids breaking ASCII words mid-word.
func wrapTranscriptLines(raw string, maxCols int) []string {
	normalized := strings.ReplaceAll(raw, "\r\n", "\n")
	normalized = strings.ReplaceAll(normalized, "\r", "\n")

	var allLines []string
	for _, para := range strings.Split(normalized, "\n") {
		trimmed := strings.Trim(para, " \t")
		if trimmed == "" {
			continue
		}
		allLines = append(allLines, wrapTranscriptParagraph(trimmed, maxCols)...)
	}
	return allLines
}

// wrapTranscriptWindow wraps raw transcript or streaming AI text and returns
// at most the latest maxLines lines along with whether earlier lines scrolled.
func wrapTranscriptWindow(raw string, maxCols, maxLines int) transcriptWindow {
	allLines := wrapTranscriptLines(raw, maxCols)
	if len(allLines) == 0 {
		return transcriptWindow{}
	}
	if maxLines > 0 && len(allLines) > maxLines {
		return transcriptWindow{
			Lines:    allLines[len(allLines)-maxLines:],
			Scrolled: true,
		}
	}
	return transcriptWindow{
		Lines:    allLines,
		Scrolled: false,
	}
}

func wrapTranscriptParagraph(para string, maxCols int) []string {
	runes := []rune(para)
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

		// Collect a contiguous narrow non-space word/token so English words
		// stay intact unless the token itself exceeds maxCols.
		start := i
		for i < len(runes) && runes[i] != ' ' && runes[i] != '\t' && visualRuneWidth(runes[i]) == 1 {
			i++
		}
		token := runes[start:i]
		tokenW := len(token)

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

		// Oversized narrow token (e.g. long URL/identifier): start fresh if
		// needed and split deterministically at maxCols boundaries.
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

	if len(cur) > 0 {
		lines = append(lines, string(cur))
	}
	return lines
}

func visualTextCols(s string) int {
	cols := 0
	for _, r := range s {
		cols += visualRuneWidth(r)
	}
	return cols
}

func formatAIProviderName(raw string) string {
	return domain.FormatProviderDisplayName(raw)
}

func formatAIModelBadge(provider, model string) string {
	return domain.FormatModelWithProvider(provider, model, "", true)
}

// formatAIModelBadgeFit formats "Model Name · Provider Name" when it fits within
// maxWidth (in px at 10.5pt medium), automatically hiding "· Provider Name" first
// when horizontal space is tight so the full formal model name stays readable.
func formatAIModelBadgeFit(provider, model string, maxWidth float32) string {
	full := domain.FormatModelWithProvider(provider, model, "", true)
	compact := domain.FormatModelWithProvider(provider, model, "", false)
	if maxWidth <= 0 || full == compact {
		return full
	}
	if float32(visualTextCols(full))*6.0 > maxWidth {
		return compact
	}
	return full
}

// resolveCapsuleModelBadge returns the concise model badge label to show in
// the capsule subtitle metadata row. When AI polish or translate mode is active
// and AIModel is available, the AI model takes priority; otherwise STTModel is
// shown when present.
func resolveCapsuleModelBadge(snap domain.AppSnapshot) (label string, isAI bool) {
	return resolveCapsuleModelBadgeFit(snap, 0)
}

// resolveCapsuleModelBadgeFit is the width-aware variant of resolveCapsuleModelBadge
// that hides the trailing provider suffix before truncating the formal model name.
func resolveCapsuleModelBadgeFit(snap domain.AppSnapshot, maxWidth float32) (label string, isAI bool) {
	cs := snap.Capsule
	aiActive := snap.Settings.AutoPolish || cs.Mode == domain.HotkeyTranslate || cs.Phase == domain.CapsulePolishing
	if aiActive {
		if m := strings.TrimSpace(cs.AIModel); m != "" {
			return formatAIModelBadgeFit(cs.AIProvider, m, maxWidth), true
		}
	}
	if stt := strings.TrimSpace(cs.STTModel); stt != "" {
		return stt, false
	}
	return "", false
}

// subscribeSnapshots connects a view lifecycle to Controller.Subscribe and
// keeps the returned signal synchronized on the UI thread.
func subscribeSnapshots(c *ui.Context, ctrl domain.Controller) (*ui.Signal[domain.AppSnapshot], *ui.Signal[[]float32]) {
	initial := ctrl.Snapshot()
	levels := ui.NewSignalFunc(initial.Capsule.Levels, slices.Equal[[]float32])
	snapSig := ui.NewSignalFunc(initial, func(a, b domain.AppSnapshot) bool {
		a.Revision, b.Revision = 0, 0
		a.Capsule.Levels, b.Capsule.Levels = nil, nil
		a.Capsule.Duration = a.Capsule.Duration.Truncate(time.Second)
		b.Capsule.Duration = b.Capsule.Duration.Truncate(time.Second)
		return reflect.DeepEqual(a, b)
	})
	subCtx, cancel := context.WithCancel(context.Background())
	ui.OnCleanup(cancel)

	go func() {
		ch := ctrl.Subscribe(subCtx)
		for {
			select {
			case <-subCtx.Done():
				return
			case snap, ok := <-ch:
				if !ok {
					return
				}
				c.Post(func() {
					levels.Set(snap.Capsule.Levels)
					snapSig.Set(snap)
				})
			}
		}
	}()

	return snapSig, levels
}

// primaryScreenWorkArea returns the primary display's work area if MyGo is ready,
// otherwise ok=false.
func primaryScreenWorkArea() (mygo.Rectangle, bool) {
	if !mygo.App.IsReady() {
		return mygo.Rectangle{}, false
	}
	d := mygo.Screen.PrimaryDisplay()
	if d.WorkArea.Width > 0 && d.WorkArea.Height > 0 {
		return d.WorkArea, true
	}
	if d.Bounds.Width > 0 && d.Bounds.Height > 0 {
		return d.Bounds, true
	}
	return mygo.Rectangle{}, false
}

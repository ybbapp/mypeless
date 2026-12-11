package ui

import (
	"sync"

	"github.com/egoist/mygo/style"
	mygoui "github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
)

// ThemeTokens holds semantic colors and spacing tokens that complement
// mygo/ui.Theme for Mypeless's layered macOS surfaces and status badges.
type ThemeTokens struct {
	WindowBg     style.Color
	SidebarBg    style.Color
	CardBg       style.Color
	CardSubtleBg style.Color
	Border       style.Color
	BorderSubtle style.Color
	Text         style.Color
	TextMuted    style.Color
	Accent       style.Color
	AccentSoft   style.Color
	Success      style.Color
	SuccessSoft  style.Color
	Warning      style.Color
	WarningSoft  style.Color
	Danger       style.Color
	DangerSoft   style.Color
	Info         style.Color
	InfoSoft     style.Color
}

var (
	lightUITheme = buildLightUITheme()
	darkUITheme  = buildDarkUITheme()

	lightTokens = ThemeTokens{
		WindowBg:     style.Hex("#F6F7F9"),
		SidebarBg:    style.Hex("#EFF1F5"),
		CardBg:       style.Hex("#FFFFFF"),
		CardSubtleBg: style.Hex("#F8F9FB"),
		Border:       style.Hex("#E2E5EC"),
		BorderSubtle: style.Hex("#ECEEF3"),
		Text:         style.Hex("#14171F"),
		TextMuted:    style.Hex("#646C7D"),
		Accent:       style.Hex("#2563EB"),
		AccentSoft:   style.RGBA(37, 99, 235, 0.11),
		Success:      style.Hex("#15803D"),
		SuccessSoft:  style.RGBA(22, 163, 74, 0.12),
		Warning:      style.Hex("#B45309"),
		WarningSoft:  style.RGBA(217, 119, 6, 0.13),
		Danger:       style.Hex("#DC2626"),
		DangerSoft:   style.RGBA(220, 38, 38, 0.11),
		Info:         style.Hex("#0369A1"),
		InfoSoft:     style.RGBA(2, 132, 199, 0.12),
	}

	darkTokens = ThemeTokens{
		WindowBg:     style.Hex("#121418"),
		SidebarBg:    style.Hex("#171A20"),
		CardBg:       style.Hex("#1C2027"),
		CardSubtleBg: style.Hex("#171A21"),
		Border:       style.Hex("#2B303B"),
		BorderSubtle: style.Hex("#232730"),
		Text:         style.Hex("#F3F5F8"),
		TextMuted:    style.Hex("#9AA2B1"),
		Accent:       style.Hex("#3B82F6"),
		AccentSoft:   style.RGBA(59, 130, 246, 0.18),
		Success:      style.Hex("#4ADE80"),
		SuccessSoft:  style.RGBA(34, 197, 94, 0.16),
		Warning:      style.Hex("#FBBF24"),
		WarningSoft:  style.RGBA(245, 158, 11, 0.16),
		Danger:       style.Hex("#F87171"),
		DangerSoft:   style.RGBA(239, 68, 68, 0.16),
		Info:         style.Hex("#38BDF8"),
		InfoSoft:     style.RGBA(56, 189, 248, 0.16),
	}
)

func buildLightUITheme() *mygoui.Theme {
	t := mygoui.LightTheme()
	t.Background = style.Hex("#F6F7F9")
	t.Surface = style.Hex("#FFFFFF")
	t.SurfaceHover = style.Hex("#F0F2F6")
	t.SurfacePressed = style.Hex("#E5E8EF")
	t.Border = style.Hex("#DCE0E8")
	t.BorderStrong = style.Hex("#C5CBD8")
	t.Text = style.Hex("#14171F")
	t.TextMuted = style.Hex("#646C7D")
	t.Accent = style.Hex("#2563EB")
	t.AccentHover = style.Hex("#1D4ED8")
	t.AccentPressed = style.Hex("#1E40AF")
	t.AccentText = style.Hex("#FFFFFF")
	t.Success = style.Hex("#16A34A")
	t.Warning = style.Hex("#D97706")
	t.Danger = style.Hex("#DC2626")
	t.Radius = 8
	t.Spacing = 4
	return t
}

func buildDarkUITheme() *mygoui.Theme {
	t := mygoui.DarkTheme()
	t.Background = style.Hex("#121418")
	t.Surface = style.Hex("#1C2027")
	t.SurfaceHover = style.Hex("#252A34")
	t.SurfacePressed = style.Hex("#2E3440")
	t.Border = style.Hex("#2B303B")
	t.BorderStrong = style.Hex("#3C4352")
	t.Text = style.Hex("#F3F5F8")
	t.TextMuted = style.Hex("#9AA2B1")
	t.Accent = style.Hex("#3B82F6")
	t.AccentHover = style.Hex("#60A5FA")
	t.AccentPressed = style.Hex("#2563EB")
	t.AccentText = style.Hex("#FFFFFF")
	t.Success = style.Hex("#22C55E")
	t.Warning = style.Hex("#F59E0B")
	t.Danger = style.Hex("#EF4444")
	t.Radius = 8
	t.Spacing = 4
	return t
}

// TokensFor returns the ThemeTokens matching the active mygo/ui.Theme.
func TokensFor(dark bool) ThemeTokens {
	if dark {
		return darkTokens
	}
	return lightTokens
}

func currentTokens() ThemeTokens {
	return TokensFor(mygoui.Current().Theme().Dark)
}

func applyWindowTheme(c *mygoui.Context, pref domain.Theme) {
	if c == nil {
		return
	}
	switch pref {
	case domain.ThemeLight:
		c.SetTheme(lightUITheme)
	case domain.ThemeDark:
		c.SetTheme(darkUITheme)
	default:
		c.SetThemes(lightUITheme, darkUITheme)
	}
}

// Shared layout & surface styles built with style.Palette and dynamic theme checks.
var (
	cardStyle = style.Of(
		style.Padding(16),
		style.Radius(10),
		style.BorderWidth(1),
		style.BorderColor(style.Palette.Border),
		style.Background(style.Palette.Surface),
		style.Gap(10),
	)

	subtleCardStyle = style.Of(
		style.Padding(12, 14),
		style.Radius(8),
		style.BorderWidth(1),
		style.BorderColor(style.Palette.Border),
		style.Background(style.LightDark(style.Hex("#F8F9FB"), style.Hex("#171A21"))),
		style.Gap(6),
	)

	sectionTitleStyle = style.Of(
		style.FontSize(15),
		style.FontWeight(style.Semibold),
		style.TextColor(style.Palette.Text),
	)

	pageTitleStyle = style.Of(
		style.FontSize(22),
		style.FontWeight(style.Bold),
		style.TextColor(style.Palette.Text),
	)

	mutedTextStyle = style.Of(
		style.FontSize(12),
		style.TextColor(style.Palette.TextMuted),
	)

	smallLabelStyle = style.Of(
		style.FontSize(12),
		style.FontWeight(style.Medium),
		style.TextColor(style.Palette.TextMuted),
	)

	pillBadgeBaseStyle = style.Of(
		style.Direction(style.Horizontal),
		style.Align(style.Center),
		style.Gap(5),
		style.Padding(3, 9),
		style.Radius(999),
		style.NoShrink(true),
	)

	dangerButtonStyle = style.Of(
		style.TextColor(style.Palette.Danger),
		style.BorderColor(style.Palette.Danger.Alpha(0.45)),
	)
)

// Vector SVG icons for sidebar navigation and UI accents.
type appIcons struct {
	brand      *mygoui.SVG
	home       *mygoui.SVG
	history    *mygoui.SVG
	dictionary *mygoui.SVG
	scenes     *mygoui.SVG
	settings   *mygoui.SVG
	mic        *mygoui.SVG
	sparkle    *mygoui.SVG
}

var (
	iconsOnce sync.Once
	iconsSet  appIcons
)

func getIcons() appIcons {
	iconsOnce.Do(func() {
		parse := func(inner string) *mygoui.SVG {
			return mygoui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="24" height="24" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round">` + inner + `</svg>`))
		}
		iconsSet = appIcons{
			brand:      parse(`<rect x="9" y="3" width="6" height="11" rx="3"/><path d="M5 11a7 7 0 0 0 14 0"/><path d="M12 18v3"/><path d="M8 21h8"/>`),
			home:       parse(`<path d="M3 10.5 12 3l9 7.5"/><path d="M5 9.5V20a1 1 0 0 0 1 1h4v-6h4v6h4a1 1 0 0 0 1-1V9.5"/>`),
			history:    parse(`<path d="M3 12a9 9 0 1 0 3-6.7L3 8"/><path d="M3 3v5h5"/><path d="M12 7v5l3.5 2"/>`),
			dictionary: parse(`<path d="M4 19.5v-15A2.5 2.5 0 0 1 6.5 2H20v20H6.5a2.5 2.5 0 0 1 0-5H20"/><path d="M8 7h6"/><path d="M8 11h8"/>`),
			scenes:     parse(`<rect x="3" y="3" width="8" height="8" rx="2"/><rect x="13" y="3" width="8" height="8" rx="2"/><rect x="3" y="13" width="8" height="8" rx="2"/><path d="M17 13v8"/><path d="M13 17h8"/>`),
			settings:   parse(`<circle cx="12" cy="12" r="3"/><path d="M19.4 15a1.65 1.65 0 0 0 .33 1.82l.06.06a2 2 0 1 1-2.83 2.83l-.06-.06a1.65 1.65 0 0 0-1.82-.33 1.65 1.65 0 0 0-1 1.51V21a2 2 0 1 1-4 0v-.09a1.65 1.65 0 0 0-1-1.51 1.65 1.65 0 0 0-1.82.33l-.06.06a2 2 0 1 1-2.83-2.83l.06-.06a1.65 1.65 0 0 0 .33-1.82 1.65 1.65 0 0 0-1.51-1H3a2 2 0 1 1 0-4h.09a1.65 1.65 0 0 0 1.51-1 1.65 1.65 0 0 0-.33-1.82l-.06-.06a2 2 0 1 1 2.83-2.83l.06.06a1.65 1.65 0 0 0 1.82.33h.08a1.65 1.65 0 0 0 1-1.51V3a2 2 0 1 1 4 0v.09a1.65 1.65 0 0 0 1 1.51 1.65 1.65 0 0 0 1.82-.33l.06-.06a2 2 0 1 1 2.83 2.83l-.06.06a1.65 1.65 0 0 0-.33 1.82v.08a1.65 1.65 0 0 0 1.51 1H21a2 2 0 1 1 0 4h-.09a1.65 1.65 0 0 0-1.51 1Z"/>`),
			mic:        parse(`<rect x="9" y="2" width="6" height="12" rx="3"/><path d="M5 10a7 7 0 0 0 14 0"/><path d="M12 17v4"/><path d="M8 21h8"/>`),
			sparkle:    parse(`<path d="m12 3-1.9 5.8a2 2 0 0 1-1.3 1.3L3 12l5.8 1.9a2 2 0 0 1 1.3 1.3L12 21l1.9-5.8a2 2 0 0 1 1.3-1.3L21 12l-5.8-1.9a2 2 0 0 1-1.3-1.3Z"/>`),
		}
	})
	return iconsSet
}

// badgeTone selects the semantic color pair for a status badge.
type badgeTone int

const (
	toneNeutral badgeTone = iota
	toneAccent
	toneSuccess
	toneWarning
	toneDanger
	toneInfo
)

func toneColors(dark bool, tone badgeTone) (fg, bg style.Color) {
	tk := TokensFor(dark)
	switch tone {
	case toneAccent:
		return tk.Accent, tk.AccentSoft
	case toneSuccess:
		return tk.Success, tk.SuccessSoft
	case toneWarning:
		return tk.Warning, tk.WarningSoft
	case toneDanger:
		return tk.Danger, tk.DangerSoft
	case toneInfo:
		return tk.Info, tk.InfoSoft
	default:
		return tk.TextMuted, tk.Border.Alpha(0.45)
	}
}

func statusBadge(text string, tone badgeTone) {
	mygoui.Box().Style(
		pillBadgeBaseStyle,
		style.Dynamic(func() style.Attr {
			fg, bg := toneColors(mygoui.Current().Theme().Dark, tone)
			return style.Of(style.Background(bg), style.TextColor(fg))
		}),
	).Children(func() {
		mygoui.Text(text).Style(style.FontSize(11), style.FontWeight(style.Semibold), style.NoWrap(true))
	})
}

func reactiveStatusBadge(textFn func() string, toneFn func() badgeTone) {
	mygoui.Box().Style(
		pillBadgeBaseStyle,
		style.Dynamic(func() style.Attr {
			fg, bg := toneColors(mygoui.Current().Theme().Dark, toneFn())
			return style.Of(style.Background(bg), style.TextColor(fg))
		}),
	).Children(func() {
		mygoui.Text(textFn).Style(style.FontSize(11), style.FontWeight(style.Semibold), style.NoWrap(true))
	})
}

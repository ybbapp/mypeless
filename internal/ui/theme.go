package ui

import (
	"strings"
	"sync"

	"github.com/egoist/mygo/style"
	mygoui "github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
)

// ThemeTokens holds semantic colors and spacing tokens that complement
// mygo/ui.Theme for Mypeless's layered macOS surfaces and status badges.
type ThemeTokens struct {
	WindowBg        style.Color
	SidebarBg       style.Color
	CardBg          style.Color
	CardSubtleBg    style.Color
	CardHoverBorder style.Color
	Border          style.Color
	BorderSubtle    style.Color
	QuoteBar        style.Color
	Text            style.Color
	TextMuted       style.Color
	TextSubtle      style.Color
	Accent          style.Color
	AccentSoft      style.Color
	Success         style.Color
	SuccessSoft     style.Color
	Warning         style.Color
	WarningSoft     style.Color
	WarningBorder   style.Color
	Danger          style.Color
	DangerSoft      style.Color
	Info            style.Color
	InfoSoft        style.Color
}

var (
	lightUITheme = buildLightUITheme()
	darkUITheme  = buildDarkUITheme()

	lightTokens = ThemeTokens{
		WindowBg:        style.Hex("#F5F7FA"),
		SidebarBg:       style.Hex("#EEF1F6"),
		CardBg:          style.Hex("#FFFFFF"),
		CardSubtleBg:    style.Hex("#F8FAFC"),
		CardHoverBorder: style.Hex("#CDD5E3"),
		Border:          style.Hex("#E2E6EF"),
		BorderSubtle:    style.Hex("#ECF0F6"),
		QuoteBar:        style.Hex("#CBD5E1"),
		Text:            style.Hex("#0F172A"),
		TextMuted:       style.Hex("#64748B"),
		TextSubtle:      style.Hex("#94A3B8"),
		Accent:          style.Hex("#2563EB"),
		AccentSoft:      style.RGBA(37, 99, 235, 0.10),
		Success:         style.Hex("#047857"),
		SuccessSoft:     style.RGBA(16, 185, 129, 0.12),
		Warning:         style.Hex("#B45309"),
		WarningSoft:     style.RGBA(217, 119, 6, 0.12),
		WarningBorder:   style.RGBA(180, 83, 9, 0.22),
		Danger:          style.Hex("#DC2626"),
		DangerSoft:      style.RGBA(220, 38, 38, 0.10),
		Info:            style.Hex("#0369A1"),
		InfoSoft:        style.RGBA(2, 132, 199, 0.11),
	}

	darkTokens = ThemeTokens{
		WindowBg:        style.Hex("#111318"),
		SidebarBg:       style.Hex("#161920"),
		CardBg:          style.Hex("#1B1F27"),
		CardSubtleBg:    style.Hex("#161921"),
		CardHoverBorder: style.Hex("#353B4A"),
		Border:          style.Hex("#2A2F3B"),
		BorderSubtle:    style.Hex("#222630"),
		QuoteBar:        style.Hex("#3B4252"),
		Text:            style.Hex("#F8FAFC"),
		TextMuted:       style.Hex("#94A3B8"),
		TextSubtle:      style.Hex("#64748B"),
		Accent:          style.Hex("#3B82F6"),
		AccentSoft:      style.RGBA(59, 130, 246, 0.18),
		Success:         style.Hex("#34D399"),
		SuccessSoft:     style.RGBA(16, 185, 129, 0.16),
		Warning:         style.Hex("#FBBF24"),
		WarningSoft:     style.RGBA(245, 158, 11, 0.15),
		WarningBorder:   style.RGBA(251, 191, 36, 0.24),
		Danger:          style.Hex("#F87171"),
		DangerSoft:      style.RGBA(239, 68, 68, 0.16),
		Info:            style.Hex("#38BDF8"),
		InfoSoft:        style.RGBA(56, 189, 248, 0.16),
	}

	cardElevationShadows = []style.BoxShadow{
		{X: 0, Y: 1, Blur: 2, Spread: 0, Color: style.LightDark(style.RGBA(15, 23, 42, 0.04), style.RGBA(0, 0, 0, 0.20))},
		{X: 0, Y: 4, Blur: 12, Spread: -2, Color: style.LightDark(style.RGBA(15, 23, 42, 0.04), style.RGBA(0, 0, 0, 0.24))},
	}

	toastFloatingShadows = []style.BoxShadow{
		{X: 0, Y: 1, Blur: 0, Spread: 0, Color: style.LightDark(style.RGBA(255, 255, 255, 0.90), style.RGBA(255, 255, 255, 0.09)), Inset: true},
		{X: 0, Y: 4, Blur: 12, Spread: 0, Color: style.LightDark(style.RGBA(15, 23, 42, 0.10), style.RGBA(0, 0, 0, 0.40))},
		{X: 0, Y: 12, Blur: 28, Spread: -4, Color: style.LightDark(style.RGBA(15, 23, 42, 0.14), style.RGBA(0, 0, 0, 0.55))},
	}
)

func buildLightUITheme() *mygoui.Theme {
	t := mygoui.LightTheme()
	t.Background = style.Hex("#F5F7FA")
	t.Surface = style.Hex("#FFFFFF")
	t.SurfaceHover = style.Hex("#F0F3F8")
	t.SurfacePressed = style.Hex("#E4E9F2")
	t.Border = style.Hex("#DCE1EB")
	t.BorderStrong = style.Hex("#C5CDD9")
	t.Text = style.Hex("#0F172A")
	t.TextMuted = style.Hex("#64748B")
	t.Accent = style.Hex("#2563EB")
	t.AccentHover = style.Hex("#1D4ED8")
	t.AccentPressed = style.Hex("#1E40AF")
	t.AccentText = style.Hex("#FFFFFF")
	t.Success = style.Hex("#10B981")
	t.Warning = style.Hex("#D97706")
	t.Danger = style.Hex("#DC2626")
	t.Radius = 9
	t.Spacing = 4
	return t
}

func buildDarkUITheme() *mygoui.Theme {
	t := mygoui.DarkTheme()
	t.Background = style.Hex("#111318")
	t.Surface = style.Hex("#1B1F27")
	t.SurfaceHover = style.Hex("#242934")
	t.SurfacePressed = style.Hex("#2D3341")
	t.Border = style.Hex("#2A2F3B")
	t.BorderStrong = style.Hex("#3C4352")
	t.Text = style.Hex("#F8FAFC")
	t.TextMuted = style.Hex("#94A3B8")
	t.Accent = style.Hex("#3B82F6")
	t.AccentHover = style.Hex("#60A5FA")
	t.AccentPressed = style.Hex("#2563EB")
	t.AccentText = style.Hex("#FFFFFF")
	t.Success = style.Hex("#34D399")
	t.Warning = style.Hex("#F59E0B")
	t.Danger = style.Hex("#EF4444")
	t.Radius = 9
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
		style.Padding(16, 18),
		style.Radius(12),
		style.BorderWidth(1),
		style.BorderColor(style.Palette.Border),
		style.Background(style.Palette.Surface),
		style.Shadow(cardElevationShadows),
		style.Gap(10),
	)

	subtleCardStyle = style.Of(
		style.Padding(12, 14),
		style.Radius(9),
		style.BorderWidth(1),
		style.BorderColor(style.LightDark(lightTokens.BorderSubtle, darkTokens.BorderSubtle)),
		style.Background(style.LightDark(lightTokens.CardSubtleBg, darkTokens.CardSubtleBg)),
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

	quietDangerButtonStyle = style.Of(
		style.TextColor(style.Palette.TextMuted),
		style.BorderColor(style.Palette.Border),
		style.Hover(
			style.Background(style.LightDark(lightTokens.DangerSoft, darkTokens.DangerSoft)),
			style.TextColor(style.LightDark(lightTokens.Danger, darkTokens.Danger)),
			style.BorderColor(style.LightDark(lightTokens.Danger.Alpha(0.35), darkTokens.Danger.Alpha(0.35))),
		),
	)
)

// Vector SVG icons for sidebar navigation and UI accents.
type appIcons struct {
	chevronUp, chevronDown *mygoui.SVG

	brand       *mygoui.SVG
	home        *mygoui.SVG
	history     *mygoui.SVG
	scenes      *mygoui.SVG
	settings    *mygoui.SVG
	mic         *mygoui.SVG
	sparkle     *mygoui.SVG
	phone       *mygoui.SVG
	terminal    *mygoui.SVG
	screen      *mygoui.SVG
	shield      *mygoui.SVG
	globe       *mygoui.SVG
	close       *mygoui.SVG
	play        *mygoui.SVG
	stop        *mygoui.SVG
	copy        *mygoui.SVG
	check       *mygoui.SVG
	trash       *mygoui.SVG
	alertCircle *mygoui.SVG
	refresh     *mygoui.SVG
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
			chevronUp:   parse(`<path d="M5 15L12 8L19 15"/>`),
			chevronDown: parse(`<path d="M5 9L12 16L19 9"/>`),
			brand: mygoui.MustParseSVG([]byte(
				`<svg xmlns="http://www.w3.org/2000/svg" width="24" height="24" viewBox="0 0 24 24" fill="none">` +
					`<path d="M6.5 7.8 10.1 15.4" stroke="#7E8BA0" stroke-width="2.15" stroke-linecap="round"/>` +
					`<path d="M13.7 7.8 16.7 15.8" stroke="#748297" stroke-width="2.15" stroke-linecap="round"/>` +
					`<path d="M4.6 12.6 C6.6 9.3 8.9 9.4 11.4 12.8 C13.8 16.1 15.8 15.6 18.2 13.7" stroke="#5EEAD4" stroke-width="1.5" stroke-linecap="round"/>` +
					`<path d="M3.4 16.0 6.5 7.8" stroke="#F8FAFC" stroke-width="2.15" stroke-linecap="round"/>` +
					`<path d="M10.1 15.4 13.7 7.8" stroke="#F8FAFC" stroke-width="2.15" stroke-linecap="round"/>` +
					`<path d="M19.75 8.35 C19.75 7.55 21.45 7.55 21.45 8.35 L21.15 11.2 C21.1 11.7 20.1 11.7 20.05 11.2 Z" fill="#6EE7B7"/>` +
					`<circle cx="20.6" cy="13.3" r="0.98" fill="#4ADEBD"/>` +
					`</svg>`,
			)),
			home:     parse(`<path d="M3 10.5 12 3l9 7.5"/><path d="M5 9.5V20a1 1 0 0 0 1 1h4v-6h4v6h4a1 1 0 0 0 1-1V9.5"/>`),
			history:  parse(`<path d="M3 12a9 9 0 1 0 3-6.7L3 8"/><path d="M3 3v5h5"/><path d="M12 7v5l3.5 2"/>`),
			scenes:   parse(`<rect x="3" y="3" width="8" height="8" rx="2"/><rect x="13" y="3" width="8" height="8" rx="2"/><rect x="3" y="13" width="8" height="8" rx="2"/><path d="M17 13v8"/><path d="M13 17h8"/>`),
			settings: parse(`<circle cx="12" cy="12" r="3"/><path d="M19.4 15a1.65 1.65 0 0 0 .33 1.82l.06.06a2 2 0 1 1-2.83 2.83l-.06-.06a1.65 1.65 0 0 0-1.82-.33 1.65 1.65 0 0 0-1 1.51V21a2 2 0 1 1-4 0v-.09a1.65 1.65 0 0 0-1-1.51 1.65 1.65 0 0 0-1.82.33l-.06.06a2 2 0 1 1-2.83-2.83l.06-.06a1.65 1.65 0 0 0 .33-1.82 1.65 1.65 0 0 0-1.51-1H3a2 2 0 1 1 0-4h.09a1.65 1.65 0 0 0 1.51-1 1.65 1.65 0 0 0-.33-1.82l-.06-.06a2 2 0 1 1 2.83-2.83l.06.06a1.65 1.65 0 0 0 1.82.33h.08a1.65 1.65 0 0 0 1-1.51V3a2 2 0 1 1 4 0v.09a1.65 1.65 0 0 0 1 1.51 1.65 1.65 0 0 0 1.82-.33l.06-.06a2 2 0 1 1 2.83 2.83l-.06.06a1.65 1.65 0 0 0-.33 1.82v.08a1.65 1.65 0 0 0 1.51 1H21a2 2 0 1 1 0 4h-.09a1.65 1.65 0 0 0-1.51 1Z"/>`),
			mic:      parse(`<rect x="9" y="2" width="6" height="12" rx="3"/><path d="M5 10a7 7 0 0 0 14 0"/><path d="M12 17v4"/><path d="M8 21h8"/>`),
			sparkle:  parse(`<path d="m12 3-1.9 5.8a2 2 0 0 1-1.3 1.3L3 12l5.8 1.9a2 2 0 0 1 1.3 1.3L12 21l1.9-5.8a2 2 0 0 1 1.3-1.3L21 12l-5.8-1.9a2 2 0 0 1-1.3-1.3Z"/>`),
			phone:    parse(`<rect x="6" y="2" width="12" height="20" rx="2.5"/><path d="M11 18h2"/>`),
			terminal: parse(`<rect x="2" y="4" width="20" height="16" rx="3"/><path d="m6 9 3 3-3 3m6 0h5"/>`),
			screen:   parse(`<rect x="2" y="3" width="20" height="14" rx="2"/><path d="M8 21h8"/><path d="M12 17v4"/>`),
			shield:   parse(`<path d="M12 3 4.5 6.5v5.2c0 4.6 3.1 8.4 7.5 9.8 4.4-1.4 7.5-5.2 7.5-9.8V6.5L12 3Z"/><path d="m9.2 12.2 1.9 1.9 3.7-3.9"/>`),
			globe:       parse(`<circle cx="12" cy="12" r="9"/><path d="M3 12h18"/><path d="M12 3a13.5 13.5 0 0 1 0 18"/><path d="M12 3a13.5 13.5 0 0 0 0 18"/>`),
			close:       parse(`<path d="M18 6 6 18"/><path d="m6 6 12 12"/>`),
			play:        parse(`<path d="M7 5.2v13.6a.8.8 0 0 0 1.22.68l10.88-6.8a.8.8 0 0 0 0-1.36L8.22 4.52A.8.8 0 0 0 7 5.2Z"/>`),
			stop:        parse(`<rect x="5" y="5" width="14" height="14" rx="2.5"/>`),
			copy:        parse(`<rect x="9" y="9" width="12" height="12" rx="2"/><path d="M5 15H4a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h9a2 2 0 0 1 2 2v1"/>`),
			check:       parse(`<path d="M20 6 9 17l-5-5"/>`),
			trash:       parse(`<path d="M3 6h18"/><path d="M8 6V4a1 1 0 0 1 1-1h6a1 1 0 0 1 1 1v2"/><path d="M19 6l-1 14a2 2 0 0 1-2 2H8a2 2 0 0 1-2-2L5 6"/><path d="M10 11v6"/><path d="M14 11v6"/>`),
			alertCircle: parse(`<circle cx="12" cy="12" r="9"/><path d="M12 8v4.5"/><path d="M12 16.5h.01"/>`),
			refresh:     parse(`<path d="M21 12a9 9 0 1 1-2.64-6.36L21 8"/><path d="M21 3v5h-5"/>`),
		}
	})
	return iconsSet
}

// brandBadge renders the Mypeless obsidian rounded-square badge with the
// multi-tone folded M + harmonic wave + "!" emblem, matching icon/app.png.
func brandBadge(boxSize, iconSize, radius float32) {
	icons := getIcons()
	mygoui.Box().Style(
		style.Width(boxSize),
		style.Height(boxSize),
		style.Radius(radius),
		style.Align(style.Center),
		style.Justify(style.Center),
		style.Background(style.Hex("#12151C")),
		style.BorderWidth(1),
		style.BorderColor(style.LightDark(style.RGBA(15, 23, 42, 0.14), style.RGBA(255, 255, 255, 0.12))),
	).Children(func() {
		mygoui.Image(icons.brand).Style(style.Width(iconSize), style.Height(iconSize))
	})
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
	trimmed := strings.TrimSpace(text)
	mygoui.Box().Style(
		pillBadgeBaseStyle,
		style.Dynamic(func() style.Attr {
			fg, bg := toneColors(mygoui.Current().Theme().Dark, tone)
			return style.Of(style.Background(bg), style.TextColor(fg))
		}),
	).Children(func() {
		mygoui.Text(trimmed).Style(style.FontSize(11), style.FontWeight(style.Semibold), style.NoWrap(true))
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
		mygoui.Text(func() string { return strings.TrimSpace(textFn()) }).Style(style.FontSize(11), style.FontWeight(style.Semibold), style.NoWrap(true))
	})
}

package mobileapp

import (
	s "github.com/egoist/mygo/style"
)

// Unified 4-tier corner radii for the mobile remote precision design language.
const (
	radiusStage   float32 = 24  // L1: Trackpad stage, keyboard composer card
	radiusPrimary float32 = 20  // L2: Primary voice CTA, big Enter key
	radiusControl float32 = 12  // L3: Topbar buttons, App chips, 5-key toolbar, subrow keys
	radiusSubrow  float32 = 16  // Floating secondary subrow frame
	radiusPill    float32 = 999 // L4: Topbar status capsule, trackpad HUD, guide bubble
)

// Unified long-press indicator dot metrics.
const (
	holdDotRadius      float32 = 1.5
	holdDotInsetKey    float32 = 6
	holdDotInsetEnter  float32 = 8
	holdDotAlpha       float32 = 0.38
	voiceSubrowHeight  float32 = 40
	voiceSubrowKeyH    float32 = 32
	voiceSubrowBottom  float32 = 40
	voiceSubrowPadding float32 = 4
)

// remoteTheme defines the single unified Slate palette shared across the entire
// native mobile remote UI (eliminating cold blue-black vs warm charcoal clashes).
type remoteTheme struct {
	Dark          bool
	Canvas        s.Color
	StageBg       s.Color
	ControlBg     s.Color
	ControlActive s.Color
	FloatingBg    s.Color
	BorderSubtle  s.Color
	BorderStrong  s.Color
	Text          s.Color
	TextMuted     s.Color
	Accent        s.Color
	AccentPressed s.Color
	AccentSoft    s.Color
	AccentText    s.Color
	LiveHold      s.Color
	LiveLocked    s.Color
	SkipBg        s.Color
	Danger        s.Color
	DangerSoft    s.Color
	DangerText    s.Color
	Warning       s.Color
	ShadowSoft    s.BoxShadow
	ShadowFloat   s.BoxShadow
	ShadowAccent  s.BoxShadow
	White         s.Color
}

// Package-level adaptive Slate colors created once (within MyGo's 224-pair budget)
// so standard widgets follow light/dark themes while remaining overridable by callers.
var (
	slateCanvas        = s.LightDark(s.Hex("#F2F5F9"), s.Hex("#090C11"))
	slateStageBg       = s.LightDark(s.Hex("#FFFFFF"), s.Hex("#11161F"))
	slateControlBg     = s.LightDark(s.Hex("#FFFFFF"), s.Hex("#181F2B"))
	slateControlActive = s.LightDark(s.Hex("#E8EEF5"), s.Hex("#222B3B"))
	slateFloatingBg    = s.LightDark(s.Hex("#FFFFFF"), s.Hex("#151B26"))
	slateBorderSubtle  = s.LightDark(s.Hex("#0F172A").Alpha(0.08), s.Hex("#F8FAFC").Alpha(0.08))
	slateBorderStrong  = s.LightDark(s.Hex("#0F172A").Alpha(0.13), s.Hex("#F8FAFC").Alpha(0.14))
	slateText          = s.LightDark(s.Hex("#0F172A"), s.Hex("#F1F5F9"))
	slateTextMuted     = s.LightDark(s.Hex("#64748B"), s.Hex("#94A3B8"))
	slateAccent        = s.LightDark(s.Hex("#2563EB"), s.Hex("#3B82F6"))
	slateAccentSoft    = s.LightDark(s.Hex("#2563EB").Alpha(0.11), s.Hex("#3B82F6").Alpha(0.16))
	slateAccentText    = s.LightDark(s.Hex("#2563EB"), s.Hex("#7DAEFF"))
	slateLiveLocked    = s.LightDark(s.Hex("#0D9488"), s.Hex("#0F9D8E"))
	slateDanger        = s.LightDark(s.Hex("#DC2626"), s.Hex("#E11D48"))
	slateDangerSoft    = s.LightDark(s.Hex("#DC2626").Alpha(0.10), s.Hex("#E11D48").Alpha(0.16))
	slateDangerText    = s.LightDark(s.Hex("#DC2626"), s.Hex("#FB7185"))
)

func remotePalette(dark bool) remoteTheme {
	white := s.Hex("#FFFFFF")
	if dark {
		return remoteTheme{
			Dark:          true,
			Canvas:        s.Hex("#090C11"),
			StageBg:       s.Hex("#11161F"),
			ControlBg:     s.Hex("#181F2B"),
			ControlActive: s.Hex("#222B3B"),
			FloatingBg:    s.Hex("#151B26"),
			BorderSubtle:  s.Hex("#F8FAFC").Alpha(0.08),
			BorderStrong:  s.Hex("#F8FAFC").Alpha(0.14),
			Text:          s.Hex("#F1F5F9"),
			TextMuted:     s.Hex("#94A3B8"),
			Accent:        s.Hex("#3B82F6"),
			AccentPressed: s.Hex("#2563EB"),
			AccentSoft:    s.Hex("#3B82F6").Alpha(0.16),
			AccentText:    s.Hex("#7DAEFF"),
			LiveHold:      s.Hex("#10B981"),
			LiveLocked:    s.Hex("#0F9D8E"),
			SkipBg:        s.Hex("#6366F1"),
			Danger:        s.Hex("#E11D48"),
			DangerSoft:    s.Hex("#E11D48").Alpha(0.16),
			DangerText:    s.Hex("#FB7185"),
			Warning:       s.Hex("#F59E0B"),
			ShadowSoft:    s.BoxShadow{Y: 4, Blur: 18, Color: s.Hex("#000000").Alpha(0.32)},
			ShadowFloat:   s.BoxShadow{Y: 8, Blur: 24, Color: s.Hex("#000000").Alpha(0.46)},
			ShadowAccent:  s.BoxShadow{Y: 4, Blur: 16, Color: s.Hex("#2563EB").Alpha(0.30)},
			White:         white,
		}
	}
	return remoteTheme{
		Dark:          false,
		Canvas:        s.Hex("#F2F5F9"),
		StageBg:       white,
		ControlBg:     white,
		ControlActive: s.Hex("#E8EEF5"),
		FloatingBg:    white,
		BorderSubtle:  s.Hex("#0F172A").Alpha(0.08),
		BorderStrong:  s.Hex("#0F172A").Alpha(0.13),
		Text:          s.Hex("#0F172A"),
		TextMuted:     s.Hex("#64748B"),
		Accent:        s.Hex("#2563EB"),
		AccentPressed: s.Hex("#1D4ED8"),
		AccentSoft:    s.Hex("#2563EB").Alpha(0.11),
		AccentText:    s.Hex("#2563EB"),
		LiveHold:      s.Hex("#059669"),
		LiveLocked:    s.Hex("#0D9488"),
		SkipBg:        s.Hex("#4F46E5"),
		Danger:        s.Hex("#DC2626"),
		DangerSoft:    s.Hex("#DC2626").Alpha(0.10),
		DangerText:    s.Hex("#DC2626"),
		Warning:       s.Hex("#D97706"),
		ShadowSoft:    s.BoxShadow{Y: 2, Blur: 12, Color: s.Hex("#0F172A").Alpha(0.06)},
		ShadowFloat:   s.BoxShadow{Y: 6, Blur: 20, Color: s.Hex("#0F172A").Alpha(0.12)},
		ShadowAccent:  s.BoxShadow{Y: 4, Blur: 14, Color: s.Hex("#2563EB").Alpha(0.24)},
		White:         white,
	}
}

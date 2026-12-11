// Package overlay implements Mypeless's native floating Capsule and Ask panel overlays.
package overlay

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
)

// Adaptive overlay colors defined once as package variables so styles track
// ThemeLight / ThemeDark / ThemeSystem automatically.
var (
	colorPillBg        = style.LightDark(style.RGBA(255, 255, 255, 0.96), style.RGBA(22, 24, 30, 0.95))
	colorPillBorder    = style.LightDark(style.RGBA(15, 23, 42, 0.12), style.RGBA(255, 255, 255, 0.14))
	colorPillErrorBg   = style.LightDark(style.Hex("#FEF2F2"), style.Hex("#2E1518"))
	colorPillErrorBdr  = style.LightDark(style.Hex("#FECACA"), style.Hex("#7F1D1D"))
	colorPillErrText   = style.LightDark(style.Hex("#B91C1C"), style.Hex("#FCA5A5"))
	colorPillSuccBg    = style.LightDark(style.Hex("#F0FDF4"), style.Hex("#132A1C"))
	colorPillSuccBdr   = style.LightDark(style.Hex("#BBF7D0"), style.Hex("#166534"))
	colorPillSuccText  = style.LightDark(style.Hex("#15803D"), style.Hex("#86EFAC"))
	colorPillCancelBg  = style.LightDark(style.Hex("#F4F4F5"), style.Hex("#23252C"))
	colorPillCancelBdr = style.LightDark(style.Hex("#E4E4E7"), style.Hex("#373A45"))

	colorPanelBg     = style.LightDark(style.Hex("#FFFFFF"), style.Hex("#16181E"))
	colorPanelBorder = style.LightDark(style.RGBA(15, 23, 42, 0.12), style.RGBA(255, 255, 255, 0.12))
	colorCardBg      = style.LightDark(style.Hex("#F5F7FB"), style.Hex("#1E212B"))
	colorCardBorder  = style.LightDark(style.Hex("#E2E6F0"), style.Hex("#2D3140"))
	colorBadgeBg     = style.LightDark(style.Hex("#EEF2FF"), style.Hex("#1E2944"))
	colorBadgeText   = style.LightDark(style.Hex("#3730A3"), style.Hex("#93C5FD"))

	colorUserBubbleBg  = style.LightDark(style.Hex("#2563EB"), style.Hex("#2563EB"))
	colorUserBubbleTxt = style.RGB(255, 255, 255)
	colorAsstBubbleBg  = style.LightDark(style.Hex("#F4F5F8"), style.Hex("#1F222C"))
	colorAsstBubbleBdr = style.LightDark(style.Hex("#E5E7EB"), style.Hex("#2E3240"))

	colorChipBg     = style.LightDark(style.Hex("#F3F4F6"), style.Hex("#232631"))
	colorChipHover  = style.LightDark(style.Hex("#E5E7EB"), style.Hex("#2E3240"))
	colorChipBorder = style.LightDark(style.Hex("#D1D5DB"), style.Hex("#383D4E"))

	colorWarnBg     = style.LightDark(style.Hex("#FFFBEB"), style.Hex("#2C210E"))
	colorWarnBorder = style.LightDark(style.Hex("#FDE68A"), style.Hex("#92400E"))
	colorWarnText   = style.LightDark(style.Hex("#92400E"), style.Hex("#FCD34D"))

	colorShadow = style.LightDark(style.RGBA(15, 23, 42, 0.16), style.RGBA(0, 0, 0, 0.45))

	colorModePTT       = style.LightDark(style.Hex("#EF4444"), style.Hex("#F43F5E"))
	colorModeTranslate = style.LightDark(style.Hex("#6366F1"), style.Hex("#818CF8"))
	colorModeAsk       = style.LightDark(style.Hex("#0EA5E9"), style.Hex("#38BDF8"))
)

func overlayLightTheme() *ui.Theme {
	t := ui.LightTheme()
	t.Background = style.Hex("#FFFFFF")
	t.Surface = style.Hex("#F4F5F8")
	t.SurfaceHover = style.Hex("#EAECEF")
	t.SurfacePressed = style.Hex("#DFE2E8")
	t.Border = style.Hex("#DFE3EC")
	t.Text = style.Hex("#15171F")
	t.TextMuted = style.Hex("#646C7E")
	t.Accent = style.Hex("#2563EB")
	t.AccentHover = style.Hex("#1D4ED8")
	t.AccentPressed = style.Hex("#1E40AF")
	t.AccentText = style.Hex("#FFFFFF")
	t.Danger = style.Hex("#DC2626")
	t.Warning = style.Hex("#D97706")
	t.Success = style.Hex("#16A34A")
	t.Radius = 10
	return t
}

func overlayDarkTheme() *ui.Theme {
	t := ui.DarkTheme()
	t.Background = style.Hex("#16181E")
	t.Surface = style.Hex("#1F222C")
	t.SurfaceHover = style.Hex("#2A2E3B")
	t.SurfacePressed = style.Hex("#343948")
	t.Border = style.Hex("#2E3240")
	t.Text = style.Hex("#F4F5F7")
	t.TextMuted = style.Hex("#9CA3B2")
	t.Accent = style.Hex("#3B82F6")
	t.AccentHover = style.Hex("#60A5FA")
	t.AccentPressed = style.Hex("#2563EB")
	t.AccentText = style.Hex("#FFFFFF")
	t.Danger = style.Hex("#EF4444")
	t.Warning = style.Hex("#F59E0B")
	t.Success = style.Hex("#22C55E")
	t.Radius = 10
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
	case domain.HotkeyAsk:
		return colorModeAsk
	default:
		return colorModePTT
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

func isChinese(lang domain.Language) bool {
	base, _, _ := strings.Cut(strings.ToLower(strings.ReplaceAll(string(lang), "_", "-")), "-")
	return base == string(domain.LanguageChinese)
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
		key := strings.TrimPrefix(binding.Key, "Key")
		key = strings.TrimPrefix(key, "Digit")
		parts = append(parts, key)
	}
	if len(parts) == 0 {
		return "Fn"
	}
	return strings.Join(parts, "")
}

// subscribeSnapshots connects a view lifecycle to Controller.Subscribe and
// keeps the returned signal synchronized on the UI thread.
func subscribeSnapshots(c *ui.Context, ctrl domain.Controller) *ui.Signal[domain.AppSnapshot] {
	snapSig := ui.NewSignalFunc(ctrl.Snapshot(), func(_, _ domain.AppSnapshot) bool {
		// Always notify on published snapshots so slice updates (Levels, Messages) propagate.
		return false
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
					snapSig.Set(snap)
				})
			}
		}
	}()

	return snapSig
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

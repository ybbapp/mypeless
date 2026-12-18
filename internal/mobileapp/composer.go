package mobileapp

import (
	"math"
	"strings"
	"time"
	"unicode/utf8"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
)

func composerStrings(ctx *ui.Context) func(string, ...any) string {
	lang := domain.Language(ctx.Locale())
	if lang == "" {
		lang = domain.LanguageChinese
	}
	return func(key string, args ...any) string { return i18n.T(lang, "mobile.composer."+key, args...) }
}

func composerColor(dark bool, night, day string) s.Color {
	if dark {
		return s.Hex(night)
	}
	return s.Hex(day)
}

func (a *app) dismissKeyboard() {
	a.keyboardOpen.Set(false)
	a.setTools("")
	a.clearModifiers()
}

func (a *app) stage() {
	stage := ui.Column().KeepFocus().Style(s.Width(s.Fill), s.Grow(1), s.Basis(0), s.Overflow(s.Clip), s.Dynamic(func() s.Attr {
		if a.keyboardOpen.Get() {
			return s.Gap(0)
		}
		return s.Gap(8)
	}))
	size := stage.Size()
	stage.Children(func() {
		watch(a, func() bool { return a.desktop.open }, func() {
			if a.desktop.open {
				a.desktopViewport(false, size)
			} else {
				if a.handset != nil {
					ui.Show(func() bool { return !a.keyboardOpen.Get() || size.Get().Height >= 140 }, func() { a.dynamic(a.handset.banner) })
				}
				a.captionSlot(size)
			}
			ui.Show(func() bool { return !a.desktop.open || !a.keyboardOpen.Get() || size.Get().Height >= 220 }, a.trackpad)
		})
	})
}

var modifierGlyphs = []string{"⌘", "⌥", "⌃", "⇧"}

func (a *app) modifierHint() string {
	a.revision.Get()
	if !a.keyboardOpen.Get() {
		return ""
	}
	var hint string
	for i, mod := range modifierOrder {
		if a.modifierState(mod) != "" {
			hint += modifierGlyphs[i]
		}
	}
	return hint
}

// Only consume the inserted ASCII key. The surrounding draft may contain
// multibyte characters and the caret need not be at the end.
func (a *app) shortcut(previous string) {
	mods := a.activeModifiers()
	if len(mods) == 0 || a.editor.Composing() {
		return
	}
	text := []rune(a.text.Peek())
	start, end := a.editor.TextSelection()
	if start != end || end < 1 || end > len(text) {
		return
	}
	ch := text[end-1]
	if ch < 32 || ch > 126 || string(text[:end-1])+string(text[end:]) != previous {
		return
	}
	if a.pad.send(command{Type: "key", Key: strings.ToLower(string(ch)), Modifiers: mods}) {
		a.editor.ReplaceText(end-1, end, "")
		a.consumeOnceModifiers()
		a.pad.haptic.Success()
	}
}

func (a *app) sendKeyboard(lost string) {
	if a.editor != nil && a.editor.Composing() {
		return
	}
	raw := a.text.Peek()
	if raw == "" {
		if a.pad.send(command{Type: "key", Key: "enter", Modifiers: a.activeModifiers()}) {
			a.consumeOnceModifiers()
			a.pad.haptic.Success()
		}
		return
	}
	remaining := []rune(strings.ReplaceAll(raw, "\x00", ""))
	for len(remaining) > 0 {
		count := min(len(remaining), 512)
		if !a.pad.send(command{Type: "text", Text: string(remaining[:count])}) {
			// A retry must not duplicate chunks already accepted by the transport.
			a.text.Set(string(remaining))
			a.status = lost
			a.refresh()
			return
		}
		remaining = remaining[count:]
	}
	a.text.Set("")
	a.pad.haptic.Success()
}

func (a *app) composer() {
	ctx := ui.Current()
	t := composerStrings(ctx)
	send := func() { a.sendKeyboard(t("lost")) }
	size, insets := ctx.Size(), ctx.SafeArea()
	ui.Watch(a.keyboardOpen.Get, func(open, _ bool) {
		a.setTools("")
		if !open {
			a.clearModifiers()
		}
	})
	ui.Column().Style(s.Width(s.Fill), s.NoShrink(true), s.Padding(14, 10, 10, 16)).Children(func() {
		// Hit-test the card's empty margins behind the editor, never its parent.
		ui.Box().KeepFocus().OnClick(func() { a.lastActivity = ctx.Now() }).Style(s.Position(s.Absolute), s.Top(0), s.Bottom(0), s.Left(0), s.Right(0), s.Radius(26), s.BorderWidth(1), s.Dynamic(func() s.Attr {
			dark := ctx.Theme().Dark
			border := composerColor(dark, "#F8FAFC", "#0F172A").Alpha(.11)
			if a.keyboardOpen.Get() {
				border = accent.Alpha(.42)
				if dark {
					border = s.Hex("#F8FAFC").Alpha(.22)
				}
			}
			shadow := s.BoxShadow{Y: 2, Blur: 12, Color: s.Hex("#0F172A").Alpha(.06)}
			if dark {
				shadow = s.BoxShadow{Y: 4, Blur: 20, Color: s.Hex("#000000").Alpha(.34)}
			} else if a.keyboardOpen.Get() {
				shadow = s.BoxShadow{Spread: 2, Color: accent.Alpha(.05)}
			}
			return s.Of(s.Background(composerColor(dark, "#181C24", "#FFFFFF")), s.BorderColor(border), s.Shadow(shadow))
		}))
		editor := ui.TextAreaBase(a.text).Lines(1, 4).Placeholder(func() string {
			if mods := a.modifierHint(); mods != "" {
				return t("armed", mods)
			}
			return t("hint")
		})
		a.editor = editor
		// DynamicOn mounts the incoming fullscreen view before disposing the
		// outgoing one. Each editor needs its own focus binding during that swap.
		focus := ui.NewSignal(false)
		ui.Watch(focus.Get, func(open, _ bool) {
			if a.editor == editor {
				a.keyboardOpen.Set(open)
			}
		})
		ui.Watch(a.keyboardOpen.Get, func(open, _ bool) {
			if !open && a.editor == editor {
				focus.Set(false)
			}
		})
		ui.OnCleanup(func() {
			if a.editor == editor {
				a.editor = nil
			}
		})
		pasting := false
		previous := a.text.Peek()
		ui.Watch(a.text.Get, func(text, _ string) { previous = text })
		editor.OnChange(func() {
			a.lastActivity = ctx.Now()
			if !pasting {
				a.shortcut(previous)
			}
		}).OnSubmit(send).OnTextKey(func(key ui.TextKey) bool {
			if key.Key == ui.KeyEnter && key.Mods&ui.Ctrl != 0 {
				send()
				return true
			}
			return false
		}).Label(t("field")).FocusBind(focus, true).FocusRing(false).Style(s.Width(s.Fill), s.MinHeight(28), s.FontSize(16), s.LineHeight(1.4), s.Dynamic(func() s.Attr {
			dark := ctx.Theme().Dark
			limit := float32(92)
			a.revision.Get()
			if a.desktop.open && a.keyboardOpen.Get() {
				in := insets.Get()
				// Reserve the 40+36 header, 36 shortcuts, 66 card chrome,
				// 12 outer padding/gaps and 132 video even for four lines.
				const reserved = 40 + 36 + 36 + 66 + 12 + 132
				limit = max(28, min(limit, size.Get().Height-in.Top-in.Bottom-reserved))
			}
			return s.Of(s.MaxHeight(limit), s.TextColor(composerColor(dark, "#F1F5F9", "#0F172A")), s.PlaceholderColor(composerColor(dark, "#7C8698", "#94A3B8")))
		}))
		notice := ui.NewSignal("")
		var cancel func()
		ui.OnCleanup(func() {
			if cancel != nil {
				cancel()
			}
		})
		paste := func() {
			if editor.Composing() {
				return
			}
			a.pad.haptic.Selection()
			value := ctx.Clipboard().Text()
			if value == "" {
				notice.Set(t("empty"))
				if cancel != nil {
					cancel()
				}
				cancel = ctx.After(1600*time.Millisecond, func() { notice.Set("") })
				return
			}
			start, end := editor.TextSelection()
			if !editor.Focused() {
				start = utf8.RuneCountInString(a.text.Peek())
				end = start
			}
			pasting = true
			editor.ReplaceText(start, end, value)
			pasting = false
		}
		// Extend the 44pt targets 2pt past the 40pt artwork.
		ui.Row().Style(s.AlignSelf(s.Stretch), s.Margin(0, -2, -2, -8), s.Height(44), s.Align(s.Center)).Children(func() {
			ui.Box().KeepFocus().Role(ui.RoleButton).Label(func() string {
				if a.keyboardOpen.Get() {
					return t("hide")
				}
				return t("show")
			}).OnClick(func() {
				if a.keyboardOpen.Peek() {
					a.dismissKeyboard()
				} else {
					editor.Focus()
				}
				a.pad.haptic.Selection()
			}).Style(composerTarget()).Draw(func(p *ui.Painter, r ui.Rect) {
				dark := p.Theme().Dark
				if !a.keyboardOpen.Get() {
					drawIcon(p, r, "keyboard", composerColor(dark, "#9CA3B4", "#64748B"))
					return
				}
				bg := accent.Alpha(.11)
				if dark {
					bg = s.Hex("#5C8AFF").Alpha(.16)
				}
				p.Fill(ui.Rect{X: r.X + 2, Y: r.Y + 2, W: 40, H: 40}, bg, 12)
				drawIcon(p, r, "keyboard-down", composerColor(dark, "#7D9EFF", "#3969E9"))
			})
			ui.Row().KeepFocus().Style(s.Grow(1), s.Basis(0), s.Height(44), s.Align(s.Center)).Children(func() {
				ui.DynamicOn(func() bool { return ctx.Theme().Dark }, func(dark bool) {
					ink := composerColor(dark, "#9CA3B4", "#64748B")
					composerButton(t("paste"), "clipboard-paste", ink, s.Transparent, paste)
					a.attachmentButton(ink)
					ui.Box().Style(s.Grow(1))
					a.micButtons(dark)
					ui.Box().Style(s.Width(4))
					a.primaryButton(editor, dark, send)
				})
			})
		})
		ui.Show(func() bool { return notice.Get() != "" }, func() {
			ui.Text(notice.Get).KeepFocus().Style(s.Position(s.Absolute), s.Bottom(s.Percent(100)), s.Translate(0, -44), s.Left(12), s.FontSize(13), s.Padding(6, 10), s.Background(s.Palette.Surface), s.Radius(10))
		})
	})
}

func (a *app) attachmentButton(ink s.Color) {
	t := composerStrings(ui.Current())
	watch(a, func() bool { return a.stopTransfer != nil }, func() {
		if a.stopTransfer != nil {
			composerButton(t("cancelFile"), "close", accent, accent.Alpha(.14), func() { a.finishTransfer(""); a.refresh() })
			return
		}
		composerButton(t("attach"), "paperclip", ink, s.Transparent, func() {
			if a.tools == "传图/文件" {
				a.setTools("")
			} else {
				a.setTools("传图/文件")
			}
			a.pad.haptic.Selection()
		})
	})
}

func (a *app) primaryButton(editor *ui.TextAreaElement, dark bool, send func()) {
	t := composerStrings(ui.Current())
	draft := func() bool { return a.text.Get() != "" || editor.Composing() }
	mix := ui.AnimateTo(func() float32 {
		if draft() {
			return 1
		}
		return 0
	}, ui.Animation{Duration: 140 * time.Millisecond})
	white := s.Hex("#FFFFFF")
	ui.Box().Role(ui.RoleButton).Label(func() string {
		if draft() {
			return t("send")
		}
		return t("return")
	}).OnClick(send).Style(
		composerTarget(), s.Dynamic(func() s.Attr {
			opacity := float32(1)
			if editor.Composing() {
				opacity = .55
			}
			return s.Of(s.Opacity(opacity), s.Rotate(16*mix.Get()*(1-mix.Get())))
		})).Draw(func(p *ui.Painter, r ui.Rect) {
		amount := mix.Get()
		circle := ui.Rect{X: r.X + 2, Y: r.Y + 2, W: 40, H: 40}
		p.Fill(circle, composerColor(dark, "#4E7BF0", "#3969E9"), 20)
		if dark {
			p.Fill(circle, s.Hex("#5B8BFF").Alpha(amount), 20)
		}
		drawIcon(p, r, "enter", white.Alpha(1-amount))
		drawIcon(p, r, "send", white.Alpha(amount))
	})
}

func composerTarget() s.Attr {
	return s.Of(s.Width(44), s.Height(44), s.NoShrink(true), s.Pressed(s.Scale(.93)), ui.Animate(&ui.Transition{Pose: true, Animation: ui.Animation{Duration: 90 * time.Millisecond}}))
}

func composerButton(label, icon string, fg, bg s.Color, action func()) ui.Element {
	return ui.Box().Role(ui.RoleButton).Label(label).OnClick(action).Style(composerTarget()).Draw(func(p *ui.Painter, r ui.Rect) {
		radius, diameter := float32(20), float32(40)
		if icon == "close" {
			diameter = 32
			radius = 16
		}
		circle := ui.Rect{X: r.X + (r.W-diameter)/2, Y: r.Y + (r.H-diameter)/2, W: diameter, H: diameter}
		if icon == "stop" || icon == "starting" {
			pulse := float32(math.Sin(float64(p.Now().UnixMilli()%1600) * math.Pi / 800))
			p.Fill(r, bg.Alpha(.12+.06*pulse), 22)
			p.RepaintNext()
		}
		p.Fill(circle, bg, radius)
		if icon == "starting" {
			drawIcon(p, r, "mic", fg)
			p.Border(circle, accent.Alpha(.5), 1, 20)
			return
		}
		if icon == "mic" || icon == "mic-off" {
			ring := composerColor(p.Theme().Dark, "#F8FAFC", "#0F172A").Alpha(.16)
			if p.Theme().Dark {
				ring = s.Hex("#F8FAFC").Alpha(.18)
			}
			if icon == "mic-off" {
				ring = fg
			}
			p.Border(circle, ring, 1, 20)
		}
		drawIcon(p, r, icon, fg)
	})
}

func (a *app) micButtons(dark bool) {
	t := composerStrings(ui.Current())
	type micState struct {
		voiceView
		blocked bool
	}
	watch(a, func() micState {
		return micState{a.voiceControls(), a.micBlockedText() != ""}
	}, func() {
		state := a.voiceControls()
		red := composerColor(dark, "#FB7185", "#DC2626")
		white := s.Hex("#FFFFFF")
		ink := composerColor(dark, "#F1F5F9", "#0F172A")
		cancel := func() {
			if a.voiceControls().recording || a.starting {
				a.stopVoice("cancel")
				return
			}
			a.pad.send(command{Type: "dictation", Action: "cancel"})
		}
		if state.recording || state.cancellable {
			slide := ui.NewAnimated(0, ui.Animation{Duration: 180 * time.Millisecond})
			slide.Set(1)
			composerButton(t("cancel"), "close", red, red.Alpha(.14), cancel).Style(s.Dynamic(func() s.Attr { v := slide.Get(); return s.Of(s.Translate(12*(1-v), 0), s.Scale(.75+.25*v)) }))
		}
		switch {
		case state.recording:
			composerButton(t("stop"), "stop", white, composerColor(dark, "#10B981", "#059669"), func() { a.stopVoice("stop") })
		case state.starting:
			composerButton(t("cancel"), "starting", ink, accent.Alpha(.13), cancel)
		case state.skip:
			composerButton(t("skip"), "skip", white, composerColor(dark, "#818CF8", "#4F46E5"), func() { a.pad.send(command{Type: "dictation", Action: "skip-polish"}); a.pad.haptic.Success() })
		case state.busy:
			composerButton(t("busy"), "loading", ink, ink.Alpha(.08), func() {}).Disabled(true)
		default:
			icon := "mic"
			if a.micBlockedText() != "" {
				icon = "mic-off"
				ink = red
			}
			composerButton(t("voice"), icon, ink, s.Transparent, func() {
				if a.muted {
					a.setMuted(false)
				}
				a.startVoice()
			})
		}
	})
}

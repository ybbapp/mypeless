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

const (
	voiceHoldDelay              = 260 * time.Millisecond
	voiceCancelDragMin          = float32(56)
	defaultKeyboardBlurDebounce = 120 * time.Millisecond
)

var voiceWaveWeights = [5]float32{0.45, 0.85, 1.0, 0.78, 0.42}

type composerLayout struct {
	height         float32
	cardRadius     float32
	btnRadius      float32
	sideSize       float32
	gap            float32
	voicePad       float32
	voiceRowH      float32
	kbdPadTop      float32
	kbdPadRight    float32
	kbdPadBottom   float32
	kbdPadLeft     float32
	kbdRowH        float32
	kbdMarginLeft  float32
	kbdMarginRight float32
	kbdMarginBot   float32
}

func composerMetrics(sz ui.Size) composerLayout {
	if sz.Height > 0 && sz.Height < 480 {
		return composerLayout{
			height:         80,
			cardRadius:     20,
			btnRadius:      14,
			sideSize:       40,
			gap:            6,
			voicePad:       6,
			voiceRowH:      68,
			kbdPadTop:      8,
			kbdPadRight:    10,
			kbdPadBottom:   6,
			kbdPadLeft:     14,
			kbdRowH:        40,
			kbdMarginLeft:  -6,
			kbdMarginRight: -2,
			kbdMarginBot:   -2,
		}
	}
	if sz.Width > 0 && sz.Width <= 350 {
		return composerLayout{
			height:         90,
			cardRadius:     26,
			btnRadius:      18,
			sideSize:       40,
			gap:            6,
			voicePad:       8,
			voiceRowH:      74,
			kbdPadTop:      12,
			kbdPadRight:    8,
			kbdPadBottom:   8,
			kbdPadLeft:     12,
			kbdRowH:        44,
			kbdMarginLeft:  -6,
			kbdMarginRight: -2,
			kbdMarginBot:   -2,
		}
	}
	return composerLayout{
		height:         94,
		cardRadius:     26,
		btnRadius:      16,
		sideSize:       44,
		gap:            8,
		voicePad:       10,
		voiceRowH:      74,
		kbdPadTop:      14,
		kbdPadRight:    10,
		kbdPadBottom:   10,
		kbdPadLeft:     16,
		kbdRowH:        44,
		kbdMarginLeft:  -8,
		kbdMarginRight: -2,
		kbdMarginBot:   -2,
	}
}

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

func (a *app) composerModeValue() string {
	if a.composerMode == nil {
		return "voice"
	}
	if mode := a.composerMode.Get(); mode == "keyboard" {
		return "keyboard"
	}
	return "voice"
}

func (a *app) composerModePeek() string {
	if a.composerMode == nil {
		return "voice"
	}
	if a.composerMode.Peek() == "keyboard" {
		return "keyboard"
	}
	return "voice"
}

func (a *app) keyboardActive() bool {
	return (a.keyboardOpen != nil && a.keyboardOpen.Peek()) || a.composerModePeek() == "keyboard"
}

func (a *app) touchActivity() {
	if a.now != nil {
		a.lastActivity = a.now()
		return
	}
	a.lastActivity = time.Now()
}

func (a *app) cancelPendingBlurDismiss() {
	if a.blurDismissCancel != nil {
		a.blurDismissCancel()
		a.blurDismissCancel = nil
	}
}

func (a *app) blurAfterFn(fallback func(time.Duration, func()) func()) func(time.Duration, func()) func() {
	if fallback != nil {
		return fallback
	}
	if a.after != nil {
		return a.after
	}
	if a.window != nil {
		return func(d time.Duration, fn func()) func() {
			t := time.AfterFunc(d, func() {
				if a.window != nil {
					a.window.Update(fn)
				}
			})
			return func() { t.Stop() }
		}
	}
	return nil
}

func (a *app) scheduleBlurDismiss(after func(time.Duration, func()) func(), editor *ui.TextAreaElement, focus *ui.Signal[bool]) {
	a.cancelPendingBlurDismiss()
	delay := a.keyboardBlurDebounce
	schedule := a.blurAfterFn(after)
	finish := func() {
		if editor != nil {
			if a.editor != editor || (focus != nil && focus.Peek()) {
				return
			}
		} else if !a.windowBlurred && a.editor != nil && a.editor.Focused() {
			return
		}
		if a.keyboardActive() {
			a.dismissKeyboard()
		}
	}
	if delay <= 0 || schedule == nil {
		finish()
		return
	}
	a.blurDismissCancel = schedule(delay, func() {
		a.blurDismissCancel = nil
		finish()
	})
}

func (a *app) handleWindowBlur() {
	if !a.keyboardActive() || a.isBuiltinKeyboardActive() {
		return
	}
	a.windowBlurred = true
	a.scheduleBlurDismiss(nil, nil, nil)
}

func (a *app) handleWindowFocus() {
	a.windowBlurred = false
	a.cancelPendingBlurDismiss()
}

func (a *app) bindKeyboardFocus(ctx *ui.Context, editor *ui.TextAreaElement, focus *ui.Signal[bool]) {
	ui.Watch(focus.Get, func(open, wasOpen bool) {
		if a.editor != editor {
			return
		}
		if a.activeKeyboardSourcePeek() == keyboardSourceBuiltin {
			return
		}
		if open {
			a.windowBlurred = false
			a.cancelPendingBlurDismiss()
			a.keyboardOpen.Set(true)
			a.lastActivity = ctx.Now()
			return
		}
		if wasOpen && a.composerModePeek() == "keyboard" {
			if a.keyboardBlurDebounce > 0 {
				a.scheduleBlurDismiss(ctx.After, editor, focus)
				return
			}
			a.keyboardOpen.Set(false)
			a.dismissKeyboard()
			return
		}
		a.cancelPendingBlurDismiss()
		a.keyboardOpen.Set(false)
	})
	ui.Watch(a.keyboardOpen.Get, func(open, _ bool) {
		if !open && a.editor == editor {
			focus.Set(false)
		}
	})
	ui.OnCleanup(func() {
		if a.editor == editor {
			a.cancelPendingBlurDismiss()
			a.editor = nil
			if a.activeKeyboardSourcePeek() == keyboardSourceBuiltin {
				return
			}
			if a.keyboardOpen.Peek() || a.composerModePeek() == "keyboard" {
				a.dismissKeyboard()
			}
		}
	})
}

func (a *app) setComposerMode(mode string, focusInput bool) {
	if mode != "keyboard" {
		mode = "voice"
	}
	a.closeHostMenu()
	a.setTools("")
	if mode == "voice" {
		a.pendingKeyboardFocus = false
		a.dismissKeyboard()
		if a.composerMode != nil {
			a.composerMode.Set("voice")
		}
		return
	}
	a.openKeyboardWithSource(a.defaultKeyboardSource(), focusInput)
}

func (a *app) dismissKeyboard() {
	a.cancelPendingBlurDismiss()
	a.windowBlurred = false
	wasActive := a.keyboardActive()
	a.pendingKeyboardFocus = false
	a.hideBuiltinKeyboardNative()
	a.keyboardOpen.Set(false)
	a.closeHostMenu()
	a.setTools("")
	if a.composerMode != nil && a.composerMode.Peek() != "voice" {
		a.composerMode.Set("voice")
	}
	if wasActive {
		a.touchActivity()
	}
}

func (a *app) keyboardToggleButton() ui.Element {
	ctx := ui.Current()
	t := composerStrings(ctx)
	kbdBtn := ui.Box().KeepFocus().Role(ui.RoleButton).Label(t("show")).OnClick(func() {
		a.lastActivity = ctx.Now()
		a.pad.haptic.Selection()
		a.setComposerMode("keyboard", true)
	}).Style(
		s.Height(34), s.Grow(1), s.Basis(0), s.MinWidth(34),
		s.Background(s.Palette.Surface), s.Radius(10),
		s.Align(s.Center), s.Justify(s.Center),
		s.Pressed(s.Scale(.94)),
		ui.Animate(&ui.Transition{Pose: true, Animation: ui.Animation{Duration: 90 * time.Millisecond}}),
	).Draw(func(p *ui.Painter, r ui.Rect) {
		dark := p.Theme().Dark
		drawIcon(p, r, "keyboard", s.Palette.Text)
		if a.text.Peek() != "" {
			dotColor := composerColor(dark, "#5B8BFF", "#3969E9")
			cx := r.X + r.W/2 + 9
			cy := r.Y + r.H/2 - 6
			p.FillPath(new(ui.Path).Circle(cx, cy, 5), s.Palette.Surface)
			p.FillPath(new(ui.Path).Circle(cx, cy, 3.5), dotColor)
		}
	})
	ui.Watch(func() bool { return a.text.Get() != "" }, func(_, _ bool) { kbdBtn.Repaint() })
	return kbdBtn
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
	if a.composerModeValue() != "keyboard" && !a.keyboardOpen.Get() {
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
	if len(mods) == 0 || a.editor == nil || a.editor.Composing() {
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
	a.touchActivity()
	if a.isComposingInput() {
		return
	}
	if a.isMirrorEditing() {
		if a.mirror.dirty || a.mirror.debounceCancel != nil {
			a.flushInputMirrorEdit()
		}
		if a.pad.send(command{Type: "key", Key: "enter", Modifiers: a.activeModifiers()}) {
			a.consumeOnceModifiers()
			a.pad.haptic.Success()
		}
		return
	}
	if a.isBuiltinKeyboardActive() {
		if a.pad.send(command{Type: "key", Key: "enter", Modifiers: a.activeModifiers()}) {
			a.noteSecureFieldSubmit()
			a.consumeOnceModifiers()
			a.pad.haptic.Success()
		}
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
		a.closeHostMenu()
		a.setTools("")
	})
	ui.Column().Style(s.Width(s.Fill), s.NoShrink(true), s.Dynamic(func() s.Attr {
		m := composerMetrics(size.Get())
		if a.composerModeValue() == "keyboard" {
			return s.Of(s.MinHeight(m.height), s.Padding(m.kbdPadTop, m.kbdPadRight, m.kbdPadBottom, m.kbdPadLeft))
		}
		return s.Of(s.Height(m.height), s.MinHeight(m.height), s.Padding(m.voicePad), s.Justify(s.Center))
	})).Children(func() {
		// Hit-test the card's empty margins behind the deck, never its parent.
		ui.Box().KeepFocus().OnClick(func() { a.lastActivity = ctx.Now() }).Style(s.Position(s.Absolute), s.Top(0), s.Bottom(0), s.Left(0), s.Right(0), s.BorderWidth(1), s.Dynamic(func() s.Attr {
			dark := ctx.Theme().Dark
			m := composerMetrics(size.Get())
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
			return s.Of(s.Radius(m.cardRadius), s.Background(composerColor(dark, "#181C24", "#FFFFFF")), s.BorderColor(border), s.Shadow(shadow))
		}))
		ui.DynamicOn(a.composerModeValue, func(mode string) {
			if mode == "keyboard" {
				a.keyboardDeck(send, size, insets)
			} else {
				a.voiceDeck(size)
			}
		})
	})
}

func (a *app) voiceDeck(size ui.Reader[ui.Size]) {
	ctx := ui.Current()
	t := composerStrings(ctx)
	cancelArmedSig := ui.NewSignal(false)
	var (
		pressing     bool
		holding      bool
		cancelArmed  bool
		pressStarted bool
		pressTapOnly bool
		pointerUsed  bool
		startY       float32
		holdCancel   func()
	)
	stopHoldTimer := func() {
		if holdCancel != nil {
			holdCancel()
			holdCancel = nil
		}
	}
	ui.OnCleanup(stopHoldTimer)

	cancelVoice := func() {
		if a.voiceControls().recording || a.starting {
			a.stopVoice("cancel")
		} else {
			a.pad.send(command{Type: "dictation", Action: "cancel"})
		}
		a.pad.haptic.Light()
	}

	voiceStateLabel := func() string {
		a.revision.Get()
		if cancelArmedSig.Get() {
			return t("releaseCancel")
		}
		state := a.voiceControls()
		switch {
		case state.recording:
			return t("stop")
		case state.starting:
			return t("starting")
		case state.skip:
			return t("skip")
		case state.busy:
			if a.caption.Phase == "injecting" {
				return t("inserting")
			}
			return t("transcribing")
		case a.muted:
			return t("mutedTap")
		case !a.hasControl():
			return t("blockedControl")
		case a.window != nil && !a.micLive && a.connected && !a.reconnecting:
			return t("blockedMic")
		default:
			return t("talk")
		}
	}

	ui.Row().KeepFocus().Style(s.Width(s.Fill), s.Align(s.Center), s.Dynamic(func() s.Attr {
		m := composerMetrics(size.Get())
		return s.Of(s.Height(m.voiceRowH), s.Gap(m.gap))
	})).Children(func() {
		// Show soft-red Cancel only during active/cancellable voice states; idle voice button fills 100%.
		watch(a, func() bool {
			state := a.voiceControls()
			return state.recording || state.starting || state.cancellable
		}, func() {
			state := a.voiceControls()
			if !(state.recording || state.starting || state.cancellable) {
				return
			}
			slide := ui.NewAnimated(0, ui.Animation{Duration: 150 * time.Millisecond})
			slide.Set(1)
			ui.Box().KeepFocus().Role(ui.RoleButton).Label(t("cancel")).OnClick(func() {
				a.lastActivity = ctx.Now()
				cancelVoice()
			}).Style(
				s.NoShrink(true),
				s.Pressed(s.Scale(.92)),
				ui.Animate(&ui.Transition{Pose: true, Animation: ui.Animation{Duration: 90 * time.Millisecond}}),
				s.Dynamic(func() s.Attr {
					m := composerMetrics(size.Get())
					v := slide.Get()
					return s.Of(s.Width(m.sideSize), s.Height(m.sideSize), s.Translate(-8*(1-v), 0), s.Scale(.78+.22*v))
				}),
			).Draw(func(p *ui.Painter, r ui.Rect) {
				dark := p.Theme().Dark
				red := composerColor(dark, "#FB7185", "#DC2626")
				p.Fill(r, red.Alpha(.14), r.W/2)
				drawIcon(p, r, "close", red)
			})
		})

		// Center slot: primary voice control (tap <260ms toggle, hold >=260ms PTT, drag up >=56dp cancel).
		// Shares 73% width with the big Enter button in idle state; fills remaining width during active voice.
		centerBtn := ui.Box().KeepFocus().Role(ui.RoleButton).Label(voiceStateLabel).OnPointer(func(e ui.PointerEvent) {
			a.lastActivity = ctx.Now()
			if e.Kind == ui.PointerPress {
				a.closeHostMenu()
			}
			switch e.Kind {
			case ui.PointerPress:
				pointerUsed = true
				stopHoldTimer()
				state := a.voiceControls()
				if state.busy && !state.skip && !state.recording && !state.starting {
					pressing = false
					return
				}
				pressing = true
				holding = false
				cancelArmed = false
				pressStarted = false
				pressTapOnly = state.recording || state.starting || state.skip
				cancelArmedSig.Set(false)
				startY = e.Window.Y
				if !pressTapOnly {
					holdCancel = ctx.After(voiceHoldDelay, func() {
						holdCancel = nil
						if !pressing || holding {
							return
						}
						holding = true
						if a.muted {
							a.setMuted(false)
						}
						a.startVoice()
						pressStarted = a.pendingStart || a.starting || a.voiceControls().recording
					})
				}
			case ui.PointerMove:
				if !pressing || !holding {
					return
				}
				armed := startY-e.Window.Y >= voiceCancelDragMin
				if armed != cancelArmed {
					cancelArmed = armed
					cancelArmedSig.Set(armed)
					if armed {
						a.pad.haptic.Selection()
					}
				}
			case ui.PointerRelease:
				stopHoldTimer()
				if !pressing {
					return
				}
				wasHolding := holding
				wasArmed := cancelArmed
				wasStarted := pressStarted
				wasTapOnly := pressTapOnly
				pressing = false
				holding = false
				cancelArmed = false
				pressStarted = false
				pressTapOnly = false
				cancelArmedSig.Set(false)

				if wasTapOnly {
					state := a.voiceControls()
					switch {
					case state.recording:
						a.stopVoice("stop")
					case state.starting:
						cancelVoice()
					case state.skip:
						a.pad.send(command{Type: "dictation", Action: "skip-polish"})
						a.pad.haptic.Success()
					}
					return
				}
				if !wasHolding {
					if a.muted {
						a.setMuted(false)
					}
					a.startVoice()
					return
				}
				if wasArmed {
					cancelVoice()
				} else if wasStarted || a.voiceControls().recording || a.starting {
					a.stopVoice("stop")
				}
			case ui.PointerCancel:
				stopHoldTimer()
				wasHolding := holding
				wasStarted := pressStarted
				pressing = false
				holding = false
				cancelArmed = false
				pressStarted = false
				pressTapOnly = false
				cancelArmedSig.Set(false)
				if wasHolding && (wasStarted || a.voiceControls().recording || a.starting) {
					cancelVoice()
				}
			}
		}).OnClick(func() {
			if pointerUsed {
				pointerUsed = false
				return
			}
			a.lastActivity = ctx.Now()
			state := a.voiceControls()
			switch {
			case state.recording:
				a.stopVoice("stop")
			case state.starting:
				cancelVoice()
			case state.skip:
				a.pad.send(command{Type: "dictation", Action: "skip-polish"})
				a.pad.haptic.Success()
			case state.busy:
				return
			default:
				if a.muted {
					a.setMuted(false)
				}
				a.startVoice()
			}
		}).Style(
			s.Grow(73), s.Basis(0), s.Height(s.Fill),
			s.Pressed(s.Scale(.975)),
			ui.Animate(&ui.Transition{Pose: true, Animation: ui.Animation{Duration: 90 * time.Millisecond}}),
		).Draw(func(p *ui.Painter, r ui.Rect) {
			dark := p.Theme().Dark
			m := composerMetrics(size.Get())
			radius := m.btnRadius
			state := a.voiceControls()
			armed := cancelArmedSig.Peek()

			btnBg := composerColor(dark, "#242B3A", "#EEF2F7")
			btnBorder := composerColor(dark, "#F8FAFC", "#0F172A").Alpha(.08)
			if !dark {
				btnBorder = s.Hex("#0F172A").Alpha(.07)
			}
			btnFg := composerColor(dark, "#F1F5F9", "#0F172A")
			red := composerColor(dark, "#FB7185", "#DC2626")
			white := s.Hex("#FFFFFF")

			var iconKind, text string
			showWave := false
			showStopSquare := false
			drawBorder := true

			switch {
			case armed:
				btnBg = composerColor(dark, "#E11D48", "#DC2626")
				btnFg = white
				drawBorder = false
				iconKind = "close"
				text = t("releaseCancel")
			case state.starting:
				btnBg = composerColor(dark, "#0284C7", "#0369A1")
				btnFg = white
				drawBorder = false
				iconKind = "loading"
				text = t("starting")
				nowSec := float64(p.Now().UnixMilli()%60000) / 1000.0
				pulse := float32(0.14 + 0.14*(0.5+0.5*math.Sin(nowSec*5.0)))
				p.Fill(ui.Rect{X: r.X - 3, Y: r.Y - 3, W: r.W + 6, H: r.H + 6}, btnBg.Alpha(pulse), radius+3)
				p.RepaintNext()
			case state.recording:
				btnBg = composerColor(dark, "#10B981", "#059669")
				btnFg = white
				drawBorder = false
				showStopSquare = true
				showWave = true
				text = t("listening")
				// Soft live halo matching the design spec.
				p.Fill(ui.Rect{X: r.X - 3, Y: r.Y - 3, W: r.W + 6, H: r.H + 6}, btnBg.Alpha(.20), radius+3)
			case state.skip:
				btnBg = composerColor(dark, "#818CF8", "#4F46E5")
				btnFg = white
				drawBorder = false
				iconKind = "skip"
				text = t("skip")
			case state.busy:
				iconKind = "loading"
				if a.caption.Phase == "injecting" {
					text = t("inserting")
				} else {
					text = t("transcribing")
				}
			case a.muted:
				btnBg = red.Alpha(.14)
				btnBorder = red.Alpha(.28)
				btnFg = red
				iconKind = "mic-off"
				text = t("mutedTap")
			case !a.hasControl():
				btnBorder = red.Alpha(.38)
				btnFg = red
				iconKind = "mic-off"
				text = t("blockedControl")
			case a.window != nil && !a.micLive && a.connected && !a.reconnecting:
				btnBg = red.Alpha(.12)
				btnBorder = red.Alpha(.28)
				btnFg = red
				iconKind = "mic-off"
				text = t("blockedMic")
			default:
				iconKind = "mic"
				text = t("talk")
			}

			p.Fill(r, btnBg, radius)
			if drawBorder {
				p.Border(r, btnBorder, 1, radius)
			}

			font := s.Of(s.FontSize(15), s.FontWeight(s.Semibold), s.MaxLines(1))
			padReserve := float32(40)
			if showWave {
				padReserve = 56
			}
			layout := ctx.ShapeText(text, font, max(24, r.W-padReserve))
			const iconSize = float32(20)
			const gap = float32(8)
			waveW := float32(0)
			if showWave {
				waveW = 5*3 + 4*3 + gap
			}
			leadW := iconSize
			if showStopSquare {
				leadW = 12
			}
			totalW := leadW + gap + waveW + layout.Width
			x := r.X + (r.W-totalW)/2
			cy := r.Y + r.H/2

			if showStopSquare {
				p.Fill(ui.Rect{X: x, Y: cy - 6, W: 12, H: 12}, btnFg, 3)
				x += 12 + gap
			} else if iconKind != "" {
				drawIcon(p, ui.Rect{X: x, Y: cy - iconSize/2, W: iconSize, H: iconSize}, iconKind, btnFg)
				x += iconSize + gap
			}

			if showWave {
				level := float32(0)
				if a.voiceLevel != nil {
					level = a.voiceLevel.Peek()
				}
				nowSec := float64(p.Now().UnixMilli()%60000) / 1000.0
				for i, w := range voiceWaveWeights {
					amp := float32(0)
					if level > 0.01 {
						shimmer := float32(0.8 + 0.2*math.Sin(nowSec*8.0+float64(i)*1.1))
						amp = min(1, level*w*shimmer)
					} else {
						amp = float32(0.24+0.62*math.Abs(math.Sin(nowSec*4.2+float64(i)*0.78))) * w
					}
					bh := 5 + amp*15
					p.Fill(ui.Rect{X: x + float32(i)*6, Y: cy - bh/2, W: 3, H: bh}, btnFg, 1.5)
				}
				x += waveW
				p.RepaintNext()
			}

			p.Text(layout, x, cy-layout.Height/2, btnFg)
		})
		ui.Watch(a.revision.Get, func(_, _ int) { centerBtn.Repaint() })
		ui.Watch(cancelArmedSig.Get, func(_, _ bool) { centerBtn.Repaint() })
		if a.voiceLevel != nil {
			ui.Watch(a.voiceLevel.Get, func(_, _ float32) { centerBtn.Repaint() })
		}

		// Right slot: dedicated large Enter key (~27% width, full bottom-bar height) in idle state only.
		// Hidden during recording/starting/cancellable voice states to prevent accidental Enter presses.
		watch(a, func() bool {
			state := a.voiceControls()
			return state.recording || state.starting || state.cancellable
		}, func() {
			state := a.voiceControls()
			if state.recording || state.starting || state.cancellable {
				return
			}
			var (
				pressing    bool
				longPressed bool
				pointerUsed bool
				holdCancel  func()
			)
			stopEnterHold := func() {
				if holdCancel != nil {
					holdCancel()
					holdCancel = nil
				}
			}
			ui.OnCleanup(stopEnterHold)
			sendEnter := func() {
				a.closeHostMenu()
				if a.pad.send(command{Type: "key", Key: "enter", Modifiers: a.activeModifiers()}) {
					a.consumeOnceModifiers()
				}
				a.pad.haptic.Light()
			}
			enterBtn := ui.Box().KeepFocus().Role(ui.RoleButton).Label(t("return")).OnPointer(func(e ui.PointerEvent) {
				a.lastActivity = ctx.Now()
				switch e.Kind {
				case ui.PointerPress:
					pointerUsed = true
					a.closeHostMenu()
					stopEnterHold()
					pressing = true
					longPressed = false
					holdCancel = ctx.After(toolbarHoldDelay, func() {
						holdCancel = nil
						if !pressing {
							return
						}
						longPressed = true
						if a.tools == "回车" {
							a.setTools("")
						} else {
							a.setTools("回车")
						}
						a.pad.haptic.Medium()
					})
				case ui.PointerRelease:
					stopEnterHold()
					if !pressing {
						return
					}
					wasLong := longPressed
					pressing = false
					longPressed = false
					if !wasLong {
						sendEnter()
					}
				case ui.PointerCancel:
					stopEnterHold()
					pressing = false
					longPressed = false
				}
			}).OnClick(func() {
				if pointerUsed {
					pointerUsed = false
					return
				}
				a.lastActivity = ctx.Now()
				sendEnter()
			}).Style(
				s.Grow(27), s.Basis(0), s.Height(s.Fill),
				s.Pressed(s.Scale(.95)),
				ui.Animate(&ui.Transition{Pose: true, Animation: ui.Animation{Duration: 90 * time.Millisecond}}),
			).Draw(func(p *ui.Painter, r ui.Rect) {
				dark := p.Theme().Dark
				m := composerMetrics(size.Get())
				radius := m.btnRadius
				active := a.tools == "回车"
				bg := composerColor(dark, "#2A3346", "#E6ECF5")
				fg := composerColor(dark, "#F1F5F9", "#0F172A")
				border := composerColor(dark, "#F8FAFC", "#0F172A").Alpha(.09)
				if !dark {
					border = s.Hex("#0F172A").Alpha(.08)
				}
				if active {
					bg = accent
					fg = s.Hex("#FFFFFF")
				}
				p.Fill(r, bg, radius)
				if !active {
					p.Border(r, border, 1, radius)
				}
				drawIcon(p, r, "enter-lg", fg)
				if !active {
					dot := composerColor(dark, "#94A3B8", "#64748B").Alpha(.42)
					p.FillPath(new(ui.Path).Circle(r.X+r.W-11, r.Y+r.H-11, 2.2), dot)
				}
			})
			ui.Watch(a.toolsSig.Get, func(_, _ string) { enterBtn.Repaint() })
		})
	})
}

func (a *app) keyboardDeck(send func(), size ui.Reader[ui.Size], insets ui.Reader[ui.Insets]) {
	ctx := ui.Current()
	t := composerStrings(ctx)
	a.inputMirrorKeyboardBar()
	editor := ui.TextAreaBase(a.text).Lines(1, 4).Placeholder(func() string {
		if mods := a.modifierHint(); mods != "" {
			return t("armed", mods)
		}
		return t("hint")
	})
	a.editor = editor
	// DynamicOn mounts the incoming fullscreen view before disposing the
	// outgoing one. Each editor needs its own focus binding during that swap.
	wantFocus := a.pendingKeyboardFocus
	a.pendingKeyboardFocus = false
	focus := ui.NewSignal(wantFocus)
	if a.isMirrorEditing() && a.mirror.hasSelection {
		start, end := clampRuneSelection(a.text.Peek(), a.mirror.state.SelStart, a.mirror.state.SelEnd)
		editor.SetTextSelection(start, end)
	} else if wantFocus {
		end := utf8.RuneCountInString(a.text.Peek())
		editor.SetTextSelection(end, end)
	}
	a.bindKeyboardFocus(ctx, editor, focus)
	pasting := false
	previous := a.text.Peek()
	ui.Watch(a.text.Get, func(text, _ string) {
		previous = text
		a.lastActivity = ctx.Now()
	})
	editor.OnChange(func() {
		a.lastActivity = ctx.Now()
		if !pasting {
			a.shortcut(previous)
		}
		a.onMirrorEditorChange(editor)
	}).OnPaste(func(string) bool {
		a.lastActivity = ctx.Now()
		return false
	}).OnSubmit(func() {
		a.lastActivity = ctx.Now()
		send()
	}).OnTextKey(func(key ui.TextKey) bool {
		a.lastActivity = ctx.Now()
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
		a.lastActivity = ctx.Now()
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
	ui.Row().Style(s.AlignSelf(s.Stretch), s.Align(s.Center), s.Dynamic(func() s.Attr {
		m := composerMetrics(size.Get())
		return s.Of(s.Margin(0, m.kbdMarginRight, m.kbdMarginBot, m.kbdMarginLeft), s.Height(m.kbdRowH))
	})).Children(func() {
		ui.Box().KeepFocus().Role(ui.RoleButton).Label(func() string {
			if a.keyboardOpen.Get() {
				return t("hide")
			}
			return t("show")
		}).OnClick(func() {
			a.lastActivity = ctx.Now()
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
}

func (a *app) attachmentButton(ink s.Color) {
	t := composerStrings(ui.Current())
	type kbdAttachState struct {
		transferring bool
		toolOpen     bool
	}
	ui.DynamicOn(func() kbdAttachState {
		a.revision.Get()
		toolOpen := a.toolsSig != nil && a.toolsSig.Get() == "传图/文件"
		return kbdAttachState{
			transferring: a.stopTransfer != nil,
			toolOpen:     toolOpen,
		}
	}, func(st kbdAttachState) {
		if st.transferring {
			composerButton(t("cancelFile"), "close", accent, accent.Alpha(.14), func() {
				a.cancelAllTransfers()
				a.refresh()
			})
			return
		}
		fg, bg := ink, s.Transparent
		if st.toolOpen {
			fg, bg = accent, accent.Alpha(.14)
		}
		composerButton(t("attach"), "paperclip", fg, bg, func() {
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
			composerButton(t("switchVoice"), "mic", ink, s.Transparent, func() {
				a.pad.haptic.Selection()
				a.setComposerMode("voice", false)
			})
		}
	})
}

package overlay

import (
	"context"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
)

// NewCapsuleView builds the reactive MyGo UI view for the floating Capsule.
func NewCapsuleView(ctrl domain.Controller, tr *i18n.Translator) func() {
	tr = translatorOrDefault(tr)

	return func() {
		c := ui.Current()
		configureOverlayThemes(c)

		snapSig := subscribeSnapshots(c, ctrl)

		ui.Watch(func() domain.Theme {
			return snapSig.Get().Settings.Theme
		}, func(theme, _ domain.Theme) {
			applyOverlayTheme(c, theme)
		})

		lang := func() domain.Language {
			return snapSig.Get().Settings.Language
		}

		isHidden := func() bool {
			s := snapSig.Get()
			return s.Capsule.Phase == domain.CapsuleIdle && s.Settings.HideCapsuleWhenIdle
		}

		cancelRecording := func() {
			go func() {
				_ = ctrl.CancelRecording(context.Background())
			}()
		}

		startRecording := func() {
			go func() {
				_ = ctrl.StartRecording(context.Background(), domain.HotkeyPTT)
			}()
		}

		// Root transparent canvas centering the pill with room for its drop shadow.
		ui.Column().
			Style(
				style.Width(style.Fill),
				style.Height(style.Fill),
				style.Align(style.Center),
				style.Justify(style.Center),
				style.Padding(10),
			).
			Children(func() {
				ui.Row().
					Label("Capsule").
					Hidden(isHidden).
					Style(style.Dynamic(func() style.Attr {
						phase := snapSig.Get().Capsule.Phase
						bg, border := capsuleSurfaceColors(phase)
						h := float32(42)
						px := float32(14)
						if phase == domain.CapsuleIdle {
							h = 36
							px = 12
						}
						return style.Of(
							style.Height(h),
							style.Padding(0, px),
							style.Gap(10),
							style.Align(style.Center),
							style.Justify(style.Center),
							style.Radius(h/2),
							style.Background(bg),
							style.BorderWidth(1),
							style.BorderColor(border),
							style.Shadow(style.BoxShadow{X: 0, Y: 4, Blur: 14, Spread: 0, Color: colorShadow}),
							style.NoShrink(true),
						)
					})).
					Children(func() {
						ui.DynamicOn(func() domain.CapsulePhase {
							return snapSig.Get().Capsule.Phase
						}, func(phase domain.CapsulePhase) {
							switch phase {
							case domain.CapsuleIdle:
								renderCapsuleIdle(tr, snapSig, lang, startRecording)
							case domain.CapsuleListening:
								renderCapsuleListening(tr, snapSig, lang, cancelRecording)
							case domain.CapsuleTranscribing:
								renderCapsuleProcessing(tr, lang, "capsule.transcribing", "capsule.cancelProcessing", false, cancelRecording)
							case domain.CapsulePolishing:
								renderCapsuleProcessing(tr, lang, "capsule.polishing", "capsule.cancelPolishing", true, cancelRecording)
							case domain.CapsuleInjecting:
								renderCapsuleStatus(tr, lang, "capsule.injecting", iconKind(0), false, style.Palette.Accent)
							case domain.CapsuleSuccess:
								renderCapsuleSuccess(tr, snapSig, lang)
							case domain.CapsuleError:
								renderCapsuleError(tr, snapSig, lang)
							case domain.CapsuleCancelled:
								renderCapsuleCancelled(tr, lang)
							default:
								renderCapsuleIdle(tr, snapSig, lang, startRecording)
							}
						})
					})
			})
	}
}

func capsuleSurfaceColors(phase domain.CapsulePhase) (bg, border style.Color) {
	switch phase {
	case domain.CapsuleError:
		return colorPillErrorBg, colorPillErrorBdr
	case domain.CapsuleSuccess:
		return colorPillSuccBg, colorPillSuccBdr
	case domain.CapsuleCancelled:
		return colorPillCancelBg, colorPillCancelBdr
	default:
		return colorPillBg, colorPillBorder
	}
}

func renderCapsuleIdle(
	tr *i18n.Translator,
	snapSig *ui.Signal[domain.AppSnapshot],
	lang func() domain.Language,
	onStart func(),
) {
	ui.ButtonBase().
		Label(func() string { return tr.T(lang(), "capsule.idle") }).
		OnClick(onStart).
		Style(
			style.Direction(style.Horizontal),
			style.Align(style.Center),
			style.Gap(8),
			style.Padding(2, 4),
			style.Radius(14),
			style.Hover(style.Background(style.Palette.SurfaceHover)),
		).
		Children(func() {
			drawIcon(iconMic, 14, style.Palette.TextMuted)
			ui.Text(func() string { return tr.T(lang(), "capsule.idle") }).
				Style(
					style.FontSize(12),
					style.FontWeight(style.Medium),
					style.TextColor(style.Palette.TextMuted),
					style.NoWrap(true),
					style.MaxLines(1),
				)
			ui.Box().
				Style(
					style.Padding(2, 6),
					style.Radius(6),
					style.Background(colorChipBg),
					style.BorderWidth(1),
					style.BorderColor(colorChipBorder),
				).
				Children(func() {
					ui.Text(func() string { return formatPrimaryHotkey(snapSig.Get().Settings.Hotkeys) }).
						Style(
							style.FontSize(11),
							style.FontWeight(style.Semibold),
							style.TextColor(style.Palette.Text),
							style.NoWrap(true),
							style.MaxLines(1),
						)
				})
		})
}

func renderCapsuleListening(
	tr *i18n.Translator,
	snapSig *ui.Signal[domain.AppSnapshot],
	lang func() domain.Language,
	onCancel func(),
) {
	modeAccent := func() style.Color {
		return modeAccentColor(snapSig.Get().Capsule.Mode)
	}
	isListening := func() bool {
		return snapSig.Get().Capsule.Phase == domain.CapsuleListening
	}

	PulseDot(modeAccent, isListening)

	WaveformView(
		func() []float32 { return snapSig.Get().Capsule.Levels },
		isListening,
		modeAccent,
	)

	ui.Text(func() string {
		return formatDurationMMSS(snapSig.Get().Capsule.Duration)
	}).
		Label(func() string {
			return tr.T(lang(), "capsule.duration", formatDurationMMSS(snapSig.Get().Capsule.Duration))
		}).
		Style(
			style.FontSize(12),
			style.FontWeight(style.Medium),
			style.FontFeatures("tnum"),
			style.TextColor(style.Palette.Text),
			style.NoWrap(true),
			style.MaxLines(1),
			style.MinWidth(38),
			style.TextAlign(style.End),
		)

	capsuleCancelButton(func() string { return tr.T(lang(), "capsule.cancelRecording") }, onCancel)
}

func renderCapsuleProcessing(
	tr *i18n.Translator,
	lang func() domain.Language,
	labelKey string,
	cancelKey string,
	sparkle bool,
	onCancel func(),
) {
	if sparkle {
		drawIcon(iconSparkle, 14, style.Palette.Accent)
	}
	ActivityDots(style.Palette.Accent)
	ui.Text(func() string { return tr.T(lang(), labelKey) }).
		Style(
			style.FontSize(12.5),
			style.FontWeight(style.Medium),
			style.TextColor(style.Palette.Text),
			style.NoWrap(true),
			style.MaxLines(1),
		)
	capsuleCancelButton(func() string { return tr.T(lang(), cancelKey) }, onCancel)
}

func renderCapsuleStatus(
	tr *i18n.Translator,
	lang func() domain.Language,
	labelKey string,
	_ iconKind,
	_ bool,
	accent style.Color,
) {
	ActivityDots(accent)
	ui.Text(func() string { return tr.T(lang(), labelKey) }).
		Style(
			style.FontSize(12.5),
			style.FontWeight(style.Medium),
			style.TextColor(style.Palette.Text),
			style.NoWrap(true),
			style.MaxLines(1),
		)
}

func renderCapsuleSuccess(
	tr *i18n.Translator,
	snapSig *ui.Signal[domain.AppSnapshot],
	lang func() domain.Language,
) {
	drawIcon(iconCheck, 15, colorPillSuccText)
	ui.Text(func() string {
		s := snapSig.Get()
		return translateMessage(tr, s.Settings.Language, s.Capsule.Message, "capsule.success")
	}).
		Style(
			style.FontSize(12.5),
			style.FontWeight(style.Semibold),
			style.TextColor(colorPillSuccText),
			style.NoWrap(true),
			style.MaxLines(1),
		)
}

func renderCapsuleError(
	tr *i18n.Translator,
	snapSig *ui.Signal[domain.AppSnapshot],
	lang func() domain.Language,
) {
	drawIcon(iconAlert, 15, colorPillErrText)
	ui.Text(func() string {
		s := snapSig.Get()
		return translateMessage(tr, s.Settings.Language, s.Capsule.Message, "capsule.error")
	}).
		Style(
			style.FontSize(12),
			style.FontWeight(style.Medium),
			style.TextColor(colorPillErrText),
			style.NoWrap(true),
			style.MaxLines(1),
			style.MaxWidth(240),
			style.Ellipsis("…"),
		)
}

func renderCapsuleCancelled(tr *i18n.Translator, lang func() domain.Language) {
	drawIcon(iconCancelled, 14, style.Palette.TextMuted)
	ui.Text(func() string { return tr.T(lang(), "capsule.cancelled") }).
		Style(
			style.FontSize(12.5),
			style.FontWeight(style.Medium),
			style.TextColor(style.Palette.TextMuted),
			style.NoWrap(true),
			style.MaxLines(1),
		)
}

func capsuleCancelButton(label func() string, onClick func()) {
	ui.ButtonBase().
		Label(label).
		OnClick(onClick).
		Style(
			style.Width(22),
			style.Height(22),
			style.Radius(11),
			style.Align(style.Center),
			style.Justify(style.Center),
			style.Background(style.Palette.Surface),
			style.Hover(style.Background(style.Palette.SurfaceHover)),
			style.Pressed(style.Background(style.Palette.SurfacePressed)),
			style.NoShrink(true),
		).
		Children(func() {
			drawIcon(iconClose, 10, style.Palette.TextMuted)
		})
}

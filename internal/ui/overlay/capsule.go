package overlay

import (
	"context"
	"strings"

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
			l := snapSig.Get().Settings.Language
			if l == "" {
				return domain.LanguageEnglish
			}
			return l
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

		skipPolish := func() {
			go func() {
				_ = ctrl.SkipPolish(context.Background())
			}()
		}

		cycleLanguage := func() {
			go func() {
				_ = ctrl.CycleSTTLanguage(context.Background())
			}()
		}

		// Transparent root canvas anchored at bottom-center with balanced shadow room
		// so shadows fade naturally without clipping while keeping the window compact.
		ui.Column().
			Style(
				style.Width(style.Fill),
				style.Height(style.Fill),
				style.Align(style.Center),
				style.Justify(style.End),
				style.Padding(12, 20, 22, 20),
			).
			Children(func() {
				ui.Column().
					Label("Capsule").
					Hidden(isHidden).
					Style(style.Dynamic(func() style.Attr {
						cs := snapSig.Get().Capsule
						bg, border := capsuleSurfaceColors(cs)
						expanded := capsuleHasSubtitleArea(cs)

						radius := float32(23)
						if cs.Phase == domain.CapsuleIdle {
							radius = 19
						} else if expanded {
							radius = 20
						}

						attrs := []style.Attr{
							style.Align(style.Stretch),
							style.Radius(radius),
							style.Background(bg),
							style.BorderWidth(1),
							style.BorderColor(border),
							style.Shadow(capsuleElevationShadows),
							style.MaxWidth(480),
							style.NoShrink(true),
						}
						if expanded {
							attrs = append(attrs, style.MinWidth(420))
						}
						return style.Of(attrs...)
					})).
					Children(func() {
						ui.DynamicOn(func() domain.CapsulePhase {
							return snapSig.Get().Capsule.Phase
						}, func(phase domain.CapsulePhase) {
							switch phase {
							case domain.CapsuleIdle:
								renderCapsuleIdle(tr, snapSig, lang, startRecording)
							case domain.CapsuleListening:
								renderCapsuleListening(tr, snapSig, lang, cycleLanguage, cancelRecording)
							case domain.CapsuleTranscribing:
								renderCapsuleTranscribing(tr, snapSig, lang, cancelRecording)
							case domain.CapsulePolishing:
								renderCapsulePolishing(tr, snapSig, lang, skipPolish, cancelRecording)
							case domain.CapsuleInjecting:
								renderCapsuleInjecting(tr, lang)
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

func capsuleSurfaceColors(cs domain.CapsuleState) (bg, border style.Color) {
	switch cs.Phase {
	case domain.CapsuleListening:
		if cs.Mode == domain.HotkeyTranslate {
			return colorPillBg, colorPillTransBdr
		}
		return colorPillBg, colorPillListenBdr
	case domain.CapsulePolishing:
		return colorPillBg, colorPillPolishBdr
	case domain.CapsuleError:
		return colorPillErrorBg, colorPillErrorBdr
	case domain.CapsuleSuccess:
		if classifyCapsuleSuccess(cs.Message) == capsuleSuccessFastPath {
			return colorPillFastBg, colorPillFastBdr
		}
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
			style.Justify(style.Center),
			style.Height(38),
			style.Padding(0, 10, 0, 8),
			style.Gap(8),
			style.Radius(19),
			style.Cursor(style.CursorPointer),
			style.Hover(style.Background(colorChipBg)),
			style.Pressed(style.Background(colorChipHover)),
		).
		Children(func() {
			// Soft accent-tinted circular mic emblem.
			ui.Box().Style(
				style.Width(22),
				style.Height(22),
				style.Radius(11),
				style.Align(style.Center),
				style.Justify(style.Center),
				style.Background(colorIdleMicBg),
				style.NoShrink(true),
			).Children(func() {
				drawIcon(iconMic, 12, colorIdleMicFg)
			})

			ui.Text(func() string { return tr.T(lang(), "capsule.idle") }).
				Style(
					style.FontSize(12),
					style.FontWeight(style.Medium),
					style.TextColor(style.Palette.TextMuted),
					style.NoWrap(true),
					style.MaxLines(1),
				)

			// Tactile macOS keycap badge.
			ui.Box().
				Style(
					style.Padding(2, 7),
					style.Radius(6),
					style.Background(colorKeycapBg),
					style.BorderWidth(1),
					style.BorderColor(colorKeycapBorder),
					style.Shadow(keycapShadow),
					style.NoShrink(true),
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
	onCycleLang func(),
	onCancel func(),
) {
	modeAccent := func() style.Color {
		return modeAccentColor(snapSig.Get().Capsule.Mode)
	}
	modeGrad := func() (style.Color, style.Color) {
		return modeGradientColors(snapSig.Get().Capsule.Mode)
	}
	isListening := func() bool {
		return snapSig.Get().Capsule.Phase == domain.CapsuleListening
	}
	hasPartial := func() bool {
		return strings.TrimSpace(snapSig.Get().Capsule.PartialText) != ""
	}

	// Main control row.
	ui.Row().Style(
		style.Direction(style.Horizontal),
		style.Align(style.Center),
		style.Justify(style.SpaceBetween),
		style.Height(46),
		style.Padding(0, 10, 0, 13),
		style.Gap(8),
	).Children(func() {
		// Left cluster: pulse dot + spectrum waveform + tabular timer.
		ui.Row().Style(
			style.Direction(style.Horizontal),
			style.Align(style.Center),
			style.Gap(8),
			style.NoShrink(true),
		).Children(func() {
			PulseDot(modeAccent, isListening)

			WaveformView(
				func() []float32 { return snapSig.Get().Capsule.Levels },
				isListening,
				modeGrad,
			)

			ui.Text(func() string {
				return formatDurationMMSS(snapSig.Get().Capsule.Duration)
			}).
				Label(func() string {
					return tr.T(lang(), "capsule.duration", formatDurationMMSS(snapSig.Get().Capsule.Duration))
				}).
				Style(
					style.FontSize(12),
					style.FontWeight(style.Semibold),
					style.FontFeatures("tnum"),
					style.TextColor(style.Palette.Text),
					style.NoWrap(true),
					style.MaxLines(1),
					style.MinWidth(38),
					style.TextAlign(style.End),
				)
		})

		// Subtle hairline separator.
		ui.Box().Style(
			style.Width(1),
			style.Height(16),
			style.Background(colorDivider),
			style.NoShrink(true),
		)

		// Right cluster: quick language chip + enterprise route pill + cancel button.
		ui.Row().Style(
			style.Direction(style.Horizontal),
			style.Align(style.Center),
			style.Gap(6),
			style.NoShrink(true),
		).Children(func() {
			capsuleLanguageButton(tr, snapSig, lang, onCycleLang)
			capsuleRoutePill(tr, snapSig, lang)
			capsuleCancelButton(func() string { return tr.T(lang(), "capsule.cancelRecording") }, onCancel)
		})
	})

	// Smooth live streaming subtitle area when STT emits partial transcripts.
	ui.Show(hasPartial, func() {
		renderCapsuleTranscriptPane(
			func() string { return tr.T(lang(), "capsule.liveTranscript") },
			colorLiveTagBg,
			colorLiveTagText,
			func() string { return formatTrailingTranscript(snapSig.Get().Capsule.PartialText, 165) },
			style.Palette.Text,
			3,
		)
	})
}

func renderCapsuleTranscribing(
	tr *i18n.Translator,
	snapSig *ui.Signal[domain.AppSnapshot],
	lang func() domain.Language,
	onCancel func(),
) {
	hasPartial := func() bool {
		return strings.TrimSpace(snapSig.Get().Capsule.PartialText) != ""
	}

	ui.Row().Style(
		style.Direction(style.Horizontal),
		style.Align(style.Center),
		style.Justify(style.SpaceBetween),
		style.Height(46),
		style.Padding(0, 10, 0, 14),
		style.Gap(10),
	).Children(func() {
		ui.Row().Style(
			style.Direction(style.Horizontal),
			style.Align(style.Center),
			style.Gap(8),
			style.NoShrink(true),
		).Children(func() {
			ActivityDots(style.Palette.Accent)
			ui.Text(func() string { return tr.T(lang(), "capsule.transcribing") }).
				Style(
					style.FontSize(13),
					style.FontWeight(style.Semibold),
					style.TextColor(style.Palette.Text),
					style.NoWrap(true),
					style.MaxLines(1),
				)
		})

		ui.Row().Style(
			style.Direction(style.Horizontal),
			style.Align(style.Center),
			style.Gap(6),
			style.NoShrink(true),
		).Children(func() {
			capsuleRoutePill(tr, snapSig, lang)
			capsuleCancelButton(func() string { return tr.T(lang(), "capsule.cancelProcessing") }, onCancel)
		})
	})

	// Preserve any live transcript while finalizing transcription to avoid flicker.
	ui.Show(hasPartial, func() {
		renderCapsuleTranscriptPane(
			func() string { return tr.T(lang(), "capsule.liveTranscript") },
			colorChipBg,
			style.Palette.TextMuted,
			func() string { return formatTrailingTranscript(snapSig.Get().Capsule.PartialText, 165) },
			colorTextSoft,
			2,
		)
	})
}

func renderCapsulePolishing(
	tr *i18n.Translator,
	snapSig *ui.Signal[domain.AppSnapshot],
	lang func() domain.Language,
	onSkipPolish func(),
	onCancel func(),
) {
	canSkip := func() bool {
		return snapSig.Get().Capsule.CanSkipPolish
	}
	hasDraft := func() bool {
		return strings.TrimSpace(snapSig.Get().Capsule.PartialText) != ""
	}

	ui.Row().Style(
		style.Direction(style.Horizontal),
		style.Align(style.Center),
		style.Justify(style.SpaceBetween),
		style.Height(46),
		style.Padding(0, 10, 0, 12),
		style.Gap(10),
	).Children(func() {
		// Left: breathing AI sparkle + status label + subtle progress wave.
		ui.Row().Style(
			style.Direction(style.Horizontal),
			style.Align(style.Center),
			style.Gap(6),
			style.NoShrink(true),
		).Children(func() {
			SparklePulse()
			ui.Text(func() string { return tr.T(lang(), "capsule.polishing") }).
				Style(
					style.FontSize(13),
					style.FontWeight(style.Semibold),
					style.TextColor(style.Palette.Text),
					style.NoWrap(true),
					style.MaxLines(1),
				)
			ActivityDots(colorPolishAccent)
		})

		// Right: clickable Space skip-polish chip + cancel button.
		ui.Row().Style(
			style.Direction(style.Horizontal),
			style.Align(style.Center),
			style.Gap(6),
			style.NoShrink(true),
		).Children(func() {
			ui.Show(canSkip, func() {
				ui.ButtonBase().
					Label(func() string { return tr.T(lang(), "capsule.skipPolishHint") }).
					OnClick(onSkipPolish).
					Style(
						style.Direction(style.Horizontal),
						style.Align(style.Center),
						style.Gap(6),
						style.Padding(4, 9, 4, 5),
						style.Radius(999),
						style.Background(colorSkipBg),
						style.BorderWidth(1),
						style.BorderColor(colorSkipBorder),
						style.Cursor(style.CursorPointer),
						style.Hover(style.Background(colorSkipHover)),
						style.Pressed(style.Background(colorSkipPressed)),
						style.NoShrink(true),
					).
					Children(func() {
						ui.Box().Style(
							style.Padding(1, 6),
							style.Radius(5),
							style.Background(colorKeycapBg),
							style.BorderWidth(1),
							style.BorderColor(colorKeycapBorder),
							style.Shadow(keycapShadow),
							style.NoShrink(true),
						).Children(func() {
							ui.Text("Space").Style(
								style.FontSize(10.5),
								style.FontWeight(style.Semibold),
								style.TextColor(style.Palette.Text),
								style.NoWrap(true),
								style.MaxLines(1),
							)
						})

						ui.Text(func() string { return tr.T(lang(), "capsule.skipPolish") }).
							Style(
								style.FontSize(11.5),
								style.FontWeight(style.Semibold),
								style.TextColor(colorSkipText),
								style.NoWrap(true),
								style.MaxLines(1),
							)
					})
			})

			capsuleCancelButton(func() string { return tr.T(lang(), "capsule.cancelPolishing") }, onCancel)
		})
	})

	// Raw draft preview while AI polishes so user can decide to skip with Space.
	ui.Show(hasDraft, func() {
		renderCapsuleTranscriptPane(
			func() string { return tr.T(lang(), "capsule.polishDraft") },
			colorDraftTagBg,
			colorDraftTagText,
			func() string { return formatTrailingTranscript(snapSig.Get().Capsule.PartialText, 165) },
			colorTextSoft,
			2,
		)
	})
}

func renderCapsuleTranscriptPane(
	tagText func() string,
	tagBg, tagFg style.Color,
	textFn func() string,
	textColor style.Color,
	maxLines int,
) {
	// Subtle internal hairline divider.
	ui.Box().Style(
		style.Height(1),
		style.Margin(0, 14),
		style.Background(colorDivider),
	)

	ui.Row().Style(
		style.Direction(style.Horizontal),
		style.Align(style.Start),
		style.Padding(8, 14, 11, 14),
		style.Gap(8),
	).Children(func() {
		ui.Box().Style(
			style.Padding(2, 6),
			style.MarginTop(2),
			style.Radius(5),
			style.Background(tagBg),
			style.NoShrink(true),
		).Children(func() {
			ui.Text(tagText).Style(
				style.FontSize(10),
				style.FontWeight(style.Semibold),
				style.TextColor(tagFg),
				style.NoWrap(true),
				style.MaxLines(1),
			)
		})

		ui.Text(textFn).
			Style(
				style.FontSize(13.5),
				style.LineHeight(1.42),
				style.TextColor(textColor),
				style.Grow(1),
				style.Width(0),
				style.MaxLines(maxLines),
				style.Ellipsis("…"),
			)
	})
}

func renderCapsuleInjecting(tr *i18n.Translator, lang func() domain.Language) {
	ui.Row().Style(
		style.Direction(style.Horizontal),
		style.Align(style.Center),
		style.Justify(style.Center),
		style.Height(44),
		style.Padding(0, 16),
		style.Gap(8),
	).Children(func() {
		ActivityDots(style.Palette.Accent)
		ui.Text(func() string { return tr.T(lang(), "capsule.injecting") }).
			Style(
				style.FontSize(13),
				style.FontWeight(style.Medium),
				style.TextColor(style.Palette.Text),
				style.NoWrap(true),
				style.MaxLines(1),
			)
	})
}

type capsuleSuccessStyle uint8

const (
	capsuleSuccessDefault capsuleSuccessStyle = iota
	capsuleSuccessFastPath
	capsuleSuccessSkipped
)

func classifyCapsuleSuccess(msg domain.Message) capsuleSuccessStyle {
	switch msg.Key {
	case "capsule.fastPathSuccess":
		return capsuleSuccessFastPath
	case "capsule.polishSkipped":
		return capsuleSuccessSkipped
	default:
		return capsuleSuccessDefault
	}
}

func renderCapsuleSuccess(
	tr *i18n.Translator,
	snapSig *ui.Signal[domain.AppSnapshot],
	lang func() domain.Language,
) {
	kindFn := func() capsuleSuccessStyle {
		return classifyCapsuleSuccess(snapSig.Get().Capsule.Message)
	}

	ui.Row().Style(
		style.Direction(style.Horizontal),
		style.Align(style.Center),
		style.Justify(style.Center),
		style.Height(44),
		style.Padding(0, 16, 0, 11),
		style.Gap(8),
	).Children(func() {
		ui.Box().Style(
			style.Width(22),
			style.Height(22),
			style.Radius(11),
			style.Align(style.Center),
			style.Justify(style.Center),
			style.NoShrink(true),
			style.Dynamic(func() style.Attr {
				if kindFn() == capsuleSuccessFastPath {
					return style.Background(colorPillFastIconBg)
				}
				return style.Background(colorPillSuccIconBg)
			}),
		).Children(func() {
			ui.DynamicOn(kindFn, func(k capsuleSuccessStyle) {
				switch k {
				case capsuleSuccessFastPath:
					drawIcon(iconBolt, 13, colorPillFastIconFg)
				case capsuleSuccessSkipped:
					drawIcon(iconFastForward, 11.5, colorPillSuccText)
				default:
					drawIcon(iconCheck, 12, colorPillSuccText)
				}
			})
		})
		ui.Text(func() string {
			s := snapSig.Get()
			return translateMessage(tr, s.Settings.Language, s.Capsule.Message, "capsule.success")
		}).
			Style(
				style.FontSize(13),
				style.FontWeight(style.Semibold),
				style.NoWrap(true),
				style.MaxLines(1),
				style.Dynamic(func() style.Attr {
					if kindFn() == capsuleSuccessFastPath {
						return style.TextColor(colorPillFastText)
					}
					return style.TextColor(colorPillSuccText)
				}),
			)
	})
}

func renderCapsuleError(
	tr *i18n.Translator,
	snapSig *ui.Signal[domain.AppSnapshot],
	lang func() domain.Language,
) {
	ui.Row().Style(
		style.Direction(style.Horizontal),
		style.Align(style.Center),
		style.Justify(style.Center),
		style.Height(44),
		style.Padding(0, 16, 0, 11),
		style.Gap(8),
	).Children(func() {
		ui.Box().Style(
			style.Width(22),
			style.Height(22),
			style.Radius(11),
			style.Align(style.Center),
			style.Justify(style.Center),
			style.Background(colorPillErrIconBg),
			style.NoShrink(true),
		).Children(func() {
			drawIcon(iconAlert, 13, colorPillErrText)
		})
		ui.Text(func() string {
			s := snapSig.Get()
			return translateMessage(tr, s.Settings.Language, s.Capsule.Message, "capsule.error")
		}).
			Style(
				style.FontSize(12.5),
				style.FontWeight(style.Medium),
				style.TextColor(colorPillErrText),
				style.NoWrap(true),
				style.MaxLines(1),
				style.MaxWidth(320),
				style.Ellipsis("…"),
			)
	})
}

func renderCapsuleCancelled(tr *i18n.Translator, lang func() domain.Language) {
	ui.Row().Style(
		style.Direction(style.Horizontal),
		style.Align(style.Center),
		style.Justify(style.Center),
		style.Height(44),
		style.Padding(0, 16),
		style.Gap(8),
	).Children(func() {
		drawIcon(iconCancelled, 14, style.Palette.TextMuted)
		ui.Text(func() string { return tr.T(lang(), "capsule.cancelled") }).
			Style(
				style.FontSize(12.5),
				style.FontWeight(style.Medium),
				style.TextColor(style.Palette.TextMuted),
				style.NoWrap(true),
				style.MaxLines(1),
			)
	})
}

func capsuleLanguageButton(
	tr *i18n.Translator,
	snapSig *ui.Signal[domain.AppSnapshot],
	lang func() domain.Language,
	onClick func(),
) {
	ui.ButtonBase().
		Label(func() string { return tr.T(lang(), "capsule.switchLanguage") }).
		OnClick(onClick).
		Style(
			style.Direction(style.Horizontal),
			style.Align(style.Center),
			style.Gap(4),
			style.Padding(3, 8),
			style.Radius(999),
			style.Background(colorChipBg),
			style.BorderWidth(1),
			style.BorderColor(colorChipBorder),
			style.Cursor(style.CursorPointer),
			style.Hover(style.Background(colorChipHover)),
			style.Pressed(style.Background(colorChipPressed)),
			style.NoShrink(true),
		).
		Children(func() {
			drawIcon(iconGlobe, 11, style.Palette.TextMuted)
			ui.Text(func() string {
				s := snapSig.Get()
				eff := s.Capsule.Language
				if strings.TrimSpace(eff) == "" {
					eff = s.Settings.STT.Language
				}
				return formatCapsuleLangBadge(tr, lang(), eff)
			}).
				Style(
					style.FontSize(11),
					style.FontWeight(style.Semibold),
					style.TextColor(style.Palette.Text),
					style.NoWrap(true),
					style.MaxLines(1),
				)
		})
}

func capsuleRoutePill(
	tr *i18n.Translator,
	snapSig *ui.Signal[domain.AppSnapshot],
	lang func() domain.Language,
) {
	ui.Row().
		Style(style.Dynamic(func() style.Attr {
			_, localOnly := formatRouteBadge(tr, lang(), snapSig.Get())
			bg, bdr := colorRouteCloudBg, colorRouteCloudBdr
			if localOnly {
				bg, bdr = colorRouteLocalBg, colorRouteLocalBdr
			}
			return style.Of(
				style.Direction(style.Horizontal),
				style.Align(style.Center),
				style.Gap(4),
				style.Padding(3, 8),
				style.Radius(999),
				style.Background(bg),
				style.BorderWidth(1),
				style.BorderColor(bdr),
				style.NoShrink(true),
			)
		})).
		Children(func() {
			ui.Box().Style(
				style.Width(5),
				style.Height(5),
				style.Radius(2.5),
				style.NoShrink(true),
				style.Dynamic(func() style.Attr {
					_, localOnly := formatRouteBadge(tr, lang(), snapSig.Get())
					if localOnly {
						return style.Background(colorRouteLocalFg)
					}
					return style.Background(colorRouteCloudFg)
				}),
			)
			ui.Text(func() string {
				lbl, _ := formatRouteBadge(tr, lang(), snapSig.Get())
				return lbl
			}).
				Style(
					style.FontSize(10.5),
					style.FontWeight(style.Medium),
					style.NoWrap(true),
					style.MaxLines(1),
					style.Dynamic(func() style.Attr {
						_, localOnly := formatRouteBadge(tr, lang(), snapSig.Get())
						if localOnly {
							return style.TextColor(colorRouteLocalFg)
						}
						return style.TextColor(colorRouteCloudFg)
					}),
				)
		})
}

func capsuleCancelButton(label func() string, onClick func()) {
	ui.ButtonBase().
		Label(label).
		OnClick(onClick).
		Style(
			style.Width(24),
			style.Height(24),
			style.Radius(12),
			style.Align(style.Center),
			style.Justify(style.Center),
			style.Background(colorCancelBg),
			style.Cursor(style.CursorPointer),
			style.Hover(style.Background(colorCancelHover)),
			style.Pressed(style.Background(colorCancelPressed)),
			style.NoShrink(true),
		).
		Children(func() {
			drawIcon(iconClose, 10, colorCancelIcon)
		})
}

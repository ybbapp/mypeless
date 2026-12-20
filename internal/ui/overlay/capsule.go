package overlay

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
)

type capsuleRenderKey struct {
	phase      domain.CapsulePhase
	manualCopy bool
}

// NewCapsuleView builds the reactive MyGo UI view for the floating Capsule.
func NewCapsuleView(ctrl domain.Controller, tr *i18n.Translator) func() {
	tr = translatorOrDefault(tr)

	return func() {
		c := ui.Current()
		configureOverlayThemes(c)

		snapSig, levels := subscribeSnapshots(c, ctrl)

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
			if s.Buffer.Visible {
				return true
			}
			return s.Capsule.Phase == domain.CapsuleIdle && s.Settings.HideCapsuleWhenIdle && !capsuleNeedsManualCopy(s.Capsule)
		}

		bc, _ := ctrl.(domain.BufferController)
		var pinToBuffer func()
		if bc != nil {
			pinToBuffer = func() {
				go func() {
					_ = bc.PinDictationToBuffer(context.Background())
				}()
			}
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

		copyResult := func() {
			go func() {
				_ = ctrl.CopyCapsuleResult(context.Background())
			}()
		}

		insertResultHere := func() {
			go func() {
				_ = ctrl.InsertCapsuleResultHere(context.Background())
			}()
		}

		resetCanvasSession := func() {
			go func() {
				_ = ctrl.ResetCanvasSession(context.Background())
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
						manualCopy := capsuleNeedsManualCopy(cs)
						expanded := capsuleHasSubtitleArea(cs)

						radius := float32(23)
						if manualCopy {
							radius = 18
						} else if cs.Phase == domain.CapsuleIdle {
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
						if manualCopy {
							attrs = append(attrs, style.MinWidth(440))
						} else if expanded {
							attrs = append(attrs, style.MinWidth(460))
						}
						return style.Of(attrs...)
					})).
					Children(func() {
						ui.DynamicOn(func() capsuleRenderKey {
							cs := snapSig.Get().Capsule
							return capsuleRenderKey{
								phase:      cs.Phase,
								manualCopy: capsuleNeedsManualCopy(cs),
							}
						}, func(key capsuleRenderKey) {
							if key.manualCopy {
								renderCapsuleManualCopy(tr, snapSig, lang, copyResult, insertResultHere, cancelRecording)
								return
							}
							switch key.phase {
							case domain.CapsuleIdle:
								renderCapsuleIdle(tr, snapSig, lang, startRecording)
							case domain.CapsuleListening:
								renderCapsuleListening(tr, snapSig, levels, lang, cycleLanguage, cancelRecording, resetCanvasSession, pinToBuffer)
							case domain.CapsuleTranscribing:
								renderCapsuleTranscribing(tr, snapSig, lang, cancelRecording, resetCanvasSession, pinToBuffer)
							case domain.CapsulePolishing:
								renderCapsulePolishing(tr, snapSig, lang, skipPolish, cancelRecording, resetCanvasSession, pinToBuffer)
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
	if capsuleNeedsManualCopy(cs) {
		return colorPillManualBg, colorPillManualBdr
	}
	switch cs.Phase {
	case domain.CapsuleListening:
		if cs.Mode == domain.HotkeyTranslate {
			return colorPillBg, colorPillTransBdr
		}
		return colorPillBg, colorPillListenBdr
	case domain.CapsulePolishing:
		if cs.Mode == domain.HotkeyTranslate {
			return colorPillBg, colorPillTransBdr
		}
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
	levels *ui.Signal[[]float32],
	lang func() domain.Language,
	onCycleLang func(),
	onCancel func(),
	onResetCanvas func(),
	onPinToBuffer func(),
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
		cs := snapSig.Get().Capsule
		return strings.TrimSpace(cs.PartialText) != "" || hasCanvasContent(cs.Canvas)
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
			audible := ui.NewMemo(func() bool {
				if !isListening() {
					return false
				}
				for _, level := range levels.Get() {
					if level > 0.01 {
						return true
					}
				}
				return false
			})

			PulseDot(modeAccent, audible.Get)
			WaveformView(
				levels.Get,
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
			if onPinToBuffer != nil {
				capsulePinBufferButton(func() string { return tr.T(lang(), "buffer.pinToBuffer") }, onPinToBuffer)
			}
			capsuleCancelButton(func() string { return tr.T(lang(), "capsule.cancelRecording") }, onCancel)
		})
	})

	// Smooth 3-line rolling live subtitle area when STT emits partial transcripts.
	ui.Show(hasPartial, func() {
		ui.DynamicOn(func() bool {
			return snapSig.Get().Capsule.Canvas != nil
		}, func(useCanvas bool) {
			if useCanvas {
				renderCanvasTranscriptPane(tr, snapSig, lang, onResetCanvas)
				return
			}
			timeline, flash, fade := newRevisionTimeline()
			active := ui.NewSignal(domain.LiveRevision{})
			var lastSeen uint64
			ui.Watch(func() domain.LiveRevision {
				if revision := snapSig.Get().Capsule.LiveRevision; revision != nil {
					return *revision
				}
				return domain.LiveRevision{}
			}, func(revision, _ domain.LiveRevision) {
				if revision.Revision == 0 {
					timeline.Pause()
					active.Set(domain.LiveRevision{})
				} else if revision.Revision > lastSeen && revision.OldText != "" && revision.NewText != "" {
					lastSeen = revision.Revision
					active.Set(revision)
					timeline.Restart()
				}
			})
			renderCapsuleTranscriptPane(transcriptPaneSpec{
				revisionLabel: func() string {
					revision := active.Get()
					if revision.Revision == 0 || fade.Get() <= 0 {
						return ""
					}
					return tr.T(lang(), "capsule.liveRevised", revision.OldText, revision.NewText)
				},
				revisionOpacity: fade.Get,
				highlight:       func() (string, float32) { return active.Get().NewText, flash.Get() },
				tagText:         func() string { return tr.T(lang(), "capsule.liveTranscript") },
				tagBg:           func() style.Color { return colorLiveTagBg },
				tagBdr:          func() style.Color { return style.Transparent },
				tagFg:           func() style.Color { return colorLiveTagText },
				modelFn:         func() (string, bool) { return resolveCapsuleModelBadge(snapSig.Get()) },
				textFn:          func() string { return snapSig.Get().Capsule.PartialText },
				textCol:         func() style.Color { return style.Palette.Text },
				oldCol:          func() style.Color { return colorTranscriptOld },
				revealLive:      func() bool { return snapSig.Get().Capsule.Phase == domain.CapsuleListening },
			})
		})
	})
}

func renderCapsuleTranscribing(
	tr *i18n.Translator,
	snapSig *ui.Signal[domain.AppSnapshot],
	lang func() domain.Language,
	onCancel func(),
	onResetCanvas func(),
	onPinToBuffer func(),
) {
	hasPartial := func() bool {
		cs := snapSig.Get().Capsule
		return strings.TrimSpace(cs.PartialText) != "" || hasCanvasContent(cs.Canvas)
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
			if onPinToBuffer != nil {
				capsulePinBufferButton(func() string { return tr.T(lang(), "buffer.pinToBuffer") }, onPinToBuffer)
			}
			capsuleCancelButton(func() string { return tr.T(lang(), "capsule.cancelProcessing") }, onCancel)
		})
	})

	// Preserve any live transcript while finalizing transcription to avoid flicker.
	ui.Show(hasPartial, func() {
		ui.DynamicOn(func() bool {
			return snapSig.Get().Capsule.Canvas != nil
		}, func(useCanvas bool) {
			if useCanvas {
				renderCanvasTranscriptPane(tr, snapSig, lang, onResetCanvas)
				return
			}
			renderCapsuleTranscriptPane(transcriptPaneSpec{
				tagText: func() string { return tr.T(lang(), "capsule.liveTranscript") },
				tagBg:   func() style.Color { return colorChipBg },
				tagBdr:  func() style.Color { return colorChipBorder },
				tagFg:   func() style.Color { return style.Palette.TextMuted },
				modelFn: func() (string, bool) { return resolveCapsuleModelBadge(snapSig.Get()) },
				textFn:  func() string { return snapSig.Get().Capsule.PartialText },
				textCol: func() style.Color { return colorTextSoft },
				oldCol:  func() style.Color { return colorTranscriptSoftOld },
			})
		})
	})
}

func renderCapsulePolishing(
	tr *i18n.Translator,
	snapSig *ui.Signal[domain.AppSnapshot],
	lang func() domain.Language,
	onSkipPolish func(),
	onCancel func(),
	onResetCanvas func(),
	onPinToBuffer func(),
) {
	canSkip := func() bool {
		return snapSig.Get().Capsule.CanSkipPolish
	}
	isTranslate := func() bool {
		return snapSig.Get().Capsule.Mode == domain.HotkeyTranslate
	}
	isStreaming := func() bool {
		return strings.TrimSpace(snapSig.Get().Capsule.PolishedText) != ""
	}
	hasBody := func() bool {
		cs := snapSig.Get().Capsule
		return strings.TrimSpace(cs.PolishedText) != "" || strings.TrimSpace(cs.PartialText) != "" || hasCanvasContent(cs.Canvas)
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
			ui.Text(func() string {
				if isTranslate() {
					return tr.T(lang(), "capsule.translating")
				}
				return tr.T(lang(), "capsule.polishing")
			}).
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

			if onPinToBuffer != nil {
				capsulePinBufferButton(func() string { return tr.T(lang(), "buffer.pinToBuffer") }, onPinToBuffer)
			}
			capsuleCancelButton(func() string { return tr.T(lang(), "capsule.cancelPolishing") }, onCancel)
		})
	})

	// Show raw draft before the first AI token arrives, then switch smoothly to
	// streaming polished/translated text with a breathing caret.
	ui.Show(hasBody, func() {
		ui.DynamicOn(func() bool {
			return snapSig.Get().Capsule.Canvas != nil
		}, func(useCanvas bool) {
			if useCanvas {
				renderCanvasTranscriptPane(tr, snapSig, lang, onResetCanvas)
				return
			}
			renderCapsuleTranscriptPane(transcriptPaneSpec{
				tagText: func() string {
					if isStreaming() {
						if isTranslate() {
							return tr.T(lang(), "capsule.aiTranslateTag")
						}
						return tr.T(lang(), "capsule.aiPolishTag")
					}
					return tr.T(lang(), "capsule.polishDraft")
				},
				tagBg: func() style.Color {
					if isStreaming() {
						if isTranslate() {
							return colorTranslateTagBg
						}
						return colorAIStreamTagBg
					}
					return colorDraftTagBg
				},
				tagBdr: func() style.Color {
					if isStreaming() {
						if isTranslate() {
							return colorTranslateTagBdr
						}
						return colorAIStreamTagBdr
					}
					return colorDraftTagBdr
				},
				tagFg: func() style.Color {
					if isStreaming() {
						if isTranslate() {
							return colorTranslateTagFg
						}
						return colorAIStreamTagFg
					}
					return colorDraftTagText
				},
				tagSparkle: isStreaming,
				modelFn:    func() (string, bool) { return resolveCapsuleModelBadge(snapSig.Get()) },
				textFn: func() string {
					cs := snapSig.Get().Capsule
					if strings.TrimSpace(cs.PolishedText) != "" {
						return cs.PolishedText
					}
					return cs.PartialText
				},
				textCol: func() style.Color {
					if isStreaming() {
						return style.Palette.Text
					}
					return colorTextSoft
				},
				oldCol: func() style.Color {
					if isStreaming() {
						return colorTranscriptOld
					}
					return colorTranscriptSoftOld
				},
				showCursor: isStreaming,
				revealLive: isStreaming,
				cursorCol: func() style.Color {
					if isTranslate() {
						return colorTranslateTagFg
					}
					return colorPolishAccent
				},
			})
		})
	})
}

func newRevisionTimeline() (*ui.Timeline, *ui.Memo[float32], *ui.Memo[float32]) {
	timeline := ui.NewTimeline(ui.TimelineOptions{Paused: true, NonMotion: true})
	flash := timeline.Tween(ui.Tween{From: 0.15, Duration: 450 * time.Millisecond})
	fade := timeline.Tween(ui.Tween{From: 1, Duration: 400 * time.Millisecond}, ui.AtTime(1800*time.Millisecond))
	return timeline, flash, fade
}

type transcriptPaneSpec struct {
	revisionLabel   func() string
	revisionOpacity func() float32
	highlight       func() (string, float32)
	tagText         func() string
	tagBg           func() style.Color
	tagBdr          func() style.Color
	tagFg           func() style.Color
	tagSparkle      func() bool
	modelFn         func() (label string, isAI bool)
	textFn          func() string
	textCol         func() style.Color
	oldCol          func() style.Color
	showCursor      func() bool
	cursorCol       func() style.Color
	revealLive      func() bool
}

func renderCapsuleTranscriptPane(spec transcriptPaneSpec) {
	textFn := spec.textFn
	if spec.revealLive != nil {
		textFn = bindRevealedText(ui.Current(), spec.textFn, spec.revealLive)
	}
	linesMemo := ui.NewMemoFunc(func() []string {
		return wrapTranscriptLines(textFn(), capsuleTranscriptMaxCols)
	}, slices.Equal[[]string])

	highlightRow := ui.NewMemo(func() int {
		if spec.highlight == nil {
			return -1
		}
		text, opacity := spec.highlight()
		if text == "" || opacity <= 0 {
			return -1
		}
		lines := linesMemo.Get()
		for line := len(lines) - 1; line >= max(0, len(lines)-capsuleTranscriptMaxLines); line-- {
			if strings.Contains(lines[line], text) {
				return line
			}
		}
		return len(lines) - 1
	})

	lineIndices := ui.NewMemoFunc(func() []int {
		n := len(linesMemo.Get())
		out := make([]int, n)
		for i := range n {
			out[i] = i
		}
		return out
	}, slices.Equal[[]int])

	scrollY := ui.AnimateTo(func() float32 {
		n := len(linesMemo.Get())
		if n <= capsuleTranscriptMaxLines {
			return 0
		}
		return float32(n-capsuleTranscriptMaxLines) * (capsuleTranscriptLineH + capsuleTranscriptLineGap)
	}, ui.Smooth)

	// Subtle internal hairline divider.
	ui.Box().Style(
		style.Height(1),
		style.Margin(0, 14),
		style.Background(colorDivider),
	)

	ui.Column().Style(
		style.Align(style.Stretch),
		style.Padding(7, 14, 11, 14),
		style.Gap(6),
	).Children(func() {
		// Top metadata row: left phase/stream badge + right compact model info badge.
		ui.Row().Style(
			style.Direction(style.Horizontal),
			style.Align(style.Center),
			style.Justify(style.SpaceBetween),
			style.Gap(8),
		).Children(func() {
			// Left status badge.
			ui.Row().Style(
				style.Direction(style.Horizontal),
				style.Align(style.Center),
				style.Gap(6),
				style.NoShrink(true),
			).Children(func() {
				ui.Row().Style(
					style.Direction(style.Horizontal),
					style.Align(style.Center),
					style.Gap(4),
					style.Padding(2, 7),
					style.Radius(6),
					style.BorderWidth(1),
					style.NoShrink(true),
					style.Dynamic(func() style.Attr {
						return style.Of(
							style.Background(spec.tagBg()),
							style.BorderColor(spec.tagBdr()),
						)
					}),
				).Children(func() {
					if spec.tagSparkle != nil {
						ui.Show(spec.tagSparkle, func() {
							ui.DynamicOn(spec.tagFg, func(fg style.Color) {
								drawIcon(iconSparkle, 9.5, fg)
							})
						})
					}
					ui.Text(spec.tagText).Style(
						style.FontSize(10),
						style.FontWeight(style.Semibold),
						style.NoWrap(true),
						style.MaxLines(1),
						style.Dynamic(func() style.Attr {
							return style.TextColor(spec.tagFg())
						}),
					)
				})
			})

			// Right compact model info badge (AI model preferred, STT model fallback).
			showRevision := func() bool { return spec.revisionLabel != nil && spec.revisionLabel() != "" }
			if spec.revisionLabel != nil {
				ui.Show(showRevision, func() {
					ui.Row().Style(style.Padding(2, 7), style.Radius(999), style.BorderWidth(1), style.Shrink(1),
						style.Background(colorModelAIBg), style.BorderColor(colorModelAIBdr),
						style.Dynamic(func() style.Attr { return style.Opacity(spec.revisionOpacity()) }),
					).Children(func() {
						ui.Text(spec.revisionLabel).Style(style.FontSize(10.5), style.FontWeight(style.Semibold),
							style.TextColor(colorPolishAccent), style.SingleLine(true), style.MaxLines(1), style.MaxWidth(245), style.Shrink(1), style.Ellipsis("…"))
					})
				})
			}
			if spec.modelFn != nil {
				hasModel := func() bool {
					lbl, _ := spec.modelFn()
					return lbl != "" && !showRevision()
				}
				ui.Show(hasModel, func() {
					capsuleModelBadge(spec.modelFn)
				})
			}
		})

		// Smoothly scrolling 3-line subtitle viewport: all wrapped lines stay
		// mounted in monotonic order inside an Overflow(Hidden) container and
		// glide upward one line at a time via TranslateY as new lines arrive.
		ui.Box().Style(
			style.Overflow(style.Clip),
			style.Align(style.Stretch),
			style.Dynamic(func() style.Attr {
				n := min(len(linesMemo.Get()), capsuleTranscriptMaxLines)
				if n <= 0 {
					return style.Height(0)
				}
				return style.Height(float32(n)*capsuleTranscriptLineH + float32(n-1)*capsuleTranscriptLineGap)
			}),
		).Children(func() {
			ui.Column().Style(
				style.Align(style.Stretch),
				style.Gap(capsuleTranscriptLineGap),
				style.Dynamic(func() style.Attr {
					return style.Translate(0, -scrollY.Get())
				}),
			).Children(func() {
				ui.For(lineIndices, func(idx int) int { return idx }, func(idx int) {
					ui.Row().Style(
						style.Direction(style.Horizontal),
						style.Align(style.Center),
						style.Height(capsuleTranscriptLineH),
						style.Dynamic(func() style.Attr {
							if idx == highlightRow.Get() {
								_, opacity := spec.highlight()
								return style.Background(style.Palette.Accent.Alpha(opacity))
							}
							return style.Background(style.Transparent)
						}),
						style.NoShrink(true),
						style.Gap(2),
					).Children(func() {
						ui.Text(func() string {
							lines := linesMemo.Get()
							if idx < len(lines) {
								return lines[idx]
							}
							return ""
						}).Style(
							style.FontSize(13.5),
							style.LineHeight(1.38),
							style.SingleLine(true),
							style.MaxLines(1),
							style.Ellipsis("…"),
							style.Shrink(1),
							style.Dynamic(func() style.Attr {
								lines := linesMemo.Get()
								if len(lines) > capsuleTranscriptMaxLines && idx <= len(lines)-capsuleTranscriptMaxLines {
									return style.TextColor(spec.oldCol())
								}
								return style.TextColor(spec.textCol())
							}),
						)

						if spec.showCursor != nil {
							ui.Show(func() bool {
								if !spec.showCursor() {
									return false
								}
								lines := linesMemo.Get()
								return len(lines) > 0 && idx == len(lines)-1
							}, func() {
								StreamingCursor(spec.cursorCol)
							})
						}
					})
				})
			})
		})
	})
}

func capsuleModelBadge(modelFn func() (label string, isAI bool)) {
	ui.Row().
		Style(
			style.Direction(style.Horizontal),
			style.Align(style.Center),
			style.Gap(4),
			style.Padding(2, 7),
			style.Radius(999),
			style.BorderWidth(1),
			style.NoShrink(true),
			style.Dynamic(func() style.Attr {
				_, isAI := modelFn()
				if isAI {
					return style.Of(
						style.Background(colorModelAIBg),
						style.BorderColor(colorModelAIBdr),
					)
				}
				return style.Of(
					style.Background(colorChipBg),
					style.BorderColor(colorChipBorder),
				)
			}),
		).
		Children(func() {
			ui.DynamicOn(func() bool {
				_, isAI := modelFn()
				return isAI
			}, func(isAI bool) {
				if isAI {
					drawIcon(iconSparkle, 9.5, colorModelAIFg)
				} else {
					drawIcon(iconMic, 9.5, style.Palette.TextMuted)
				}
			})

			ui.Text(func() string {
				lbl, _ := modelFn()
				return lbl
			}).Style(
				style.FontSize(10.5),
				style.FontWeight(style.Medium),
				style.SingleLine(true),
				style.MaxLines(1),
				style.MaxWidth(220),
				style.Ellipsis("…"),
				style.Dynamic(func() style.Attr {
					_, isAI := modelFn()
					if isAI {
						return style.TextColor(colorModelAIFg)
					}
					return style.TextColor(style.Palette.TextMuted)
				}),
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

func formatManualCopyPreview(raw string) string {
	return strings.Join(strings.Fields(strings.TrimSpace(raw)), " ")
}

func renderCapsuleManualCopy(
	tr *i18n.Translator,
	snapSig *ui.Signal[domain.AppSnapshot],
	lang func() domain.Language,
	onCopy func(),
	onInsert func(),
	onClose func(),
) {
	// Top row: gentle reminder emblem + short title + close button.
	ui.Row().Style(
		style.Direction(style.Horizontal),
		style.Align(style.Center),
		style.Justify(style.SpaceBetween),
		style.Padding(8, 10, 6, 13),
		style.Gap(8),
	).Children(func() {
		ui.Row().Style(
			style.Direction(style.Horizontal),
			style.Align(style.Center),
			style.Gap(8),
			style.Grow(1),
			style.Width(0),
		).Children(func() {
			ui.Box().Style(
				style.Width(22),
				style.Height(22),
				style.Radius(11),
				style.Align(style.Center),
				style.Justify(style.Center),
				style.Background(colorManualIconBg),
				style.NoShrink(true),
			).Children(func() {
				drawIcon(iconAlert, 12.5, colorManualIconFg)
			})

			ui.Text(func() string {
				s := snapSig.Get()
				return translateMessage(tr, s.Settings.Language, s.Capsule.Message, "capsule.targetChangedTitle")
			}).Style(
				style.FontSize(12.5),
				style.FontWeight(style.Semibold),
				style.TextColor(style.Palette.Text),
				style.Grow(1),
				style.Width(0),
				style.NoWrap(true),
				style.MaxLines(1),
				style.Ellipsis("…"),
			)
		})

		capsuleCancelButton(func() string { return tr.T(lang(), "common.close") }, onClose)
	})

	// Subtle internal hairline divider.
	ui.Box().Style(
		style.Height(1),
		style.Margin(0, 13),
		style.Background(colorDivider),
	)

	// Middle: full text preview (up to 3 crisp wrapped lines with trailing ellipsis).
	ui.Box().Style(
		style.Padding(7, 13, 7, 13),
		style.Align(style.Stretch),
	).Children(func() {
		ui.Box().Style(
			style.Padding(6, 10),
			style.Radius(10),
			style.Background(colorManualPreviewBg),
			style.BorderWidth(1),
			style.BorderColor(colorManualPreviewBdr),
			style.Align(style.Stretch),
		).Children(func() {
			ui.Text(func() string {
				return formatManualCopyPreview(snapSig.Get().Capsule.ResultText)
			}).Style(
				style.FontSize(12.5),
				style.LineHeight(1.36),
				style.TextColor(style.Palette.Text),
				style.MaxLines(3),
				style.Ellipsis("…"),
			)
		})
	})

	// Bottom action row: primary "Copy text" + secondary "Insert here".
	ui.Row().Style(
		style.Direction(style.Horizontal),
		style.Align(style.Center),
		style.Justify(style.End),
		style.Padding(0, 13, 9, 13),
		style.Gap(8),
	).Children(func() {
		ui.ButtonBase().
			Label(func() string { return tr.T(lang(), "capsule.copyResult") }).
			OnClick(onCopy).
			Style(
				style.Direction(style.Horizontal),
				style.Align(style.Center),
				style.Justify(style.Center),
				style.Height(29),
				style.Padding(0, 13),
				style.Gap(6),
				style.Radius(9),
				style.Background(colorPrimaryBtnBg),
				style.Cursor(style.CursorPointer),
				style.Hover(style.Background(colorPrimaryBtnHover)),
				style.Pressed(style.Background(colorPrimaryBtnPressed)),
				style.NoShrink(true),
			).
			Children(func() {
				drawIcon(iconCopy, 12.5, colorPrimaryBtnText)
				ui.Text(func() string { return tr.T(lang(), "capsule.copyResult") }).
					Style(
						style.FontSize(12),
						style.FontWeight(style.Semibold),
						style.TextColor(colorPrimaryBtnText),
						style.NoWrap(true),
						style.MaxLines(1),
					)
			})

		ui.ButtonBase().
			Label(func() string { return tr.T(lang(), "capsule.insertHere") }).
			OnClick(onInsert).
			Style(
				style.Direction(style.Horizontal),
				style.Align(style.Center),
				style.Justify(style.Center),
				style.Height(29),
				style.Padding(0, 12),
				style.Gap(6),
				style.Radius(9),
				style.Background(colorChipBg),
				style.BorderWidth(1),
				style.BorderColor(colorChipBorder),
				style.Cursor(style.CursorPointer),
				style.Hover(style.Background(colorChipHover)),
				style.Pressed(style.Background(colorChipPressed)),
				style.NoShrink(true),
			).
			Children(func() {
				drawIcon(iconInsert, 12.5, style.Palette.Text)
				ui.Text(func() string { return tr.T(lang(), "capsule.insertHere") }).
					Style(
						style.FontSize(12),
						style.FontWeight(style.Medium),
						style.TextColor(style.Palette.Text),
						style.NoWrap(true),
						style.MaxLines(1),
					)
			})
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

func capsulePinBufferButton(label func() string, onClick func()) {
	ui.ButtonBase().
		Label(label).
		OnClick(onClick).
		Style(
			style.Width(24),
			style.Height(24),
			style.Radius(12),
			style.Align(style.Center),
			style.Justify(style.Center),
			style.Background(colorChipBg),
			style.Cursor(style.CursorPointer),
			style.Hover(style.Background(colorChipHover)),
			style.Pressed(style.Background(colorChipPressed)),
			style.NoShrink(true),
		).
		Children(func() {
			drawPinIcon(11.5, colorCancelIcon)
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

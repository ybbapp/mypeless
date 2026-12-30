package overlay

import (
	"context"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
)

const (
	stageTimerTickInterval = 100 * time.Millisecond
	stageShowElapsedAfter  = 800 * time.Millisecond
	stageSlowThreshold     = 4 * time.Second
)

var stageWallClock = time.Now

var (
	colorStageDetailFg = style.LightDark(style.Hex("#64748B"), style.Hex("#94A3B8"))
	colorStageSep      = style.LightDark(style.RGBA(15, 23, 42, 0.24), style.RGBA(255, 255, 255, 0.24))
	colorStageTimerFg  = style.LightDark(style.Hex("#64748B"), style.Hex("#94A3B8"))
	colorStageAmberBg  = style.LightDark(style.RGBA(245, 158, 11, 0.11), style.RGBA(251, 191, 36, 0.15))
	colorStageAmberBdr = style.LightDark(style.RGBA(217, 119, 6, 0.26), style.RGBA(251, 191, 36, 0.32))
	colorStageAmberFg  = style.LightDark(style.Hex("#B45309"), style.Hex("#FCD34D"))
	colorStageAmberDot = style.LightDark(style.Hex("#D97706"), style.Hex("#FBBF24"))
	colorStepDoneDot   = style.LightDark(style.Hex("#16A34A"), style.Hex("#4ADE80"))
	colorStepIdleDot   = style.LightDark(style.RGBA(15, 23, 42, 0.20), style.RGBA(248, 250, 252, 0.22))
	colorStepIdleFg    = style.LightDark(style.RGBA(15, 23, 42, 0.42), style.RGBA(248, 250, 252, 0.42))
	colorStepActiveBg  = style.LightDark(style.RGBA(37, 99, 235, 0.10), style.RGBA(96, 165, 250, 0.16))
	colorStepActiveFg  = style.LightDark(style.Hex("#1D4ED8"), style.Hex("#93C5FD"))
)

type capsuleRenderKey struct {
	phase      domain.CapsulePhase
	manualCopy bool
}

// NewCapsuleView builds the reactive MyGo UI view for the floating Capsule.
func NewCapsuleView(ctrl domain.Controller, tr *i18n.Translator, hooks ...CapsuleViewHooks) func() {
	tr = translatorOrDefault(tr)
	var h CapsuleViewHooks
	if len(hooks) > 0 {
		h = hooks[0]
	}

	return func() {
		c := ui.Current()
		configureOverlayThemes(c)

		snapSig, levels := subscribeSnapshots(c, ctrl)
		stageElapsed := bindStageElapsed(c, snapSig)
		paperState := newPaperEditState(c, ctrl, h)
		telemetryExpanded := ui.NewSignal(false)

		ui.Watch(func() domain.Theme {
			return snapSig.Get().Settings.Theme
		}, func(theme, _ domain.Theme) {
			applyOverlayTheme(c, theme)
		})

		ui.Watch(func() domain.CapsulePhase {
			return snapSig.Get().Capsule.Phase
		}, func(phase, _ domain.CapsulePhase) {
			paperState.handlePhaseTransition(phase)
		})

		type canvasSessionKey struct {
			sessionID string
			epoch     uint64
		}
		ui.Watch(func() canvasSessionKey {
			cv := snapSig.Get().Capsule.Canvas
			if cv == nil {
				return canvasSessionKey{}
			}
			return canvasSessionKey{sessionID: cv.SessionID, epoch: cv.Epoch}
		}, func(cur, prev canvasSessionKey) {
			if cur != prev && (prev.sessionID != "" || prev.epoch != 0) {
				paperState.resetSession()
			}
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

		frc, _ := ctrl.(domain.FocusReturnController)
		var returnToTargetApp func()
		var insertResultOriginal func()
		if frc != nil {
			returnToTargetApp = func() {
				go func() {
					_ = frc.ReturnToTargetApp(context.Background())
				}()
			}
			insertResultOriginal = func() {
				go func() {
					_ = frc.InsertCapsuleResultIntoOriginal(context.Background())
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

		// Transparent root canvas anchored at bottom-center with tight shadow room
		// so the window hugs the pill and never blocks inputs underneath.
		ui.Column().
			Style(
				style.Width(style.Fill),
				style.Height(style.Fill),
				style.Align(style.Center),
				style.Justify(style.End),
				style.Padding(8, 14, 15, 14),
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
							style.MaxWidth(560),
							style.NoShrink(true),
						}
						if manualCopy {
							attrs = append(attrs, style.MinWidth(460))
						} else if expanded {
							attrs = append(attrs, style.MinWidth(500))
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
								renderCapsuleManualCopy(tr, snapSig, lang, copyResult, insertResultHere, insertResultOriginal, cancelRecording)
								return
							}
							switch key.phase {
							case domain.CapsuleIdle:
								renderCapsuleIdle(tr, snapSig, lang, startRecording)
							case domain.CapsuleListening:
								renderCapsuleListening(ctrl, tr, snapSig, levels, stageElapsed, paperState, lang, cycleLanguage, cancelRecording, resetCanvasSession, pinToBuffer, returnToTargetApp)
							case domain.CapsuleTranscribing:
								renderCapsuleTranscribing(ctrl, tr, snapSig, stageElapsed, paperState, lang, cancelRecording, resetCanvasSession, pinToBuffer)
							case domain.CapsulePolishing:
								renderCapsulePolishing(ctrl, tr, snapSig, stageElapsed, paperState, lang, skipPolish, cancelRecording, resetCanvasSession, pinToBuffer, returnToTargetApp)
							case domain.CapsuleInjecting:
								renderCapsuleInjecting(tr, snapSig, stageElapsed, lang)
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
						renderCapsuleTelemetryBar(tr, snapSig, lang, telemetryExpanded)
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

const (
	capsuleVisualSelectHeight = 34
	capsuleVisualSelectMotion = 120 * time.Millisecond
)

var capsuleVisualSelectAccent = style.LightDark(style.Hex("#036D85"), style.Hex("#83DCED"))

func capsuleVisualSelectBanner(ctrl domain.Controller, tr *i18n.Translator, snap *ui.Signal[domain.AppSnapshot], lang func() domain.Language) {
	active := func() *domain.VisualSelectBanner { return snap.Get().Capsule.VisualSelect }
	shown := ui.NewSignal(ui.Untrack(active))
	ui.Watch(active, func(next, _ *domain.VisualSelectBanner) {
		if next != nil {
			shown.Set(next)
		}
	})
	height := ui.AnimateTo(func() float32 {
		if active() != nil {
			return capsuleVisualSelectHeight
		}
		return 0
	}, ui.Animation{Duration: capsuleVisualSelectMotion})
	ui.Show(func() bool {
		return snap.Get().Capsule.Stage != domain.StageStoppingAudio && height.Get() > 0 && shown.Get() != nil
	}, func() {
		ui.Column().
			PassThrough(true).
			Style(style.Overflow(style.Clip), style.NoShrink(true), style.Justify(style.End), style.Dynamic(func() style.Attr {
				return style.Height(height.Get())
			})).Children(func() {
			progress := ui.AnimateTo(func() float32 {
				b := shown.Get()
				return clampFloat32(float32(b.RemainingMS)/float32(max(b.TotalMS, 1)), 0, 1)
			}, ui.Animation{Duration: 100 * time.Millisecond, Ease: ui.Linear})
			ui.Row().Label("visual-select-banner").Style(
				style.Height(capsuleVisualSelectHeight), style.NoShrink(true), style.Align(style.Center),
				style.Padding(0, 13), style.Gap(10),
			).Draw(func(p *ui.Painter, r ui.Rect) {
				b := shown.Get()
				if !b.Dragging && !b.Capturing {
					x, y := r.X+13, r.Y+r.H-1
					w := max(0, r.W-26)
					p.Line(x, y, x+w, y, 1, colorDivider)
					p.Line(x, y, x+w*progress.Get(), y, 1, capsuleVisualSelectAccent)
				}
			}).Children(func() {
				ui.Text(func() string {
					b := shown.Get()
					switch {
					case b.Dragging:
						return tr.T(lang(), "screen.select.dragging")
					case b.Capturing:
						return tr.T(lang(), "screen.select.capturing")
					case b.Captured > 0:
						return tr.T(lang(), "screen.select.continue", b.Captured, b.Max)
					default:
						return tr.T(lang(), "screen.select.armed")
					}
				}).Style(style.Width(style.Fill), style.FontSize(12), style.FontWeight(style.Medium),
					style.TextColor(capsuleVisualSelectAccent), style.SingleLine(true), style.Ellipsis("…"))
				ui.Show(func() bool { b := shown.Get(); return !b.Dragging && !b.Capturing }, func() {
					ui.Text(func() string {
						return tr.T(lang(), "screen.select.seconds", (shown.Get().RemainingMS+999)/1000)
					}).Style(style.NoShrink(true), style.MinWidth(29), style.TextAlign(style.End),
						style.FontSize(12), style.FontFeatures("tnum"), style.TextColor(capsuleVisualSelectAccent))
				})
				label := func() string {
					if shown.Get().Captured > 0 {
						return tr.T(lang(), "screen.select.done")
					}
					return tr.T(lang(), "screen.select.exit")
				}
				ui.ButtonBase().Label(label).OnClick(func() {
					if exit, ok := ctrl.(interface{ ExitVisualSelect() }); ok && active() != nil {
						exit.ExitVisualSelect()
					}
				}).Style(style.Height(24), style.NoShrink(true), style.Padding(0, 9), style.Align(style.Center),
					style.Justify(style.Center), style.Radius(8), style.Cursor(style.CursorPointer),
					style.Hover(style.Background(colorChipHover)), style.Pressed(style.Background(colorChipPressed)),
				).Children(func() {
					ui.Text(label).Style(style.FontSize(12), style.FontWeight(style.Medium), style.TextColor(style.Palette.Text))
				})
			})
		})
	})
}

func renderCapsuleListening(
	ctrl domain.Controller,
	tr *i18n.Translator,
	snapSig *ui.Signal[domain.AppSnapshot],
	levels *ui.Signal[[]float32],
	stageElapsed func() time.Duration,
	paperState *paperEditState,
	lang func() domain.Language,
	onCycleLang func(),
	onCancel func(),
	onResetCanvas func(),
	onPinToBuffer func(),
	onReturnToApp func(),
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
	hasListeningStage := func() bool {
		return isListeningHintStage(snapSig.Get().Capsule.Stage)
	}
	showReturnApp := func() bool {
		return onReturnToApp != nil && snapSig.Get().Capsule.FocusDrifted
	}
	isWatchListening := func() bool {
		return snapSig.Get().Capsule.Message.Key == "capsule.watchListening"
	}

	capsuleVisualSelectBanner(ctrl, tr, snapSig, lang)

	// Main control row.
	ui.Row().Style(
		style.Direction(style.Horizontal),
		style.Align(style.Center),
		style.Justify(style.SpaceBetween),
		style.Height(46),
		style.Padding(0, 10, 0, 13),
		style.Gap(8),
	).Children(func() {
		// Left cluster: either watch source indicator or local waveform + timer.
		ui.DynamicOn(isWatchListening, func(watch bool) {
			if watch {
				ui.Row().Style(
					style.Direction(style.Horizontal),
					style.Align(style.Center),
					style.Gap(8),
					style.Shrink(1),
				).Children(func() {
					PulseDot(modeAccent, func() bool { return isListening() })
					ui.Text(func() string {
						s := snapSig.Get()
						return translateMessage(tr, lang(), s.Capsule.Message, "capsule.listening")
					}).Style(
						style.FontSize(13),
						style.FontWeight(style.Semibold),
						style.TextColor(style.Palette.Text),
						style.SingleLine(true),
						style.MaxLines(1),
						style.MaxWidth(230),
						style.Ellipsis("…"),
					)
				})
				return
			}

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
				WaveformViewWithPauseMarkers(
					levels.Get,
					isListening,
					modeGrad,
					func() int {
						s := snapSig.Get()
						if s.Settings.LiveStreamingEnabled() {
							return 0
						}
						return s.Capsule.PreparedChunkPulse
					},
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
		})

		// Subtle hairline separator.
		ui.Box().Style(
			style.Width(1),
			style.Height(16),
			style.Background(colorDivider),
			style.NoShrink(true),
		)

		// Right cluster: quick language chip + return-to-app / route / STT hint + cancel button.
		ui.Row().Style(
			style.Direction(style.Horizontal),
			style.Align(style.Center),
			style.Gap(6),
			style.NoShrink(true),
		).Children(func() {
			capsuleVisualBadge(tr, snapSig, lang)
			ui.Show(func() bool { return !isWatchListening() }, func() {
				capsuleLanguageButton(tr, snapSig, lang, onCycleLang)
			})
			ui.Show(showReturnApp, func() {
				capsuleReturnAppButton(tr, snapSig, lang, onReturnToApp)
			})
			ui.Show(func() bool { return !showReturnApp() && !hasListeningStage() }, func() {
				capsuleRoutePill(tr, snapSig, lang)
			})
			ui.Show(func() bool { return !showReturnApp() && hasListeningStage() }, func() {
				capsuleListeningStagePill(tr, snapSig, stageElapsed, lang)
			})
			if onPinToBuffer != nil {
				ui.Show(func() bool { return !isWatchListening() }, func() {
					capsulePinBufferButton(func() string { return tr.T(lang(), "buffer.pinToBuffer") }, onPinToBuffer)
				})
			}
			capsuleCancelButton(func() string { return tr.T(lang(), "capsule.cancelRecording") }, onCancel)
		})
	})

	// Compact thumbnail strip between control bar and subtitle area.
	capsuleVisualThumbStrip(ctrl, tr, snapSig, lang)

	// Transient visual-capture feedback banner (e.g., 3-capture limit or permission error).
	ui.Show(func() bool {
		return snapSig.Get().Capsule.VisualNotice.Key != ""
	}, func() {
		ui.Row().
			Style(
				style.Direction(style.Horizontal),
				style.Align(style.Center),
				style.Gap(6),
				style.Padding(5, 13, 8, 13),
				style.BorderWidth(1, 0, 0, 0),
				style.BorderColor(colorDivider),
			).
			Children(func() {
				ui.Show(func() bool { return snapSig.Get().Capsule.VisualNotice.Key != "screen.select.attached" }, func() {
					drawIcon(iconAlert, 12, colorStageAmberFg)
				})
				ui.Text(func() string {
					cs := snapSig.Get().Capsule
					return translateMessage(tr, lang(), cs.VisualNotice, "")
				}).Style(
					style.FontSize(11.5),
					style.FontWeight(style.Medium),
					style.Dynamic(func() style.Attr {
						if snapSig.Get().Capsule.VisualNotice.Key == "screen.select.attached" {
							return style.TextColor(capsuleVisualSelectAccent)
						}
						return style.TextColor(colorStageAmberFg)
					}),
					style.SingleLine(true),
					style.MaxLines(1),
					style.Ellipsis("…"),
				)
			})
	})

	// Typewriter paper + 3-line rolling live subtitle area when STT emits partial transcripts.
	ui.Show(hasPartial, func() {
		ui.DynamicOn(func() bool {
			return snapSig.Get().Capsule.Canvas != nil
		}, func(useCanvas bool) {
			if useCanvas {
				renderCanvasTranscriptPane(tr, snapSig, paperState, lang, onResetCanvas)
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
				tr:            tr,
				lang:          lang,
				paperState:    paperState,
				paperEditable: func() bool { return canEditCapsulePaper(snapSig.Get().Capsule) },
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
				modelFitFn:      func(maxW float32) (string, bool) { return resolveCapsuleModelBadgeFit(snapSig.Get(), maxW) },
				textFn:          func() string { return snapSig.Get().Capsule.PartialText },
				textCol:         func() style.Color { return style.Palette.Text },
				oldCol:          func() style.Color { return colorTranscriptOld },
				revealLive:      func() bool { return snapSig.Get().Capsule.Phase == domain.CapsuleListening },
			})
		})
	})
}

func renderCapsuleTranscribing(
	ctrl domain.Controller,
	tr *i18n.Translator,
	snapSig *ui.Signal[domain.AppSnapshot],
	stageElapsed func() time.Duration,
	paperState *paperEditState,
	lang func() domain.Language,
	onCancel func(),
	onResetCanvas func(),
	onPinToBuffer func(),
) {
	hasPartial := func() bool {
		cs := snapSig.Get().Capsule
		return strings.TrimSpace(cs.PartialText) != "" || hasCanvasContent(cs.Canvas)
	}
	hasStage := func() bool {
		return snapSig.Get().Capsule.Stage != domain.StageNone
	}
	hasDetail := func() bool {
		cs := snapSig.Get().Capsule
		return cs.Stage != domain.StageNone && strings.TrimSpace(cs.StageDetail) != ""
	}

	ui.Row().Style(
		style.Direction(style.Horizontal),
		style.Align(style.Center),
		style.Justify(style.SpaceBetween),
		style.Height(46),
		style.Padding(0, 10, 0, 14),
		style.Gap(8),
	).Children(func() {
		ui.Row().Style(
			style.Direction(style.Horizontal),
			style.Align(style.Center),
			style.Gap(6),
			style.Shrink(1),
		).Children(func() {
			ui.Show(func() bool { return !hasStage() }, func() {
				ActivityDots(style.Palette.Accent)
			})
			ui.Show(hasStage, func() {
				StageStepBar(func() stageStepState {
					s := snapSig.Get()
					d := stageElapsed()
					return stageStepState{
						step:   0,
						total:  stageTotalSteps(s),
						accent: style.Palette.Accent,
						warn:   s.Capsule.Stage == domain.StageSTTFallback || isSlowStage(d),
					}
				}, func() string { return tr.T(lang(), "capsule.stage.stepSTT") })
			})

			ui.Row().Style(
				style.Direction(style.Horizontal),
				style.Align(style.Center),
				style.Gap(4),
				style.Shrink(1),
			).Children(func() {
				ui.Text(func() string {
					return stagePrimaryLabel(tr, lang(), snapSig.Get().Capsule)
				}).
					Style(
						style.FontSize(13),
						style.FontWeight(style.Semibold),
						style.TextColor(style.Palette.Text),
						style.NoWrap(true),
						style.MaxLines(1),
						style.NoShrink(true),
					)

				ui.Show(hasDetail, func() {
					ui.Text("·").Style(
						style.FontSize(11.5),
						style.FontWeight(style.Semibold),
						style.TextColor(colorStageSep),
						style.NoWrap(true),
						style.MaxLines(1),
						style.NoShrink(true),
					)
					ui.Text(func() string {
						return strings.TrimSpace(snapSig.Get().Capsule.StageDetail)
					}).Style(
						style.FontSize(11.5),
						style.FontWeight(style.Medium),
						style.TextColor(colorStageDetailFg),
						style.SingleLine(true),
						style.MaxLines(1),
						style.MaxWidth(92),
						style.Shrink(1),
						style.Ellipsis("…"),
					)
				})
			})

			capsuleStageElapsedBadge(tr, stageElapsed, lang)
		})

		ui.Row().Style(
			style.Direction(style.Horizontal),
			style.Align(style.Center),
			style.Gap(6),
			style.NoShrink(true),
		).Children(func() {
			capsuleVisualBadge(tr, snapSig, lang)
			capsuleRoutePill(tr, snapSig, lang)
			if onPinToBuffer != nil {
				capsulePinBufferButton(func() string { return tr.T(lang(), "buffer.pinToBuffer") }, onPinToBuffer)
			}
			capsuleCancelButton(func() string { return tr.T(lang(), "capsule.cancelProcessing") }, onCancel)
		})
	})

	// Compact thumbnail strip between control bar and subtitle area.
	capsuleVisualThumbStrip(ctrl, tr, snapSig, lang)

	// Preserve any live transcript while finalizing transcription to avoid flicker.
	ui.Show(hasPartial, func() {
		ui.DynamicOn(func() bool {
			return snapSig.Get().Capsule.Canvas != nil
		}, func(useCanvas bool) {
			if useCanvas {
				renderCanvasTranscriptPane(tr, snapSig, paperState, lang, onResetCanvas)
				return
			}
			renderCapsuleTranscriptPane(transcriptPaneSpec{
				tr:            tr,
				lang:          lang,
				paperState:    paperState,
				paperEditable: func() bool { return false },
				tagText:       func() string { return tr.T(lang(), "capsule.liveTranscript") },
				tagBg:         func() style.Color { return colorChipBg },
				tagBdr:        func() style.Color { return colorChipBorder },
				tagFg:         func() style.Color { return style.Palette.TextMuted },
				modelFitFn:    func(maxW float32) (string, bool) { return resolveCapsuleModelBadgeFit(snapSig.Get(), maxW) },
				textFn:        func() string { return snapSig.Get().Capsule.PartialText },
				textCol:       func() style.Color { return colorTextSoft },
				oldCol:        func() style.Color { return colorTranscriptSoftOld },
			})
		})
	})
}

func renderCapsulePolishing(
	ctrl domain.Controller,
	tr *i18n.Translator,
	snapSig *ui.Signal[domain.AppSnapshot],
	stageElapsed func() time.Duration,
	paperState *paperEditState,
	lang func() domain.Language,
	onSkipPolish func(),
	onCancel func(),
	onResetCanvas func(),
	onPinToBuffer func(),
	onReturnToApp func(),
) {
	canSkip := func() bool {
		return snapSig.Get().Capsule.CanSkipPolish
	}
	showReturnApp := func() bool {
		return onReturnToApp != nil && snapSig.Get().Capsule.FocusDrifted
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
	hasStage := func() bool {
		return snapSig.Get().Capsule.Stage != domain.StageNone
	}
	showHeaderDetail := func() bool {
		cs := snapSig.Get().Capsule
		if cs.Stage == domain.StageNone || strings.TrimSpace(cs.StageDetail) == "" {
			return false
		}
		// Canvas finalizing keeps its crisp engine anchor (e.g. "Codex");
		// single-shot AI polish/translate already displays the full model badge
		// in the subtitle pane below, so only show StageDetail in the header
		// when no subtitle pane is open.
		return cs.Stage == domain.StageCanvasFinalizing || !hasBody()
	}
	showStepBar := func() bool {
		return hasStage() && formatStageSeconds(stageElapsed()) == ""
	}

	ui.Row().Style(
		style.Direction(style.Horizontal),
		style.Align(style.Center),
		style.Justify(style.SpaceBetween),
		style.Height(46),
		style.Padding(0, 10, 0, 12),
		style.Gap(8),
	).Children(func() {
		// Left: breathing AI sparkle + precise stage label + detail/timer or micro-stepper.
		ui.Row().Style(
			style.Direction(style.Horizontal),
			style.Align(style.Center),
			style.Gap(6),
			style.Shrink(1),
		).Children(func() {
			SparklePulse()
			ui.Row().Style(
				style.Direction(style.Horizontal),
				style.Align(style.Center),
				style.Gap(4),
				style.Shrink(1),
			).Children(func() {
				ui.Text(func() string {
					return stagePrimaryLabel(tr, lang(), snapSig.Get().Capsule)
				}).
					Style(
						style.FontSize(13),
						style.FontWeight(style.Semibold),
						style.TextColor(style.Palette.Text),
						style.NoWrap(true),
						style.MaxLines(1),
						style.NoShrink(true),
					)
				ui.Show(showHeaderDetail, func() {
					ui.Text("·").Style(
						style.FontSize(11.5),
						style.FontWeight(style.Semibold),
						style.TextColor(colorStageSep),
						style.NoWrap(true),
						style.MaxLines(1),
						style.NoShrink(true),
					)
					ui.Text(func() string {
						return strings.TrimSpace(snapSig.Get().Capsule.StageDetail)
					}).Style(
						style.FontSize(11.5),
						style.FontWeight(style.Medium),
						style.TextColor(colorStageDetailFg),
						style.SingleLine(true),
						style.MaxLines(1),
						style.MaxWidth(76),
						style.Shrink(1),
						style.Ellipsis("…"),
					)
				})
			})
			ui.Show(func() bool { return !hasStage() }, func() {
				ActivityDots(colorPolishAccent)
			})
			ui.Show(showStepBar, func() {
				StageStepBar(func() stageStepState {
					s := snapSig.Get()
					d := stageElapsed()
					return stageStepState{
						step:   1,
						total:  stageTotalSteps(s),
						accent: colorPolishAccent,
						warn:   isSlowStage(d),
					}
				}, func() string {
					if isTranslate() {
						return tr.T(lang(), "capsule.stage.stepTranslate")
					}
					return tr.T(lang(), "capsule.stage.stepPolish")
				})
			})
			capsuleStageElapsedBadge(tr, stageElapsed, lang)
		})

		// Right: visual badge + optional return-to-app pill + Space skip-polish chip + cancel button.
		ui.Row().Style(
			style.Direction(style.Horizontal),
			style.Align(style.Center),
			style.Gap(6),
			style.NoShrink(true),
		).Children(func() {
			capsuleVisualBadge(tr, snapSig, lang)
			ui.Show(showReturnApp, func() {
				capsuleReturnAppButton(tr, snapSig, lang, onReturnToApp)
			})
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

	// Compact thumbnail strip between control bar and subtitle area.
	capsuleVisualThumbStrip(ctrl, tr, snapSig, lang)

	// Show raw draft before the first AI token arrives, then switch smoothly to
	// streaming polished/translated text with a breathing caret.
	ui.Show(hasBody, func() {
		ui.DynamicOn(func() bool {
			return snapSig.Get().Capsule.Canvas != nil
		}, func(useCanvas bool) {
			if useCanvas {
				renderCanvasTranscriptPane(tr, snapSig, paperState, lang, onResetCanvas)
				return
			}
			renderCapsuleTranscriptPane(transcriptPaneSpec{
				tr:            tr,
				lang:          lang,
				paperState:    paperState,
				paperEditable: func() bool { return false },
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
				modelFitFn: func(maxW float32) (string, bool) { return resolveCapsuleModelBadgeFit(snapSig.Get(), maxW) },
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
				smoothReveal: func() bool {
					return !snapSig.Get().Settings.LiveStreamingEnabled()
				},
				smoothRevealTrigger: func() int {
					cs := snapSig.Get().Capsule
					if strings.TrimSpace(cs.PolishedText) != "" {
						return 2
					}
					if strings.TrimSpace(cs.PartialText) != "" {
						return 1
					}
					return 0
				},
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
	tr              *i18n.Translator
	lang            func() domain.Language
	paperState      *paperEditState
	paperEditable   func() bool
	revisionLabel   func() string
	revisionOpacity func() float32
	highlight       func() (string, float32)
	tagText         func() string
	tagBg           func() style.Color
	tagBdr          func() style.Color
	tagFg           func() style.Color
	tagSparkle      func() bool
	modelFn         func() (label string, isAI bool)
	modelFitFn      func(maxWidth float32) (label string, isAI bool)
	textFn          func() string
	textCol         func() style.Color
	oldCol          func() style.Color
	showCursor          func() bool
	cursorCol           func() style.Color
	revealLive          func() bool
	smoothReveal        func() bool
	smoothRevealTrigger func() int
}

func renderCapsuleTranscriptPane(spec transcriptPaneSpec) {
	rawTextFn := spec.textFn
	pe := spec.paperState
	if pe != nil {
		pe.setLatestDocSource(rawTextFn)
		ui.Watch(rawTextFn, func(doc, _ string) {
			pe.reconcileBackendDoc(doc)
		})
	}

	effectiveTextFn := rawTextFn
	if pe != nil {
		effectiveTextFn = func() string {
			return pe.effectiveText(rawTextFn())
		}
	}

	textFn := effectiveTextFn
	if spec.revealLive != nil {
		revealActive := spec.revealLive
		if pe != nil {
			revealActive = func() bool {
				return spec.revealLive() && !pe.editing.Get() && !pe.hasPendingCommit
			}
		}
		textFn = bindRevealedText(ui.Current(), effectiveTextFn, revealActive)
	}

	docViewMemo := ui.NewMemoFunc(func() domain.TypewriterDocumentView {
		return domain.SplitTypewriterDocument(textFn(), capsuleTranscriptMaxCols, capsuleTranscriptMaxLines)
	}, func(a, b domain.TypewriterDocumentView) bool {
		return a.FullText == b.FullText &&
			a.PaperActive == b.PaperActive &&
			a.TotalLines == b.TotalLines &&
			a.SplitByte == b.SplitByte &&
			slices.Equal(a.PaperLines, b.PaperLines) &&
			slices.Equal(a.CarriageLines, b.CarriageLines)
	})

	// Bottom 3-line live carriage: while editing the upper paper sheet, live
	// speech tail keeps updating seamlessly below without disturbing editDraft.
	carriageLinesMemo := ui.NewMemoFunc(func() []string {
		if pe != nil && pe.editing.Get() {
			tail := pe.effectiveLiveTail(rawTextFn())
			tailView := domain.SplitTypewriterDocument(tail, capsuleTranscriptMaxCols, capsuleTranscriptMaxLines)
			out := make([]string, len(tailView.CarriageLines))
			for i, l := range tailView.CarriageLines {
				out[i] = l.Text
			}
			return out
		}
		lines := docViewMemo.Get().CarriageLines
		out := make([]string, len(lines))
		for i, l := range lines {
			out[i] = l.Text
		}
		return out
	}, slices.Equal[[]string])

	showPaper := func() bool {
		if pe != nil && pe.editing.Get() {
			return true
		}
		return docViewMemo.Get().PaperActive
	}

	highlightRow := ui.NewMemo(func() int {
		if spec.highlight == nil {
			return -1
		}
		text, opacity := spec.highlight()
		if text == "" || opacity <= 0 {
			return -1
		}
		lines := carriageLinesMemo.Get()
		for line := len(lines) - 1; line >= 0; line-- {
			if strings.Contains(lines[line], text) {
				return line
			}
		}
		return len(lines) - 1
	})

	lineIndices := ui.NewMemoFunc(func() []int {
		n := len(carriageLinesMemo.Get())
		out := make([]int, n)
		for i := range n {
			out[i] = i
		}
		return out
	}, slices.Equal[[]int])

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
		metaRow := ui.Row()
		metaRowSize := metaRow.Size()
		metaRow.Style(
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
			if spec.modelFitFn != nil || spec.modelFn != nil {
				resolvedModel := func() (string, bool) {
					if spec.modelFitFn != nil {
						rowW := float32(metaRowSize.Get().Width)
						if rowW <= 0 {
							rowW = 532
						}
						tagW := float32(visualTextCols(spec.tagText()))*6.2 + 24
						budget := min(220, max(64, rowW-tagW-42))
						return spec.modelFitFn(budget)
					}
					return spec.modelFn()
				}
				hasModel := func() bool {
					lbl, _ := resolvedModel()
					return lbl != "" && !showRevision()
				}
				ui.Show(hasModel, func() {
					capsuleModelBadge(resolvedModel)
				})
			}
		})

		// Upper Typewriter Paper Sheet (only shown when total lines > 3).
		if pe != nil {
			ui.Show(showPaper, func() {
				editableFn := spec.paperEditable
				if editableFn == nil {
					editableFn = func() bool { return false }
				}
				langFn := spec.lang
				if langFn == nil {
					langFn = func() domain.Language { return domain.LanguageEnglish }
				}
				renderTypewriterPaperSheet(typewriterPaperSheetSpec{
					tr:       spec.tr,
					lang:     langFn,
					state:    pe,
					editable: editableFn,
					lineCount: func() int {
						if pe.editing.Get() {
							n := len(domain.WrapTypewriterLines(pe.editDraft.Get(), capsuleTranscriptMaxCols))
							if n < 1 {
								return 1
							}
							return n
						}
						return len(docViewMemo.Get().PaperLines)
					},
					viewFn: func() domain.TypewriterDocumentView {
						return domain.SplitTypewriterDocument(effectiveTextFn(), capsuleTranscriptMaxCols, capsuleTranscriptMaxLines)
					},
					renderContent: func() {
						renderPlainPaperLines(func() []domain.TypewriterLine {
							return docViewMemo.Get().PaperLines
						})
					},
				})
			})
		}

	var revealTL *ui.Timeline
	var revealOpacity *ui.Memo[float32]
	var revealSweep *ui.Memo[float32]
	if spec.smoothReveal != nil {
		revealTL, revealOpacity, revealSweep = newFinalRevealTimeline()
		triggerFn := spec.smoothRevealTrigger
		if triggerFn == nil {
			triggerFn = func() int {
				if strings.TrimSpace(rawTextFn()) != "" {
					return 1
				}
				return 0
			}
		}
		lastTrigger := 0
		if ui.Untrack(spec.smoothReveal) {
			if initTrig := ui.Untrack(triggerFn); initTrig > 0 {
				lastTrigger = initTrig
				revealTL.Restart()
			}
		}
		ui.Watch(triggerFn, func(next, _ int) {
			if !spec.smoothReveal() {
				lastTrigger = next
				return
			}
			if next > lastTrigger {
				lastTrigger = next
				revealTL.Restart()
			} else if next == 0 {
				lastTrigger = 0
				revealTL.Pause()
			}
		})
	}

	// Bottom Live 3-Line Carriage viewport (always <= 3 lines, crisp active ink).
	carriageBox := ui.Box().Style(
		style.Overflow(style.Clip),
		style.Align(style.Stretch),
		style.Dynamic(func() style.Attr {
			n := min(len(carriageLinesMemo.Get()), capsuleTranscriptMaxLines)
			var h style.Attr
			if n <= 0 {
				h = style.Height(0)
			} else {
				h = style.Height(float32(n)*capsuleTranscriptLineH + float32(n-1)*capsuleTranscriptLineGap)
			}
			if revealOpacity != nil && spec.smoothReveal != nil && spec.smoothReveal() {
				return style.Of(h, style.Opacity(revealOpacity.Get()))
			}
			return h
		}),
	)
	if revealSweep != nil {
		carriageBox.Draw(func(p *ui.Painter, r ui.Rect) {
			if spec.smoothReveal == nil || !spec.smoothReveal() || revealTL == nil || revealTL.Settled() || p.ReduceMotion() {
				return
			}
			t := revealSweep.Get()
			if t <= 0 || t >= 1 || r.W <= 0 || r.H <= 0 {
				return
			}
			bandW := max(84, r.W*0.42)
			cx := r.X - bandW*0.35 + (r.W+bandW*0.7)*t
			env := float32(math.Sin(float64(t) * math.Pi))
			tint := p.Theme().Resolve(colorFinalRevealSweep)
			p.Clip(r, 6, func() {
				p.FillGradient(
					ui.Rect{X: cx - bandW/2, Y: r.Y, W: bandW, H: r.H},
					ui.LinearGradient{
						Angle: 90,
						Stops: []ui.GradientStop{
							{Color: style.Transparent, At: 0},
							{Color: tint.Alpha(env * 0.42), At: 0.28},
							{Color: tint.Alpha(env), At: 0.50},
							{Color: tint.Alpha(env * 0.42), At: 0.72},
							{Color: style.Transparent, At: 1},
						},
						Oklab: true,
					},
					0,
				)
			})
		})
		ui.Effect(func() {
			_ = revealSweep.Get()
			carriageBox.Repaint()
		})
	}
	carriageBox.Children(func() {
			ui.Column().Style(
				style.Align(style.Stretch),
				style.Gap(capsuleTranscriptLineGap),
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
						carriageLine := func() string {
							lines := carriageLinesMemo.Get()
							if idx < len(lines) {
								return lines[idx]
							}
							return ""
						}
						ui.DynamicOn(func() bool {
							return strings.Contains(carriageLine(), "[img_")
						}, func(hasMarker bool) {
							if !hasMarker {
								ui.Text(carriageLine).Style(
									style.FontSize(13.5),
									style.LineHeight(1.38),
									style.SingleLine(true),
									style.MaxLines(1),
									style.Ellipsis("…"),
									style.Shrink(1),
									style.Dynamic(func() style.Attr {
										return style.TextColor(spec.textCol())
									}),
								)
								return
							}
							renderInlineMarkerSegments(carriageLine(), 13.5, spec.textCol())
						})

						if spec.showCursor != nil {
							ui.Show(func() bool {
								if !spec.showCursor() {
									return false
								}
								lines := carriageLinesMemo.Get()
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

func renderCapsuleInjecting(
	tr *i18n.Translator,
	snapSig *ui.Signal[domain.AppSnapshot],
	stageElapsed func() time.Duration,
	lang func() domain.Language,
) {
	hasStage := func() bool {
		return snapSig.Get().Capsule.Stage != domain.StageNone
	}
	hasThreeSteps := func() bool {
		return stageTotalSteps(snapSig.Get()) == 3
	}

	ui.Row().Style(
		style.Direction(style.Horizontal),
		style.Align(style.Center),
		style.Justify(style.Center),
		style.Height(44),
		style.Padding(0, 14),
		style.Gap(8),
	).Children(func() {
		ui.Show(func() bool { return !hasStage() }, func() {
			ActivityDots(style.Palette.Accent)
		})
		ui.Show(hasStage, func() {
			StageStepBar(func() stageStepState {
				s := snapSig.Get()
				d := stageElapsed()
				total := stageTotalSteps(s)
				return stageStepState{
					step:   total - 1,
					total:  total,
					accent: style.Palette.Accent,
					warn:   isSlowStage(d),
				}
			}, func() string { return tr.T(lang(), "capsule.stage.stepInject") })
		})

		ui.Text(func() string {
			return stagePrimaryLabel(tr, lang(), snapSig.Get().Capsule)
		}).
			Style(
				style.FontSize(13),
				style.FontWeight(style.Semibold),
				style.TextColor(style.Palette.Text),
				style.NoWrap(true),
				style.MaxLines(1),
			)

		capsuleStageElapsedBadge(tr, stageElapsed, lang)

		ui.Show(hasStage, func() {
			ui.Box().Style(
				style.Width(1),
				style.Height(12),
				style.Background(colorDivider),
				style.NoShrink(true),
			)
			ui.Row().Style(
				style.Direction(style.Horizontal),
				style.Align(style.Center),
				style.Gap(4),
				style.NoShrink(true),
			).Children(func() {
				ui.Text(func() string { return tr.T(lang(), "capsule.stage.stepSTT") }).Style(
					style.FontSize(10.5),
					style.FontWeight(style.Medium),
					style.TextColor(colorStepIdleFg),
					style.NoWrap(true),
					style.MaxLines(1),
				)
				ui.Show(hasThreeSteps, func() {
					ui.Text("›").Style(
						style.FontSize(10.5),
						style.TextColor(colorStageSep),
						style.NoWrap(true),
						style.MaxLines(1),
					)
					ui.Text(func() string {
						if snapSig.Get().Capsule.Mode == domain.HotkeyTranslate {
							return tr.T(lang(), "capsule.stage.stepTranslate")
						}
						return tr.T(lang(), "capsule.stage.stepPolish")
					}).Style(
						style.FontSize(10.5),
						style.FontWeight(style.Medium),
						style.TextColor(colorStepIdleFg),
						style.NoWrap(true),
						style.MaxLines(1),
					)
				})
				ui.Text("›").Style(
					style.FontSize(10.5),
					style.TextColor(colorStageSep),
					style.NoWrap(true),
					style.MaxLines(1),
				)
				ui.Box().Style(
					style.Padding(1, 6),
					style.Radius(999),
					style.Background(colorStepActiveBg),
					style.NoShrink(true),
				).Children(func() {
					ui.Text(func() string { return tr.T(lang(), "capsule.stage.stepInject") }).Style(
						style.FontSize(10.5),
						style.FontWeight(style.Semibold),
						style.TextColor(colorStepActiveFg),
						style.NoWrap(true),
						style.MaxLines(1),
					)
				})
			})
		})
	})
}

func bindStageElapsed(c *ui.Context, snapSig *ui.Signal[domain.AppSnapshot]) func() time.Duration {
	tick := ui.NewSignal(0)
	var cancel func()
	stopTimer := func() {
		if cancel != nil {
			cancel()
			cancel = nil
		}
	}
	scheduleTimer := func() {
		if cancel != nil {
			return
		}
		cancel = c.After(stageTimerTickInterval, func() {
			cancel = nil
			tick.Set(tick.Get() + 1)
		})
	}
	ui.OnCleanup(stopTimer)

	var anchorStarted time.Time
	var anchorWall time.Time
	var anchorUI time.Time

	isTimedStage := func(cs domain.CapsuleState) bool {
		if cs.Stage == domain.StageNone || cs.StageStartedAt.IsZero() {
			return false
		}
		switch cs.Phase {
		case domain.CapsuleListening, domain.CapsuleTranscribing, domain.CapsulePolishing, domain.CapsuleInjecting:
			return true
		default:
			return false
		}
	}

	elapsed := ui.NewMemo(func() time.Duration {
		cs := snapSig.Get().Capsule
		if !isTimedStage(cs) {
			anchorStarted = time.Time{}
			return 0
		}
		_ = tick.Get()
		if !cs.StageStartedAt.Equal(anchorStarted) {
			anchorStarted = cs.StageStartedAt
			anchorWall = stageWallClock()
			anchorUI = c.Now()
		}
		uiDelta := c.Now().Sub(anchorUI)
		if uiDelta < 0 {
			uiDelta = 0
		}
		d := anchorWall.Add(uiDelta).Sub(cs.StageStartedAt)
		if d < 0 {
			return 0
		}
		return d.Truncate(100 * time.Millisecond)
	})

	ui.Effect(func() {
		cs := snapSig.Get().Capsule
		_ = tick.Get()
		if isTimedStage(cs) {
			scheduleTimer()
		} else {
			stopTimer()
		}
	})

	return elapsed.Get
}

func formatStageSeconds(d time.Duration) string {
	if d < stageShowElapsedAfter {
		return ""
	}
	tenths := int(d / (100 * time.Millisecond))
	return fmt.Sprintf("%d.%ds", tenths/10, tenths%10)
}

func isSlowStage(d time.Duration) bool {
	return d >= stageSlowThreshold
}

func isListeningHintStage(stage domain.CapsuleStage) bool {
	switch stage {
	case domain.StageSTTConnecting, domain.StageSTTWaiting, domain.StageStoppingAudio:
		return true
	default:
		return false
	}
}

func stageTotalSteps(snap domain.AppSnapshot) int {
	cs := snap.Capsule
	if snap.Settings.AutoPolish || cs.Mode == domain.HotkeyTranslate ||
		cs.Phase == domain.CapsulePolishing ||
		cs.Stage == domain.StageCanvasFinalizing ||
		cs.Stage == domain.StageAIWaiting ||
		cs.Stage == domain.StageAIStreaming ||
		cs.PolishedText != "" {
		return 3
	}
	return 2
}

func stagePrimaryLabel(tr *i18n.Translator, lang domain.Language, cs domain.CapsuleState) string {
	switch cs.Stage {
	case domain.StageStoppingAudio:
		return tr.T(lang, "capsule.stage.stoppingAudio")
	case domain.StageSTTConnecting:
		if d := strings.TrimSpace(cs.StageDetail); d != "" {
			return tr.T(lang, "capsule.stage.sttConnectingDetail", d)
		}
		return tr.T(lang, "capsule.stage.sttConnecting")
	case domain.StageSTTWaiting:
		return tr.T(lang, "capsule.stage.sttWaiting")
	case domain.StageSTTFinalizing:
		return tr.T(lang, "capsule.stage.sttFinalizing")
	case domain.StageSTTFallback:
		return tr.T(lang, "capsule.stage.sttFallback")
	case domain.StageCanvasFinalizing:
		return tr.T(lang, "capsule.stage.canvasFinalizing")
	case domain.StageAIWaiting:
		if cs.Mode == domain.HotkeyTranslate {
			return tr.T(lang, "capsule.stage.aiWaitingTranslate")
		}
		return tr.T(lang, "capsule.stage.aiWaiting")
	case domain.StageAIStreaming:
		if cs.Mode == domain.HotkeyTranslate {
			return tr.T(lang, "capsule.stage.aiStreamingTranslate")
		}
		return tr.T(lang, "capsule.stage.aiStreaming")
	case domain.StageInjecting:
		return tr.T(lang, "capsule.stage.injecting")
	}

	switch cs.Phase {
	case domain.CapsuleTranscribing:
		return tr.T(lang, "capsule.transcribing")
	case domain.CapsulePolishing:
		if cs.Mode == domain.HotkeyTranslate {
			return tr.T(lang, "capsule.translating")
		}
		return tr.T(lang, "capsule.polishing")
	case domain.CapsuleInjecting:
		return tr.T(lang, "capsule.injecting")
	default:
		return ""
	}
}

func capsuleListeningStagePill(
	tr *i18n.Translator,
	snapSig *ui.Signal[domain.AppSnapshot],
	stageElapsed func() time.Duration,
	lang func() domain.Language,
) {
	ui.Row().
		Style(
			style.Direction(style.Horizontal),
			style.Align(style.Center),
			style.Gap(5),
			style.Padding(3, 8),
			style.Radius(999),
			style.Background(colorStageAmberBg),
			style.BorderWidth(1),
			style.BorderColor(colorStageAmberBdr),
			style.NoShrink(true),
		).
		Children(func() {
			ui.Box().Style(
				style.Width(5),
				style.Height(5),
				style.Radius(2.5),
				style.Background(colorStageAmberDot),
				style.NoShrink(true),
			)
			ui.Text(func() string {
				cs := snapSig.Get().Capsule
				base := stagePrimaryLabel(tr, lang(), cs)
				if cs.Stage == domain.StageSTTConnecting {
					return base
				}
				if sec := formatStageSeconds(stageElapsed()); sec != "" {
					return base + " · " + sec
				}
				return base
			}).Style(
				style.FontSize(10.5),
				style.FontWeight(style.Semibold),
				style.FontFeatures("tnum"),
				style.TextColor(colorStageAmberFg),
				style.SingleLine(true),
				style.MaxLines(1),
				style.MaxWidth(156),
				style.Ellipsis("…"),
			)
		})
}

func capsuleStageElapsedBadge(
	tr *i18n.Translator,
	stageElapsed func() time.Duration,
	lang func() domain.Language,
) {
	hasElapsed := func() bool {
		return formatStageSeconds(stageElapsed()) != ""
	}
	slow := func() bool {
		return isSlowStage(stageElapsed())
	}

	ui.Show(hasElapsed, func() {
		ui.Row().Style(
			style.Direction(style.Horizontal),
			style.Align(style.Center),
			style.NoShrink(true),
			style.Dynamic(func() style.Attr {
				if slow() {
					return style.Of(
						style.Padding(2, 7),
						style.Radius(999),
						style.Background(colorStageAmberBg),
						style.BorderWidth(1),
						style.BorderColor(colorStageAmberBdr),
					)
				}
				return style.Of(
					style.Padding(1.5, 6),
					style.Radius(999),
					style.Background(colorChipBg),
					style.BorderWidth(1),
					style.BorderColor(colorChipBorder),
				)
			}),
		).Children(func() {
			ui.Text(func() string {
				d := stageElapsed()
				sec := formatStageSeconds(d)
				if sec == "" {
					return ""
				}
				if isSlowStage(d) {
					return sec + " · " + tr.T(lang(), "capsule.stage.slow")
				}
				return sec
			}).Style(
				style.FontFeatures("tnum"),
				style.NoWrap(true),
				style.MaxLines(1),
				style.NoShrink(true),
				style.Dynamic(func() style.Attr {
					if slow() {
						return style.Of(
							style.FontSize(10.5),
							style.FontWeight(style.Semibold),
							style.TextColor(colorStageAmberFg),
						)
					}
					return style.Of(
						style.FontSize(10.5),
						style.FontWeight(style.Medium),
						style.TextColor(colorStageTimerFg),
					)
				}),
			)
		})
	})
}

type stageStepState struct {
	step   int
	total  int
	accent style.Color
	warn   bool
}

// StageStepBar draws a compact 2- or 3-segment micro-progress indicator
// (STT -> Polish -> Insert) with a softly breathing active pill.
func StageStepBar(stateFn func() stageStepState, label func() string) ui.Element {
	el := ui.Box().
		Label(label).
		Style(style.Width(28), style.Height(14), style.NoShrink(true))

	st := stageStepState{step: 0, total: 3, accent: style.Palette.Accent}

	el.Draw(func(p *ui.Painter, r ui.Rect) {
		total := st.total
		if total < 2 {
			total = 2
		}
		activeIdx := max(0, min(st.step, total-1))

		pulse := float32(0.75)
		if !p.ReduceMotion() {
			p.AnimationFrame()
			phase := float64(p.Now().UnixMilli()%1200) / 1200.0
			pulse = float32(0.5 - 0.5*math.Cos(phase*2*math.Pi))
		}

		activeColor := p.Theme().Resolve(st.accent)
		if st.warn {
			activeColor = p.Theme().Resolve(colorStageAmberDot)
		}
		doneColor := p.Theme().Resolve(colorStepDoneDot)
		idleColor := p.Theme().Resolve(colorStepIdleDot)

		dotSize := float32(4.0)
		activeW := float32(10.0)
		gap := float32(3.5)
		totalW := activeW + float32(total-1)*dotSize + float32(total-1)*gap
		x := r.X + (r.W-totalW)/2
		cy := r.Y + r.H/2

		for i := range total {
			switch {
			case i < activeIdx:
				p.Fill(ui.Rect{X: x, Y: cy - dotSize/2, W: dotSize, H: dotSize}, doneColor.Alpha(0.85), dotSize/2)
				x += dotSize + gap
			case i == activeIdx:
				// Soft glow halo behind the active step capsule.
				haloPad := float32(1.4)
				p.Fill(
					ui.Rect{X: x - haloPad, Y: cy - dotSize/2 - haloPad, W: activeW + haloPad*2, H: dotSize + haloPad*2},
					activeColor.Alpha(0.14+0.12*pulse),
					(dotSize+haloPad*2)/2,
				)
				p.Fill(
					ui.Rect{X: x, Y: cy - dotSize/2, W: activeW, H: dotSize},
					activeColor.Alpha(0.68+0.32*pulse),
					dotSize/2,
				)
				x += activeW + gap
			default:
				p.Fill(ui.Rect{X: x, Y: cy - dotSize/2, W: dotSize, H: dotSize}, idleColor, dotSize/2)
				x += dotSize + gap
			}
		}
	})

	ui.Effect(func() {
		st = stateFn()
		el.Repaint()
	})

	return el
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

type recoveryTitleKind uint8

const (
	recoveryTitleCopied recoveryTitleKind = iota
	recoveryTitleSecureField
	recoveryTitlePending
)

func classifyRecoveryTitle(cs domain.CapsuleState) recoveryTitleKind {
	if cs.Message.Key == "capsule.errors.secure_field" {
		return recoveryTitleSecureField
	}
	if cs.CopiedToClipboard {
		return recoveryTitleCopied
	}
	return recoveryTitlePending
}

func formatRecoveryTitle(tr *i18n.Translator, lang domain.Language, cs domain.CapsuleState) string {
	switch classifyRecoveryTitle(cs) {
	case recoveryTitleSecureField:
		return tr.T(lang, "capsule.errors.secure_field")
	case recoveryTitleCopied:
		return tr.T(lang, "capsule.recoveryCopied")
	default:
		return tr.T(lang, "capsule.recoveryPending")
	}
}

func formatReturnAppLabel(tr *i18n.Translator, lang domain.Language, appName string) string {
	name := strings.TrimSpace(appName)
	if name == "" {
		return tr.T(lang, "capsule.returnToOriginalApp")
	}
	return tr.T(lang, "capsule.returnToApp", name)
}

func capsuleReturnAppButton(
	tr *i18n.Translator,
	snapSig *ui.Signal[domain.AppSnapshot],
	lang func() domain.Language,
	onClick func(),
) {
	labelFn := func() string {
		return formatReturnAppLabel(tr, lang(), snapSig.Get().Capsule.ReturnAppName)
	}
	ui.ButtonBase().
		Label(labelFn).
		OnClick(onClick).
		Style(
			style.Direction(style.Horizontal),
			style.Align(style.Center),
			style.Gap(4),
			style.Padding(3, 8),
			style.Radius(999),
			style.Background(colorReturnBtnBg),
			style.BorderWidth(1),
			style.BorderColor(colorReturnBtnBorder),
			style.Cursor(style.CursorPointer),
			style.Hover(style.Background(colorReturnBtnHover)),
			style.Pressed(style.Background(colorReturnBtnPressed)),
			style.NoShrink(true),
		).
		Children(func() {
			drawIcon(iconReturn, 11, colorReturnBtnFg)
			ui.Text(labelFn).
				Style(
					style.FontSize(11),
					style.FontWeight(style.Semibold),
					style.TextColor(colorReturnBtnFg),
					style.SingleLine(true),
					style.MaxLines(1),
					style.MaxWidth(104),
					style.Ellipsis("…"),
				)
		})
}

func renderCapsuleManualCopy(
	tr *i18n.Translator,
	snapSig *ui.Signal[domain.AppSnapshot],
	lang func() domain.Language,
	onCopy func(),
	onInsertHere func(),
	onInsertOriginal func(),
	onClose func(),
) {
	titleKind := func() recoveryTitleKind {
		return classifyRecoveryTitle(snapSig.Get().Capsule)
	}
	hasOriginalTarget := func() bool {
		cs := snapSig.Get().Capsule
		return onInsertOriginal != nil && cs.FocusDrifted && strings.TrimSpace(cs.ReturnAppName) != ""
	}

	// Single crisp header: soft status micro-icon + short title + minimal close button.
	ui.Row().Style(
		style.Direction(style.Horizontal),
		style.Align(style.Center),
		style.Justify(style.SpaceBetween),
		style.Padding(7, 10, 6, 12),
		style.Gap(8),
	).Children(func() {
		ui.Row().Style(
			style.Direction(style.Horizontal),
			style.Align(style.Center),
			style.Gap(7),
			style.Grow(1),
			style.Width(0),
		).Children(func() {
			ui.Box().Style(
				style.Width(18),
				style.Height(18),
				style.Radius(9),
				style.Align(style.Center),
				style.Justify(style.Center),
				style.NoShrink(true),
				style.Dynamic(func() style.Attr {
					if titleKind() == recoveryTitleCopied {
						return style.Background(colorRecoveryCheckBg)
					}
					return style.Background(colorChipBg)
				}),
			).Children(func() {
				ui.DynamicOn(titleKind, func(kind recoveryTitleKind) {
					switch kind {
					case recoveryTitleCopied:
						drawIcon(iconCheck, 10.5, colorRecoveryCheckFg)
					case recoveryTitleSecureField:
						drawIcon(iconShield, 11, style.Palette.TextMuted)
					default:
						drawIcon(iconCopy, 10.5, style.Palette.TextMuted)
					}
				})
			})

			ui.Text(func() string {
				s := snapSig.Get()
				return formatRecoveryTitle(tr, lang(), s.Capsule)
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
		style.Margin(0, 12),
		style.Background(colorDivider),
	)

	// Compact preview (at most 2 clean lines on a light neutral surface).
	ui.Box().Style(
		style.Padding(6, 12, 6, 12),
		style.Align(style.Stretch),
	).Children(func() {
		ui.Box().Style(
			style.Padding(5, 9),
			style.Radius(8),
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
				style.MaxLines(2),
				style.Ellipsis("…"),
			)
		})
	})

	// Clean action row: quiet Copy on the left, primary Insert on the right.
	ui.Row().Style(
		style.Direction(style.Horizontal),
		style.Align(style.Center),
		style.Justify(style.SpaceBetween),
		style.Padding(0, 12, 8, 12),
		style.Gap(8),
	).Children(func() {
		// Quiet utility button in case the clipboard gets overwritten.
		ui.ButtonBase().
			Label(func() string { return tr.T(lang(), "common.copy") }).
			OnClick(onCopy).
			Style(
				style.Direction(style.Horizontal),
				style.Align(style.Center),
				style.Justify(style.Center),
				style.Height(28),
				style.Padding(0, 9),
				style.Gap(5),
				style.Radius(8),
				style.Background(style.Transparent),
				style.Cursor(style.CursorPointer),
				style.Hover(style.Background(colorChipBg)),
				style.Pressed(style.Background(colorChipHover)),
				style.NoShrink(true),
			).
			Children(func() {
				drawIcon(iconCopy, 11.5, style.Palette.TextMuted)
				ui.Text(func() string { return tr.T(lang(), "common.copy") }).
					Style(
						style.FontSize(11.5),
						style.FontWeight(style.Medium),
						style.TextColor(style.Palette.TextMuted),
						style.NoWrap(true),
						style.MaxLines(1),
					)
			})

		ui.DynamicOn(hasOriginalTarget, func(canReturn bool) {
			if canReturn {
				insertOriginalLabel := func() string {
					return tr.T(lang(), "capsule.insertBackToApp", strings.TrimSpace(snapSig.Get().Capsule.ReturnAppName))
				}
				ui.Row().Style(
					style.Direction(style.Horizontal),
					style.Align(style.Center),
					style.Gap(6),
					style.NoShrink(true),
				).Children(func() {
					ui.ButtonBase().
						Label(func() string { return tr.T(lang(), "capsule.insertCurrentShort") }).
						OnClick(onInsertHere).
						Style(
							style.Direction(style.Horizontal),
							style.Align(style.Center),
							style.Justify(style.Center),
							style.Height(28),
							style.Padding(0, 11),
							style.Gap(5),
							style.Radius(8),
							style.Background(colorChipBg),
							style.BorderWidth(1),
							style.BorderColor(colorChipBorder),
							style.Cursor(style.CursorPointer),
							style.Hover(style.Background(colorChipHover)),
							style.Pressed(style.Background(colorChipPressed)),
							style.NoShrink(true),
						).
						Children(func() {
							ui.Text(func() string { return tr.T(lang(), "capsule.insertCurrentShort") }).
								Style(
									style.FontSize(12),
									style.FontWeight(style.Medium),
									style.TextColor(style.Palette.Text),
									style.NoWrap(true),
									style.MaxLines(1),
								)
						})

					ui.ButtonBase().
						Label(insertOriginalLabel).
						OnClick(onInsertOriginal).
						Style(
							style.Direction(style.Horizontal),
							style.Align(style.Center),
							style.Justify(style.Center),
							style.Height(28),
							style.Padding(0, 12),
							style.Gap(5),
							style.Radius(8),
							style.Background(colorPrimaryBtnBg),
							style.Cursor(style.CursorPointer),
							style.Hover(style.Background(colorPrimaryBtnHover)),
							style.Pressed(style.Background(colorPrimaryBtnPressed)),
							style.NoShrink(true),
						).
						Children(func() {
							drawIcon(iconReturn, 12, colorPrimaryBtnText)
							ui.Text(insertOriginalLabel).
								Style(
									style.FontSize(12),
									style.FontWeight(style.Semibold),
									style.TextColor(colorPrimaryBtnText),
									style.SingleLine(true),
									style.MaxLines(1),
									style.MaxWidth(156),
									style.Ellipsis("…"),
								)
						})
				})
				return
			}

			ui.ButtonBase().
				Label(func() string { return tr.T(lang(), "capsule.insertHere") }).
				OnClick(onInsertHere).
				Style(
					style.Direction(style.Horizontal),
					style.Align(style.Center),
					style.Justify(style.Center),
					style.Height(28),
					style.Padding(0, 13),
					style.Gap(5),
					style.Radius(8),
					style.Background(colorPrimaryBtnBg),
					style.Cursor(style.CursorPointer),
					style.Hover(style.Background(colorPrimaryBtnHover)),
					style.Pressed(style.Background(colorPrimaryBtnPressed)),
					style.NoShrink(true),
				).
				Children(func() {
					drawIcon(iconInsert, 12, colorPrimaryBtnText)
					ui.Text(func() string { return tr.T(lang(), "capsule.insertHere") }).
						Style(
							style.FontSize(12),
							style.FontWeight(style.Semibold),
							style.TextColor(colorPrimaryBtnText),
							style.NoWrap(true),
							style.MaxLines(1),
						)
				})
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

func capsuleVisualBadge(
	tr *i18n.Translator,
	snapSig *ui.Signal[domain.AppSnapshot],
	lang func() domain.Language,
) {
	ui.Show(func() bool {
		return snapSig.Get().Capsule.VisualCount > 0
	}, func() {
		ui.Row().
			Label(func() string {
				return tr.T(lang(), "screen.select.visualCount", snapSig.Get().Capsule.VisualCount)
			}).
			Style(
				style.Direction(style.Horizontal),
				style.Align(style.Center),
				style.Gap(4),
				style.Padding(3, 8),
				style.Radius(999),
				style.Background(colorLiveTagBg),
				style.BorderWidth(1),
				style.BorderColor(colorChipBorder),
				style.NoShrink(true),
			).
			Children(func() {
				drawIcon(iconImage, 11, colorLiveTagText)
				ui.Text(func() string {
					return fmt.Sprintf("%d", snapSig.Get().Capsule.VisualCount)
				}).Style(
					style.FontSize(10.5),
					style.FontWeight(style.Semibold),
					style.FontFeatures("tnum"),
					style.TextColor(colorLiveTagText),
					style.NoWrap(true),
					style.MaxLines(1),
				)
			})
	})
}

func capsuleRoutePill(
	tr *i18n.Translator,
	snapSig *ui.Signal[domain.AppSnapshot],
	lang func() domain.Language,
) {
	ui.Row().
		Style(style.Dynamic(func() style.Attr {
			_, localOnly := formatCapsuleRouteBadge(tr, lang(), snapSig.Get())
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
					_, localOnly := formatCapsuleRouteBadge(tr, lang(), snapSig.Get())
					if localOnly {
						return style.Background(colorRouteLocalFg)
					}
					return style.Background(colorRouteCloudFg)
				}),
			)
			ui.Text(func() string {
				lbl, _ := formatCapsuleRouteBadge(tr, lang(), snapSig.Get())
				return lbl
			}).
				Style(
					style.FontSize(10.5),
					style.FontWeight(style.Medium),
					style.SingleLine(true),
					style.MaxLines(1),
					style.MaxWidth(210),
					style.Ellipsis("…"),
					style.Dynamic(func() style.Attr {
						_, localOnly := formatCapsuleRouteBadge(tr, lang(), snapSig.Get())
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

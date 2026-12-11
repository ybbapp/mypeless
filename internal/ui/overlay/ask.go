package overlay

import (
	"context"
	"errors"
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

type quickPrompt struct {
	Label  string
	Prompt string
}

type askMsgRef struct {
	Key  string
	Role domain.AskRole
}

// NewAskView builds the reactive MyGo UI view for the floating Ask panel.
func NewAskView(ctrl domain.Controller, tr *i18n.Translator) func() {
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

		draft := ui.NewSignal("")
		selectionExpanded := ui.NewSignal(false)
		targetChanged := ui.NewSignal(false)
		copiedNotice := ui.NewSignal(false)
		actionError := ui.NewSignal("")
		var cancelCopiedTimer func()
		var inputEl *ui.TextInputElement
		scrollState := ui.NewScrollState()

		lang := func() domain.Language {
			return snapSig.Get().Settings.Language
		}

		currentAsk := func() *domain.AskSession {
			return snapSig.Get().Ask
		}

		// Reset ephemeral panel UI state when a new Ask session starts.
		ui.Watch(func() string {
			if a := snapSig.Get().Ask; a != nil {
				return a.ID
			}
			return ""
		}, func(id, prev string) {
			if id == prev {
				return
			}
			selectionExpanded.Set(false)
			targetChanged.Set(false)
			copiedNotice.Set(false)
			actionError.Set("")
			if id != "" {
				draft.Set("")
				if inputEl != nil {
					inputEl.Focus()
				}
			}
		})

		// Keep conversation scrolled to the latest message/token.
		ui.Watch(func() int {
			a := snapSig.Get().Ask
			if a == nil {
				return 0
			}
			total := len(a.Messages) * 100000
			if len(a.Messages) > 0 {
				total += len(a.Messages[len(a.Messages)-1].Text)
			}
			if a.Phase == domain.AskThinking {
				total += 1
			}
			return total
		}, func(n, prev int) {
			if n > 0 && n != prev {
				scrollState.ScrollTo(0, math.MaxFloat32)
			}
		})

		showCopied := func() {
			if cancelCopiedTimer != nil {
				cancelCopiedTimer()
			}
			copiedNotice.Set(true)
			cancelCopiedTimer = c.After(2*time.Second, func() {
				copiedNotice.Set(false)
			})
		}

		submitQuestion := func(question string) {
			question = strings.TrimSpace(question)
			a := currentAsk()
			if a == nil || question == "" {
				return
			}
			sessionID := a.ID
			targetChanged.Set(false)
			actionError.Set("")
			go func() {
				_ = ctrl.SubmitAsk(context.Background(), sessionID, question)
			}()
		}

		submitDraft := func() {
			q := strings.TrimSpace(draft.Peek())
			if q == "" {
				return
			}
			a := currentAsk()
			if a == nil || a.Phase == domain.AskThinking || a.Phase == domain.AskStreaming || a.Phase == domain.AskListening {
				return
			}
			draft.Set("")
			submitQuestion(q)
		}

		cancelAsk := func() {
			a := currentAsk()
			if a == nil {
				return
			}
			sessionID := a.ID
			go func() {
				_ = ctrl.CancelAsk(context.Background(), sessionID)
			}()
		}

		closeAsk := func() {
			a := currentAsk()
			if a == nil {
				return
			}
			sessionID := a.ID
			go func() {
				_ = ctrl.CloseAsk(context.Background(), sessionID)
			}()
		}

		handleEscape := func() {
			a := currentAsk()
			if a == nil {
				return
			}
			if a.Phase == domain.AskThinking || a.Phase == domain.AskStreaming {
				cancelAsk()
				return
			}
			closeAsk()
		}

		executeAction := func(action domain.AskAction) {
			a := currentAsk()
			if a == nil {
				return
			}
			msg, ok := latestAssistantMessage(a)
			if !ok {
				return
			}
			sessionID := a.ID
			messageID := msg.ID
			answerText := msg.Text
			actionError.Set("")

			go func() {
				res, err := ctrl.ExecuteAskAction(context.Background(), domain.AskActionRequest{
					SessionID: sessionID,
					MessageID: messageID,
					Action:    action,
				})
				c.Post(func() {
					if errors.Is(err, domain.ErrTargetChanged) {
						targetChanged.Set(true)
						if res.Status == domain.OutputCopied {
							showCopied()
						}
						return
					}
					if err != nil {
						if action == domain.AskCopy && answerText != "" {
							c.WriteClipboard(answerText)
							showCopied()
							return
						}
						actionError.Set(err.Error())
						return
					}
					if action == domain.AskCopy || res.Status == domain.OutputCopied {
						targetChanged.Set(false)
						showCopied()
					}
				})
			}()
		}

		ui.Shortcut(0, ui.KeyEscape, handleEscape)

		// Transparent outer frame leaves room for the floating card's shadow.
		ui.Column().
			Style(
				style.Width(style.Fill),
				style.Height(style.Fill),
				style.Padding(12),
			).
			Children(func() {
				ui.Show(func() bool { return snapSig.Get().Ask != nil }, func() {
					ui.Column().
						Label("Ask Panel").
						Style(
							style.Width(style.Fill),
							style.Height(style.Fill),
							style.Background(colorPanelBg),
							style.BorderWidth(1),
							style.BorderColor(colorPanelBorder),
							style.Radius(16),
							style.Shadow(style.BoxShadow{X: 0, Y: 10, Blur: 28, Spread: 0, Color: colorShadow}),
							style.Overflow(style.Clip),
						).
						Children(func() {
							renderAskHeader(tr, snapSig, lang, closeAsk)
							renderAskSelectionCard(tr, snapSig, lang, selectionExpanded)
							renderAskMessagesArea(tr, snapSig, lang, scrollState, submitQuestion)
							renderAskTargetChangedBanner(tr, snapSig, lang, targetChanged, copiedNotice, func() {
								executeAction(domain.AskCopy)
							})
							renderAskActionErrorBanner(actionError)
							renderAskActionsBar(tr, snapSig, lang, copiedNotice, executeAction)
							renderAskInputBar(tr, snapSig, lang, draft, &inputEl, submitDraft, cancelAsk, handleEscape)
						})
				})
			})
	}
}

func renderAskHeader(
	tr *i18n.Translator,
	snapSig *ui.Signal[domain.AppSnapshot],
	lang func() domain.Language,
	onClose func(),
) {
	ui.Row().
		Style(
			style.Width(style.Fill),
			style.Padding(10, 14),
			style.Gap(8),
			style.Align(style.Center),
			style.BorderWidth(0, 0, 1, 0),
			style.BorderColor(style.Palette.Border),
			style.NoShrink(true),
		).
		Children(func() {
			// Draggable header area.
			ui.Row().
				DragWindow().
				Style(
					style.Grow(1),
					style.Align(style.Center),
					style.Gap(8),
					style.MinWidth(0),
				).
				Children(func() {
					drawIcon(iconSparkle, 15, style.Palette.Accent)

					ui.Text(func() string { return tr.T(lang(), "ask.title") }).
						Style(
							style.FontSize(14),
							style.FontWeight(style.Semibold),
							style.TextColor(style.Palette.Text),
							style.NoWrap(true),
							style.MaxLines(1),
						)

					ui.Show(func() bool {
						a := snapSig.Get().Ask
						return a != nil && strings.TrimSpace(a.Target.AppName) != ""
					}, func() {
						ui.Box().
							Style(
								style.Padding(2, 8),
								style.Radius(8),
								style.Background(colorBadgeBg),
								style.NoShrink(true),
							).
							Children(func() {
								ui.Text(func() string {
									if a := snapSig.Get().Ask; a != nil {
										return a.Target.AppName
									}
									return ""
								}).
									Style(
										style.FontSize(11),
										style.FontWeight(style.Medium),
										style.TextColor(colorBadgeText),
										style.NoWrap(true),
										style.MaxLines(1),
										style.MaxWidth(150),
										style.Ellipsis("…"),
									)
							})
					})

					ui.Spacer()

					ui.Show(func() bool {
						a := snapSig.Get().Ask
						return a != nil && a.Phase != domain.AskReady
					}, func() {
						ui.Text(func() string {
							a := snapSig.Get().Ask
							if a == nil {
								return ""
							}
							return askPhaseLabel(tr, lang(), a.Phase)
						}).
							Style(style.Dynamic(func() style.Attr {
								col := style.Palette.TextMuted
								if a := snapSig.Get().Ask; a != nil {
									switch a.Phase {
									case domain.AskStreaming, domain.AskThinking, domain.AskListening:
										col = style.Palette.Accent
									case domain.AskComplete:
										col = style.Palette.Success
									case domain.AskFailed:
										col = style.Palette.Danger
									}
								}
								return style.Of(
									style.FontSize(11),
									style.FontWeight(style.Medium),
									style.TextColor(col),
									style.NoWrap(true),
									style.MaxLines(1),
								)
							}))
					})
				})

			ui.ButtonBase().
				Label(func() string { return tr.T(lang(), "ask.close") }).
				OnClick(onClose).
				Style(
					style.Width(26),
					style.Height(26),
					style.Radius(8),
					style.Align(style.Center),
					style.Justify(style.Center),
					style.Hover(style.Background(style.Palette.SurfaceHover)),
					style.Pressed(style.Background(style.Palette.SurfacePressed)),
					style.NoShrink(true),
				).
				Children(func() {
					drawIcon(iconClose, 12, style.Palette.TextMuted)
				})
		})
}

func renderAskSelectionCard(
	tr *i18n.Translator,
	snapSig *ui.Signal[domain.AppSnapshot],
	lang func() domain.Language,
	expanded *ui.Signal[bool],
) {
	ui.Show(func() bool {
		a := snapSig.Get().Ask
		return a != nil && strings.TrimSpace(a.Target.SelectedText) != ""
	}, func() {
		ui.Column().
			Style(
				style.Margin(10, 14, 0, 14),
				style.Padding(8, 10),
				style.Gap(4),
				style.Radius(10),
				style.Background(colorCardBg),
				style.BorderWidth(1),
				style.BorderColor(colorCardBorder),
				style.NoShrink(true),
			).
			Children(func() {
				ui.Row().
					Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(6)).
					Children(func() {
						ui.Text(func() string { return tr.T(lang(), "ask.usingSelectedText") }).
							Style(
								style.FontSize(11),
								style.FontWeight(style.Semibold),
								style.TextColor(style.Palette.Accent),
								style.Grow(1),
							)

						ui.ButtonBase().
							Label(func() string {
								if expanded.Get() {
									return tr.T(lang(), "settings.diagnosticsHideDetails")
								}
								return tr.T(lang(), "settings.diagnosticsDetails")
							}).
							OnClick(func() {
								expanded.Set(!expanded.Peek())
							}).
							Style(
								style.Padding(2, 6),
								style.Radius(6),
								style.Gap(4),
								style.Hover(style.Background(style.Palette.SurfaceHover)),
							).
							Children(func() {
								ui.Text(func() string {
									if expanded.Get() {
										return tr.T(lang(), "settings.diagnosticsHideDetails")
									}
									return tr.T(lang(), "settings.diagnosticsDetails")
								}).
									Style(
										style.FontSize(11),
										style.FontWeight(style.Medium),
										style.TextColor(style.Palette.TextMuted),
									)
								ui.Show(expanded, func() {
									drawIcon(iconChevronUp, 10, style.Palette.TextMuted)
								}, func() {
									drawIcon(iconChevronDown, 10, style.Palette.TextMuted)
								})
							})
					})

				ui.Show(expanded, func() {
					ui.ScrollView().
						Style(style.Width(style.Fill), style.MaxHeight(120)).
						Children(func() {
							ui.Text(func() string {
								if a := snapSig.Get().Ask; a != nil {
									return a.Target.SelectedText
								}
								return ""
							}).
								Style(
									style.FontSize(12),
									style.LineHeight(1.4),
									style.TextColor(style.Palette.Text),
								)
						})
				}, func() {
					ui.Text(func() string {
						if a := snapSig.Get().Ask; a != nil {
							return truncateSelectionPreview(a.Target.SelectedText, 140)
						}
						return ""
					}).
						Style(
							style.FontSize(12),
							style.LineHeight(1.35),
							style.TextColor(style.Palette.TextMuted),
							style.MaxLines(2),
							style.Ellipsis("…"),
						)
				})
			})
	})
}

func renderAskMessagesArea(
	tr *i18n.Translator,
	snapSig *ui.Signal[domain.AppSnapshot],
	lang func() domain.Language,
	scrollState *ui.ScrollState,
	submitQuestion func(string),
) {
	msgRefs := ui.NewMemoFunc(func() []askMsgRef {
		a := snapSig.Get().Ask
		if a == nil || len(a.Messages) == 0 {
			return nil
		}
		refs := make([]askMsgRef, len(a.Messages))
		for i, m := range a.Messages {
			refs[i] = askMsgRef{
				Key:  askMessageKey(a.ID, i, m),
				Role: m.Role,
			}
		}
		return refs
	}, slices.Equal)

	ui.ScrollView().
		TrackScroll(scrollState).
		Style(
			style.Width(style.Fill),
			style.Grow(1),
			style.MinHeight(0),
			style.Padding(12, 14),
		).
		Children(func() {
			ui.Column().
				Style(style.Width(style.Fill), style.Gap(10)).
				Children(func() {
					// Empty conversation state + quick prompt chips.
					ui.Show(func() bool {
						a := snapSig.Get().Ask
						return a != nil && len(a.Messages) == 0
					}, func() {
						ui.Column().
							Style(style.Width(style.Fill), style.Gap(10), style.Padding(6, 0)).
							Children(func() {
								ui.Text(func() string {
									a := snapSig.Get().Ask
									if a != nil && a.Phase == domain.AskListening {
										return tr.T(lang(), "ask.voiceQuestionDesc")
									}
									return tr.T(lang(), "ask.ready")
								}).
									Style(
										style.FontSize(13),
										style.TextColor(style.Palette.TextMuted),
									)

								ui.Show(func() bool {
									a := snapSig.Get().Ask
									return a != nil && a.Phase == domain.AskReady
								}, func() {
									ui.Row().
										Style(style.Width(style.Fill), style.Wrap(true), style.Gap(6)).
										Children(func() {
											ui.DynamicOn(lang, func(l domain.Language) {
												for _, qp := range localizedQuickPrompts(tr, l) {
													prompt := qp
													ui.ButtonBase().
														Label(prompt.Label).
														OnClick(func() { submitQuestion(prompt.Prompt) }).
														Style(
															style.Padding(5, 11),
															style.Radius(14),
															style.Background(colorChipBg),
															style.BorderWidth(1),
															style.BorderColor(colorChipBorder),
															style.Hover(style.Background(colorChipHover)),
														).
														Children(func() {
															ui.Text(prompt.Label).
																Style(
																	style.FontSize(12),
																	style.FontWeight(style.Medium),
																	style.TextColor(style.Palette.Text),
																	style.NoWrap(true),
																	style.MaxLines(1),
																)
														})
												}
											})
										})
								})
							})
					})

					// Multi-turn messages list.
					ui.For(msgRefs.Get, func(r askMsgRef) string { return r.Key }, func(ref askMsgRef) {
						msgText := func() string {
							a := snapSig.Get().Ask
							if a == nil {
								return ""
							}
							for i, m := range a.Messages {
								if askMessageKey(a.ID, i, m) == ref.Key {
									return m.Text
								}
							}
							return ""
						}

						if ref.Role == domain.AskRoleUser {
							ui.Column().
								Style(
									style.AlignSelf(style.End),
									style.MaxWidth(style.Percent(85)),
									style.Padding(8, 12),
									style.Radius(12),
									style.Background(colorUserBubbleBg),
								).
								Children(func() {
									ui.Text(msgText).
										Style(
											style.FontSize(13),
											style.LineHeight(1.4),
											style.TextColor(colorUserBubbleTxt),
										)
								})
						} else {
							ui.Column().
								Style(
									style.AlignSelf(style.Start),
									style.MaxWidth(style.Percent(92)),
									style.Padding(10, 12),
									style.Gap(4),
									style.Radius(12),
									style.Background(colorAsstBubbleBg),
									style.BorderWidth(1),
									style.BorderColor(colorAsstBubbleBdr),
								).
								Children(func() {
									ui.Text(func() string { return tr.T(lang(), "ask.answerLabel") }).
										Style(
											style.FontSize(11),
											style.FontWeight(style.Semibold),
											style.TextColor(style.Palette.TextMuted),
										)
									ui.Text(msgText).
										Style(
											style.FontSize(13),
											style.LineHeight(1.45),
											style.TextColor(style.Palette.Text),
										)
								})
						}
					})

					// Thinking indicator bubble.
					ui.Show(func() bool {
						a := snapSig.Get().Ask
						return a != nil && a.Phase == domain.AskThinking
					}, func() {
						ui.Row().
							Style(
								style.AlignSelf(style.Start),
								style.Padding(8, 12),
								style.Gap(8),
								style.Align(style.Center),
								style.Radius(12),
								style.Background(colorAsstBubbleBg),
								style.BorderWidth(1),
								style.BorderColor(colorAsstBubbleBdr),
							).
							Children(func() {
								ActivityDots(style.Palette.Accent)
								ui.Text(func() string { return tr.T(lang(), "ask.thinking") }).
									Style(
										style.FontSize(12.5),
										style.FontWeight(style.Medium),
										style.TextColor(style.Palette.TextMuted),
									)
							})
					})

					// Error or status banner when phase is error or status key is present.
					ui.Show(func() bool {
						a := snapSig.Get().Ask
						return a != nil && (a.Phase == domain.AskFailed || a.Status.Key != "")
					}, func() {
						ui.Row().
							Style(style.Dynamic(func() style.Attr {
								bg, border := colorCardBg, colorCardBorder
								if a := snapSig.Get().Ask; a != nil && a.Phase == domain.AskFailed {
									bg, border = colorPillErrorBg, colorPillErrorBdr
								}
								return style.Of(
									style.Width(style.Fill),
									style.Padding(8, 10),
									style.Gap(8),
									style.Align(style.Center),
									style.Radius(10),
									style.Background(bg),
									style.BorderWidth(1),
									style.BorderColor(border),
								)
							})).
							Children(func() {
								ui.Show(func() bool {
									a := snapSig.Get().Ask
									return a != nil && a.Phase == domain.AskFailed
								}, func() {
									drawIcon(iconAlert, 14, colorPillErrText)
								})
								ui.Text(func() string {
									a := snapSig.Get().Ask
									if a == nil {
										return ""
									}
									fallback := ""
									if a.Phase == domain.AskFailed {
										fallback = "ask.error"
									}
									return translateMessage(tr, lang(), a.Status, fallback)
								}).
									Style(style.Dynamic(func() style.Attr {
										col := style.Palette.TextMuted
										if a := snapSig.Get().Ask; a != nil && a.Phase == domain.AskFailed {
											col = colorPillErrText
										}
										return style.Of(
											style.FontSize(12),
											style.TextColor(col),
											style.Grow(1),
										)
									}))
							})
					})
				})
		})
}

func renderAskTargetChangedBanner(
	tr *i18n.Translator,
	_ *ui.Signal[domain.AppSnapshot],
	lang func() domain.Language,
	targetChanged *ui.Signal[bool],
	copiedNotice *ui.Signal[bool],
	onCopy func(),
) {
	ui.Show(targetChanged, func() {
		ui.Row().
			Label("Target Changed Banner").
			Style(
				style.Margin(0, 14, 8, 14),
				style.Padding(8, 10),
				style.Gap(8),
				style.Align(style.Center),
				style.Radius(10),
				style.Background(colorWarnBg),
				style.BorderWidth(1),
				style.BorderColor(colorWarnBorder),
				style.NoShrink(true),
			).
			Children(func() {
				drawIcon(iconAlert, 15, colorWarnText)
				ui.Column().Style(style.Grow(1), style.Gap(2)).Children(func() {
					ui.Text(func() string { return tr.T(lang(), "errors.target_changed") }).
						Style(
							style.FontSize(12),
							style.FontWeight(style.Semibold),
							style.TextColor(colorWarnText),
						)
					ui.Text(func() string {
						if copiedNotice.Get() {
							return tr.T(lang(), "ask.targetChanged")
						}
						return tr.T(lang(), "ask.copyAnswer")
					}).
						Style(
							style.FontSize(11),
							style.TextColor(colorWarnText),
						)
				})
				ui.ButtonBase().
					Label(func() string { return tr.T(lang(), "common.copy") }).
					OnClick(onCopy).
					Style(
						style.Padding(4, 10),
						style.Radius(7),
						style.Background(style.Palette.Accent),
						style.Hover(style.Background(style.Palette.AccentHover)),
						style.Pressed(style.Background(style.Palette.AccentPressed)),
						style.NoShrink(true),
					).
					Children(func() {
						ui.Text(func() string { return tr.T(lang(), "common.copy") }).
							Style(
								style.FontSize(12),
								style.FontWeight(style.Semibold),
								style.TextColor(style.Palette.AccentText),
								style.NoWrap(true),
								style.MaxLines(1),
							)
					})
			})
	})
}

func renderAskActionErrorBanner(actionError *ui.Signal[string]) {
	ui.Show(func() bool { return actionError.Get() != "" }, func() {
		ui.Box().
			Style(
				style.Margin(0, 14, 8, 14),
				style.Padding(6, 10),
				style.Radius(8),
				style.Background(colorPillErrorBg),
				style.BorderWidth(1),
				style.BorderColor(colorPillErrorBdr),
				style.NoShrink(true),
			).
			Children(func() {
				ui.Text(actionError).
					Style(style.FontSize(11.5), style.TextColor(colorPillErrText))
			})
	})
}

func renderAskActionsBar(
	tr *i18n.Translator,
	snapSig *ui.Signal[domain.AppSnapshot],
	lang func() domain.Language,
	copiedNotice *ui.Signal[bool],
	executeAction func(domain.AskAction),
) {
	canShowActions := func() bool {
		a := snapSig.Get().Ask
		if a == nil {
			return false
		}
		if a.Phase != domain.AskComplete && a.Phase != domain.AskCancelled && a.Phase != domain.AskFailed {
			return false
		}
		msg, ok := latestAssistantMessage(a)
		return ok && strings.TrimSpace(msg.Text) != ""
	}

	hasAction := func(action domain.AskAction) bool {
		a := snapSig.Get().Ask
		if a == nil {
			return false
		}
		if len(a.Actions) == 0 {
			return true
		}
		return slices.Contains(a.Actions, action)
	}

	ui.Show(canShowActions, func() {
		ui.Row().
			Style(
				style.Width(style.Fill),
				style.Padding(8, 14),
				style.Gap(8),
				style.Align(style.Center),
				style.Wrap(true),
				style.BorderWidth(1, 0, 0, 0),
				style.BorderColor(style.Palette.Border),
				style.NoShrink(true),
			).
			Children(func() {
				ui.Show(func() bool { return hasAction(domain.AskCopy) }, func() {
					askActionButton(iconCopy, func() string { return tr.T(lang(), "ask.copyAnswer") }, false, func() {
						executeAction(domain.AskCopy)
					})
				})
				ui.Show(func() bool { return hasAction(domain.AskReplace) }, func() {
					askActionButton(iconReplace, func() string { return tr.T(lang(), "ask.replace") }, true, func() {
						executeAction(domain.AskReplace)
					})
				})
				ui.Show(func() bool { return hasAction(domain.AskInsert) }, func() {
					askActionButton(iconInsert, func() string { return tr.T(lang(), "ask.insert") }, false, func() {
						executeAction(domain.AskInsert)
					})
				})
				ui.Spacer()
				ui.Show(copiedNotice, func() {
					ui.Text(func() string { return tr.T(lang(), "ask.copied") }).
						Style(
							style.FontSize(11.5),
							style.FontWeight(style.Medium),
							style.TextColor(style.Palette.Success),
							style.NoWrap(true),
							style.MaxLines(1),
						)
				})
			})
	})
}

func askActionButton(kind iconKind, label func() string, primary bool, onClick func()) {
	bg := style.Palette.Surface
	hover := style.Palette.SurfaceHover
	pressed := style.Palette.SurfacePressed
	txt := style.Palette.Text
	borderW := float32(1)
	if primary {
		bg = style.Palette.Accent
		hover = style.Palette.AccentHover
		pressed = style.Palette.AccentPressed
		txt = style.Palette.AccentText
		borderW = 0
	}

	ui.ButtonBase().
		Label(label).
		OnClick(onClick).
		Style(
			style.Padding(5, 10),
			style.Radius(8),
			style.Gap(5),
			style.Background(bg),
			style.BorderWidth(borderW),
			style.BorderColor(style.Palette.Border),
			style.Hover(style.Background(hover)),
			style.Pressed(style.Background(pressed)),
			style.NoShrink(true),
		).
		Children(func() {
			drawIcon(kind, 12, txt)
			ui.Text(label).
				Style(
					style.FontSize(12),
					style.FontWeight(style.Medium),
					style.TextColor(txt),
					style.NoWrap(true),
					style.MaxLines(1),
				)
		})
}

func renderAskInputBar(
	tr *i18n.Translator,
	snapSig *ui.Signal[domain.AppSnapshot],
	lang func() domain.Language,
	draft *ui.Signal[string],
	inputOut **ui.TextInputElement,
	onSubmit func(),
	onCancel func(),
	onEscape func(),
) {
	isBusy := func() bool {
		a := snapSig.Get().Ask
		return a != nil && (a.Phase == domain.AskThinking || a.Phase == domain.AskStreaming)
	}
	isListening := func() bool {
		a := snapSig.Get().Ask
		return a != nil && a.Phase == domain.AskListening
	}

	ui.Row().
		Style(
			style.Width(style.Fill),
			style.Padding(10, 14),
			style.Gap(8),
			style.Align(style.Center),
			style.BorderWidth(1, 0, 0, 0),
			style.BorderColor(style.Palette.Border),
			style.NoShrink(true),
		).
		Children(func() {
			in := ui.TextInput(draft).
				Placeholder(func() string { return tr.T(lang(), "ask.placeholder") }).
				OnSubmit(onSubmit).
				OnTextKey(func(k ui.TextKey) bool {
					if k.Key == ui.KeyEscape && k.Mods == 0 {
						onEscape()
						return true
					}
					return false
				})
			in.Label(func() string { return tr.T(lang(), "ask.questionLabel") }).
				AutoFocus().
				Style(
					style.Grow(1),
					style.MinWidth(0),
					style.MinHeight(34),
					style.Radius(10),
					style.FontSize(13),
				)
			*inputOut = in

			ui.Show(isBusy, func() {
				ui.ButtonBase().
					Label(func() string { return tr.T(lang(), "ask.cancel") }).
					OnClick(onCancel).
					Style(
						style.Height(34),
						style.Padding(0, 12),
						style.Gap(6),
						style.Radius(10),
						style.Background(colorPillErrorBg),
						style.BorderWidth(1),
						style.BorderColor(colorPillErrorBdr),
						style.Hover(style.Background(style.Palette.SurfaceHover)),
						style.NoShrink(true),
					).
					Children(func() {
						drawIcon(iconStop, 12, colorPillErrText)
						ui.Text(func() string { return tr.T(lang(), "ask.cancel") }).
							Style(
								style.FontSize(12),
								style.FontWeight(style.Semibold),
								style.TextColor(colorPillErrText),
								style.NoWrap(true),
								style.MaxLines(1),
							)
					})
			}, func() {
				ui.ButtonBase().
					Label(func() string { return tr.T(lang(), "ask.send") }).
					Disabled(func() bool {
						return strings.TrimSpace(draft.Get()) == "" || isListening()
					}).
					OnClick(onSubmit).
					Style(
						style.Height(34),
						style.Padding(0, 14),
						style.Gap(6),
						style.Radius(10),
						style.Background(style.Palette.Accent),
						style.Hover(style.Background(style.Palette.AccentHover)),
						style.Pressed(style.Background(style.Palette.AccentPressed)),
						style.NoShrink(true),
					).
					Children(func() {
						drawIcon(iconSend, 12, style.Palette.AccentText)
						ui.Text(func() string { return tr.T(lang(), "ask.send") }).
							Style(
								style.FontSize(12.5),
								style.FontWeight(style.Semibold),
								style.TextColor(style.Palette.AccentText),
								style.NoWrap(true),
								style.MaxLines(1),
							)
					})
			})
		})
}

func localizedQuickPrompts(tr *i18n.Translator, lang domain.Language) []quickPrompt {
	polishLabel := tr.T(lang, "scenes.builtin.polish")
	translateLabel := tr.T(lang, "scenes.builtin.translation")
	if isChinese(lang) {
		return []quickPrompt{
			{Label: polishLabel, Prompt: "请帮我润色这段内容，保持原意并让表达更自然清晰。"},
			{Label: "总结", Prompt: "请用简明要点总结这段内容的核心信息。"},
			{Label: translateLabel, Prompt: "请将这段内容翻译成自然流畅的英文（如果已经是英文则翻译成中文）。"},
			{Label: "解释", Prompt: "请用通俗清晰的语言解释这段内容。"},
		}
	}
	return []quickPrompt{
		{Label: polishLabel, Prompt: "Polish this text for clarity and flow while preserving its meaning."},
		{Label: "Summarize", Prompt: "Summarize the key points concisely."},
		{Label: translateLabel, Prompt: "Translate this naturally into Chinese (or into English if it is already in Chinese)."},
		{Label: "Explain", Prompt: "Explain this clearly and concisely."},
	}
}

func askPhaseLabel(tr *i18n.Translator, lang domain.Language, phase domain.AskPhase) string {
	switch phase {
	case domain.AskListening:
		return tr.T(lang, "ask.listening")
	case domain.AskThinking:
		return tr.T(lang, "ask.thinking")
	case domain.AskStreaming:
		return tr.T(lang, "ask.streaming")
	case domain.AskComplete:
		return tr.T(lang, "ask.complete")
	case domain.AskFailed:
		return tr.T(lang, "ask.error")
	case domain.AskCancelled:
		return tr.T(lang, "ask.cancelled")
	default:
		return tr.T(lang, "ask.ready")
	}
}

func askMessageKey(sessionID string, idx int, m domain.AskMessage) string {
	if m.ID != "" {
		return fmt.Sprintf("%s:%s:%s", sessionID, m.Role, m.ID)
	}
	return fmt.Sprintf("%s:%s#%d", sessionID, m.Role, idx)
}

func latestAssistantMessage(a *domain.AskSession) (domain.AskMessage, bool) {
	if a == nil {
		return domain.AskMessage{}, false
	}
	for i := len(a.Messages) - 1; i >= 0; i-- {
		if a.Messages[i].Role == domain.AskRoleAssistant {
			return a.Messages[i], true
		}
	}
	return domain.AskMessage{}, false
}

func truncateSelectionPreview(s string, maxRunes int) string {
	s = strings.TrimSpace(strings.ReplaceAll(s, "\r\n", "\n"))
	s = strings.Join(strings.Fields(s), " ")
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	return string(runes[:maxRunes]) + "…"
}

package overlay

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/agentcli"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
)

var (
	colorAgentRunningDot  = style.LightDark(style.Hex("#2563EB"), style.Hex("#60A5FA"))
	colorAgentDiffAddText = style.LightDark(style.Hex("#15803D"), style.Hex("#4ADE80"))
	colorAgentDiffAddBg   = style.LightDark(style.RGBA(34, 197, 94, 0.10), style.RGBA(74, 222, 128, 0.14))
	colorAgentDiffDelText = style.LightDark(style.Hex("#B91C1C"), style.Hex("#F87171"))
	colorAgentDiffDelBg   = style.LightDark(style.RGBA(239, 68, 68, 0.10), style.RGBA(248, 113, 113, 0.14))
	colorAgentQueueBg     = style.LightDark(style.RGBA(37, 99, 235, 0.08), style.RGBA(96, 165, 250, 0.14))
	colorAgentQueueText   = style.LightDark(style.Hex("#1D4ED8"), style.Hex("#93C5FD"))
)

type agentViewStrings struct {
	defaultTitle     string
	doneTitle        string
	cancelledTitle   string
	failedTitle      string
	runningStage     string
	noChangesSummary string
	failedFallback   string
	dockToApp        string
	hideToBg         string
	closeLabel       string
	expandDetails    string
	collapseDetails  string
	viewChanges      string
	hideChanges      string
	viewLogs         string
	hideLogs         string
	stop             string
	undo             string
	retry            string
	openSettings     string
	queuedPrefix     string
	cancelQueue      string
	emptyLogs        string
	emptyDiffs       string
}

func agentStringsForLang(lang domain.Language) agentViewStrings {
	return agentViewStrings{
		defaultTitle:     i18n.T(lang, "agent.float.defaultTitle"),
		doneTitle:        i18n.T(lang, "agent.float.doneTitle"),
		cancelledTitle:   i18n.T(lang, "agent.float.cancelledTitle"),
		failedTitle:      i18n.T(lang, "agent.float.failedTitle"),
		runningStage:     i18n.T(lang, "agent.float.runningStage"),
		noChangesSummary: i18n.T(lang, "agent.float.noChangesSummary"),
		failedFallback:   i18n.T(lang, "agent.float.failedFallback"),
		dockToApp:        i18n.T(lang, "agent.float.dockToApp"),
		hideToBg:         i18n.T(lang, "agent.float.hideToBg"),
		closeLabel:       i18n.T(lang, "agent.float.closeLabel"),
		expandDetails:    i18n.T(lang, "agent.float.expandDetails"),
		collapseDetails:  i18n.T(lang, "agent.float.collapseDetails"),
		viewChanges:      i18n.T(lang, "agent.float.viewChanges"),
		hideChanges:      i18n.T(lang, "agent.float.hideChanges"),
		viewLogs:         i18n.T(lang, "agent.float.viewLogs"),
		hideLogs:         i18n.T(lang, "agent.float.hideLogs"),
		stop:             i18n.T(lang, "agent.float.stop"),
		undo:             i18n.T(lang, "agent.float.undo"),
		retry:            i18n.T(lang, "agent.float.retry"),
		openSettings:     i18n.T(lang, "agent.float.openSettings"),
		queuedPrefix:     i18n.T(lang, "agent.float.queuedPrefix"),
		cancelQueue:      i18n.T(lang, "agent.float.cancelQueue"),
		emptyLogs:        i18n.T(lang, "agent.float.emptyLogs"),
		emptyDiffs:       i18n.T(lang, "agent.float.emptyDiffs"),
	}
}

type agentViewRenderKey struct {
	mode     AgentDisplayMode
	status   string
	expanded bool
	detail   AgentDetailMode
	hasDiffs bool
	canRev   bool
	canSet   bool
	hasQueue bool
}

// NewAgentFloatView builds the reactive MyGo UI view for the floating Agent card.
func NewAgentFloatView(presenter *AgentPresenter, ctrl domain.Controller, tr *i18n.Translator) func() {
	if presenter == nil {
		presenter = NewAgentPresenter()
	}
	_ = translatorOrDefault(tr)

	return func() {
		c := ui.Current()
		configureOverlayThemes(c)

		stateSig := subscribeAgentPresenter(c, presenter)
		settingsSig := subscribeAgentSettings(c, ctrl)

		ui.Watch(func() domain.Theme {
			return settingsSig.Get().Theme
		}, func(theme, _ domain.Theme) {
			applyOverlayTheme(c, theme)
		})

		lang := func() domain.Language {
			l := settingsSig.Get().Language
			if l == "" {
				return domain.LanguageChinese
			}
			return l
		}

		nowSig := ui.NewSignal(time.Now())
		ui.Watch(func() bool {
			s := stateSig.Get()
			return s.Mode == ModeFloating && s.Task.Status == "running"
		}, func(running, _ bool) {
			if !running {
				return
			}
			nowSig.Set(time.Now())
			tickCtx, cancel := context.WithCancel(context.Background())
			ui.OnCleanup(cancel)
			go func() {
				ticker := time.NewTicker(time.Second)
				defer ticker.Stop()
				for {
					select {
					case <-tickCtx.Done():
						return
					case tick := <-ticker.C:
						c.Post(func() {
							if tickCtx.Err() == nil {
								nowSig.Set(tick)
							}
						})
					}
				}
			}()
		})

		isHidden := func() bool {
			return stateSig.Get().Mode != ModeFloating
		}

		ui.Column().
			Style(
				style.Width(style.Fill),
				style.Height(style.Fill),
				style.Padding(10, 12, 14, 12),
			).
			Children(func() {
				ui.Column().
					Label("AgentFloatCard").
					Hidden(isHidden).
					OnHover(func(in bool) {
						presenter.SetHovered(in)
					}).
					Style(style.Dynamic(func() style.Attr {
						st := stateSig.Get()
						bg := colorPillBg
						border := colorPillBorder
						if st.Task.Status == "failed" {
							bg = colorPillErrorBg
							border = colorPillErrorBdr
						}
						return style.Of(
							style.Width(style.Fill),
							style.Align(style.Stretch),
							style.Radius(14),
							style.Background(bg),
							style.BorderWidth(1),
							style.BorderColor(border),
							style.Shadow(capsuleElevationShadows),
							style.NoShrink(true),
						)
					})).
					Children(func() {
						ui.DynamicOn(func() agentViewRenderKey {
							st := stateSig.Get()
							return agentViewRenderKey{
								mode:     st.Mode,
								status:   st.Task.Status,
								expanded: st.Expanded,
								detail:   st.DetailMode,
								hasDiffs: len(st.Task.Diffs) > 0,
								canRev:   st.Task.CanRevert,
								canSet:   st.Task.CanOpenSettings,
								hasQueue: st.Queued != nil,
							}
						}, func(key agentViewRenderKey) {
							renderAgentTopBar(presenter, stateSig, nowSig, lang)
							renderAgentDivider()
							if key.expanded {
								renderAgentExpandedBody(stateSig, lang)
							} else {
								renderAgentCompactBody(stateSig, lang)
							}
							renderAgentDivider()
							renderAgentBottomBar(presenter, stateSig, lang)
						})
					})
			})
	}
}

func subscribeAgentPresenter(c *ui.Context, presenter *AgentPresenter) *ui.Signal[*AgentPresenterState] {
	initial := presenter.State()
	sig := ui.NewSignal(&initial)
	subCtx, cancel := context.WithCancel(context.Background())
	ui.OnCleanup(cancel)

	ch := presenter.Subscribe(subCtx)
	go func() {
		for {
			select {
			case <-subCtx.Done():
				return
			case next, ok := <-ch:
				if !ok {
					return
				}
				cp := next
				c.Post(func() {
					if subCtx.Err() == nil {
						sig.Set(&cp)
					}
				})
			}
		}
	}()
	return sig
}

func subscribeAgentSettings(c *ui.Context, ctrl domain.Controller) *ui.Signal[*domain.Settings] {
	initial := domain.DefaultSettings()
	initial.Language = domain.LanguageChinese
	if ctrl != nil {
		initial = ctrl.Snapshot().Settings
	}
	sig := ui.NewSignal(&initial)
	if ctrl == nil {
		return sig
	}

	subCtx, cancel := context.WithCancel(context.Background())
	ui.OnCleanup(cancel)
	ch := ctrl.Subscribe(subCtx)
	go func() {
		for {
			select {
			case <-subCtx.Done():
				return
			case snap, ok := <-ch:
				if !ok {
					return
				}
				settings := snap.Settings
				c.Post(func() {
					if subCtx.Err() == nil {
						sig.Set(&settings)
					}
				})
			}
		}
	}()
	return sig
}

func renderAgentDivider() {
	ui.Box().Style(
		style.Height(1),
		style.Width(style.Fill),
		style.Background(colorDivider),
		style.NoShrink(true),
	)
}

func renderAgentTopBar(
	presenter *AgentPresenter,
	stateSig *ui.Signal[*AgentPresenterState],
	nowSig *ui.Signal[time.Time],
	lang func() domain.Language,
) {
	ui.Row().
		DragWindow().
		Style(
			style.Height(40),
			style.Width(style.Fill),
			style.Padding(0, 10, 0, 12),
			style.Align(style.Center),
			style.Gap(8),
			style.NoShrink(true),
		).
		Children(func() {
			// Status indicator dot / glyph.
			ui.Text(func() string {
				switch stateSig.Get().Task.Status {
				case "succeeded":
					return "✓"
				case "failed":
					return "!"
				case "cancelled":
					return "·"
				default:
					return "●"
				}
			}).Style(
				style.FontSize(12),
				style.FontWeight(style.Bold),
				style.NoShrink(true),
				style.Dynamic(func() style.Attr {
					switch stateSig.Get().Task.Status {
					case "succeeded":
						return style.TextColor(colorPillSuccText)
					case "failed":
						return style.TextColor(colorPillErrText)
					case "cancelled":
						return style.TextColor(style.Palette.TextMuted)
					default:
						return style.TextColor(colorAgentRunningDot)
					}
				}),
			)

			// Title.
			ui.Text(func() string {
				task := stateSig.Get().Task
				if task.TaskTitle == "" && task.Trigger != "scheduled" {
					task.TaskTitle = i18n.T(lang(), "nav.agent")
				}
				return agentTopBarTitle(task, agentStringsForLang(lang()))
			}).Style(
				style.FontSize(13),
				style.FontWeight(style.Semibold),
				style.TextColor(style.Palette.Text),
				style.Grow(1),
				style.Shrink(1),
				style.MaxLines(1),
				style.Ellipsis("…"),
			)

			// Live elapsed MM:SS while running.
			ui.Show(func() bool {
				return stateSig.Get().Task.Status == "running"
			}, func() {
				ui.Text(func() string {
					task := stateSig.Get().Task
					if task.StartedAt.IsZero() {
						return "00:00"
					}
					return formatDurationMMSS(nowSig.Get().Sub(task.StartedAt))
				}).Style(
					style.FontSize(12),
					style.FontWeight(style.Medium),
					style.TextColor(style.Palette.TextMuted),
					style.NoShrink(true),
				)
			})

			// Top-right icon buttons: Dock (↙) and Hide/Close (— / ✕).
			renderAgentIconBtn(
				func() string { return "↙" },
				func() string { return agentStringsForLang(lang()).dockToApp },
				presenter.Dock,
			)
			renderAgentIconBtn(
				func() string {
					if stateSig.Get().Task.Status == "running" {
						return "—"
					}
					return "✕"
				},
				func() string {
					s := agentStringsForLang(lang())
					if stateSig.Get().Task.Status == "running" {
						return s.hideToBg
					}
					return s.closeLabel
				},
				presenter.Hide,
			)
		})
}

func renderAgentIconBtn(glyph func() string, label func() string, onClick func()) {
	ui.Button(glyph).
		Label(label).
		Tooltip(label).
		OnClick(onClick).
		Style(
			style.Width(24),
			style.Height(24),
			style.Radius(6),
			style.Padding(0),
			style.Background(style.Transparent),
			style.BorderWidth(0),
			style.TextColor(style.Palette.TextMuted),
			style.FontSize(12),
			style.FontWeight(style.Medium),
			style.NoShrink(true),
			style.Hover(style.Background(colorChipHover), style.TextColor(style.Palette.Text)),
			style.Pressed(style.Background(colorChipPressed)),
		)
}

func renderAgentCompactBody(stateSig *ui.Signal[*AgentPresenterState], lang func() domain.Language) {
	ui.Column().
		Style(
			style.Width(style.Fill),
			style.Padding(10, 12),
			style.Gap(5),
			style.MinHeight(94),
		).
		Children(func() {
			switch stateSig.Peek().Task.Status {
			case "failed":
				ui.Text(func() string {
					task := stateSig.Get().Task
					if strings.TrimSpace(task.ErrorMessage) != "" {
						return task.ErrorMessage
					}
					switch agentcli.ErrorKind(task.ErrorKind) {
					case agentcli.ErrorTimeout:
						return i18n.T(lang(), "agent.timeout")
					case agentcli.ErrorNotInstalled:
						return i18n.T(lang(), "agent.missing")
					case agentcli.ErrorAuthRateLimit:
						return i18n.T(lang(), "agent.auth")
					}
					return agentStringsForLang(lang()).failedFallback
				}).Style(
					style.FontSize(13),
					style.FontWeight(style.Medium),
					style.TextColor(colorPillErrText),
					style.MaxLines(3),
					style.Ellipsis("…"),
				)

			case "succeeded", "cancelled":
				ui.Text(func() string {
					task := stateSig.Get().Task
					if strings.TrimSpace(task.Summary) != "" {
						return task.Summary
					}
					return agentStringsForLang(lang()).noChangesSummary
				}).Style(
					style.FontSize(13),
					style.FontWeight(style.Semibold),
					style.TextColor(style.Palette.Text),
					style.MaxLines(2),
					style.Ellipsis("…"),
				)
				ui.For(func() []string {
					previews := stateSig.Get().Task.ChangePreviews
					if len(previews) > maxCompletedChangePreview {
						return previews[:maxCompletedChangePreview]
					}
					return previews
				}, func(item string) string { return item }, func(item string) {
					ui.Text("· "+item).Style(
						style.FontSize(12),
						style.TextColor(colorTextSoft),
						style.MaxLines(1),
						style.Ellipsis("…"),
					)
				})

			default: // running / idle
				ui.Text(func() string {
					task := stateSig.Get().Task
					if strings.TrimSpace(task.StageSummary) != "" {
						return task.StageSummary
					}
					if task.Source == agentcli.SourceDiagnosis {
						return i18n.T(lang(), "agent.diagnose")
					}
					return agentStringsForLang(lang()).runningStage
				}).Style(
					style.FontSize(13),
					style.FontWeight(style.Medium),
					style.TextColor(style.Palette.Text),
					style.MaxLines(1),
					style.Ellipsis("…"),
				)
				ui.For(func() []string {
					lines := stateSig.Get().Task.CompactLines
					if len(lines) > maxCompactStreamLines {
						return lines[len(lines)-maxCompactStreamLines:]
					}
					return lines
				}, func(line string) string { return line }, func(line string) {
					ui.Text(line).Style(
						style.FontSize(12),
						style.TextColor(colorTextSoft),
						style.MaxLines(1),
						style.Ellipsis("…"),
					)
				})
			}
		})
}

func renderAgentExpandedBody(stateSig *ui.Signal[*AgentPresenterState], lang func() domain.Language) {
	ui.ScrollView().
		Style(
			style.Height(244),
			style.Width(style.Fill),
		).
		Children(func() {
			ui.Column().
				Style(
					style.Width(style.Fill),
					style.Padding(10, 12),
					style.Gap(4),
				).
				Children(func() {
					st := stateSig.Peek()
					if st.DetailMode == DetailDiff && len(st.Task.Diffs) > 0 {
						renderAgentDiffList(stateSig)
						return
					}
					renderAgentLogList(stateSig, lang)
				})
		})
}

func renderAgentDiffList(stateSig *ui.Signal[*AgentPresenterState]) {
	ui.For(func() []agentcli.FileDiff {
		return stateSig.Get().Task.Diffs
	}, func(d agentcli.FileDiff) string { return d.Path }, func(d agentcli.FileDiff) {
		ui.Column().Style(style.Width(style.Fill), style.Gap(2), style.Padding(0, 0, 6, 0)).Children(func() {
			ui.Text(d.Path).Style(
				style.FontSize(11),
				style.FontWeight(style.Semibold),
				style.TextColor(style.Palette.TextMuted),
				style.MaxLines(1),
				style.Ellipsis("…"),
			)
			for _, line := range d.Lines {
				fg := colorTextSoft
				bg := style.Transparent
				switch {
				case strings.HasPrefix(line, "+ "):
					fg = colorAgentDiffAddText
					bg = colorAgentDiffAddBg
				case strings.HasPrefix(line, "- "):
					fg = colorAgentDiffDelText
					bg = colorAgentDiffDelBg
				}
				ui.Box().Style(
					style.Width(style.Fill),
					style.Background(bg),
					style.Radius(4),
					style.Padding(1, 5),
				).Children(func() {
					ui.Text(line).Style(
						style.FontSize(11),
						style.TextColor(fg),
						style.Width(style.Fill),
					)
				})
			}
		})
	})

	ui.Show(func() bool {
		return strings.TrimSpace(stateSig.Get().Task.TokenSummary) != ""
	}, func() {
		ui.Text(func() string {
			return stateSig.Get().Task.TokenSummary
		}).Style(
			style.FontSize(11),
			style.TextColor(style.Palette.TextMuted),
			style.Padding(4, 0, 0, 0),
		)
	})
}

type agentLogRow struct {
	idx  int
	text string
	kind agentcli.LogKind
}

func renderAgentLogList(stateSig *ui.Signal[*AgentPresenterState], lang func() domain.Language) {
	rows := func() []agentLogRow {
		task := stateSig.Get().Task
		if len(task.Logs) > 0 {
			out := make([]agentLogRow, 0, len(task.Logs))
			for i, entry := range task.Logs {
				if entry.Kind == agentcli.LogKindCommand {
					continue
				}
				text := strings.TrimSpace(entry.Text)
				if text == "" {
					continue
				}
				out = append(out, agentLogRow{idx: i, text: formatAgentLogEntry(entry.Kind, text), kind: entry.Kind})
			}
			return out
		}
		out := make([]agentLogRow, 0, len(task.CompactLines))
		for i, line := range task.CompactLines {
			out = append(out, agentLogRow{idx: i, text: line, kind: agentcli.LogKindOutput})
		}
		return out
	}

	ui.Show(func() bool { return len(rows()) == 0 }, func() {
		ui.Text(func() string { return agentStringsForLang(lang()).emptyLogs }).Style(
			style.FontSize(12),
			style.TextColor(style.Palette.TextMuted),
		)
	})

	ui.For(rows, func(r agentLogRow) int { return r.idx }, func(r agentLogRow) {
		fg := colorTextSoft
		if r.kind == agentcli.LogKindError {
			fg = colorPillErrText
		}
		ui.Text(r.text).Style(
			style.FontSize(12),
			style.TextColor(fg),
			style.Width(style.Fill),
		)
	})

	tail := ui.Box().Style(style.Height(1))
	ui.Watch(func() int {
		return len(rows())
	}, func(_, _ int) {
		if stateSig.Peek().Task.Status == "running" {
			tail.ScrollIntoView(ui.ScrollIntoViewOptions{
				Animation: &ui.Animation{Duration: 100 * time.Millisecond},
			})
		}
	})
}

func renderAgentBottomBar(
	presenter *AgentPresenter,
	stateSig *ui.Signal[*AgentPresenterState],
	lang func() domain.Language,
) {
	ui.Row().
		Style(
			style.Height(40),
			style.Width(style.Fill),
			style.Padding(0, 12),
			style.Align(style.Center),
			style.Gap(6),
			style.NoShrink(true),
		).
		Children(func() {
			st := stateSig.Peek()
			switch st.Task.Status {
			case "failed":
				renderAgentChipButton(func() string {
					s := agentStringsForLang(lang())
					if stateSig.Get().Expanded {
						return s.hideLogs
					}
					return s.viewLogs
				}, func() {
					if stateSig.Peek().Expanded {
						presenter.SetExpanded(false)
					} else {
						presenter.ShowLogs()
					}
				})
				ui.Box().Style(style.Grow(1))
				if st.Task.CanOpenSettings {
					renderAgentChipButton(func() string {
						return agentStringsForLang(lang()).openSettings
					}, presenter.OpenSettings)
				} else {
					renderAgentChipButton(func() string {
						return agentStringsForLang(lang()).retry
					}, presenter.Retry)
				}

			case "succeeded", "cancelled":
				if len(st.Task.Diffs) > 0 {
					renderAgentChipButton(func() string {
						s := agentStringsForLang(lang())
						if stateSig.Get().Expanded && stateSig.Get().DetailMode == DetailDiff {
							return s.hideChanges
						}
						return s.viewChanges
					}, func() {
						cur := stateSig.Peek()
						if cur.Expanded && cur.DetailMode == DetailDiff {
							presenter.SetExpanded(false)
						} else {
							presenter.ShowDiff()
						}
					})
				} else if len(st.Task.Logs) > 0 || len(st.Task.CompactLines) > 0 {
					renderAgentChipButton(func() string {
						s := agentStringsForLang(lang())
						if stateSig.Get().Expanded {
							return s.hideLogs
						}
						return s.viewLogs
					}, func() {
						if stateSig.Peek().Expanded {
							presenter.SetExpanded(false)
						} else {
							presenter.ShowLogs()
						}
					})
				}
				if st.Task.CanRevert {
					renderAgentChipButton(func() string {
						return agentStringsForLang(lang()).undo
					}, presenter.Revert)
				}
				ui.Box().Style(style.Grow(1))
				renderAgentChipButton(func() string {
					return agentStringsForLang(lang()).dockToApp
				}, presenter.Dock)

			default: // running
				renderAgentChipButton(func() string {
					s := agentStringsForLang(lang())
					if stateSig.Get().Expanded {
						return s.collapseDetails
					}
					return s.expandDetails
				}, presenter.ToggleExpanded)

				if st.Queued != nil {
					ui.Row().
						Style(
							style.Align(style.Center),
							style.Gap(4),
							style.Padding(2, 7),
							style.Radius(6),
							style.Background(colorAgentQueueBg),
							style.NoShrink(true),
						).
						Children(func() {
							ui.Text(func() string {
								q := stateSig.Get().Queued
								if q == nil {
									return ""
								}
								return agentStringsForLang(lang()).queuedPrefix + q.Label
							}).Style(
								style.FontSize(11),
								style.FontWeight(style.Medium),
								style.TextColor(colorAgentQueueText),
								style.MaxLines(1),
							)
							ui.Button(func() string {
								return agentStringsForLang(lang()).cancelQueue
							}).
								Label(func() string {
									return agentStringsForLang(lang()).cancelQueue
								}).
								OnClick(presenter.CancelQueued).
								Style(
									style.Padding(0, 3),
									style.Background(style.Transparent),
									style.BorderWidth(0),
									style.FontSize(11),
									style.FontWeight(style.Semibold),
									style.TextColor(colorAgentQueueText),
								)
						})
				}

				ui.Box().Style(style.Grow(1))

				ui.Button(func() string {
					return agentStringsForLang(lang()).stop
				}).
					Label(func() string {
						return agentStringsForLang(lang()).stop
					}).
					OnClick(presenter.Stop).
					Style(
						style.Height(26),
						style.Padding(0, 10),
						style.Radius(7),
						style.Background(colorCancelBg),
						style.BorderWidth(1),
						style.BorderColor(colorChipBorder),
						style.FontSize(12),
						style.FontWeight(style.Medium),
						style.TextColor(colorPillErrText),
						style.NoShrink(true),
						style.Hover(style.Background(colorCancelHover)),
						style.Pressed(style.Background(colorCancelPressed)),
					)
			}
		})
}

func renderAgentChipButton(label func() string, onClick func()) {
	ui.Button(label).
		Label(label).
		OnClick(onClick).
		Style(
			style.Height(26),
			style.Padding(0, 10),
			style.Radius(7),
			style.Background(colorChipBg),
			style.BorderWidth(1),
			style.BorderColor(colorChipBorder),
			style.FontSize(12),
			style.FontWeight(style.Medium),
			style.TextColor(style.Palette.Text),
			style.NoShrink(true),
			style.Hover(style.Background(colorChipHover)),
			style.Pressed(style.Background(colorChipPressed)),
		)
}

func agentTopBarTitle(task AgentTaskState, s agentViewStrings) string {
	base := strings.TrimSpace(task.TaskTitle)
	if base == "" {
		base = s.defaultTitle
	}
	switch task.Status {
	case "succeeded":
		dur := formatElapsedSeconds(task.StartedAt, task.FinishedAt)
		if dur != "" {
			return s.doneTitle + " · " + dur
		}
		return s.doneTitle
	case "cancelled":
		dur := formatElapsedSeconds(task.StartedAt, task.FinishedAt)
		if dur != "" {
			return s.cancelledTitle + " · " + dur
		}
		return s.cancelledTitle
	case "failed":
		return s.failedTitle
	default:
		if strings.TrimSpace(task.AgentName) != "" {
			return base + " · " + strings.TrimSpace(task.AgentName)
		}
		return base
	}
}

func formatElapsedSeconds(start, end time.Time) string {
	if start.IsZero() || end.IsZero() || end.Before(start) {
		return ""
	}
	return fmt.Sprintf("%.1fs", end.Sub(start).Seconds())
}

func formatAgentLogEntry(kind agentcli.LogKind, text string) string {
	switch kind {
	case agentcli.LogKindTool:
		if strings.HasPrefix(text, "⚙ ") {
			return text
		}
		return "⚙ " + text
	case agentcli.LogKindError:
		if strings.HasPrefix(text, "✗ ") {
			return text
		}
		return "✗ " + text
	case agentcli.LogKindSystem, agentcli.LogKindThinking, agentcli.LogKindFallback:
		if strings.HasPrefix(text, "· ") {
			return text
		}
		return "· " + text
	default:
		return text
	}
}

package ui

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/style"
	mygoui "github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/agentcli"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/profile"
	"github.com/ybbapp/mypeless/internal/ui/overlay"
)

const PageAgentSettings Page = "agent-settings"

func (s *appState) floating() bool { return s.session.Get().Mode == overlay.ModeFloating }

func (s *appState) bindAgent() {
	p := s.opts.AgentPresenter
	mygoui.Watch(s.page.Get, func(page, prev Page) {
		if page != PageAgent {
			s.agentTab.Set(0)
		}
		if p != nil && (page == PageAgent || prev == PageAgent) {
			p.SetPageVisible(page == PageAgent)
		}
	})
	if p == nil {
		return
	}
	ch := p.Subscribe(s.ctx)
	go func() {
		for st := range ch {
			s.post(func() { s.session.Set(&st) })
		}
	}()
}

func renderAgentPage(s *appState, lang domain.Language, index int) {
	if index == 1 {
		renderSchedule(s, lang)
		hRow(func() {
			mygoui.Text(t(s.tr, lang, "settings.localAgent.title")).Style(mutedTextStyle, style.Grow(1), style.Width(0))
			mygoui.Button(t(s.tr, lang, "settings.localAgent.manageLink")).
				Style(style.NoShrink(true)).
				OnClick(func() { s.openConfigCenter(1, "") })
		}, cardStyle, style.Width(style.Fill), style.Justify(style.SpaceBetween))
		return
	}
	cardCtx, cardCancel := context.WithCancel(s.ctx)
	mygoui.OnCleanup(cardCancel)
	initRun := agentcli.RunState{Status: "idle"}
	if s.opts.AgentCLI != nil {
		initRun = s.opts.AgentCLI.RunState()
	}
	runStateSig := mygoui.NewSignal(&initRun)
	historySig := mygoui.NewSignalFunc([]agentcli.MaintenanceRecord(nil), nil)
	consoleExpanded := mygoui.NewSignal(true)
	diffExpanded := mygoui.NewSignal(false)
	lastDiffExpanded := mygoui.NewSignal(false)

	initSum := profile.Summary{}
	profileSumSig := mygoui.NewSignal(&initSum)
	initDet := agentcli.Detection{}
	detSig := mygoui.NewSignal(&initDet)

	loadOverview := func() {
		if s.opts.Profile != nil {
			s.runAsync(func() {
				sum := s.opts.Profile.Summary()
				s.post(func() {
					if cardCtx.Err() == nil {
						cp := sum
						profileSumSig.Set(&cp)
					}
				})
			})
		}
		if s.opts.AgentCLI != nil {
			cfg := s.settingsDraft.Peek().AgentCLI
			s.runAsync(func() {
				det := s.opts.AgentCLI.Detect(cfg)
				s.post(func() {
					if cardCtx.Err() == nil {
						cp := det
						detSig.Set(&cp)
					}
				})
			})
		}
	}

	if s.opts.AgentCLI != nil {
		subscribeAgentRun(s, cardCtx, runStateSig)
		mygoui.Watch(func() time.Time { return runStateSig.Get().FinishedAt }, func(at, _ time.Time) {
			s.runAsync(func() {
				history := s.opts.AgentCLI.MaintenanceHistory()
				s.post(func() {
					if cardCtx.Err() == nil && runStateSig.Peek().FinishedAt == at {
						historySig.Set(history)
					}
				})
			})
			loadOverview()
		})
	}
	mygoui.Watch(s.vocabRevision.Get, func(_, _ int) { loadOverview() })
	mygoui.Watch(s.settingsRevision.Get, func(_, _ int) { loadOverview() })

	// 1. Top "Guard Overview" — 3 compact sibling info tiles (zero nested boxes)
	renderAgentOverviewGrid(s, lang, profileSumSig, detSig)

	// 2. Primary Action Bar + In-place Streaming Console
	p := s.opts.AgentPresenter
	active := func() bool { status := runStateSig.Get().Status; return status != "" && status != "idle" }
	mygoui.Show(s.floating, func() {
		mygoui.Row().Style(cardStyle, style.Align(style.Center), style.Justify(style.SpaceBetween)).Children(func() {
			mygoui.Text(s.TPeek("agent.floating")).Style(mutedTextStyle)
			mygoui.Button(s.TPeek("agent.float.dockToApp")).OnClick(p.Dock)
		})
	}, func() {
		mygoui.Row().Style(style.Align(style.Center), style.Gap(8), style.Wrap(true)).Children(func() {
			mygoui.PrimaryButton(func() string {
				_, pending := s.vocabCounts()
				if pending > 0 {
					return t(s.tr, lang, "agent.maintain.buttonPending", pending)
				}
				return s.TPeek("agent.maintain.button")
			}).Disabled(func() bool {
				state := runStateSig.Get()
				return state.Status == "running" && state.Source == agentcli.SourceMaintenance
			}).OnClick(func() { s.startMaintenance(lang) })
			if s.opts.CLIExecutable != "" {
				label := s.TPeek("agent.diagnose")
				mygoui.Button(label).Label(label).OnClick(func() {
					s.launchAgentOrFallback(lang, agentcli.LaunchRequest{Title: label, Prompt: s.TPeek("cli.agent.prompt", agentcli.ShellQuote(s.opts.CLIExecutable)), Source: agentcli.SourceDiagnosis}, false)
				})
			}
			if p != nil {
				mygoui.Box().Style(style.Grow(1))
				mygoui.Show(active, func() { mygoui.Button(s.TPeek("agent.pop")).OnClick(p.Float) })
			}
		})
		mygoui.Show(active, func() {
			renderAgentConsole(s, lang, runStateSig, consoleExpanded, diffExpanded)
			if p != nil {
				mygoui.Show(func() bool { return runStateSig.Get().QueuedRequest != nil }, func() {
					mygoui.Row().Style(style.Align(style.Center), style.Gap(8)).Children(func() {
						mygoui.Text(func() string {
							if q := runStateSig.Get().QueuedRequest; q != nil {
								return s.TPeek("agent.float.queuedPrefix") + q.Title
							}
							return ""
						}).Style(mutedTextStyle)
						mygoui.Button(s.TPeek("agent.float.cancelQueue")).OnClick(p.CancelQueued)
					})
				})
				mygoui.Show(func() bool { return runStateSig.Get().CanRevert }, func() { mygoui.Button(s.TPeek("agent.float.undo")).OnClick(p.Revert) })
			}
		})
	})

	// 3. "Latest Update" summary card (expanded core conclusion, never buried in folds)
	latestSucceeded := func(recs []agentcli.MaintenanceRecord) *agentcli.MaintenanceRecord {
		for i := range recs {
			if recs[i].Status == "succeeded" {
				cp := recs[i]
				return &cp
			}
		}
		return nil
	}
	mygoui.DynamicOn(func() string {
		rec := latestSucceeded(historySig.Get())
		if rec == nil {
			return ""
		}
		return fmt.Sprintf("%s|%d|%d|%d|%d|%d|%d|%s|%d",
			rec.ID, rec.WordsAdded, rec.WordsRemoved, rec.WordsChanged,
			rec.RulesAdded, rec.RulesRemoved, rec.RulesChanged,
			strings.Join(rec.ChangedFiles, ","), len(rec.Diffs))
	}, func(sig string) {
		if sig == "" {
			return
		}
		rec := latestSucceeded(historySig.Peek())
		if rec == nil {
			return
		}
		renderAgentLastChangeCard(s, lang, *rec, runStateSig, lastDiffExpanded)
	})

	// 4. Execution History list
	mygoui.Show(func() bool { return len(historySig.Get()) > 0 }, func() {
		mygoui.Column().Style(style.Gap(8)).Children(func() {
			mygoui.Row().Style(style.Align(style.Center), style.Justify(style.SpaceBetween)).Children(func() {
				mygoui.Text(t(s.tr, lang, "settings.profile.historyTitle")).Style(smallLabelStyle)
				mygoui.Row().Style(style.Align(style.Center), style.Gap(8)).Children(func() {
					mygoui.DynamicOn(func() float64 {
						var total float64
						for _, record := range historySig.Get() {
							if record.Cost != nil {
								total += record.Cost.TotalUSD
							}
						}
						return total
					}, func(total float64) {
						if total > 0 {
							statusBadge(t(s.tr, lang, "settings.profile.totalCost", usd(total)), toneNeutral)
						}
					})
					mygoui.Show(func() bool { return latestSucceeded(historySig.Get()) == nil }, func() {
						mygoui.Button(t(s.tr, lang, "scenes.rules.viewRules")).
							Label(t(s.tr, lang, "scenes.rules.viewRules")).
							OnClick(func() { s.openScenes(2) })
					})
				})
			})
			mygoui.DynamicOn(func() string {
				recs := historySig.Get()
				var b strings.Builder
				for i, r := range recs {
					if i >= 5 {
						break
					}
					fmt.Fprintf(&b, "%s|%s|%s|%d|%d|%s;", r.ID, r.Trigger, r.Status, r.RulesChanged, r.WordsChanged, strings.Join(r.ChangedFiles, ","))
					fmt.Fprintf(&b, "%v|%v;", r.Usage, r.Cost)
				}
				return b.String()
			}, func(_ string) {
				recs := historySig.Peek()
				now := s.opts.Now()
				limit := min(len(recs), 5)
				mygoui.Column().Style(style.Gap(6)).Children(func() {
					for _, rec := range recs[:limit] {
						renderMaintenanceHistoryRow(s, lang, rec, now)
					}
				})
			})
		})
	})

}

func agentShortDisplayName(provider, name string) string {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case "agy":
		return "Antigravity"
	case "codex":
		return "Codex"
	case "claude":
		return "Claude Code"
	case "pi":
		return "Pi"
	case "opencode":
		return "OpenCode"
	case "gemini":
		return "Gemini CLI"
	default:
		if strings.TrimSpace(name) != "" {
			return strings.TrimSpace(name)
		}
		return agentCLIProviderShortName(provider)
	}
}

func renderAgentOverviewGrid(
	s *appState,
	lang domain.Language,
	profileSumSig *mygoui.Signal[*profile.Summary],
	detSig *mygoui.Signal[*agentcli.Detection],
) {
	renderScopeTile := func(grow bool) {
		attrs := []style.Attr{cardStyle, style.Padding(14, 16), style.Gap(8)}
		if grow {
			attrs = append(attrs, style.Grow(1), style.Width(0))
		} else {
			attrs = append(attrs, style.Width(style.Fill))
		}
		mygoui.Column().Style(attrs...).Children(func() {
			mygoui.Row().Style(style.Align(style.Center), style.Justify(style.SpaceBetween), style.Gap(6)).Children(func() {
				mygoui.Text(t(s.tr, lang, "agent.overview.scope")).Style(smallLabelStyle)
				reactiveStatusBadge(func() string {
					if sum := profileSumSig.Get(); sum != nil && sum.PolishActive {
						return t(s.tr, lang, "agent.overview.globalActive")
					}
					return t(s.tr, lang, "agent.overview.globalInactive")
				}, func() badgeTone {
					if sum := profileSumSig.Get(); sum != nil && sum.PolishActive {
						return toneSuccess
					}
					return toneNeutral
				})
			})

			mygoui.Text(func() string {
				activeWords, _ := s.vocabCounts()
				corrCount := s.vocabCorrectionCount()
				sceneCount := 0
				for _, r := range s.appStyles.Get() {
					if r.Enabled {
						sceneCount++
					}
				}
				if sum := profileSumSig.Get(); sum != nil {
					if len(sum.SceneRules) > 0 {
						for _, r := range sum.SceneRules {
							if r.Enabled {
								sceneCount++
							}
						}
					} else {
						sceneCount += len(sum.SceneFiles)
					}
					if sum.PinnedCount+sum.LearnedCount > activeWords {
						activeWords = sum.PinnedCount + sum.LearnedCount
					}
					if corrCount == 0 && sum.CorrectionCount > 0 {
						corrCount = sum.CorrectionCount
					}
				}
				return t(s.tr, lang, "agent.overview.scopeCounts", sceneCount, activeWords, corrCount)
			}).Style(style.FontSize(13.5), style.FontWeight(style.Semibold), style.TextColor(style.Palette.Text), style.FontFeatures("tnum"))

			mygoui.DynamicOn(func() int {
				_, pending := s.vocabCounts()
				return pending
			}, func(pending int) {
				if pending > 0 {
					label := t(s.tr, lang, "agent.overview.pendingBadge", pending)
					mygoui.Row().Style(style.Align(style.Center)).Children(func() {
						mygoui.ButtonBase().
							Label(label).
							OnClick(s.openVocabPending).
							Style(
								style.Padding(3, 9),
								style.Radius(999),
								style.BorderWidth(1),
								style.Cursor(style.CursorPointer),
								style.Dynamic(func() style.Attr {
									tk := currentTokens()
									return style.Of(
										style.Background(tk.WarningSoft),
										style.BorderColor(tk.WarningBorder),
										style.TextColor(tk.Warning),
									)
								}),
								style.Hover(style.Opacity(0.85)),
							).
							Children(func() {
								mygoui.Text(label).Style(style.FontSize(11.5), style.FontWeight(style.Semibold), style.NoWrap(true))
							})
					})
					return
				}
				mygoui.Text(t(s.tr, lang, "agent.overview.scopeHealthy")).Style(mutedTextStyle)
			})
		})
	}

	renderScheduleTile := func(grow bool) {
		attrs := []style.Attr{cardStyle, style.Padding(14, 16), style.Gap(8)}
		if grow {
			attrs = append(attrs, style.Grow(1), style.Width(0))
		} else {
			attrs = append(attrs, style.Width(style.Fill))
		}
		mygoui.Column().Style(attrs...).Children(func() {
			mygoui.Row().Style(style.Align(style.Center), style.Justify(style.SpaceBetween), style.Gap(6)).Children(func() {
				mygoui.Text(t(s.tr, lang, "agent.overview.schedule")).Style(smallLabelStyle)
				reactiveStatusBadge(func() string {
					if s.settingsDraft.Get().ProfileMaintenance.Enabled {
						return t(s.tr, lang, "agent.overview.scheduleOn")
					}
					return t(s.tr, lang, "agent.overview.scheduleOff")
				}, func() badgeTone {
					if s.settingsDraft.Get().ProfileMaintenance.Enabled {
						return toneSuccess
					}
					return toneNeutral
				})
			})

			mygoui.Text(func() string {
				cfg := s.settingsDraft.Get().ProfileMaintenance
				if !cfg.Enabled {
					return t(s.tr, lang, "agent.overview.scheduleOffHint")
				}
				interval := labelForOption(profileMaintenanceIntervalOptions(lang), strings.TrimSpace(cfg.Interval))
				if interval == "" {
					interval = labelForOption(profileMaintenanceIntervalOptions(lang), "daily")
				}
				if strings.EqualFold(strings.TrimSpace(cfg.Interval), "weekly") {
					days := maintenanceWeekdays(s, lang)
					day := days[(max(0, cfg.Weekday)%7+6)%7]
					interval = interval + " " + day
				}
				hour, minute := agentcli.ParseScheduleTime(cfg.ScheduleTime)
				return fmt.Sprintf("%s %02d:%02d", interval, hour, minute)
			}).Style(style.FontSize(13.5), style.FontWeight(style.Semibold), style.TextColor(style.Palette.Text), style.FontFeatures("tnum"))

			mygoui.Row().Style(style.Align(style.Center), style.Justify(style.SpaceBetween), style.Gap(6), style.Wrap(true)).Children(func() {
				mygoui.Text(func() string {
					cfg := s.settingsDraft.Get().ProfileMaintenance
					if !cfg.Enabled {
						return ""
					}
					return formatNextScheduleText(s, lang, cfg, s.opts.Now())
				}).Style(mutedTextStyle)

				mygoui.ButtonBase().
					Label(t(s.tr, lang, "agent.overview.openSchedule")).
					OnClick(func() { s.agentTab.Set(1) }).
					Style(
						style.Padding(2, 4),
						style.Radius(5),
						style.Background(style.Transparent),
						style.TextColor(style.Palette.Accent),
						style.Cursor(style.CursorPointer),
						style.Hover(style.Background(style.Palette.SurfaceHover)),
					).
					Children(func() {
						mygoui.Text(func() string {
							if s.settingsDraft.Get().ProfileMaintenance.Enabled {
								return t(s.tr, lang, "agent.overview.openSchedule")
							}
							return t(s.tr, lang, "agent.overview.enableSchedule")
						}).Style(style.FontSize(12), style.FontWeight(style.Medium), style.NoWrap(true))
					})
			})
		})
	}

	renderEngineTile := func(grow bool) {
		attrs := []style.Attr{cardStyle, style.Padding(14, 16), style.Gap(8)}
		if grow {
			attrs = append(attrs, style.Grow(1), style.Width(0))
		} else {
			attrs = append(attrs, style.Width(style.Fill))
		}
		mygoui.Column().Style(attrs...).Children(func() {
			mygoui.Row().Style(style.Align(style.Center), style.Justify(style.SpaceBetween), style.Gap(6)).Children(func() {
				mygoui.Text(t(s.tr, lang, "agent.overview.engine")).Style(smallLabelStyle)
				mygoui.ButtonBase().
					Label(t(s.tr, lang, "agent.overview.adjustPriority")).
					OnClick(func() { s.openConfigCenter(1, "") }).
					Style(
						style.Padding(2, 4),
						style.Radius(5),
						style.Background(style.Transparent),
						style.TextColor(style.Palette.Accent),
						style.Cursor(style.CursorPointer),
						style.Hover(style.Background(style.Palette.SurfaceHover)),
					).
					Children(func() {
						mygoui.Text(t(s.tr, lang, "agent.overview.adjustPriority")).Style(style.FontSize(12), style.FontWeight(style.Medium), style.NoWrap(true))
					})
			})

			mygoui.Text(func() string {
				det := detSig.Get()
				if det != nil && det.Active != nil {
					if strings.TrimSpace(det.Active.Name) != "" {
						return det.Active.Name
					}
					return agentCLIProviderShortName(det.Active.Provider)
				}
				if det != nil && len(det.Available) > 0 {
					if strings.TrimSpace(det.Available[0].Name) != "" {
						return det.Available[0].Name
					}
					return agentCLIProviderShortName(det.Available[0].Provider)
				}
				return t(s.tr, lang, "agent.overview.engineMissing")
			}).Style(style.FontSize(13.5), style.FontWeight(style.Semibold), style.TextColor(style.Palette.Text), style.MaxLines(1), style.Ellipsis("…"))

			mygoui.Text(func() string {
				cfg := s.settingsDraft.Get().AgentCLI
				det := detSig.Get()
				if det == nil || (det.Active == nil && len(det.Available) == 0) {
					return t(s.tr, lang, "agent.missing")
				}
				if !cfg.AutoFallback() {
					return t(s.tr, lang, "agent.overview.noFallback")
				}
				activeProvider := ""
				if det.Active != nil {
					activeProvider = strings.ToLower(strings.TrimSpace(det.Active.Provider))
				} else if len(det.Available) > 0 {
					activeProvider = strings.ToLower(strings.TrimSpace(det.Available[0].Provider))
				}
				availMap := make(map[string]agentcli.DetectedAgent, len(det.Available))
				for _, a := range det.Available {
					availMap[strings.ToLower(strings.TrimSpace(a.Provider))] = a
				}
				var fallbacks []string
				for _, p := range agentcli.NormalizePriorityOrder(cfg.PriorityOrder) {
					if p == activeProvider {
						continue
					}
					if a, ok := availMap[p]; ok {
						fallbacks = append(fallbacks, agentShortDisplayName(a.Provider, a.Name))
					}
				}
				if len(fallbacks) == 0 {
					return t(s.tr, lang, "agent.overview.singleEngine")
				}
				sep := " / "
				if len(fallbacks) > 2 {
					fallbacks = fallbacks[:2]
				}
				return t(s.tr, lang, "agent.overview.fallbackChain", strings.Join(fallbacks, sep))
			}).Style(mutedTextStyle, style.MaxLines(1), style.Ellipsis("…"))
		})
	}

	mygoui.DynamicOn(func() bool {
		return contentWidth(s) >= 660
	}, func(wide bool) {
		if wide {
			mygoui.Row().Style(style.Width(style.Fill), style.Direction(style.Horizontal), style.Align(style.Stretch), style.Gap(10)).Children(func() {
				renderScopeTile(true)
				renderScheduleTile(true)
				renderEngineTile(true)
			})
			return
		}
		mygoui.Column().Style(style.Width(style.Fill), style.Gap(8)).Children(func() {
			renderScopeTile(false)
			renderScheduleTile(false)
			renderEngineTile(false)
		})
	})
}

func renderAgentLastChangeCard(
	s *appState,
	lang domain.Language,
	rec agentcli.MaintenanceRecord,
	runStateSig *mygoui.Signal[*agentcli.RunState],
	diffExpanded *mygoui.Signal[bool],
) {
	now := s.opts.Now()
	at := rec.FinishedAt
	if at.IsZero() {
		at = rec.StartedAt
	}
	timeText := formatTimestamp(s.tr, lang, at, now)
	hasChanges := maintenanceHasChanges(rec)
	badgeLabel := t(s.tr, lang, "agent.lastChange.unchanged")
	badgeT := toneNeutral
	if hasChanges {
		badgeLabel = t(s.tr, lang, "agent.lastChange.changed")
		badgeT = toneSuccess
	}
	summaryLine := formatLastChangeSummary(s, lang, rec)
	p := s.opts.AgentPresenter

	mygoui.Column().Style(cardStyle, style.Width(style.Fill), style.Gap(10)).Children(func() {
		mygoui.Row().Style(style.Align(style.Center), style.Justify(style.SpaceBetween), style.Gap(8), style.Wrap(true)).Children(func() {
			mygoui.Row().Style(style.Align(style.Center), style.Gap(8), style.Wrap(true)).Children(func() {
				mygoui.Text(t(s.tr, lang, "agent.lastChange.title")).Style(sectionTitleStyle)
				statusBadge(badgeLabel, badgeT)
				if timeText != "" {
					mygoui.Text(timeText).Style(mutedTextStyle, style.FontFeatures("tnum"))
				}
			})

			mygoui.Row().Style(style.Align(style.Center), style.Gap(6), style.Wrap(true)).Children(func() {
				if len(rec.Diffs) > 0 {
					mygoui.Button(func() string {
						if diffExpanded.Get() {
							return t(s.tr, lang, "agent.lastChange.hideDiff")
						}
						return t(s.tr, lang, "agent.lastChange.viewDiff")
					}).Label(t(s.tr, lang, "agent.lastChange.viewDiff")).
						OnClick(func() { diffExpanded.Set(!diffExpanded.Peek()) })
				}
				mygoui.Button(t(s.tr, lang, "scenes.rules.viewRules")).
					Label(t(s.tr, lang, "scenes.rules.viewRules")).
					OnClick(func() { s.openScenes(2) })
				if p != nil {
					mygoui.Show(func() bool { return runStateSig.Get().CanRevert }, func() {
						mygoui.Button(t(s.tr, lang, "agent.lastChange.undo")).
							Label(t(s.tr, lang, "agent.lastChange.undo")).
							OnClick(p.Revert)
					})
				}
			})
		})

		mygoui.Text(summaryLine).Style(style.FontSize(13.5), style.TextColor(style.Palette.Text), style.LineHeight(1.45), style.Width(style.Fill))

		if len(rec.ChangedFiles) > 0 {
			mygoui.Row().Style(style.Align(style.Center), style.Gap(6), style.Wrap(true)).Children(func() {
				for _, file := range rec.ChangedFiles {
					f := strings.TrimSpace(file)
					if f == "" {
						continue
					}
					mygoui.Box().Style(
						style.Padding(2, 8),
						style.Radius(6),
						style.Background(style.LightDark(lightTokens.CardSubtleBg, darkTokens.CardSubtleBg)),
						style.BorderWidth(1),
						style.BorderColor(style.LightDark(lightTokens.BorderSubtle, darkTokens.BorderSubtle)),
					).Children(func() {
						mygoui.Text(f).Style(style.Font("Menlo"), style.FontSize(11.5), style.TextColor(style.Palette.TextMuted))
					})
				}
			})
		}

		if len(rec.Diffs) > 0 {
			mygoui.Show(diffExpanded, func() {
				renderFileDiffs(s, lang, rec.Diffs)
			})
		}
	})
}

func renderSchedule(s *appState, lang domain.Language) {
	draft := s.settingsDraft.Peek()
	schedEnabledSig := mygoui.NewSignal(draft.ProfileMaintenance.Enabled)
	intervalOpts := profileMaintenanceIntervalOptions(lang)
	initInterval := strings.TrimSpace(draft.ProfileMaintenance.Interval)
	if initInterval == "" {
		initInterval = "daily"
	}
	schedIntervalSig := mygoui.NewSignal(labelForOption(intervalOpts, initInterval))

	watchChange(schedEnabledSig.Get, func(enabled bool) {
		s.settingsDraft.Update(func(c domain.Settings) domain.Settings {
			c.ProfileMaintenance.Enabled = enabled
			if enabled && strings.TrimSpace(c.ProfileMaintenance.Interval) == "" {
				c.ProfileMaintenance.Interval = "daily"
			}
			return c
		})
		s.settingsDirty.Set(true)
	})
	watchChange(schedIntervalSig.Get, func(lbl string) {
		val, ok := valueForOption(intervalOpts, lbl)
		if !ok {
			return
		}
		s.settingsDraft.Update(func(c domain.Settings) domain.Settings {
			c.ProfileMaintenance.Interval = val
			return c
		})
		s.settingsDirty.Set(true)
	})

	popup := mygoui.NewSignal(draft.ProfileMaintenance.ShouldPopupOnSchedule())
	watchChange(popup.Get, func(enabled bool) {
		s.settingsDraft.Update(func(c domain.Settings) domain.Settings { c.ProfileMaintenance.PopupOnSchedule = &enabled; return c })
		s.settingsDirty.Set(true)
	})
	mygoui.Column().Style(cardStyle, style.Gap(10)).Children(func() {
		mygoui.Row().Style(
			style.Direction(style.Horizontal),
			style.Align(style.Center),
			style.Justify(style.SpaceBetween),
			style.Gap(10),
			style.Wrap(true),
		).Children(func() {
			mygoui.Switch(schedEnabledSig, t(s.tr, lang, "settings.profile.scheduledTitle")).
				Label(t(s.tr, lang, "settings.profile.scheduledTitle"))
			mygoui.Show(schedEnabledSig, func() {
				renderNextSchedule(s, lang)
			})
		})
		mygoui.Text(t(s.tr, lang, "settings.profile.multiDeviceDedup")).Style(mutedTextStyle)
		mygoui.Show(schedEnabledSig, func() {
			renderScheduleControls(s, lang, schedIntervalSig, intervalOpts)
		})

		mygoui.Switch(popup, s.TPeek("agent.popup"))
	})
}

func (s *appState) profileDir() string {
	if s.opts.Profile == nil {
		return ""
	}
	return strings.TrimSpace(s.opts.Profile.Dir())
}

func (s *appState) maintenancePrompt(lang domain.Language) string {
	if s.opts.Profile != nil {
		return s.opts.Profile.AgentMaintenancePrompt(lang)
	}
	return profile.AgentMaintenancePrompt(lang)
}

func (s *appState) startMaintenance(lang domain.Language) {
	s.startMaintenanceWithPrompt(lang, t(s.tr, lang, "settings.profile.agentTitle"), s.maintenancePrompt(lang), nil)
}

func (s *appState) startMaintenanceWithPrompt(lang domain.Language, title, prompt string, onStarted func()) {
	req := agentcli.LaunchRequest{
		Title:   title,
		WorkDir: s.profileDir(),
		Prompt:  prompt,
		Source:  agentcli.SourceMaintenance,
	}
	cfg := s.settingsDraft.Peek().AgentCLI
	mode := strings.ToLower(strings.TrimSpace(cfg.LaunchMode))
	if mode != "" && mode != "app" {
		s.launchAgentOrFallback(lang, req, true)
		if onStarted != nil {
			onStarted()
		}
		return
	}
	fallback := func() {
		s.writeClipboard(req.Prompt)
		if s.opts.Profile != nil {
			s.toast(t(s.tr, lang, "settings.agentCli.fallbackCopiedAndOpened"))
		} else {
			s.toast(t(s.tr, lang, "settings.agentCli.fallbackCopied"))
		}
	}
	if s.opts.AgentCLI == nil {
		if s.opts.Profile != nil {
			s.runAsync(func() { _ = s.opts.Profile.OpenDir() })
		}
		fallback()
		return
	}
	s.runAsync(func() {
		cfg = s.adaptAgentConfig(cfg)
		started, fallbackCopy := s.opts.AgentCLI.RunInApp(s.ctx, cfg, req, func(final agentcli.RunState) {
			s.noteMaintenance(final.FinishedAt, final.Status)
			if final.FallbackCopy {
				if s.opts.Profile != nil {
					_ = s.opts.Profile.OpenDir()
				}
				s.post(fallback)
			}
			if final.Status == "succeeded" {
				changed := slices.Clone(final.ChangedFiles)
				s.post(func() { s.agentLastChanged.Set(changed) })
			}
			if s.opts.Profile != nil {
				_, _ = s.opts.Profile.Reload()
			}
			s.post(s.refreshVocabulary)
			if s.ctrl != nil && s.ctrl.Snapshot().Settings.Sync.Enabled {
				syncCtx, syncCancel := context.WithTimeout(s.ctx, 15*time.Second)
				_ = s.ctrl.TriggerSyncNow(syncCtx)
				syncCancel()
			}
		})
		if fallbackCopy {
			if s.opts.Profile != nil {
				_ = s.opts.Profile.OpenDir()
			}
			s.post(fallback)
			return
		}
		if started {
			if onStarted != nil {
				s.post(onStarted)
			}
			return
		}
		state := s.opts.AgentCLI.RunState()
		s.post(func() {
			if state.Status == "running" && state.Source == req.Source {
				if s.opts.AgentPresenter != nil && s.floating() {
					s.opts.AgentPresenter.Float()
				}
				return
			}
			if state.QueuedRequest != nil {
				s.toast(s.TPeek("agent.queueFull"))
				return
			}
			s.toast(t(s.tr, lang, "settings.profile.agentBusy"))
		})
	})
}

func renderProfileDirCard(s *appState, lang domain.Language, summarySig *mygoui.Signal[*profile.Summary], summaryLoaded *mygoui.Signal[bool], loadSummary func(bool)) {
	dirBadgeText := "~/.mypeless/"
	if d := s.profileDir(); d != "" {
		dirBadgeText = shortenHomeDir(d)
		if !strings.HasSuffix(dirBadgeText, "/") {
			dirBadgeText += "/"
		}
	}

	mygoui.Column().Style(cardStyle, style.Width(style.Fill), style.Gap(10)).Children(func() {
		mygoui.Row().Style(
			style.Direction(style.Horizontal),
			style.Align(style.Center),
			style.Justify(style.SpaceBetween),
			style.Gap(10),
			style.Wrap(true),
		).Children(func() {
			mygoui.Text(t(s.tr, lang, "settings.profile.title")).Style(sectionTitleStyle)
			statusBadge(dirBadgeText, toneNeutral)
		})

		mygoui.Text(func() string {
			if s.opts.Profile == nil {
				return t(s.tr, lang, "settings.profile.uninitialized")
			}
			if !summaryLoaded.Get() {
				return t(s.tr, lang, "settings.healthChecking")
			}
			ptr := summarySig.Get()
			if ptr == nil {
				return t(s.tr, lang, "settings.profile.uninitialized")
			}
			sum := *ptr
			if sum.PolishActive {
				return t(s.tr, lang, "settings.profile.summaryActive", sum.PinnedCount, sum.CorrectionCount, sum.LearnedCount, len(sum.SceneFiles))
			}
			return t(s.tr, lang, "settings.profile.summaryInactive", sum.PinnedCount, sum.CorrectionCount, sum.LearnedCount, len(sum.SceneFiles))
		}).Style(mutedTextStyle)

		mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(8), style.Wrap(true)).Children(func() {
			openBtn := mygoui.Button(t(s.tr, lang, "settings.profile.openDir")).
				Label(t(s.tr, lang, "settings.profile.openDir")).
				OnClick(func() {
					if s.opts.Profile == nil {
						return
					}
					s.runAsync(func() { _ = s.opts.Profile.OpenDir() })
				})
			if s.opts.Profile == nil {
				openBtn.Disabled(true)
			}
			reloadBtn := mygoui.Button(t(s.tr, lang, "settings.profile.reload")).
				Label(t(s.tr, lang, "settings.profile.reload")).
				OnClick(func() { loadSummary(true) })
			if s.opts.Profile == nil {
				reloadBtn.Disabled(true)
			}
		})
	})
}

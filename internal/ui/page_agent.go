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
		renderSettingsProfileAndVocabCard(s, lang)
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
		})
	}

	p := s.opts.AgentPresenter
	active := func() bool { status := runStateSig.Get().Status; return status != "" && status != "idle" }
	mygoui.Show(s.floating, func() {
		mygoui.Row().Style(style.Align(style.Center), style.Justify(style.SpaceBetween)).Children(func() {
			mygoui.Text(s.TPeek("agent.floating")).Style(mutedTextStyle)
			mygoui.Button(s.TPeek("agent.float.dockToApp")).OnClick(p.Dock)
		})
	}, func() {
		mygoui.Row().Style(style.Align(style.Center), style.Gap(8), style.Wrap(true)).Children(func() {
			mygoui.PrimaryButton(s.TPeek("agent.maintain.button")).Disabled(func() bool {
				state := runStateSig.Get()
				return state.Status == "running" && state.Source == agentcli.SourceMaintenance
			}).OnClick(func() { s.startMaintenance(lang) })
			if s.opts.CLIExecutable != "" {
				label := s.TPeek("agent.diagnose")
				mygoui.Button(label).OnClick(func() {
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
	mygoui.Show(func() bool { return len(historySig.Get()) > 0 }, func() {
		mygoui.Column().Style(style.Gap(6)).Children(func() {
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
					mygoui.Button(t(s.tr, lang, "scenes.rules.viewRules")).
						Label(t(s.tr, lang, "scenes.rules.viewRules")).
						OnClick(func() { s.page.Set(PageScenes) })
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
				mygoui.Column().Style(style.Gap(4)).Children(func() {
					for _, rec := range recs[:limit] {
						renderMaintenanceHistoryRow(s, lang, rec, now)
					}
				})
			})
		})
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

func renderSettingsProfileAndVocabCard(s *appState, lang domain.Language) {
	cardCtx, cardCancel := context.WithCancel(s.ctx)
	mygoui.OnCleanup(cardCancel)

	initSum := profile.Summary{}
	summarySig := mygoui.NewSignal(&initSum)
	summaryLoaded := mygoui.NewSignal(s.opts.Profile == nil)

	loadSummary := func(reload bool) {
		if s.opts.Profile == nil {
			return
		}
		s.runAsync(func() {
			var sum profile.Summary
			var err error
			if reload {
				sum, err = s.opts.Profile.Reload()
			} else {
				sum = s.opts.Profile.Summary()
			}
			s.post(func() {
				if cardCtx.Err() != nil {
					return
				}
				cp := sum
				summarySig.Set(&cp)
				summaryLoaded.Set(true)
				if reload {
					if err != nil {
						s.toastError(s.TPeek("vocab.failed"))
						return
					}
					s.refreshVocabulary()
					s.toast(s.TPeek("settings.profile.reloaded"))
				}
			})
		})
	}
	mygoui.Watch(s.vocabRevision.Get, func(_, _ int) { loadSummary(false) })
	renderProfileAndVocabCard(s, lang, summarySig, summaryLoaded, loadSummary)
}

func renderProfileAndVocabCard(s *appState, lang domain.Language, summarySig *mygoui.Signal[*profile.Summary], summaryLoaded *mygoui.Signal[bool], loadSummary func(bool)) {

	dirBadgeText := "~/.mypeless/"
	if d := s.profileDir(); d != "" {
		dirBadgeText = shortenHomeDir(d)
		if !strings.HasSuffix(dirBadgeText, "/") {
			dirBadgeText += "/"
		}
	}

	var vocabEditor domain.VocabularyEditor
	if provider, ok := s.ctrl.(interface {
		Vocabulary() domain.VocabularyEditor
	}); ok && provider.Vocabulary() != nil {
		vocabEditor = provider.Vocabulary()
	}

	mygoui.Column().Style(cardStyle, style.Gap(10)).Children(func() {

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
			if s.page.Peek() == PageAgent {
				mygoui.Button(t(s.tr, lang, "settings.profile.copyPrompt")).
					Label(t(s.tr, lang, "settings.profile.copyPrompt")).
					OnClick(func() {
						s.writeClipboard(s.maintenancePrompt(lang))
						s.toast(t(s.tr, lang, "settings.profile.promptCopied"))
					})
			}
			reloadBtn := mygoui.Button(t(s.tr, lang, "settings.profile.reload")).
				Label(t(s.tr, lang, "settings.profile.reload")).
				OnClick(func() { loadSummary(true) })
			if s.opts.Profile == nil {
				reloadBtn.Disabled(true)
			}
		})

		if s.page.Peek() == PageScenes {
			// Compact quick-add vocabulary section (synced bidirectionally with vocabulary.md)
			if vocabEditor != nil {
				mygoui.Divider()
				renderVocabularyPanel(s, lang, vocabEditor)
			}
			return
		}
	})
}

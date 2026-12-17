package ui

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/egoist/mygo/style"
	mygoui "github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/agentcli"
	"github.com/ybbapp/mypeless/internal/domain"
)

func renderAgentChoices(s *appState, lang domain.Language, det agentcli.Detection, selectProvider func(string), refresh func()) {
	cfg := s.settingsDraft.Peek().AgentCLI
	text := func(key string, args ...any) string { return t(s.tr, lang, "settings.agentCli."+key, args...) }
	available := det.Available
	mygoui.Row().Style(style.Align(style.Center), style.Justify(style.SpaceBetween)).Children(func() {
		mygoui.Text(text("available")).Style(style.FontSize(13), style.FontWeight(style.Semibold))
		if len(available) > 0 {
			mygoui.Text(text("count", len(available))).Style(smallLabelStyle)
		}
	})
	move := func(from, to int) {
		order := agentcli.NormalizePriorityOrder(s.settingsDraft.Peek().AgentCLI.PriorityOrder)
		left, right := slices.Index(order, available[from].Provider), slices.Index(order, available[to].Provider)
		if left < 0 || right < 0 {
			return
		}
		order[left], order[right] = order[right], order[left]
		s.settingsDraft.Update(func(settings domain.Settings) domain.Settings {
			settings.AgentCLI.PriorityOrder = order
			return settings
		})
		s.settingsDirty.Set(true)
		refresh()
	}
	home, _ := os.UserHomeDir()
	row := func(index int, provider, name, detail string) {
		selected := cfg.Provider == provider || provider == "auto" && cfg.Provider == ""
		appearance := subtleCardStyle
		if selected {
			appearance = style.Of(subtleCardStyle, style.Background(style.LightDark(lightTokens.AccentSoft, darkTokens.AccentSoft)), style.BorderColor(style.LightDark(lightTokens.Accent, darkTokens.Accent)))
		}
		mygoui.Row().Style(appearance, style.Padding(6, 10), style.Align(style.Center), style.Gap(6)).Children(func() {
			mygoui.Row().Style(style.Grow(1), style.Align(style.Center), style.Gap(10), style.Padding(3, 0)).Label(name).OnClick(func() { selectProvider(provider) }).Children(func() {
				if index >= 0 {
					statusBadge(fmt.Sprintf("#%d", index+1), toneNeutral)
				}
				mygoui.Column().Style(style.Grow(1), style.Gap(2)).Children(func() {
					mygoui.Text(name).Style(style.FontWeight(style.Semibold), style.FontSize(13))
					if detail != "" {
						mygoui.Text(detail).Style(smallLabelStyle)
					}
				})
				if selected {
					statusBadge(text("current"), toneAccent)
				}
			})
			if index >= 0 && len(available) > 1 {
				for offset, arrow := range []string{"↑", "↓"} {
					target := index + 2*offset - 1
					mygoui.Button(arrow).Label(arrow + " " + provider).Style(style.Padding(3, 9)).Disabled(target < 0 || target >= len(available)).OnClick(func() { move(index, target) })
				}
			}
		})
	}
	mygoui.Column().Style(style.Gap(6)).Children(func() {
		var names []string
		for _, agent := range available {
			name, _, _ := strings.Cut(agent.Name, " (")
			names = append(names, name)
		}
		row(-1, "auto", text("auto"), strings.Join(names, " → "))
		for index, agent := range available {
			path := agent.Path
			if home != "" && strings.HasPrefix(path, home+"/") {
				path = "~" + strings.TrimPrefix(path, home)
			}
			row(index, agent.Provider, agent.Name, path)
		}
		if len(available) == 0 && (det.Active == nil || det.Active.Provider != "custom") {
			mygoui.Text(text("empty")).Style(subtleCardStyle, smallLabelStyle)
		}
	})
}

func renderSettingsAgentCLICard(s *appState, lang domain.Language) {
	cardCtx, cardCancel := context.WithCancel(s.ctx)
	mygoui.OnCleanup(cardCancel)

	draft := s.settingsDraft.Peek().AgentCLI
	launchModeOpts := agentCLILaunchModeOptions(lang)
	termOpts := agentCLITerminalOptions(lang)

	initLaunchMode := strings.ToLower(strings.TrimSpace(draft.LaunchMode))
	if initLaunchMode == "" {
		initLaunchMode = "app"
	}

	fallbackSig := mygoui.NewSignal(draft.AutoFallback())
	launchModeSig := mygoui.NewSignal(initLaunchMode)
	launchModeSel := mygoui.NewSignal(labelForOption(launchModeOpts, initLaunchMode))
	termSel := mygoui.NewSignal(labelForOption(termOpts, draft.Terminal))
	cmdSig := mygoui.NewSignal(draft.Command)
	extraArgsSig := mygoui.NewSignal(draft.ExtraArgs)
	advancedOpen := mygoui.NewSignal(false)

	initDet := agentcli.Detection{}
	detSig := mygoui.NewSignal(&initDet)
	checkingSig := mygoui.NewSignal(s.opts.AgentCLI != nil)

	var revision int
	detectAsync := func(markChecking bool) {
		revision++
		request := revision
		if s.opts.AgentCLI == nil {
			if markChecking {
				checkingSig.Set(false)
			}
			return
		}
		cfg := s.settingsDraft.Peek().AgentCLI
		if markChecking {
			checkingSig.Set(true)
		}
		s.runAsync(func() {
			det := s.opts.AgentCLI.Detect(cfg)
			s.post(func() {
				if cardCtx.Err() != nil || request != revision {
					return
				}
				cp := det
				detSig.Set(&cp)
				checkingSig.Set(false)
			})
		})
	}
	if s.opts.AgentCLI != nil {
		detectAsync(false)
	}

	watchChange(fallbackSig.Get, func(enabled bool) {
		s.settingsDraft.Update(func(settings domain.Settings) domain.Settings {
			settings.AgentCLI.FallbackEnabled = new(enabled)
			return settings
		})
		s.settingsDirty.Set(true)
		detectAsync(true)
	})
	watchChange(launchModeSel.Get, func(lbl string) {
		val, ok := valueForOption(launchModeOpts, lbl)
		if !ok {
			return
		}
		launchModeSig.Set(val)
		s.settingsDraft.Update(func(c domain.Settings) domain.Settings {
			c.AgentCLI.LaunchMode = val
			return c
		})
		s.settingsDirty.Set(true)
	})
	watchChange(termSel.Get, func(lbl string) {
		val, ok := valueForOption(termOpts, lbl)
		if !ok {
			return
		}
		s.settingsDraft.Update(func(c domain.Settings) domain.Settings {
			c.AgentCLI.Terminal = val
			return c
		})
		s.settingsDirty.Set(true)
	})
	watchChange(cmdSig.Get, func(v string) {
		s.settingsDraft.Update(func(c domain.Settings) domain.Settings {
			c.AgentCLI.Command = strings.TrimSpace(v)
			return c
		})
		s.settingsDirty.Set(true)
		detectAsync(true)
	})
	watchChange(extraArgsSig.Get, func(v string) {
		s.settingsDraft.Update(func(c domain.Settings) domain.Settings {
			c.AgentCLI.ExtraArgs = strings.TrimSpace(v)
			return c
		})
		s.settingsDirty.Set(true)
	})

	agentStatusInfo := func() (string, badgeTone) {
		if checkingSig.Get() {
			return t(s.tr, lang, "settings.agentCli.statusChecking"), toneNeutral
		}
		ptr := detSig.Get()
		if ptr == nil {
			return t(s.tr, lang, "settings.agentCli.statusNotFound"), toneNeutral
		}
		det := *ptr
		if det.Active != nil {
			name := det.Active.Name
			if strings.TrimSpace(name) == "" {
				name = agentCLIProviderShortName(det.Active.Provider)
			}
			return t(s.tr, lang, "settings.agentCli.statusReady", name), toneSuccess
		}
		if len(det.Available) > 0 {
			name := det.Available[0].Name
			if strings.TrimSpace(name) == "" {
				name = agentCLIProviderShortName(det.Available[0].Provider)
			}
			return t(s.tr, lang, "settings.agentCli.statusReady", name), toneSuccess
		}
		if det.MissingConfigured {
			return t(s.tr, lang, "settings.agentCli.statusMissingConfigured"), toneInfo
		}
		return t(s.tr, lang, "settings.agentCli.statusNotFound"), toneNeutral
	}

	type overrides struct{ command, args string }
	byProvider := make(map[string]overrides)
	selectProvider := func(provider string) {
		previous := s.settingsDraft.Peek().AgentCLI
		if previous.Provider == provider || previous.Provider == "" && provider == "auto" {
			return
		}
		byProvider[previous.Provider] = overrides{previous.Command, previous.ExtraArgs}
		next := byProvider[provider]
		s.settingsDraft.Update(func(settings domain.Settings) domain.Settings {
			settings.AgentCLI.Provider = provider
			settings.AgentCLI.Command, settings.AgentCLI.ExtraArgs = next.command, next.args
			return settings
		})
		cmdSig.Set(next.command)
		extraArgsSig.Set(next.args)
		s.settingsDirty.Set(true)
		s.rememberAgentPreference(provider)
		detectAsync(true)
	}
	initRun := agentcli.RunState{Status: "idle"}
	if s.opts.AgentCLI != nil {
		initRun = s.opts.AgentCLI.RunState()
	}
	runSig := mygoui.NewSignal(&initRun)
	subscribeAgentRun(s, cardCtx, runSig)
	consoleExpanded := mygoui.NewSignal(true)
	diffExpanded := mygoui.NewSignal(false)
	mygoui.Column().Style(cardStyle, style.Gap(12)).Children(func() {
		// Top row: Local Agent CLI + non-error semantic badge + Refresh
		mygoui.Row().Style(
			style.Direction(style.Horizontal),
			style.Align(style.Center),
			style.Justify(style.SpaceBetween),
			style.Gap(10),
			style.Wrap(true),
		).Children(func() {
			mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(8), style.Wrap(true)).Children(func() {
				mygoui.Text(t(s.tr, lang, "settings.agentCli.title")).Style(sectionTitleStyle)
				reactiveStatusBadge(func() string {
					txt, _ := agentStatusInfo()
					return txt
				}, func() badgeTone {
					_, tone := agentStatusInfo()
					return tone
				})
			})
			mygoui.Button(t(s.tr, lang, "settings.omlx.refresh")).Label(s.TPeek("accessibility.refreshAgent")).OnClick(func() { detectAsync(true) })
		})

		mygoui.DynamicOn(detSig.Get, func(det *agentcli.Detection) {
			renderAgentChoices(s, lang, *det, selectProvider, func() { detectAsync(true) })
		})
		label := t(s.tr, lang, "settings.agentCli.fallback")
		mygoui.Row().Style(style.Align(style.Center), style.Gap(12)).Children(func() {
			mygoui.Column().Style(style.Grow(1), style.Gap(3)).Children(func() {
				mygoui.Text(label).Style(style.FontSize(13), style.FontWeight(style.Medium))
				mygoui.Text(t(s.tr, lang, "settings.agentCli.fallbackHint")).Style(smallLabelStyle)
			})
			mygoui.Switch(fallbackSig, "").Label(label)
		})
		// Launch Mode dropdown (In-app / Herdr / External Terminal)
		mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Justify(style.SpaceBetween), style.Gap(10)).Children(func() {
			mygoui.Text(t(s.tr, lang, "settings.agentCli.launchMode")).Style(style.FontSize(13), style.FontWeight(style.Medium))
			mygoui.Select(launchModeSel, optionLabels(launchModeOpts)).Label(t(s.tr, lang, "settings.agentCli.launchMode"))
		})

		// Launch Terminal dropdown — shown ONLY when Launch Mode == "terminal"
		mygoui.Show(func() bool { return launchModeSig.Get() == "terminal" }, func() {
			mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Justify(style.SpaceBetween), style.Gap(10)).Children(func() {
				mygoui.Text(t(s.tr, lang, "settings.agentCli.terminal")).Style(style.FontSize(13), style.FontWeight(style.Medium))
				mygoui.Select(termSel, optionLabels(termOpts)).Label(t(s.tr, lang, "settings.agentCli.terminal"))
			})
		})

		// Bottom row: collapsed Advanced Options toggle + Test Launch
		mygoui.Row().Style(
			style.Direction(style.Horizontal),
			style.Align(style.Center),
			style.Justify(style.SpaceBetween),
			style.Gap(10),
			style.Wrap(true),
		).Children(func() {
			mygoui.Button(func() string {
				if advancedOpen.Get() {
					return t(s.tr, lang, "settings.agentCli.advancedHide")
				}
				return t(s.tr, lang, "settings.agentCli.advancedShow")
			}).Label(t(s.tr, lang, "settings.agentCli.advancedLabel")).OnClick(func() {
				advancedOpen.Set(!advancedOpen.Peek())
			})

			mygoui.Button(t(s.tr, lang, "settings.agentCli.testLaunch")).
				Label(t(s.tr, lang, "settings.agentCli.testLaunch")).
				OnClick(func() {
					workDir := ""
					if s.opts.Profile != nil {
						workDir = s.opts.Profile.Dir()
					}
					s.launchAgentOrFallback(lang, agentcli.LaunchRequest{
						Title:   t(s.tr, lang, "settings.agentCli.testTitle"),
						WorkDir: workDir,
						Prompt:  t(s.tr, lang, "settings.agentCli.testPrompt"),
						Source:  agentcli.SourceTest,
					}, false)
				})
		})
		renderAnchoredConsole(s, lang, runSig, agentcli.SourceTest, consoleExpanded, diffExpanded)
		mygoui.DynamicOn(detSig.Get, func(d *agentcli.Detection) {
			mygoui.Show(func() bool { return !checkingSig.Get() }, func() {
				mygoui.Row().Style(style.Gap(8), style.Wrap(true)).Children(func() {
					provider := s.settingsDraft.Peek().AgentCLI.Provider
					if d.Active != nil || len(d.Available) > 0 {
						mygoui.PrimaryButton(s.TPeek("setup.launch")).Disabled(s.settingsDirty.Get).OnClick(func() { s.handoff(lang, provider, false) })
					}
					mygoui.Button(s.TPeek("setup.copy")).OnClick(func() { s.handoff(lang, provider, true) })
				})
			})
		})
		if s.opts.CLIExecutable != "" {
			// Hand off the exact running binary, even outside /Applications or
			// when the agent was started without the user's interactive PATH.
			prompt := t(s.tr, lang, "cli.agent.prompt", agentcli.ShellQuote(s.opts.CLIExecutable))
			mygoui.Column().Style(subtleCardStyle, style.Gap(8)).Children(func() {
				mygoui.Text(t(s.tr, lang, "cli.agent.hint")).Style(smallLabelStyle)
				mygoui.Row().Style(style.Gap(8), style.Wrap(true)).Children(func() {
					label := t(s.tr, lang, "cli.agent.launch")
					mygoui.Button(label).Label(label).OnClick(func() {
						s.launchAgentOrFallback(lang, agentcli.LaunchRequest{
							Title: label, Prompt: prompt, Source: agentcli.SourceDiagnosis,
						}, false)
					})
					copyLabel := t(s.tr, lang, "cli.agent.copy")
					mygoui.Button(copyLabel).Label(copyLabel).OnClick(func() {
						s.writeClipboard(prompt)
						s.toast(t(s.tr, lang, "cli.agent.copied"))
					})
					if report := s.opts.DiagnosticReport; report != nil {
						reportLabel := t(s.tr, lang, "cli.agent.report")
						busy := mygoui.NewSignal(false)
						mygoui.Button(reportLabel).Label(reportLabel).Disabled(busy.Get).OnClick(func() {
							busy.Set(true)
							s.runAsync(func() {
								data := report(cardCtx, lang)
								s.post(func() {
									if cardCtx.Err() != nil {
										return
									}
									busy.Set(false)
									s.writeClipboard(data)
									s.toast(t(s.tr, lang, "cli.agent.reportCopied"))
								})
							})
						})
					}
				})
			})
			renderAnchoredConsole(s, lang, runSig, agentcli.SourceDiagnosis, consoleExpanded, diffExpanded)
		}

		// Collapsible Advanced Options (Command Path + Extra Args)
		mygoui.Show(advancedOpen, func() {
			mygoui.Column().Style(subtleCardStyle, style.Gap(8)).Children(func() {
				custom := t(s.tr, lang, "settings.agentCli.custom")
				mygoui.Button(custom).Label(custom).OnClick(func() { selectProvider("custom") })
				mygoui.Show(func() bool {
					provider := s.settingsDraft.Get().AgentCLI.Provider
					return provider != "" && provider != "auto"
				}, func() {
					mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(10)).Children(func() {
						mygoui.Text(t(s.tr, lang, "settings.agentCli.command")).Style(smallLabelStyle, style.Width(100))
						mygoui.TextInput(cmdSig).
							Placeholder(t(s.tr, lang, "settings.agentCli.commandPlaceholder")).
							Label(t(s.tr, lang, "settings.agentCli.command")).
							Style(style.Grow(1))
					})
					mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(10)).Children(func() {
						mygoui.Text(t(s.tr, lang, "settings.agentCli.extraArgs")).Style(smallLabelStyle, style.Width(100))
						mygoui.TextInput(extraArgsSig).
							Placeholder(t(s.tr, lang, "settings.agentCli.extraArgsPlaceholder")).
							Label(t(s.tr, lang, "settings.agentCli.extraArgs")).
							Style(style.Grow(1))
					})
				})
				renderPricingSource(s, lang)
			})
		})
	})
}

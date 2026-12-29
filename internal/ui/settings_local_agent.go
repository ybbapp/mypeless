package ui

import (
	"context"
	"strings"

	"github.com/egoist/mygo/style"
	mygoui "github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/agentcli"
	"github.com/ybbapp/mypeless/internal/domain"
)

// renderLocalAgentCard renders Local Engine & Agent's Local Agent card:
// Codex CLI readiness + local maintenance CLI detection and priority order.
func renderLocalAgentCard(s *appState, lang domain.Language) {
	cardCtx, cardCancel := context.WithCancel(s.ctx)
	mygoui.OnCleanup(cardCancel)

	codexInstalled := mygoui.NewSignal(s.opts.CodexAvailable != nil && s.opts.CodexAvailable())
	codexTestMsg := mygoui.NewSignal("")
	codexTestOk := mygoui.NewSignal(false)
	codexTesting := mygoui.NewSignal(false)

	probeCodex := func(updateInstalled bool) {
		if updateInstalled {
			codexInstalled.Set(s.opts.CodexAvailable != nil && s.opts.CodexAvailable())
		}
	}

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
		probeCodex(markChecking)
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

	headerBadge := func() (string, badgeTone) {
		if checkingSig.Get() {
			return t(s.tr, lang, "settings.agentCli.statusChecking"), toneNeutral
		}
		if codexInstalled.Get() {
			return t(s.tr, lang, "settings.localAgent.codexReady"), toneSuccess
		}
		if ptr := detSig.Get(); ptr != nil && len(ptr.Available) > 0 {
			return t(s.tr, lang, "settings.localAgent.detectedCount", len(ptr.Available)), toneSuccess
		}
		return t(s.tr, lang, "settings.localAgent.notDetected"), toneNeutral
	}

	codexPath := func() string {
		if ptr := detSig.Get(); ptr != nil {
			for _, a := range ptr.Available {
				if strings.EqualFold(a.Provider, "codex") && strings.TrimSpace(a.Path) != "" {
					return shortenHomeDir(a.Path)
				}
			}
			if ptr.Active != nil && strings.EqualFold(ptr.Active.Provider, "codex") && strings.TrimSpace(ptr.Active.Path) != "" {
				return shortenHomeDir(ptr.Active.Path)
			}
		}
		return ""
	}

	initRun := agentcli.RunState{Status: "idle"}
	if s.opts.AgentCLI != nil {
		initRun = s.opts.AgentCLI.RunState()
	}
	runSig := mygoui.NewSignal(&initRun)
	subscribeAgentRun(s, cardCtx, runSig)
	consoleExpanded := mygoui.NewSignal(true)
	diffExpanded := mygoui.NewSignal(false)

	mygoui.Column().Style(cardStyle, style.Width(style.Fill), style.Gap(12)).Children(func() {
		// Header: Local Agent + Status badge + Refresh
		hRow(func() {
			hRow(func() {
				mygoui.Text(t(s.tr, lang, "settings.localAgent.title")).Style(sectionTitleStyle)
				reactiveStatusBadge(func() string {
					txt, _ := headerBadge()
					return txt
				}, func() badgeTone {
					_, tone := headerBadge()
					return tone
				})
			}, style.Gap(8), style.Wrap(true))

			mygoui.Button(t(s.tr, lang, "settings.localAgent.recheck")).
				Label(s.TPeek("accessibility.refreshAgent")).
				Style(style.NoShrink(true)).
				OnClick(func() { detectAsync(true) })
		}, style.Justify(style.SpaceBetween), style.Wrap(true))

		// Sub-section 1: Codex (Voice polish & multi-turn sessions)
		mygoui.Text(t(s.tr, lang, "settings.localAgent.codexSection")).Style(style.FontSize(13), style.FontWeight(style.Semibold), style.Width(style.Fill))

		mygoui.Show(codexInstalled, func() {
			mygoui.Column().Style(style.Width(style.Fill), style.Gap(10)).Children(func() {
				hRow(func() {
					hRow(func() {
						mygoui.Box().Style(
							style.Width(8),
							style.Height(8),
							style.Radius(4),
							style.NoShrink(true),
							style.Dynamic(func() style.Attr {
								return style.Background(TokensFor(mygoui.Current().Theme().Dark).Success)
							}),
						)
						mygoui.Text(t(s.tr, lang, "settings.localAgent.codexCliReady")).Style(style.FontSize(13), style.FontWeight(style.Medium))
						mygoui.Show(func() bool { return codexPath() != "" }, func() {
							mygoui.Text(codexPath).Style(mutedTextStyle, style.Font("Menlo"), style.SingleLine(true), style.MaxLines(1), style.Ellipsis("…"))
						})
					}, style.Grow(1), style.Width(0), style.Wrap(true))

					hRow(func() {
						mygoui.Show(func() bool { return codexTestMsg.Get() != "" }, func() {
							reactiveStatusBadge(codexTestMsg.Get, func() badgeTone {
								if codexTestOk.Get() {
									return toneSuccess
								}
								if codexTesting.Get() {
									return toneInfo
								}
								return toneDanger
							})
						})
						mygoui.Button(t(s.tr, lang, "settings.localAgent.testCodex")).
							Label("Test Codex Connection").
							Disabled(codexTesting.Get).
							Style(style.NoShrink(true)).
							OnClick(func() {
								if s.ctrl == nil || codexTesting.Peek() {
									return
								}
								cfg := s.settingsDraft.Peek().LLM
								cfg.Provider = string(domain.LLMCodex)
								cfg.BaseURL = ""
								codexTesting.Set(true)
								codexTestOk.Set(false)
								codexTestMsg.Set(t(s.tr, lang, "settings.healthChecking"))
								s.runAsync(func() {
									err := s.ctrl.TestLLMConnection(context.Background(), cfg)
									s.post(func() {
										codexTesting.Set(false)
										if err != nil {
											codexTestOk.Set(false)
											codexTestMsg.Set(formatLLMConnectionError(s.tr, lang, err))
										} else {
											codexTestOk.Set(true)
											codexTestMsg.Set(t(s.tr, lang, "settings.llmCodexConnected"))
										}
									})
								})
							})
					}, style.NoShrink(true))
				}, style.Justify(style.SpaceBetween), style.Wrap(true))
			})
		}, func() {
			// Gentle missing-Codex installation guide card (non-error subtleCardStyle)
			mygoui.Column().Style(subtleCardStyle, style.Width(style.Fill), style.Gap(8)).Children(func() {
				mygoui.Text(t(s.tr, lang, "settings.localAgent.codexMissingTitle")).Style(style.FontSize(13.5), style.FontWeight(style.Semibold), style.Width(style.Fill))
				mygoui.Text(t(s.tr, lang, "settings.localAgent.codexMissingDesc")).Style(mutedTextStyle, style.Width(style.Fill))

				hRow(func() {
					mygoui.Box().Style(
						style.Grow(1),
						style.Width(0),
						style.Padding(7, 10),
						style.Radius(7),
						style.Background(style.Palette.Surface),
						style.BorderWidth(1),
						style.BorderColor(style.Palette.Border),
					).Children(func() {
						mygoui.Text(codexInstallCommand).Style(
							style.Font("Menlo"),
							style.FontSize(12),
							style.Width(style.Fill),
							style.SingleLine(true),
							style.MaxLines(1),
							style.Ellipsis("…"),
						)
					})
					mygoui.Button(t(s.tr, lang, "common.copyCommand")).
						Label(t(s.tr, lang, "common.copyCommand")).
						Style(style.NoShrink(true)).
						OnClick(func() {
							s.writeClipboard(codexInstallCommand)
							s.toast(t(s.tr, lang, "settings.localAgent.installCmdCopied"))
						})
				}, style.Gap(8))

				hRow(func() {
					if s.opts.OpenExternalURL != nil {
						mygoui.Button(t(s.tr, lang, "settings.localAgent.openDocs")).
							Style(style.NoShrink(true)).
							OnClick(func() { s.opts.OpenExternalURL(codexDocsURL) })
					}
					mygoui.Button(t(s.tr, lang, "settings.localAgent.recheck")).
						Style(style.NoShrink(true)).
						OnClick(func() { detectAsync(true) })
				}, style.Gap(8), style.Wrap(true))
			})
		})

		mygoui.Divider()

		// Sub-section 2: Maintenance & Diagnostics CLI priority
		mygoui.Text(t(s.tr, lang, "settings.localAgent.cliSection")).Style(style.FontSize(13), style.FontWeight(style.Semibold), style.Width(style.Fill))

		mygoui.DynamicOn(detSig.Get, func(det *agentcli.Detection) {
			renderAgentChoices(s, lang, *det, selectProvider, func() { detectAsync(true) })
		})

		fallbackLabel := t(s.tr, lang, "settings.agentCli.fallback")
		hRow(func() {
			mygoui.Column().Style(style.Grow(1), style.Width(0), style.Gap(3)).Children(func() {
				mygoui.Text(fallbackLabel).Style(style.FontSize(13), style.FontWeight(style.Medium))
				mygoui.Text(t(s.tr, lang, "settings.agentCli.fallbackHint")).Style(smallLabelStyle, style.Width(style.Fill))
			})
			mygoui.Switch(fallbackSig, "").Label(fallbackLabel)
		}, style.Justify(style.SpaceBetween))

		// Bottom row: collapsed Advanced Options toggle + Test Launch
		hRow(func() {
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
		}, style.Justify(style.SpaceBetween), style.Wrap(true))

		renderAnchoredConsole(s, lang, runSig, agentcli.SourceTest, consoleExpanded, diffExpanded)

		// Collapsible Advanced Settings (launch mode, terminal, custom cmd/args, pricing, diagnostics)
		mygoui.Show(advancedOpen, func() {
			mygoui.Column().Style(subtleCardStyle, style.Width(style.Fill), style.Gap(10)).Children(func() {
				hRow(func() {
					mygoui.Text(t(s.tr, lang, "settings.agentCli.launchMode")).Style(style.FontSize(13), style.FontWeight(style.Medium))
					mygoui.Select(launchModeSel, optionLabels(launchModeOpts)).Label(t(s.tr, lang, "settings.agentCli.launchMode"))
				}, style.Justify(style.SpaceBetween), style.Wrap(true))

				mygoui.Show(func() bool { return launchModeSig.Get() == "terminal" }, func() {
					hRow(func() {
						mygoui.Text(t(s.tr, lang, "settings.agentCli.terminal")).Style(style.FontSize(13), style.FontWeight(style.Medium))
						mygoui.Select(termSel, optionLabels(termOpts)).Label(t(s.tr, lang, "settings.agentCli.terminal"))
					}, style.Justify(style.SpaceBetween), style.Wrap(true))
				})

				custom := t(s.tr, lang, "settings.agentCli.custom")
				mygoui.Button(custom).Label(custom).OnClick(func() { selectProvider("custom") })
				mygoui.Show(func() bool {
					provider := s.settingsDraft.Get().AgentCLI.Provider
					return provider != "" && provider != "auto"
				}, func() {
					hRow(func() {
						mygoui.Text(t(s.tr, lang, "settings.agentCli.command")).Style(smallLabelStyle, style.Width(100), style.NoShrink(true))
						mygoui.TextInput(cmdSig).
							Placeholder(t(s.tr, lang, "settings.agentCli.commandPlaceholder")).
							Label(t(s.tr, lang, "settings.agentCli.command")).
							Style(style.Grow(1), style.Width(0))
					})
					hRow(func() {
						mygoui.Text(t(s.tr, lang, "settings.agentCli.extraArgs")).Style(smallLabelStyle, style.Width(100), style.NoShrink(true))
						mygoui.TextInput(extraArgsSig).
							Placeholder(t(s.tr, lang, "settings.agentCli.extraArgsPlaceholder")).
							Label(t(s.tr, lang, "settings.agentCli.extraArgs")).
							Style(style.Grow(1), style.Width(0))
					})
				})

				renderPricingSource(s, lang)

				if s.opts.CLIExecutable != "" {
					prompt := t(s.tr, lang, "cli.agent.prompt", agentcli.ShellQuote(s.opts.CLIExecutable))
					mygoui.Divider()
					mygoui.Text(t(s.tr, lang, "cli.agent.hint")).Style(smallLabelStyle, style.Width(style.Fill))
					hRow(func() {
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
					}, style.Gap(8), style.Wrap(true))
				}
			})
		})
	})
}

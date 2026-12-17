package ui

import (
	"context"
	"strings"

	"github.com/egoist/mygo/style"
	mygoui "github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/agentcli"
	"github.com/ybbapp/mypeless/internal/domain"
)

// SetupPrompter binds a new, user-initiated handoff to the running desktop.
type SetupPrompter interface {
	SetupPrompt(context.Context, domain.Language) (string, error)
}

func (s *appState) handoff(lang domain.Language, provider string, copyOnly bool) {
	cfg := s.snap.Peek().Settings.AgentCLI
	if cfg.Provider != provider {
		cfg.Command = ""
		cfg.ExtraArgs = ""
	}
	cfg.Provider = provider
	cfg.LaunchMode = "terminal"
	exe := s.opts.CLIExecutable
	if exe == "" {
		exe = "mypeless"
	}
	prompt := t(s.tr, lang, "setup.prompt", agentcli.ShellQuote(exe))
	title := t(s.tr, lang, "setup.title")
	s.runAsync(func() {
		if service := s.opts.Setup; service != nil {
			var err error
			prompt, err = service.SetupPrompt(s.ctx, lang)
			if err != nil || strings.TrimSpace(prompt) == "" {
				s.post(func() { s.toastError(t(s.tr, lang, "setup.failed")) })
				return
			}
		}
		if copyOnly || s.opts.AgentCLI == nil {
			s.post(func() { s.copyText(prompt) })
			return
		}
		result := s.opts.AgentCLI.Launch(s.ctx, cfg, agentcli.LaunchRequest{Title: title, Prompt: prompt})
		s.post(func() {
			switch {
			case result.Launched:
				s.toast(t(s.tr, lang, "setup.opened"))
			case result.Reason == "busy":
				s.toast(t(s.tr, lang, "settings.profile.agentBusy"))
			default:
				s.writeClipboard(prompt)
				s.toast(t(s.tr, lang, "settings.agentCli.fallbackCopied"))
			}
		})
	})
}

func renderSetupActions(s *appState, lang domain.Language) {
	ctx, cancel := context.WithCancel(s.ctx)
	mygoui.OnCleanup(cancel)
	detected := mygoui.NewSignal((*agentcli.Detection)(nil))
	cfg := s.settingsDraft.Peek().AgentCLI
	s.runAsync(func() {
		var d agentcli.Detection
		if s.opts.AgentCLI != nil {
			d = s.opts.AgentCLI.Detect(cfg)
		}
		s.post(func() {
			if ctx.Err() == nil {
				detected.Set(&d)
			}
		})
	})

	label := func(k string) string { return t(s.tr, lang, k) }
	mygoui.Column().Style(style.Gap(12)).Children(func() {
		mygoui.DynamicOn(detected.Get, func(d *agentcli.Detection) {
			if d == nil {
				mygoui.Text(label("setup.search")).Style(mutedTextStyle)
				return
			}
			agents := d.Available
			if len(agents) == 0 && d.Active != nil && d.Active.Installed {
				agents = []agentcli.DetectedAgent{*d.Active}
			}
			preferred := 0
			if d.Active != nil {
				for i, agent := range agents {
					if agent.Provider == d.Active.Provider {
						preferred = i
						break
					}
				}
			}
			selected := mygoui.NewSignal(preferred)
			if len(agents) > 0 {
				mygoui.Row().Style(style.Wrap(true), style.Gap(6)).Children(func() {
					for i, a := range agents {
						name, _, _ := strings.Cut(a.Name, " (")
						if name == "" {
							name = agentCLIProviderShortName(a.Provider)
						}
						mygoui.Button(name).Style(style.Radius(16), style.Dynamic(func() style.Attr {
							if selected.Get() == i {
								return style.Of(style.Background(currentTokens().AccentSoft), style.BorderColor(style.Palette.Accent))
							}
							return style.Attr{}
						})).OnClick(func() { selected.Set(i) })
					}
				})
				mygoui.Text(label("setup.hint")).Style(mutedTextStyle)
			} else {
				mygoui.Text(label("setup.paste")).Style(mutedTextStyle)
			}
			run := func(copyOnly bool) {
				provider := "auto"
				if len(agents) > 0 {
					provider = agents[selected.Peek()].Provider
				}
				launch := func() { s.handoff(lang, provider, copyOnly) }
				s.finishBasics(launch)
			}
			mygoui.Row().Style(style.Gap(10), style.Wrap(true)).Children(func() {
				if len(agents) > 0 {
					mygoui.PrimaryButton(label("setup.launch")).Disabled(func() bool { return s.syncBusy.Get() || s.settingsDirty.Get() }).OnClick(func() { run(false) })
				}
				mygoui.Button(label("setup.copy")).Disabled(s.syncBusy.Get).OnClick(func() { run(true) })
			})
		})
	})
}

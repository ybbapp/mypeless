package ui

import (
	"context"
	"fmt"
	"slices"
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
		result := s.opts.AgentCLI.Launch(s.ctx, cfg, agentcli.LaunchRequest{Title: title, Prompt: prompt, Source: agentcli.SourceSetup})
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

type setupReviewer interface {
	SubscribeSetup(context.Context) <-chan domain.SetupState
	Pending(string, string) (domain.SetupPlan, domain.SetupValues, bool)
	ConfirmSetup(context.Context, string, string, string, string)
	Cancel(string)
}

func renderSetupReview(s *appState) {
	service, ok := s.opts.Setup.(setupReviewer)
	if !ok {
		return
	}
	state := mygoui.NewSignal(domain.SetupState{})
	ctx, cancel := context.WithCancel(s.ctx)
	mygoui.OnCleanup(cancel)
	updates := service.SubscribeSetup(ctx)
	s.runAsync(func() {
		for update := range updates {
			s.post(func() {
				if ctx.Err() != nil {
					return
				}
				state.Set(update)
				switch update.Phase {
				case "completed":
					s.toast(s.TPeek("setup.completed"))
				case "partial":
					s.toastError(s.TPeek("setup.partial"))
				case "rolled_back", "failed", "stale", "conflict", "expired":
					s.toastError(s.TPeek("setup.failed"))
				}
			})
		}
	})
	mygoui.DynamicOn(state.Get, func(update domain.SetupState) {
		if update.Phase != "waiting_user" {
			return
		}
		sid, id := update.SessionID, update.PlanID
		plan, values, ok := service.Pending(sid, id)
		if !ok {
			return
		}
		open := mygoui.NewSignal(true)
		mygoui.Dialog(open, func(panel mygoui.Element) {
			panel.Style(style.Width(540), style.Padding(22), style.Gap(12))
			mygoui.Text(s.TPeek("setup.title")).Style(sectionTitleStyle)
			mygoui.Text(s.TPeek("setup.review", values.STT.Provider, values.STT.BaseURL, values.STT.Model, values.LLM.Provider, values.LLM.BaseURL, values.LLM.Model))
			mygoui.ScrollView().Style(style.Height(168), style.Width(style.Fill)).Children(func() {
				mygoui.Column().Style(style.Gap(6)).Children(func() {
					for _, change := range plan.Changes {
						mygoui.Text(fmt.Sprintf("%s   %v → %v", change.Key, change.Before, change.After))
					}
					if len(plan.Risks) > 0 {
						mygoui.Text(s.TPeek("setup.risks"))
					}
				})
			})
			sttKey, llmKey := mygoui.NewSignal(""), mygoui.NewSignal("")
			needSTT := slices.Contains(plan.Dependencies, "stt_key")
			needLLM := slices.Contains(plan.Dependencies, "llm_key")
			if needSTT {
				mygoui.TextInput(sttKey).Password(true).Placeholder("STT " + s.TPeek("settings.apiKey")).Label("STT " + s.TPeek("settings.apiKey"))
			}
			if needLLM {
				mygoui.TextInput(llmKey).Password(true).Placeholder("LLM " + s.TPeek("settings.apiKey")).Label("LLM " + s.TPeek("settings.apiKey"))
			}
			mygoui.Row().Style(style.Gap(10)).Children(func() {
				mygoui.Button(s.TPeek("common.cancel")).OnClick(func() { service.Cancel(sid) })
				mygoui.PrimaryButton(s.TPeek("setup.confirm")).Disabled(func() bool {
					return needSTT && strings.TrimSpace(sttKey.Get()) == "" || needLLM && strings.TrimSpace(llmKey.Get()) == ""
				}).OnClick(func() {
					speech, language := sttKey.Peek(), llmKey.Peek()
					sttKey.Set("")
					llmKey.Set("")
					open.Set(false)
					s.runAsync(func() { service.ConfirmSetup(s.ctx, sid, id, speech, language) })
				})
			})
		})
	})
}

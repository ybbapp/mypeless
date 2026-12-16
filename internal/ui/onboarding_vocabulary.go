package ui

import (
	"context"
	"strings"

	"github.com/egoist/mygo/style"
	mygoui "github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/agentcli"
	"github.com/ybbapp/mypeless/internal/domain"
)

func renderOnboardingVocabulary(s *appState, lang domain.Language) {
	mygoui.Text(t(s.tr, lang, "onboarding.vocabulary.title")).Style(pageTitleStyle)
	mygoui.Text(t(s.tr, lang, "onboarding.vocabulary.subtitle")).Style(mutedTextStyle)

	enabled := mygoui.NewSignal(s.settingsDraft.Peek().ProfileMaintenance.Enabled)
	watchChange(enabled.Get, func(on bool) {
		s.settingsDraft.Update(func(cfg domain.Settings) domain.Settings {
			cfg.ProfileMaintenance.Enabled = on
			if on && strings.TrimSpace(cfg.ProfileMaintenance.Interval) == "" {
				cfg.ProfileMaintenance.Interval = "daily"
			}
			return cfg
		})
		s.settingsDirty.Set(true)
	})
	enableLabel := t(s.tr, lang, "onboarding.vocabulary.enable")
	mygoui.Row().Style(subtleCardStyle, style.Align(style.Center), style.Justify(style.SpaceBetween), style.Gap(12)).Children(func() {
		mygoui.Column().Style(style.Gap(3), style.Grow(1)).Children(func() {
			mygoui.Text(enableLabel).Style(style.FontSize(13), style.FontWeight(style.Medium))
			mygoui.Text(t(s.tr, lang, "onboarding.vocabulary.enableHint")).Style(mutedTextStyle)
		})
		mygoui.Switch(enabled, "").Label(enableLabel)
	})

	cardCtx, cancel := context.WithCancel(s.ctx)
	mygoui.OnCleanup(cancel)
	detSig := mygoui.NewSignal(&agentcli.Detection{})
	checking := mygoui.NewSignal(s.opts.AgentCLI != nil)
	var revision int
	detect := func() {
		revision++
		request := revision
		if s.opts.AgentCLI == nil {
			checking.Set(false)
			return
		}
		cfg := s.settingsDraft.Peek().AgentCLI
		s.runAsync(func() {
			det := s.opts.AgentCLI.Detect(cfg)
			s.post(func() {
				if cardCtx.Err() != nil || request != revision {
					return
				}
				cp := det
				detSig.Set(&cp)
				checking.Set(false)
			})
		})
	}
	if s.opts.AgentCLI != nil {
		detect()
	}

	mygoui.Show(checking.Get, func() {
		mygoui.Text(t(s.tr, lang, "settings.agentCli.statusChecking")).Style(mutedTextStyle)
	}, func() {
		mygoui.DynamicOn(detSig.Get, func(det *agentcli.Detection) {
			if det == nil || len(det.Available) == 0 {
				renderOnboardingVocabularyEmpty(s, lang)
				return
			}
			renderOnboardingVocabularyAgents(s, lang, *det, enabled)
		})
	})
}

func renderOnboardingVocabularyEmpty(s *appState, lang domain.Language) {
	mygoui.Column().Style(subtleCardStyle, style.Gap(4)).Children(func() {
		mygoui.Text(t(s.tr, lang, "onboarding.vocabulary.empty")).Style(style.FontSize(13), style.FontWeight(style.Semibold))
		mygoui.Text(t(s.tr, lang, "onboarding.vocabulary.emptyHint",
			t(s.tr, lang, "settings.aiConfig"),
			t(s.tr, lang, "settings.profile.title"),
		)).Style(mutedTextStyle)
	})
}

func renderOnboardingVocabularyAgents(s *appState, lang domain.Language, det agentcli.Detection, enabled *mygoui.Signal[bool]) {
	mygoui.Text(t(s.tr, lang, "onboarding.vocabulary.detected")).Style(style.FontSize(13), style.FontWeight(style.Semibold))
	selectProvider := func(provider string) {
		current := s.settingsDraft.Peek().AgentCLI.Provider
		if current == provider || (provider == "auto" && (current == "" || current == "auto")) {
			return
		}
		s.settingsDraft.Update(func(cfg domain.Settings) domain.Settings {
			cfg.AgentCLI.Provider = provider
			return cfg
		})
		s.settingsDirty.Set(true)
		s.rememberAgentPreference(provider)
	}
	mygoui.Column().Style(style.Gap(6)).Children(func() {
		renderOnboardingAgentRow(s, lang, "auto", t(s.tr, lang, "settings.agentCli.auto"), selectProvider)
		for _, agent := range det.Available {
			name := agent.Name
			if strings.TrimSpace(name) == "" {
				name = agentCLIProviderShortName(agent.Provider)
			}
			renderOnboardingAgentRow(s, lang, agent.Provider, name, selectProvider)
		}
	})
	mygoui.Show(enabled.Get, func() {
		options := profileMaintenanceIntervalOptions(lang)
		current := strings.TrimSpace(s.settingsDraft.Peek().ProfileMaintenance.Interval)
		if current == "" {
			current = "daily"
		}
		selected := mygoui.NewSignal(labelForOption(options, current))
		watchChange(selected.Get, func(label string) {
			value, ok := valueForOption(options, label)
			if !ok {
				return
			}
			s.settingsDraft.Update(func(cfg domain.Settings) domain.Settings {
				cfg.ProfileMaintenance.Interval = value
				return cfg
			})
			s.settingsDirty.Set(true)
		})
		label := t(s.tr, lang, "settings.profile.scheduledInterval")
		mygoui.Row().Style(style.Align(style.Center), style.Justify(style.SpaceBetween), style.Gap(10)).Children(func() {
			mygoui.Text(label).Style(smallLabelStyle)
			mygoui.Select(selected, optionLabels(options)).Label(label)
		})
	})
}

func renderOnboardingAgentRow(s *appState, lang domain.Language, provider, name string, selectProvider func(string)) {
	selected := func() bool {
		current := s.settingsDraft.Get().AgentCLI.Provider
		return current == provider || (provider == "auto" && (current == "" || current == "auto"))
	}
	mygoui.Row().Style(
		style.Dynamic(func() style.Attr {
			appearance := subtleCardStyle
			if selected() {
				appearance = style.Of(appearance, style.Background(style.LightDark(lightTokens.AccentSoft, darkTokens.AccentSoft)), style.BorderColor(style.LightDark(lightTokens.Accent, darkTokens.Accent)))
			}
			return style.Of(appearance, style.Padding(8, 12), style.Align(style.Center), style.Justify(style.SpaceBetween), style.Gap(8))
		}),
	).Label(name).OnClick(func() { selectProvider(provider) }).Children(func() {
		mygoui.Text(name).Style(style.FontSize(13), style.FontWeight(style.Medium), style.Grow(1))
		mygoui.Show(selected, func() {
			statusBadge(t(s.tr, lang, "settings.agentCli.current"), toneAccent)
		})
	})
}

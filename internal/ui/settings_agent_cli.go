package ui

import (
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

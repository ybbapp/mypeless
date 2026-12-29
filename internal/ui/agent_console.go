package ui

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/style"
	mygoui "github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/agentcli"
	"github.com/ybbapp/mypeless/internal/domain"
)

type consoleRow struct {
	agentcli.LogEntry
	occurrence int
}

func consoleRows(state *agentcli.RunState) []consoleRow {
	rows := make([]consoleRow, 0, max(len(state.Logs), len(state.LogLines)))
	seen := make(map[agentcli.LogEntry]int)
	add := func(entry agentcli.LogEntry) {
		seen[entry]++
		rows = append(rows, consoleRow{entry, seen[entry]})
	}
	for _, entry := range state.Logs {
		add(entry)
	}
	if len(state.Logs) == 0 {
		for _, line := range state.LogLines {
			add(agentcli.LogEntry{Kind: agentcli.LogKindOutput, Text: line})
		}
		if len(rows) == 0 && state.LastLine != "" {
			add(agentcli.LogEntry{Kind: agentcli.LogKindOutput, Text: state.LastLine})
		}
	}
	return rows
}

func consoleLine(row consoleRow) (string, style.Color) {
	switch row.Kind {
	case agentcli.LogKindSystem:
		return "· " + row.Text, style.Hex("#8B949E")
	case agentcli.LogKindCommand:
		return "$ " + row.Text, style.Hex("#58A6FF")
	case agentcli.LogKindTool:
		return "⚙ " + row.Text, style.Hex("#39C5CF")
	case agentcli.LogKindThinking:
		return "💭 " + row.Text, style.Hex("#A371F7")
	case agentcli.LogKindFallback:
		return "↺ " + row.Text, style.Hex("#E3B341")
	case agentcli.LogKindError:
		return "✗ " + row.Text, style.Hex("#F85149")
	default:
		return row.Text, style.Hex("#E6EDF3")
	}
}

func subscribeAgentRun(s *appState, ctx context.Context, dst *mygoui.Signal[*agentcli.RunState]) {
	if s == nil || s.opts.AgentCLI == nil || dst == nil {
		return
	}
	updates := s.opts.AgentCLI.SubscribeRun(ctx)
	if updates == nil {
		return
	}
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case next, ok := <-updates:
				if !ok {
					return
				}
				state := next
				s.post(func() {
					if ctx.Err() != nil {
						return
					}
					cp := state
					dst.Set(&cp)
				})
			}
		}
	}()
}

func agentRunForAnchor(state *agentcli.RunState, anchor string) bool {
	if state == nil {
		return false
	}
	switch state.Status {
	case "running", "succeeded", "failed", "cancelled":
	default:
		return false
	}
	source := state.Source
	if source == "" {
		source = agentcli.SourceMaintenance
	}
	return source == anchor
}

func renderAnchoredConsole(s *appState, lang domain.Language, run *mygoui.Signal[*agentcli.RunState], anchor string, expanded, diffExpanded *mygoui.Signal[bool]) {
	mygoui.Show(func() bool { return !s.floating() && agentRunForAnchor(run.Get(), anchor) }, func() {
		renderAgentConsole(s, lang, run, expanded, diffExpanded)
	})
}

func renderAgentConsole(s *appState, lang domain.Language, run *mygoui.Signal[*agentcli.RunState], expanded, diffExpanded *mygoui.Signal[bool]) {
	label := func(key string) string { return t(s.tr, lang, "settings.profile."+key) }
	running := func() bool { return run.Get().Status == "running" }
	now := mygoui.NewSignal(time.Now())
	type session struct {
		running bool
		started time.Time
	}
	mygoui.Watch(func() session { return session{running(), run.Get().StartedAt} }, func(current, previous session) {
		if !current.running {
			return
		}
		expanded.Set(true)
		diffExpanded.Set(false)
		now.Set(time.Now())
		ctx, cancel := context.WithCancel(s.ctx)
		mygoui.OnCleanup(cancel)
		go func() {
			ticker := time.NewTicker(time.Second)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case tick := <-ticker.C:
					s.post(func() {
						if ctx.Err() == nil {
							now.Set(tick)
						}
					})
				}
			}
		}()
	})
	elapsed := func() string {
		state := run.Get()
		if state.StartedAt.IsZero() {
			return "00:00"
		}
		if !running() {
			return fmt.Sprintf("%.1fs", max(0, state.FinishedAt.Sub(state.StartedAt).Seconds()))
		}
		seconds := max(0, int(now.Get().Sub(state.StartedAt).Seconds()))
		return fmt.Sprintf("%02d:%02d", seconds/60, seconds%60)
	}
	mono := style.Of(style.Font("Menlo"), style.FontSize(12))
	button := style.Of(style.FontSize(12), style.Padding(4, 9), style.Background(style.Hex("#21262D")), style.BorderColor(style.Hex("#30363D")), style.TextColor(style.Hex("#E6EDF3")))
	mygoui.Column().Style(style.Radius(9), style.BorderWidth(1), style.BorderColor(style.Hex("#30363D")), style.Background(style.Hex("#0D1117")), style.Gap(0)).Children(func() {
		mygoui.Row().Style(style.Padding(8, 12), style.Align(style.Center), style.Gap(8), style.Background(style.Hex("#161B22")), style.Radius(8, 8, 0, 0)).Children(func() {
			mygoui.Text("●").Style(style.FontSize(11), style.Dynamic(func() style.Attr {
				color := "#8B949E"
				switch run.Get().Status {
				case "running":
					color = "#58A6FF"
				case "succeeded":
					color = "#3FB950"
				case "failed":
					color = "#F85149"
				}
				return style.TextColor(style.Hex(color))
			}))
			mygoui.Text(func() string {
				state := run.Get()
				if state.AgentName != "" {
					return state.AgentName
				}
				return agentCLIProviderShortName(state.AgentProvider)
			}).Style(style.FontWeight(style.Semibold), style.FontSize(13), style.TextColor(style.Hex("#E6EDF3")), style.NoShrink(true))
			mygoui.Text(func() string { return run.Get().CommandLine }).Style(mono, style.Grow(1), style.Shrink(1), style.MaxLines(1), style.Ellipsis("…"), style.TextColor(style.Hex("#8B949E")))
			mygoui.Text(elapsed).Style(mono, style.NoShrink(true), style.TextColor(style.Hex("#C9D1D9")))
			copyLabel := t(s.tr, lang, "common.copy")
			mygoui.Button(copyLabel).Label(copyLabel).Style(button).OnClick(func() {
				state := run.Peek()
				lines := state.LogLines
				if len(lines) == 0 {
					for _, row := range consoleRows(state) {
						lines = append(lines, row.Text)
					}
				}
				if len(lines) > 0 {
					s.writeClipboard(strings.Join(lines, "\n"))
					s.toast(label("logsCopied"))
				}
			})
			mygoui.Button(func() string {
				if expanded.Get() {
					return label("hideLogs")
				}
				return label("showLogs")
			}).Style(button).OnClick(func() { expanded.Set(!expanded.Peek()) })
			mygoui.Show(running, func() {
				mygoui.Button(label("stopAgent")).Label(label("stopAgent")).Style(button, style.TextColor(style.Hex("#FF7B72")), style.Background(style.Hex("#361E24")), style.BorderColor(style.Hex("#663137"))).OnClick(func() {
					if s.opts.AgentCLI != nil {
						s.opts.AgentCLI.CancelRun()
					}
				})
			})
		})
		mygoui.Show(expanded, func() {
			mygoui.ScrollView().Style(style.Height(220), style.Width(style.Fill)).Children(func() {
				mygoui.Column().Style(style.Padding(10, 12), style.Gap(3), style.Width(style.Fill)).Children(func() {
					mygoui.For(func() []consoleRow { return consoleRows(run.Get()) }, func(row consoleRow) consoleRow { return row }, func(row consoleRow) {
						line, color := consoleLine(row)
						mygoui.Text(line).Style(mono, style.TextColor(color), style.Width(style.Fill))
					})
					mygoui.Show(running, func() { mygoui.Text(label("consoleRunning")).Style(mono, style.TextColor(style.Hex("#8B949E"))) })
					tail := mygoui.Box().Style(style.Height(1))
					mygoui.Watch(run.Get, func(current, previous *agentcli.RunState) {
						tail.ScrollIntoView(mygoui.ScrollIntoViewOptions{Animation: &mygoui.Animation{Duration: 100 * time.Millisecond}})
					})
				})
			})
		})
	})
	mygoui.Show(func() bool { return !running() }, func() {
		mygoui.DynamicOn(run.Get, func(state *agentcli.RunState) { renderConsoleResult(s, lang, state, diffExpanded) })
	})
}

func renderConsoleResult(s *appState, lang domain.Language, state *agentcli.RunState, diffExpanded *mygoui.Signal[bool]) {
	record := state.Record()
	badge := t(s.tr, lang, "settings.profile.doneFailed")
	tone := toneWarning
	switch state.Status {
	case "succeeded":
		outcome, _ := maintenanceOutcome(s, lang, record)
		badge = t(s.tr, lang, "settings.profile.doneSummary", outcome)
		tone = toneSuccess
	case "cancelled":
		badge = t(s.tr, lang, "settings.profile.doneCancelled")
		tone = toneNeutral
	}
	mygoui.Row().Style(style.Align(style.Center), style.Wrap(true), style.Gap(6)).Children(func() {
		statusBadge(badge, tone)
		if state.FallbackNote != "" {
			statusBadge(state.FallbackNote, toneInfo)
		}
		if usage := record.Usage; usage != nil {
			statusBadge(t(s.tr, lang, "settings.profile.consoleTokens", compactTokens(usage.InputTokens), compactTokens(usage.OutputTokens)), toneNeutral)
		}
		if record.TokensPerSec > 0 {
			statusBadge(fmt.Sprintf("%.1f tok/s", record.TokensPerSec), toneNeutral)
		}
		if price := maintenancePrice(s, lang, record); price != "" {
			statusBadge(price, toneNeutral)
		}
		if len(state.Diffs) > 0 {
			mygoui.Button(func() string {
				if diffExpanded.Get() {
					return t(s.tr, lang, "settings.profile.hideDiff")
				}
				return t(s.tr, lang, "settings.profile.showDiff")
			}).Label(t(s.tr, lang, "settings.profile.showDiff")).OnClick(func() { diffExpanded.Set(!diffExpanded.Peek()) })
		}
		if state.Status == "succeeded" && (state.Source == "" || state.Source == agentcli.SourceMaintenance) {
			mygoui.Button(t(s.tr, lang, "scenes.rules.viewRules")).
				Label(t(s.tr, lang, "scenes.rules.viewRules")).
				OnClick(func() { s.page.Set(PageScenes) })
		}
	})
	if len(state.ChangedFiles) > 0 {
		mygoui.Text(t(s.tr, lang, "settings.profile.changedFiles", strings.Join(state.ChangedFiles, ", "))).Style(mutedTextStyle)
	}
	mygoui.Show(diffExpanded, func() { renderFileDiffs(s, lang, state.Diffs) })
}

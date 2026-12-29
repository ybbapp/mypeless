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
	"github.com/ybbapp/mypeless/internal/pricing"
)

func usd(value float64) string {
	if value > 0 && value < 0.000001 {
		return "<$0.000001"
	}
	if value > 0 && value < 0.0001 {
		return fmt.Sprintf("$%.6f", value)
	}
	return fmt.Sprintf("$%.4f", value)
}
func compactTokens(value int64) string {
	if value >= 1000000 {
		return fmt.Sprintf("%.1fM", float64(value)/1000000)
	}
	if value >= 1000 {
		return fmt.Sprintf("%.1fk", float64(value)/1000)
	}
	return fmt.Sprint(value)
}
func maintenancePrice(s *appState, lang domain.Language, rec agentcli.MaintenanceRecord) string {
	if rec.Cost == nil {
		return ""
	}
	if rec.Cost.LocalFree {
		return t(s.tr, lang, "settings.profile.localFree")
	}
	if rec.Cost.Partial {
		return "≥" + usd(rec.Cost.TotalUSD)
	}
	return usd(rec.Cost.TotalUSD)
}
func maintenanceCostDetail(s *appState, lang domain.Language, rec agentcli.MaintenanceRecord) string {
	var parts []string
	if rec.TokensPerSec > 0 {
		parts = append(parts, fmt.Sprintf("%.1f tok/s", rec.TokensPerSec))
	}
	if usage := rec.Usage; usage != nil {
		if usage.Model != "" {
			parts = append(parts, t(s.tr, lang, "settings.profile.costModel", usage.Model))
		}
		if rec.Cost != nil && rec.Cost.MatchedModel != "" && !rec.Cost.LocalFree {
			parts = append(parts, t(s.tr, lang, "settings.profile.costMatch", rec.Cost.MatchedModel))
		}
		parts = append(parts, t(s.tr, lang, "settings.profile.tokens", compactTokens(usage.InputTokens), compactTokens(usage.CacheReadTokens), compactTokens(usage.CacheWriteTokens), compactTokens(usage.OutputTokens)))
		if rec.Cost == nil {
			parts = append(parts, t(s.tr, lang, "settings.profile.noPrice"))
		}
	}
	if cost := rec.Cost; cost != nil {
		key := "settings.profile.cost"
		if cost.PriceSource == "cli_reported" {
			key = "settings.profile.cliCost"
		}
		parts = append(parts, t(s.tr, lang, key, maintenancePrice(s, lang, rec)))
		if cost.CacheSavingsUSD > 0 {
			parts = append(parts, t(s.tr, lang, "settings.profile.cacheSavings", usd(cost.CacheSavingsUSD)))
		}
	}
	return strings.Join(parts, " · ")
}

func renderPricingSource(s *appState, lang domain.Language) {
	ctx, cancel := context.WithCancel(s.ctx)
	mygoui.OnCleanup(cancel)
	source := mygoui.NewSignal(s.settingsDraft.Peek().AgentCLI.PricingSourceURL)
	message := mygoui.NewSignal("")
	var revision int
	watchChange(source.Get, func(value string) {
		revision++
		message.Set("")
		s.settingsDraft.Update(func(settings domain.Settings) domain.Settings {
			settings.AgentCLI.PricingSourceURL = strings.TrimSpace(value)
			return settings
		})
		s.settingsDirty.Set(true)
	})
	load := func(force bool) {
		if s.opts.AgentCLI == nil {
			return
		}
		revision++
		request := revision
		url := strings.TrimSpace(source.Peek())
		fetch := s.opts.AgentCLI.PricingStatus
		if force {
			fetch = s.opts.AgentCLI.RefreshPricing
		}
		s.runAsync(func() {
			status, err := fetch(ctx, url)
			s.post(func() {
				if ctx.Err() != nil || request != revision {
					return
				}
				if err != nil {
					message.Set(t(s.tr, lang, "settings.agentCli.priceError"))
					return
				}
				message.Set(t(s.tr, lang, "settings.agentCli.priceCount", status.ModelCount))
			})
		})
	}
	mygoui.Row().Style(style.Align(style.Center), style.Gap(8), style.Wrap(true)).Children(func() {
		label := t(s.tr, lang, "settings.agentCli.priceSource")
		mygoui.Text(label).Style(smallLabelStyle, style.Width(100))
		mygoui.TextInput(source).Placeholder(pricing.DefaultSourceURL).Label(label).Style(style.Grow(1))
		refresh := t(s.tr, lang, "settings.agentCli.refreshPrice")
		mygoui.Button(refresh).Label(refresh).Disabled(s.opts.AgentCLI == nil).OnClick(func() { message.Set(t(s.tr, lang, "settings.agentCli.statusChecking")); load(true) })
		mygoui.Text(message.Get).Style(mutedTextStyle)
	})
	load(false)
}

func maintenanceWeekdays(s *appState, lang domain.Language) []string {
	return strings.Split(t(s.tr, lang, "settings.profile.weekdays"), "|")
}

func formatNextScheduleText(s *appState, lang domain.Language, cfg domain.ProfileMaintenanceConfig, now time.Time) string {
	next := agentcli.NextRunAt(cfg, now)
	day := maintenanceWeekdays(s, lang)[(int(next.Weekday())+6)%7]
	switch next.Format(time.DateOnly) {
	case now.Format(time.DateOnly):
		day = t(s.tr, lang, "history.today")
	case now.AddDate(0, 0, 1).Format(time.DateOnly):
		day = t(s.tr, lang, "settings.profile.tomorrow")
	}
	return t(s.tr, lang, "settings.profile.next", day, next.Format("15:04"))
}

func renderNextSchedule(s *appState, lang domain.Language) {
	clock := mygoui.NewSignal(s.opts.Now())
	ctx, cancel := context.WithCancel(s.ctx)
	mygoui.OnCleanup(cancel)
	go func() {
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				s.post(func() {
					if ctx.Err() == nil {
						clock.Set(s.opts.Now())
					}
				})
			}
		}
	}()
	reactiveStatusBadge(func() string {
		return formatNextScheduleText(s, lang, s.settingsDraft.Get().ProfileMaintenance, clock.Get())
	}, func() badgeTone { return toneInfo })
}

func renderScheduleControls(s *appState, lang domain.Language, interval *mygoui.Signal[string], options []selectOption) {
	label := func(key string, args ...any) string { return t(s.tr, lang, "settings.profile."+key, args...) }
	cfg := s.settingsDraft.Peek().ProfileMaintenance
	hour, minute := agentcli.ParseScheduleTime(cfg.ScheduleTime)
	clock := mygoui.NewSignal(fmt.Sprintf("%02d:%02d", hour, minute))
	days := maintenanceWeekdays(s, lang)
	weekday := mygoui.NewSignal(days[(max(0, cfg.Weekday)%7+6)%7])
	limits := []int{-1, 1, 3, 5, 10, 20}
	minimum := agentcli.EffectiveMinimum(cfg.MinNewEntries)
	if minimum == 0 {
		minimum = -1
	}
	if !slices.Contains(limits, minimum) {
		limits = append(limits, minimum)
	}
	labels := []string{label("unlimited")}
	for _, count := range limits[1:] {
		labels = append(labels, label("minimum", count))
	}
	threshold := mygoui.NewSignal(labels[slices.Index(limits, minimum)])
	update := func(change func(*domain.ProfileMaintenanceConfig)) {
		s.settingsDraft.Update(func(settings domain.Settings) domain.Settings { change(&settings.ProfileMaintenance); return settings })
		s.settingsDirty.Set(true)
	}
	watchChange(clock.Get, func(value string) {
		update(func(config *domain.ProfileMaintenanceConfig) { config.ScheduleTime = value })
	})
	watchChange(weekday.Get, func(value string) {
		update(func(config *domain.ProfileMaintenanceConfig) { config.Weekday = (slices.Index(days, value) + 1) % 7 })
	})
	watchChange(threshold.Get, func(value string) {
		if index := slices.Index(labels, value); index >= 0 {
			update(func(config *domain.ProfileMaintenanceConfig) { config.MinNewEntries = limits[index] })
		}
	})
	field := func(title string, selection *mygoui.Signal[string], items []string) {
		mygoui.Column().Style(style.Gap(3)).Children(func() {
			mygoui.Text(title).Style(smallLabelStyle)
			mygoui.Select(selection, items).Label(title)
		})
	}
	mygoui.Row().Style(style.Wrap(true), style.Gap(10)).Children(func() {
		field(label("scheduledInterval"), interval, optionLabels(options))
		mygoui.Show(func() bool { return interval.Get() == labelForOption(options, "weekly") }, func() { field(label("weekday"), weekday, days) })
		field(label("time"), clock, maintenanceTimes(clock.Peek()))
		field(label("threshold"), threshold, labels)
	})
}

func maintenanceOutcome(s *appState, lang domain.Language, record agentcli.MaintenanceRecord) (string, badgeTone) {
	base := formatMaintenanceOutcome(s.tr, lang, record.Status, record.RulesChanged, record.WordsChanged)
	switch record.Status {
	case "failed":
		return base, toneDanger
	case "cancelled":
		return base, toneWarning
	case "skipped":
		if record.Summary == "skipped: daily budget reached" {
			return t(s.tr, lang, "usage.reached"), toneWarning
		}
		var count, minimum int
		if _, err := fmt.Sscanf(record.Summary, "skipped: %d/%d new entries", &count, &minimum); err == nil {
			base = t(s.tr, lang, "settings.profile.skippedCount", count, minimum)
		}
		return base, toneNeutral
	}
	var parts []string
	add := func(key string, added, removed int) {
		var delta []string
		if added > 0 {
			delta = append(delta, fmt.Sprintf("+%d", added))
		}
		if removed > 0 {
			delta = append(delta, fmt.Sprintf("-%d", removed))
		}
		if len(delta) > 0 {
			parts = append(parts, t(s.tr, lang, "settings.profile."+key, strings.Join(delta, "/")))
		}
	}
	add("ruleDelta", record.RulesAdded, record.RulesRemoved)
	if record.RulesAdded == 0 && record.RulesRemoved == 0 && record.RulesChanged > 0 {
		parts = append(parts, t(s.tr, lang, "agent.lastChange.rulesUpdated", record.RulesChanged))
	}
	add("wordDelta", record.WordsAdded, record.WordsRemoved)
	if record.WordsAdded == 0 && record.WordsRemoved == 0 && record.WordsChanged > 0 {
		parts = append(parts, t(s.tr, lang, "agent.lastChange.wordsUpdated", record.WordsChanged))
	}
	if len(parts) > 0 {
		return strings.Join(parts, " · "), toneSuccess
	}
	if len(record.Diffs) > 0 {
		return t(s.tr, lang, "settings.profile.fileCount", len(record.Diffs)), toneSuccess
	}
	return base, toneNeutral
}

func maintenanceHasChanges(rec agentcli.MaintenanceRecord) bool {
	return rec.RulesAdded > 0 || rec.RulesRemoved > 0 ||
		rec.WordsAdded > 0 || rec.WordsRemoved > 0 ||
		rec.RulesChanged > 0 || rec.WordsChanged > 0 ||
		len(rec.Diffs) > 0 || len(rec.ChangedFiles) > 0
}

func maintenanceRowStatus(s *appState, lang domain.Language, rec agentcli.MaintenanceRecord) (statusLabel string, statusTone badgeTone, detail string) {
	switch rec.Status {
	case "failed":
		return t(s.tr, lang, "agent.lastChange.failed"), toneDanger, ""
	case "cancelled":
		return t(s.tr, lang, "agent.lastChange.cancelled"), toneWarning, ""
	case "skipped":
		outcome, tone := maintenanceOutcome(s, lang, rec)
		return outcome, tone, ""
	default:
		if maintenanceHasChanges(rec) {
			outcome, _ := maintenanceOutcome(s, lang, rec)
			return t(s.tr, lang, "agent.lastChange.changed"), toneSuccess, outcome
		}
		return t(s.tr, lang, "agent.lastChange.unchanged"), toneNeutral, ""
	}
}

func formatLastChangeSummary(s *appState, lang domain.Language, rec agentcli.MaintenanceRecord) string {
	if !maintenanceHasChanges(rec) {
		return t(s.tr, lang, "agent.lastChange.noChangesDetail")
	}
	var wordParts []string
	if rec.WordsAdded > 0 {
		wordParts = append(wordParts, t(s.tr, lang, "agent.lastChange.wordsAdded", rec.WordsAdded))
	}
	if rec.WordsRemoved > 0 {
		wordParts = append(wordParts, t(s.tr, lang, "agent.lastChange.wordsRemoved", rec.WordsRemoved))
	}
	if len(wordParts) == 0 && rec.WordsChanged > 0 {
		wordParts = append(wordParts, t(s.tr, lang, "agent.lastChange.wordsUpdated", rec.WordsChanged))
	}
	var parts []string
	if len(wordParts) > 0 {
		sep := ", "
		if lang == domain.LanguageChinese {
			sep = "、"
		}
		parts = append(parts, strings.Join(wordParts, sep))
	}
	ruleCount := rec.RulesAdded + rec.RulesRemoved
	if ruleCount == 0 {
		ruleCount = rec.RulesChanged
	}
	if ruleCount > 0 {
		parts = append(parts, t(s.tr, lang, "agent.lastChange.rulesUpdated", ruleCount))
	}
	if len(parts) > 0 {
		sep := ", "
		if lang == domain.LanguageChinese {
			sep = "，"
		}
		return strings.Join(parts, sep)
	}
	fileCount := max(len(rec.Diffs), len(rec.ChangedFiles))
	if fileCount > 0 {
		return t(s.tr, lang, "agent.lastChange.filesUpdated", fileCount)
	}
	return t(s.tr, lang, "agent.lastChange.noChangesDetail")
}

func renderFileDiffs(s *appState, lang domain.Language, files []agentcli.FileDiff) {
	for _, file := range files {
		mygoui.Column().Style(subtleCardStyle, style.Gap(2)).Children(func() {
			header := file.Path
			if file.Status == "added" || file.Status == "deleted" {
				header += " · " + t(s.tr, lang, "settings.profile."+file.Status)
			}
			mygoui.Text(fmt.Sprintf("%s · +%d / -%d", header, file.Added, file.Removed)).Style(smallLabelStyle)
			for _, line := range file.Lines {
				tone := toneNeutral
				switch {
				case strings.HasPrefix(line, "+ "):
					tone = toneSuccess
				case strings.HasPrefix(line, "- "):
					tone = toneDanger
				case line == "... (truncated)":
					line = t(s.tr, lang, "settings.profile.truncated")
				}
				fg, bg := toneColors(mygoui.Current().Theme().Dark, tone)
				mygoui.Text(line).Style(style.Width(style.Fill), style.FontSize(12), style.TextColor(fg), style.Background(bg), style.Padding(2, 5))
			}
		})
	}
}

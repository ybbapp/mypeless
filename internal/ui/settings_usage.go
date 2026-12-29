package ui

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/egoist/mygo/style"
	mygoui "github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
)

type usageLabel func(string, ...any) string

func usagePrice(state *appState, lang domain.Language, cost float64, local, unknown bool) string {
	if local {
		return t(state.tr, lang, "usage.local")
	}
	if unknown && cost > 0 {
		return "≥" + usd(cost)
	}
	if unknown && cost == 0 {
		return t(state.tr, lang, "usage.unknown")
	}
	return usd(cost)
}

func usageTotal(label usageLabel, data *domain.UsageSummary) string {
	if data.UnpricedCalls > 0 && data.MonthCostUSD == 0 {
		return label("unknown")
	}
	price := fmt.Sprintf("$%.2f", data.MonthCostUSD)
	if data.MonthCostUSD > 0 && data.MonthCostUSD < 0.01 {
		price = usd(data.MonthCostUSD)
	}
	if data.UnpricedCalls > 0 {
		return "≥" + price
	}
	return price
}

func renderUsageCard(state *appState, lang domain.Language) {
	label := func(key string, args ...any) string { return t(state.tr, lang, "usage."+key, args...) }
	ctx, cancel := context.WithCancel(state.ctx)
	mygoui.OnCleanup(cancel)
	summary := mygoui.NewSignal((*domain.UsageSummary)(nil))
	failed := mygoui.NewSignal(false)
	collapsed := mygoui.NewSignal(state.historyQuery.Peek() != "")
	watchChange(state.historyQuery.Get, func(query string) { collapsed.Set(query != "") })
	revision := 0
	load := func() {
		revision++
		request := revision
		now := state.opts.Now()
		state.runAsync(func() {
			result, err := state.opts.UsageSummary(ctx, now, 20)
			state.post(func() {
				if ctx.Err() != nil || revision != request {
					return
				}
				failed.Set(err != nil)
				if err == nil {
					summary.Set(&result)
				}
			})
		})
	}
	mygoui.Column().Style(cardStyle, style.Gap(12)).Children(func() {
		mygoui.Row().Style(style.Align(style.Center), style.Gap(10)).Children(func() {
			mygoui.Text(label("title")).Style(sectionTitleStyle, style.Grow(1))
			mygoui.Show(collapsed, func() {
				mygoui.Text(func() string {
					data := summary.Get()
					if data == nil {
						return ""
					}
					text := label("summary", usageTotal(label, data), compactTokens(data.TotalTokens))
					if data.AvgTokensPerSec > 0 {
						text += fmt.Sprintf(" · %.1f tok/s", data.AvgTokensPerSec)
					}
					return text
				}).Style(mutedTextStyle)
				mygoui.Button(label("expand")).OnClick(func() { collapsed.Set(false) })
			}, func() {
				mygoui.Button(label("refresh")).Label(label("refresh")).OnClick(load)
				mygoui.Button(label("collapse")).OnClick(func() { collapsed.Set(true) })
			})
		})
		mygoui.Show(failed, func() { statusBadge(label("failed"), toneWarning) })
		mygoui.Show(func() bool { return !collapsed.Get() }, func() {
			renderUsageBody(state, lang, label, summary)
		})
	})
	watchChange(func() uint64 { return state.snap.Get().LibraryRevision }, func(uint64) { load() })
	load()
}

func renderUsageBody(state *appState, lang domain.Language, label usageLabel, summary *mygoui.Signal[*domain.UsageSummary]) {
	expanded := mygoui.NewSignal(false)
	mygoui.DynamicOn(summary.Get, func(data *domain.UsageSummary) {
		if data == nil {
			return
		}
		renderUsageHero(label, data)
		if data.TotalCalls30d == 0 {
			return
		}
		renderUsageChart(label, data)
		renderUsageMetrics(state, lang, label, data)
	})
	renderUsageBudgetStatus(state, label, summary)
	mygoui.Show(func() bool { return summary.Get() != nil && len(summary.Get().Recent) > 0 }, func() {
		mygoui.Row().Children(func() {
			mygoui.Button("").Label(label("recent")).OnClick(func() { expanded.Set(!expanded.Peek()) }).Children(func() {
				mygoui.Text(func() string {
					if expanded.Get() {
						return "▾  " + label("recent")
					}
					return "▸  " + label("recent")
				})
			})
		})
		mygoui.Show(expanded, func() {
			mygoui.DynamicOn(summary.Get, func(data *domain.UsageSummary) {
				for _, event := range data.Recent {
					price := usagePrice(state, lang, event.CostUSD, event.LocalFree, event.Unpriced())
					modelLabel := domain.FormatModelWithProvider(event.Provider, event.Model, "", true)
					if modelLabel == "" {
						modelLabel = event.Model
					}
					mygoui.Column().Style(style.Gap(4), style.Padding(9, 12), style.Radius(8), style.Background(currentTokens().CardSubtleBg)).Children(func() {
						mygoui.Text(fmt.Sprintf("%s   ·   %s   ·   %s", event.CreatedAt.Format("01/02 15:04"), label(string(event.Feature)), modelLabel)).Style(smallLabelStyle)
						tokens := t(state.tr, lang, "settings.profile.tokens", event.InputTokens, event.CacheReadTokens, event.CacheWriteTokens, event.OutputTokens)
						mygoui.Text(fmt.Sprintf("%s · %.1f tok/s · %d ms · %s", tokens, event.TokensPerSec, event.DurationMS, price)).Style(mutedTextStyle)
					})
				}
			})
		})
	})
}

func renderUsageBudgetStatus(state *appState, label usageLabel, summary *mygoui.Signal[*domain.UsageSummary]) {
	mygoui.Row().Style(
		style.Padding(10, 0, 0, 0),
		style.BorderWidth(1, 0, 0, 0),
		style.BorderColor(style.Palette.Border),
		style.Align(style.Center),
		style.Justify(style.SpaceBetween),
		style.Gap(10),
		style.Wrap(true),
	).Children(func() {
		mygoui.Row().Style(style.Align(style.Center), style.Gap(8), style.Wrap(true)).Children(func() {
			mygoui.Text(func() string {
				cfg := state.snap.Get().Settings.CostSafety
				if !cfg.DailyBudgetEnabled {
					return label("budgetOff")
				}
				var today float64
				if data := summary.Get(); data != nil {
					today = data.TodayCloudCostUSD
				}
				return label("budgetProgress", usd(today), fmt.Sprintf("$%.2f", cfg.Budget()))
			}).Style(mutedTextStyle)
			mygoui.Show(func() bool {
				cfg := state.snap.Get().Settings.CostSafety
				data := summary.Get()
				return cfg.DailyBudgetEnabled && data != nil && data.TodayCloudCostUSD >= cfg.Budget()
			}, func() { statusBadge(label("reached"), toneWarning) })
		})
		mygoui.Button(label("budgetLink")).
			Label(label("budgetLink")).
			Style(style.NoShrink(true)).
			OnClick(func() { state.openConfigCenter(0, "budget") })
	})
}

func renderCostBudgetCard(state *appState, lang domain.Language) {
	label := func(key string, args ...any) string { return t(state.tr, lang, "usage."+key, args...) }
	config := state.settingsDraft.Peek().CostSafety
	enabled := mygoui.NewSignal(config.DailyBudgetEnabled)
	amounts := []float64{0.5, 1, 2, 5, 10}
	options := []string{"$0.50", "$1.00", "$2.00", "$5.00", "$10.00"}
	selected := mygoui.NewSignal(fmt.Sprintf("$%.2f", config.Budget()))
	saving := false
	var update func()
	update = func() {
		if saving || state.ctrl == nil {
			return
		}
		next := config
		next.DailyBudgetEnabled = enabled.Peek()
		if index := slices.Index(options, selected.Peek()); index >= 0 && amounts[index] != config.Budget() {
			next.DailyBudgetUSD = amounts[index]
		}
		if next == config {
			return
		}
		saving = true
		state.runAsync(func() {
			updated := state.ctrl.Snapshot().Settings
			updated.CostSafety = next
			err := state.ctrl.UpdateSettings(state.ctx, updated)
			state.post(func() {
				saving = false
				if err != nil {
					enabled.Set(config.DailyBudgetEnabled)
					selected.Set(fmt.Sprintf("$%.2f", config.Budget()))
					state.toastError(state.saveFailedMessage(err))
					return
				}
				config = next
				state.settingsDraft.Update(func(settings domain.Settings) domain.Settings {
					settings.CostSafety = next
					return settings
				})
				update()
			})
		})
	}
	watchChange(enabled.Get, func(bool) { update() })
	watchChange(selected.Get, func(string) { update() })

	soundCard(state, "budget").Children(func() {
		mygoui.Row().Style(style.Align(style.Center), style.Justify(style.SpaceBetween), style.Gap(12), style.Wrap(true)).Children(func() {
			mygoui.Switch(enabled, label("budget")).Label(label("budget"))
			mygoui.Select(selected, options).Label(label("amount")).Style(style.Width(110))
		})
		mygoui.Text(label("guard")).Style(mutedTextStyle, style.Width(style.Fill))
	})
}

func renderUsageHero(label usageLabel, data *domain.UsageSummary) {
	palette := currentTokens()
	mygoui.Column().Style(style.Padding(14, 16), style.Background(palette.CardSubtleBg), style.BorderWidth(1), style.BorderColor(palette.Border), style.Radius(12), style.Gap(6)).Children(func() {
		if data.TotalCalls30d == 0 {
			mygoui.Text(label("empty")).Style(mutedTextStyle)
			return
		}
		mygoui.Row().Style(style.Align(style.Center), style.Gap(10), style.Wrap(true)).Children(func() {
			mygoui.Text(label("estimate", usageTotal(label, data))).Style(style.FontSize(19), style.FontWeight(style.Semibold))
			if data.MonthCostUSD == 0 && data.LocalCalls == data.TotalCalls30d {
				statusBadge(label("local"), toneSuccess)
			}
		})
		volume := label("volume", compactTokens(data.TotalTokens), data.TotalCalls30d)
		if data.CacheHitRatio > 0 {
			volume += " · " + label("hitRate", fmt.Sprintf("%.0f%%", 100*data.CacheHitRatio))
		}
		mygoui.Text(volume).Style(style.FontSize(12))
		if data.AvgTokensPerSec <= 0 {
			return
		}
		mygoui.Row().Style(style.Align(style.Center), style.Gap(10), style.Wrap(true)).Children(func() {
			speed := label("performance", fmt.Sprintf("%.1f", data.AvgTokensPerSec))
			if data.AvgTTFTMS > 0 {
				speed += " · " + label("firstToken", data.AvgTTFTMS)
			}
			mygoui.Text(speed).Style(mutedTextStyle)
			if data.AvgTokensPerSec >= 40 {
				statusBadge(label("fast"), toneSuccess)
			} else if data.AvgTokensPerSec >= 20 {
				statusBadge(label("smooth"), toneInfo)
			}
		})
	})
}

func usageParts(total, local, cached int64) [3]int64 {
	return [3]int64{local, cached, max(0, total-local-cached)}
}

func renderUsageChart(label usageLabel, data *domain.UsageSummary) {
	palette := currentTokens()
	colors := []style.Color{palette.Success, palette.Info, palette.Warning}
	names := []string{label("local"), label("cached"), label("paid")}
	parts := usageParts(data.TotalTokens, data.LocalFreeTokens, data.CloudCacheTokens)
	legend := func(percent bool) {
		for index, name := range names {
			if percent {
				name = fmt.Sprintf("%s %.0f%%", name, 100*float64(parts[index])/float64(max(1, data.TotalTokens)))
			}
			mygoui.Row().Style(style.Gap(5), style.Align(style.Center)).Children(func() {
				mygoui.Box().Style(style.Width(7), style.Height(7), style.Radius(4), style.Background(colors[index]))
				mygoui.Text(name).Style(mutedTextStyle)
			})
		}
	}
	mygoui.Row().Style(style.Gap(12), style.Align(style.Center), style.Wrap(true)).Children(func() {
		mygoui.Text(label("trend")).Style(smallLabelStyle, style.Grow(1))
		legend(false)
		statusBadge(label("active", data.ActiveDays7d), toneInfo)
	})
	var peak int64
	for _, day := range data.Daily {
		peak = max(peak, day.TotalTokens)
	}
	mygoui.Row().Style(style.Gap(6)).Children(func() {
		for index, day := range data.Daily {
			mygoui.Column().Style(style.Width(0), style.Grow(1), style.Align(style.Center), style.Gap(4)).Children(func() {
				mygoui.Column().Style(style.Height(94), style.Align(style.Center), style.Justify(style.End), style.Gap(4)).Children(func() {
					if day.Calls == 0 {
						mygoui.Box().Style(style.Width(34), style.Height(3), style.Radius(2), style.Background(palette.Border))
						return
					}
					mygoui.Text(compactTokens(day.TotalTokens)).Style(style.FontSize(11), style.FontWeight(style.Medium))
					height := max(8, 72*float32(day.TotalTokens)/float32(max(peak, 1)))
					mygoui.Column().Style(style.Width(34), style.Height(height), style.Radius(5), style.Overflow(style.Clip), style.Background(palette.Border)).Children(func() {
						segments := usageParts(day.TotalTokens, day.LocalFreeTokens, day.CloudCacheTokens)
						for part := 2; part >= 0; part-- {
							if segments[part] > 0 {
								mygoui.Box().Style(style.Height(0), style.Grow(float32(segments[part])), style.Background(colors[part]))
							}
						}
					})
				})
				date, _ := time.Parse(time.DateOnly, day.Date)
				if index == 6 {
					mygoui.Text(label("today")).Style(style.FontSize(11), style.FontWeight(style.Semibold), style.TextColor(palette.Accent))
				} else {
					mygoui.Text(date.Format("1/2")).Style(mutedTextStyle)
				}
			})
		}
	})
	mygoui.Column().Style(style.Gap(7)).Children(func() {
		mygoui.Row().Style(style.Height(10), style.Radius(5), style.Overflow(style.Clip), style.Background(palette.Border)).Children(func() {
			for index, count := range parts {
				if count > 0 {
					mygoui.Box().Style(style.Width(0), style.Height(10), style.Grow(float32(count)), style.Background(colors[index]))
				}
			}
		})
		mygoui.Row().Style(style.Align(style.Center), style.Gap(14), style.Wrap(true)).Children(func() { mygoui.Text(label("mix")).Style(smallLabelStyle, style.Grow(1)); legend(true) })
	})
}

func renderUsageMetrics(state *appState, lang domain.Language, label usageLabel, data *domain.UsageSummary) {
	mygoui.Row().Style(style.Gap(8), style.Wrap(true)).Children(func() {
		metric := func(key, value, detail string) {
			mygoui.Column().Style(style.Padding(10, 12), style.Grow(1), style.Gap(4), style.Radius(9), style.Background(currentTokens().CardSubtleBg)).Children(func() {
				mygoui.Text(label(key)).Style(mutedTextStyle)
				mygoui.Text(value).Style(style.FontSize(15), style.FontWeight(style.Semibold))
				mygoui.Text(detail).Style(mutedTextStyle)
			})
		}
		var weekTokens int64
		for _, day := range data.Daily {
			weekTokens += day.TotalTokens
		}
		metric("todayCost", usd(data.TodayCostUSD), label("todayTokens", compactTokens(data.TodayTokens)))
		metric("week", usd(data.WeekCostUSD), compactTokens(weekTokens)+" tok")
		metric("month", usd(data.MonthCostUSD), compactTokens(data.TotalTokens)+" tok")
		metric("rate", fmt.Sprintf("%.1f tok/s", data.AvgTokensPerSec), label("duration", data.AvgDurationMS))
	})
	if data.UnpricedCalls > 0 {
		mygoui.Text(label("unpriced", data.UnpricedCalls)).Style(mutedTextStyle, style.TextColor(currentTokens().Warning))
	}
	mygoui.Column().Style(style.Gap(7)).Children(func() {
		for _, feature := range data.ByFeature {
			if feature.Calls == 0 {
				continue
			}
			mygoui.Row().Style(style.Align(style.Center), style.Gap(12), style.Wrap(true)).Children(func() {
				mygoui.Text(label(string(feature.Feature))).Style(smallLabelStyle, style.Grow(1))
				mygoui.Text(label("calls", feature.Calls)).Style(mutedTextStyle, style.Width(76))
				mygoui.Text(compactTokens(feature.InputTokens+feature.OutputTokens)+" tok").Style(mutedTextStyle, style.Width(86))
				mygoui.Text(fmt.Sprintf("%.1f tok/s", feature.AvgTokensPerSec)).Style(mutedTextStyle, style.Width(86))
				mygoui.Text(usagePrice(state, lang, feature.CostUSD, feature.LocalFree, feature.Unpriced)).Style(smallLabelStyle, style.Width(86))
			})
		}
	})
}

package ui

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/style"
	mygoui "github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
)

type historyFilterKind string

const (
	historyFilterAll          historyFilterKind = "all"
	historyFilterAudio        historyFilterKind = "audio"
	historyFilterPolishFailed historyFilterKind = "polish_failed"
	historyFilterTranslated   historyFilterKind = "translated"
)

func historyMatchesFilter(e domain.HistoryEntry, kind historyFilterKind, appFilter, allAppsLabel string) bool {
	if appFilter != "" && appFilter != allAppsLabel {
		if strings.TrimSpace(e.AppName) != appFilter {
			return false
		}
	}
	switch kind {
	case historyFilterAudio:
		return strings.TrimSpace(e.AudioPath) != ""
	case historyFilterPolishFailed:
		return e.EffectivePolishStatus() == domain.PolishFailed
	case historyFilterTranslated:
		return e.Mode == domain.HotkeyTranslate || e.SceneID == string(domain.SceneTranslation)
	default:
		return true
	}
}

func historyAppOptions(entries []domain.HistoryEntry, allAppsLabel string) []string {
	seen := make(map[string]bool)
	var apps []string
	for _, e := range entries {
		name := strings.TrimSpace(e.AppName)
		if name != "" && !seen[name] {
			seen[name] = true
			apps = append(apps, name)
		}
	}
	slices.Sort(apps)
	return append([]string{allAppsLabel}, apps...)
}

type historyDateGroup struct {
	key     string
	label   string
	entries []domain.HistoryEntry
}

func groupHistoryByDate(tr *i18n.Translator, lang domain.Language, entries []domain.HistoryEntry, now time.Time) []historyDateGroup {
	var groups []historyDateGroup
	for _, entry := range entries {
		key := historyDateGroupKey(entry.CreatedAt, now)
		if n := len(groups); n > 0 && groups[n-1].key == key {
			groups[n-1].entries = append(groups[n-1].entries, entry)
			continue
		}
		groups = append(groups, historyDateGroup{
			key:     key,
			label:   historyDateGroupLabel(tr, lang, entry.CreatedAt, now),
			entries: []domain.HistoryEntry{entry},
		})
	}
	return groups
}

func localizedSceneName(tr *i18n.Translator, lang domain.Language, sceneID, sceneName string) string {
	if lang == domain.LanguageChinese {
		for _, kind := range []domain.SceneKind{domain.ScenePolish, domain.SceneSocialReply, domain.SceneCodeComment, domain.SceneEmail, domain.SceneMeetingNotes, domain.SceneTranslation} {
			key := "scenes.builtin." + string(kind)
			if sceneID == string(kind) || (sceneID == "" && sceneName == t(tr, domain.LanguageEnglish, key)) {
				return t(tr, lang, key)
			}
		}
	}
	return strings.TrimSpace(sceneName)
}

func isDefaultPolishScene(tr *i18n.Translator, sceneID, sceneName string) bool {
	if sceneID == string(domain.ScenePolish) || sceneID == "cleanDictation" {
		return true
	}
	if sceneID != "" {
		return false
	}
	name := strings.TrimSpace(sceneName)
	return name == "" ||
		strings.EqualFold(name, t(tr, domain.LanguageEnglish, "scenes.builtin.polish")) ||
		name == t(tr, domain.LanguageChinese, "scenes.builtin.polish") ||
		strings.EqualFold(name, t(tr, domain.LanguageEnglish, "scenes.builtin.cleanDictation.name")) ||
		name == t(tr, domain.LanguageChinese, "scenes.builtin.cleanDictation.name")
}

func historyDisplayText(entry domain.HistoryEntry, status domain.PolishStatus) string {
	if status == domain.PolishFailed || status == domain.PolishSkipped {
		if entry.RawText != "" {
			return entry.RawText
		}
		return entry.ProcessedText
	}
	if entry.ProcessedText != "" {
		return entry.ProcessedText
	}
	return entry.RawText
}

func isLongHistoryText(text string) bool {
	return strings.Count(text, "\n") >= 8 || utf8.RuneCountInString(text) > 360
}

func isActionablePolishReason(key string) bool {
	switch key {
	case "history.polishReason.timeout",
		"history.polishReason.connection",
		"history.polishReason.unauthorized",
		"history.polishReason.quota",
		"history.polishReason.noModel",
		"history.polishReason.endpointUnapproved":
		return true
	default:
		return false
	}
}

type historyCardPill struct {
	label    string
	tone     badgeTone
	dot      bool
	bordered bool
}

func historyCardPills(tr *i18n.Translator, lang domain.Language, entry domain.HistoryEntry, status domain.PolishStatus) []historyCardPill {
	pills := make([]historyCardPill, 0, 2)

	// Priority 1: abnormal polish state.
	switch status {
	case domain.PolishFailed:
		pills = append(pills, historyCardPill{
			label:    t(tr, lang, "history.polishStatus.failed"),
			tone:     toneWarning,
			dot:      true,
			bordered: true,
		})
	case domain.PolishSkipped:
		pills = append(pills, historyCardPill{
			label: t(tr, lang, "history.polishStatus.skipped"),
			tone:  toneNeutral,
		})
	}

	// Priority 2: non-default output status (OutputInserted is silent).
	switch entry.OutputStatus {
	case domain.OutputCopied:
		if entry.OutputMessage.Key == "history.outputStatus.clipboardFallback" {
			pills = append(pills, historyCardPill{
				label:    t(tr, lang, "history.outputStatus.copiedFallback"),
				tone:     toneWarning,
				bordered: true,
			})
		} else {
			pills = append(pills, historyCardPill{
				label: t(tr, lang, "history.outputStatus.copied"),
				tone:  toneNeutral,
			})
		}
	case domain.OutputPartial:
		pills = append(pills, historyCardPill{
			label:    t(tr, lang, "history.outputStatus.partialInsert"),
			tone:     toneWarning,
			bordered: true,
		})
	case domain.OutputFailed:
		pills = append(pills, historyCardPill{
			label: t(tr, lang, "history.outputStatus.insertFailed"),
			tone:  toneDanger,
		})
	case domain.OutputSkipped:
		pills = append(pills, historyCardPill{
			label: t(tr, lang, "history.outputStatus.notInserted"),
			tone:  toneNeutral,
		})
	}

	// Priority 3: non-default scene pill (only when polish/translation succeeded).
	if len(pills) < 2 && status == domain.PolishDone {
		if entry.Mode == domain.HotkeyTranslate || entry.SceneID == string(domain.SceneTranslation) {
			pills = append(pills, historyCardPill{
				label: t(tr, lang, "scenes.builtin.translation"),
				tone:  toneAccent,
			})
		} else if !isDefaultPolishScene(tr, entry.SceneID, entry.SceneName) {
			if name := localizedSceneName(tr, lang, entry.SceneID, entry.SceneName); name != "" {
				pills = append(pills, historyCardPill{
					label: name,
					tone:  toneAccent,
				})
			}
		}
	}

	if len(pills) > 2 {
		return pills[:2]
	}
	return pills
}

func renderHistoryPill(p historyCardPill) {
	label := strings.TrimSpace(p.label)
	if label == "" {
		return
	}
	attrs := []style.Attr{
		style.Direction(style.Horizontal),
		style.Align(style.Center),
		style.Gap(5),
		style.Padding(2.5, 8),
		style.Radius(6),
		style.NoShrink(true),
		style.Dynamic(func() style.Attr {
			dark := mygoui.Current().Theme().Dark
			tk := TokensFor(dark)
			fg, bg := toneColors(dark, p.tone)
			if p.bordered {
				border := fg.Alpha(0.24)
				if p.tone == toneWarning {
					border = tk.WarningBorder
				}
				return style.Of(
					style.Background(bg),
					style.TextColor(fg),
					style.BorderWidth(1),
					style.BorderColor(border),
				)
			}
			return style.Of(style.Background(bg), style.TextColor(fg))
		}),
	}
	mygoui.Row().Style(attrs...).Children(func() {
		if p.dot {
			mygoui.Box().Style(
				style.Width(6),
				style.Height(6),
				style.Radius(3),
				style.NoShrink(true),
				style.Dynamic(func() style.Attr {
					fg, _ := toneColors(mygoui.Current().Theme().Dark, p.tone)
					return style.Background(fg)
				}),
			)
		}
		mygoui.Text(label).Style(
			style.FontSize(11),
			style.FontWeight(style.Medium),
			style.LineHeight(1.2),
			style.NoWrap(true),
			style.MaxLines(1),
		)
	})
}

func renderHistoryPage(s *appState, lang domain.Language) {
	confirmClearOpen := mygoui.NewSignal(false)
	deletingID := mygoui.NewSignal(int64(0))
	allAppsLabel := t(s.tr, lang, "history.filter.allApps")
	filterKind := mygoui.NewSignal(historyFilterAll)
	selectedApp := mygoui.NewSignal(allAppsLabel)
	icons := getIcons()

	mygoui.OnCleanup(func() {
		s.stopHistoryAudio()
	})

	mygoui.Watch(s.historyQuery.Get, func(q, prev string) {
		if q != prev {
			s.refreshHistorySearch(q)
		}
	})

	// Clear All confirmation dialog
	mygoui.AlertDialog(
		confirmClearOpen,
		t(s.tr, lang, "history.clearAll"),
		func() string {
			if status := s.snap.Get().Sync; status.Enabled && status.Joined {
				return t(s.tr, lang, "history.clearConfirmSynced")
			}
			return t(s.tr, lang, "history.clearConfirm")
		},
		mygoui.AlertButton{Label: t(s.tr, lang, "common.cancel")},
		mygoui.AlertButton{
			Label:       t(s.tr, lang, "history.confirmClear"),
			Destructive: true,
			OnClick: func() {
				s.stopHistoryAudio()
				if s.ctrl == nil {
					return
				}
				s.runAsync(func() {
					if err := s.ctrl.ClearHistory(s.ctx); err != nil {
						s.post(func() { s.toastError(t(s.tr, lang, "history.failedToClear")) })
					}
				})
			},
		},
	)

	// Single entry delete confirmation dialog
	deleteOpen := mygoui.NewSignal(false)
	mygoui.Watch(deletingID.Get, func(id, _ int64) {
		deleteOpen.Set(id > 0)
	})
	mygoui.AlertDialog(
		deleteOpen,
		t(s.tr, lang, "history.delete"),
		t(s.tr, lang, "history.deleteConfirm"),
		mygoui.AlertButton{Label: t(s.tr, lang, "common.cancel"), OnClick: func() { deletingID.Set(0) }},
		mygoui.AlertButton{
			Label:       t(s.tr, lang, "common.delete"),
			Destructive: true,
			OnClick: func() {
				id := deletingID.Peek()
				deletingID.Set(0)
				if id <= 0 || s.ctrl == nil {
					return
				}
				if s.playingAudioID.Peek() == id {
					s.stopHistoryAudio()
				}
				s.runAsync(func() {
					if err := s.ctrl.DeleteHistory(s.ctx, id); err != nil {
						s.post(func() { s.toastError(err.Error()) })
					}
				})
			},
		},
	)

	hasActiveFilter := func() bool {
		return strings.TrimSpace(s.historyQuery.Get()) != "" ||
			filterKind.Get() != historyFilterAll ||
			selectedApp.Get() != allAppsLabel
	}

	clearAllFilters := func() {
		s.historyQuery.Set("")
		filterKind.Set(historyFilterAll)
		selectedApp.Set(allAppsLabel)
	}

	filterEntries := func(all []domain.HistoryEntry, kind historyFilterKind, app string) []domain.HistoryEntry {
		if kind == historyFilterAll && (app == "" || app == allAppsLabel) {
			return all
		}
		out := make([]domain.HistoryEntry, 0, len(all))
		for _, e := range all {
			if historyMatchesFilter(e, kind, app, allAppsLabel) {
				out = append(out, e)
			}
		}
		return out
	}

	filteredList := func() []domain.HistoryEntry {
		return filterEntries(s.historyList.Get(), filterKind.Get(), selectedApp.Get())
	}

	filteredListPeek := func() []domain.HistoryEntry {
		return filterEntries(s.historyList.Peek(), filterKind.Peek(), selectedApp.Peek())
	}

	mygoui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
		// Lightweight single-row search + filter pills + app dropdown toolbar
		mygoui.Column().Style(
			style.Padding(10, 24),
			style.Gap(6),
			style.BorderWidth(0, 0, 1, 0),
			style.BorderColor(style.Palette.Border),
			style.Background(style.Palette.Surface),
			style.NoShrink(true),
		).Children(func() {
			mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(8), style.Wrap(true)).Children(func() {
				mygoui.SearchField(s.historyQuery).
					Placeholder(t(s.tr, lang, "history.searchPlaceholder")).
					Label(t(s.tr, lang, "history.searchPlaceholder")).
					Style(style.Grow(1), style.MinWidth(180))

				mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(4), style.NoShrink(true)).Children(func() {
					renderFilterPill := func(kind historyFilterKind, labelKey string) {
						lbl := t(s.tr, lang, labelKey)
						active := func() bool { return filterKind.Get() == kind }
						mygoui.ButtonBase().
							Label(lbl).
							Checked(active).
							OnClick(func() { filterKind.Set(kind) }).
							Style(
								style.Padding(4, 9),
								style.Radius(999),
								style.BorderWidth(1),
								style.Cursor(style.CursorPointer),
								style.Dynamic(func() style.Attr {
									tk := currentTokens()
									if active() {
										return style.Of(
											style.Background(tk.AccentSoft),
											style.BorderColor(tk.Accent.Alpha(0.32)),
											style.TextColor(tk.Accent),
										)
									}
									return style.Of(
										style.Background(style.Transparent),
										style.BorderColor(tk.BorderSubtle),
										style.TextColor(tk.TextMuted),
									)
								}),
								style.Hover(style.Background(style.Palette.SurfaceHover)),
							).
							Children(func() {
								mygoui.Text(lbl).Style(style.FontSize(12), style.FontWeight(style.Medium), style.NoWrap(true))
							})
					}
					renderFilterPill(historyFilterAll, "history.filter.all")
					renderFilterPill(historyFilterAudio, "history.filter.audio")
					renderFilterPill(historyFilterPolishFailed, "history.filter.polishFailed")
					renderFilterPill(historyFilterTranslated, "history.filter.translated")
				})

				mygoui.DynamicOn(func() string {
					return strings.Join(historyAppOptions(s.historyList.Get(), allAppsLabel), "\x00")
				}, func(_ string) {
					appOpts := historyAppOptions(s.historyList.Peek(), allAppsLabel)
					if !slices.Contains(appOpts, selectedApp.Peek()) {
						selectedApp.Set(allAppsLabel)
					}
					mygoui.Select(selectedApp, appOpts).
						Label(t(s.tr, lang, "history.filter.appLabel")).
						Style(style.MinWidth(116))
				})
			})

			mygoui.Row().Style(
				style.Direction(style.Horizontal),
				style.Align(style.Center),
				style.Justify(style.SpaceBetween),
				style.Gap(10),
			).Children(func() {
				mygoui.Text(func() string {
					st := s.stats.Get()
					base := t(s.tr, lang, "history.statsSummary",
						st.TotalRecordings,
						formatIntWithCommas(st.TotalWords),
						formatDurationShort(st.TotalDuration),
					)
					if filterKind.Get() != historyFilterAll || selectedApp.Get() != allAppsLabel {
						total := len(s.historyList.Get())
						shown := len(filteredList())
						return t(s.tr, lang, "history.filteredSummary", shown, total) + " · " + base
					}
					return base
				}).Style(mutedTextStyle, style.FontFeatures("tnum"))

				mygoui.Button(t(s.tr, lang, "history.clearAll")).
					Style(quietDangerButtonStyle, style.FontSize(11.5), style.Padding(2, 8)).
					Disabled(func() bool { return s.stats.Get().TotalRecordings == 0 }).
					OnClick(func() { confirmClearOpen.Set(true) })
			})
		})

		// Date-grouped entries list
		mygoui.ScrollView().Style(style.Grow(1), style.Width(style.Fill)).Children(func() {
			mygoui.Column().Style(style.Padding(12, 24, 20, 24), style.Gap(10)).Children(func() {
				mygoui.Show(func() bool { return len(filteredList()) == 0 }, func() {
					mygoui.Column().Style(
						style.Width(style.Fill),
						style.Align(style.Center),
						style.Padding(48, 24),
						style.Gap(10),
					).Children(func() {
						mygoui.Icon(icons.history).Style(
							style.Width(28),
							style.Height(28),
							style.TextColor(style.LightDark(lightTokens.TextSubtle, darkTokens.TextSubtle)),
						)
						mygoui.Text(func() string {
							if filterKind.Get() != historyFilterAll || selectedApp.Get() != allAppsLabel {
								return t(s.tr, lang, "history.noFilterResults")
							}
							if s.historyQuery.Get() != "" {
								return t(s.tr, lang, "history.noResults")
							}
							return t(s.tr, lang, "history.noHistory")
						}).Style(sectionTitleStyle)
						mygoui.Show(hasActiveFilter, func() {
							mygoui.Button(t(s.tr, lang, "history.clearFilters")).
								Label(t(s.tr, lang, "history.clearFilters")).
								Style(style.FontSize(12)).
								OnClick(clearAllFilters)
						}, func() {
							mygoui.Text(t(s.tr, lang, "history.noHistoryHint")).Style(mutedTextStyle)
						})
					})
				}, func() {
					mygoui.DynamicOn(func() string {
						list := filteredList()
						var b strings.Builder
						for _, e := range list {
							fmt.Fprintf(&b, "%d:%d;", e.ID, e.CreatedAt.Unix())
						}
						return b.String()
					}, func(_ string) {
						list := filteredListPeek()
						groups := groupHistoryByDate(s.tr, lang, list, s.opts.Now())
						mygoui.Column().Style(style.Width(style.Fill), style.Gap(12)).Children(func() {
							for _, grp := range groups {
								mygoui.Column().Style(style.Width(style.Fill), style.Gap(8)).Children(func() {
									if grp.label != "" {
										mygoui.Row().Style(style.Align(style.Center), style.Gap(10), style.Width(style.Fill)).Children(func() {
											mygoui.Text(grp.label).Style(smallLabelStyle, style.FontFeatures("tnum"), style.NoShrink(true))
											mygoui.Box().Style(
												style.Grow(1),
												style.Height(1),
												style.Background(style.LightDark(lightTokens.BorderSubtle, darkTokens.BorderSubtle)),
											)
										})
									}
									for _, entry := range grp.entries {
										e := entry
										renderHistoryRow(s, lang, e, func() {
											deletingID.Set(e.ID)
										})
									}
								})
							}
						})
					})
				})
			})
		})
	})
}

func renderHistoryRow(
	s *appState,
	lang domain.Language,
	entry domain.HistoryEntry,
	onDelete func(),
) {
	icons := getIcons()
	polishStatus := entry.EffectivePolishStatus()
	mainText := historyDisplayText(entry, polishStatus)
	hasDistinctRaw := strings.TrimSpace(entry.RawText) != "" &&
		strings.TrimSpace(entry.RawText) != strings.TrimSpace(mainText)
	canToggleRaw := (polishStatus == domain.PolishDone || polishStatus == domain.PolishFastPath) && hasDistinctRaw
	longText := isLongHistoryText(mainText)
	pills := historyCardPills(s.tr, lang, entry, polishStatus)

	replay, canReplay := s.ctrl.(interface {
		RetranscribeHistory(context.Context, int64) (domain.Transcription, error)
	})
	canRetranscribe := canReplay && entry.AudioPath != ""
	corrEditor := s.vocabCorrectionsEditor()
	canAddCorrection := corrEditor != nil
	hasMainText := strings.TrimSpace(mainText) != ""
	replayText := mygoui.NewSignal("")
	replayEngine := mygoui.NewSignal("")
	replayErr := mygoui.NewSignal("")
	replayBusy := mygoui.NewSignal(false)
	replayExpanded := mygoui.NewSignal(false)
	copiedReplay := mygoui.NewSignal(false)
	showRaw := mygoui.NewSignal(false)
	showCorrection := mygoui.NewSignal(false)
	corrFrom := mygoui.NewSignal("")
	corrTo := mygoui.NewSignal("")
	expandedText := mygoui.NewSignal(false)
	copiedMain := mygoui.NewSignal(false)
	copiedRaw := mygoui.NewSignal(false)

	var cancelMainCopy, cancelRawCopy, cancelReplayCopy func()
	mygoui.OnCleanup(func() {
		if cancelMainCopy != nil {
			cancelMainCopy()
		}
		if cancelRawCopy != nil {
			cancelRawCopy()
		}
		if cancelReplayCopy != nil {
			cancelReplayCopy()
		}
	})

	triggerCopyMain := func() {
		s.writeClipboard(mainText)
		copiedMain.Set(true)
		if cancelMainCopy != nil {
			cancelMainCopy()
		}
		if s.uiCtx != nil {
			cancelMainCopy = s.uiCtx.After(1500*time.Millisecond, func() {
				copiedMain.Set(false)
			})
		}
	}
	triggerCopyRaw := func() {
		s.writeClipboard(entry.RawText)
		copiedRaw.Set(true)
		if cancelRawCopy != nil {
			cancelRawCopy()
		}
		if s.uiCtx != nil {
			cancelRawCopy = s.uiCtx.After(1500*time.Millisecond, func() {
				copiedRaw.Set(false)
			})
		}
	}
	triggerCopyReplay := func() {
		rt := replayText.Peek()
		if strings.TrimSpace(rt) == "" {
			return
		}
		s.writeClipboard(rt)
		copiedReplay.Set(true)
		if cancelReplayCopy != nil {
			cancelReplayCopy()
		}
		if s.uiCtx != nil {
			cancelReplayCopy = s.uiCtx.After(1500*time.Millisecond, func() {
				copiedReplay.Set(false)
			})
		}
	}
	triggerRetranscribe := func() {
		if !canRetranscribe || replayBusy.Peek() {
			return
		}
		engineName := sttProviderShortName(s.tr, lang, s.snap.Peek().Settings.STT.Provider)
		replayBusy.Set(true)
		replayErr.Set("")
		replayText.Set("")
		replayEngine.Set("")
		replayExpanded.Set(false)
		copiedReplay.Set(false)
		s.runAsync(func() {
			result, err := replay.RetranscribeHistory(s.ctx, entry.ID)
			s.post(func() {
				replayBusy.Set(false)
				text := strings.TrimSpace(result.Text)
				if err != nil || text == "" {
					replayErr.Set(t(s.tr, lang, "history.retranscribeFailed"))
					return
				}
				replayEngine.Set(engineName)
				replayText.Set(text)
			})
		})
	}

	// Build Layer 1 pure-text metadata pieces.
	ts := formatTimestamp(s.tr, lang, entry.CreatedAt, s.opts.Now())
	metaLead := ts
	if entry.Duration > 0 {
		dur := formatDurationShort(entry.Duration)
		if metaLead != "" {
			metaLead += " · " + dur
		} else {
			metaLead = dur
		}
	}
	appName := strings.TrimSpace(entry.AppName)

	// Build Layer 3 right technical metadata (low-weight, never shows Unknown / 费用未知).
	sttShort := sttProviderShortName(s.tr, lang, entry.Provider)
	modelShort := ""
	costSuffix := ""
	if polishStatus == domain.PolishDone {
		modelShort = strings.TrimSpace(entry.LLMModel)
		if !entry.LLMLocalFree && !entry.LLMUnpriced && entry.LLMCostUSD > 0 {
			costSuffix = usd(entry.LLMCostUSD)
		}
	}
	hasFooterMeta := sttShort != "" || modelShort != "" || costSuffix != ""
	reasonText := ""
	if polishStatus == domain.PolishFailed && entry.PolishMessage.Key != "" {
		reasonText = formatMessage(s.tr, lang, entry.PolishMessage)
	}

	mygoui.Column().Style(
		style.Padding(12, 16),
		style.Radius(12),
		style.BorderWidth(1),
		style.BorderColor(style.Palette.Border),
		style.Hover(style.BorderColor(style.LightDark(lightTokens.CardHoverBorder, darkTokens.CardHoverBorder))),
		style.Background(style.Palette.Surface),
		style.Shadow(cardElevationShadows),
		style.Gap(8),
		style.Width(style.Fill),
	).Children(func() {
		// Layer 1: Minimal metadata line + ≤2 restrained pills + quiet ghost actions
		mygoui.Row().Style(
			style.Direction(style.Horizontal),
			style.Align(style.Center),
			style.Justify(style.SpaceBetween),
			style.Gap(12),
			style.MinHeight(28),
			style.Width(style.Fill),
		).Children(func() {
			// Left metadata stream + pills
			mygoui.Row().Style(
				style.Direction(style.Horizontal),
				style.Align(style.Center),
				style.Gap(8),
				style.Wrap(true),
				style.Grow(1),
				style.Width(0),
			).Children(func() {
				if metaLead != "" || appName != "" {
					mygoui.Row().Style(
						style.Direction(style.Horizontal),
						style.Align(style.Center),
						style.Gap(5),
					).Children(func() {
						if metaLead != "" {
							mygoui.Text(metaLead).Style(
								style.FontSize(12),
								style.FontWeight(style.Regular),
								style.LineHeight(1.3),
								style.TextColor(style.Palette.TextMuted),
								style.FontFeatures("tnum"),
								style.NoWrap(true),
							)
						}
						if appName != "" {
							if metaLead != "" {
								mygoui.Text("·").Style(
									style.FontSize(12),
									style.LineHeight(1.3),
									style.TextColor(style.Palette.TextMuted),
									style.NoWrap(true),
								)
							}
							mygoui.Text(appName).Style(
								style.FontSize(12),
								style.FontWeight(style.Regular),
								style.LineHeight(1.3),
								style.TextColor(style.Palette.TextMuted),
								style.SingleLine(true),
								style.MaxLines(1),
								style.MaxWidth(140),
								style.Ellipsis("…"),
							)
						}
					})
				}

				for _, pill := range pills {
					renderHistoryPill(pill)
				}
			})

			// Right borderless ghost action group (NoShrink)
			mygoui.Row().Style(
				style.Direction(style.Horizontal),
				style.Align(style.Center),
				style.Gap(4),
				style.NoShrink(true),
			).Children(func() {
				if entry.AudioPath != "" && s.opts.HistoryAudioPlayer != nil {
					mygoui.ButtonBase().
						Label(fmt.Sprintf("%s %d", t(s.tr, lang, "history.playAudio"), entry.ID)).
						Style(
							style.Direction(style.Horizontal),
							style.Align(style.Center),
							style.Gap(5),
							style.Height(28),
							style.Padding(0, 8),
							style.Radius(7),
							style.BorderWidth(1),
							style.Cursor(style.CursorPointer),
							style.Hover(
								style.Background(style.Palette.SurfaceHover),
								style.TextColor(style.Palette.Text),
							),
							style.Pressed(style.Background(style.Palette.SurfacePressed)),
							style.Dynamic(func() style.Attr {
								tk := TokensFor(mygoui.Current().Theme().Dark)
								if s.playingAudioID.Get() == entry.ID {
									return style.Of(
										style.Background(tk.AccentSoft),
										style.BorderColor(tk.Accent.Alpha(0.32)),
										style.TextColor(tk.Accent),
									)
								}
								return style.Of(
									style.Background(style.Transparent),
									style.BorderColor(style.Transparent),
									style.TextColor(tk.TextMuted),
								)
							}),
						).
						OnClick(func() { s.toggleHistoryAudio(entry.ID, entry.AudioPath) }).
						Children(func() {
							mygoui.DynamicOn(func() bool { return s.playingAudioID.Get() == entry.ID }, func(playing bool) {
								if playing {
									mygoui.Icon(icons.stop).Style(style.Width(13), style.Height(13), style.NoShrink(true))
								} else {
									mygoui.Icon(icons.play).Style(style.Width(13), style.Height(13), style.NoShrink(true))
								}
							})
							mygoui.Text(func() string {
								if s.playingAudioID.Get() == entry.ID {
									return t(s.tr, lang, "history.stopAudio")
								}
								return t(s.tr, lang, "history.playAudio")
							}).Style(
								style.FontSize(12),
								style.FontWeight(style.Medium),
								style.NoWrap(true),
								style.MaxLines(1),
							)
						})
				}

				// Copy ghost button with 1.5s in-place "✓ Copied" feedback
				if hasMainText {
					mygoui.ButtonBase().
						Label(fmt.Sprintf("%s %d", t(s.tr, lang, "common.copy"), entry.ID)).
						Style(
							style.Direction(style.Horizontal),
							style.Align(style.Center),
							style.Gap(5),
							style.Height(28),
							style.Padding(0, 8),
							style.Radius(7),
							style.Cursor(style.CursorPointer),
							style.Hover(
								style.Background(style.Palette.SurfaceHover),
								style.TextColor(style.Palette.Text),
							),
							style.Pressed(style.Background(style.Palette.SurfacePressed)),
							style.Dynamic(func() style.Attr {
								tk := TokensFor(mygoui.Current().Theme().Dark)
								if copiedMain.Get() {
									return style.Of(
										style.Background(tk.SuccessSoft),
										style.TextColor(tk.Success),
									)
								}
								return style.Of(
									style.Background(style.Transparent),
									style.TextColor(tk.TextMuted),
								)
							}),
						).
						OnClick(triggerCopyMain).
						Children(func() {
							mygoui.DynamicOn(copiedMain.Get, func(copied bool) {
								if copied {
									mygoui.Icon(icons.check).Style(style.Width(13), style.Height(13), style.NoShrink(true))
								} else {
									mygoui.Icon(icons.copy).Style(style.Width(13), style.Height(13), style.NoShrink(true))
								}
							})
							mygoui.Text(func() string {
								if copiedMain.Get() {
									return t(s.tr, lang, "history.copied")
								}
								return t(s.tr, lang, "common.copy")
							}).Style(
								style.FontSize(12),
								style.FontWeight(style.Medium),
								style.NoWrap(true),
								style.MaxLines(1),
							)
						})
				}

				// Minimalist 28x28 trash icon button — red ONLY on hover
				mygoui.ButtonBase().
					Label(fmt.Sprintf("%s %d", t(s.tr, lang, "history.delete"), entry.ID)).
					Style(
						style.Width(28),
						style.Height(28),
						style.Radius(7),
						style.Align(style.Center),
						style.Justify(style.Center),
						style.Background(style.Transparent),
						style.TextColor(style.LightDark(lightTokens.TextSubtle, darkTokens.TextSubtle)),
						style.Opacity(0.7),
						style.Cursor(style.CursorPointer),
						style.Hover(
							style.Background(style.LightDark(lightTokens.DangerSoft, darkTokens.DangerSoft)),
							style.TextColor(style.LightDark(lightTokens.Danger, darkTokens.Danger)),
							style.Opacity(1.0),
						),
						style.Pressed(
							style.Background(style.LightDark(lightTokens.Danger.Alpha(0.22), darkTokens.Danger.Alpha(0.22))),
							style.Opacity(1.0),
						),
					).
					OnClick(onDelete).
					Children(func() {
						mygoui.Icon(icons.trash).Style(style.Width(14), style.Height(14))
					})
			})
		})

		// Layer 2: Hero Text (no "Processed text" heading)
		if hasMainText {
			mygoui.Column().Style(style.Gap(6), style.Width(style.Fill)).Children(func() {
				if longText {
					mygoui.Show(expandedText, func() {
						mygoui.Text(mainText).Style(
							style.FontSize(14.5),
							style.FontWeight(style.Regular),
							style.LineHeight(1.55),
							style.TextColor(style.Palette.Text),
							style.Width(style.Fill),
						)
					}, func() {
						mygoui.Text(mainText).Style(
							style.FontSize(14.5),
							style.FontWeight(style.Regular),
							style.LineHeight(1.55),
							style.TextColor(style.Palette.Text),
							style.MaxLines(6),
							style.Ellipsis("…"),
							style.Width(style.Fill),
						)
					})
					mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center)).Children(func() {
						mygoui.ButtonBase().
							Label(fmt.Sprintf("%s %d", t(s.tr, lang, "history.expandText"), entry.ID)).
							Style(
								style.Padding(2, 0),
								style.Background(style.Transparent),
								style.TextColor(style.Palette.Accent),
								style.Cursor(style.CursorPointer),
								style.Hover(style.Opacity(0.8)),
							).
							OnClick(func() { expandedText.Set(!expandedText.Peek()) }).
							Children(func() {
								mygoui.Text(func() string {
									if expandedText.Get() {
										return t(s.tr, lang, "history.collapseText")
									}
									return t(s.tr, lang, "history.expandText")
								}).Style(style.FontSize(12), style.FontWeight(style.Medium))
							})
					})
				} else {
					mygoui.Text(mainText).Style(
						style.FontSize(14.5),
						style.FontWeight(style.Regular),
						style.LineHeight(1.55),
						style.TextColor(style.Palette.Text),
						style.Width(style.Fill),
					)
				}
			})
		} else if entry.OutputMessage.Key != "" {
			mygoui.Text(formatMessage(s.tr, lang, entry.OutputMessage)).Style(
				style.FontSize(13),
				style.FontWeight(style.Regular),
				style.LineHeight(1.5),
				style.TextColor(style.Palette.TextMuted),
				style.Width(style.Fill),
			)
		}

		// Layer 3a: Polish failure reason bar (2px amber left line, zero nested boxes)
		if reasonText != "" {
			mygoui.Row().Style(
				style.Direction(style.Horizontal),
				style.Align(style.Center),
				style.Justify(style.SpaceBetween),
				style.Gap(10),
				style.Wrap(true),
				style.Width(style.Fill),
				style.BorderWidth(0, 0, 0, 2),
				style.BorderColor(style.LightDark(lightTokens.Warning, darkTokens.Warning)),
				style.Padding(2, 0, 2, 10),
			).Children(func() {
				mygoui.Row().Style(
					style.Direction(style.Horizontal),
					style.Align(style.Center),
					style.Gap(6),
					style.Grow(1),
					style.Width(0),
				).Children(func() {
					mygoui.Icon(icons.alertCircle).Style(
						style.Width(13),
						style.Height(13),
						style.NoShrink(true),
						style.TextColor(style.LightDark(lightTokens.Warning, darkTokens.Warning)),
					)
					mygoui.Text(reasonText).Style(
						style.FontSize(12),
						style.FontWeight(style.Regular),
						style.LineHeight(1.45),
						style.TextColor(style.LightDark(lightTokens.Warning, darkTokens.Warning)),
						style.Grow(1),
						style.Width(0),
					)
				})

				if isActionablePolishReason(entry.PolishMessage.Key) {
					mygoui.ButtonBase().
						Label(t(s.tr, lang, "history.checkAISettings")).
						Style(
							style.Padding(2, 4),
							style.Radius(5),
							style.Background(style.Transparent),
							style.TextColor(style.Palette.Accent),
							style.Cursor(style.CursorPointer),
							style.NoShrink(true),
							style.Hover(style.Background(style.Palette.SurfaceHover)),
						).
						OnClick(func() { s.page.Set(PagePolish) }).
						Children(func() {
							mygoui.Text(t(s.tr, lang, "history.checkAISettings")+" ›").Style(
								style.FontSize(12),
								style.FontWeight(style.Medium),
								style.NoWrap(true),
							)
						})
				}
			})
		}

		// Layer 3b: Footer row (left secondary transcript tools, right low-weight technical metadata)
		if canToggleRaw || canRetranscribe || canAddCorrection || hasFooterMeta {
			mygoui.Row().Style(
				style.Direction(style.Horizontal),
				style.Align(style.Center),
				style.Justify(style.SpaceBetween),
				style.Gap(10),
				style.Wrap(true),
				style.Width(style.Fill),
			).Children(func() {
				if canToggleRaw || canRetranscribe || canAddCorrection {
					mygoui.Row().Style(
						style.Direction(style.Horizontal),
						style.Align(style.Center),
						style.Gap(10),
						style.Wrap(true),
					).Children(func() {
						if canToggleRaw {
							mygoui.ButtonBase().
								Label(fmt.Sprintf("%s %d", t(s.tr, lang, "history.showRaw"), entry.ID)).
								Style(
									style.Direction(style.Horizontal),
									style.Align(style.Center),
									style.Height(24),
									style.Padding(0, 4, 0, 0),
									style.Background(style.Transparent),
									style.TextColor(style.Palette.TextMuted),
									style.Cursor(style.CursorPointer),
									style.Hover(style.TextColor(style.Palette.Text)),
								).
								OnClick(func() { showRaw.Set(!showRaw.Peek()) }).
								Children(func() {
									mygoui.Text(func() string {
										if showRaw.Get() {
											return "▾ " + t(s.tr, lang, "history.hideRaw")
										}
										return "▸ " + t(s.tr, lang, "history.showRaw")
									}).Style(
										style.FontSize(11.5),
										style.FontWeight(style.Medium),
										style.LineHeight(1.3),
										style.NoWrap(true),
									)
								})
						}

						if canRetranscribe {
							mygoui.ButtonBase().
								Label(fmt.Sprintf("%s %d", t(s.tr, lang, "history.retranscribe"), entry.ID)).
								Style(
									style.Direction(style.Horizontal),
									style.Align(style.Center),
									style.Gap(5),
									style.Height(24),
									style.Radius(6),
									style.BorderWidth(1),
									style.NoShrink(true),
									style.Hover(style.TextColor(style.Palette.Text)),
									style.Dynamic(func() style.Attr {
										tk := TokensFor(mygoui.Current().Theme().Dark)
										if replayBusy.Get() {
											return style.Of(
												style.Padding(0, 7),
												style.Background(tk.AccentSoft),
												style.BorderColor(tk.Accent.Alpha(0.30)),
												style.TextColor(tk.Accent),
												style.Cursor(style.CursorDefault),
											)
										}
										return style.Of(
											style.Padding(0, 4, 0, 0),
											style.Background(style.Transparent),
											style.BorderColor(style.Transparent),
											style.TextColor(tk.TextMuted),
											style.Cursor(style.CursorPointer),
										)
									}),
								).
								OnClick(triggerRetranscribe).
								Children(func() {
									mygoui.Icon(icons.refresh).Style(style.Width(12), style.Height(12), style.NoShrink(true))
									mygoui.Text(func() string {
										if replayBusy.Get() {
											return t(s.tr, lang, "history.retranscribeBusy")
										}
										return t(s.tr, lang, "history.retranscribe")
									}).Style(
										style.FontSize(11.5),
										style.FontWeight(style.Medium),
										style.LineHeight(1.3),
										style.NoWrap(true),
										style.MaxLines(1),
									)
								})
						}

						if canAddCorrection {
							mygoui.ButtonBase().
								Label(fmt.Sprintf("%s %d", t(s.tr, lang, "history.addCorrection"), entry.ID)).
								Style(
									style.Direction(style.Horizontal),
									style.Align(style.Center),
									style.Height(24),
									style.Padding(0, 6),
									style.Radius(6),
									style.Cursor(style.CursorPointer),
									style.Hover(style.TextColor(style.Palette.Text)),
									style.Dynamic(func() style.Attr {
										tk := currentTokens()
										if showCorrection.Get() {
											return style.Of(style.Background(tk.AccentSoft), style.TextColor(tk.Accent))
										}
										return style.Of(style.Background(style.Transparent), style.TextColor(tk.TextMuted))
									}),
								).
								OnClick(func() {
									if showCorrection.Peek() {
										showCorrection.Set(false)
										return
									}
									if hasDistinctRaw {
										f, to := suggestCorrectionPair(entry.RawText, mainText)
										corrFrom.Set(f)
										corrTo.Set(to)
									} else {
										corrFrom.Set("")
										corrTo.Set("")
									}
									showCorrection.Set(true)
								}).
								Children(func() {
									mygoui.Text(t(s.tr, lang, "history.addCorrection")).Style(
										style.FontSize(11.5),
										style.FontWeight(style.Medium),
										style.LineHeight(1.3),
										style.NoWrap(true),
									)
								})
						}
					})
				} else {
					mygoui.Box().Style(style.Grow(1))
				}

				if hasFooterMeta {
					mygoui.Row().Style(
						style.Direction(style.Horizontal),
						style.Align(style.Center),
						style.Gap(5),
						style.NoShrink(true),
					).Children(func() {
						metaStyle := style.Of(
							style.FontSize(11.5),
							style.FontWeight(style.Regular),
							style.LineHeight(1.3),
							style.TextColor(style.LightDark(lightTokens.TextSubtle, darkTokens.TextSubtle)),
							style.FontFeatures("tnum"),
							style.NoWrap(true),
						)
						wrote := false
						if sttShort != "" {
							mygoui.Text(sttShort).Style(metaStyle)
							wrote = true
						}
						if modelShort != "" {
							if wrote {
								mygoui.Text("·").Style(metaStyle)
							}
							mygoui.Text(modelShort).Style(
								style.FontSize(11.5),
								style.FontWeight(style.Regular),
								style.LineHeight(1.3),
								style.TextColor(style.LightDark(lightTokens.TextSubtle, darkTokens.TextSubtle)),
								style.SingleLine(true),
								style.MaxLines(1),
								style.MaxWidth(150),
								style.Ellipsis("…"),
							)
							wrote = true
						}
						if costSuffix != "" {
							if wrote {
								mygoui.Text("·").Style(metaStyle)
							}
							mygoui.Text(costSuffix).Style(metaStyle)
						}
					})
				}
			})
		}

		// Layer 3c: Inline re-transcribe error or comparison result (unboxed 2px left bar)
		if canRetranscribe {
			mygoui.Show(func() bool { return replayErr.Get() != "" }, func() {
				mygoui.Row().Style(
					style.Direction(style.Horizontal),
					style.Align(style.Center),
					style.Justify(style.SpaceBetween),
					style.Gap(10),
					style.Wrap(true),
					style.Width(style.Fill),
					style.BorderWidth(0, 0, 0, 2),
					style.BorderColor(style.LightDark(lightTokens.Danger, darkTokens.Danger)),
					style.Padding(2, 0, 2, 10),
				).Children(func() {
					mygoui.Row().Style(
						style.Direction(style.Horizontal),
						style.Align(style.Center),
						style.Gap(6),
						style.Grow(1),
						style.Width(0),
					).Children(func() {
						mygoui.Icon(icons.alertCircle).Style(
							style.Width(13),
							style.Height(13),
							style.NoShrink(true),
							style.TextColor(style.LightDark(lightTokens.Danger, darkTokens.Danger)),
						)
						mygoui.Text(replayErr.Get).Style(
							style.FontSize(12),
							style.FontWeight(style.Regular),
							style.LineHeight(1.45),
							style.TextColor(style.LightDark(lightTokens.Danger, darkTokens.Danger)),
							style.Grow(1),
							style.Width(0),
						)
					})
					mygoui.Row().Style(
						style.Direction(style.Horizontal),
						style.Align(style.Center),
						style.Gap(4),
						style.NoShrink(true),
					).Children(func() {
						mygoui.ButtonBase().
							Label(fmt.Sprintf("%s %d", t(s.tr, lang, "common.retry"), entry.ID)).
							Style(
								style.Height(22),
								style.Padding(0, 6),
								style.Radius(5),
								style.Align(style.Center),
								style.Justify(style.Center),
								style.Background(style.Transparent),
								style.TextColor(style.Palette.Accent),
								style.Cursor(style.CursorPointer),
								style.Hover(style.Background(style.Palette.SurfaceHover)),
							).
							OnClick(triggerRetranscribe).
							Children(func() {
								mygoui.Text(t(s.tr, lang, "common.retry")).Style(
									style.FontSize(11.5),
									style.FontWeight(style.Medium),
									style.NoWrap(true),
								)
							})
						mygoui.ButtonBase().
							Label(fmt.Sprintf("%s %d", t(s.tr, lang, "common.close"), entry.ID)).
							Style(
								style.Width(22),
								style.Height(22),
								style.Radius(5),
								style.Align(style.Center),
								style.Justify(style.Center),
								style.Background(style.Transparent),
								style.TextColor(style.LightDark(lightTokens.TextSubtle, darkTokens.TextSubtle)),
								style.Cursor(style.CursorPointer),
								style.Hover(
									style.Background(style.Palette.SurfaceHover),
									style.TextColor(style.Palette.Text),
								),
							).
							OnClick(func() { replayErr.Set("") }).
							Children(func() {
								mygoui.Icon(icons.close).Style(style.Width(12), style.Height(12))
							})
					})
				})
			})

			mygoui.Show(func() bool { return replayText.Get() != "" }, func() {
				mygoui.Column().Style(
					style.Margin(2, 0, 0, 0),
					style.BorderWidth(0, 0, 0, 2),
					style.BorderColor(style.Palette.Accent),
					style.Padding(3, 0, 3, 10),
					style.Gap(5),
					style.Width(style.Fill),
				).Children(func() {
					mygoui.Row().Style(
						style.Direction(style.Horizontal),
						style.Align(style.Center),
						style.Justify(style.SpaceBetween),
						style.Gap(8),
						style.Width(style.Fill),
					).Children(func() {
						mygoui.Text(func() string {
							title := t(s.tr, lang, "history.retranscribeResult")
							if eng := strings.TrimSpace(replayEngine.Get()); eng != "" {
								return title + " · " + eng
							}
							return title
						}).Style(
							style.FontSize(11.5),
							style.FontWeight(style.Medium),
							style.TextColor(style.Palette.Accent),
							style.SingleLine(true),
							style.Ellipsis("…"),
							style.Grow(1),
							style.Width(0),
						)

						mygoui.Row().Style(
							style.Direction(style.Horizontal),
							style.Align(style.Center),
							style.Gap(4),
							style.NoShrink(true),
						).Children(func() {
							mygoui.ButtonBase().
								Label(fmt.Sprintf("%s %s %d", t(s.tr, lang, "common.copy"), t(s.tr, lang, "history.retranscribeResult"), entry.ID)).
								Style(
									style.Direction(style.Horizontal),
									style.Align(style.Center),
									style.Gap(4),
									style.Height(22),
									style.Padding(0, 6),
									style.Radius(5),
									style.Cursor(style.CursorPointer),
									style.Hover(
										style.Background(style.Palette.SurfaceHover),
										style.TextColor(style.Palette.Text),
									),
									style.Dynamic(func() style.Attr {
										tk := TokensFor(mygoui.Current().Theme().Dark)
										if copiedReplay.Get() {
											return style.Of(
												style.Background(tk.SuccessSoft),
												style.TextColor(tk.Success),
											)
										}
										return style.Of(
											style.Background(style.Transparent),
											style.TextColor(tk.TextMuted),
										)
									}),
								).
								OnClick(triggerCopyReplay).
								Children(func() {
									mygoui.DynamicOn(copiedReplay.Get, func(copied bool) {
										if copied {
											mygoui.Icon(icons.check).Style(style.Width(12), style.Height(12), style.NoShrink(true))
										} else {
											mygoui.Icon(icons.copy).Style(style.Width(12), style.Height(12), style.NoShrink(true))
										}
									})
									mygoui.Text(func() string {
										if copiedReplay.Get() {
											return t(s.tr, lang, "history.copied")
										}
										return t(s.tr, lang, "common.copy")
									}).Style(
										style.FontSize(11.5),
										style.FontWeight(style.Medium),
										style.NoWrap(true),
									)
								})

							mygoui.ButtonBase().
								Label(fmt.Sprintf("%s %s %d", t(s.tr, lang, "common.close"), t(s.tr, lang, "history.retranscribeResult"), entry.ID)).
								Style(
									style.Width(22),
									style.Height(22),
									style.Radius(5),
									style.Align(style.Center),
									style.Justify(style.Center),
									style.Background(style.Transparent),
									style.TextColor(style.LightDark(lightTokens.TextSubtle, darkTokens.TextSubtle)),
									style.Cursor(style.CursorPointer),
									style.Hover(
										style.Background(style.Palette.SurfaceHover),
										style.TextColor(style.Palette.Text),
									),
								).
								OnClick(func() {
									replayText.Set("")
									replayEngine.Set("")
									replayExpanded.Set(false)
									copiedReplay.Set(false)
								}).
								Children(func() {
									mygoui.Icon(icons.close).Style(style.Width(12), style.Height(12))
								})
						})
					})

					mygoui.DynamicOn(func() bool { return isLongHistoryText(replayText.Get()) }, func(isLong bool) {
						if isLong {
							mygoui.Column().Style(style.Gap(4), style.Width(style.Fill)).Children(func() {
								mygoui.Show(replayExpanded, func() {
									mygoui.Text(replayText.Get).Style(
										style.FontSize(13.5),
										style.FontWeight(style.Regular),
										style.LineHeight(1.55),
										style.TextColor(style.Palette.Text),
										style.Width(style.Fill),
									)
								}, func() {
									mygoui.Text(replayText.Get).Style(
										style.FontSize(13.5),
										style.FontWeight(style.Regular),
										style.LineHeight(1.55),
										style.TextColor(style.Palette.Text),
										style.MaxLines(6),
										style.Ellipsis("…"),
										style.Width(style.Fill),
									)
								})
								mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center)).Children(func() {
									mygoui.ButtonBase().
										Label(fmt.Sprintf("%s %s %d", t(s.tr, lang, "history.expandText"), t(s.tr, lang, "history.retranscribeResult"), entry.ID)).
										Style(
											style.Padding(2, 0),
											style.Background(style.Transparent),
											style.TextColor(style.Palette.Accent),
											style.Cursor(style.CursorPointer),
											style.Hover(style.Opacity(0.8)),
										).
										OnClick(func() { replayExpanded.Set(!replayExpanded.Peek()) }).
										Children(func() {
											mygoui.Text(func() string {
												if replayExpanded.Get() {
													return t(s.tr, lang, "history.collapseText")
												}
												return t(s.tr, lang, "history.expandText")
											}).Style(style.FontSize(12), style.FontWeight(style.Medium))
										})
								})
							})
						} else {
							mygoui.Text(replayText.Get).Style(
								style.FontSize(13.5),
								style.FontWeight(style.Regular),
								style.LineHeight(1.55),
								style.TextColor(style.Palette.Text),
								style.Width(style.Fill),
							)
						}
					})
				})
			})
		}

		// Layer 3d: Inline one-click correction form (unboxed 2px accent left bar)
		if canAddCorrection {
			mygoui.Show(showCorrection, func() {
				submitCorrection := func() {
					from := strings.TrimSpace(corrFrom.Peek())
					to := strings.TrimSpace(corrTo.Peek())
					if from == "" || to == "" || from == to {
						s.toastError(t(s.tr, lang, "history.correctionInvalid"))
						return
					}
					if err := corrEditor.AddCorrection(from, to); err != nil {
						s.toastError(t(s.tr, lang, "vocab.failed"))
						return
					}
					showCorrection.Set(false)
					corrFrom.Set("")
					corrTo.Set("")
					s.refreshVocabulary()
					s.toast(t(s.tr, lang, "history.correctionAdded", from, to))
				}
				mygoui.Row().Style(
					style.Direction(style.Horizontal),
					style.Align(style.Center),
					style.Gap(8),
					style.Wrap(true),
					style.Width(style.Fill),
					style.Margin(2, 0, 0, 0),
					style.BorderWidth(0, 0, 0, 2),
					style.BorderColor(style.Palette.Accent),
					style.Padding(4, 0, 4, 10),
				).Children(func() {
					fromPH := t(s.tr, lang, "history.correctionFrom")
					toPH := t(s.tr, lang, "history.correctionTo")
					mygoui.TextInput(corrFrom).
						OnSubmit(submitCorrection).
						Placeholder(fromPH).
						Label(fmt.Sprintf("%s %d", fromPH, entry.ID)).
						Style(style.Grow(1), style.MinWidth(130))
					mygoui.Text("→").Style(mutedTextStyle, style.NoShrink(true))
					mygoui.TextInput(corrTo).
						OnSubmit(submitCorrection).
						Placeholder(toPH).
						Label(fmt.Sprintf("%s %d", toPH, entry.ID)).
						Style(style.Grow(1), style.MinWidth(130))
					mygoui.PrimaryButton(t(s.tr, lang, "common.save")).
						Label(fmt.Sprintf("%s %s %d", t(s.tr, lang, "common.save"), t(s.tr, lang, "history.addCorrection"), entry.ID)).
						Disabled(func() bool {
							f := strings.TrimSpace(corrFrom.Get())
							to := strings.TrimSpace(corrTo.Get())
							return f == "" || to == "" || f == to
						}).
						OnClick(submitCorrection)
					mygoui.Button(t(s.tr, lang, "common.cancel")).
						Label(fmt.Sprintf("%s %s %d", t(s.tr, lang, "common.cancel"), t(s.tr, lang, "history.addCorrection"), entry.ID)).
						OnClick(func() { showCorrection.Set(false) })
				})
			})
		}

		// Layer 3e: Expanded unboxed raw transcript + word-level diff (2px left QuoteBar line)
		if canToggleRaw {
			mygoui.Show(showRaw, func() {
				segs := computeWordDiff(entry.RawText, mainText)
				mygoui.Column().Style(
					style.Margin(2, 0, 0, 0),
					style.BorderWidth(0, 0, 0, 2),
					style.BorderColor(style.LightDark(lightTokens.QuoteBar, darkTokens.QuoteBar)),
					style.Padding(3, 0, 3, 10),
					style.Gap(6),
					style.Width(style.Fill),
				).Children(func() {
					mygoui.Row().Style(
						style.Direction(style.Horizontal),
						style.Align(style.Center),
						style.Justify(style.SpaceBetween),
						style.Gap(8),
						style.Width(style.Fill),
					).Children(func() {
						mygoui.Text(t(s.tr, lang, "history.diffTitle")).Style(
							style.FontSize(11.5),
							style.FontWeight(style.Medium),
							style.TextColor(style.Palette.TextMuted),
						)
						mygoui.ButtonBase().
							Label(fmt.Sprintf("%s %d", t(s.tr, lang, "history.copyRaw"), entry.ID)).
							Style(
								style.Direction(style.Horizontal),
								style.Align(style.Center),
								style.Gap(4),
								style.Padding(2, 6),
								style.Radius(5),
								style.Cursor(style.CursorPointer),
								style.Hover(
									style.Background(style.Palette.SurfaceHover),
									style.TextColor(style.Palette.Text),
								),
								style.Dynamic(func() style.Attr {
									tk := TokensFor(mygoui.Current().Theme().Dark)
									if copiedRaw.Get() {
										return style.Of(
											style.Background(tk.SuccessSoft),
											style.TextColor(tk.Success),
										)
									}
									return style.Of(
										style.Background(style.Transparent),
										style.TextColor(tk.TextMuted),
									)
								}),
							).
							OnClick(triggerCopyRaw).
							Children(func() {
								mygoui.DynamicOn(copiedRaw.Get, func(copied bool) {
									if copied {
										mygoui.Icon(icons.check).Style(style.Width(12), style.Height(12), style.NoShrink(true))
									}
								})
								mygoui.Text(func() string {
									if copiedRaw.Get() {
										return t(s.tr, lang, "history.copied")
									}
									return t(s.tr, lang, "history.copyRaw")
								}).Style(
									style.FontSize(11.5),
									style.FontWeight(style.Medium),
									style.NoWrap(true),
								)
							})
					})

					rawSpans, polishedSpans, hasChanges := buildDiffSpans(segs)
					if hasChanges {
						mygoui.Spans(rawSpans).Style(
							style.FontSize(12.5),
							style.FontWeight(style.Regular),
							style.LineHeight(1.45),
							style.Width(style.Fill),
						)
						prefixed := make([]mygoui.Span, 0, len(polishedSpans)+1)
						prefixed = append(prefixed, mygoui.Span{
							Text:  t(s.tr, lang, "history.diffPolished") + ": ",
							Style: style.Of(style.FontWeight(style.Medium), style.TextColor(style.LightDark(lightTokens.TextSubtle, darkTokens.TextSubtle))),
						})
						prefixed = append(prefixed, polishedSpans...)
						mygoui.Spans(prefixed).Style(
							style.FontSize(12),
							style.FontWeight(style.Regular),
							style.LineHeight(1.45),
							style.Width(style.Fill),
						)
					} else {
						mygoui.Text(entry.RawText).Style(
							style.FontSize(12.5),
							style.FontWeight(style.Regular),
							style.LineHeight(1.5),
							style.TextColor(style.Palette.TextMuted),
							style.Width(style.Fill),
						)
					}
				})
			})
		}
	})
}

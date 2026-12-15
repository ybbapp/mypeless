package ui

import (
	"fmt"
	"strconv"

	"github.com/egoist/mygo/style"
	mygoui "github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
)

func localizedSceneName(tr *i18n.Translator, lang domain.Language, sceneID, sceneName string) string {
	if lang == domain.LanguageChinese {
		for _, kind := range []domain.SceneKind{domain.ScenePolish, domain.SceneSocialReply, domain.SceneCodeComment, domain.SceneEmail, domain.SceneMeetingNotes, domain.SceneTranslation} {
			key := "scenes.builtin." + string(kind)
			if sceneID == string(kind) || (sceneID == "" && sceneName == t(tr, domain.LanguageEnglish, key)) {
				return t(tr, lang, key)
			}
		}
	}
	return sceneName
}

func renderHistoryPage(s *appState, lang domain.Language) {
	confirmClearOpen := mygoui.NewSignal(false)
	deletingID := mygoui.NewSignal(int64(0))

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

	mygoui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
		// Search + stats + Clear All toolbar
		mygoui.Column().Style(
			style.Padding(16, 24),
			style.Gap(12),
			style.BorderWidth(0, 0, 1, 0),
			style.BorderColor(style.Palette.Border),
			style.Background(style.Palette.Surface),
			style.NoShrink(true),
		).Children(func() {
			mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(12)).Children(func() {
				mygoui.SearchField(s.historyQuery).
					Placeholder(t(s.tr, lang, "history.searchPlaceholder")).
					Label(t(s.tr, lang, "history.searchPlaceholder")).
					Style(style.Grow(1))

				mygoui.Button(t(s.tr, lang, "history.clearAll")).
					Style(dangerButtonStyle).
					Disabled(func() bool { return s.stats.Get().TotalRecordings == 0 }).
					OnClick(func() { confirmClearOpen.Set(true) })
			})

			mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(16)).Children(func() {
				mygoui.Text(func() string {
					return fmt.Sprintf("%s: %d", t(s.tr, lang, "home.totalRecordings"), s.stats.Get().TotalRecordings)
				}).Style(mutedTextStyle)
				mygoui.Text(func() string {
					return fmt.Sprintf("%s: %s", t(s.tr, lang, "home.totalWords"), strconv.Itoa(s.stats.Get().TotalWords))
				}).Style(mutedTextStyle)
				mygoui.Text(func() string {
					return fmt.Sprintf("%s: %s", t(s.tr, lang, "home.totalDuration"), formatDurationShort(s.stats.Get().TotalDuration))
				}).Style(mutedTextStyle)
			})
		})

		// Entries list
		mygoui.ScrollView().Style(style.Grow(1), style.Width(style.Fill)).Children(func() {
			mygoui.Column().Style(style.Padding(18, 24), style.Gap(10)).Children(func() {
				if s.opts.UsageSummary != nil {
					renderUsageCard(s, lang)
				}
				mygoui.Show(func() bool { return len(s.historyList.Get()) == 0 }, func() {
					mygoui.Column().Style(cardStyle, style.Align(style.Center), style.Padding(32), style.Gap(6)).Children(func() {
						mygoui.Text(func() string {
							if s.historyQuery.Get() != "" {
								return t(s.tr, lang, "history.noResults")
							}
							return t(s.tr, lang, "history.noHistory")
						}).Style(sectionTitleStyle)
						mygoui.Text(t(s.tr, lang, "history.noHistoryHint")).Style(mutedTextStyle)
					})
				}, func() {
					mygoui.For(s.historyList, func(e domain.HistoryEntry) int64 { return e.ID }, func(entry domain.HistoryEntry) {
						renderHistoryRow(s, lang, entry, func() {
							deletingID.Set(entry.ID)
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
	mainText := entry.ProcessedText
	if mainText == "" {
		mainText = entry.RawText
	}
	statusLabel, statusTone := outputStatusLabel(s.tr, lang, entry.OutputStatus)

	mygoui.Column().Style(cardStyle, style.Gap(10)).Children(func() {
		// Top metadata & action row
		mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Justify(style.SpaceBetween), style.Gap(10)).Children(func() {
			mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(8), style.Wrap(true), style.Grow(1)).Children(func() {
				mygoui.Text(formatTimestamp(s.tr, lang, entry.CreatedAt, s.opts.Now())).Style(mutedTextStyle)
				if entry.Duration > 0 {
					statusBadge(formatDurationShort(entry.Duration), toneNeutral)
				}
				if entry.AppName != "" {
					statusBadge(entry.AppName, toneNeutral)
				}
				if name := localizedSceneName(s.tr, lang, entry.SceneID, entry.SceneName); name != "" {
					statusBadge(name, toneAccent)
				}
				if entry.Provider != "" {
					statusBadge(sttProviderName(s.tr, lang, entry.Provider), toneInfo)
				}
				statusBadge(statusLabel, statusTone)
				if tokens := entry.LLMInputTokens + entry.LLMOutputTokens; tokens > 0 || entry.LLMUnpriced || entry.LLMLocalFree || entry.LLMCostUSD > 0 {
					cost := usagePrice(s, lang, entry.LLMCostUSD, entry.LLMLocalFree, entry.LLMUnpriced)
					if !entry.LLMLocalFree && (!entry.LLMUnpriced || entry.LLMCostUSD > 0) {
						cost = t(s.tr, lang, "usage.apiEstimate", cost)
					}
					if tokens > 0 {
						cost = fmt.Sprintf("%d tok · %.0f tok/s · %s", tokens, entry.LLMTokensPerSec, cost)
					}
					if entry.LLMFeature != "" {
						cost = t(s.tr, lang, "usage."+string(entry.LLMFeature)) + " · " + cost
					}
					statusBadge(cost, toneInfo)
				}
			})

			mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(6), style.NoShrink(true)).Children(func() {
				if entry.AudioPath != "" && s.opts.HistoryAudioPlayer != nil {
					mygoui.Button("").
						Label(fmt.Sprintf("%s %d", t(s.tr, lang, "history.playAudio"), entry.ID)).
						Style(style.Dynamic(func() style.Attr {
							if s.playingAudioID.Get() == entry.ID {
								tk := TokensFor(mygoui.Current().Theme().Dark)
								return style.Of(style.Background(tk.AccentSoft), style.BorderColor(tk.Accent), style.TextColor(tk.Accent))
							}
							return style.Attr{}
						})).
						OnClick(func() { s.toggleHistoryAudio(entry.ID, entry.AudioPath) }).
						Children(func() {
							mygoui.Text(func() string {
								if s.playingAudioID.Get() == entry.ID {
									return t(s.tr, lang, "history.stopAudio")
								}
								return t(s.tr, lang, "history.playAudio")
							}).Style(style.NoWrap(true), style.MaxLines(1))
						})
				}
				mygoui.Button(t(s.tr, lang, "common.copy")).
					Label(fmt.Sprintf("%s %d", t(s.tr, lang, "common.copy"), entry.ID)).
					OnClick(func() { s.copyText(mainText) })
				mygoui.Button(t(s.tr, lang, "common.delete")).
					Label(fmt.Sprintf("%s %d", t(s.tr, lang, "history.delete"), entry.ID)).
					Style(dangerButtonStyle).
					OnClick(onDelete)
			})
		})

		// Processed text
		mygoui.Column().Style(style.Gap(4)).Children(func() {
			if entry.ProcessedText != "" {
				mygoui.Text(t(s.tr, lang, "history.processedText")).Style(style.FontSize(11), style.FontWeight(style.Medium), style.TextColor(style.Palette.TextMuted))
				mygoui.Text(entry.ProcessedText).Style(style.FontSize(14))
			} else {
				mygoui.Text(entry.RawText).Style(style.FontSize(14))
			}
		})

		// Raw transcript comparison (if distinct)
		if entry.RawText != "" && entry.RawText != entry.ProcessedText {
			mygoui.Column().Style(subtleCardStyle, style.Gap(3)).Children(func() {
				mygoui.Text(t(s.tr, lang, "history.rawText")).Style(style.FontSize(11), style.FontWeight(style.Medium), style.TextColor(style.Palette.TextMuted))
				mygoui.Text(entry.RawText).Style(style.FontSize(12), style.TextColor(style.Palette.TextMuted))
			})
		}
	})
}

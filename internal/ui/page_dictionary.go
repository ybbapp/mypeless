package ui

import (
	"bytes"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	mygoui "github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
)

func renderDictionaryPage(s *appState, lang domain.Language) {
	tabIdx := mygoui.NewSignal(0) // 0 = Words, 1 = Corrections
	searchQuery := mygoui.NewSignal("")

	// Word editor state
	editingWordID := mygoui.NewSignal(int64(0))
	wordText := mygoui.NewSignal("")
	wordCat := mygoui.NewSignal("")
	wordPron := mygoui.NewSignal("")
	wordAliases := mygoui.NewSignal("")
	wordWeight := mygoui.NewSignal("")

	// Correction editor state
	editingCorrID := mygoui.NewSignal(int64(0))
	corrPattern := mygoui.NewSignal("")
	corrReplacement := mygoui.NewSignal("")
	corrEnabled := mygoui.NewSignal(true)

	// Import dialog state
	importOpen := mygoui.NewSignal(false)
	importFormat := mygoui.NewSignal(0) // 0: JSON, 1: CSV, 2: TXT
	importContent := mygoui.NewSignal("")
	importPreview := mygoui.NewSignalFunc((*domain.DictionaryImportReport)(nil), nil)
	importErr := mygoui.NewSignal("")

	formatForIdx := func(idx int) domain.DictionaryFormat {
		switch idx {
		case 1:
			return domain.DictionaryCSV
		case 2:
			return domain.DictionaryTXT
		default:
			return domain.DictionaryJSON
		}
	}

	filteredWords := mygoui.NewMemoFunc(func() []domain.DictionaryEntry {
		all := s.dictEntries.Get()
		q := strings.ToLower(strings.TrimSpace(searchQuery.Get()))
		if q == "" {
			return all
		}
		var out []domain.DictionaryEntry
		for _, e := range all {
			if strings.Contains(strings.ToLower(e.Word), q) ||
				strings.Contains(strings.ToLower(e.Category), q) ||
				strings.Contains(strings.ToLower(e.Pronunciation), q) ||
				strings.Contains(strings.ToLower(strings.Join(e.Aliases, ",")), q) {
				out = append(out, e)
			}
		}
		return out
	}, nil)

	filteredCorrections := mygoui.NewMemoFunc(func() []domain.CorrectionRule {
		all := s.corrections.Get()
		q := strings.ToLower(strings.TrimSpace(searchQuery.Get()))
		if q == "" {
			return all
		}
		var out []domain.CorrectionRule
		for _, r := range all {
			if strings.Contains(strings.ToLower(r.Pattern), q) ||
				strings.Contains(strings.ToLower(r.Replacement), q) {
				out = append(out, r)
			}
		}
		return out
	}, nil)

	resetWordForm := func() {
		editingWordID.Set(0)
		wordText.Set("")
		wordCat.Set("")
		wordPron.Set("")
		wordAliases.Set("")
		wordWeight.Set("")
	}

	resetCorrForm := func() {
		editingCorrID.Set(0)
		corrPattern.Set("")
		corrReplacement.Set("")
		corrEnabled.Set(true)
	}

	exportDict := func(format domain.DictionaryFormat) {
		if s.ctrl == nil {
			return
		}
		ext := string(format)
		s.runAsync(func() {
			path, err := s.files.SaveFile(
				t(s.tr, lang, "dictionary.export"),
				"mypeless-dictionary."+ext,
				[]mygo.FileFilter{{Name: strings.ToUpper(ext), Extensions: []string{ext}}},
			)
			if err != nil || path == "" {
				return
			}
			var buf bytes.Buffer
			if err := s.ctrl.ExportDictionary(s.ctx, format, &buf); err != nil {
				s.post(func() { s.toastError(t(s.tr, lang, "dictionary.exportFailed")) })
				return
			}
			if err := s.files.WriteFile(path, buf.Bytes()); err != nil {
				s.post(func() { s.toastError(t(s.tr, lang, "dictionary.exportFailed")) })
				return
			}
			s.post(func() { s.toast(t(s.tr, lang, "common.done")) })
		})
	}

	runImportPreview := func(format domain.DictionaryFormat, data string) {
		if s.ctrl == nil || strings.TrimSpace(data) == "" {
			return
		}
		s.runAsync(func() {
			rep, err := s.ctrl.ImportDictionary(s.ctx, format, strings.NewReader(data), true)
			s.post(func() {
				if err != nil {
					importErr.Set(err.Error())
					importPreview.Set(nil)
					return
				}
				importErr.Set("")
				cp := rep
				importPreview.Set(&cp)
			})
		})
	}

	// Import Dialog
	mygoui.Dialog(importOpen, func(panel mygoui.Element) {
		panel.Style(style.Width(520), style.Gap(12))
		mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Justify(style.SpaceBetween)).Children(func() {
			mygoui.Text(t(s.tr, lang, "dictionary.importTitle")).Style(sectionTitleStyle)
			mygoui.Button(t(s.tr, lang, "dictionary.importFile")).OnClick(func() {
				s.runAsync(func() {
					path, err := s.files.OpenFile(
						t(s.tr, lang, "dictionary.importFile"),
						[]mygo.FileFilter{{Name: "Dictionary", Extensions: []string{"json", "csv", "txt"}}},
					)
					if err != nil || path == "" {
						return
					}
					raw, err := s.files.ReadFile(path)
					if err != nil {
						s.post(func() { importErr.Set(err.Error()) })
						return
					}
					idx := 0
					switch strings.ToLower(filepath.Ext(path)) {
					case ".csv":
						idx = 1
					case ".txt":
						idx = 2
					}
					s.post(func() {
						importFormat.Set(idx)
						importContent.Set(string(raw))
						runImportPreview(formatForIdx(idx), string(raw))
					})
				})
			})
		})

		mygoui.Segmented(importFormat, "JSON", "CSV", "TXT").Label(t(s.tr, lang, "dictionary.import"))
		mygoui.TextArea(importContent).
			Placeholder(trBi(lang, "Choose a file or paste JSON / CSV / TXT entries...", "选择文件或粘贴 JSON / CSV / TXT 内容...")).
			Label(t(s.tr, lang, "dictionary.import")).
			Style(style.Height(120))

		mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(8)).Children(func() {
			mygoui.Button(trBi(lang, "Preview", "预览导入")).OnClick(func() {
				runImportPreview(formatForIdx(importFormat.Peek()), importContent.Peek())
			})
			mygoui.Show(func() bool { return importErr.Get() != "" }, func() {
				mygoui.Text(importErr).Style(style.FontSize(12), style.TextColor(style.Palette.Danger))
			})
		})

		mygoui.Show(func() bool { return importPreview.Get() != nil }, func() {
			mygoui.Column().Style(subtleCardStyle, style.Gap(6)).Children(func() {
				mygoui.Row().Style(style.Direction(style.Horizontal), style.Gap(12)).Children(func() {
					mygoui.Text(func() string {
						rep := importPreview.Get()
						if rep == nil {
							return ""
						}
						return fmt.Sprintf("%s: %d", t(s.tr, lang, "dictionary.importAccepted"), rep.Accepted)
					}).Style(style.FontSize(12), style.TextColor(style.Palette.Success), style.FontWeight(style.Semibold))
					mygoui.Text(func() string {
						rep := importPreview.Get()
						if rep == nil {
							return ""
						}
						return fmt.Sprintf("%s: %d", t(s.tr, lang, "dictionary.importDuplicates"), rep.SkippedDuplicates)
					}).Style(mutedTextStyle)
					mygoui.Text(func() string {
						rep := importPreview.Get()
						if rep == nil {
							return ""
						}
						return fmt.Sprintf("%s: %d", t(s.tr, lang, "dictionary.importInvalid"), rep.SkippedInvalid)
					}).Style(mutedTextStyle)
				})
				mygoui.Text(func() string {
					rep := importPreview.Get()
					if rep == nil || len(rep.Errors) == 0 {
						return ""
					}
					first := rep.Errors[0]
					return t(s.tr, lang, "dictionary.importRowError", first.Row, formatMessage(s.tr, lang, first.Message))
				}).Style(style.FontSize(11), style.TextColor(style.Palette.Danger))
			})
		})

		mygoui.Row().Style(style.Direction(style.Horizontal), style.Justify(style.End), style.Gap(8)).Children(func() {
			mygoui.Button(t(s.tr, lang, "common.cancel")).OnClick(func() { importOpen.Set(false) })
			mygoui.PrimaryButton(t(s.tr, lang, "dictionary.confirmImport")).
				Disabled(func() bool { return strings.TrimSpace(importContent.Get()) == "" }).
				OnClick(func() {
					if s.ctrl == nil {
						return
					}
					fmtChoice := formatForIdx(importFormat.Peek())
					raw := importContent.Peek()
					s.runAsync(func() {
						rep, err := s.ctrl.ImportDictionary(s.ctx, fmtChoice, strings.NewReader(raw), false)
						s.post(func() {
							if err != nil {
								importErr.Set(t(s.tr, lang, "dictionary.importFailed"))
								return
							}
							importOpen.Set(false)
							importPreview.Set(nil)
							importContent.Set("")
							s.toast(t(s.tr, lang, "dictionary.importComplete", rep.Accepted))
						})
					})
				})
		})
	})

	mygoui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
		// Top toolbar
		mygoui.Row().Style(
			style.Direction(style.Horizontal),
			style.Align(style.Center),
			style.Justify(style.SpaceBetween),
			style.Gap(12),
			style.Padding(14, 24),
			style.BorderWidth(0, 0, 1, 0),
			style.BorderColor(style.Palette.Border),
			style.Background(style.Palette.Surface),
			style.NoShrink(true),
		).Children(func() {
			mygoui.Segmented(tabIdx,
				t(s.tr, lang, "dictionary.words"),
				t(s.tr, lang, "dictionary.corrections"),
			).Label(t(s.tr, lang, "dictionary.title"))

			mygoui.SearchField(searchQuery).
				Placeholder(t(s.tr, lang, "dictionary.searchPlaceholder")).
				Label(t(s.tr, lang, "dictionary.searchPlaceholder")).
				Style(style.Grow(1), style.MaxWidth(260))

			mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(8)).Children(func() {
				mygoui.Button(t(s.tr, lang, "dictionary.import")).OnClick(func() {
					importErr.Set("")
					importPreview.Set(nil)
					importOpen.Set(true)
				})
				mygoui.Button(t(s.tr, lang, "dictionary.exportJson")).OnClick(func() { exportDict(domain.DictionaryJSON) })
				mygoui.Button(t(s.tr, lang, "dictionary.exportCsv")).OnClick(func() { exportDict(domain.DictionaryCSV) })
			})
		})

		mygoui.ScrollView().Style(style.Grow(1), style.Width(style.Fill)).Children(func() {
			mygoui.Column().Style(style.Padding(20, 24), style.Gap(16)).Children(func() {
				mygoui.DynamicOn(tabIdx.Get, func(tab int) {
					if tab == 0 {
						renderWordsTab(s, lang, filteredWords, editingWordID, wordText, wordCat, wordPron, wordAliases, wordWeight, resetWordForm)
					} else {
						renderCorrectionsTab(s, lang, filteredCorrections, editingCorrID, corrPattern, corrReplacement, corrEnabled, resetCorrForm)
					}
				})
			})
		})
	})
}

func renderWordsTab(
	s *appState,
	lang domain.Language,
	entries *mygoui.Memo[[]domain.DictionaryEntry],
	editingID *mygoui.Signal[int64],
	wordText, wordCat, wordPron, wordAliases, wordWeight *mygoui.Signal[string],
	resetForm func(),
) {
	// Add / Edit word card
	mygoui.Column().Style(cardStyle, style.Gap(10)).Children(func() {
		mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Justify(style.SpaceBetween)).Children(func() {
			mygoui.Text(func() string {
				if editingID.Get() > 0 {
					return t(s.tr, lang, "dictionary.editEntry")
				}
				return t(s.tr, lang, "dictionary.add")
			}).Style(sectionTitleStyle)

			mygoui.Show(func() bool { return editingID.Get() > 0 }, func() {
				mygoui.Button(t(s.tr, lang, "dictionary.cancelEdit")).OnClick(resetForm)
			})
		})

		mygoui.Row().Style(style.Direction(style.Horizontal), style.Gap(10)).Children(func() {
			mygoui.Column().Style(style.Gap(4), style.Grow(1), style.Width(0)).Children(func() {
				mygoui.Text(t(s.tr, lang, "dictionary.word")).Style(smallLabelStyle)
				mygoui.TextInput(wordText).Placeholder(t(s.tr, lang, "dictionary.word")).Label(t(s.tr, lang, "dictionary.word"))
			})
			mygoui.Column().Style(style.Gap(4), style.Grow(1), style.Width(0)).Children(func() {
				mygoui.Text(t(s.tr, lang, "dictionary.category")).Style(smallLabelStyle)
				mygoui.TextInput(wordCat).Placeholder("e.g. Product, Person").Label(t(s.tr, lang, "dictionary.category"))
			})
			mygoui.Column().Style(style.Gap(4), style.Grow(1), style.Width(0)).Children(func() {
				mygoui.Text(t(s.tr, lang, "dictionary.pronunciationOptional")).Style(smallLabelStyle)
				mygoui.TextInput(wordPron).Placeholder(t(s.tr, lang, "dictionary.pronunciation")).Label(t(s.tr, lang, "dictionary.pronunciation"))
			})
		})

		mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.End), style.Gap(10)).Children(func() {
			mygoui.Column().Style(style.Gap(4), style.Grow(1), style.Width(0)).Children(func() {
				mygoui.Text(t(s.tr, lang, "dictionary.aliases")).Style(smallLabelStyle)
				mygoui.TextInput(wordAliases).Placeholder(t(s.tr, lang, "dictionary.aliasesHint")).Label(t(s.tr, lang, "dictionary.aliases"))
			})
			mygoui.Column().Style(style.Gap(4), style.Width(130)).Children(func() {
				mygoui.Text(t(s.tr, lang, "dictionary.weight")).Style(smallLabelStyle)
				mygoui.TextInput(wordWeight).Placeholder("1.0").Label(t(s.tr, lang, "dictionary.weight"))
			})
			mygoui.PrimaryButton(func() string {
				if editingID.Get() > 0 {
					return t(s.tr, lang, "dictionary.saveEdit")
				}
				return t(s.tr, lang, "dictionary.add")
			}).Label(t(s.tr, lang, "dictionary.add") + " " + t(s.tr, lang, "dictionary.word")).OnClick(func() {
				w := strings.TrimSpace(wordText.Peek())
				if w == "" || s.ctrl == nil {
					return
				}
				var aliases []string
				for _, part := range strings.Split(wordAliases.Peek(), ",") {
					if trm := strings.TrimSpace(part); trm != "" {
						aliases = append(aliases, trm)
					}
				}
				weight, _ := strconv.ParseFloat(strings.TrimSpace(wordWeight.Peek()), 64)
				entry := domain.DictionaryEntry{
					ID:            editingID.Peek(),
					Word:          w,
					Category:      strings.TrimSpace(wordCat.Peek()),
					Pronunciation: strings.TrimSpace(wordPron.Peek()),
					Aliases:       aliases,
					Weight:        weight,
				}
				s.runAsync(func() {
					var err error
					if entry.ID > 0 {
						_, err = s.ctrl.UpdateDictionaryEntry(s.ctx, entry)
					} else {
						_, err = s.ctrl.CreateDictionaryEntry(s.ctx, entry)
					}
					s.post(func() {
						if err != nil {
							s.toastError(t(s.tr, lang, "dictionary.failedToAdd"))
							return
						}
						resetForm()
					})
				})
			})
		})
	})

	// Words list
	mygoui.Show(func() bool { return len(entries.Get()) == 0 }, func() {
		mygoui.Column().Style(cardStyle, style.Align(style.Center), style.Padding(28)).Children(func() {
			mygoui.Text(t(s.tr, lang, "dictionary.noEntries")).Style(mutedTextStyle)
		})
	}, func() {
		mygoui.Column().Style(style.Gap(8)).Children(func() {
			mygoui.For(entries, func(e domain.DictionaryEntry) int64 { return e.ID }, func(entry domain.DictionaryEntry) {
				mygoui.Row().Style(
					cardStyle,
					style.Padding(12, 16),
					style.Direction(style.Horizontal),
					style.Align(style.Center),
					style.Justify(style.SpaceBetween),
					style.Gap(12),
				).Children(func() {
					mygoui.Column().Style(style.Gap(4), style.Grow(1), style.Width(0)).Children(func() {
						mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(8)).Children(func() {
							mygoui.Text(entry.Word).Style(style.FontSize(14), style.FontWeight(style.Semibold))
							if entry.Category != "" {
								statusBadge(entry.Category, toneAccent)
							}
							if entry.Weight > 0 {
								statusBadge(fmt.Sprintf("×%.1f", entry.Weight), toneNeutral)
							}
						})
						if entry.Pronunciation != "" || len(entry.Aliases) > 0 {
							parts := make([]string, 0, 2)
							if entry.Pronunciation != "" {
								parts = append(parts, entry.Pronunciation)
							}
							if len(entry.Aliases) > 0 {
								parts = append(parts, strings.Join(entry.Aliases, ", "))
							}
							mygoui.Text(strings.Join(parts, " · ")).Style(mutedTextStyle)
						}
					})

					mygoui.Row().Style(style.Direction(style.Horizontal), style.Gap(6), style.NoShrink(true)).Children(func() {
						mygoui.Button(t(s.tr, lang, "common.edit")).
							Label(fmt.Sprintf("%s %d", t(s.tr, lang, "dictionary.editEntry"), entry.ID)).
							OnClick(func() {
								editingID.Set(entry.ID)
								wordText.Set(entry.Word)
								wordCat.Set(entry.Category)
								wordPron.Set(entry.Pronunciation)
								wordAliases.Set(strings.Join(entry.Aliases, ", "))
								if entry.Weight > 0 {
									wordWeight.Set(strconv.FormatFloat(entry.Weight, 'f', -1, 64))
								} else {
									wordWeight.Set("")
								}
							})
						mygoui.Button(t(s.tr, lang, "common.delete")).
							Label(fmt.Sprintf("%s %d", t(s.tr, lang, "dictionary.removeEntry"), entry.ID)).
							Style(dangerButtonStyle).
							OnClick(func() {
								if s.ctrl == nil {
									return
								}
								id := entry.ID
								s.runAsync(func() {
									if err := s.ctrl.DeleteDictionaryEntry(s.ctx, id); err != nil {
										s.post(func() { s.toastError(t(s.tr, lang, "dictionary.failedToRemove")) })
									}
								})
							})
					})
				})
			})
		})
	})
}

func renderCorrectionsTab(
	s *appState,
	lang domain.Language,
	rules *mygoui.Memo[[]domain.CorrectionRule],
	editingID *mygoui.Signal[int64],
	patternSig, replacementSig *mygoui.Signal[string],
	enabledSig *mygoui.Signal[bool],
	resetForm func(),
) {
	mygoui.Column().Style(cardStyle, style.Gap(10)).Children(func() {
		mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Justify(style.SpaceBetween)).Children(func() {
			mygoui.Text(func() string {
				if editingID.Get() > 0 {
					return t(s.tr, lang, "dictionary.editCorrection")
				}
				return t(s.tr, lang, "dictionary.addCorrection")
			}).Style(sectionTitleStyle)
			mygoui.Show(func() bool { return editingID.Get() > 0 }, func() {
				mygoui.Button(t(s.tr, lang, "dictionary.cancelEdit")).OnClick(resetForm)
			})
		})

		mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.End), style.Gap(10)).Children(func() {
			mygoui.Column().Style(style.Gap(4), style.Grow(1), style.Width(0)).Children(func() {
				mygoui.Text(t(s.tr, lang, "dictionary.wrongPhrase")).Style(smallLabelStyle)
				mygoui.TextInput(patternSig).Placeholder(t(s.tr, lang, "dictionary.wrongPhrase")).Label(t(s.tr, lang, "dictionary.wrongPhrase"))
			})
			mygoui.Column().Style(style.Gap(4), style.Grow(1), style.Width(0)).Children(func() {
				mygoui.Text(t(s.tr, lang, "dictionary.correctPhrase")).Style(smallLabelStyle)
				mygoui.TextInput(replacementSig).Placeholder(t(s.tr, lang, "dictionary.correctPhrase")).Label(t(s.tr, lang, "dictionary.correctPhrase"))
			})
			mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(8), style.Padding(0, 0, 4, 0)).Children(func() {
				mygoui.Switch(enabledSig, t(s.tr, lang, "dictionary.toggleCorrection"))
			})
			mygoui.PrimaryButton(func() string {
				if editingID.Get() > 0 {
					return t(s.tr, lang, "dictionary.saveEdit")
				}
				return t(s.tr, lang, "dictionary.addCorrection")
			}).OnClick(func() {
				pat := strings.TrimSpace(patternSig.Peek())
				rep := strings.TrimSpace(replacementSig.Peek())
				if pat == "" || rep == "" || s.ctrl == nil {
					return
				}
				rule := domain.CorrectionRule{
					ID:          editingID.Peek(),
					Pattern:     pat,
					Replacement: rep,
					Enabled:     enabledSig.Peek(),
				}
				s.runAsync(func() {
					var err error
					if rule.ID > 0 {
						_, err = s.ctrl.UpdateCorrection(s.ctx, rule)
					} else {
						_, err = s.ctrl.CreateCorrection(s.ctx, rule)
					}
					s.post(func() {
						if err != nil {
							s.toastError(t(s.tr, lang, "dictionary.failedToAddCorrection"))
							return
						}
						resetForm()
					})
				})
			})
		})
	})

	mygoui.Show(func() bool { return len(rules.Get()) == 0 }, func() {
		mygoui.Column().Style(cardStyle, style.Align(style.Center), style.Padding(28)).Children(func() {
			mygoui.Text(t(s.tr, lang, "dictionary.noCorrections")).Style(mutedTextStyle)
		})
	}, func() {
		mygoui.Column().Style(style.Gap(8)).Children(func() {
			mygoui.For(rules, func(r domain.CorrectionRule) int64 { return r.ID }, func(rule domain.CorrectionRule) {
				rowEnabled := mygoui.NewSignal(rule.Enabled)
				watchChange(rowEnabled.Get, func(en bool) {
					if s.ctrl == nil {
						return
					}
					updated := rule
					updated.Enabled = en
					s.runAsync(func() {
						if _, err := s.ctrl.UpdateCorrection(s.ctx, updated); err != nil {
							s.post(func() { s.toastError(t(s.tr, lang, "dictionary.failedToUpdateCorrection")) })
						}
					})
				})

				mygoui.Row().Style(
					cardStyle,
					style.Padding(12, 16),
					style.Direction(style.Horizontal),
					style.Align(style.Center),
					style.Justify(style.SpaceBetween),
					style.Gap(12),
				).Children(func() {
					mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(10), style.Grow(1)).Children(func() {
						mygoui.Text(rule.Pattern).Style(style.FontSize(13), style.TextColor(style.Palette.TextMuted), style.Strikethrough(true))
						mygoui.Text("→").Style(mutedTextStyle)
						mygoui.Text(rule.Replacement).Style(style.FontSize(14), style.FontWeight(style.Semibold))
					})

					mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(8), style.NoShrink(true)).Children(func() {
						mygoui.Switch(rowEnabled, "").Label(fmt.Sprintf("%s %d", t(s.tr, lang, "dictionary.toggleCorrection"), rule.ID))
						mygoui.Button(t(s.tr, lang, "common.edit")).
							Label(fmt.Sprintf("%s %d", t(s.tr, lang, "dictionary.editCorrection"), rule.ID)).
							OnClick(func() {
								editingID.Set(rule.ID)
								patternSig.Set(rule.Pattern)
								replacementSig.Set(rule.Replacement)
								enabledSig.Set(rule.Enabled)
							})
						mygoui.Button(t(s.tr, lang, "common.delete")).
							Label(fmt.Sprintf("%s %d", t(s.tr, lang, "dictionary.removeCorrection"), rule.ID)).
							Style(dangerButtonStyle).
							OnClick(func() {
								if s.ctrl == nil {
									return
								}
								id := rule.ID
								s.runAsync(func() {
									if err := s.ctrl.DeleteCorrection(s.ctx, id); err != nil {
										s.post(func() { s.toastError(t(s.tr, lang, "dictionary.failedToRemoveCorrection")) })
									}
								})
							})
					})
				})
			})
		})
	})
}

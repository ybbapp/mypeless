package ui

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	mygoui "github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/agentcli"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
)

// openUserDictDialog opens the native file picker for external dictionary imports.
// Replaced in headless tests to avoid invoking native OS dialogs.
var openUserDictDialog = func(title string) ([]string, error) {
	return mygo.Dialog.Open(mygo.OpenDialogOptions{
		Title: title,
		Filters: []mygo.FileFilter{
			{
				Name:       "Dictionaries",
				Extensions: []string{"scel", "yaml", "txt"},
			},
		},
	})
}

func (s *appState) userDictionaryManager() domain.UserDictionaryManager {
	if s == nil || s.ctrl == nil {
		return nil
	}
	if p, ok := s.ctrl.(interface {
		UserDictionaries() domain.UserDictionaryManager
	}); ok {
		return p.UserDictionaries()
	}
	if mgr, ok := s.ctrl.(domain.UserDictionaryManager); ok {
		return mgr
	}
	return nil
}

func formatUserDictSize(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KB", float64(n)/(1<<10))
	default:
		return fmt.Sprintf("%d B", max(int64(0), n))
	}
}

func formatUserDictFormatBadge(format string) string {
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "scel":
		return "SCEL"
	case "rime":
		return "RIME"
	case "txt":
		return "TXT"
	default:
		if s := strings.ToUpper(strings.TrimSpace(format)); s != "" {
			return s
		}
		return "DICT"
	}
}

const (
	vocabInitialPageSize       = 120
	vocabPageStep              = 120
	correctionsInitialPageSize = 80
	correctionsPageStep        = 80

	vocabCategoryUncategorized = "__uncategorized__"
)

type vocabSourceFilter string

const (
	vocabSourceAll     vocabSourceFilter = "all"
	vocabSourcePinned  vocabSourceFilter = "pinned"
	vocabSourceLearned vocabSourceFilter = "learned"
	vocabSourceSeed    vocabSourceFilter = "seed"
)

type correctionSourceFilter string

const (
	corrSourceAll     correctionSourceFilter = "all"
	corrSourceManual  correctionSourceFilter = "manual"
	corrSourceLearned correctionSourceFilter = "learned"
)

func (s *appState) refreshVocabulary() { s.vocabRevision.Set(s.vocabRevision.Peek() + 1) }

func (s *appState) maintenanceRunning() bool {
	task := s.session.Peek().Task
	return task.Status == "running" && task.Source == agentcli.SourceMaintenance
}

func parseSmartCorrectionInput(raw string) (from, to string, ok bool) {
	trimmed := strings.TrimSpace(raw)
	for _, sep := range []string{"->", "=>", "→"} {
		if left, right, found := strings.Cut(trimmed, sep); found {
			f := strings.TrimSpace(left)
			toWord := strings.TrimSpace(right)
			if f != "" && toWord != "" && f != toWord {
				return f, toWord, true
			}
			return "", "", false
		}
	}
	return "", "", false
}

func parseAliasesInput(raw string) []string {
	parts := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == '，' || r == ';' || r == '；' || r == '\n'
	})
	seen := make(map[string]bool, len(parts))
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		clean := strings.TrimSpace(p)
		if clean == "" {
			continue
		}
		key := strings.ToLower(clean)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, clean)
	}
	return out
}

func wordSourceKind(w domain.VocabularyWord) vocabSourceFilter {
	switch {
	case w.Pinned:
		return vocabSourcePinned
	case w.Seed:
		return vocabSourceSeed
	default:
		return vocabSourceLearned
	}
}

func wordSourceLabel(s *appState, lang domain.Language, w domain.VocabularyWord) string {
	switch wordSourceKind(w) {
	case vocabSourcePinned:
		return t(s.tr, lang, "vocab.source.pinned")
	case vocabSourceSeed:
		return t(s.tr, lang, "vocab.source.seed")
	default:
		return t(s.tr, lang, "vocab.source.learned")
	}
}

func formatBlockedAttribution(s *appState, lang domain.Language, w domain.VocabularyWord) string {
	var parts []string
	switch strings.ToLower(strings.TrimSpace(w.RejectedBy)) {
	case "agent":
		parts = append(parts, t(s.tr, lang, "vocab.blockedByAgent"))
	case "user":
		parts = append(parts, t(s.tr, lang, "vocab.blockedByUser"))
	default:
		parts = append(parts, t(s.tr, lang, "vocab.blockedGeneric"))
	}
	switch strings.ToLower(strings.TrimSpace(w.PrevGroup)) {
	case "pinned":
		parts = append(parts, t(s.tr, lang, "vocab.prevGroup.pinned"))
	case "learned":
		parts = append(parts, t(s.tr, lang, "vocab.prevGroup.learned"))
	case "seed":
		parts = append(parts, t(s.tr, lang, "vocab.prevGroup.seed"))
	}
	return strings.Join(parts, " · ")
}

func parseTagsInput(raw string) []string {
	return parseAliasesInput(raw)
}

func wordTags(w domain.VocabularyWord) []string {
	if len(w.Tags) > 0 {
		return parseAliasesInput(strings.Join(w.Tags, "\n"))
	}
	if cat := strings.TrimSpace(w.Category); cat != "" {
		return []string{cat}
	}
	return nil
}

func containsTagFold(tags []string, target string) bool {
	return slices.ContainsFunc(tags, func(tag string) bool {
		return strings.EqualFold(tag, target)
	})
}

func mergeTags(base, extra []string) []string {
	out := make([]string, 0, len(base)+len(extra))
	seen := make(map[string]bool, len(base)+len(extra))
	for _, list := range [][]string{base, extra} {
		for _, raw := range list {
			clean := strings.TrimSpace(raw)
			if clean == "" {
				continue
			}
			key := strings.ToLower(clean)
			if seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, clean)
		}
	}
	return out
}

func toggleTag(tags []string, target string) []string {
	if containsTagFold(tags, target) {
		return removeTag(tags, target)
	}
	return mergeTags(tags, []string{target})
}

func removeTag(tags []string, target string) []string {
	out := make([]string, 0, len(tags))
	for _, tag := range tags {
		if !strings.EqualFold(tag, target) {
			out = append(out, tag)
		}
	}
	return out
}

func vocabWordMatches(w domain.VocabularyWord, query string, src vocabSourceFilter, tagFilter string) bool {
	if src != vocabSourceAll && wordSourceKind(w) != src {
		return false
	}
	tags := wordTags(w)
	switch tagFilter {
	case "":
	case vocabCategoryUncategorized:
		if len(tags) > 0 {
			return false
		}
	default:
		if !containsTagFold(tags, tagFilter) {
			return false
		}
	}
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return true
	}
	if strings.Contains(strings.ToLower(w.Text), q) {
		return true
	}
	for _, tag := range tags {
		if strings.Contains(strings.ToLower(tag), q) {
			return true
		}
	}
	for _, a := range w.Aliases {
		if strings.Contains(strings.ToLower(a), q) {
			return true
		}
	}
	return false
}

func collectVocabCategories(words []domain.VocabularyWord) (categories []string, hasUncategorized bool) {
	seen := make(map[string]bool)
	for _, w := range words {
		tags := wordTags(w)
		if len(tags) == 0 {
			hasUncategorized = true
			continue
		}
		for _, tag := range tags {
			key := strings.ToLower(tag)
			if !seen[key] {
				seen[key] = true
				categories = append(categories, tag)
			}
		}
	}
	slices.Sort(categories)
	return categories, hasUncategorized
}

func vocabCategoryPresets(s *appState, lang domain.Language) []string {
	return []string{
		t(s.tr, lang, "vocab.category.presetDev"),
		t(s.tr, lang, "vocab.category.presetProduct"),
		t(s.tr, lang, "vocab.category.presetComm"),
	}
}

func renderVocabFilterPill(label string, active bool, onClick func()) {
	mygoui.ButtonBase().
		Label(label).
		Checked(active).
		OnClick(onClick).
		Style(
			style.Padding(4, 10),
			style.Radius(999),
			style.BorderWidth(1),
			style.Cursor(style.CursorPointer),
			style.Dynamic(func() style.Attr {
				tk := currentTokens()
				if active {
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
			mygoui.Text(label).Style(style.FontSize(12), style.FontWeight(style.Medium), style.NoWrap(true))
		})
}

func renderVocabularyPanel(s *appState, lang domain.Language, editor domain.VocabularyEditor) {
	searchQuery := mygoui.NewSignal("")
	addInput := mygoui.NewSignal("")
	filter := s.vocabCardFilter
	sourceFilter := mygoui.NewSignal(vocabSourceAll)
	categoryFilter := mygoui.NewSignal("")
	selectedWord := mygoui.NewSignal("")
	editTags := mygoui.NewSignal("")
	tagInput := mygoui.NewSignal("")
	editAliases := mygoui.NewSignal("")
	visibleLimit := mygoui.NewSignal(vocabInitialPageSize)
	details := mygoui.NewSignal(false)

	detailEditor, hasDetail := editor.(domain.VocabularyDetailEditor)
	tagsEditor, hasTags := editor.(domain.VocabularyTagsEditor)
	corrEditor, hasCorr := editor.(domain.VocabularyCorrectionsEditor)

	update := func(err error) bool {
		if err != nil {
			s.toastError(s.TPeek("vocab.failed"))
			return false
		}
		s.refreshVocabulary()
		return true
	}

	openWordEditor := func(w domain.VocabularyWord) {
		if strings.EqualFold(selectedWord.Peek(), w.Text) {
			selectedWord.Set("")
			return
		}
		selectedWord.Set(w.Text)
		editTags.Set(strings.Join(wordTags(w), "\n"))
		tagInput.Set("")
		editAliases.Set(strings.Join(w.Aliases, ", "))
	}

	add := func() {
		raw := strings.TrimSpace(addInput.Peek())
		if raw == "" {
			return
		}
		if from, to, isCorr := parseSmartCorrectionInput(raw); isCorr {
			if !hasCorr {
				s.toastError(t(s.tr, lang, "vocab.corrections.unavailable"))
				return
			}
			if err := corrEditor.AddCorrection(from, to); err != nil {
				s.toastError(s.TPeek("vocab.failed"))
				return
			}
			addInput.Set("")
			s.refreshVocabulary()
			s.toast(t(s.tr, lang, "vocab.smartCorrectionAdded", from, to))
			return
		}
		if err := editor.SetWord(raw, true); err != nil {
			s.toastError(s.TPeek("settings.vocab.error"))
			return
		}
		addInput.Set("")
		filter.Set(domain.VocabCardNone)
		update(nil)
	}

	// Compact top toolbar: Search + Smart Add
	mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(8), style.Wrap(true)).Children(func() {
		searchLabel := t(s.tr, lang, "vocab.searchPlaceholder")
		mygoui.SearchField(searchQuery).
			Placeholder(searchLabel).
			Label(searchLabel).
			Style(style.Grow(1), style.MinWidth(200))

		mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(6), style.Grow(1), style.MinWidth(260)).Children(func() {
			addLabel := s.TPeek("settings.vocab.input")
			mygoui.TextInput(addInput).
				OnSubmit(add).
				Placeholder(t(s.tr, lang, "vocab.smartAddPlaceholder")).
				Label(addLabel).
				Style(style.Grow(1))
			mygoui.Button(s.TPeek("settings.vocab.add")).
				Label(s.TPeek("settings.vocab.add")).
				OnClick(add)
		})
	})

	type revision struct {
		edit         int
		library      uint64
		filter       domain.VocabCard
		source       vocabSourceFilter
		category     string
		query        string
		selectedText string
		limit        int
		busy         bool
	}
	mygoui.DynamicOn(func() revision {
		task := s.session.Get().Task
		return revision{
			edit:         s.vocabRevision.Get(),
			library:      s.snap.Get().LibraryRevision,
			filter:       filter.Get(),
			source:       sourceFilter.Get(),
			category:     categoryFilter.Get(),
			query:        strings.TrimSpace(searchQuery.Get()),
			selectedText: selectedWord.Get(),
			limit:        visibleLimit.Get(),
			busy:         task.Status == "running" && task.Source == agentcli.SourceMaintenance,
		}
	}, func(rev revision) {
		words, blocked := s.vocabWordsSplit(editor)
		var pending []domain.VocabularyWord
		for _, w := range words {
			if w.Card == domain.VocabCardYellow {
				pending = append(pending, w)
			}
		}

		selectedView := rev.filter
		if selectedView == domain.VocabCardYellow && len(pending) == 0 ||
			selectedView == domain.VocabCardRed && len(blocked) == 0 {
			selectedView = domain.VocabCardNone
			s.post(func() {
				if filter.Peek() == rev.filter {
					filter.Set(domain.VocabCardNone)
				}
			})
		}

		// View status pills: Active (N) | Pending (N) | Blocked (N) + AI Review CTA
		mygoui.Row().Style(style.MinHeight(32), style.Align(style.Center), style.Gap(6), style.Wrap(true)).Children(func() {
			renderVocabFilterPill(
				t(s.tr, lang, "vocab.filter.active", len(words)),
				selectedView == domain.VocabCardNone,
				func() { filter.Set(domain.VocabCardNone) },
			)
			if len(pending) > 0 {
				lbl := s.TPeek("vocab.pending", len(pending))
				active := selectedView == domain.VocabCardYellow
				mygoui.ButtonBase().
					Label(lbl).
					Checked(active).
					OnClick(func() { filter.Set(domain.VocabCardYellow) }).
					Style(
						style.Padding(4, 10),
						style.Radius(999),
						style.BorderWidth(1),
						style.Cursor(style.CursorPointer),
						style.Dynamic(func() style.Attr {
							tk := currentTokens()
							if active {
								return style.Of(
									style.Background(tk.WarningSoft),
									style.BorderColor(tk.WarningBorder),
									style.TextColor(tk.Warning),
								)
							}
							return style.Of(
								style.Background(style.Transparent),
								style.BorderColor(tk.WarningBorder),
								style.TextColor(tk.Warning),
							)
						}),
					).
					Children(func() {
						mygoui.Text(lbl).Style(style.FontSize(12), style.FontWeight(style.Medium), style.NoWrap(true))
					})
			}
			if len(blocked) > 0 {
				renderVocabFilterPill(
					s.TPeek("vocab.blocked", len(blocked)),
					selectedView == domain.VocabCardRed,
					func() { filter.Set(domain.VocabCardRed) },
				)
			}
			if len(pending) > 0 {
				mygoui.Box().Style(style.Grow(1))
				label := s.TPeek("vocab.review")
				if rev.busy {
					label = s.TPeek("vocab.reviewing", len(pending))
				}
				mygoui.Button(label).OnClick(func() {
					if !rev.busy {
						s.startMaintenance(lang)
					}
					if s.opts.AgentPresenter != nil && s.floating() {
						s.opts.AgentPresenter.Float()
						return
					}
					s.page.Set(PageAgent)
					s.agentTab.Set(0)
				})
			}
		})

		if result := editor.LastResolution(); result != nil && len(result.Items) > 0 && !result.Dismissed && !rev.busy {
			renderResolution(s, result, details)
		}

		// Find currently selected word (single-slot lightweight detail editor)
		var activeDetail *domain.VocabularyWord
		if rev.selectedText != "" && selectedView != domain.VocabCardRed {
			for i := range words {
				if strings.EqualFold(words[i].Text, rev.selectedText) {
					cp := words[i]
					activeDetail = &cp
					break
				}
			}
		}

		if activeDetail != nil {
			renderWordDetailBar(s, lang, editor, detailEditor, tagsEditor, hasDetail, hasTags, *activeDetail, editTags, tagInput, editAliases, func() {
				selectedWord.Set("")
			}, update)
		}

		switch selectedView {
		case domain.VocabCardRed:
			renderBlockedWordsList(s, lang, editor, blocked, rev.query, update)

		case domain.VocabCardYellow:
			renderPendingWordsList(s, lang, editor, pending, rev.query, rev.selectedText, rev.busy, openWordEditor, update)

		default:
			// Source + Attribution Category filters
			categories, hasUncategorized := collectVocabCategories(words)
			activeCat := rev.category
			if activeCat != "" && activeCat != vocabCategoryUncategorized && !containsTagFold(categories, activeCat) {
				activeCat = ""
				s.post(func() {
					if categoryFilter.Peek() == rev.category {
						categoryFilter.Set("")
					}
				})
			}

			mygoui.Column().Style(style.Gap(6), style.Width(style.Fill)).Children(func() {
				mygoui.Row().Style(style.Align(style.Center), style.Gap(6), style.Wrap(true)).Children(func() {
					for _, opt := range []struct {
						val vocabSourceFilter
						key string
					}{
						{vocabSourceAll, "vocab.source.all"},
						{vocabSourcePinned, "vocab.source.pinned"},
						{vocabSourceLearned, "vocab.source.learned"},
						{vocabSourceSeed, "vocab.source.seed"},
					} {
						srcVal := opt.val
						renderVocabFilterPill(t(s.tr, lang, opt.key), rev.source == srcVal, func() {
							sourceFilter.Set(srcVal)
							visibleLimit.Set(vocabInitialPageSize)
						})
					}
				})

				if len(categories) > 0 {
					mygoui.Row().Style(style.Align(style.Center), style.Gap(6), style.Wrap(true)).Children(func() {
						renderVocabFilterPill(t(s.tr, lang, "vocab.category.all"), activeCat == "", func() {
							categoryFilter.Set("")
							visibleLimit.Set(vocabInitialPageSize)
						})
						for _, cat := range categories {
							cVal := cat
							renderVocabFilterPill(cVal, activeCat == cVal, func() {
								categoryFilter.Set(cVal)
								visibleLimit.Set(vocabInitialPageSize)
							})
						}
						if hasUncategorized {
							renderVocabFilterPill(t(s.tr, lang, "vocab.category.uncategorized"), activeCat == vocabCategoryUncategorized, func() {
								categoryFilter.Set(vocabCategoryUncategorized)
								visibleLimit.Set(vocabInitialPageSize)
							})
						}
					})
				}
			})

			var filtered []domain.VocabularyWord
			for _, w := range words {
				if vocabWordMatches(w, rev.query, rev.source, activeCat) {
					filtered = append(filtered, w)
				}
			}

			if len(words) == 0 {
				mygoui.Text(s.TPeek("vocab.empty")).Style(mutedTextStyle)
				return
			}
			if len(filtered) == 0 {
				mygoui.Text(t(s.tr, lang, "vocab.noFilterMatch")).Style(mutedTextStyle)
				return
			}

			displayWords := filtered
			remaining := 0
			if rev.query == "" && len(filtered) > rev.limit {
				displayWords = filtered[:rev.limit]
				remaining = len(filtered) - rev.limit
			}

			chip := func(w domain.VocabularyWord) {
				isSel := strings.EqualFold(rev.selectedText, w.Text)
				renderWordChip(s, w, isSel, rev.busy, func() { openWordEditor(w) })
			}

			if rev.source != vocabSourceAll {
				wordRow(displayWords, chip)
			} else {
				var pinned, learned, seeds []domain.VocabularyWord
				for _, w := range displayWords {
					switch wordSourceKind(w) {
					case vocabSourcePinned:
						pinned = append(pinned, w)
					case vocabSourceSeed:
						seeds = append(seeds, w)
					default:
						learned = append(learned, w)
					}
				}
				group := func(key string, items []domain.VocabularyWord) {
					if len(items) > 0 {
						mygoui.Text(s.TPeek("settings.vocab." + key)).Style(smallLabelStyle)
						wordRow(items, chip)
					}
				}
				group("pinned", pinned)
				group("learned", learned)
				group("seed", seeds)
			}

			if remaining > 0 {
				mygoui.Row().Style(style.Align(style.Center), style.Gap(8), style.Padding(4, 0, 0, 0)).Children(func() {
					moreLabel := t(s.tr, lang, "vocab.showMore", remaining)
					mygoui.Button(moreLabel).Label(moreLabel).OnClick(func() {
						visibleLimit.Set(rev.limit + vocabPageStep)
					})
					allLabel := t(s.tr, lang, "vocab.showAll", len(filtered))
					mygoui.Button(allLabel).Label(allLabel).OnClick(func() {
						visibleLimit.Set(len(filtered))
					})
				})
			}
		}
	})

	renderExternalDictionariesSection(s, lang)
}

func renderExternalDictionariesSection(s *appState, lang domain.Language) {
	mgr := s.userDictionaryManager()
	if mgr == nil {
		return
	}

	extDictRev := mygoui.NewSignal(0)
	importing := mygoui.NewSignal(false)

	startImport := func() {
		if importing.Peek() {
			return
		}
		if len(mgr.ListUserDictionaries()) >= domain.MaxUserDictionaries {
			s.toastError(i18n.T(lang, "vocab.extDict.limit"))
			return
		}
		importing.Set(true)
		dialogTitle := i18n.T(lang, "vocab.extDict.import")
		go func() {
			defer s.post(func() { importing.Set(false) })
			paths, err := openUserDictDialog(dialogTitle)
			if err != nil || len(paths) == 0 {
				return
			}
			chosen := strings.TrimSpace(paths[0])
			if chosen == "" {
				return
			}
			info, importErr := mgr.ImportUserDictionary(chosen)
			if importErr != nil {
				s.post(func() {
					if errors.Is(importErr, domain.ErrUserDictionaryLimitReached) {
						s.toastError(i18n.T(lang, "vocab.extDict.limit"))
					} else {
						s.toastError(i18n.T(lang, "vocab.extDict.importFailed"))
					}
				})
				return
			}
			s.post(func() {
				extDictRev.Set(extDictRev.Peek() + 1)
				s.toast(i18n.T(lang, "vocab.extDict.imported", info.Name, formatIntWithCommas(info.Words)))
			})
		}()
	}

	type extRev struct {
		local int
		vocab int
		busy  bool
	}
	mygoui.DynamicOn(func() extRev {
		return extRev{
			local: extDictRev.Get(),
			vocab: s.vocabRevision.Get(),
			busy:  importing.Get(),
		}
	}, func(rev extRev) {
		dicts := mgr.ListUserDictionaries()
		mygoui.Column().Style(
			style.Width(style.Fill),
			style.Margin(8, 0, 0, 0),
			style.Padding(12, 14),
			style.Radius(9),
			style.Background(style.LightDark(lightTokens.CardSubtleBg, darkTokens.CardSubtleBg)),
			style.BorderWidth(1),
			style.BorderColor(style.LightDark(lightTokens.BorderSubtle, darkTokens.BorderSubtle)),
			style.Gap(8),
		).Children(func() {
			mygoui.Row().Style(style.Align(style.Center), style.Justify(style.SpaceBetween), style.Gap(10), style.Wrap(true)).Children(func() {
				mygoui.Column().Style(style.Gap(2), style.Grow(1), style.MinWidth(200)).Children(func() {
					mygoui.Row().Style(style.Align(style.Center), style.Gap(6)).Children(func() {
						mygoui.Text(i18n.T(lang, "vocab.extDict.title")).Style(style.FontSize(13.5), style.FontWeight(style.Semibold), style.TextColor(style.Palette.Text))
						statusBadge(fmt.Sprintf("%d/%d", len(dicts), domain.MaxUserDictionaries), toneNeutral)
					})
					mygoui.Text(i18n.T(lang, "vocab.extDict.hint")).Style(mutedTextStyle)
				})
				importLabel := i18n.T(lang, "vocab.extDict.import")
				mygoui.Button(importLabel).
					Label(importLabel).
					Disabled(rev.busy).
					OnClick(startImport)
			})

			if len(dicts) == 0 {
				mygoui.Text(i18n.T(lang, "vocab.extDict.empty")).Style(mutedTextStyle)
				return
			}

			mygoui.Column().Style(style.Gap(6), style.Width(style.Fill)).Children(func() {
				for _, item := range dicts {
					d := item
					badge := formatUserDictFormatBadge(d.SourceFormat)
					metaText := i18n.T(lang, "vocab.extDict.meta", formatIntWithCommas(d.Words), formatUserDictSize(d.Bytes), badge)
					delText := i18n.T(lang, "vocab.extDict.delete")

					mygoui.Row().Style(
						style.Align(style.Center),
						style.Justify(style.SpaceBetween),
						style.Gap(10),
						style.Padding(7, 10),
						style.Radius(7),
						style.Background(style.LightDark(lightTokens.CardBg, darkTokens.CardBg)),
						style.BorderWidth(1),
						style.BorderColor(style.LightDark(lightTokens.BorderSubtle, darkTokens.BorderSubtle)),
					).Children(func() {
						mygoui.Row().Style(style.Align(style.Center), style.Gap(8), style.Grow(1), style.Width(0), style.Wrap(true)).Children(func() {
							mygoui.Text(d.Name).Style(style.FontSize(13), style.FontWeight(style.Medium), style.TextColor(style.Palette.Text))
							statusBadge(badge, toneNeutral)
							mygoui.Text(metaText).Style(mutedTextStyle, style.FontFeatures("tnum"))
						})
						mygoui.Button(delText).
							Label(fmt.Sprintf("%s %s", delText, d.Name)).
							Style(quietDangerButtonStyle, style.FontSize(12), style.Padding(3, 9), style.NoShrink(true)).
							OnClick(func() {
								dictID := d.ID
								go func() {
									if err := mgr.DeleteUserDictionary(dictID); err != nil {
										s.post(func() { s.toastError(s.TPeek("vocab.failed")) })
										return
									}
									s.post(func() { extDictRev.Set(extDictRev.Peek() + 1) })
								}()
							})
					})
				}
			})
		})
	})
}

func renderWordDetailBar(
	s *appState,
	lang domain.Language,
	editor domain.VocabularyEditor,
	detailEditor domain.VocabularyDetailEditor,
	tagsEditor domain.VocabularyTagsEditor,
	hasDetail bool,
	hasTags bool,
	w domain.VocabularyWord,
	editTags *mygoui.Signal[string],
	tagInput *mygoui.Signal[string],
	editAliases *mygoui.Signal[string],
	onClose func(),
	update func(error) bool,
) {
	name := w.Text
	metaParts := []string{wordSourceLabel(s, lang, w)}
	if w.Count > 0 {
		metaParts = append(metaParts, t(s.tr, lang, "vocab.detail.hits", w.Count))
	}
	if !w.LastUsed.IsZero() {
		if ts := formatTimestamp(s.tr, lang, w.LastUsed, s.opts.Now()); ts != "" {
			metaParts = append(metaParts, t(s.tr, lang, "vocab.detail.lastUsed", ts))
		}
	}
	if dev := strings.TrimSpace(w.DeviceID); dev != "" {
		metaParts = append(metaParts, t(s.tr, lang, "vocab.detail.device", dev))
	}

	currentEditTags := func() []string { return parseTagsInput(editTags.Peek()) }
	setEditTags := func(tags []string) { editTags.Set(strings.Join(tags, "\n")) }

	commitTagInput := func() {
		extra := parseTagsInput(tagInput.Peek())
		if len(extra) == 0 {
			return
		}
		setEditTags(mergeTags(currentEditTags(), extra))
		tagInput.Set("")
	}

	saveMeta := func() {
		if !hasDetail {
			return
		}
		finalTags := mergeTags(currentEditTags(), parseTagsInput(tagInput.Peek()))
		setEditTags(finalTags)
		tagInput.Set("")
		aliases := parseAliasesInput(editAliases.Peek())
		var err error
		if hasTags {
			err = tagsEditor.UpdateWordTags(name, aliases, finalTags)
		} else {
			first := ""
			if len(finalTags) > 0 {
				first = finalTags[0]
			}
			err = detailEditor.UpdateWordMeta(name, aliases, first)
		}
		if !update(err) {
			return
		}
		s.toast(t(s.tr, lang, "vocab.detail.saved", name))
	}

	mygoui.Column().Style(
		style.Width(style.Fill),
		style.Padding(12, 14),
		style.Radius(9),
		style.Background(style.LightDark(lightTokens.CardSubtleBg, darkTokens.CardSubtleBg)),
		style.BorderWidth(1),
		style.Dynamic(func() style.Attr {
			tk := currentTokens()
			return style.BorderColor(tk.Accent.Alpha(0.32))
		}),
		style.Gap(10),
	).Children(func() {
		// Header: term title + readonly attribution metadata + close button
		mygoui.Row().Style(style.Align(style.Center), style.Justify(style.SpaceBetween), style.Gap(8), style.Wrap(true)).Children(func() {
			mygoui.Row().Style(style.Align(style.Center), style.Gap(8), style.Wrap(true)).Children(func() {
				mygoui.Text(name).Style(style.FontSize(14), style.FontWeight(style.Semibold), style.TextColor(style.Palette.Text))
				if w.Card == domain.VocabCardYellow {
					statusBadge(t(s.tr, lang, "vocab.pending", 1), toneWarning)
				}
				mygoui.Text(strings.Join(metaParts, " · ")).Style(mutedTextStyle, style.FontFeatures("tnum"))
			})
			mygoui.Button("×").Label(t(s.tr, lang, "common.close")).Style(style.Padding(2, 8)).OnClick(onClose)
		})

		if hasDetail {
			// Multi-tag row: removable selected tags + multi-select presets + custom input
			tagsLabel := t(s.tr, lang, "vocab.detail.tagsLabel")
			mygoui.Column().Style(style.Gap(6), style.Width(style.Fill)).Children(func() {
				mygoui.Row().Style(style.Align(style.Center), style.Gap(6), style.Wrap(true)).Children(func() {
					mygoui.Text(tagsLabel).Style(smallLabelStyle, style.MinWidth(68))
					for _, preset := range vocabCategoryPresets(s, lang) {
						p := preset
						mygoui.ButtonBase().
							Label(p).
							OnClick(func() { setEditTags(toggleTag(currentEditTags(), p)) }).
							Style(
								style.Padding(3, 9),
								style.Radius(999),
								style.BorderWidth(1),
								style.Cursor(style.CursorPointer),
								style.Dynamic(func() style.Attr {
									tk := currentTokens()
									if containsTagFold(parseTagsInput(editTags.Get()), p) {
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
							).
							Children(func() {
								mygoui.Text(p).Style(style.FontSize(12), style.FontWeight(style.Medium), style.NoWrap(true))
							})
					}
					mygoui.TextInput(tagInput).
						OnSubmit(commitTagInput).
						Placeholder(t(s.tr, lang, "vocab.detail.tagsPlaceholder")).
						Label(tagsLabel).
						Style(style.Grow(1), style.MinWidth(180))
					addTagLbl := t(s.tr, lang, "vocab.detail.addTag")
					mygoui.Button(addTagLbl).
						Label(addTagLbl).
						Style(style.FontSize(12), style.Padding(3, 9)).
						OnClick(commitTagInput)
				})
				mygoui.DynamicOn(editTags.Get, func(raw string) {
					cur := parseTagsInput(raw)
					if len(cur) == 0 {
						return
					}
					mygoui.Row().Style(style.Align(style.Center), style.Gap(6), style.Wrap(true), style.Padding(0, 0, 0, 74)).Children(func() {
						for _, tag := range cur {
							tg := tag
							tk := currentTokens()
							mygoui.ButtonBase().
								Label(t(s.tr, lang, "vocab.detail.removeTag", tg)).
								OnClick(func() { setEditTags(removeTag(currentEditTags(), tg)) }).
								Style(
									style.Direction(style.Horizontal),
									style.Align(style.Center),
									style.Gap(4),
									style.Padding(2, 8),
									style.Radius(999),
									style.BorderWidth(1),
									style.Background(tk.AccentSoft),
									style.BorderColor(tk.Accent.Alpha(0.28)),
									style.Cursor(style.CursorPointer),
								).
								Children(func() {
									mygoui.Text(tg).Style(style.FontSize(11.5), style.FontWeight(style.Medium), style.TextColor(tk.Accent), style.NoWrap(true))
									mygoui.Text("×").Style(style.FontSize(11.5), style.TextColor(tk.Accent.Alpha(0.75)), style.NoWrap(true))
								})
						}
					})
				})
			})

			// Aliases row
			mygoui.Row().Style(style.Align(style.Center), style.Gap(8), style.Wrap(true)).Children(func() {
				aliasLabel := t(s.tr, lang, "vocab.detail.aliasesLabel")
				mygoui.Text(aliasLabel).Style(smallLabelStyle, style.MinWidth(68))
				mygoui.TextInput(editAliases).
					OnSubmit(saveMeta).
					Placeholder(t(s.tr, lang, "vocab.detail.aliasesPlaceholder")).
					Label(aliasLabel).
					Style(style.Grow(1), style.MinWidth(200))
			})
		}

		// Quick actions row
		mygoui.Row().Style(style.Align(style.Center), style.Gap(8), style.Wrap(true)).Children(func() {
			if hasDetail {
				saveLbl := t(s.tr, lang, "vocab.detail.save")
				mygoui.PrimaryButton(saveLbl).Label(saveLbl).OnClick(saveMeta)
			}
			if !w.Pinned && !w.Seed {
				pinLbl := t(s.tr, lang, "vocab.detail.pin")
				mygoui.Button(pinLbl).Label(pinLbl).OnClick(func() {
					if update(editor.SetWord(name, true)) {
						s.toast(t(s.tr, lang, "vocab.detail.pinned", name))
					}
				})
			}
			if w.Card == domain.VocabCardYellow {
				unflagLbl := s.TPeek("vocab.unflag")
				mygoui.Button(unflagLbl).Label(unflagLbl).OnClick(func() {
					if s.maintenanceRunning() {
						s.toast(s.TPeek("vocab.checking"))
						return
					}
					update(editor.UnflagWord(name))
				})
			} else {
				flagLbl := t(s.tr, lang, "vocab.detail.flag")
				mygoui.Button(flagLbl).Label(flagLbl).OnClick(func() {
					if !update(editor.FlagWord(name)) {
						return
					}
					flaggedMsg := s.TPeek("vocab.flagged", name)
					s.pushToast(flaggedMsg, false, 3200*time.Millisecond, func() {
						update(editor.UnflagWord(name))
					})
				})
			}
			blockLbl := t(s.tr, lang, "vocab.detail.block")
			mygoui.Button(blockLbl).Label(blockLbl).Style(quietDangerButtonStyle).OnClick(func() {
				if s.maintenanceRunning() {
					s.toast(s.TPeek("vocab.checking"))
					return
				}
				if !update(editor.RejectWord(name)) {
					return
				}
				onClose()
				removedMsg := s.TPeek("vocab.deleted", name)
				undo := func() {
					if undoer, ok := editor.(interface{ UndoRejectWord(string) error }); ok {
						update(undoer.UndoRejectWord(name))
						return
					}
					update(editor.RestoreWord(name))
				}
				s.pushToast(removedMsg, false, 4600*time.Millisecond, undo)
			})
		})
	})
}

func renderPendingWordsList(
	s *appState,
	lang domain.Language,
	editor domain.VocabularyEditor,
	pending []domain.VocabularyWord,
	query, selectedText string,
	busy bool,
	onOpen func(domain.VocabularyWord),
	update func(error) bool,
) {
	q := strings.ToLower(strings.TrimSpace(query))
	shown := 0
	for _, w := range pending {
		word := w
		if q != "" && !strings.Contains(strings.ToLower(word.Text), q) && !strings.Contains(strings.ToLower(word.FlagContext), q) {
			continue
		}
		shown++
		mygoui.Row().Style(
			style.Align(style.Center),
			style.Gap(10),
			style.Padding(6, 10),
			style.Radius(8),
			style.Background(style.LightDark(lightTokens.CardSubtleBg, darkTokens.CardSubtleBg)),
			style.BorderWidth(1),
			style.BorderColor(style.LightDark(lightTokens.BorderSubtle, darkTokens.BorderSubtle)),
		).Children(func() {
			renderWordChip(s, word, strings.EqualFold(selectedText, word.Text), busy, func() { onOpen(word) })
			ctxLine, _, _ := strings.Cut(word.FlagContext, "\n")
			if ctxLine == "" {
				ctxLine = s.TPeek("vocab.noContext")
			}
			mygoui.Text(ctxLine).Style(mutedTextStyle, style.MaxLines(1), style.Ellipsis("…"), style.Grow(1), style.Width(0)).TooltipTruncated()
			mygoui.Button(s.TPeek("vocab.unflag")).
				Label(fmt.Sprintf("%s %s", s.TPeek("vocab.unflag"), word.Text)).
				Style(style.FontSize(12), style.Padding(3, 8)).
				Disabled(busy).
				OnClick(func() { update(editor.UnflagWord(word.Text)) })
			mygoui.Button(t(s.tr, lang, "vocab.detail.block")).
				Label(fmt.Sprintf("%s %s", t(s.tr, lang, "vocab.detail.block"), word.Text)).
				Style(quietDangerButtonStyle, style.FontSize(12), style.Padding(3, 8)).
				Disabled(busy).
				OnClick(func() {
					if update(editor.RejectWord(word.Text)) {
						removedMsg := s.TPeek("vocab.deleted", word.Text)
						s.pushToast(removedMsg, false, 4600*time.Millisecond, func() {
							update(editor.RestoreWord(word.Text))
						})
					}
				})
		})
	}
	if shown == 0 {
		mygoui.Text(t(s.tr, lang, "vocab.noFilterMatch")).Style(mutedTextStyle)
	}
}

func renderBlockedWordsList(
	s *appState,
	lang domain.Language,
	editor domain.VocabularyEditor,
	blocked []domain.VocabularyWord,
	query string,
	update func(error) bool,
) {
	q := strings.ToLower(strings.TrimSpace(query))
	shown := 0
	mygoui.Column().Style(style.Gap(6), style.Width(style.Fill)).Children(func() {
		for _, w := range blocked {
			word := w
			attr := formatBlockedAttribution(s, lang, word)
			if q != "" && !strings.Contains(strings.ToLower(word.Text), q) && !strings.Contains(strings.ToLower(attr), q) {
				continue
			}
			shown++
			mygoui.Row().Style(
				style.Align(style.Center),
				style.Justify(style.SpaceBetween),
				style.Gap(10),
				style.Padding(7, 12),
				style.Radius(8),
				style.Background(style.LightDark(lightTokens.CardSubtleBg, darkTokens.CardSubtleBg)),
				style.BorderWidth(1),
				style.BorderColor(style.LightDark(lightTokens.BorderSubtle, darkTokens.BorderSubtle)),
			).Children(func() {
				mygoui.Row().Style(style.Align(style.Center), style.Gap(8), style.Grow(1), style.Width(0), style.Wrap(true)).Children(func() {
					mygoui.Text(word.Text).Style(style.FontSize(13), style.FontWeight(style.Medium), style.TextColor(style.Palette.Text))
					mygoui.Text(attr).Style(mutedTextStyle)
				})
				mygoui.Button(s.TPeek("vocab.restore")).
					Label(fmt.Sprintf("%s %s", s.TPeek("vocab.restore"), word.Text)).
					Style(style.FontSize(12), style.Padding(3, 10), style.NoShrink(true)).
					OnClick(func() { update(editor.RestoreWord(word.Text)) })
			})
		}
		if shown == 0 {
			mygoui.Text(t(s.tr, lang, "vocab.noFilterMatch")).Style(mutedTextStyle)
		}
	})
}

func wordRow(words []domain.VocabularyWord, chip func(domain.VocabularyWord)) {
	mygoui.Row().Style(style.Wrap(true), style.Gap(6)).Children(func() {
		for _, w := range words {
			chip(w)
		}
	})
}

func renderWordChip(s *appState, w domain.VocabularyWord, selected, busy bool, onClick func()) {
	tk := currentTokens()
	bg, border, fg, mark := tk.CardSubtleBg, tk.Border, tk.Text, style.Transparent
	locked := busy && w.Card == domain.VocabCardYellow
	switch {
	case selected:
		bg, border, fg, mark = tk.AccentSoft, tk.Accent, tk.Accent, tk.Accent
	case w.Card == domain.VocabCardYellow:
		bg, border, fg, mark = tk.WarningSoft, tk.Warning.Alpha(.45), tk.Warning, tk.Warning
	case w.Seed:
		fg, border = tk.TextMuted, tk.BorderSubtle
	case !w.Pinned:
		bg, border = style.Transparent, tk.BorderSubtle
	}
	tags := wordTags(w)
	var tooltipParts []string
	if len(tags) > 2 {
		tooltipParts = append(tooltipParts, strings.Join(tags, ", "))
	}
	if len(w.Aliases) > 0 {
		tooltipParts = append(tooltipParts, strings.Join(w.Aliases, ", "))
	}
	tooltip := strings.Join(tooltipParts, " · ")
	b := mygoui.ButtonBase().Label(w.Text).Style(
		style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(5),
		style.MaxWidth(340), style.Height(28), style.Padding(3, 10, 3, 6), style.Radius(14),
		style.BorderWidth(1), style.BorderColor(border), style.Background(bg),
	)
	if tooltip != "" {
		b.Tooltip(tooltip)
	}
	if !locked {
		b.Style(style.Cursor(style.CursorPointer), style.Hover(style.BorderColor(tk.Accent)))
		b.OnClick(onClick)
	}
	b.Children(func() {
		if mark != style.Transparent {
			pulseMark(3, 10, mark, locked)
		}
		mygoui.Text(w.Text).Style(style.FontSize(13), style.TextColor(fg), style.MaxLines(1), style.Ellipsis("…")).TooltipTruncated()
		const maxChipTags = 2
		for _, tag := range tags[:min(len(tags), maxChipTags)] {
			mygoui.Box().Style(
				style.Padding(1, 5),
				style.Radius(4),
				style.Background(tk.AccentSoft),
				style.NoShrink(true),
			).Children(func() {
				mygoui.Text(tag).Style(style.FontSize(10.5), style.FontWeight(style.Medium), style.TextColor(tk.Accent), style.NoWrap(true))
			})
		}
		if len(tags) > maxChipTags {
			mygoui.Box().Style(
				style.Padding(1, 5),
				style.Radius(4),
				style.Background(tk.AccentSoft),
				style.NoShrink(true),
			).Children(func() {
				mygoui.Text(fmt.Sprintf("+%d", len(tags)-maxChipTags)).Style(style.FontSize(10.5), style.FontWeight(style.Medium), style.TextColor(tk.Accent), style.NoWrap(true))
			})
		}
		if w.Count > 0 {
			mygoui.Text(fmt.Sprintf("×%d", w.Count)).Style(style.FontSize(11), style.TextColor(tk.TextSubtle), style.FontFeatures("tnum"), style.NoWrap(true))
		}
		if len(w.Aliases) > 0 {
			mygoui.Text(fmt.Sprintf("≈%d", len(w.Aliases))).Style(style.FontSize(11), style.TextColor(tk.TextSubtle), style.FontFeatures("tnum"), style.NoWrap(true))
		}
	})
}

func renderCorrectionsPanel(s *appState, lang domain.Language, editor domain.VocabularyEditor) {
	corrEditor, ok := editor.(domain.VocabularyCorrectionsEditor)
	if !ok {
		mygoui.Text(t(s.tr, lang, "vocab.corrections.unavailable")).Style(mutedTextStyle)
		return
	}

	searchQuery := mygoui.NewSignal("")
	srcFilter := mygoui.NewSignal(corrSourceAll)
	addFrom := mygoui.NewSignal("")
	addTo := mygoui.NewSignal("")
	editingFrom := mygoui.NewSignal("")
	editFrom := mygoui.NewSignal("")
	editTo := mygoui.NewSignal("")
	visibleLimit := mygoui.NewSignal(correctionsInitialPageSize)

	submitAdd := func() {
		from := strings.TrimSpace(addFrom.Peek())
		to := strings.TrimSpace(addTo.Peek())
		if from == "" || to == "" || from == to {
			s.toastError(t(s.tr, lang, "history.correctionInvalid"))
			return
		}
		if err := corrEditor.AddCorrection(from, to); err != nil {
			s.toastError(s.TPeek("vocab.failed"))
			return
		}
		addFrom.Set("")
		addTo.Set("")
		s.refreshVocabulary()
		s.toast(t(s.tr, lang, "vocab.smartCorrectionAdded", from, to))
	}

	// Quick add row: From -> To + Add
	mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(8), style.Wrap(true)).Children(func() {
		fromPH := t(s.tr, lang, "vocab.corrections.fromPlaceholder")
		toPH := t(s.tr, lang, "vocab.corrections.toPlaceholder")
		mygoui.TextInput(addFrom).
			OnSubmit(submitAdd).
			Placeholder(fromPH).
			Label(fromPH).
			Style(style.Grow(1), style.MinWidth(150))
		mygoui.Text("→").Style(mutedTextStyle, style.NoShrink(true))
		mygoui.TextInput(addTo).
			OnSubmit(submitAdd).
			Placeholder(toPH).
			Label(toPH).
			Style(style.Grow(1), style.MinWidth(150))
		addLbl := t(s.tr, lang, "vocab.corrections.add")
		mygoui.PrimaryButton(addLbl).
			Label(addLbl).
			Disabled(func() bool {
				f := strings.TrimSpace(addFrom.Get())
				to := strings.TrimSpace(addTo.Get())
				return f == "" || to == "" || f == to
			}).
			OnClick(submitAdd)
	})

	// Search + source filter row
	mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(8), style.Wrap(true)).Children(func() {
		searchPH := t(s.tr, lang, "vocab.corrections.searchPlaceholder")
		mygoui.SearchField(searchQuery).
			Placeholder(searchPH).
			Label(searchPH).
			Style(style.Grow(1), style.MinWidth(200))

		mygoui.DynamicOn(srcFilter.Get, func(cur correctionSourceFilter) {
			mygoui.Row().Style(style.Align(style.Center), style.Gap(6)).Children(func() {
				renderVocabFilterPill(t(s.tr, lang, "history.filter.all"), cur == corrSourceAll, func() {
					srcFilter.Set(corrSourceAll)
					visibleLimit.Set(correctionsInitialPageSize)
				})
				renderVocabFilterPill(t(s.tr, lang, "vocab.corrections.sourceManual"), cur == corrSourceManual, func() {
					srcFilter.Set(corrSourceManual)
					visibleLimit.Set(correctionsInitialPageSize)
				})
				renderVocabFilterPill(t(s.tr, lang, "vocab.corrections.sourceLearned"), cur == corrSourceLearned, func() {
					srcFilter.Set(corrSourceLearned)
					visibleLimit.Set(correctionsInitialPageSize)
				})
			})
		})
	})

	type corrRev struct {
		edit    int
		library uint64
		query   string
		src     correctionSourceFilter
		editing string
		limit   int
	}
	mygoui.DynamicOn(func() corrRev {
		return corrRev{
			edit:    s.vocabRevision.Get(),
			library: s.snap.Get().LibraryRevision,
			query:   strings.TrimSpace(searchQuery.Get()),
			src:     srcFilter.Get(),
			editing: editingFrom.Get(),
			limit:   visibleLimit.Get(),
		}
	}, func(rev corrRev) {
		all := corrEditor.Corrections()
		q := strings.ToLower(rev.query)
		var filtered []domain.VocabularyCorrection
		for _, c := range all {
			if rev.src == corrSourceManual && c.Source != "manual" {
				continue
			}
			if rev.src == corrSourceLearned && c.Source != "learned" {
				continue
			}
			if q != "" && !strings.Contains(strings.ToLower(c.From), q) && !strings.Contains(strings.ToLower(c.To), q) {
				continue
			}
			filtered = append(filtered, c)
		}

		// Quiet summary line
		if rev.query != "" || rev.src != corrSourceAll {
			mygoui.Text(t(s.tr, lang, "vocab.corrections.filteredCount", len(filtered), len(all))).Style(mutedTextStyle, style.FontFeatures("tnum"))
		} else {
			mygoui.Text(t(s.tr, lang, "vocab.corrections.count", len(all))).Style(mutedTextStyle, style.FontFeatures("tnum"))
		}

		if len(all) == 0 {
			mygoui.Text(t(s.tr, lang, "vocab.corrections.empty")).Style(mutedTextStyle)
			return
		}
		if len(filtered) == 0 {
			mygoui.Text(t(s.tr, lang, "vocab.corrections.noMatch")).Style(mutedTextStyle)
			return
		}

		shown := filtered
		remaining := 0
		if rev.query == "" && len(filtered) > rev.limit {
			shown = filtered[:rev.limit]
			remaining = len(filtered) - rev.limit
		}

		mygoui.Column().Style(style.Gap(5), style.Width(style.Fill)).Children(func() {
			for _, item := range shown {
				c := item
				if rev.editing == c.From {
					saveEdit := func() {
						nf := strings.TrimSpace(editFrom.Peek())
						nt := strings.TrimSpace(editTo.Peek())
						if nf == "" || nt == "" || nf == nt {
							s.toastError(t(s.tr, lang, "history.correctionInvalid"))
							return
						}
						if err := corrEditor.UpdateCorrection(c.From, nf, nt); err != nil {
							s.toastError(s.TPeek("vocab.failed"))
							return
						}
						editingFrom.Set("")
						s.refreshVocabulary()
						s.toast(t(s.tr, lang, "vocab.corrections.updated"))
					}
					mygoui.Row().Style(
						style.Align(style.Center),
						style.Gap(8),
						style.Wrap(true),
						style.Padding(8, 12),
						style.Radius(8),
						style.Background(style.LightDark(lightTokens.CardSubtleBg, darkTokens.CardSubtleBg)),
						style.BorderWidth(1),
						style.BorderColor(style.Palette.Accent),
					).Children(func() {
						mygoui.TextInput(editFrom).
							OnSubmit(saveEdit).
							Label(fmt.Sprintf("%s %s", t(s.tr, lang, "history.correctionFrom"), c.From)).
							Style(style.Grow(1), style.MinWidth(130))
						mygoui.Text("→").Style(mutedTextStyle, style.NoShrink(true))
						mygoui.TextInput(editTo).
							OnSubmit(saveEdit).
							Label(fmt.Sprintf("%s %s", t(s.tr, lang, "history.correctionTo"), c.From)).
							Style(style.Grow(1), style.MinWidth(130))
						mygoui.PrimaryButton(t(s.tr, lang, "common.save")).
							Label(t(s.tr, lang, "common.save")).
							OnClick(saveEdit)
						mygoui.Button(t(s.tr, lang, "common.cancel")).
							Label(t(s.tr, lang, "common.cancel")).
							OnClick(func() { editingFrom.Set("") })
					})
					continue
				}

				mygoui.Row().Style(
					style.Align(style.Center),
					style.Justify(style.SpaceBetween),
					style.Gap(10),
					style.Padding(7, 12),
					style.Radius(8),
					style.Background(style.LightDark(lightTokens.CardSubtleBg, darkTokens.CardSubtleBg)),
					style.BorderWidth(1),
					style.BorderColor(style.LightDark(lightTokens.BorderSubtle, darkTokens.BorderSubtle)),
				).Children(func() {
					mygoui.Row().Style(style.Align(style.Center), style.Gap(8), style.Grow(1), style.Width(0), style.Wrap(true)).Children(func() {
						mygoui.Text(c.From).Style(style.FontSize(13), style.TextColor(style.Palette.TextMuted))
						mygoui.Text("→").Style(mutedTextStyle, style.NoShrink(true))
						mygoui.Text(c.To).Style(style.FontSize(13), style.FontWeight(style.Medium), style.TextColor(style.Palette.Text))
						if c.Blocked {
							statusBadge(t(s.tr, lang, "vocab.corrections.blocked"), toneNeutral)
						} else if c.Source == "learned" {
							statusBadge(t(s.tr, lang, "vocab.corrections.sourceLearned"), toneNeutral)
						} else {
							statusBadge(t(s.tr, lang, "vocab.corrections.sourceManual"), toneAccent)
						}
						if c.Count > 0 {
							mygoui.Text(fmt.Sprintf("×%d", c.Count)).Style(mutedTextStyle, style.FontFeatures("tnum"))
						}
					})
					mygoui.Row().Style(style.Align(style.Center), style.Gap(6), style.NoShrink(true)).Children(func() {
						editLbl := t(s.tr, lang, "common.edit")
						mygoui.Button(editLbl).
							Label(fmt.Sprintf("%s %s", editLbl, c.From)).
							Style(style.FontSize(12), style.Padding(3, 8)).
							OnClick(func() {
								editFrom.Set(c.From)
								editTo.Set(c.To)
								editingFrom.Set(c.From)
							})
						delLbl := t(s.tr, lang, "common.delete")
						mygoui.Button(delLbl).
							Label(fmt.Sprintf("%s %s", delLbl, c.From)).
							Style(quietDangerButtonStyle, style.FontSize(12), style.Padding(3, 8)).
							OnClick(func() {
								if err := corrEditor.RemoveCorrection(c.From); err != nil {
									s.toastError(s.TPeek("vocab.failed"))
									return
								}
								s.refreshVocabulary()
								msg := t(s.tr, lang, "vocab.corrections.deleted", c.From)
								oldFrom, oldTo := c.From, c.To
								s.pushToast(msg, false, 4500*time.Millisecond, func() {
									if err := corrEditor.AddCorrection(oldFrom, oldTo); err == nil {
										s.refreshVocabulary()
									}
								})
							})
					})
				})
			}
		})

		if remaining > 0 {
			mygoui.Row().Style(style.Align(style.Center), style.Gap(8), style.Padding(4, 0, 0, 0)).Children(func() {
				moreLabel := t(s.tr, lang, "vocab.showMore", remaining)
				mygoui.Button(moreLabel).Label(moreLabel).OnClick(func() {
					visibleLimit.Set(rev.limit + correctionsPageStep)
				})
				allLabel := t(s.tr, lang, "vocab.showAll", len(filtered))
				mygoui.Button(allLabel).Label(allLabel).OnClick(func() {
					visibleLimit.Set(len(filtered))
				})
			})
		}
	})
}

func renderResolution(s *appState, result *domain.VocabResolution, details *mygoui.Signal[bool]) {
	id := result.RunID + result.ResolvedAt.String()
	if id == s.dismissedResolution {
		return
	}
	counts := map[string]int{}
	for _, item := range result.Items {
		counts[item.Action]++
	}
	mygoui.Row().Style(style.Align(style.Center), style.Gap(8), style.Wrap(true)).Children(func() {
		for _, key := range []string{"corrected", "removed", "kept_valid", "kept_yellow"} {
			if counts[key] > 0 {
				color := currentTokens().Success
				if key == "removed" {
					color = currentTokens().TextMuted
				}
				if key == "kept_yellow" {
					color = currentTokens().Warning
				}
				mygoui.Row().Style(style.Align(style.Center), style.Gap(5), style.Margin(0, 6, 0, 0)).Children(func() {
					pulseMark(6, 6, color, false)
					mygoui.Text(s.TPeek("vocab."+key, counts[key])).Style(style.FontSize(12), style.TextColor(currentTokens().Text))
				})
			}
		}
		mygoui.Box().Style(style.Grow(1))
		mygoui.Button(s.TPeek("vocab.details")).OnClick(func() { details.Set(!details.Peek()) })
		if s.opts.AgentPresenter != nil {
			mygoui.Button(s.TPeek("agent.float.undo")).OnClick(s.opts.AgentPresenter.Revert)
		}
		mygoui.Button("×").Label(s.TPeek("common.close")).OnClick(func() { s.dismissedResolution = id; s.refreshVocabulary() })
	})
	mygoui.Show(details, func() {
		for _, item := range result.Items {
			text := item.Word + " · " + s.TPeek("vocab.action."+item.Action)
			if item.Target != "" {
				text = item.Word + " → " + item.Target
			}
			if item.Note != "" {
				text += " · " + item.Note
			}
			mygoui.Text(text).Style(mutedTextStyle, style.MaxLines(1)).TooltipTruncated()
		}
	})
}

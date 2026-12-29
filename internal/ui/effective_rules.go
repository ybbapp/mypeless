package ui

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/egoist/mygo/style"
	mygoui "github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/agentcli"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
	"github.com/ybbapp/mypeless/internal/profile"
)

type effectiveRuleGroup int

const (
	ruleGroupGlobal effectiveRuleGroup = iota
	ruleGroupSpecific
	ruleGroupDefault
	ruleGroupDisabled
)

type effectiveRuleRow struct {
	key          string
	group        effectiveRuleGroup
	sortRank     int
	priority     int
	condition    string
	host         string
	hostBadge    string
	sceneLabel   string
	prompt       string
	ignoreGlobal bool
	enabled      bool
	filePath     string
	aiUpdated    bool
	dbRule       *domain.AppStyleRule
	dbRuleName   string
}

func renderScenesTabs(s *appState, lang domain.Language, tab *mygoui.Signal[int]) {
	tabs := mygoui.TabsBase(tab)
	tabs.List.Style(
		style.Direction(style.Horizontal),
		style.Align(style.Center),
		style.Gap(4),
		style.Padding(8, 24),
		style.BorderWidth(0, 0, 1, 0),
		style.BorderColor(style.Palette.Border),
		style.Background(style.Palette.Surface),
	).Children(func() {
		addTab := func(idx int, titleKey string, countFn func() int) {
			title := t(s.tr, lang, titleKey)
			active := func() bool { return tab.Get() == idx }
			tabs.Tab().Label(title).Style(
				style.Direction(style.Horizontal),
				style.Align(style.Center),
				style.Gap(6),
				style.Padding(6, 12),
				style.Radius(8),
				style.Cursor(style.CursorPointer),
				style.Hover(style.Background(style.Palette.SurfaceHover)),
				style.Dynamic(func() style.Attr {
					tk := currentTokens()
					if active() {
						return style.Of(style.Background(tk.AccentSoft), style.TextColor(tk.Accent))
					}
					return style.Of(style.Background(style.Transparent), style.TextColor(tk.TextMuted))
				}),
			).Children(func() {
				mygoui.Text(title).Style(
					style.FontSize(13),
					style.NoWrap(true),
					style.Dynamic(func() style.Attr {
						if active() {
							return style.FontWeight(style.Semibold)
						}
						return style.FontWeight(style.Medium)
					}),
				)
				if countFn != nil {
					mygoui.DynamicOn(countFn, func(n int) {
						if n <= 0 {
							return
						}
						mygoui.Box().Style(
							style.Padding(1, 6),
							style.Radius(999),
							style.Dynamic(func() style.Attr {
								tk := currentTokens()
								if active() {
									return style.Of(style.Background(tk.Accent.Alpha(0.22)), style.TextColor(tk.Accent))
								}
								return style.Of(style.Background(tk.Border.Alpha(0.55)), style.TextColor(tk.TextMuted))
							}),
						).Children(func() {
							mygoui.Text(fmt.Sprintf("%d", n)).Style(style.FontSize(11), style.FontWeight(style.Semibold), style.FontFeatures("tnum"))
						})
					})
				}
			})
		}
		addTab(0, "scenes.tab.vocab", func() int {
			total, _ := s.vocabCounts()
			return total
		})
		addTab(1, "scenes.tab.corrections", s.vocabCorrectionCount)
		addTab(2, "scenes.tab.rules", nil)
	})
}

func renderScenesPage(s *appState, lang domain.Language, tabIndex int) {
	if tabIndex == 0 {
		mygoui.Column().Style(cardStyle, style.Width(style.Fill), style.Gap(12)).Children(func() {
			if editor := s.vocabEditor(); editor != nil {
				renderVocabularyPanel(s, lang, editor)
			} else {
				mygoui.Text(t(s.tr, lang, "settings.profile.uninitialized")).Style(mutedTextStyle)
			}
		})
		return
	}
	if tabIndex == 1 {
		mygoui.Column().Style(cardStyle, style.Width(style.Fill), style.Gap(12)).Children(func() {
			if editor := s.vocabEditor(); editor != nil {
				renderCorrectionsPanel(s, lang, editor)
			} else {
				mygoui.Text(t(s.tr, lang, "settings.profile.uninitialized")).Style(mutedTextStyle)
			}
		})
		return
	}
	cardCtx, cardCancel := context.WithCancel(s.ctx)
	mygoui.OnCleanup(cardCancel)

	initSum := profile.Summary{}
	summarySig := mygoui.NewSignal(&initSum)
	summaryLoaded := mygoui.NewSignal(s.opts.Profile == nil)
	changedFilesSig := mygoui.NewSignalFunc([]string(nil), slices.Equal[[]string])

	initRun := agentcli.RunState{Status: "idle"}
	if s.opts.AgentCLI != nil {
		initRun = s.opts.AgentCLI.RunState()
	}
	runStateSig := mygoui.NewSignal(&initRun)
	if s.opts.AgentCLI != nil {
		subscribeAgentRun(s, cardCtx, runStateSig)
	}

	loadChangedFiles := func() {
		if latest := s.agentLastChanged.Peek(); latest != nil {
			changedFilesSig.Set(slices.Clone(latest))
			return
		}
		if s.opts.AgentCLI == nil {
			return
		}
		s.runAsync(func() {
			history := s.opts.AgentCLI.MaintenanceHistory()
			var changed []string
			for _, rec := range history {
				if rec.Status == "succeeded" {
					changed = slices.Clone(rec.ChangedFiles)
					break
				}
			}
			s.post(func() {
				if cardCtx.Err() == nil {
					changedFilesSig.Set(changed)
				}
			})
		})
	}

	loadSummary := func(reload bool) {
		loadChangedFiles()
		if s.opts.Profile == nil {
			return
		}
		s.runAsync(func() {
			var sum profile.Summary
			var err error
			if reload {
				sum, err = s.opts.Profile.Reload()
			} else {
				sum = s.opts.Profile.Summary()
			}
			s.post(func() {
				if cardCtx.Err() != nil {
					return
				}
				cp := sum
				summarySig.Set(&cp)
				summaryLoaded.Set(true)
				if reload {
					if err != nil {
						s.toastError(s.TPeek("vocab.failed"))
						return
					}
					s.refreshVocabulary()
					s.toast(s.TPeek("settings.profile.reloaded"))
				}
			})
		})
	}
	mygoui.Watch(s.vocabRevision.Get, func(_, _ int) { loadSummary(false) })
	mygoui.Watch(func() string {
		changed := s.agentLastChanged.Get()
		if changed == nil {
			return ""
		}
		return "\x01" + strings.Join(changed, "\x00")
	}, func(_, _ string) {
		if changed := s.agentLastChanged.Peek(); changed != nil {
			changedFilesSig.Set(slices.Clone(changed))
		}
	})

	renderEffectiveRulesCard(s, lang, summarySig, changedFilesSig, runStateSig)
	renderWritingContextCard(s, lang)
	renderProfileDirCard(s, lang, summarySig, summaryLoaded, loadSummary)
}

func renderEffectiveRulesCard(
	s *appState,
	lang domain.Language,
	summarySig *mygoui.Signal[*profile.Summary],
	changedFilesSig *mygoui.Signal[[]string],
	runStateSig *mygoui.Signal[*agentcli.RunState],
) {
	expandedKey := mygoui.NewSignal("")
	disabledOpen := mygoui.NewSignal(false)
	adjustKey := mygoui.NewSignal("")
	adjustInput := mygoui.NewSignal("")

	mygoui.Column().Style(cardStyle, style.Width(style.Fill), style.Gap(12)).Children(func() {
		mygoui.Row().Style(style.Align(style.Center), style.Justify(style.SpaceBetween), style.Gap(10), style.Wrap(true)).Children(func() {
			mygoui.Column().Style(style.Gap(2), style.Grow(1), style.MinWidth(200)).Children(func() {
				mygoui.Text(t(s.tr, lang, "scenes.rules.title")).Style(sectionTitleStyle)
				mygoui.Text(t(s.tr, lang, "scenes.rules.subtitle")).Style(mutedTextStyle, style.FontSize(12.5))
			})
		})

		mygoui.Show(func() bool {
			st := runStateSig.Get()
			return st.Status == "running" && st.Source == agentcli.SourceMaintenance
		}, func() {
			mygoui.Row().Style(
				subtleCardStyle,
				style.Align(style.Center),
				style.Justify(style.SpaceBetween),
				style.Gap(8),
				style.Padding(8, 12),
			).Children(func() {
				mygoui.Text(t(s.tr, lang, "scenes.rules.adjustingBanner")).Style(style.FontSize(12.5), style.TextColor(style.Palette.TextMuted), style.Grow(1))
				mygoui.Button(t(s.tr, lang, "scenes.rules.openProgress")).
					Label(t(s.tr, lang, "scenes.rules.openProgress")).
					OnClick(func() { s.page.Set(PageAgent) })
			})
		})

		mygoui.Dynamic(func() {
			scenes := s.scenes.Get()
			dbRules := s.appStyles.Get()
			var sum profile.Summary
			if ptr := summarySig.Get(); ptr != nil {
				sum = *ptr
			}
			changed := changedFilesSig.Get()

			opts := []selectOption{{Label: s.TPeek("settings.mappingNoScene")}}
			for _, sc := range scenes {
				opts = append(opts, selectOption{Label: localizedSceneName(s.tr, lang, sc.ID, sc.Name), Value: sc.ID})
			}
			defaultScene := mygoui.NewSignal(labelForOption(opts, s.settingsDraft.Peek().DefaultSceneID))
			watchChange(defaultScene.Get, func(label string) {
				if id, ok := valueForOption(opts, label); ok {
					s.editDraft(func(c *domain.Settings) { c.DefaultSceneID = id })
				}
			})

			mygoui.Row().Style(style.Justify(style.SpaceBetween), style.Align(style.Center), style.Gap(10), style.Wrap(true)).Children(func() {
				mygoui.Row().Style(style.Align(style.Center), style.Gap(8)).Children(func() {
					title := s.TPeek("settings.defaultScene")
					mygoui.Text(title).Style(style.FontSize(13))
					mygoui.Select(defaultScene, optionLabels(opts)).Label(title)
				})
				renderRuleEditor(s, opts, domain.AppStyleRule{Enabled: true}, "")
			})

			globalRows, specificRows, defaultRows, disabledRows := buildEffectiveRuleRows(s.tr, lang, sum, scenes, dbRules, changed)

			if len(globalRows) > 0 {
				mygoui.Column().Style(style.Gap(6)).Children(func() {
					mygoui.Text(t(s.tr, lang, "scenes.rules.groupGlobal")).Style(smallLabelStyle)
					for _, row := range globalRows {
						renderEffectiveRuleRow(s, lang, opts, row, expandedKey, adjustKey, adjustInput)
					}
				})
			}

			mygoui.Column().Style(style.Gap(6)).Children(func() {
				if len(globalRows) > 0 || len(specificRows) > 0 || len(defaultRows) > 0 {
					mygoui.Text(t(s.tr, lang, "scenes.rules.groupSpecific")).Style(smallLabelStyle)
				}
				if len(dbRules) == 0 && len(specificRows) == 0 {
					mygoui.Text(s.TPeek("appStyles.empty")).Style(mutedTextStyle, style.FontSize(13))
				}
				for _, row := range specificRows {
					renderEffectiveRuleRow(s, lang, opts, row, expandedKey, adjustKey, adjustInput)
				}
			})

			if len(defaultRows) > 0 {
				mygoui.Column().Style(style.Gap(6)).Children(func() {
					mygoui.Row().Style(style.Align(style.Center), style.Gap(8), style.Wrap(true)).Children(func() {
						mygoui.Text(t(s.tr, lang, "scenes.rules.groupDefaults")).Style(smallLabelStyle)
						mygoui.Text(t(s.tr, lang, "scenes.rules.groupDefaultsHint")).Style(mutedTextStyle, style.FontSize(12))
					})
					for _, row := range defaultRows {
						renderEffectiveRuleRow(s, lang, opts, row, expandedKey, adjustKey, adjustInput)
					}
				})
			}

			if len(disabledRows) > 0 {
				mygoui.Column().Style(style.Gap(6)).Children(func() {
					toggleLabel := t(s.tr, lang, "scenes.rules.groupDisabled", len(disabledRows))
					mygoui.Row().Style(
						style.Align(style.Center),
						style.Gap(6),
						style.Padding(4, 2),
					).Label(toggleLabel).OnClick(func() { disabledOpen.Set(!disabledOpen.Peek()) }).Children(func() {
						mygoui.Text(func() string {
							if disabledOpen.Get() {
								return "▾"
							}
							return "▸"
						}).Style(mutedTextStyle)
						mygoui.Text(toggleLabel).Style(smallLabelStyle)
					})
					mygoui.Show(disabledOpen, func() {
						mygoui.Column().Style(style.Gap(6)).Children(func() {
							for _, row := range disabledRows {
								renderEffectiveRuleRow(s, lang, opts, row, expandedKey, adjustKey, adjustInput)
							}
						})
					})
				})
			}
		})
	})
}

func renderEffectiveRuleRow(
	s *appState,
	lang domain.Language,
	opts []selectOption,
	row effectiveRuleRow,
	expandedKey *mygoui.Signal[string],
	adjustKey *mygoui.Signal[string],
	adjustInput *mygoui.Signal[string],
) {
	isExpanded := func() bool { return expandedKey.Get() == row.key }
	isAdjusting := func() bool { return adjustKey.Get() == row.key }
	toggleExpand := func() {
		if expandedKey.Peek() == row.key {
			expandedKey.Set("")
		} else {
			expandedKey.Set(row.key)
		}
	}
	preview, _ := formatPromptPreview(s.tr, lang, row.prompt)
	rowBg := style.LightDark(lightTokens.CardSubtleBg, darkTokens.CardSubtleBg)
	borderColor := style.LightDark(lightTokens.BorderSubtle, darkTokens.BorderSubtle)
	textStyle := style.Of(style.FontWeight(style.Medium), style.FontSize(13))
	if !row.enabled {
		textStyle = style.Of(style.FontWeight(style.Medium), style.FontSize(13), style.TextColor(style.Palette.TextMuted))
	}

	mygoui.Column().Style(
		style.Padding(8, 10),
		style.Radius(8),
		style.Background(rowBg),
		style.BorderWidth(1),
		style.BorderColor(borderColor),
		style.Gap(6),
	).Children(func() {
		mygoui.Row().Style(style.Align(style.Center), style.Gap(8), style.Wrap(true)).Children(func() {
			mygoui.Row().Style(style.Grow(1), style.MinWidth(220), style.Align(style.Center), style.Gap(8), style.Wrap(true)).
				Label(row.condition).
				OnClick(toggleExpand).
				Children(func() {
					mygoui.Text(func() string {
						if isExpanded() {
							return "▾"
						}
						return "▸"
					}).Style(mutedTextStyle, style.FontSize(12), style.NoShrink(true))

					if row.host != "" {
						mygoui.Text(row.host).Style(textStyle)
						renderRuleBadge(row.hostBadge)
					} else {
						mygoui.Text(row.condition).Style(textStyle)
					}
					if row.sceneLabel != "" {
						renderRuleBadge(row.sceneLabel)
					}
					if row.ignoreGlobal {
						renderRuleBadge(t(s.tr, lang, "scenes.rules.ignoreGlobal"))
					}
					if row.aiUpdated {
						statusBadge(t(s.tr, lang, "scenes.rules.aiUpdated"), toneSuccess)
					}
					mygoui.Show(func() bool { return !isExpanded() }, func() {
						mygoui.Text(preview).Style(
							mutedTextStyle,
							style.FontSize(12.5),
							style.MaxLines(1),
							style.Ellipsis("…"),
							style.Grow(1),
							style.Shrink(1),
						)
					})
				})

			mygoui.Row().Style(style.Align(style.Center), style.Gap(6), style.NoShrink(true)).Children(func() {
				if row.dbRule != nil {
					renderRuleEditor(s, opts, *row.dbRule, row.dbRuleName)
				}
				if row.filePath != "" {
					askLabel := t(s.tr, lang, "scenes.rules.askAI")
					mygoui.Button(askLabel).
						Label(askLabel).
						Style(style.FontSize(12), style.Padding(3, 8)).
						OnClick(func() {
							if adjustKey.Peek() == row.key {
								adjustKey.Set("")
								adjustInput.Set("")
								return
							}
							adjustInput.Set("")
							adjustKey.Set(row.key)
						})
				}
			})
		})

		mygoui.Show(isExpanded, func() {
			fullText := strings.TrimSpace(row.prompt)
			if fullText == "" {
				fullText = t(s.tr, lang, "scenes.rules.emptyPrompt")
			}
			mygoui.Column().Style(
				style.Padding(6, 10),
				style.Radius(6),
				style.Background(style.LightDark(lightTokens.CardBg, darkTokens.CardBg)),
				style.BorderWidth(1),
				style.BorderColor(style.LightDark(lightTokens.BorderSubtle, darkTokens.BorderSubtle)),
				style.Gap(4),
			).Children(func() {
				mygoui.Text(t(s.tr, lang, "scenes.rules.promptLabel")).Style(smallLabelStyle)
				mygoui.Text(fullText).Style(style.FontSize(13), style.Width(style.Fill))
			})
		})

		mygoui.Show(isAdjusting, func() {
			submit := func() {
				feedback := strings.TrimSpace(adjustInput.Peek())
				if feedback == "" {
					return
				}
				prompt := buildAdjustRulePrompt(lang, s.profileDir(), row, feedback)
				title := t(s.tr, lang, "scenes.rules.askAITitle", row.condition)
				s.startMaintenanceWithPrompt(lang, title, prompt, func() {
					adjustKey.Set("")
					adjustInput.Set("")
					s.toast(s.TPeek("scenes.rules.askAIStarted"))
				})
			}
			mygoui.Row().Style(style.Align(style.Center), style.Gap(8), style.Padding(2, 0, 0, 0)).Children(func() {
				mygoui.TextInput(adjustInput).
					Placeholder(t(s.tr, lang, "scenes.rules.askAIPlaceholder")).
					Label(t(s.tr, lang, "scenes.rules.askAIInputLabel")).
					Style(style.Grow(1))
				mygoui.PrimaryButton(t(s.tr, lang, "scenes.rules.askAISubmit")).
					Label(t(s.tr, lang, "scenes.rules.askAISubmit")).
					Disabled(func() bool { return strings.TrimSpace(adjustInput.Get()) == "" }).
					OnClick(submit)
				mygoui.Button(s.TPeek("common.cancel")).
					Label(s.TPeek("common.cancel")).
					OnClick(func() {
						adjustKey.Set("")
						adjustInput.Set("")
					})
			})
		})
	})
}

func buildEffectiveRuleRows(
	tr *i18n.Translator,
	lang domain.Language,
	sum profile.Summary,
	scenes []domain.Scene,
	dbRules []domain.AppStyleRule,
	changedFiles []string,
) (globalRows, specificRows, defaultRows, disabledRows []effectiveRuleRow) {
	changedSet := make(map[string]bool, len(changedFiles))
	for _, f := range changedFiles {
		norm := normalizeRulePath(f)
		if norm != "" {
			changedSet[norm] = true
		}
	}

	if sum.PolishActive || strings.TrimSpace(sum.GlobalPrompt) != "" {
		globalRows = append(globalRows, effectiveRuleRow{
			key:        "file:polish.md",
			group:      ruleGroupGlobal,
			condition:  t(tr, lang, "scenes.rules.globalTarget"),
			sceneLabel: t(tr, lang, "scenes.rules.globalScene"),
			prompt:     strings.TrimSpace(sum.GlobalPrompt),
			enabled:    true,
			filePath:   "polish.md",
			aiUpdated:  changedSet["polish.md"],
		})
	}

	for _, r := range sum.SceneRules {
		relPath := normalizeRulePath(r.Path)
		if relPath == "" && r.File != "" {
			relPath = normalizeRulePath("scenes/" + r.File)
		}
		isSpecific := len(r.Apps) > 0 || len(r.Titles) > 0
		sceneLabel := resolveEffectiveSceneLabel(tr, lang, scenes, r.Scene, r.File)
		condition := formatFileRuleCondition(tr, lang, r, sceneLabel)
		rank := 20
		if len(r.Apps) > 0 {
			rank = 70
		} else if len(r.Titles) > 0 {
			rank = 40
		}
		row := effectiveRuleRow{
			key:          "file:" + relPath,
			sortRank:     rank,
			priority:     r.Priority,
			condition:    condition,
			sceneLabel:   sceneLabel,
			prompt:       strings.TrimSpace(r.Prompt),
			ignoreGlobal: !r.InheritGlobal,
			enabled:      r.Enabled,
			filePath:     relPath,
			aiUpdated:    changedSet[relPath],
		}
		switch {
		case !r.Enabled:
			row.group = ruleGroupDisabled
			disabledRows = append(disabledRows, row)
		case isSpecific:
			row.group = ruleGroupSpecific
			specificRows = append(specificRows, row)
		default:
			row.group = ruleGroupDefault
			defaultRows = append(defaultRows, row)
		}
	}

	for i := range dbRules {
		ruleCopy := dbRules[i]
		name := strings.TrimSpace(ruleCopy.AppName)
		if name == "" {
			name = friendlyBundleID(ruleCopy.BundleID)
		}
		host := strings.TrimSpace(ruleCopy.Host)
		condition := name
		hostBadge := ""
		switch {
		case host != "" && name != "":
			condition = name + " · " + host
			hostBadge = name
		case host != "":
			condition = host
			hostBadge = t(tr, lang, "scenes.rules.allBrowsers")
		}
		rank := 30
		switch {
		case name != "" && host != "" && !strings.HasPrefix(host, "*."):
			rank = 60
		case name == "" && host != "" && !strings.HasPrefix(host, "*."):
			rank = 55
		case name != "" && strings.HasPrefix(host, "*."):
			rank = 50
		case name == "" && strings.HasPrefix(host, "*."):
			rank = 45
		}
		suggested := suggestedScenePath(ruleCopy)
		row := effectiveRuleRow{
			key:        fmt.Sprintf("db:%d", ruleCopy.ID),
			sortRank:   rank,
			condition:  condition,
			host:       host,
			hostBadge:  hostBadge,
			sceneLabel: resolveEffectiveSceneLabel(tr, lang, scenes, ruleCopy.SceneID, ""),
			prompt:     strings.TrimSpace(ruleCopy.Instructions),
			enabled:    ruleCopy.Enabled,
			filePath:   suggested,
			aiUpdated:  changedSet[suggested],
			dbRule:     &ruleCopy,
			dbRuleName: strings.TrimSpace(ruleCopy.AppName),
		}
		if row.dbRuleName == "" {
			row.dbRuleName = strings.TrimSpace(ruleCopy.BundleID)
		}
		if !ruleCopy.Enabled {
			row.group = ruleGroupDisabled
			disabledRows = append(disabledRows, row)
		} else {
			row.group = ruleGroupSpecific
			specificRows = append(specificRows, row)
		}
	}

	sortRows := func(rows []effectiveRuleRow) {
		slices.SortFunc(rows, func(a, b effectiveRuleRow) int {
			if a.sortRank != b.sortRank {
				return b.sortRank - a.sortRank
			}
			if a.priority != b.priority {
				return b.priority - a.priority
			}
			if c := strings.Compare(a.condition, b.condition); c != 0 {
				return c
			}
			return strings.Compare(a.filePath, b.filePath)
		})
	}
	sortRows(specificRows)
	sortRows(defaultRows)
	sortRows(disabledRows)
	return globalRows, specificRows, defaultRows, disabledRows
}

func normalizeRulePath(p string) string {
	p = strings.ReplaceAll(strings.TrimSpace(p), "\\", "/")
	p = strings.TrimPrefix(p, "./")
	p = strings.TrimPrefix(p, "/")
	return p
}

func isReverseDNSBundleID(s string) bool {
	s = strings.TrimSpace(s)
	if s == "" || strings.ContainsAny(s, " \t\n") || !strings.Contains(s, ".") {
		return false
	}
	parts := strings.Split(s, ".")
	if len(parts) < 2 {
		return false
	}
	for _, part := range parts {
		if part == "" {
			return false
		}
		for _, r := range part {
			if !(r <= unicode.MaxASCII && (unicode.IsLetter(r) || unicode.IsDigit(r) || r == '-' || r == '_')) {
				return false
			}
		}
	}
	return true
}

func friendlyBundleID(id string) string {
	id = strings.TrimSpace(id)
	if !isReverseDNSBundleID(id) {
		return id
	}
	parts := strings.Split(id, ".")
	for i := len(parts) - 1; i >= 0; i-- {
		seg := parts[i]
		if !strings.EqualFold(seg, "app") && !strings.EqualFold(seg, "desktop") && !strings.EqualFold(seg, "mac") {
			return seg
		}
	}
	return parts[len(parts)-1]
}

func formatFileRuleCondition(tr *i18n.Translator, lang domain.Language, r profile.SceneRuleSummary, sceneLabel string) string {
	var parts []string
	var friendlyApps []string
	var fallbackApps []string
	for _, app := range r.Apps {
		app = strings.TrimSpace(app)
		if app == "" {
			continue
		}
		if isReverseDNSBundleID(app) {
			fallbackApps = append(fallbackApps, friendlyBundleID(app))
		} else {
			friendlyApps = append(friendlyApps, app)
		}
	}
	if len(friendlyApps) > 0 {
		parts = append(parts, strings.Join(friendlyApps, " / "))
	} else if len(fallbackApps) > 0 {
		parts = append(parts, strings.Join(fallbackApps, " / "))
	}
	for _, title := range r.Titles {
		title = strings.TrimSpace(title)
		if title != "" {
			parts = append(parts, t(tr, lang, "scenes.rules.titleCondition", title))
		}
	}
	if len(parts) == 0 {
		if sceneLabel != "" {
			return sceneLabel
		}
		return strings.TrimSuffix(r.File, ".md")
	}
	return strings.Join(parts, " · ")
}

func resolveEffectiveSceneLabel(tr *i18n.Translator, lang domain.Language, scenes []domain.Scene, sceneID, fileName string) string {
	id := strings.TrimSpace(sceneID)
	for _, sc := range scenes {
		if id != "" && sc.ID == id {
			return localizedSceneName(tr, lang, sc.ID, sc.Name)
		}
	}
	candidate := id
	if candidate == "" && fileName != "" {
		candidate = strings.TrimSuffix(filepath.Base(fileName), ".md")
	}
	switch domain.SceneKind(candidate) {
	case domain.ScenePolish, domain.SceneEmail, domain.SceneCodeComment, domain.SceneTranslation, domain.SceneMeetingNotes, domain.SceneSocialReply:
		return t(tr, lang, "scenes.builtin."+candidate)
	}
	if id != "" {
		return id
	}
	return t(tr, lang, "scenes.rules.fallbackScene")
}

func formatPromptPreview(tr *i18n.Translator, lang domain.Language, prompt string) (string, bool) {
	trimmed := strings.TrimSpace(prompt)
	if trimmed == "" {
		return t(tr, lang, "scenes.rules.emptyPrompt"), false
	}
	hasNewline := strings.Contains(trimmed, "\n")
	singleLine := strings.Join(strings.Fields(trimmed), " ")
	const maxRunes = 56
	if utf8.RuneCountInString(singleLine) > maxRunes {
		runes := []rune(singleLine)
		return string(runes[:maxRunes]) + "…", true
	}
	return singleLine, hasNewline
}

func suggestedScenePath(rule domain.AppStyleRule) string {
	raw := strings.TrimSpace(rule.AppName)
	if raw == "" {
		raw = strings.TrimSpace(rule.Host)
	}
	if raw == "" {
		raw = strings.TrimSpace(rule.BundleID)
	}
	slug := strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return unicode.ToLower(r)
		}
		return '-'
	}, raw)
	slug = strings.Trim(slug, "-")
	if slug == "" {
		return fmt.Sprintf("scenes/rule-%d.md", rule.ID)
	}
	if len(slug) > 40 {
		slug = slug[:40]
	}
	return fmt.Sprintf("scenes/%s-%d.md", slug, rule.ID)
}

func buildAdjustRulePrompt(lang domain.Language, profileDir string, row effectiveRuleRow, feedback string) string {
	target := row.filePath
	fullPath := target
	if strings.TrimSpace(profileDir) != "" {
		fullPath = filepath.Join(profileDir, filepath.FromSlash(target))
	}
	orig := strings.TrimSpace(row.prompt)
	if orig == "" {
		orig = "(empty)"
	}
	if lang == domain.LanguageChinese {
		note := "请只修改个人规则目录中的 `" + target + "`（" + fullPath + "），按我的意见调整这条写作规则，保留原有格式及其他无关规则不变，不要上传历史或修改其他无关文件。"
		if row.dbRule != nil {
			note = "请在个人规则目录中新建或更新 `" + target + "`（" + fullPath + "），按我的意见调整这条应用风格规则，保留其他无关文件不变，不要上传历史。"
		}
		return fmt.Sprintf("%s\n\n当前规则：\n- 适用条件：%s\n- 生效场景：%s\n- 原写作指令：\n%s\n\n我的修改意见：%s\n\n修改完成后用 1–2 句话总结改动。", note, row.condition, row.sceneLabel, orig, feedback)
	}
	note := "Update only `" + target + "` (" + fullPath + ") in the personal rules directory according to my request. Keep its format and other unrelated rules intact. Do not upload history or modify unrelated files."
	if row.dbRule != nil {
		note = "Create or update `" + target + "` (" + fullPath + ") in the personal rules directory to reflect my requested adjustment for this app style rule. Do not touch unrelated files or upload history."
	}
	return fmt.Sprintf("%s\n\nCurrent rule:\n- Condition: %s\n- Scene: %s\n- Original instructions:\n%s\n\nRequested change: %s\n\nSummarize the change in 1–2 sentences when done.", note, row.condition, row.sceneLabel, orig, feedback)
}
